package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// 先在所有引用库及日志上收集冲突，再决定可撤回的行。相同 ID 的保护必须跨库生效。
func auditUndo(ctx context.Context, b *batch) (map[string]bool, []error) {
	p := b.plan
	protected := map[string]bool{}
	for id := range p.Blocked {
		protected[id] = true
	}
	if b.step.LastDB < 0 && b.step.LastLog < 0 {
		return protected, nil
	}
	var issues []error
	touched := map[string]bool{}
	for i, l := range p.Logs {
		if i <= b.step.LastLog && l.Action == "update" {
			touched[l.ID] = true
		}
	}
	for i, db := range p.Stores {
		if !db.Selected || i > b.step.LastDB {
			continue
		}
		for _, x := range db.Rows {
			if x.Provider != p.Target && !p.Blocked[x.ID] {
				touched[x.ID] = true
			}
		}
	}
	for _, ref := range p.Refs {
		if touched[ref.ID] && p.Logs[ref.Index].Action != "update" {
			if err := checkReference(p, ref, false); err != nil {
				protected[ref.ID] = true
				issues = append(issues, err)
			}
		}
	}
	for i, l := range p.Logs {
		if !touched[l.ID] {
			continue
		}
		var err error
		if i <= b.step.LastLog && l.Action == "update" {
			err = preflightUndoRollout(ctx, l, backupPath(b.dir, "log", i))
		} else if l.BeforeHash != "" {
			err = verifyRollout(ctx, l, false)
		}
		if err != nil {
			protected[l.ID] = true
			issues = append(issues, fmt.Errorf("%s：%w", l.ID, err))
		}
	}
	for i, db := range p.Stores {
		if !db.Selected {
			continue
		}
		err := inspectUndoStore(ctx, b, i, touched, protected)
		if err != nil {
			issues = append(issues, err)
		}
	}
	return protected, issues
}

func inspectUndoStore(ctx context.Context, b *batch, i int, touched, protected map[string]bool) error {
	db := b.plan.Stores[i]
	protectAll := func() {
		for _, x := range db.Rows {
			protected[x.ID] = true
		}
	}
	if _, err := dbStamp(db.Store); err != nil {
		protectAll()
		return err
	}
	if i <= b.step.LastDB {
		if err := verifyStoreBackup(ctx, b, i); err != nil {
			protectAll()
			return err
		}
	}
	rows, _, err := readThreads(ctx, db.Store.Path, b.plan.Target)
	if err != nil {
		protectAll()
		return err
	}
	now := map[string]Thread{}
	for _, x := range rows {
		now[x.ID] = x
	}
	var conflicts []string
	for _, x := range db.Rows {
		if !touched[x.ID] {
			continue
		}
		n, ok := now[x.ID]
		ownPost := b.step.ownsDB(i) && n.Provider == b.plan.Target && !b.plan.Blocked[x.ID]
		if !ok || n.Fingerprint != x.Fingerprint || (n.Provider != x.Provider && !ownPost) {
			protected[x.ID] = true
			conflicts = append(conflicts, x.ID)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("库 %s 已变化或提交结果不确定，保留 ID %s", db.Store.Path, strings.Join(conflicts, ", "))
	}
	return nil
}

func verifyStoreBackup(ctx context.Context, b *batch, index int) error {
	db := b.plan.Stores[index]
	path := backupPath(b.dir, "db", index)
	err := func() error {
		dir, err := os.OpenRoot(b.dir)
		if err != nil {
			return err
		}
		defer dir.Close()
		file, err := openJournalFile(dir, filepath.Base(path), os.O_RDONLY)
		if err != nil {
			return err
		}
		defer file.Close()
		backup, _, err := readThreads(ctx, path, b.plan.Target)
		if err != nil {
			return err
		}
		return compareThreadSnapshots(db.Rows, backup)
	}()
	if err != nil {
		return fmt.Errorf("库备份核验失败 %s: %w", db.Store.Path, err)
	}
	return nil
}

func verifyStorePoststate(p *plan, db storePlan, rows []Thread) error {
	if len(rows) != len(db.Rows) {
		return fmt.Errorf("线程清单已变化 %s", db.Store.Path)
	}
	for i, original := range db.Rows {
		if db.Selected && !p.Blocked[original.ID] {
			original.Provider = p.Target
		}
		if original != rows[i] {
			return fmt.Errorf("库未到达预期后态 %s · %s", db.Store.Path, original.ID)
		}
	}
	return nil
}

func verifyRecordedRollouts(ctx context.Context, b *batch) error {
	p := b.plan
	for i := range p.Logs {
		l := &p.Logs[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.Action == "update" {
			if i > b.step.LastLog {
				return errors.New("日志尚未执行")
			}
			l.run = &rolloutRun{}
			backup := backupPath(b.dir, "log", i)
			if err := verifyAppliedRollout(ctx, *l, backup); err != nil {
				return fmt.Errorf("%s：%w", l.ID, err)
			}
			if err := inspectUndoRollout(ctx, *l, backup, false); err != nil {
				return fmt.Errorf("%s：%w", l.ID, err)
			}
		} else if l.BeforeHash != "" {
			if err := verifyRollout(ctx, *l, false); err != nil {
				return err
			}
		}
	}
	return checkReferences(p, true)
}

type batchDiskState struct {
	stamps       []string
	pending      bool
	unattributed int
}

func inspectBatchDisk(ctx context.Context, b *batch) (batchDiskState, error) {
	p := b.plan
	state := batchDiskState{stamps: make([]string, len(p.Stores)), unattributed: -1}
	for i, db := range p.Stores {
		if db.Selected {
			if err := verifyStoreBackup(ctx, b, i); err != nil {
				return state, err
			}
		}
		stamp, err := dbStamp(db.Store)
		if err != nil {
			return state, err
		}
		state.stamps[i] = stamp
		rows, _, err := readThreads(ctx, db.Store.Path, p.Target)
		if err != nil {
			return state, err
		}
		before := compareThreadSnapshots(db.Rows, rows) == nil
		afterErr := verifyStorePoststate(p, db, rows)
		if afterErr == nil && !before {
			if i > b.step.LastDB {
				return state, fmt.Errorf("未执行的库出现新的写入 %s", db.Store.Path)
			}
			if recorded := b.step.DBResults[i].Stamp; recorded != "" && stamp != recorded {
				return state, fmt.Errorf("提交后库出现新的写入 %s", db.Store.Path)
			}
			if i > b.step.CommittedDB {
				state.unattributed = i
			}
			continue
		}
		if !before || (afterErr != nil && i <= b.step.CommittedDB) {
			return state, afterErr
		}
		expectedStamp := db.Stamp
		if recorded := b.step.DBResults[i].Stamp; recorded != "" {
			expectedStamp = recorded
		}
		if stamp != expectedStamp {
			return state, fmt.Errorf("库出现新的写入 %s", db.Store.Path)
		}
		state.pending = state.pending || afterErr != nil
	}
	if err := verifyRecordedRollouts(ctx, b); err != nil {
		return state, err
	}
	return state, checkStamps(p, state.stamps)
}

func (m *Manager) verifyResumeScope(ctx context.Context, p *plan) (Discovery, error) {
	d, err := m.findScope(ctx, p.Profile)
	if err != nil {
		return d, err
	}
	if d.ConfigFingerprint != p.ConfigHash {
		return d, errors.New("本批使用的 Codex 配置已变化")
	}
	previous := p.allStores()
	for _, current := range d.Stores {
		if len(current.Uses) > 0 && !slices.ContainsFunc(previous, func(old Store) bool { return current.Identity == old.Identity }) {
			return d, fmt.Errorf("发现不在本批范围内的在用库 %s", current.Path)
		}
	}
	for _, store := range previous {
		if !samePath(store.Home, d.Home) {
			return d, fmt.Errorf("本批使用的 Codex home 已变化 %s", store.Home)
		}
		for _, use := range store.Uses {
			if use.configFingerprint == "" {
				return d, fmt.Errorf("无法重新核对客户端 %s 的配置凭证 %s", use.Client, store.Path)
			}
		}
	}
	d, err = retainObserved(d, Discovery{Home: d.Home, Stores: previous})
	if err != nil {
		return d, err
	}
	for _, db := range p.Stores {
		i := slices.IndexFunc(d.Stores, func(s Store) bool { return s.Identity == db.Store.Identity })
		if i < 0 || !samePath(d.Stores[i].Path, db.Store.Path) || d.Stores[i].ConflictingAliases {
			return d, fmt.Errorf("本批库已不在原作用范围 %s", db.Store.Path)
		}
		if db.Selected && storeTarget(d, d.Stores[i]) != p.Target {
			return d, fmt.Errorf("本批库的目标 provider 已变化 %s", db.Store.Path)
		}
	}
	d.Target = p.Target
	return d, nil
}

func batchReport(b *batch, d Discovery, unattributed int) Report {
	p := b.plan
	r := Report{BatchID: b.step.ID, Discovery: d, Logs: LogSummary{Skipped: map[string]int{}}}
	for _, db := range p.Stores {
		if !db.Selected {
			continue
		}
		s := StoreReport{Store: db.Store}
		for _, row := range db.Rows {
			if row.Provider != p.Target {
				s.Pending++
			}
		}
		r.Stores = append(r.Stores, s)
	}
	summarize(p, &r)
	for i, db := range p.Stores {
		if !db.Selected || i > b.step.LastDB {
			continue
		}
		for j := range r.Stores {
			s := &r.Stores[j]
			if s.Identity != db.Store.Identity {
				continue
			}
			if b.step.ownsDB(i) {
				s.Updated = s.Expected
			} else if s.Expected > 0 && (i == unattributed || b.step.DBResults[i].Unattributed) {
				s.Message = fmt.Sprintf("已核对 %d 行达到目标，提交来源待核实", s.Expected)
			}
		}
	}
	return r
}

// Resume 仅续做数据库阶段，日志必须都已处于本批可核验的后态。
func (m *Manager) Resume(ctx context.Context, id string) (Report, error) {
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
	d, err := m.verifyResumeScope(ctx, b.plan)
	if err != nil {
		return Report{}, err
	}
	if err := m.guard(ctx, b.plan); err != nil {
		return Report{}, err
	}
	var paths []string
	for _, db := range b.plan.Stores {
		paths = append(paths, db.Store.Path)
	}
	busy, err := m.wait(ctx, paths)
	if err != nil {
		return Report{}, err
	}
	if len(busy) != 0 {
		return Report{}, errors.New("Codex 正在回填索引，请稍后再继续本批次")
	}
	state, err := inspectBatchDisk(ctx, b)
	if err != nil {
		return Report{}, err
	}
	if !state.pending {
		return Report{}, errors.New("所有库已达到预期后态，请核验并完成批次")
	}
	if err := m.guard(ctx, b.plan); err != nil {
		return Report{}, err
	}
	if _, err := m.verifyResumeScope(ctx, b.plan); err != nil {
		return Report{}, err
	}
	if state.unattributed >= 0 {
		i := state.unattributed
		b.step.recordDB(i, dbResult{Stamp: state.stamps[i], Unattributed: true})
		if err := b.save(); err != nil {
			return Report{}, err
		}
	}
	r := batchReport(b, d, state.unattributed)
	err = m.watchClients(ctx, b.plan, func(ctx context.Context) error {
		if err := m.commitStores(ctx, b, &r, state.stamps); err != nil {
			return err
		}
		if err := m.verifySync(ctx, b, &r, state.stamps, true); err != nil {
			return err
		}
		if _, err := m.verifyResumeScope(ctx, b.plan); err != nil {
			return err
		}
		return m.guard(ctx, b.plan)
	})
	if err != nil {
		b.step.State, b.step.Message = "interrupted", err.Error()
		r.State, r.Message = "interrupted", errors.Join(err, b.save()).Error()
		return r, nil
	}
	b.step.State, b.step.Message = "complete", ""
	if err = b.save(); err != nil {
		r.State, r.Message = "interrupted", err.Error()
	}
	return r, nil
}

func (m *Manager) Finish(ctx context.Context, id string) (Report, error) {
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
	if err = m.guard(ctx, b.plan); err != nil {
		return Report{}, err
	}
	state, err := inspectBatchDisk(ctx, b)
	if err != nil {
		return Report{}, err
	}
	if state.pending {
		return Report{}, errors.New("部分库尚未达到预期后态")
	}
	r := batchReport(b, Discovery{Target: b.plan.Target}, state.unattributed)
	if err := verifySettledStores(ctx, b, &r, state.stamps); err != nil {
		return Report{}, err
	}
	if err = m.guard(ctx, b.plan); err != nil {
		return Report{}, err
	}
	b.step.State, b.step.Message = "complete", ""
	if err = b.save(); err != nil {
		return Report{}, err
	}
	if r.State == "complete" {
		r.State = "verified"
	}
	r.Message = "已核对数据库与日志的预期后态，本批记录已完成。"
	return r, nil
}

// 旧批次或已升级的客户端没有可沿用的版本凭证。用户在客户端运行时
// 核对批次，退出后仅对相同 home 和库身份沿用这次观察。核对不写批次。
func (m *Manager) refreshRecoveryWriters(ctx context.Context, b *batch) error {
	var needsProof bool
	for i, l := range b.plan.Logs {
		if i <= b.step.LastLog && l.Action == "update" && checkWriterBinaries(l.Writers) != nil {
			needsProof = true
			break
		}
	}
	if !needsProof {
		return nil
	}
	d, err := m.findScope(ctx, b.plan.Profile)
	if err != nil {
		return fmt.Errorf("无法重新观察客户端发布协议：%w", err)
	}
	if m.recoveryID == b.step.ID && samePath(d.Home, m.recoveryScope.Home) && d.ConfigFingerprint == m.recoveryScope.ConfigFingerprint {
		d, err = retainObserved(d, m.recoveryScope)
		if err != nil {
			return err
		}
	}
	m.recoveryScope, m.recoveryID = d, b.step.ID
	var clients []writerBinary
	for _, s := range d.Stores {
		clients = mergeWriterBinaries(clients, s.writers)
	}
	if checkWriterBinaries(clients) != nil {
		return nil
	}
	for _, db := range b.plan.Stores {
		if !db.Selected {
			continue
		}
		if !slices.ContainsFunc(d.Stores, func(s Store) bool {
			return s.Identity == db.Store.Identity && samePath(s.Path, db.Store.Path) && samePath(s.Home, db.Store.Home) && len(s.writers) > 0
		}) {
			return nil
		}
	}
	for i := range b.plan.Logs {
		l := &b.plan.Logs[i]
		if l.Action == "update" && samePath(l.Home, d.Home) {
			l.Writers = clients
		}
	}
	return nil
}
