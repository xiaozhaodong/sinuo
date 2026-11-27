package clientaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"sinuo/internal/codexhistory"
)

type configImage struct {
	Path   string
	Digest string `json:",omitempty"`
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
func (m *Manager) captureAccess(t *transaction, s *state, l Listener, paths []string, name string) error {
	image := accessSnapshot{Baselines: s.Baselines, Since: s.Since, SinceKey: s.SinceKey, Listener: l}
	for _, path := range paths {
		f, raw, err := readConfigFile(path)
		if err != nil {
			return err
		}
		image.Files = append(image.Files, configImage{Path: path, Raw: raw, Exists: f.Identity != ""})
	}
	return codexhistory.WritePrivateRecord(m.snapshotDir(t), name, &image)
}
func (m *Manager) beforeSwitch(p *preview, t *transaction, s *state) error {
	paths := make([]string, 0, len(p.cfg.inputs))
	for _, f := range p.cfg.inputs {
		paths = append(paths, f.file.LogicalPath)
	}
	return m.captureAccess(t, s, t.Original, paths, "before.json")
}
func putConfigImage(ctx context.Context, img configImage) error {
	f, raw, err := readConfigFile(img.Path)
	if err != nil {
		return err
	}
	if bytes.Equal(raw, img.Raw) && (f.Identity != "") == img.Exists {
		return nil
	}
	if img.Exists {
		if _, err := parseConfigDoc(img.Raw); err != nil {
			return err
		}
	}
	rec := ConfigFileRecord{LogicalPath: img.Path, Path: f.Path, BeforeIdentity: f.Identity, AfterHash: configHash(img.Raw)}
	_, _, err = writeConfigFile(ctx, ConfigApplyOptions{}, f, img.Raw, !img.Exists, &rec, func() error { return checkConfigFiles([]configFile{f}) })
	return err
}
func planRestoredConfigs(t *transaction, before accessSnapshot) ([]configImage, []string, bool, error) {
	var images []configImage
	var conflicts []string
	changed := false
	inputs := make(map[string]*configInput, len(before.Files))
	records := map[string]*ConfigFileRecord{}
	for i := range t.Files {
		if !t.Files[i].Undo {
			records[t.Files[i].LogicalPath] = &t.Files[i]
		}
	}
	var selectionConflict, urlConflict bool
	for _, img := range before.Files {
		in, err := readConfigInput(img.Path)
		if err != nil {
			return nil, nil, false, err
		}
		inputs[img.Path] = in
		if rec := records[img.Path]; rec != nil {
			for _, f := range rec.Fields {
				value, err := in.doc.field(f.Path)
				digest := value.saved(f.Path, false)
				if err != nil || in.file.Path != rec.Path || !f.Before.equal(digest) && !f.After.equal(digest) {
					selectionConflict = selectionConflict || isConfigSelection(f.Path)
					urlConflict = urlConflict || slices.Equal(f.Path, subscriptionAddress)
				}
			}
		}
	}
	for _, img := range before.Files {
		record, in := records[img.Path], inputs[img.Path]
		if record == nil {
			if !bytes.Equal(img.Raw, in.doc.raw) {
				changed = true
			}
			continue
		}
		if record.Path != in.file.Path {
			changed = true
			conflicts = append(conflicts, img.Path+" · 文件链接的目标已变化")
			continue
		}
		if in.file.Digest != record.AfterHash {
			changed = true
		}
		if in.file.Digest == record.BeforeHash || in.file.Digest == record.AfterHash && !selectionConflict && !urlConflict {
			images = append(images, img)
			continue
		}
		old, err := parseConfigDoc(img.Raw)
		if err != nil {
			return nil, nil, false, err
		}
		fields := map[string]configValue{}
		for _, f := range record.Fields {
			v, err := old.field(f.Path)
			if err != nil {
				return nil, nil, false, err
			}
			fields[configKey(f.Path)] = v
		}
		undo := planConfigUndo(in, *record, fields, selectionConflict, urlConflict)
		for i, e := range undo.edits {
			if configKey(e.path) == configKey(subscriptionAddress) && e.after.present {
				undo.edits[i].url = old.subscriptionLine()
			}
		}
		for _, c := range undo.conflicts {
			conflicts = append(conflicts, c.Path+" · "+c.Field+" · "+c.Before)
		}
		tables := record.removableTables(undo.selectionConflict)
		if record.CreatedTable && record.Tables.Provider == nil && !undo.selectionConflict {
			// 旧批次只记是否建表。恢复它当时从原文插入的分隔符。
			_, tables.Provider = old.tableGap(old.providerInsertAt(), false)
		}
		doc, err := in.doc.patch(undo.edits, false, tables)
		if err != nil {
			return nil, nil, false, err
		}
		images = append(images, configImage{Path: img.Path, Raw: doc.raw, Exists: true})
	}
	return images, conflicts, changed, nil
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
		if s.RestoreDone {
			if t.ListenerAttempt && current.Settings != snap.Listener.Settings {
				return Result{}, errors.New("还原后监听设置已更改，已保留当前设置")
			}
			for _, img := range s.RestoredConfig {
				f, raw, err := readConfigFile(img.Path)
				if err != nil {
					return Result{}, err
				}
				if (f.Identity != "") != img.Exists || configHash(raw) != img.Digest {
					return Result{}, errors.New("还原后配置已编辑，保留当前文件")
				}
			}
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
		for _, img := range now.Files {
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
		s.RestoredConfig = nil
		if err = m.save(s); err != nil {
			return Result{}, err
		}
		return m.status(ctx, s, in.Profile)
	}
	if s.RestoreStarted {
		return Result{}, errors.New("请先撤回上次还原")
	}
	images, conflicts, changed, err := planRestoredConfigs(t, snap)
	if err != nil {
		return Result{}, err
	}
	h := codexhistory.Report{RestoreCase: "A", State: "restorePreview", BatchID: t.ID}
	if changed {
		h.RestoreCase = "B"
	}
	if t.HistoryAttempt {
		h, err = history.RestoreLinkedSnapshot(ctx, t.ID, false, changed)
		if err != nil {
			return Result{}, err
		}
	}
	h.Conflicts = append(h.Conflicts, conflicts...)
	result := Result{State: "restorePreview", Linked: s.linked(), History: &h, BatchID: t.ID, Listener: current, Message: fmt.Sprintf("情况 %s · %d 个会话文件 · %d 个线程（含 %d 个新线程） · %d 份配置", h.RestoreCase, h.Files, h.Unique, h.NewThreads, len(images))}
	if changed {
		result.Message += "。配置中的其他编辑将保留。"
	}
	if in.Action == "previewRestore" {
		for _, img := range images {
			h.RestoreScope = append(h.RestoreScope, img.Path)
		}
		return result, nil
	}
	if t.ListenerAttempt && current.Settings != t.Intent.Desired {
		return Result{}, errors.New("订阅监听已另行修改，保留当前设置")
	}
	paths := make([]string, 0, len(images))
	for _, img := range images {
		paths = append(paths, img.Path)
	}
	if err = m.captureAccess(t, s, current, paths, "before-restore.json"); err != nil {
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
		h, err = history.RestoreLinkedSnapshot(ctx, t.ID, true, changed)
		if err != nil {
			return Result{}, err
		}
		h.Conflicts = append(h.Conflicts, conflicts...)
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
	for i := range images {
		images[i].Digest = configHash(images[i].Raw)
		images[i].Raw = nil
	}
	s.RestoredConfig = images
	if err = m.save(s); err != nil {
		return Result{}, err
	}
	result.State = "rolledBack"
	result.History = &h
	result.Message = "已还原。" + result.Message
	result.LastSwitch = t.ID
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
	imgs, conflicts, _, err := planRestoredConfigs(t, before)
	if err != nil {
		return true, err
	}
	if len(conflicts) > 0 {
		return true, fmt.Errorf("配置恢复冲突 %v", conflicts)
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
