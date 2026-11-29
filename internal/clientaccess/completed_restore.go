package clientaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"sinuo/internal/codexhistory"
)

type configImage struct {
	Path   string
	Target string `json:",omitempty"`
	Raw    []byte `json:",omitempty"`
	Exists bool
}
type accessSnapshot struct {
	Files     []configImage
	Baselines map[string]*ConfigBaseline
	Since     time.Time
	SinceKey  string
	Listener  Listener
}
type restoreHistory interface {
	RestoreLinkedSnapshot(context.Context, string, bool, bool) (codexhistory.Report, error)
	UndoLinkedRestore(context.Context, string) error
}

func (m *Manager) snapshotDir(t *transaction) string { return filepath.Join(m.root, t.ID) }

// read 允许同一目标被原样重写，避免把备份写到软链接的新目标。
func (img configImage) read() (configFile, []byte, error) {
	f, raw, err := readConfigFile(img.Path)
	if err == nil && (f.Path != img.Target || !filepath.IsAbs(img.Target)) {
		err = fmt.Errorf("配置 %s 的实际目标已变化", img.Path)
	}
	return f, raw, err
}

func (m *Manager) captureAccess(t *transaction, s *state, l Listener, files []configImage, name string) error {
	snap := accessSnapshot{Baselines: s.Baselines, Since: s.Since, SinceKey: s.SinceKey, Listener: l}
	for _, img := range files {
		f, raw, err := img.read()
		if err != nil {
			return err
		}
		img.Raw, img.Exists = raw, f.Identity != ""
		snap.Files = append(snap.Files, img)
	}
	return codexhistory.WritePrivateRecord(m.snapshotDir(t), name, &snap)
}

func (m *Manager) beforeSwitch(p *preview, t *transaction, s *state) error {
	var files []configImage
	for _, in := range p.cfg.inputs {
		if len(in.edits) > 0 {
			files = append(files, configImage{Path: in.file.LogicalPath, Target: in.file.Path})
		}
	}
	return m.captureAccess(t, s, t.Original, files, "before.json")
}

func putConfigImage(ctx context.Context, img configImage) error {
	f, raw, err := img.read()
	if err != nil {
		return err
	}
	if bytes.Equal(raw, img.Raw) && (f.Identity != "") == img.Exists {
		return nil
	}
	rec := ConfigFileRecord{LogicalPath: img.Path, Path: f.Path, BeforeIdentity: f.Identity, AfterHash: configHash(img.Raw)}
	_, _, err = writeConfigFile(ctx, ConfigApplyOptions{}, f, img.Raw, !img.Exists, &rec, func() error { return checkConfigFiles([]configFile{f}) })
	return err
}

// 恢复范围只包含本批进入写入阶段的文件。旧快照从同批写入记录取得实际路径。
func (snap accessSnapshot) restoreFiles(t *transaction) ([]configImage, error) {
	targets := make(map[string]string)
	for _, rec := range t.Files {
		if !rec.Undo {
			targets[rec.LogicalPath] = rec.Path
		}
	}
	var files []configImage
	for _, img := range snap.Files {
		target, ok := targets[img.Path]
		if !ok {
			continue
		}
		if img.Target != "" && img.Target != target {
			return nil, fmt.Errorf("配置 %s 的备份目标与写入目标不同", img.Path)
		}
		img.Target = target
		if _, _, err := img.read(); err != nil {
			return nil, err
		}
		files = append(files, img)
	}
	return files, nil
}

func restoreAccessBaseline(s *state, snap accessSnapshot) error {
	for _, b := range snap.Baselines {
		for i := range b.Files {
			f := &b.Files[i]
			current, _, err := readConfigFile(f.LogicalPath)
			if err != nil {
				return err
			}
			if current.Path == f.Path {
				f.Identity = current.Identity
			}
		}
	}
	s.Baselines = snap.Baselines
	s.Since, s.SinceKey = snap.Since, snap.SinceKey
	return nil
}
func (m *Manager) restoreSwitch(ctx context.Context, s *state, in Input) (out Result, retErr error) {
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
	if err := codexhistory.ReadPrivateRecord(m.snapshotDir(t), "before.json", &snap); err != nil {
		return Result{}, err
	}
	current, err := m.endpoint.Snapshot(ctx)
	if err != nil {
		return Result{}, err
	}
	if in.Action == "undoRestore" {
		if !s.RestoreStarted {
			return Result{}, errors.New("没有可撤回的还原")
		}
		var now accessSnapshot
		if err := codexhistory.ReadPrivateRecord(m.snapshotDir(t), "before-restore.json", &now); err != nil {
			return Result{}, err
		}
		if s.RestoreDone && t.ListenerAttempt && current.Settings != snap.Listener.Settings {
			return Result{}, errors.New("还原后监听设置已更改，已保留当前设置")
		}
		images, err := now.restoreFiles(t)
		if err != nil {
			return Result{}, err
		}
		if t.HistoryAttempt && s.RestoreHistory {
			if err = history.UndoLinkedRestore(ctx, t.ID); err != nil && !errors.Is(err, codexhistory.ErrNoRestoreSnapshot) {
				return Result{}, err
			}
		}
		s.RestoreHistory = false
		if err = m.save(s); err != nil {
			return Result{}, err
		}
		for _, img := range images {
			if err = putConfigImage(ctx, img); err != nil {
				return Result{}, err
			}
		}
		if t.ListenerAttempt && current.Settings != now.Listener.Settings {
			if err = m.endpoint.Restore(ctx, now.Listener, current.Revision); err != nil {
				return Result{}, err
			}
		}
		if err = restoreAccessBaseline(s, now); err != nil {
			return Result{}, err
		}
		s.RestoreDone, s.RestoreStarted, s.RestoreHistory = false, false, false
		if err = m.save(s); err != nil {
			return Result{}, err
		}
		return m.status(ctx, s, in.Profile)
	}
	if s.RestoreStarted {
		return Result{}, errors.New("请先撤回上次还原")
	}
	images, err := snap.restoreFiles(t)
	if err != nil {
		return Result{}, err
	}
	h := codexhistory.Report{RestoreCase: "A", State: "restorePreview", BatchID: t.ID}
	if t.HistoryAttempt {
		h, err = history.RestoreLinkedSnapshot(ctx, t.ID, false, false)
		if err != nil {
			return Result{}, err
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
		if len(images) > 0 {
			result.Message += "。配置将整体恢复到切换前，覆盖此后的编辑。可撤回本次还原。"
		}
		for _, img := range images {
			h.RestoreScope = append(h.RestoreScope, img.Path)
		}
		return result, nil
	}
	if t.ListenerAttempt && current.Settings != t.Intent.Desired {
		return Result{}, errors.New("订阅监听已另行修改，保留当前设置")
	}
	if err = m.captureAccess(t, s, current, images, "before-restore.json"); err != nil {
		return Result{}, err
	}
	s.RestoreStarted = true
	s.RestoreHistory = t.HistoryAttempt
	if err = m.save(s); err != nil {
		return Result{}, err
	}
	// 还原本身也有前态。失败时恢复本轮已经动过的配置、监听及历史。
	defer func() {
		if retErr != nil {
			_, undoErr := m.restoreSwitch(context.WithoutCancel(ctx), s, Input{Action: "undoRestore", Token: t.ID, Profile: in.Profile})
			retErr = errors.Join(retErr, undoErr)
		}
	}()
	if t.HistoryAttempt {
		h, err = history.RestoreLinkedSnapshot(ctx, t.ID, true, false)
		if err != nil {
			return Result{}, err
		}
	}
	start := time.Now()
	m.configProgress("写配置", 0, len(images))
	for i, img := range images {
		if err = putConfigImage(ctx, img); err != nil {
			return Result{}, err
		}
		m.configProgress("写配置", i+1, len(images))
	}
	recordAccessStage(&h, "写配置", start)
	if t.ListenerAttempt && current.Settings != snap.Listener.Settings {
		if err = m.endpoint.Restore(ctx, snap.Listener, current.Revision); err != nil {
			return Result{}, err
		}
	}
	if err = restoreAccessBaseline(s, snap); err != nil {
		return Result{}, err
	}
	checkStart := time.Now()
	m.configProgress("检查", 0, 1)
	status, err := m.status(ctx, s, t.Intent.RequestedProfile)
	if err != nil {
		return Result{}, err
	}
	if t.ListenerAttempt && status.Listener.Settings != snap.Listener.Settings {
		return Result{}, errors.New("还原后监听配置与快照不符")
	}
	result.Listener, result.CurrentProvider, result.Profile = status.Listener, status.CurrentProvider, status.Profile
	result.Managed, result.Since, result.Issues = status.Managed, status.Since, status.Issues
	recordAccessStage(&h, "检查", checkStart)
	m.configProgress("检查", 1, 1)
	s.RestoreDone = true
	if err = m.save(s); err != nil {
		return Result{}, err
	}
	result.State = "rolledBack"
	result.History = &h
	result.Message = "已还原。" + result.Message
	result.LastSwitch = t.ID
	result.LastSwitchSummary = t.summary()
	result.CanUndoRestore = true
	m.last = nil
	m.lastToken = ""
	return result, nil
}

func (m *Manager) restoreFailedConfig(ctx context.Context, t *transaction, s *state) (bool, error) {
	var before accessSnapshot
	err := codexhistory.ReadPrivateRecord(m.snapshotDir(t), "before.json", &before)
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
	for _, img := range imgs {
		if err := putConfigImage(ctx, img); err != nil {
			return true, err
		}
	}
	return true, restoreAccessBaseline(s, before)
}

func (m *Manager) retireSnapshot(ctx context.Context, s *state) error {
	id := s.RetireSnapshot
	if h, ok := m.history.(interface {
		DiscardLinked(context.Context, string) error
	}); ok {
		if err := h.DiscardLinked(ctx, id); err != nil {
			return err
		}
	}
	if err := codexhistory.DiscardSnapshotDir(m.root, id); err != nil {
		return err
	}
	s.RetireSnapshot = ""
	return m.save(s)
}
