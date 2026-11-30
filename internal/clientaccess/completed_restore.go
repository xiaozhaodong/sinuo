package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sinuo/internal/codexhistory"
)

type restoreHistory interface {
	RestoreLinkedSnapshot(context.Context, string, bool, bool) (codexhistory.Report, error)
	UndoLinkedRestore(context.Context, string) error
}

func (m *Manager) restoreSwitch(ctx context.Context, s *state, in Input, forwardWrites map[string]configFile) (Result, error) {
	t := s.LastSwitch
	if t == nil || t.ID != in.Token || s.Active != nil {
		return Result{}, errors.New("可还原的批次已变化，请刷新状态")
	}
	if err := m.history.Guard(ctx, scope(t)); err != nil {
		return Result{}, err
	}
	history, ok := m.history.(restoreHistory)
	if t.HistoryAttempt && !ok {
		return Result{}, errors.New("历史还原服务未就绪")
	}
	var snap accessSnapshot
	if err := m.loadRecord(m.snapshotDir(t), "before.json", &snap); err != nil {
		return Result{}, err
	}
	current, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	work := restoreSwitchRequest{state: s, transaction: t, input: in, history: history, snapshot: snap, listener: current, forwardWrites: forwardWrites}
	if in.Action == "undoRestore" {
		return m.undoCompletedRestore(ctx, work)
	}
	plan, err := m.previewCompletedRestore(ctx, work)
	if err != nil {
		return Result{}, err
	}
	if in.Action == "previewRestore" {
		return plan.result, nil
	}
	return m.executeCompletedRestore(ctx, work, plan)
}

type restoreSwitchRequest struct {
	state         *state
	transaction   *transaction
	input         Input
	history       restoreHistory
	snapshot      accessSnapshot
	listener      Listener
	forwardWrites map[string]configFile
}

type completedRestorePlan struct {
	images      []configImage
	changedURLs []string
	result      Result
}

func (m *Manager) previewCompletedRestore(ctx context.Context, work restoreSwitchRequest) (completedRestorePlan, error) {
	s, t, in, history, snap, current := work.state, work.transaction, work.input, work.history, work.snapshot, work.listener
	if s.RestoreStarted {
		return completedRestorePlan{}, errors.New("请先撤回上次还原")
	}
	if in.Action == "restoreCompleted" {
		if err := verifyListenerForRestore(current, t); err != nil {
			return completedRestorePlan{}, err
		}
		if t.ListenerAttempt && snap.Listener.Initialized && !current.Initialized && snap.ListenerAccessHash == "" {
			return completedRestorePlan{}, errors.New("快照缺少原密钥摘要，无法在未初始化状态下恢复旧入口")
		}
	}
	images, err := snap.restoreFiles(t)
	if err != nil {
		return completedRestorePlan{}, err
	}
	var restoreChangedURLs []string
	if !t.ListenerAttempt {
		restoreChangedURLs, err = collectBatchLocalSubscriptionURLs(images, t, nil)
		if err != nil {
			return completedRestorePlan{}, err
		}
		if err := m.verifyLocalSubscriptionURLs(ctx, current, restoreChangedURLs); err != nil {
			return completedRestorePlan{}, err
		}
	}
	h := codexhistory.Report{RestoreCase: "A", State: "restorePreview", BatchID: t.ID}
	if t.HistoryAttempt {
		h, err = history.RestoreLinkedSnapshot(ctx, t.ID, false, false)
		if err != nil {
			return completedRestorePlan{}, err
		}
	}
	configPaths := make([]string, 0, len(images))
	for _, img := range images {
		configPaths = append(configPaths, img.Path)
	}
	result := Result{
		State:              "restorePreview",
		Linked:             s.linked(),
		Operation:          t.Operation,
		CurrentProvider:    t.Target,
		Target:             t.FromProvider,
		History:            &h,
		BatchID:            t.ID,
		Listener:           current,
		RestoreConfigPaths: configPaths,
		Message:            fmt.Sprintf("情况 %s · %d 个会话文件 · %d 个线程（含 %d 个新线程） · %d 份配置", h.RestoreCase, h.Files, h.Unique, h.NewThreads, len(images)),
	}
	if in.Action == "previewRestore" {
		if err := verifyListenerForRestore(current, t); err != nil {
			return completedRestorePlan{}, err
		}
		if len(images) > 0 {
			result.Message += "。配置将整体恢复到切换前，覆盖此后的编辑。可撤回本次还原。"
		}
		for _, img := range images {
			h.RestoreScope = append(h.RestoreScope, img.Path)
		}
	}
	return completedRestorePlan{images: images, changedURLs: restoreChangedURLs, result: result}, nil
}

func (m *Manager) executeCompletedRestore(ctx context.Context, work restoreSwitchRequest, plan completedRestorePlan) (out Result, retErr error) {
	s, t, in, history, current := work.state, work.transaction, work.input, work.history, work.listener
	images := plan.images
	h := plan.result.History
	captured, err := m.captureAccess(t, s, current, images, "before-restore.json")
	if err != nil {
		return Result{}, err
	}
	s.RestoreStarted = true
	s.RestoreHistory = t.HistoryAttempt
	if err = m.save(s); err != nil {
		return Result{}, err
	}
	// 还原本身也有前态。失败时恢复本轮已经动过的配置、监听及历史；
	// 注意若外层事务因失败退回未完成，且自动撤回也未全部撤净，s.RestoreStarted 会保留以便重试或人工撤回；
	// 若自动撤回本身成功，undoRestore 内部已重置 s.RestoreStarted = false。
	forwardWrites := make(map[string]configFile, len(images))
	defer func() {
		if retErr != nil {
			_, undoErr := m.restoreSwitch(context.WithoutCancel(ctx), s, Input{Action: "undoRestore", Token: t.ID, Profile: in.Profile}, forwardWrites)
			retErr = errors.Join(retErr, undoErr)
		}
	}()
	if t.HistoryAttempt {
		*h, err = history.RestoreLinkedSnapshot(ctx, t.ID, true, false)
		if err != nil {
			return Result{}, err
		}
	}
	if err := m.writeForwardRestore(ctx, forwardConfigRestore{images: images, captured: captured, written: forwardWrites, history: h}); err != nil {
		return Result{}, err
	}
	calledRestore, err := m.restoreForwardListener(ctx, work)
	if err != nil {
		return Result{}, err
	}
	return m.finishForwardRestore(ctx, work, plan, calledRestore)
}

type forwardConfigRestore struct {
	images   []configImage
	captured map[string]configFile
	written  map[string]configFile
	history  *codexhistory.Report
}

func (m *Manager) writeForwardRestore(ctx context.Context, work forwardConfigRestore) error {
	images, captured, forwardWrites, h := work.images, work.captured, work.written, work.history
	start := time.Now()
	m.configProgress("写配置", 0, len(images))
	for i, img := range images {
		expected := captured[img.Path]
		written, writeErr := m.writeConfigImage(ctx, img, &expected)
		if written != nil {
			forwardWrites[img.Path] = *written
		}
		if writeErr != nil {
			return writeErr
		}
		m.configProgress("写配置", i+1, len(images))
	}
	recordAccessStage(h, "写配置", start)
	return nil
}

func (m *Manager) restoreForwardListener(ctx context.Context, work restoreSwitchRequest) (bool, error) {
	t, snap, current := work.transaction, work.snapshot, work.listener
	calledRestore := false
	if t.ListenerAttempt && listenerNeedsRestore(current, snap.Listener, snap.ListenerAccessHash) {
		calledRestore = true
		targetListener := snap.Listener
		targetListener.AccessHash = snap.ListenerAccessHash
		expectedCurrentHash := t.ExpectedAccessHash
		if expectedCurrentHash == "" {
			expectedCurrentHash = current.AccessHash
		}
		if err := m.restoreEndpoint(ctx, targetListener, current.Revision, expectedCurrentHash); err != nil {
			return false, err
		}
	}
	return calledRestore, nil
}

func (m *Manager) finishForwardRestore(ctx context.Context, work restoreSwitchRequest, plan completedRestorePlan, calledRestore bool) (Result, error) {
	s, t, snap := work.state, work.transaction, work.snapshot
	result := plan.result
	h := result.History
	if err := restoreAccessBaseline(s, snap); err != nil {
		return Result{}, err
	}
	checkStart := time.Now()
	m.configProgress("检查", 0, 1)
	status, err := m.status(ctx, s, t.Intent.RequestedProfile)
	if err != nil {
		return Result{}, err
	}
	if err := m.verifyForwardRestore(ctx, work, forwardRestoreCheck{calledRestore: calledRestore, listener: status.Listener, changedURLs: plan.changedURLs}); err != nil {
		return Result{}, err
	}
	result.Listener, result.CurrentProvider, result.Profile = status.Listener, status.CurrentProvider, status.Profile
	result.Managed, result.Since, result.Issues = status.Managed, status.Since, status.Issues
	recordAccessStage(h, "检查", checkStart)
	m.configProgress("检查", 1, 1)
	s.RestoreDone = true
	if err = m.save(s); err != nil {
		return Result{}, err
	}
	result.State = "rolledBack"
	result.Message = "已还原。" + result.Message
	result.LastSwitch = t.ID
	result.LastSwitchSummary = t.summary()
	result.CanUndoRestore = true
	m.last = nil
	m.lastToken = ""
	return result, nil
}

type forwardRestoreCheck struct {
	calledRestore bool
	listener      Listener
	changedURLs   []string
}

func (m *Manager) verifyForwardRestore(ctx context.Context, work restoreSwitchRequest, check forwardRestoreCheck) error {
	t, snap, current := work.transaction, work.snapshot, work.listener
	listener, calledRestore, restoreChangedURLs := check.listener, check.calledRestore, check.changedURLs
	var beforeRestore accessSnapshot
	if readErr := m.loadRecord(m.snapshotDir(t), "before-restore.json", &beforeRestore); readErr != nil {
		return readErr
	}
	if t.ListenerAttempt {
		if err := verifyPostRestoreListener(listener, current, snap.Listener, snap.ListenerAccessHash, calledRestore); err != nil {
			return err
		}
		beforeRestore.HasRestoredState = true
		beforeRestore.RestoredRevision = listener.Revision
		beforeRestore.RestoredAccessHash = listener.AccessHash
		if writeErr := codexhistory.WritePrivateRecord(m.snapshotDir(t), "before-restore.json", &beforeRestore); writeErr != nil {
			return writeErr
		}
	} else if err := m.verifyLocalSubscriptionURLs(ctx, listener, restoreChangedURLs); err != nil {
		return err
	}
	return nil
}
