package clientaccess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
)

func canKeepLegacyListener(t *transaction, current Listener) bool {
	return !waiting(t) && t.ListenerAttempt && t.ExpectedAccessHash == "" &&
		current.Initialized && current.AccessHash != "" && settled(current)
}

// keepLegacyListener 只收尾缺少密钥归属证据的旧批次，保留当前入口和备份。
func (m *Manager) keepLegacyListener(ctx context.Context, s *state, t *transaction) (Result, error) {
	current, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	if !canKeepLegacyListener(t, current) {
		return Result{}, errors.New("当前批次不能保留入口收尾，请先按本批记录恢复")
	}
	if err := m.history.Guard(ctx, scope(t)); err != nil {
		return Result{}, err
	}
	d, err := m.history.ResolveLinkedConfig(t.Intent.RequestedProfile)
	if err != nil {
		return Result{}, err
	}
	if d.Home != t.Intent.Home || d.Profile != t.Intent.Profile ||
		(t.History != nil && d.SQLitePath != t.History.Scope.SQLitePath) {
		return Result{}, errors.New("当前配置根、生效 profile 或会话库与旧批次不符")
	}
	if err := m.settleLegacyHistory(ctx, t); err != nil {
		return Result{}, err
	}
	if err := m.cleanLegacyListenerConfig(ctx, t, current); err != nil {
		return Result{}, err
	}
	if err := m.end(ctx, s, t, true); err != nil {
		return Result{}, err
	}
	result, err := m.status(ctx, s, t.Intent.RequestedProfile)
	if err != nil {
		return Result{}, err
	}
	result.Message = "已核对配置和会话历史，保留当前订阅入口与备份。"
	return result, nil
}

func (m *Manager) settleLegacyHistory(ctx context.Context, t *transaction) error {
	if !t.HistoryAttempt {
		return nil
	}
	h, err := m.history.InspectLinked(ctx, t.ID)
	if errors.Is(err, os.ErrNotExist) {
		// 历史完成后才会记录配置写入。已有这类证据的批次不能因整个目录丢失而收尾。
		if t.Verified || t.Next != nil || len(t.Files) > 0 || t.Threads > 0 || t.BackupBytes > 0 {
			return errors.New("旧事务已有写入记录，但找不到对应的会话历史批次，已保留恢复锁定")
		}
		return nil // 在记录尝试后、历史批次落盘前退出。
	}
	if err != nil {
		return err
	}
	switch h.State {
	case "complete", "partial", "blocked", "rolledBack":
		return nil
	case "conflict":
		return fmt.Errorf("旧批次的会话历史未通过核对：%s", h.Message)
	}
	h, err = m.history.RollbackLinked(ctx, t.ID)
	if err != nil {
		return err
	}
	if h.State != "rolledBack" {
		return fmt.Errorf("旧批次的会话历史仍待恢复：%s", h.Message)
	}
	return nil
}

func (m *Manager) cleanLegacyListenerConfig(ctx context.Context, t *transaction, current Listener) error {
	for _, rec := range t.Files {
		if rec.Undo {
			continue
		}
		img := configImage{Path: rec.LogicalPath, Target: rec.Path}
		file, raw, err := img.read()
		if err != nil {
			return err
		}
		if file.Identity == "" {
			continue
		}
		doc, err := parseConfigDoc(raw)
		if err != nil {
			return err
		}
		field, err := doc.stringField(subscriptionAddress)
		if err != nil {
			return err
		}
		if !field.present || !isLocalSubscriptionProxyURL(field.stringValue()) {
			continue
		}
		saved := field.saved(subscriptionAddress, false)
		if !slices.ContainsFunc(rec.Fields, func(f ConfigFieldRecord) bool {
			return slices.Equal(f.Path, subscriptionAddress) && f.After.equal(saved)
		}) {
			continue
		}
		if err := m.cleanRevokedSubscriptionField(ctx, current, file, doc, field.stringValue(), configValue{}); err != nil {
			return err
		}
	}
	return nil
}
