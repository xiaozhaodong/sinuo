package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func (m *Manager) fault(point string) error {
	if m.checkpoint != nil {
		return m.checkpoint(point)
	}
	return nil
}

func (m *Manager) Execute(ctx context.Context, id string) (Report, error) {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	old := m.preview
	if old == nil || id == "" || id != m.previewToken {
		return Report{}, errors.New("预览已失效，请重新预览")
	}
	m.preview, m.previewToken = nil, ""
	unlock, err := m.lock(ctx)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	pending, err := m.unfinished()
	if err != nil {
		return Report{}, err
	}
	if len(pending) > 0 {
		return Report{}, errors.New("已有未完成的同步批次，请先核对并撤回")
	}
	if err = m.prune(); err != nil {
		return Report{}, err
	}
	if err = m.idle(ctx, old.allStores()); err != nil {
		return Report{}, err
	}
	var paths []string
	for _, db := range old.Stores {
		paths = append(paths, db.Store.Path)
	}
	busy, err := m.wait(ctx, paths)
	if err != nil {
		return Report{}, err
	}
	if len(busy) > 0 {
		r := Report{Discovery: m.scope, State: "backfill", Message: "Codex 正在回填索引，本轮已跳过。回填结束后请重新预览。"}
		for _, db := range old.Stores {
			msg := "共享日志受回填影响，本轮跳过"
			if busy[db.Store.Path] {
				msg = "跳过：Codex 正在回填索引"
			}
			r.Stores = append(r.Stores, StoreReport{Store: db.Store, Backfilling: busy[db.Store.Path], Message: msg})
		}
		return r, nil
	}
	d, err := m.recheckScope(ctx)
	if err != nil {
		return Report{}, err
	}
	p, r, err := buildPlan(ctx, d, old.Profile, old.selected())
	if err != nil {
		return Report{}, err
	}
	if p.snapshotKey() != old.snapshotKey() {
		return Report{}, errors.New("预览后库、日志或目标已变化，请重新预览")
	}
	for i := range p.Logs {
		p.Logs[i].Atime = old.Logs[i].Atime
	}
	stores := p.allStores()
	if err = m.idle(ctx, stores); err != nil {
		return Report{}, err
	}

	b, err := m.newBatch(p)
	if err != nil {
		return Report{}, err
	}
	r.BatchID = b.step.ID
	err = m.watchClients(ctx, p, func(ctx context.Context) error { return m.apply(ctx, b, &r) })
	if err == nil {
		// 完成标志落盘失败需保留核验过的后态，下一次只对账。
		b.step.State = "complete"
		if e := m.fault("before-complete"); e != nil {
			err = e
		} else {
			err = b.save()
		}
		if err == nil {
			return r, nil
		}
		r.State, r.Message = "interrupted", "核验已通过，完成标志写入失败："+err.Error()
		return r, nil
	}
	if errors.Is(err, errClientReopened) || errors.Is(err, errUnrecordedCommit) {
		b.step.Message = "批次已停止写入。退出相关客户端后请核对本批次。"
		b.step.State = "interrupted"
		err = errors.Join(err, b.save())
		r.State, r.Message = "interrupted", b.step.Message+" "+err.Error()
		return r, nil
	}
	restoreCtx := context.WithoutCancel(ctx)
	recoveryErr := m.rollback(restoreCtx, b)
	r.State = "failed"
	r.Message = errors.Join(err, recoveryErr).Error()
	if recoveryErr == nil {
		r.Message += "；本批已撤回"
	}
	if recoveryErr == nil {
		for i := range r.Stores {
			r.Stores[i].Updated = 0
		}
	}
	return r, nil
}

var (
	errClientReopened   = errors.New("无法确认客户端已退出")
	errUnrecordedCommit = errors.New("数据库已提交，执行记录尚未确认")
	errWatchComplete    = errors.New("客户端观察结束")
)

func (m *Manager) watchClients(ctx context.Context, p *plan, apply func(context.Context) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := m.idle(ctx, p.allStores()); err != nil && ctx.Err() == nil {
					stop(fmt.Errorf("%w：%v", errClientReopened, err))
					return
				}
			}
		}
	}()
	err := apply(ctx)
	stop(errWatchComplete)
	<-done
	cause := context.Cause(ctx)
	if cause == errWatchComplete {
		return err
	}
	return errors.Join(err, cause)
}

func (m *Manager) guard(ctx context.Context, p *plan) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if err := m.idle(ctx, p.allStores()); err != nil {
		return fmt.Errorf("%w：%v", errClientReopened, err)
	}
	return nil
}

func checkStamps(p *plan, stamps []string) error {
	for i, db := range p.Stores {
		s, err := dbStamp(db.Store)
		if err != nil {
			return err
		}
		if stamps[i] != s {
			return fmt.Errorf("检测到新的数据库写入 %s", db.Store.Path)
		}
	}
	return nil
}

func (m *Manager) apply(ctx context.Context, b *batch, r *Report) error {
	p := b.plan
	stamps := make([]string, len(p.Stores))
	for i, db := range p.Stores {
		stamps[i] = db.Stamp
		if !db.Selected {
			continue
		}
		if err := backupDatabase(ctx, db.Store.Path, backupPath(b.dir, "db", i)); err != nil {
			return err
		}
	}
	for i, l := range p.Logs {
		if l.Action == "update" {
			if err := backupRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
				return fmt.Errorf("备份日志 %s：%w", l.ID, err)
			}
		}
	}
	if err := m.guard(ctx, p); err != nil {
		return err
	}
	if err := checkStamps(p, stamps); err != nil {
		return err
	}
	if err := checkReferences(p, false); err != nil {
		return err
	}
	d, err := m.recheckScope(ctx)
	if err != nil {
		return err
	}
	if d.ConfigFingerprint != p.ConfigHash {
		return errors.New("目标配置已变化")
	}
	for i, l := range p.Logs {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if l.Action != "update" {
			continue
		}
		b.step.LastLog = i
		if err := b.save(); err != nil {
			return err
		}
		l.run.guard = func(c context.Context) error { return m.guard(c, p) }
		if err := applyRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
			return fmt.Errorf("写入日志 %s：%w", l.ID, err)
		}
		if err := m.fault("after-log"); err != nil {
			return err
		}
	}
	if err := m.commitStores(ctx, b, r, stamps); err != nil {
		return err
	}
	if err := m.verifySync(ctx, b, r, stamps, false); err != nil {
		return err
	}
	if _, err := m.recheckScope(ctx); err != nil {
		return err
	}
	return m.guard(ctx, p)
}

func (m *Manager) commitStores(ctx context.Context, b *batch, r *Report, stamps []string) error {
	p := b.plan
	for i, db := range p.Stores {
		if !db.Selected || i <= b.step.CommittedDB {
			continue
		}
		if err := m.guard(ctx, p); err != nil {
			return err
		}
		if err := checkStamps(p, stamps); err != nil {
			return err
		}
		if err := checkReferences(p, true); err != nil {
			return err
		}
		b.step.LastDB = i
		if err := b.save(); err != nil {
			return err
		}
		n, err := changeRows(ctx, db.Store, db.Rows, p.Target, p.Blocked)
		if err != nil {
			if n < 0 {
				return errors.Join(errUnrecordedCommit, err)
			}
			b.step.LastDB = b.step.CommittedDB
			return errors.Join(err, b.save())
		}
		if err := m.fault("after-db-commit"); err != nil {
			return errors.Join(errUnrecordedCommit, err)
		}
		stamps[i], err = dbStamp(db.Store)
		if err != nil {
			return errors.Join(errUnrecordedCommit, err)
		}
		b.step.recordDB(i, dbResult{Stamp: stamps[i]})
		if err = b.save(); err != nil {
			// 仍在同一进程，已知道这笔提交确实属于本批，允许安全回滚。
			return err
		}
		for j := range r.Stores {
			if r.Stores[j].Identity == db.Store.Identity {
				r.Stores[j].Updated = n
			}
		}
		if err := m.fault("after-db"); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) verifySync(ctx context.Context, b *batch, r *Report, stamps []string, resuming bool) error {
	p := b.plan
	for i, l := range p.Logs {
		if l.Action != "update" && l.BeforeHash == "" {
			continue
		}
		if l.Action == "update" {
			// 旧批次可只读对账已发布的字节，续做数据库无需重新写日志时间。
			if resuming && checkWriterBinaries(l.Writers) != nil {
				if err := verifyAppliedRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
					return err
				}
				continue
			}
			if l.run == nil {
				return errRolloutJournal
			}
			l.run.guard = func(c context.Context) error { return m.guard(c, p) }
		}
		if err := verifyRollout(ctx, l, l.Action == "update"); err != nil {
			return fmt.Errorf("核验日志 %s：%w", l.ID, err)
		}
	}
	return verifySettledStores(ctx, b, r, stamps)
}

func verifySettledStores(ctx context.Context, b *batch, r *Report, stamps []string) error {
	p := b.plan
	for i, db := range p.Stores {
		rows, status, err := readThreads(ctx, db.Store.Path, p.Target)
		if err != nil {
			return err
		}
		if err := verifyStorePoststate(p, db, rows); err != nil {
			return err
		}
		for j := range r.Stores {
			s := &r.Stores[j]
			if s.Identity != db.Store.Identity {
				continue
			}
			if status.Pending != s.Excluded || b.step.ownsDB(i) && s.Updated != s.Expected {
				return fmt.Errorf("同步余数不符 %s", s.Path)
			}
			s.StoreStatus = status
		}
	}
	if err := checkStamps(p, stamps); err != nil {
		return err
	}
	if err := checkReferences(p, true); err != nil {
		return err
	}
	r.State = "complete"
	if r.ExcludedIDs > 0 {
		r.State = "blocked"
		total := r.Logs.Update
		for _, s := range r.Stores {
			total += s.Expected
		}
		if total > 0 {
			r.State = "partial"
		}
	}
	return nil
}

func (m *Manager) Recover(ctx context.Context, id string) (Report, error) {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	unlock, err := m.lock(ctx)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	b, err := m.openBatch(id)
	if err != nil {
		return Report{}, err
	}
	protocolErr := m.refreshRecoveryWriters(ctx, b)
	if err = m.rollback(ctx, b); err != nil {
		return Report{State: "conflict", BatchID: id, Message: errors.Join(err, protocolErr).Error()}, nil
	}
	return Report{State: "rolledBack", BatchID: id, Message: "已核对并撤回本批写入。"}, nil
}

func (m *Manager) rollback(ctx context.Context, b *batch) error {
	p := b.plan
	if err := m.guard(ctx, p); err != nil {
		return err
	}
	protected, issues := auditUndo(ctx, b)
	for i := b.step.LastDB; i >= 0; i-- {
		db := p.Stores[i]
		if !db.Selected || !b.step.ownsDB(i) {
			continue
		}
		if err := m.guard(ctx, p); err != nil {
			return errors.Join(append(issues, err)...)
		}
		_, err := dbStamp(db.Store)
		if err == nil {
			err = undoRows(ctx, db.Store, db.Rows, p.Target, protected)
		}
		if err != nil {
			for _, row := range db.Rows {
				protected[row.ID] = true
			}
			issues = append(issues, err)
		}
	}
	for i := b.step.LastLog; i >= 0; i-- {
		l := p.Logs[i]
		if l.Action != "update" || protected[l.ID] {
			continue
		}
		if err := m.guard(ctx, p); err != nil {
			return errors.Join(append(issues, err)...)
		}
		l.run = &rolloutRun{guard: func(c context.Context) error { return m.guard(c, p) }}
		if err := undoRollout(ctx, l, backupPath(b.dir, "log", i)); err != nil {
			issues = append(issues, fmt.Errorf("%s：%w", l.ID, err))
		}
	}
	b.step.State, b.step.Message = "rolledBack", ""
	if err := errors.Join(issues...); err != nil {
		b.step.State, b.step.Message = "conflict", err.Error()
	}
	return errors.Join(errors.Join(issues...), b.save())
}
