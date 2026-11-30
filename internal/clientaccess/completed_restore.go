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
type restoreHistory interface {
	RestoreLinkedSnapshot(context.Context, string, bool, bool) (codexhistory.Report, error)
	UndoLinkedRestore(context.Context, string) error
}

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
			err = putConfigImageExpected(context.WithoutCancel(ctx), img, &write.written)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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

var testHookBeforeRestoreFailedPut func(path string)
var testHookPutConfigImage func(path string) error

func putConfigImage(ctx context.Context, img configImage) error {
	return putConfigImageExpected(ctx, img, nil)
}

func putConfigImageExpected(ctx context.Context, img configImage, expected *configFile) error {
	_, err := writeConfigImage(ctx, img, expected)
	return err
}

// 返回本次实际提交的身份和摘要，即使写后回读/目录同步失败也可用来安全补偿。
func writeConfigImage(ctx context.Context, img configImage, expected *configFile) (*configFile, error) {
	if testHookPutConfigImage != nil {
		if err := testHookPutConfigImage(img.Path); err != nil {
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
func (m *Manager) restoreSwitch(ctx context.Context, s *state, in Input, forwardWrites map[string]configFile) (out Result, retErr error) {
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
	if in.Action == "undoRestore" {
		if !s.RestoreStarted {
			return Result{}, errors.New("没有可撤回的还原")
		}
		var now accessSnapshot
		if err := m.loadRecord(m.snapshotDir(t), "before-restore.json", &now); err != nil {
			return Result{}, err
		}
		if err := verifyListenerForUndoRestore(current, snap, now, t, s.RestoreDone, s.UndoStarted); err != nil {
			return Result{}, err
		}
		if t.ListenerAttempt && now.Listener.Initialized && !current.Initialized && now.ListenerAccessHash == "" {
			return Result{}, errors.New("快照缺少原密钥摘要，无法在未初始化状态下撤回还原")
		}
		images, err := now.restoreFiles(t)
		if err != nil {
			return Result{}, err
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
				return Result{}, err
			}
			if err := m.verifyLocalSubscriptionURLs(ctx, current, undoChangedURLs); err != nil {
				return Result{}, err
			}
		}
		// 记录撤回前现场配置镜像，若后续恢复监听失败则收回已写回的配置文件，避免留下半恢复状态。
		preUndo := make([]undoConfigWrite, 0, len(images))
		for _, img := range images {
			f, raw, readErr := img.read()
			if readErr != nil {
				return Result{}, readErr
			}
			if written, ok := forwardWrites[img.Path]; ok {
				if f.Identity != written.Identity || f.Digest != written.Digest {
					return Result{}, fmt.Errorf("配置 %s 在还原后已由其他程序修改，已保留现场文件", img.Path)
				}
				f = written
			}
			preUndo = append(preUndo, undoConfigWrite{
				previous: configImage{Path: img.Path, Target: img.Target, Raw: raw, Exists: f.Identity != ""},
				written:  f,
			})
		}
		// 任何写动作前先持久化 UndoStarted=true，确保重试期间快照备份与调度受保护。
		if !s.UndoStarted {
			s.UndoStarted = true
			if err = m.save(s); err != nil {
				return Result{}, err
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
		writes := make([]undoConfigWrite, 0, len(images))
		for i, img := range images {
			before := preUndo[i]
			written, writeErr := writeConfigImage(ctx, img, &before.written)
			if written != nil {
				writes = append(writes, undoConfigWrite{previous: before.previous, written: *written})
			}
			if writeErr != nil {
				rbErr := m.rollbackUndoConfigs(ctx, current, writes)
				return Result{}, errors.Join(writeErr, rbErr)
			}
		}
		calledRestore := false
		if t.ListenerAttempt && listenerNeedsRestore(current, now.Listener, now.ListenerAccessHash) {
			calledRestore = true
			targetListener := now.Listener
			targetListener.AccessHash = now.ListenerAccessHash
			if err = m.restoreEndpoint(ctx, targetListener, current.Revision, current.AccessHash); err != nil {
				rbErr := m.rollbackUndoConfigs(ctx, current, writes)
				return Result{}, errors.Join(err, rbErr)
			}
		}
		if t.ListenerAttempt {
			afterUndo, snapErr := m.endpoint.Snapshot(ctx)
			if snapErr != nil {
				rbErr := m.rollbackUndoConfigs(ctx, current, writes)
				return Result{}, errors.Join(snapErr, rbErr)
			}
			if err = verifyPostRestoreListener(afterUndo, current, now.Listener, now.ListenerAccessHash, calledRestore); err != nil {
				rbErr := m.rollbackUndoConfigs(ctx, afterUndo, writes)
				return Result{}, errors.Join(err, rbErr)
			}
			if err = restoreAccessBaseline(s, now); err != nil {
				return Result{}, err
			}
			t.ExpectedRevision = afterUndo.Revision
			t.ExpectedAccessHash = afterUndo.AccessHash
		} else {
			afterUndo, snapErr := m.endpoint.Snapshot(ctx)
			if snapErr != nil {
				rbErr := m.rollbackUndoConfigs(ctx, current, writes)
				return Result{}, errors.Join(snapErr, rbErr)
			}
			if err = m.verifyLocalSubscriptionURLs(ctx, afterUndo, undoChangedURLs); err != nil {
				rbErr := m.rollbackUndoConfigs(ctx, afterUndo, writes)
				return Result{}, errors.Join(err, rbErr)
			}
			if err = restoreAccessBaseline(s, now); err != nil {
				return Result{}, err
			}
		}
		s.RestoreDone, s.RestoreStarted, s.RestoreHistory, s.UndoStarted = false, false, false, false
		if err = m.save(s); err != nil {
			return Result{}, err
		}
		return m.status(ctx, s, in.Profile)
	}
	if s.RestoreStarted {
		return Result{}, errors.New("请先撤回上次还原")
	}
	if in.Action == "restoreCompleted" {
		if err := verifyListenerForRestore(current, t); err != nil {
			return Result{}, err
		}
		if t.ListenerAttempt && snap.Listener.Initialized && !current.Initialized && snap.ListenerAccessHash == "" {
			return Result{}, errors.New("快照缺少原密钥摘要，无法在未初始化状态下恢复旧入口")
		}
	}
	images, err := snap.restoreFiles(t)
	if err != nil {
		return Result{}, err
	}
	var restoreChangedURLs []string
	if !t.ListenerAttempt {
		restoreChangedURLs, err = collectBatchLocalSubscriptionURLs(images, t, nil)
		if err != nil {
			return Result{}, err
		}
		if err := m.verifyLocalSubscriptionURLs(ctx, current, restoreChangedURLs); err != nil {
			return Result{}, err
		}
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
		if err := verifyListenerForRestore(current, t); err != nil {
			return Result{}, err
		}
		if len(images) > 0 {
			result.Message += "。配置将整体恢复到切换前，覆盖此后的编辑。可撤回本次还原。"
		}
		for _, img := range images {
			h.RestoreScope = append(h.RestoreScope, img.Path)
		}
		return result, nil
	}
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
	forwardWrites = make(map[string]configFile, len(images))
	defer func() {
		if retErr != nil {
			_, undoErr := m.restoreSwitch(context.WithoutCancel(ctx), s, Input{Action: "undoRestore", Token: t.ID, Profile: in.Profile}, forwardWrites)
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
		expected := captured[img.Path]
		written, writeErr := writeConfigImage(ctx, img, &expected)
		if written != nil {
			forwardWrites[img.Path] = *written
		}
		if writeErr != nil {
			return Result{}, writeErr
		}
		m.configProgress("写配置", i+1, len(images))
	}
	recordAccessStage(&h, "写配置", start)
	calledRestore := false
	if t.ListenerAttempt && listenerNeedsRestore(current, snap.Listener, snap.ListenerAccessHash) {
		calledRestore = true
		targetListener := snap.Listener
		targetListener.AccessHash = snap.ListenerAccessHash
		expectedCurrentHash := t.ExpectedAccessHash
		if expectedCurrentHash == "" {
			expectedCurrentHash = current.AccessHash
		}
		if err = m.restoreEndpoint(ctx, targetListener, current.Revision, expectedCurrentHash); err != nil {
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
	var beforeRestore accessSnapshot
	if readErr := m.loadRecord(m.snapshotDir(t), "before-restore.json", &beforeRestore); readErr != nil {
		return Result{}, readErr
	}
	if t.ListenerAttempt {
		if err = verifyPostRestoreListener(status.Listener, current, snap.Listener, snap.ListenerAccessHash, calledRestore); err != nil {
			return Result{}, err
		}
		beforeRestore.HasRestoredState = true
		beforeRestore.RestoredRevision = status.Listener.Revision
		beforeRestore.RestoredAccessHash = status.Listener.AccessHash
		if writeErr := codexhistory.WritePrivateRecord(m.snapshotDir(t), "before-restore.json", &beforeRestore); writeErr != nil {
			return Result{}, writeErr
		}
	} else if err = m.verifyLocalSubscriptionURLs(ctx, status.Listener, restoreChangedURLs); err != nil {
		return Result{}, err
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
	var changedURLs []string
	if !t.ListenerAttempt {
		var urlErr error
		changedURLs, urlErr = collectBatchLocalSubscriptionURLs(imgs, t, nil)
		if urlErr != nil {
			return true, urlErr
		}
		if len(changedURLs) > 0 {
			curListener, snapErr := m.endpoint.Snapshot(ctx)
			if snapErr != nil {
				return true, snapErr
			}
			if verifyErr := m.verifyLocalSubscriptionURLs(ctx, curListener, changedURLs); verifyErr != nil {
				return true, verifyErr
			}
		}
	}
	recordsByPath := make(map[string]ConfigFileRecord, len(t.Files))
	for _, rec := range t.Files {
		if !rec.Undo {
			recordsByPath[rec.LogicalPath] = rec
		}
	}
	var writes []undoConfigWrite
	for _, img := range imgs {
		cur, curRaw, readErr := img.read()
		if readErr != nil {
			return true, readErr
		}
		if (cur.Identity != "") == img.Exists && bytes.Equal(curRaw, img.Raw) {
			continue
		}
		rec, ok := recordsByPath[img.Path]
		if !ok {
			return true, fmt.Errorf("配置 %s 缺少写入记录，保留现场文件", img.Path)
		}
		if !img.Exists && cur.Identity != "" {
			if rec.AfterIdentity == "" || cur.Identity != rec.AfterIdentity || cur.Digest != rec.AfterHash {
				return true, fmt.Errorf("配置 %s 由其他程序新建，已保留现场文件", img.Path)
			}
		} else if img.Exists {
			isOriginal := cur.Identity == rec.BeforeIdentity && cur.Digest == rec.BeforeHash
			isInstalled := rec.AfterIdentity != "" && cur.Identity == rec.AfterIdentity && cur.Digest == rec.AfterHash
			if !isOriginal && !isInstalled {
				_, parseErr := parseConfigDoc(curRaw)
				// 任何未核验变更、文件被删除、非本批安装 inode 的替换，或可解析的有效 TOML 修改都保留用户现场；
				// 仅在 t.Verified=true 且本批已安装 inode 原地损坏不可解析时，维持既有整份备份恢复契约（TestFailedSwitchRestoresWholeConfig）。
				if !t.Verified || cur.Identity == "" || rec.AfterIdentity == "" || cur.Identity != rec.AfterIdentity || parseErr == nil {
					return true, fmt.Errorf("配置 %s 已被其他程序修改，已保留现场文件", img.Path)
				}
			}
		}
		if testHookBeforeRestoreFailedPut != nil {
			testHookBeforeRestoreFailedPut(img.Path)
		}
		written, writeErr := writeConfigImage(ctx, img, &cur)
		if writeErr != nil {
			return true, writeErr
		}
		if written != nil {
			writes = append(writes, undoConfigWrite{
				previous: configImage{Path: img.Path, Target: img.Target, Raw: curRaw, Exists: cur.Identity != ""},
				written:  *written,
			})
		}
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
		type linkedStateReader interface {
			LinkedBatchState(string) (string, bool, error)
		}
		if reader, ok := m.history.(linkedStateReader); ok {
			hState, finished, err := reader.LinkedBatchState(t.ID)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return Result{}, err
			}
			if err == nil && hState == "restoring" {
				hist, ok := m.history.(restoreHistory)
				if !ok {
					return Result{}, errors.New("历史还原服务未就绪，无法收尾中断的会话历史还原")
				}
				if undoErr := hist.UndoLinkedRestore(ctx, t.ID); undoErr != nil && !errors.Is(undoErr, codexhistory.ErrNoRestoreSnapshot) {
					return Result{}, fmt.Errorf("收尾中断的会话历史还原失败: %w", undoErr)
				}
				hState, finished, err = reader.LinkedBatchState(t.ID)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return Result{}, err
				}
			}
			if err == nil && !finished {
				return Result{}, fmt.Errorf("关联会话历史批次仍处于未完成状态（%s），无法解除恢复锁定", hState)
			}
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
	for _, img := range snapImgs {
		cur, raw, err := img.read()
		if err != nil {
			return Result{}, err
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
			return Result{}, err
		}
		nowField, err := imageSubscriptionField(nowByPath[img.Path])
		if err != nil {
			return Result{}, err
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
		case s.UndoStarted && url == nowField.stringValue():
			fallback = beforeField
		default:
			continue
		}
		if err := m.cleanRevokedSubscriptionField(ctx, current, cur, doc, url, fallback); err != nil {
			return Result{}, err
		}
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
	if err := putConfigImageExpected(ctx, img, &file); err != nil {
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
