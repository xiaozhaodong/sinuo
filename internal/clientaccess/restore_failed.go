package clientaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
)

// restoreFailedConfig 是失败自动补偿专用路径（区别于用户主动选择的整份快照还原）：
// 在删除原先不存在的文件或覆写现场文件前，先核对现场文件确为本批实际安装的版本，
// 防止并发创建的外部用户配置因 BeforeWrite 意图记录被误删或覆盖。
func (m *Manager) restoreFailedConfig(ctx context.Context, t *transaction, s *state) (bool, error) {
	var before accessSnapshot
	err := m.loadRecord(m.snapshotDir(t), "before.json", &before)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	imgs, err := before.restoreFiles(t)
	if err != nil {
		return true, err
	}
	changedURLs, err := m.checkFailedRestoreURLs(ctx, t, imgs)
	if err != nil {
		return true, err
	}
	recordsByPath := make(map[string]ConfigFileRecord, len(t.Files))
	for _, rec := range t.Files {
		if !rec.Undo {
			recordsByPath[rec.LogicalPath] = rec
		}
	}
	writes, err := m.writeFailedRestoreImages(ctx, failedConfigRestore{images: imgs, records: recordsByPath, transaction: t})
	if err != nil {
		return true, err
	}
	if !t.ListenerAttempt && len(changedURLs) > 0 {
		afterListener, snapErr := m.endpoint.Snapshot(ctx)
		if snapErr != nil {
			rbErr := m.rollbackUndoConfigs(ctx, Listener{}, writes)
			return true, errors.Join(snapErr, rbErr)
		}
		if verifyErr := m.verifyLocalSubscriptionURLs(ctx, afterListener, changedURLs); verifyErr != nil {
			rbErr := m.rollbackUndoConfigs(ctx, afterListener, writes)
			return true, errors.Join(verifyErr, rbErr)
		}
	}
	return true, restoreAccessBaseline(s, before)
}

func (m *Manager) checkFailedRestoreURLs(ctx context.Context, t *transaction, imgs []configImage) ([]string, error) {
	var changedURLs []string
	if !t.ListenerAttempt {
		var urlErr error
		changedURLs, urlErr = collectBatchLocalSubscriptionURLs(imgs, t, nil)
		if urlErr != nil {
			return nil, urlErr
		}
		if len(changedURLs) > 0 {
			curListener, snapErr := m.endpoint.Snapshot(ctx)
			if snapErr != nil {
				return nil, snapErr
			}
			if verifyErr := m.verifyLocalSubscriptionURLs(ctx, curListener, changedURLs); verifyErr != nil {
				return nil, verifyErr
			}
		}
	}
	return changedURLs, nil
}

type failedConfigRestore struct {
	images      []configImage
	records     map[string]ConfigFileRecord
	transaction *transaction
}

func (m *Manager) writeFailedRestoreImages(ctx context.Context, work failedConfigRestore) ([]undoConfigWrite, error) {
	var writes []undoConfigWrite
	for _, img := range work.images {
		cur, curRaw, replace, err := checkFailedRestoreImage(img, work)
		if err != nil {
			return nil, err
		}
		if !replace {
			continue
		}
		if m.restoreHooks.beforeFailedPut != nil {
			m.restoreHooks.beforeFailedPut(img.Path)
		}
		written, writeErr := m.writeConfigImage(ctx, img, &cur)
		if writeErr != nil {
			return nil, writeErr
		}
		if written != nil {
			writes = append(writes, undoConfigWrite{
				previous: configImage{Path: img.Path, Target: img.Target, Raw: curRaw, Exists: cur.Identity != ""},
				written:  *written,
			})
		}
	}
	return writes, nil
}

func checkFailedRestoreImage(img configImage, work failedConfigRestore) (configFile, []byte, bool, error) {
	cur, curRaw, readErr := img.read()
	if readErr != nil {
		return configFile{}, nil, false, readErr
	}
	if (cur.Identity != "") == img.Exists && bytes.Equal(curRaw, img.Raw) {
		return cur, curRaw, false, nil
	}
	rec, ok := work.records[img.Path]
	if !ok {
		return configFile{}, nil, false, fmt.Errorf("配置 %s 缺少写入记录，保留现场文件", img.Path)
	}
	if !img.Exists && cur.Identity != "" {
		if rec.AfterIdentity == "" || cur.Identity != rec.AfterIdentity || cur.Digest != rec.AfterHash {
			return configFile{}, nil, false, fmt.Errorf("配置 %s 由其他程序新建，已保留现场文件", img.Path)
		}
	} else if img.Exists {
		isOriginal := cur.Identity == rec.BeforeIdentity && cur.Digest == rec.BeforeHash
		isInstalled := rec.AfterIdentity != "" && cur.Identity == rec.AfterIdentity && cur.Digest == rec.AfterHash
		if !isOriginal && !isInstalled {
			_, parseErr := parseConfigDoc(curRaw)
			// 任何未核验变更、文件被删除、非本批安装 inode 的替换，或可解析的有效 TOML 修改都保留用户现场；
			// 仅在 t.Verified=true 且本批已安装 inode 原地损坏不可解析时，维持既有整份备份恢复契约（TestFailedSwitchRestoresWholeConfig）。
			if !work.transaction.Verified || cur.Identity == "" || rec.AfterIdentity == "" || cur.Identity != rec.AfterIdentity || parseErr == nil {
				return configFile{}, nil, false, fmt.Errorf("配置 %s 已被其他程序修改，已保留现场文件", img.Path)
			}
		}
	}
	return cur, curRaw, true, nil
}
