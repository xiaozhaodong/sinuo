package clientaccess

import (
	"context"
	"errors"
	"slices"
)

type hashCheckedChanger interface {
	ChangeChecked(ctx context.Context, settings Settings, revision int64, expectedCurrentHash, secret string) (Listener, error)
}

type hashCheckedRestorer interface {
	RestoreChecked(ctx context.Context, original Listener, revision int64, expectedCurrentHash string) error
}

func (m *Manager) changeEndpoint(ctx context.Context, settings Settings, revision int64, expectedCurrentHash, secret string) (Listener, error) {
	if c, ok := m.endpoint.(hashCheckedChanger); ok {
		return c.ChangeChecked(ctx, settings, revision, expectedCurrentHash, secret)
	}
	return m.endpoint.Change(ctx, settings, revision, secret)
}

func (m *Manager) restoreEndpoint(ctx context.Context, target Listener, revision int64, expectedCurrentHash string) error {
	if r, ok := m.endpoint.(hashCheckedRestorer); ok {
		return r.RestoreChecked(ctx, target, revision, expectedCurrentHash)
	}
	return m.endpoint.Restore(ctx, target, revision)
}

func listenerNeedsRestore(current, target Listener, targetHash string) bool {
	if current.Initialized != target.Initialized {
		return true
	}
	if !target.Initialized {
		return !current.SameAvailability(target)
	}
	if current.Settings != target.Settings || !current.SameAvailability(target) {
		return true
	}
	return targetHash != "" && current.AccessHash != targetHash
}

func verifyListenerForRestore(current Listener, t *transaction) error {
	if !t.ListenerAttempt {
		return nil
	}
	if !current.Initialized || current.Settings != t.Intent.Desired {
		return errors.New("订阅监听已另行修改，保留当前设置")
	}
	if t.ExpectedRevision > 0 && current.Revision != t.ExpectedRevision {
		return errors.New("订阅入口在切换后已被另行修改或轮换密钥，为避免覆盖或复活旧密钥已保留现状")
	}
	if t.ExpectedAccessHash != "" && current.AccessHash != t.ExpectedAccessHash {
		return errors.New("订阅入口密钥已另行轮换，为避免复活已撤销的旧密钥已保留现状")
	}
	if t.ExpectedAccessHash == "" && current.AccessHash != "" {
		return errors.New("旧快照缺少本批密钥摘要，无法确认当前订阅入口归属，已保留现状")
	}
	return nil
}

func verifyPostRestoreListener(after, before, target Listener, targetHash string, calledRestore bool) error {
	if !calledRestore {
		if after.Initialized != before.Initialized || after.Settings != before.Settings ||
			!after.SameAvailability(before) || after.Revision != before.Revision ||
			(before.AccessHash != "" && after.AccessHash != before.AccessHash) ||
			(targetHash != "" && after.AccessHash != targetHash) {
			return errors.New("还原后订阅入口被并发修改，已保留恢复记录等待核对")
		}
		return nil
	}
	if after.Initialized != target.Initialized || !after.SameAvailability(target) {
		return errors.New("还原后订阅入口未达到目标状态，已保留恢复记录")
	}
	if !target.Initialized {
		if after.Revision != 0 || after.AccessHash != "" {
			return errors.New("还原未初始化入口时检测到并发修改，已保留恢复记录")
		}
		return nil
	}
	if after.Settings != target.Settings {
		return errors.New("还原后订阅入口设置与目标不符，已保留恢复记录")
	}
	if targetHash != "" && after.AccessHash != targetHash {
		return errors.New("还原后订阅入口密钥已被并发轮换，为避免登记外部密钥已保留恢复记录")
	}
	needDBWrite := !before.Initialized || before.Settings != target.Settings || (targetHash != "" && before.AccessHash != targetHash)
	if needDBWrite {
		expectedRev := before.Revision + 1
		if !before.Initialized {
			expectedRev = 1
		}
		if after.Revision != expectedRev {
			return errors.New("还原后订阅入口版本发生并发变更，已保留恢复记录")
		}
		return nil
	}
	if (before.AccessHash != "" && after.AccessHash != before.AccessHash) || after.Revision != before.Revision {
		return errors.New("还原后订阅入口在重启期间被并发修改，已保留恢复记录")
	}
	return nil
}

func verifyListenerForUndoRestore(current Listener, snap, now accessSnapshot, t *transaction, restoreDone, undoStarted bool) error {
	if !t.ListenerAttempt {
		return nil
	}
	matchesBeforeRestore := current.Initialized == now.Listener.Initialized &&
		(!now.Listener.Initialized || (current.Settings == now.Listener.Settings && (now.ListenerAccessHash == "" || current.AccessHash == now.ListenerAccessHash)))
	// 若旧版 before.json 缺失 ListenerAccessHash 但原本已初始化，正向还原从不更换同一把密钥，
	// 因此撤回前唯一可信的前态哈希只能等于 before-restore.json 记录的 now.ListenerAccessHash。
	expectedBeforeSwitchHash := snap.ListenerAccessHash
	if expectedBeforeSwitchHash == "" && snap.Listener.Initialized {
		expectedBeforeSwitchHash = now.ListenerAccessHash
	}
	matchesBeforeSwitch := current.Initialized == snap.Listener.Initialized &&
		(!snap.Listener.Initialized || (current.Settings == snap.Listener.Settings && (expectedBeforeSwitchHash == "" || current.AccessHash == expectedBeforeSwitchHash)))

	if restoreDone {
		if undoStarted && matchesBeforeRestore {
			if (!snap.Listener.Initialized && now.Listener.Initialized && current.Revision == 1) ||
				(now.HasRestoredState && (current.Revision == now.RestoredRevision+1 || current.Revision == now.RestoredRevision)) ||
				(!now.HasRestoredState && !now.Listener.Initialized && current.Revision == 0) {
				return nil
			}
		}
		if current.Initialized != snap.Listener.Initialized {
			return errors.New("还原后订阅入口初始化状态已变化，已保留当前设置")
		}
		if snap.Listener.Initialized && current.Settings != snap.Listener.Settings {
			return errors.New("还原后监听设置已更改，已保留当前设置")
		}
		if now.HasRestoredState {
			if current.Revision != now.RestoredRevision {
				return errors.New("还原后订阅入口已被另行修改或轮换密钥，已保留当前设置")
			}
			if now.RestoredAccessHash != "" && current.AccessHash != now.RestoredAccessHash {
				return errors.New("还原后订阅入口密钥已另行轮换，已保留当前密钥")
			}
			return nil
		}
		if snap.Listener.Initialized && expectedBeforeSwitchHash != "" && current.AccessHash != expectedBeforeSwitchHash {
			return errors.New("还原后订阅入口密钥已另行轮换，已保留当前密钥")
		}
		return nil
	}

	if matchesBeforeRestore && (current.Revision == now.Listener.Revision ||
		(undoStarted && ((!snap.Listener.Initialized && now.Listener.Initialized && current.Revision == 1) ||
			current.Revision == now.Listener.Revision+1 || current.Revision == now.Listener.Revision+2))) {
		return nil
	}
	allowSameSettingLegacyDBBump := !(snap.Listener.Initialized && snap.ListenerAccessHash == "" && snap.Listener.Settings == now.Listener.Settings)
	if matchesBeforeSwitch && ((!snap.Listener.Initialized && current.Revision == 0) ||
		(snap.Listener.Initialized && (current.Revision == now.Listener.Revision || (allowSameSettingLegacyDBBump && current.Revision == now.Listener.Revision+1)))) {
		return nil
	}
	return errors.New("还原中途订阅入口已被另行修改或轮换密钥，已保留当前设置")
}

func extractLocalSubscriptionURL(raw []byte) (string, bool, error) {
	if len(raw) == 0 {
		return "", false, nil
	}
	doc, err := parseConfigDoc(raw)
	if err != nil {
		return "", false, err
	}
	val, err := doc.stringField(subscriptionAddress)
	if err != nil || !val.present || !isLocalSubscriptionProxyURL(val.stringValue()) {
		return "", false, nil
	}
	return val.stringValue(), true, nil
}

func transactionTouchedSubscriptionAddress(t *transaction, logicalPath string) bool {
	if t == nil {
		return false
	}
	for _, rec := range t.Files {
		if rec.Undo || rec.LogicalPath != logicalPath {
			continue
		}
		for _, field := range rec.Fields {
			if slices.Equal(field.Path, subscriptionAddress) {
				return true
			}
		}
	}
	return false
}

// collectBatchLocalSubscriptionURLs 收集本次还原/撤回/补偿必须核验的本机订阅地址。
// 若持久化事务记录表明本批改过该文件的 openai_base_url，或对照快照中不存在同一地址，
// 即使磁盘上因前次中断已存在该地址也必须强制核验，防止重启重试时漏放已吊销 URL。
func collectBatchLocalSubscriptionURLs(images []configImage, t *transaction, counterpart []configImage) ([]string, error) {
	var counterpartURLs map[string]string
	if counterpart != nil {
		counterpartURLs = make(map[string]string, len(counterpart))
		for _, cp := range counterpart {
			if !cp.Exists || len(cp.Raw) == 0 {
				continue
			}
			if u, ok, err := extractLocalSubscriptionURL(cp.Raw); err == nil && ok {
				counterpartURLs[cp.Path] = u
			}
		}
	}
	var urls []string
	for _, img := range images {
		if !img.Exists || len(img.Raw) == 0 {
			continue
		}
		u, ok, err := extractLocalSubscriptionURL(img.Raw)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		mustVerify := transactionTouchedSubscriptionAddress(t, img.Path) || (counterpart != nil && counterpartURLs[img.Path] != u)
		if !mustVerify {
			if cur, curRaw, readErr := img.read(); readErr == nil && cur.Identity != "" {
				if curURL, curOK, curErr := extractLocalSubscriptionURL(curRaw); curErr == nil && curOK && curURL == u {
					continue
				}
			}
		}
		urls = append(urls, u)
	}
	return urls, nil
}

func (m *Manager) checkLocalSubscriptionURLStatus(ctx context.Context, current Listener, rawURL string) (bool, error) {
	epOpts, err := m.endpoint.Options(ctx, current.Settings, "", "", "")
	if err != nil {
		return false, err
	}
	if epOpts.VerifySubscriptionURL == nil {
		return false, errors.New("订阅地址校验服务不可用")
	}
	return epOpts.VerifySubscriptionURL(rawURL), nil
}

func (m *Manager) verifyLocalSubscriptionURLs(ctx context.Context, current Listener, urls []string) error {
	if len(urls) == 0 {
		return nil
	}
	epOpts, err := m.endpoint.Options(ctx, current.Settings, "", "", "")
	if err != nil {
		return err
	}
	for _, rawURL := range urls {
		if epOpts.VerifySubscriptionURL == nil || !epOpts.VerifySubscriptionURL(rawURL) {
			return errors.New("快照中的本机订阅接入地址已失效或密钥已轮换，为避免写回已吊销地址已保留当前配置")
		}
	}
	return nil
}
