package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"os"

	"sinuo/internal/codexhistory"
)

// keepRestoreCurrent 在还原或撤回中断后（例如外部已合法轮换密钥 C）核对关联历史批次与现场配置，
// 收尾未完成历史并仅精确清理已确认吊销的本机订阅地址字段（保留无关用户编辑）后才解除恢复中门禁，同时保留原备份目录。
func (m *Manager) keepRestoreCurrent(ctx context.Context, s *state, in Input) (Result, error) {
	if s.LastSwitch == nil || s.LastSwitch.ID != in.Token || s.Active != nil || !s.restoreIncomplete() {
		return Result{}, errors.New("当前没有处于未完成还原或撤回的快照")
	}
	t := s.LastSwitch
	if err := m.history.Guard(ctx, scope(t)); err != nil {
		return Result{}, err
	}
	if t.HistoryAttempt {
		if err := m.finishKeptHistory(ctx, t); err != nil {
			return Result{}, err
		}
	}
	current, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	var snap, now accessSnapshot
	if err := m.loadRecord(m.snapshotDir(t), "before.json", &snap); err != nil {
		return Result{}, fmt.Errorf("读取切换前快照失败，无法解除恢复锁定: %w", err)
	}
	if err := m.loadRecord(m.snapshotDir(t), "before-restore.json", &now); err != nil {
		return Result{}, fmt.Errorf("读取还原前快照失败，无法解除恢复锁定: %w", err)
	}
	snapImgs, err := snap.restoreFiles(t)
	if err != nil {
		return Result{}, err
	}
	nowImgs, err := now.restoreFiles(t)
	if err != nil {
		return Result{}, err
	}
	nowByPath := make(map[string]configImage, len(nowImgs))
	for _, img := range nowImgs {
		nowByPath[img.Path] = img
	}
	configs := keptRestoreConfigs{images: snapImgs, restored: nowByPath, undoStarted: s.UndoStarted}
	if err := m.cleanKeptRestoreConfigs(ctx, t, current, configs); err != nil {
		return Result{}, err
	}
	if err := m.syncKeptAccessBaseline(ctx, s, t, current, snap, now, snapImgs, nowByPath); err != nil {
		return Result{}, err
	}
	s.RestoreStarted, s.RestoreDone, s.RestoreHistory, s.UndoStarted = false, false, false, false
	if err := m.save(s); err != nil {
		return Result{}, err
	}
	res, err := m.status(ctx, s, in.Profile)
	if err != nil {
		return Result{}, err
	}
	res.Message = "已核对历史并保留当前订阅入口与现场配置，解除恢复中锁定（备份快照仍保留）。"
	return res, nil
}

func (m *Manager) finishKeptHistory(ctx context.Context, t *transaction) error {
	type linkedStateReader interface {
		LinkedBatchState(string) (string, bool, error)
	}
	if reader, ok := m.history.(linkedStateReader); ok {
		hState, finished, err := reader.LinkedBatchState(t.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && hState == "restoring" {
			hist, ok := m.history.(restoreHistory)
			if !ok {
				return errors.New("历史还原服务未就绪，无法收尾中断的会话历史还原")
			}
			if undoErr := hist.UndoLinkedRestore(ctx, t.ID); undoErr != nil && !errors.Is(undoErr, codexhistory.ErrNoRestoreSnapshot) {
				return fmt.Errorf("收尾中断的会话历史还原失败: %w", undoErr)
			}
			hState, finished, err = reader.LinkedBatchState(t.ID)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err == nil && !finished {
			return fmt.Errorf("关联会话历史批次仍处于未完成状态（%s），无法解除恢复锁定", hState)
		}
	}
	return nil
}

type keptRestoreConfigs struct {
	images      []configImage
	restored    map[string]configImage
	undoStarted bool
}

func (m *Manager) cleanKeptRestoreConfigs(ctx context.Context, t *transaction, current Listener, configs keptRestoreConfigs) error {
	snapImgs, nowByPath := configs.images, configs.restored
	for _, img := range snapImgs {
		cur, raw, err := img.read()
		if err != nil {
			return err
		}
		if cur.Identity == "" {
			continue
		}
		doc, err := parseConfigDoc(raw)
		if err != nil {
			continue
		}
		field, err := doc.stringField(subscriptionAddress)
		if err != nil || !field.present || !isLocalSubscriptionProxyURL(field.stringValue()) {
			continue
		}
		beforeField, err := imageSubscriptionField(img)
		if err != nil {
			return err
		}
		nowField, err := imageSubscriptionField(nowByPath[img.Path])
		if err != nil {
			return err
		}
		url := field.stringValue()
		if beforeField.stringValue() == nowField.stringValue() && !transactionTouchedSubscriptionAddress(t, img.Path) {
			continue
		}
		// 正向还原只能写切换前镜像。撤回中断时，两份镜像都可能留在不同文件上。
		var fallback configValue
		switch {
		case url == beforeField.stringValue():
			fallback = nowField
		case configs.undoStarted && url == nowField.stringValue():
			fallback = beforeField
		default:
			continue
		}
		if err := m.cleanRevokedSubscriptionField(ctx, current, cur, doc, url, fallback); err != nil {
			return err
		}
	}
	return nil
}

func imageSubscriptionField(img configImage) (configValue, error) {
	if !img.Exists {
		return configValue{}, nil
	}
	doc, err := parseConfigDoc(img.Raw)
	if err != nil {
		return configValue{}, err
	}
	return doc.stringField(subscriptionAddress)
}

// 调用者须先用快照或事务记录证明现场字段归属。
func (m *Manager) cleanRevokedSubscriptionField(ctx context.Context, listener Listener, file configFile, doc *configDoc, url string, fallback configValue) error {
	replacement, err := m.keptSubscriptionField(ctx, listener, configScalar(url), fallback)
	if err != nil {
		return err
	}
	if replacement.stringValue() == url {
		return nil
	}
	patched, err := doc.patch([]configEdit{{path: subscriptionAddress, after: replacement}}, false, configTables{})
	if err != nil {
		return fmt.Errorf("清理已吊销订阅地址失败: %w", err)
	}
	img := configImage{Path: file.LogicalPath, Target: file.Path, Raw: patched.raw, Exists: true}
	if err := m.putConfigImageExpected(ctx, img, &file); err != nil {
		return fmt.Errorf("清理已吊销订阅地址失败: %w", err)
	}
	return nil
}

// keptSubscriptionField 给出地址仍有效或已确认吊销时应保留的字段值。
func (m *Manager) keptSubscriptionField(ctx context.Context, listener Listener, field, fallback configValue) (configValue, error) {
	if !isLocalSubscriptionProxyURL(field.stringValue()) {
		return field, nil
	}
	valid, err := m.checkLocalSubscriptionURLStatus(ctx, listener, field.stringValue())
	if err != nil {
		return configValue{}, fmt.Errorf("校验当前配置中的本机订阅地址失败，已保留恢复锁定: %w", err)
	}
	if valid {
		return field, nil
	}
	if fallback.stringValue() == field.stringValue() {
		return configValue{}, nil
	}
	if isLocalSubscriptionProxyURL(fallback.stringValue()) {
		valid, err := m.checkLocalSubscriptionURLStatus(ctx, listener, fallback.stringValue())
		if err != nil {
			return configValue{}, fmt.Errorf("校验备用订阅地址失败，已保留恢复锁定: %w", err)
		}
		if !valid {
			return configValue{}, nil
		}
	}
	return fallback, nil
}
