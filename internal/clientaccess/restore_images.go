package clientaccess

import (
	"context"
	"fmt"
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
	Files              []configImage
	Baselines          map[string]*ConfigBaseline
	Since              time.Time
	SinceKey           string
	Listener           Listener
	ListenerAccessHash string `json:",omitempty"`
	HasRestoredState   bool   `json:",omitempty"`
	RestoredRevision   int64  `json:",omitempty"`
	RestoredAccessHash string `json:",omitempty"`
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

func (m *Manager) captureAccess(t *transaction, s *state, l Listener, files []configImage, name string) (map[string]configFile, error) {
	snap := accessSnapshot{Baselines: s.Baselines, Since: s.Since, SinceKey: s.SinceKey, Listener: l, ListenerAccessHash: l.AccessHash}
	captured := make(map[string]configFile, len(files))
	for _, img := range files {
		f, raw, err := img.read()
		if err != nil {
			return nil, err
		}
		captured[img.Path] = f
		img.Raw, img.Exists = raw, f.Identity != ""
		snap.Files = append(snap.Files, img)
	}
	return captured, codexhistory.WritePrivateRecord(m.snapshotDir(t), name, &snap)
}

func (m *Manager) beforeSwitch(p *preview, t *transaction, s *state) error {
	var files []configImage
	for _, in := range p.cfg.inputs {
		if len(in.edits) > 0 {
			files = append(files, configImage{Path: in.file.LogicalPath, Target: in.file.Path})
		}
	}
	orig := t.Original
	// 延后待办跨进程读盘后 Listener.AccessHash 因 json:"-" 为空，必须从持久化字段补全。
	if orig.AccessHash == "" {
		orig.AccessHash = t.OriginalAccessHash
	}
	_, err := m.captureAccess(t, s, orig, files, "before.json")
	return err
}

type restoreHooks struct {
	beforeFailedPut func(path string)
	putImage        func(path string) error
}

func putConfigImage(ctx context.Context, img configImage) error {
	_, err := writeConfigImage(ctx, img, nil, nil)
	return err
}

func (m *Manager) putConfigImageExpected(ctx context.Context, img configImage, expected *configFile) error {
	_, err := m.writeConfigImage(ctx, img, expected)
	return err
}

func (m *Manager) writeConfigImage(ctx context.Context, img configImage, expected *configFile) (*configFile, error) {
	return writeConfigImage(ctx, img, expected, m.restoreHooks.putImage)
}

// 返回本次实际提交的身份和摘要，即使写后回读/目录同步失败也可用来安全补偿。
func writeConfigImage(ctx context.Context, img configImage, expected *configFile, hook func(string) error) (*configFile, error) {
	if hook != nil {
		if err := hook(img.Path); err != nil {
			return nil, err
		}
	}
	var f configFile
	if expected != nil {
		f = *expected
	} else {
		var err error
		f, _, err = img.read()
		if err != nil {
			return nil, err
		}
	}
	digest := configHash(img.Raw)
	if f.Digest == digest && (f.Identity != "") == img.Exists {
		if expected != nil {
			return nil, checkExactConfigFile(f)
		}
		return nil, nil
	}
	rec := ConfigFileRecord{LogicalPath: img.Path, Path: f.Path, BeforeIdentity: f.Identity, AfterHash: digest}
	verify := func() error {
		if expected != nil {
			return checkExactConfigFile(f)
		}
		return checkConfigFiles([]configFile{f})
	}
	_, committed, err := writeConfigFile(ctx, ConfigApplyOptions{}, f, img.Raw, !img.Exists, &rec, verify)
	if !committed {
		return nil, err
	}
	f.Identity, f.Digest = rec.AfterIdentity, rec.AfterHash
	return &f, err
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
