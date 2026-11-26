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
	if b.step.LinkedFinalized {
		return Report{}, errors.New("客户端接入批次已确认完成")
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
