package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"sinuo/internal/codexhistory"
)

type undoRestorePlan struct {
	snapshot    accessSnapshot
	images      []configImage
	previous    []undoConfigWrite
	changedURLs []string
}

func (m *Manager) undoCompletedRestore(ctx context.Context, work restoreSwitchRequest) (Result, error) {
	plan, err := m.planUndoRestore(ctx, work)
	if err != nil {
		return Result{}, err
	}
	if err := m.undoRestoredHistory(ctx, work); err != nil {
		return Result{}, err
	}
	writes, err := m.writeUndoRestore(ctx, work.listener, plan)
	if err != nil {
		return Result{}, err
	}
	if err := m.verifyUndoRestore(ctx, work, plan, writes); err != nil {
		return Result{}, err
	}
	s := work.state
	s.RestoreDone, s.RestoreStarted, s.RestoreHistory, s.UndoStarted = false, false, false, false
	if err := m.save(s); err != nil {
		return Result{}, err
	}
	return m.status(ctx, s, work.input.Profile)
}

func (m *Manager) planUndoRestore(ctx context.Context, work restoreSwitchRequest) (undoRestorePlan, error) {
	s, t, snap, current, forwardWrites := work.state, work.transaction, work.snapshot, work.listener, work.forwardWrites
	if !s.RestoreStarted {
		return undoRestorePlan{}, errors.New("没有可撤回的还原")
	}
	var now accessSnapshot
	if err := m.loadRecord(m.snapshotDir(t), "before-restore.json", &now); err != nil {
		return undoRestorePlan{}, err
	}
	if err := verifyListenerForUndoRestore(current, snap, now, t, s.RestoreDone, s.UndoStarted); err != nil {
		return undoRestorePlan{}, err
	}
	if t.ListenerAttempt && now.Listener.Initialized && !current.Initialized && now.ListenerAccessHash == "" {
		return undoRestorePlan{}, errors.New("快照缺少原密钥摘要，无法在未初始化状态下撤回还原")
	}
	images, err := now.restoreFiles(t)
	if err != nil {
		return undoRestorePlan{}, err
	}
	// 自动撤回只处理本轮正向还原实际提交的文件。显式撤回沿用快照范围。
	if forwardWrites != nil {
		images = slices.DeleteFunc(images, func(img configImage) bool {
			_, written := forwardWrites[img.Path]
			return !written
		})
	}
	var undoChangedURLs []string
	if !t.ListenerAttempt {
		undoChangedURLs, err = collectBatchLocalSubscriptionURLs(images, t, snap.Files)
		if err != nil {
			return undoRestorePlan{}, err
		}
		if err := m.verifyLocalSubscriptionURLs(ctx, current, undoChangedURLs); err != nil {
			return undoRestorePlan{}, err
		}
	}
	previous, err := readPreUndoImages(images, forwardWrites)
	if err != nil {
		return undoRestorePlan{}, err
	}
	return undoRestorePlan{snapshot: now, images: images, previous: previous, changedURLs: undoChangedURLs}, nil
}

func readPreUndoImages(images []configImage, forwardWrites map[string]configFile) ([]undoConfigWrite, error) {
	// 记录撤回前现场配置镜像，若后续恢复监听失败则收回已写回的配置文件，避免留下半恢复状态。
	preUndo := make([]undoConfigWrite, 0, len(images))
	for _, img := range images {
		f, raw, readErr := img.read()
		if readErr != nil {
			return nil, readErr
		}
		if written, ok := forwardWrites[img.Path]; ok {
			if f.Identity != written.Identity || f.Digest != written.Digest {
				return nil, fmt.Errorf("配置 %s 在还原后已由其他程序修改，已保留现场文件", img.Path)
			}
			f = written
		}
		preUndo = append(preUndo, undoConfigWrite{
			previous: configImage{Path: img.Path, Target: img.Target, Raw: raw, Exists: f.Identity != ""},
			written:  f,
		})
	}
	return preUndo, nil
}

func (m *Manager) undoRestoredHistory(ctx context.Context, work restoreSwitchRequest) error {
	s, t, history := work.state, work.transaction, work.history
	// 任何写动作前先持久化 UndoStarted=true，确保重试期间快照备份与调度受保护。
	if !s.UndoStarted {
		s.UndoStarted = true
		if err := m.save(s); err != nil {
			return err
		}
	}
	if t.HistoryAttempt && s.RestoreHistory {
		if err := history.UndoLinkedRestore(ctx, t.ID); err != nil && !errors.Is(err, codexhistory.ErrNoRestoreSnapshot) {
			return err
		}
	}
	s.RestoreHistory = false
	if err := m.save(s); err != nil {
		return err
	}
	return nil
}

func (m *Manager) writeUndoRestore(ctx context.Context, current Listener, plan undoRestorePlan) ([]undoConfigWrite, error) {
	images, preUndo := plan.images, plan.previous
	writes := make([]undoConfigWrite, 0, len(images))
	for i, img := range images {
		before := preUndo[i]
		written, writeErr := m.writeConfigImage(ctx, img, &before.written)
		if written != nil {
			writes = append(writes, undoConfigWrite{previous: before.previous, written: *written})
		}
		if writeErr != nil {
			rbErr := m.rollbackUndoConfigs(ctx, current, writes)
			return nil, errors.Join(writeErr, rbErr)
		}
	}
	return writes, nil
}

func (m *Manager) verifyUndoRestore(ctx context.Context, work restoreSwitchRequest, plan undoRestorePlan, writes []undoConfigWrite) error {
	s, t, current := work.state, work.transaction, work.listener
	now, undoChangedURLs := plan.snapshot, plan.changedURLs
	calledRestore := false
	if t.ListenerAttempt && listenerNeedsRestore(current, now.Listener, now.ListenerAccessHash) {
		calledRestore = true
		targetListener := now.Listener
		targetListener.AccessHash = now.ListenerAccessHash
		if err := m.restoreEndpoint(ctx, targetListener, current.Revision, current.AccessHash); err != nil {
			rbErr := m.rollbackUndoConfigs(ctx, current, writes)
			return errors.Join(err, rbErr)
		}
	}
	if t.ListenerAttempt {
		afterUndo, snapErr := m.endpoint.Snapshot(ctx)
		if snapErr != nil {
			rbErr := m.rollbackUndoConfigs(ctx, current, writes)
			return errors.Join(snapErr, rbErr)
		}
		if err := verifyPostRestoreListener(afterUndo, current, now.Listener, now.ListenerAccessHash, calledRestore); err != nil {
			rbErr := m.rollbackUndoConfigs(ctx, afterUndo, writes)
			return errors.Join(err, rbErr)
		}
		if err := restoreAccessBaseline(s, now); err != nil {
			return err
		}
		t.ExpectedRevision = afterUndo.Revision
		t.ExpectedAccessHash = afterUndo.AccessHash
	} else {
		afterUndo, snapErr := m.endpoint.Snapshot(ctx)
		if snapErr != nil {
			rbErr := m.rollbackUndoConfigs(ctx, current, writes)
			return errors.Join(snapErr, rbErr)
		}
		if err := m.verifyLocalSubscriptionURLs(ctx, afterUndo, undoChangedURLs); err != nil {
			rbErr := m.rollbackUndoConfigs(ctx, afterUndo, writes)
			return errors.Join(err, rbErr)
		}
		if err := restoreAccessBaseline(s, now); err != nil {
			return err
		}
	}
	return nil
}

type undoConfigWrite struct {
	previous configImage
	written  configFile
}

func (m *Manager) rollbackUndoConfigs(ctx context.Context, listener Listener, writes []undoConfigWrite) error {
	var errs []error
	for j := len(writes) - 1; j >= 0; j-- {
		write := writes[j]
		img := write.previous
		urls, err := collectBatchLocalSubscriptionURLs([]configImage{img}, nil, nil)
		if err == nil {
			err = m.verifyLocalSubscriptionURLs(ctx, listener, urls)
		}
		if err == nil {
			err = m.putConfigImageExpected(context.WithoutCancel(ctx), img, &write.written)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
