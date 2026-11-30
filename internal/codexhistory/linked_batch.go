package codexhistory

import (
	"context"
	"errors"
	"os"
)

func (m *Manager) ExecuteLinked(ctx context.Context, id string, previous LinkedPreview) (Report, error) {
	if !isBatchID(id) || previous.Fingerprint == "" {
		return Report{}, errors.New("无效的客户端接入批次或预览")
	}
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	if len(previous.StoreIDs) != 0 {
		unlock, err := m.lock(ctx)
		if err != nil {
			return Report{}, err
		}
		defer unlock()
	}
	b, err := m.openOwnedBatch(id, true)
	if err == nil {
		if b.step.LinkedFingerprint != previous.Fingerprint || b.plan.Target != previous.Target {
			return Report{}, errors.New("本批次已与另一份客户端接入预览关联")
		}
		return inspectLinkedBatch(ctx, b)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Report{}, err
	}
	if err := m.ensureNoUnfinished(); err != nil {
		return Report{}, err
	}
	if len(previous.StoreIDs) > 0 {
		if err := m.prune(); err != nil {
			return Report{}, err
		}
	}
	fresh, p, err := m.prepareLinked(ctx, previous)
	if err != nil {
		return Report{}, err
	}
	recheck := func(ctx context.Context) (Discovery, error) {
		d, err := m.recheckLinkedScope(ctx, fresh)
		if err == nil && d.ConfigFingerprint != p.ConfigHash {
			err = ErrLinkedPreviewChanged
		}
		return d, err
	}
	return m.executePlan(ctx, p, fresh.Report.Discovery, fresh.Target, recheck, func(p *plan) (*batch, error) {
		return m.newBatchWithLink(p, id, fresh.Fingerprint)
	})
}

// LinkedBatchState 返回联动历史批次的持久化状态与收尾标记，不做快照内容重扫。
func (m *Manager) LinkedBatchState(id string) (state string, finished bool, err error) {
	b, err := m.openOwnedBatch(id, true)
	if err != nil {
		return "", false, err
	}
	return b.step.State, b.step.finished(), nil
}

// InspectLinked 只对账，不续做历史写入，也不放行其它入口恢复本批。
func (m *Manager) InspectLinked(ctx context.Context, id string) (Report, error) {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	b, err := m.openOwnedBatch(id, true)
	if err != nil {
		return Report{}, err
	}
	return inspectLinkedBatch(ctx, b)
}

func inspectLinkedBatch(ctx context.Context, b *batch) (Report, error) {
	if b.step.State != "complete" {
		return Report{State: b.step.State, BatchID: b.step.ID, Message: b.step.Message}, nil
	}
	r := batchReport(b, Discovery{Target: b.plan.Target}, -1)
	if b.plan.Version == 2 {
		if err := checkSnapshot(ctx, b, &r, nil); err != nil {
			return Report{State: "conflict", BatchID: b.step.ID, Message: err.Error()}, nil
		}
		for i := range r.Stores {
			r.Stores[i].Updated = r.Stores[i].Expected
		}
		r.State = "complete"
		return r, nil
	}
	state, err := inspectBatchDisk(ctx, b)
	if err != nil {
		return Report{State: "conflict", BatchID: b.step.ID, Message: err.Error()}, nil
	}
	if state.pending || state.unattributed >= 0 {
		return Report{State: "conflict", BatchID: b.step.ID, Message: "本批会话后态尚未全部核实"}, nil
	}
	if err := verifySettledStores(ctx, b, &r, state.stamps); err != nil {
		return Report{State: "conflict", BatchID: b.step.ID, Message: err.Error()}, nil
	}
	return r, nil
}

// RollbackLinked 在外层提交前按本批原值有条件撤回。
func (m *Manager) RollbackLinked(ctx context.Context, id string) (Report, error) {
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
	b, err := m.openOwnedBatch(id, true)
	if err != nil {
		return Report{}, err
	}
	if b.step.State == "rolledBack" {
		return Report{State: "rolledBack", BatchID: id}, nil
	}
	if (b.step.State == "complete" || b.step.State == "applied") && b.plan.Version == 2 {
		return m.restoreCompleted(ctx, b, true, false)
	}
	if err := m.rollback(ctx, b); err != nil {
		return Report{State: "conflict", BatchID: id, Message: err.Error()}, nil
	}
	return Report{State: "rolledBack", BatchID: id, Message: "已核对并撤回本批写入。"}, nil
}

// FinalizeLinked 只释放历史备份的保留标记，外层持久化结果后调用。
func (m *Manager) FinalizeLinked(ctx context.Context, id string) error {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return err
	}
	defer done()
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := m.openOwnedBatch(id, true)
	if err != nil {
		return err
	}
	if b.step.LinkedFinalized {
		return nil
	}
	if b.step.State != "complete" && b.step.State != "rolledBack" {
		return errors.New("客户端接入的历史批次尚未核验或撤回")
	}
	b.step.LinkedFinalized = true
	return b.save()
}

// DiscardLinked 由接入事务在新切换已提交或用户确认清理后调用。
func (m *Manager) DiscardLinked(ctx context.Context, id string) error {
	return m.discardSnapshot(ctx, id, true)
}

func (m *Manager) DiscardManual(ctx context.Context, id string) error {
	return m.discardSnapshot(ctx, id, false)
}

func (m *Manager) discardSnapshot(ctx context.Context, id string, linked bool) error {
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := m.openOwnedBatch(id, linked)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.plan.Version != 2 || !b.step.finished() {
		return errors.New("仅可清理已完成的快照批次")
	}
	return DiscardSnapshotDir(m.root, id)
}

func DiscardSnapshotDir(dir, id string) error {
	if !isBatchID(id) {
		return errors.New("快照批次标识无效")
	}
	root, err := privateDir(dir, false)
	if err != nil {
		return err
	}
	defer root.Close()
	child, err := openJournalChild(root, id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := child.Close(); err != nil {
		return err
	}
	if err := root.RemoveAll(id); err != nil {
		return err
	}
	return syncHistoryBackupDirectory(root.Name())
}
