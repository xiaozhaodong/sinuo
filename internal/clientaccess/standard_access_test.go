package clientaccess

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

type standardEndpoint struct {
	l               Listener
	activeHash      string
	mainPort        int
	optionsErr      error
	failExec        bool
	failChangeOnly  bool
	failRestoreOnce bool
	afterChange     func()
	afterRestore    func()
	onSnapshot      func() error
}

func newStandardEndpoint(initialized, enabled bool) *standardEndpoint {
	_, hashHex, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		panic(err)
	}
	l := Listener{
		Settings: Settings{
			Enabled:       enabled,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    28088,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		},
		Initialized: initialized,
		State:       "stopped",
	}
	if initialized {
		l.Revision = 2
		l.AccessHash = hashHex
	}
	if enabled {
		l.State = "running"
		l.ListenAddr = "127.0.0.1:28088"
	}
	return &standardEndpoint{l: l, activeHash: hashHex}
}

func (e *standardEndpoint) Snapshot(context.Context) (Listener, error) {
	if e.onSnapshot != nil {
		if err := e.onSnapshot(); err != nil {
			return e.l, err
		}
	}
	return e.l, nil
}

func (e *standardEndpoint) Change(_ context.Context, desired Settings, revision int64, secret string) (Listener, error) {
	if e.l.Revision != revision {
		return e.l, service.ErrCodexSubscriptionProxyRevisionConflict
	}
	if secret != "" {
		e.activeHash = hex.EncodeToString(service.HashCodexSubscriptionProxyAccessSecret(secret))
		e.l.AccessHash = e.activeHash
	}
	e.l.Settings = desired
	e.l.Initialized = true
	e.l.Revision = revision + 1
	if desired.Enabled {
		e.l.State = "running"
		e.l.ListenAddr = desired.ListenHost + ":28088"
	} else {
		e.l.State = "stopped"
		e.l.ListenAddr = ""
	}
	if e.failExec || e.failChangeOnly {
		e.l.State = "failed"
		if e.afterChange != nil {
			fn := e.afterChange
			e.afterChange = nil
			fn()
		}
		return e.l, errors.New("simulated listener start failure")
	}
	if e.afterChange != nil {
		fn := e.afterChange
		e.afterChange = nil
		fn()
	}
	return e.l, nil
}

func (e *standardEndpoint) ChangeChecked(ctx context.Context, desired Settings, revision int64, expectedCurrentHash, secret string) (Listener, error) {
	if expectedCurrentHash != "" && e.l.Initialized && e.l.AccessHash != expectedCurrentHash {
		return e.l, service.ErrCodexSubscriptionProxyRevisionConflict
	}
	return e.Change(ctx, desired, revision, secret)
}

func (e *standardEndpoint) Restore(_ context.Context, before Listener, revision int64) error {
	if e.l.Revision != revision {
		return service.ErrCodexSubscriptionProxyRevisionConflict
	}
	wasInit := e.l.Initialized
	wasSettings := e.l.Settings
	wasHash := e.l.AccessHash
	if !before.Initialized {
		e.l = Listener{
			Settings: Settings{
				Enabled:       false,
				Mode:          service.CodexSubscriptionProxyModeSubscription,
				ListenHost:    "127.0.0.1",
				ListenPort:    28088,
				WSCompression: service.CodexSubscriptionProxyCompressionAuto,
			},
			Initialized: false,
			Revision:    0,
			State:       "stopped",
		}
		e.activeHash = ""
		if e.failRestoreOnce {
			e.failRestoreOnce = false
			e.l.State = "failed"
			return errors.New("simulated restore listener failure")
		}
		if e.afterRestore != nil {
			fn := e.afterRestore
			e.afterRestore = nil
			fn()
		}
		return nil
	}
	e.l = before
	if !e.l.Initialized {
		e.l.Initialized = true
	}
	needDBWrite := !wasInit || wasSettings != before.Settings || (before.AccessHash != "" && wasHash != before.AccessHash)
	if !needDBWrite {
		e.l.Revision = revision
	} else if !wasInit {
		e.l.Revision = 1
	} else {
		e.l.Revision = revision + 1
	}
	if before.AccessHash != "" {
		e.activeHash = before.AccessHash
	}
	if e.failRestoreOnce {
		e.failRestoreOnce = false
		e.l.State = "failed"
		return errors.New("simulated restore listener failure")
	}
	if e.failExec {
		e.l.State = "failed"
		return errors.New("simulated restore listener failure")
	}
	if e.l.Enabled {
		e.l.State = "running"
		e.l.ListenAddr = e.l.ListenHost + ":28088"
	} else {
		e.l.State = "stopped"
		e.l.ListenAddr = ""
	}
	if e.afterRestore != nil {
		fn := e.afterRestore
		e.afterRestore = nil
		fn()
	}
	return nil
}

func (e *standardEndpoint) RestoreChecked(ctx context.Context, before Listener, revision int64, expectedCurrentHash string) error {
	if expectedCurrentHash != "" && e.l.AccessHash != expectedCurrentHash {
		return service.ErrCodexSubscriptionProxyRevisionConflict
	}
	return e.Restore(ctx, before, revision)
}

func assertNoStageFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".sinuo-config-") {
			t.Fatalf("unexpected leftover stage file %q in %s", entry.Name(), dir)
		}
	}
}

func (e *standardEndpoint) Options(_ context.Context, desired Settings, initial, supplied, _ string) (ConfigOptions, error) {
	if e.optionsErr != nil {
		return ConfigOptions{}, e.optionsErr
	}
	cfg := service.CodexSubscriptionProxyConfig{
		ListenHost: desired.ListenHost,
		ListenPort: desired.ListenPort,
	}
	hashHex := e.activeHash
	if initial != "" {
		hashHex = hex.EncodeToString(service.HashCodexSubscriptionProxyAccessSecret(initial))
		supplied = initial
	}
	hashBytes, _ := hex.DecodeString(hashHex)
	verify := func(raw string) bool {
		if len(hashBytes) == 0 {
			return false
		}
		prefix := "http://" + cfg.ListenAddr() + service.CodexSubscriptionProxyCapabilityPrefix
		rest, ok := strings.CutPrefix(raw, prefix)
		if !ok {
			return false
		}
		sec, ok := strings.CutSuffix(rest, service.CodexSubscriptionProxyCapabilitySuffix)
		return ok && service.VerifyCodexSubscriptionProxyAccessSecret(hashBytes, sec)
	}
	mainPort := e.mainPort
	if mainPort == 0 {
		mainPort = 8010
	}
	out := ConfigOptions{
		MainPort:              mainPort,
		VerifySubscriptionURL: verify,
	}
	if supplied != "" {
		if verify(supplied) {
			out.SubscriptionURL = supplied
		} else if service.VerifyCodexSubscriptionProxyAccessSecret(hashBytes, supplied) {
			out.SubscriptionURL = service.BuildCodexSubscriptionProxyAccessURL(cfg, supplied)
		} else {
			return out, errors.New("密钥不匹配")
		}
	}
	return out, nil
}

func (e *standardEndpoint) MainReady(context.Context) error { return nil }

func TestStandardAccessMissingCodexDirCreatesAndDetaches(t *testing.T) {
	parent := t.TempDir()
	home := filepath.Join(parent, ".codex") // 目录本身尚不存在
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil {
		t.Fatalf("status failed on missing dir: %v", err)
	}
	if st.ConfigExists {
		t.Fatalf("expected ConfigExists=false on empty dir")
	}

	preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview failed on missing dir: %v", err)
	}
	if len(preview.Issues) != 0 || preview.ConfigExists {
		t.Fatalf("unexpected preview issues=%v configExists=%v", preview.Issues, preview.ConfigExists)
	}

	done, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
	if err != nil {
		t.Fatalf("execute failed on missing dir: %v", err)
	}
	if done.State != "complete" || !done.Managed || done.AccessURL == "" {
		t.Fatalf("unexpected execute result: %+v", done)
	}
	raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil || !strings.Contains(string(raw), "openai_base_url") {
		t.Fatalf("config.toml not created as expected: err=%v raw=%q", err, string(raw))
	}

	detachPreview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil || len(detachPreview.Issues) != 0 {
		t.Fatalf("detach preview failed: err=%v issues=%v", err, detachPreview.Issues)
	}
	detached, err := m.Do(t.Context(), Input{Action: "execute", Token: detachPreview.Token})
	if err != nil || detached.State != "complete" || detached.Managed {
		t.Fatalf("detach execute failed: err=%v res=%+v", err, detached)
	}
	afterDetach, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("read detached config.toml: %v", err)
	}
	if strings.TrimSpace(string(afterDetach)) != "" {
		t.Fatalf("expected detached config.toml to have openai_base_url removed, got %q", string(afterDetach))
	}
}

func TestResolveMissingConfigPathRejectsDanglingSymlink(t *testing.T) {
	parent := t.TempDir()
	linkDir := filepath.Join(parent, ".codex")
	if err := os.Symlink(filepath.Join(parent, "nonexistent-target"), linkDir); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := resolveMissingConfigPath(filepath.Join(linkDir, "config.toml")); err == nil {
		t.Fatalf("expected dangling symlink directory to be rejected")
	}
}

func TestStandardAccessAutoRotatesSecretAndRestoresOldHashOnFailure(t *testing.T) {
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	oldHash := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	if !preview.AutoRotatedSecret || preview.NeedsSecret || len(preview.Issues) != 0 {
		t.Fatalf("expected AutoRotatedSecret=true without NeedsSecret/Issues, got auto=%v needs=%v issues=%v",
			preview.AutoRotatedSecret, preview.NeedsSecret, preview.Issues)
	}

	// 确定性故障注入：监听轮换完成后，仅首次 BeforeWrite 落盘记录注入失败，后续自动补偿落盘放行，验证立即回滚并恢复旧 AccessHash。
	persist := m.persist
	fault := errors.New("deterministic config BeforeWrite failure")
	faulted := false
	m.persist = func(dir, name string, value any) error {
		if !faulted {
			if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && st.Active.ListenerAttempt {
				faulted = true
				return fault
			}
		}
		return persist(dir, name, value)
	}

	failed, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
	if err != nil {
		t.Fatalf("execute returned unexpected error: %v", err)
	}
	if failed.State != "failed" || failed.Pending != nil {
		t.Fatalf("expected clean failed rollback without pending, got %+v", failed)
	}
	if ep.l.AccessHash != oldHash {
		t.Fatalf("expected old AccessHash %q to be restored after failure, got %q", oldHash, ep.l.AccessHash)
	}
	if _, statErr := os.Stat(filepath.Join(home, "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no config.toml left behind after failed blank enroll, got %v", statErr)
	}

	// 取消故障注入后正常执行应轮换为新哈希。
	m.persist = persist
	preview2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !preview2.AutoRotatedSecret || len(preview2.Issues) != 0 {
		t.Fatalf("second preview failed: err=%v auto=%v issues=%v", err, preview2.AutoRotatedSecret, preview2.Issues)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: preview2.Token})
	if err != nil || done.State != "complete" || !done.Managed || done.AccessURL == "" {
		t.Fatalf("second execute failed: err=%v res=%+v", err, done)
	}
	if ep.l.AccessHash == oldHash {
		t.Fatalf("expected AccessHash to rotate to new secret hash")
	}
}

func TestStandardAccessBlocksCustomConflicts(t *testing.T) {
	cases := []struct {
		name      string
		toml      string
		operation string
		wantKey   string
	}{
		{
			name:      "第三方 model_provider",
			toml:      "model_provider = \"myrelay\"\n",
			operation: "attach-main",
			wantKey:   "model_provider",
		},
		{
			name:      "外部 openai_base_url",
			toml:      "openai_base_url = \"https://relay.example.com/v1\"\n",
			operation: "attach-subscription",
			wantKey:   "openai_base_url",
		},
		{
			name:      "非受管同名 sinuoo 表",
			toml:      "[model_providers.sinuoo]\nbase_url = \"https://other.example.com/v1\"\n",
			operation: "attach-main",
			wantKey:   "model_providers.sinuoo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.toml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
			t.Cleanup(m.Close)

			st, err := m.Do(t.Context(), Input{Action: "status"})
			if err != nil {
				t.Fatalf("status failed: %v", err)
			}
			if !st.ConfigExists || len(st.StandardConflicts) == 0 {
				t.Fatalf("expected status to report ConfigExists & StandardConflicts, got exists=%v conflicts=%+v", st.ConfigExists, st.StandardConflicts)
			}

			preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: tc.operation, Standard: true})
			if err != nil {
				t.Fatalf("preview failed: %v", err)
			}
			if len(preview.StandardConflicts) == 0 || len(preview.Issues) == 0 {
				t.Fatalf("expected standard conflict blocker, got conflicts=%+v issues=%v", preview.StandardConflicts, preview.Issues)
			}
			if preview.AutoRotatedSecret || preview.CanCorrectURL || preview.CanAdopt {
				t.Fatalf("standard conflict must not enable auto-rotate/adopt/correctURL: %+v", preview)
			}
			matched := false
			for _, c := range preview.StandardConflicts {
				if c.Key == tc.wantKey {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("expected conflict key %q in %+v", tc.wantKey, preview.StandardConflicts)
			}
		})
	}
}

func newStandardHistoryFixture(t *testing.T, home, cfgText string, threads []struct{ id, provider string }) (string, string) {
	t.Helper()
	if cfgText != "" {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfgText), 0o600); err != nil {
			t.Fatalf("write config.toml: %v", err)
		}
	}
	dbFile := filepath.Join(home, "state_5.sqlite")
	dbPath := filepath.ToSlash(dbFile)
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	dbURL := url.URL{Scheme: "file", Path: dbPath}
	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE threads (
		id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL,
		rollout_path TEXT NOT NULL, archived INTEGER NOT NULL
	)`); err != nil {
		t.Fatalf("create threads: %v", err)
	}
	sessions := filepath.Join(home, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	for _, th := range threads {
		rollout := filepath.Join(sessions, th.id+".jsonl")
		body := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"model_provider\":%q,\"history_mode\":\"paginated\"}}\n{\"message\":\"msg\"}\n", th.id, th.provider)
		if err := os.WriteFile(rollout, []byte(body), 0o600); err != nil {
			t.Fatalf("write rollout: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO threads VALUES(?, ?, ?, ?, 0)`, th.id, th.provider, "/proj", rollout); err != nil {
			t.Fatalf("insert thread: %v", err)
		}
	}
	return dbFile, sessions
}

func assertThreadProviders(t *testing.T, dbFile string, want map[string]string) {
	t.Helper()
	dbPath := filepath.ToSlash(dbFile)
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	dbURL := url.URL{Scheme: "file", Path: dbPath}
	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	for id, wantProv := range want {
		var got string
		if err := db.QueryRow(`SELECT model_provider FROM threads WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query thread %s: %v", id, err)
		}
		if got != wantProv {
			t.Fatalf("thread %s provider=%q want %q", id, got, wantProv)
		}
	}
}

func TestGroup1RestoreAndUndoRejectExternallyRotatedSecret(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "t1", provider: "openai"}})

	ep := newStandardEndpoint(true, false)
	hashA := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	// 1) A -> 标准接入轮换 B -> 外部轮换 C -> restoreCompleted 必须报冲突且不覆盖 C、不改配置。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !p.AutoRotatedSecret {
		t.Fatalf("preview failed: err=%v p=%+v", err, p)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("execute failed: err=%v done=%+v", err, done)
	}
	hashB := ep.l.AccessHash
	cfgAfterEnroll, _ := os.ReadFile(filepath.Join(home, "config.toml"))

	// 用户单独轮换为 C
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash = hashC
	ep.activeHash = hashC
	ep.l.Revision++

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected previewRestore conflict after external secret rotation")
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("expected restoreCompleted conflict after external secret rotation")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("external secret C must remain active, got %q (A=%q B=%q)", ep.l.AccessHash, hashA, hashB)
	}
	cfgNow, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if string(cfgNow) != string(cfgAfterEnroll) {
		t.Fatalf("config.toml must stay unchanged on restore conflict")
	}
	assertThreadProviders(t, dbFile, map[string]string{"t1": "openai"})

	// 2) 未发生外部轮换时先正常还原为 A，再由用户外部轮换为 C，随后 undoRestore 必须报冲突且保留 C。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	dbFile2, _ := newStandardHistoryFixture(t, home2, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "t2", provider: "openai"}})
	ep2 := newStandardEndpoint(true, false)
	hashA2 := ep2.l.AccessHash
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done2, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || done2.State != "complete" {
		t.Fatalf("execute2 failed: %v %+v", err, done2)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: done2.BatchID}); err != nil {
		t.Fatalf("previewRestore failed: %v", err)
	}
	rolled, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: done2.BatchID})
	if err != nil || rolled.State != "rolledBack" || ep2.l.AccessHash != hashA2 {
		t.Fatalf("restoreCompleted failed: err=%v rolled=%+v hash=%q", err, rolled, ep2.l.AccessHash)
	}
	cfgAfterRestore, _ := os.ReadFile(filepath.Join(home2, "config.toml"))

	_, hashC2, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep2.l.AccessHash = hashC2
	ep2.activeHash = hashC2
	ep2.l.Revision++

	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done2.BatchID}); err == nil {
		t.Fatal("expected undoRestore conflict after post-restore external secret rotation")
	}
	if ep2.l.AccessHash != hashC2 {
		t.Fatalf("expected C2 preserved on undoRestore conflict, got %q", ep2.l.AccessHash)
	}
	cfgAfterUndoAttempt, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if string(cfgAfterUndoAttempt) != string(cfgAfterRestore) {
		t.Fatal("config.toml must remain untouched when undoRestore rejects external rotation")
	}
	assertThreadProviders(t, dbFile2, map[string]string{"t2": "openai"})
}

func TestGroup1CASConflictDoesNotUndoOtherWriterAndStartFailureRestoresOldSecret(t *testing.T) {
	// 1) 同版本同设置不同密钥：CAS 冲突方不能撤销另一成功写入者的密钥。
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	oldHash := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟另一个写入者从同一版本开始、先用完全相同的 Settings 和新密钥完成提交（Revision = 3）。
	_, otherHash, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.Settings.Enabled = true
	ep.l.Settings.Mode = service.CodexSubscriptionProxyModeSubscription
	ep.l.State = "running"
	ep.l.ListenAddr = "127.0.0.1:28088"
	ep.l.Revision++
	ep.l.AccessHash = otherHash
	ep.activeHash = otherHash

	// 本批绕过 precheck 模拟同时提交时在 Change 阶段撞到 CAS 冲突。
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	tTx := &transaction{
		Pending:            Pending{ID: "cas-tx", Operation: "attach-subscription", Target: "openai", State: "recovery"},
		Original:           p.Listener,
		OriginalAccessHash: oldHash,
		ExpectedRevision:   p.Listener.Revision,
		ExpectedAccessHash: oldHash,
		Intent:             m.draft.intent,
		BaselineKey:        baselineKey(m.draft.intent.Home, m.draft.intent.Profile),
	}
	s.Active = tTx
	if changeErr := m.change(t.Context(), &s, tTx, m.draft); !errors.Is(changeErr, service.ErrCodexSubscriptionProxyRevisionConflict) {
		t.Fatalf("expected CAS revision conflict, got %v", changeErr)
	}
	if err := m.compensate(t.Context(), &s, tTx); err != nil {
		t.Fatalf("compensate after CAS rejection failed: %v", err)
	}
	if ep.l.AccessHash != otherHash {
		t.Fatalf("CAS loser must NOT overwrite winner's secret hash %q, got %q", otherHash, ep.l.AccessHash)
	}

	// 2) 本批 CAS 成功落盘但监听启动失败：应能凭预期新哈希归属恢复原密钥 A。
	home2 := t.TempDir()
	ep2 := newStandardEndpoint(true, false)
	hashA := ep2.l.AccessHash
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), filepath.Join(t.TempDir(), "records2"), ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !p2.AutoRotatedSecret {
		t.Fatalf("preview2 failed: %v %+v", err, p2)
	}
	ep2.failExec = true
	res, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || res.State != "interrupted" || res.Pending == nil {
		t.Fatalf("expected interrupted state when both Change and Restore fail, got err=%v res=%+v", err, res)
	}
	// 恢复监听故障后按待恢复事务重试补偿，必须能凭预期新哈希归属恢复原密钥 A。
	ep2.failExec = false
	recovered2, err := m2.Do(t.Context(), Input{Action: "restore", Token: res.Pending.ID})
	if err != nil || recovered2.Pending != nil {
		t.Fatalf("restore after start failure failed: err=%v res=%+v", err, recovered2)
	}
	if ep2.l.AccessHash != hashA || ep2.l.Enabled {
		t.Fatalf("expected original secret hash %q and Enabled=false restored, got hash=%q enabled=%v", hashA, ep2.l.AccessHash, ep2.l.Enabled)
	}

	// 另测“CAS 成功但监听启动失败，随后即时自动恢复成功”场景（仅首次 Change 失败，Restore 成功）。
	home3 := t.TempDir()
	ep3 := newStandardEndpoint(true, false)
	hashA3 := ep3.l.AccessHash
	h3 := codexhistory.NewWithProcessChecks(home3, filepath.Join(t.TempDir(), "history3"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m3 := NewManager(t.Context(), filepath.Join(t.TempDir(), "records3"), ep3, h3, nil)
	t.Cleanup(m3.Close)
	p3, err := m3.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	ep3.failChangeOnly = true
	res3, err := m3.Do(t.Context(), Input{Action: "execute", Token: p3.Token})
	if err != nil || res3.State != "failed" || res3.Pending != nil {
		t.Fatalf("expected clean failed rollback when Change fails and Restore succeeds, got err=%v res=%+v", err, res3)
	}
	if ep3.l.AccessHash != hashA3 || ep3.l.Enabled {
		t.Fatalf("expected immediate rollback to hashA3 %q, got hash=%q enabled=%v", hashA3, ep3.l.AccessHash, ep3.l.Enabled)
	}
}

func TestGroup2DeferredBatchReloadFromDiskRestoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)

	running := true
	h := codexhistory.NewWithProcessChecks(home, historyRoot,
		nil,
		func(context.Context, []codexhistory.Store) error {
			if running {
				return errors.New("Codex 正在运行")
			}
			return nil
		})
	ep1 := newStandardEndpoint(true, false)
	hashOrigA := ep1.l.AccessHash
	m1 := NewManager(t.Context(), records, ep1, h, nil)

	secretB, hashB, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	p, err := m1.Do(t.Context(), Input{Action: "preview", Operation: "enable"})
	if err != nil {
		t.Fatal(err)
	}
	// 注入新密钥 B，模拟「已初始化密钥 A -> 轮换 B -> 延后」落盘。
	m1.mu.Lock()
	m1.draft.initialSecret = secretB
	m1.draft.report.NeedsSecret = false
	m1.draft.report.Issues = nil
	if err := m1.planFiles(t.Context(), &state{Baselines: map[string]*ConfigBaseline{}}, m1.draft); err != nil {
		m1.mu.Unlock()
		t.Fatal(err)
	}
	m1.draft.report.CanDefer = true
	m1.mu.Unlock()

	deferred, err := m1.Do(t.Context(), Input{Action: "defer", Token: p.Token})
	if err != nil || deferred.State != "pending" {
		t.Fatalf("defer failed: err=%v res=%+v", err, deferred)
	}
	if ep1.l.AccessHash != hashB {
		t.Fatalf("expected deferred listener rotated to hashB, got %q", ep1.l.AccessHash)
	}
	m1.Close()

	// 模拟重启：新建 Manager，磁盘读回后 Original.AccessHash 因 json:"-" 为空，旧哈希仅在 OriginalAccessHash。
	// 用户切回客户端接入页输入密钥 B（或重新预览确认）完成待办继续。
	running = false
	ep1.failExec = false
	m2 := NewManager(t.Context(), records, ep1, h, nil)
	t.Cleanup(m2.Close)

	st, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || st.Pending == nil {
		t.Fatalf("expected pending transaction after reload: err=%v st=%+v", err, st)
	}
	revPrev, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "enable", Token: st.Pending.ID, AccessSecret: secretB})
	if err != nil || len(revPrev.Issues) != 0 {
		t.Fatalf("review preview after reload failed: err=%v prev=%+v", err, revPrev)
	}
	cont, err := m2.Do(t.Context(), Input{Action: "execute", Token: revPrev.Token})
	if err != nil || cont.State != "complete" {
		t.Fatalf("execute after reload failed: err=%v res=%+v", err, cont)
	}

	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: cont.BatchID}); err != nil {
		t.Fatalf("previewRestore failed: %v", err)
	}
	rolled, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: cont.BatchID})
	if err != nil || rolled.State != "rolledBack" {
		t.Fatalf("restoreCompleted failed: err=%v res=%+v", err, rolled)
	}
	if ep1.l.AccessHash != hashOrigA {
		t.Fatalf("expected original hashA %q restored after deferred batch rollback, got %q", hashOrigA, ep1.l.AccessHash)
	}

	undone, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: cont.BatchID})
	if err != nil || undone.Pending != nil {
		t.Fatalf("undoRestore failed: err=%v res=%+v", err, undone)
	}
	if ep1.l.AccessHash != hashB {
		t.Fatalf("expected hashB %q restored after undoRestore, got %q", hashB, ep1.l.AccessHash)
	}
}

func TestGroup2PartialFailureRetryAndLegacySnapshotWithoutHash(t *testing.T) {
	// 1) 在文件已恢复、监听尚未恢复时注入失败，验证重试恢复成功。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	hashA := ep.l.AccessHash
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	// 注入一次监听恢复失败：首次 restoreCompleted 自动 undo 回 B 且重置 RestoreStarted，随后重试成功回到 A。
	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("expected restoreCompleted failure when listener restore fails")
	}
	if ep.l.AccessHash != hashB {
		t.Fatalf("expected auto-undo to keep hashB %q, got %q", hashB, ep.l.AccessHash)
	}
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	rolled, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})
	if err != nil || rolled.State != "rolledBack" || ep.l.AccessHash != hashA {
		t.Fatalf("retry restoreCompleted failed: err=%v rolled=%+v hash=%q", err, rolled, ep.l.AccessHash)
	}

	// 再测 undoRestore 中途写库成功但监听启动失败后的重试：UndoStarted 状态应允许安全重试并完整恢复 B。
	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail on simulated listener restore error")
	}
	if ep.l.AccessHash != hashB || ep.l.State != "failed" {
		t.Fatalf("expected DB hashB persisted with failed listener state, got hash=%q state=%q", ep.l.AccessHash, ep.l.State)
	}
	undoneRetry, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
	if err != nil || undoneRetry.CanUndoRestore || ep.l.AccessHash != hashB || ep.l.State != "running" {
		t.Fatalf("undoRestore retry failed: err=%v res=%+v listener=%+v", err, undoneRetry, ep.l)
	}

	// 再次还原回 A，接着测读取不含 ListenerAccessHash 的旧版快照。
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	// 2a) 先撤回上次还原，再模拟外部未初始化，restoreCompleted 应按外改拒绝（精确断言错误文案）。
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err != nil {
		t.Fatalf("undoRestore failed: %v", err)
	}
	ep.l.Initialized = false
	ep.l.AccessHash = ""
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if s.LastSwitch != nil {
		s.LastSwitch.ListenerAttempt = true
		s.LastSwitch.ExpectedRevision = ep.l.Revision
		s.LastSwitch.ExpectedAccessHash = ""
		s.LastSwitch.Intent.Desired = ep.l.Settings
		_ = m.save(&s)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "订阅监听已另行修改") {
		t.Fatalf("expected modified listener rejection, got %v", err)
	}

	// 2b) 真正可达的「旧版快照缺少原密钥摘要」：从未初始化恢复完成，before-restore.json 缺 ListenerAccessHash，undoRestore 必须精确拦截。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	_ = os.WriteFile(filepath.Join(home2, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done2, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "previewRestore", Token: done2.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "restoreCompleted", Token: done2.BatchID}); err != nil {
		t.Fatal(err)
	}
	var beforeRestore accessSnapshot
	snapDir2 := filepath.Join(records2, done2.BatchID)
	if err := codexhistory.ReadPrivateRecord(snapDir2, "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	beforeRestore.ListenerAccessHash = ""
	if err := codexhistory.WritePrivateRecord(snapDir2, "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	beforeTOML, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done2.BatchID}); err == nil || !strings.Contains(err.Error(), "快照缺少原密钥摘要") {
		t.Fatalf("expected legacy missing-hash error on undoRestore, got %v", err)
	}
	afterTOML, _ := os.ReadFile(filepath.Join(home2, "config.toml"))
	if ep2.l.Initialized || string(afterTOML) != string(beforeTOML) {
		t.Fatalf("legacy missing-hash rejection must keep listener uninitialized and config untouched")
	}
}

func TestGroup3ConcurrentConfigCreationAndInterruptedRestartRecovery(t *testing.T) {
	// 1a) 预览时无 config.toml，execute 前另一程序新建它：本批中止且外部文件逐字节保留。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	externalContent := []byte("# created by external user\nmodel_provider = \"openai\"\n")
	cfgPath := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfgPath, externalContent, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil {
		t.Fatal("expected execute to abort when config.toml created concurrently before execute")
	}
	gotExternal, err := os.ReadFile(cfgPath)
	if err != nil || string(gotExternal) != string(externalContent) {
		t.Fatalf("external config must be preserved byte-for-byte, err=%v got=%q", err, string(gotExternal))
	}

	// 1b) BeforeWrite 落盘后、实际替换前外部新建 config.toml：writeConfigFile 提交前校验中止，自动补偿保留外部文件并报冲突。
	home1b := t.TempDir()
	records1b := filepath.Join(t.TempDir(), "records1b")
	ep1b := newStandardEndpoint(false, false)
	h1b := codexhistory.NewWithProcessChecks(home1b, filepath.Join(t.TempDir(), "history1b"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m1b := NewManager(t.Context(), records1b, ep1b, h1b, nil)
	t.Cleanup(m1b.Close)
	p1b, err := m1b.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist1b := m1b.persist
	injected1b := false
	m1b.persist = func(dir, name string, value any) error {
		err := persist1b(dir, name, value)
		if !injected1b {
			if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && !st.Active.Verified {
				injected1b = true
				_ = os.WriteFile(filepath.Join(home1b, "config.toml"), externalContent, 0o600)
			}
		}
		return err
	}
	res1b, err := m1b.Do(t.Context(), Input{Action: "execute", Token: p1b.Token})
	if err != nil {
		t.Fatal(err)
	}
	if res1b.State != "interrupted" {
		t.Fatalf("expected interrupted state preserving external file on verify conflict, got %+v", res1b)
	}
	if got, _ := os.ReadFile(filepath.Join(home1b, "config.toml")); string(got) != string(externalContent) {
		t.Fatalf("external file must survive verify-window conflict, got %q", string(got))
	}

	// 2) 在「已记 BeforeWrite 意图、尚未安装（外部创建了文件）」处中断并重启恢复：必须保留外部文件。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, filepath.Join(t.TempDir(), "history2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist2 := m2.persist
	m2.persist = func(dir, name string, value any) error {
		if st, ok := value.(*state); ok && st.Active != nil && len(st.Active.Files) > 0 && !st.Active.Verified {
			_ = persist2(dir, name, value)
			_ = os.WriteFile(filepath.Join(home2, "config.toml"), externalContent, 0o600)
			return errors.New("simulated crash right after BeforeWrite")
		}
		return persist2(dir, name, value)
	}
	interrupted, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil || interrupted.Pending == nil {
		t.Fatalf("expected interrupted pending state, got err=%v res=%+v", err, interrupted)
	}
	m2.Close()

	m2Restart := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2Restart.Close)
	if _, err := m2Restart.Do(t.Context(), Input{Action: "restore", Token: interrupted.Pending.ID}); err == nil {
		t.Fatal("expected restore conflict preserving externally created file after BeforeWrite-only crash")
	}
	if got, _ := os.ReadFile(filepath.Join(home2, "config.toml")); string(got) != string(externalContent) {
		t.Fatalf("external file must survive crash recovery, got %q", string(got))
	}

	// 3) 「已经安装、尚未记 Verified」处中断后重启恢复：撤回本批写入的文件。
	home3 := t.TempDir()
	records3 := filepath.Join(t.TempDir(), "records3")
	ep3 := newStandardEndpoint(false, false)
	h3 := codexhistory.NewWithProcessChecks(home3, filepath.Join(t.TempDir(), "history3"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m3 := NewManager(t.Context(), records3, ep3, h3, nil)
	p3, err := m3.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	persist3 := m3.persist
	m3.persist = func(dir, name string, value any) error {
		if st, ok := value.(*state); ok && st.Active != nil && st.Active.Verified {
			return errors.New("crash before Verified persisted")
		}
		return persist3(dir, name, value)
	}
	res3, err := m3.Do(t.Context(), Input{Action: "execute", Token: p3.Token})
	if err != nil || res3.Pending == nil {
		t.Fatalf("expected interrupted pending state on Verified save crash, got err=%v res=%+v", err, res3)
	}
	m3.Close()

	// 重启新 Manager 调 restore：必须识别本批已安装文件并撤回之。
	m3Restart := NewManager(t.Context(), records3, ep3, h3, nil)
	t.Cleanup(m3Restart.Close)
	restored3, err := m3Restart.Do(t.Context(), Input{Action: "restore", Token: res3.Pending.ID})
	if err != nil || restored3.Pending != nil {
		t.Fatalf("restore after Verified-save crash failed: err=%v res=%+v", err, restored3)
	}
	if _, statErr := os.Stat(filepath.Join(home3, "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected installed config.toml removed on restart restore, got %v", statErr)
	}
}

func TestGroup3MissingMultiLevelDirAndSymlinkSafety(t *testing.T) {
	// 1) 缺失多级目录创建
	base := t.TempDir()
	multiHome := filepath.Join(base, "nested", "user", ".codex")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(multiHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview on multi-level missing dir failed: %v", err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("execute on multi-level missing dir failed: err=%v res=%+v", err, done)
	}
	if _, err := os.Stat(filepath.Join(multiHome, "config.toml")); err != nil {
		t.Fatalf("expected multi-level config.toml created: %v", err)
	}

	// 2) 悬空软链：配置写入端与 codexhistory 发现端均报错（不吞错，覆盖 P2-5）。
	danglingParent := t.TempDir()
	danglingLink := filepath.Join(danglingParent, "broken")
	if err := os.Symlink(filepath.Join(danglingParent, "does-not-exist"), danglingLink); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := resolveMissingConfigPath(filepath.Join(danglingLink, ".codex", "config.toml")); err == nil {
		t.Fatal("expected resolveMissingConfigPath to reject dangling ancestor symlink")
	}
	hd := codexhistory.NewWithProcessChecks(filepath.Join(danglingLink, ".codex"), filepath.Join(t.TempDir(), "hd"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	if _, err := hd.ResolveLinkedConfig(""); err == nil {
		t.Fatal("expected codexhistory.ResolveLinkedConfig to propagate dangling ancestor symlink error (P2-5)")
	}

	// 3) 合法祖先软链 + 提交前祖先改指新目标：断言新目标下未建目录或配置。
	realA := filepath.Join(t.TempDir(), "real-a")
	realB := filepath.Join(t.TempDir(), "real-b")
	if err := os.MkdirAll(realA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(realB, 0o700); err != nil {
		t.Fatal(err)
	}
	linkBase := t.TempDir()
	ancestorLink := filepath.Join(linkBase, "codex-root")
	if err := os.Symlink(realA, ancestorLink); err != nil {
		t.Fatal(err)
	}
	before := configFile{
		LogicalPath: filepath.Join(ancestorLink, ".codex", "config.toml"),
		Path:        filepath.Join(realA, ".codex", "config.toml"),
		Mode:        configDefaultMode,
		Digest:      configHash(nil),
	}
	_ = os.Remove(ancestorLink)
	if err := os.Symlink(realB, ancestorLink); err != nil {
		t.Fatal(err)
	}
	if _, _, err := writeConfigFile(t.Context(), ConfigApplyOptions{}, before, []byte("openai_base_url='http://127.0.0.1:28088'\n"), false, &ConfigFileRecord{}, func() error { return nil }); err == nil {
		t.Fatal("expected writeConfigFile to detect redirected ancestor symlink")
	}
	if _, err := os.Stat(filepath.Join(realB, ".codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("redirected target must not have directory created, got %v", err)
	}
}

func TestGroup4UnifiedStandardConflictOwnership(t *testing.T) {
	checkThreeEntrypoints := func(t *testing.T, home string, baseline *ConfigBaseline, shared []*ConfigBaseline, wantConflict bool, wantPathSuffix string) {
		t.Helper()
		ep := newStandardEndpoint(true, false)
		opts := ConfigOptions{Home: home, Profile: "work", Baseline: baseline, SharedBaselines: shared}
		if len(shared) > 0 {
			opts.SharedBaseline = shared[0]
		}
		epOpts, err := ep.Options(t.Context(), ep.l.Settings, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		opts.MainPort = epOpts.MainPort
		opts.VerifySubscriptionURL = epOpts.VerifySubscriptionURL

		exists, conflicts, err := InspectStandardConfig(opts)
		if err != nil || !exists {
			t.Fatalf("InspectStandardConfig failed: exists=%v err=%v", exists, err)
		}
		if (len(conflicts) > 0) != wantConflict {
			t.Fatalf("InspectStandardConfig wantConflict=%v got %+v", wantConflict, conflicts)
		}
		if wantConflict && wantPathSuffix != "" && !strings.HasSuffix(conflicts[0].Path, wantPathSuffix) {
			t.Fatalf("expected conflict path suffix %q, got %+v", wantPathSuffix, conflicts)
		}

		for _, op := range []string{"attach-subscription", "attach-main"} {
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
			if baseline != nil || len(shared) > 0 {
				s := state{Baselines: map[string]*ConfigBaseline{}}
				if baseline != nil {
					s.Baselines[baselineKey(home, baseline.Profile)] = baseline
				}
				for _, sb := range shared {
					sbCopy := sb.clone()
					if sbCopy.Home != "" {
						if realHome, err := filepath.EvalSymlinks(sbCopy.Home); err == nil {
							sbCopy.Home = realHome
						}
					}
					s.Baselines[baselineKey(sbCopy.Home, sbCopy.Profile)] = sbCopy
				}
				_ = m.save(&s)
			}
			prevHash := ep.l.AccessHash
			p, err := m.Do(t.Context(), Input{Action: "preview", Operation: op, Profile: "work", Standard: true})
			m.Close()
			if err != nil {
				t.Fatalf("preview %s failed: %v", op, err)
			}
			if (len(p.StandardConflicts) > 0) != wantConflict {
				t.Fatalf("preview %s wantConflict=%v got %+v (issues=%v)", op, wantConflict, p.StandardConflicts, p.Issues)
			}
			if wantConflict && (p.AutoRotatedSecret || ep.l.AccessHash != prevHash) {
				t.Fatalf("blocked preview must not rotate secret")
			}
		}
	}

	t.Run("独立 work.config.toml 继承顶层第三方 provider", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"thirdparty\"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(home, "work.config.toml"), []byte("model = \"gpt-5\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("旧式 profiles.work 继承顶层第三方 provider", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"thirdparty\"\n[profiles.work]\nmodel = \"gpt-5\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("自建并选用 sinuoo 在三处一致拦截", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"sinuoo\"\n[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"https://custom.invalid/v1\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("基线仅登记旧 sinuo 但另有自建 sinuoo 表", func(t *testing.T) {
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		mainPath := filepath.Join(realHome, "config.toml")
		_ = os.WriteFile(mainPath, []byte("[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"https://custom.invalid/v1\"\n"), 0o600)
		shared := &ConfigBaseline{
			Home:    realHome,
			Profile: "other",
			Files:   []ConfigBaselineFile{{LogicalPath: mainPath, Path: mainPath, ProviderRegistered: true, ProviderName: "sinuo"}},
		}
		checkThreeEntrypoints(t, realHome, nil, []*ConfigBaseline{shared}, true, "config.toml")
	})

	t.Run("其他 Profile 合法登记共享 sinuoo 表时允许标准接入", func(t *testing.T) {
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		mainPath := filepath.Join(realHome, "config.toml")
		_ = os.WriteFile(mainPath, []byte("[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"http://127.0.0.1:8010/v1\"\n"), 0o600)
		shared := &ConfigBaseline{
			Home:    realHome,
			Profile: "other",
			Files:   []ConfigBaselineFile{{LogicalPath: mainPath, Path: mainPath, ProviderRegistered: true, ProviderName: ManagedProvider}},
		}
		checkThreeEntrypoints(t, realHome, nil, []*ConfigBaseline{shared}, false, "")
	})
}

func TestGroup5AutoRotateScopedToStandardOnly(t *testing.T) {
	home := t.TempDir()
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	stdPrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || !stdPrev.AutoRotatedSecret || stdPrev.NeedsSecret || len(stdPrev.Issues) != 0 {
		t.Fatalf("standard preview must auto-rotate: err=%v prev=%+v", err, stdPrev)
	}
	_, _ = m.Do(t.Context(), Input{Action: "cancel", Token: stdPrev.Token})

	advPrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "enable"})
	if err != nil || advPrev.AutoRotatedSecret || !advPrev.NeedsSecret {
		t.Fatalf("advanced enable must NOT auto-rotate secret: err=%v prev=%+v", err, advPrev)
	}
	_, _ = m.Do(t.Context(), Input{Action: "cancel", Token: advPrev.Token})

	secret, hashHex, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.AccessHash = hashHex
	ep.activeHash = hashHex
	validURL := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secret)
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("openai_base_url = \""+validURL+"\"\n"), 0o600)

	reusePrev, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || reusePrev.AutoRotatedSecret || reusePrev.NeedsSecret || len(reusePrev.Issues) != 0 {
		t.Fatalf("existing verifiable URL must be reused without rotation: err=%v prev=%+v", err, reusePrev)
	}
}

func TestGroup6HeadGrowthConfirmationBinding(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, sessions := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "short-1", provider: "local"},
	})

	ep := newStandardEndpoint(true, false)
	ep.l.Settings.Enabled = true
	ep.l.State = "running"
	ep.l.ListenAddr = "127.0.0.1:28088"
	running := false
	h := codexhistory.NewWithProcessChecks(home, historyRoot,
		nil,
		func(context.Context, []codexhistory.Store) error {
			if running {
				return errors.New("Codex 正在运行")
			}
			return nil
		})
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || p.History == nil || p.History.Logs.GrownFiles == 0 {
		t.Fatalf("expected grownFiles > 0 preview, got err=%v h=%+v", err, p.History)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token, ConfirmHeadGrowth: false}); err == nil {
		t.Fatal("expected execute without ConfirmHeadGrowth to be rejected")
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local"})

	running = true
	pDefer, err := m.Do(t.Context(), Input{Action: "preview", Operation: "disable"})
	if err != nil || !pDefer.CanDefer || pDefer.History == nil || pDefer.History.Logs.GrownFiles == 0 {
		t.Fatalf("expected deferable preview with grownFiles > 0, got err=%v p=%+v", err, pDefer)
	}
	if _, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer.Token, ConfirmHeadGrowth: false}); err == nil {
		t.Fatal("expected defer without ConfirmHeadGrowth to be rejected")
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local"})

	deferred, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer.Token, ConfirmHeadGrowth: true})
	if err != nil || deferred.State != "pending" {
		t.Fatalf("defer with ConfirmHeadGrowth failed: err=%v res=%+v", err, deferred)
	}

	// 新增第二个短历史文件，改变增长文件清单指纹后，continue 必须落回 review。
	running = false
	rollout2 := filepath.Join(sessions, "short-2.jsonl")
	_ = os.WriteFile(rollout2, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"short-2\",\"model_provider\":\"local\"}}\n"), 0o600)
	dbURL2 := url.URL{Scheme: "file", Path: filepath.ToSlash(dbFile)}
	db, _ := sql.Open("sqlite", dbURL2.String())
	_, _ = db.Exec(`INSERT INTO threads VALUES('short-2', 'local', '/proj', ?, 0)`, rollout2)
	_ = db.Close()

	reviewed, err := m.Do(t.Context(), Input{Action: "continue", Token: deferred.BatchID})
	if err != nil || reviewed.Pending == nil || reviewed.Pending.State != "review" {
		t.Fatalf("expected review state when growth scope changed while waiting, got err=%v res=%+v", err, reviewed)
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local", "short-2": "local"})

	if _, err := m.Do(t.Context(), Input{Action: "reverse", Token: deferred.BatchID}); err != nil {
		t.Fatal(err)
	}
	running = true
	pDefer2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "disable"})
	if err != nil {
		t.Fatal(err)
	}
	deferred2, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer2.Token, ConfirmHeadGrowth: true})
	if err != nil || deferred2.State != "pending" {
		t.Fatal(err)
	}
	running = false
	done, err := m.Do(t.Context(), Input{Action: "continue", Token: deferred2.BatchID})
	if err != nil || done.State != "complete" {
		t.Fatalf("expected continue with unchanged growth scope to succeed, got err=%v res=%+v", err, done)
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": ManagedProvider, "short-2": ManagedProvider})

	homeEq := t.TempDir()
	_, _ = newStandardHistoryFixture(t, homeEq, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "eq-1", provider: "openai"}})
	epEq := newStandardEndpoint(false, false)
	hEq := codexhistory.NewWithProcessChecks(homeEq, filepath.Join(t.TempDir(), "history-eq"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mEq := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-eq"), epEq, hEq, nil)
	t.Cleanup(mEq.Close)
	pEq, err := mEq.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || pEq.History.Logs.GrownFiles != 0 {
		t.Fatalf("expected equal-length grownFiles=0, got err=%v h=%+v", err, pEq.History)
	}
	doneEq, err := mEq.Do(t.Context(), Input{Action: "execute", Token: pEq.Token, ConfirmHeadGrowth: false})
	if err != nil || doneEq.State != "complete" {
		t.Fatalf("equal-length execute without ConfirmHeadGrowth should succeed, got err=%v res=%+v", err, doneEq)
	}
}

func TestRound2P0_UndoRestoreRejectsExternalRotationBeforeClosingSnapshot(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash
	urlB := done.AccessURL
	if urlB == "" {
		t.Fatal("expected non-empty AccessURL after attach-subscription execute")
	}
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	// Restore 刚把库写回 B，紧接着尚未结束 undoRestore 读取最终 Snapshot 前，另一写者外部轮换到 C。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.afterRestore = func() {
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
	}
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail when listener rotated to C before closing snapshot")
	}
	if ep.l.AccessHash != hashC || ep.activeHash != hashC {
		t.Fatalf("expected external key C %q preserved, got %q", hashC, ep.l.AccessHash)
	}
	if cfgAfterUndoErr, rerr := os.ReadFile(filepath.Join(home, "config.toml")); rerr != nil {
		t.Fatal(rerr)
	} else if strings.Contains(string(cfgAfterUndoErr), urlB) || strings.Contains(string(cfgAfterUndoErr), "openai_base_url") {
		t.Fatalf("rollbackUndoConfigs must revoke urlB %q after undoRestore failure, got %q", urlB, string(cfgAfterUndoErr))
	}
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if !s.UndoStarted || !s.RestoreStarted || s.LastSwitch.ExpectedAccessHash != hashB {
		t.Fatalf("expected recovery state preserved without adopting C, state=%+v expectedHash=%q", s, s.LastSwitch.ExpectedAccessHash)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil {
		t.Fatal("restoreCompleted must remain blocked and must NOT resurrect A")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("key C %q must stay active, got %q", hashC, ep.l.AccessHash)
	}

	// P1-5: 重启后执行 keepRestoreCurrent，保留当前 C 与现场配置，解除恢复中门禁且不重新启用 B。
	mRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(mRestart.Close)
	kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
	if err != nil || kept.RestoreIncomplete || kept.CanUndoRestore || ep.l.AccessHash != hashC {
		t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v hash=%q", err, kept, ep.l.AccessHash)
	}
	if _, err := os.Stat(filepath.Join(records, done.BatchID, "before.json")); err != nil {
		t.Fatalf("keepRestoreCurrent must preserve backup dir, got %v", err)
	}
	if prevAfter, perr := mRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true}); perr != nil {
		t.Fatalf("expected preview unblocked after keepRestoreCurrent, got %v", perr)
	} else {
		_, _ = mRestart.Do(t.Context(), Input{Action: "cancel", Token: prevAfter.Token})
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("old secret B must NOT be reactivated; expected C %q, got %q", hashC, ep.l.AccessHash)
	}
	if cfgAfterKeep, rerr := os.ReadFile(filepath.Join(home, "config.toml")); rerr != nil {
		t.Fatal(rerr)
	} else if strings.Contains(string(cfgAfterKeep), urlB) || strings.Contains(string(cfgAfterKeep), "openai_base_url") {
		t.Fatalf("keepRestoreCurrent must leave urlB %q absent from config.toml, got %q", urlB, string(cfgAfterKeep))
	}
}

func TestRound2P0_RestoreCompletedFailsOnBeforeRestoreReadError(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	injectedOnce := false
	m.readRecord = func(dir, name string, dst any) error {
		if name == "before-restore.json" && !injectedOnce {
			if _, ok := dst.(*accessSnapshot); ok {
				injectedOnce = true
				return errors.New("simulated read error on before-restore.json")
			}
		}
		return codexhistory.ReadPrivateRecord(dir, name, dst)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "simulated read error on before-restore.json") {
		t.Fatalf("expected restoreCompleted to fail on before-restore.json read error, got %v", err)
	}
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	if s.RestoreDone {
		t.Fatalf("RestoreDone must remain false when before-restore.json could not be updated")
	}
}

func TestRound2P1_1_UndoStartedProtectsBackupAcrossRestart(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}

	ep.failRestoreOnce = true
	if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to fail on listener start")
	}
	m.Close()

	// 模拟应用重启：新建 Manager 实例，RestoreIncomplete=true 期间绝不允许清理备份、重开预览/执行或手动启动入口。
	m2 := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m2.Close)

	st, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || !st.RestoreIncomplete || !st.CanUndoRestore {
		t.Fatalf("expected RestoreIncomplete=true and CanUndoRestore=true after restart, got err=%v st=%+v", err, st)
	}
	if _, err := m2.Do(t.Context(), Input{Action: "discardBackup", Token: done.BatchID}); err == nil {
		t.Fatal("discardBackup must be rejected while UndoStarted is true")
	}
	if _, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true}); err == nil {
		t.Fatal("preview must be rejected while UndoStarted is true")
	}
	if _, err := m2.Do(t.Context(), Input{Action: "startManualEntry"}); err == nil {
		t.Fatal("startManualEntry must be rejected while UndoStarted is true")
	}

	// 重试 undoRestore 必须成功恢复 B 且清理恢复态。
	retried, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
	if err != nil || retried.RestoreIncomplete || retried.CanUndoRestore || ep.l.AccessHash != hashB || ep.l.State != "running" {
		t.Fatalf("undoRestore retry failed: err=%v retried=%+v listener=%+v", err, retried, ep.l)
	}
}

func TestRound2P1_2_CompensateAbortsBeforeFileOrHistoryRollbackOnExternalRotation(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "t-comp", provider: "sinuoo"},
	})
	cfgPath := filepath.Join(home, "config.toml")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}

	// 在配置写入完成、最终检查前（transaction.go:276 ep.Snapshot）触发外部轮换为 C，
	// 随后进入 compensate 时必须在动配置文件或回滚历史之前中止。
	_, hashC1, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	rotatedInFlight := false
	ep.onSnapshot = func() error {
		if rotatedInFlight {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && strings.Contains(string(raw), "openai_base_url") {
			rotatedInFlight = true
			ep.l.Revision++
			ep.l.AccessHash = hashC1
			ep.activeHash = hashC1
		}
		return nil
	}
	res1, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !rotatedInFlight || res1.State != "interrupted" {
		t.Fatalf("expected execute to enter interrupted preserving C, err=%v rotated=%v res=%+v", err, rotatedInFlight, res1)
	}
	cfgAfterAbort, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(cfgAfterAbort), "openai_base_url") {
		t.Fatalf("compensate must abort before rolling back config.toml, got %q", string(cfgAfterAbort))
	}
	assertThreadProviders(t, dbFile, map[string]string{"t-comp": "openai"})
	if ep.l.AccessHash != hashC1 {
		t.Fatalf("external key C1 must remain active, got %q", ep.l.AccessHash)
	}

	// 另测中断恢复入口：配置已写 & 历史已记录，外部先轮换到 C 后手动触发 restore，compensate 必须在回滚配置/历史前中止。
	home2 := t.TempDir()
	records2 := filepath.Join(t.TempDir(), "records2")
	historyRoot2 := filepath.Join(t.TempDir(), "history2")
	dbFile2, _ := newStandardHistoryFixture(t, home2, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "t-comp-2", provider: "sinuoo"},
	})
	cfgPath2 := filepath.Join(home2, "config.toml")
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(home2, historyRoot2, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), records2, ep2, h2, nil)
	t.Cleanup(m2.Close)

	p2, err := m2.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done2, err := m2.Do(t.Context(), Input{Action: "execute", Token: p2.Token})
	if err != nil {
		t.Fatal(err)
	}
	// 把已完成的交易构造为待补偿状态，并模拟外部轮换为 C。
	writtenCfg, err := os.ReadFile(cfgPath2)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := m2.read()
	if err != nil {
		t.Fatal(err)
	}
	activeCopy := *s2.LastSwitch
	activeCopy.State = "interrupted"
	s2.Active = &activeCopy
	s2.LastSwitch = nil
	if err := m2.save(&s2); err != nil {
		t.Fatal(err)
	}
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep2.l.Revision++
	ep2.l.AccessHash = hashC
	ep2.activeHash = hashC

	if _, err := m2.Do(t.Context(), Input{Action: "restore", Token: done2.BatchID}); err == nil {
		t.Fatal("expected compensate/restore to abort before touching config/history on external rotation C")
	}
	gotCfg, _ := os.ReadFile(cfgPath2)
	if string(gotCfg) != string(writtenCfg) {
		t.Fatalf("compensate must abort before modifying config.toml: got %q want %q", string(gotCfg), string(writtenCfg))
	}
	assertThreadProviders(t, dbFile2, map[string]string{"t-comp-2": "openai"})
	if ep2.l.AccessHash != hashC {
		t.Fatalf("external key C must remain intact, got %q", ep2.l.AccessHash)
	}
}

func TestRound2P1_2_RestoreRefusesRevokedURLWhenListenerAttemptFalse(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	ep := newStandardEndpoint(true, false) // Initialized=true, Enabled=false
	secretA, hashA, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash = hashA
	ep.activeHash = hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	initialTOML := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
	dbFile, _ := newStandardHistoryFixture(t, home, initialTOML, []struct{ id, provider string }{
		{id: "t-stopped-main", provider: "openai"},
	})

	h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	// 从已停用入口切到主端口：只移除 openai_base_url，不修改监听（ListenerAttempt == false）。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	mainTOML, _ := os.ReadFile(cfgPath)

	// 随后用户外部轮换了订阅密钥 A -> C，此时还原（previewRestore & restoreCompleted）绝不能把已吊销的 urlA 写回配置。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash = hashC
	ep.activeHash = hashC

	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "已失效或密钥已轮换") {
		t.Fatalf("expected previewRestore to reject writing revoked subscription URL back, got %v", err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "已失效或密钥已轮换") {
		t.Fatalf("expected restoreCompleted to reject writing revoked subscription URL back, got %v", err)
	}
	afterCfg, _ := os.ReadFile(cfgPath)
	if string(afterCfg) != string(mainTOML) {
		t.Fatalf("config.toml must remain untouched, got %q", string(afterCfg))
	}
	assertThreadProviders(t, dbFile, map[string]string{"t-stopped-main": ManagedProvider})
	if ep.l.AccessHash != hashC {
		t.Fatalf("key C must stay intact, got %q", ep.l.AccessHash)
	}
}

func TestRound2P1_3_PinnedDirRootBlocksSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(realBase, "parent")
	codexDir := filepath.Join(parent, ".codex")
	attackerDir := filepath.Join(realBase, "attacker")
	backupDir := filepath.Join(realBase, "backup-codex")
	_ = os.MkdirAll(codexDir, 0o700)
	_ = os.MkdirAll(attackerDir, 0o700)
	targetPath := filepath.Join(codexDir, "config.toml")
	attackerFile := filepath.Join(attackerDir, "config.toml")
	_ = os.WriteFile(attackerFile, []byte("attacker = true\n"), 0o600)

	// 1) 在 openVerifiedConfigDir 之后、verifyConfigDirIdentity 之前把 .codex 掉包为指向 attackerDir 的软链接。
	beforeCreate := configFile{LogicalPath: targetPath, Path: targetPath, Mode: 0o600, Digest: configHash(nil)}
	testHookAfterOpenConfigDir = func(dir, _ string) {
		_ = os.Rename(dir, backupDir)
		_ = os.Symlink(attackerDir, dir)
	}
	t.Cleanup(func() { testHookAfterOpenConfigDir = nil; testHookBeforeConfigCommit = nil })

	_, _, err = writeConfigFile(t.Context(), ConfigApplyOptions{}, beforeCreate, []byte("new = true\n"), false, &ConfigFileRecord{AfterHash: configHash([]byte("new = true\n"))}, func() error { return nil })
	testHookAfterOpenConfigDir = nil
	if err == nil {
		t.Fatal("expected writeConfigFile to abort when directory swapped after open")
	}
	gotAttacker, _ := os.ReadFile(attackerFile)
	if string(gotAttacker) != "attacker = true\n" {
		t.Fatalf("attacker file must remain untouched, got %q", string(gotAttacker))
	}

	// 还原真实 .codex 目录并写入受管配置；测试在 verifyConfigDirIdentity 之后、真正提交删除前掉包为软链接。
	_ = os.Remove(codexDir)
	_ = os.Rename(backupDir, codexDir)
	_ = os.WriteFile(targetPath, []byte("managed = true\n"), 0o600)
	readBack, _, readErr := readConfigFile(targetPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	backupRemoveDir := filepath.Join(realBase, "backup-remove")
	testHookBeforeConfigCommit = func(dir, _ string) {
		_ = os.Rename(dir, backupRemoveDir)
		_ = os.Symlink(attackerDir, dir)
	}
	_, _, removeErr := writeConfigFile(t.Context(), ConfigApplyOptions{}, readBack, nil, true, &ConfigFileRecord{AfterHash: configHash(nil)}, func() error { return nil })
	testHookBeforeConfigCommit = nil
	if removeErr == nil {
		t.Fatal("expected writeConfigFile remove to report directory swap after commit")
	}
	gotAttackerAfterRemove, err := os.ReadFile(attackerFile)
	if err != nil || string(gotAttackerAfterRemove) != "attacker = true\n" {
		t.Fatalf("attacker file must NEVER be deleted via pinned dirRoot, err=%v got=%q", err, string(gotAttackerAfterRemove))
	}
}

func TestRound2P1_3_RestoreFailedConfigVerifiesIdentityAtCommit(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, "config.toml")
	triggered := false
	ep.onSnapshot = func() error {
		if triggered {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && strings.Contains(string(raw), "openai_base_url") {
			triggered = true
			return errors.New("simulated post-write snapshot failure")
		}
		return nil
	}
	userSaved := "model_provider = \"mycustom\"\n"
	hookFired := false
	testHookBeforeRestoreFailedPut = func(path string) {
		hookFired = true
		_ = os.WriteFile(path, []byte(userSaved), 0o600)
	}
	t.Cleanup(func() { testHookBeforeRestoreFailedPut = nil })

	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !triggered || !hookFired || res.State != "interrupted" {
		t.Fatalf("expected execute compensation to abort keeping user file, err=%v triggered=%v hookFired=%v res=%+v", err, triggered, hookFired, res)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil || string(got) != userSaved {
		t.Fatalf("user file created right before restoreFailedConfig commit must be preserved, err=%v got=%q", err, string(got))
	}
}

func TestRound2P1_4_CustomizedDetachedSinuooTableBlocked(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 先主端口接入（写入 [model_providers.sinuoo]），再 detach 保留该表并保留 ProviderRegistered 基线。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatal(err)
	}

	// 用户自行篡改该保留下来的 [model_providers.sinuoo] 表为第三方中转。
	cfgPath := filepath.Join(realHome, "config.toml")
	customized := "[model_providers.sinuoo]\nname = \"MyRelay\"\nbase_url = \"https://relay.example.com/v1\"\nenv_key = \"CUSTOM_KEY\"\n"
	if err := os.WriteFile(cfgPath, []byte(customized), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st.StandardConflicts) == 0 {
		t.Fatalf("status must report standard conflict after detached sinuoo customized, err=%v st=%+v", err, st)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must report standard conflict after detached sinuoo customized, err=%v prev=%+v", op, err, prev)
		}
	}
}

func TestRound2P2_1_ConfigHomeAndLegacyProfileResult(t *testing.T) {
	homeEmpty := t.TempDir()
	realEmpty, _ := filepath.EvalSymlinks(homeEmpty)
	epEmpty := newStandardEndpoint(false, false)
	hEmpty := codexhistory.NewWithProcessChecks(realEmpty, filepath.Join(t.TempDir(), "history-empty"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mEmpty := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-empty"), epEmpty, hEmpty, nil)
	t.Cleanup(mEmpty.Close)

	stEmpty, err := mEmpty.Do(t.Context(), Input{Action: "status"})
	if err != nil || stEmpty.ConfigHome != realEmpty || len(stEmpty.ConfigPaths) != 0 {
		t.Fatalf("expected ConfigHome=%q for empty custom CODEX_HOME, got err=%v st=%+v", realEmpty, err, stEmpty)
	}

	homeLegacy := t.TempDir()
	realLegacy, _ := filepath.EvalSymlinks(homeLegacy)
	_ = os.WriteFile(filepath.Join(realLegacy, "config.toml"), []byte("[profiles.work]\nmodel = \"gpt-5\"\n"), 0o600)
	hLegacy := codexhistory.NewWithProcessChecks(realLegacy, filepath.Join(t.TempDir(), "history-legacy"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mLegacy := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-legacy"), newStandardEndpoint(false, false), hLegacy, nil)
	t.Cleanup(mLegacy.Close)

	stLegacy, err := mLegacy.Do(t.Context(), Input{Action: "status", Profile: "work"})
	if err != nil || !stLegacy.ProfileLegacy || stLegacy.ConfigHome != realLegacy {
		t.Fatalf("expected ProfileLegacy=true for [profiles.work], got err=%v st=%+v", err, stLegacy)
	}
	prevLegacy, err := mLegacy.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Profile: "work", Standard: true})
	if err != nil || !prevLegacy.ProfileLegacy || prevLegacy.ConfigHome != realLegacy {
		t.Fatalf("expected preview ProfileLegacy=true and ConfigHome=%q, got err=%v prev=%+v", realLegacy, err, prevLegacy)
	}
}

func TestRound3P0_LegacyBeforeSnapshotMixedWithNewRestoreAndExternalC(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(true, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	hashB := ep.l.AccessHash

	// 模拟旧批次 before.json：切换前后 Settings 完全一致但缺 ListenerAccessHash，
	// 接着新版本开始 restore（写入了含 B@N 的 before-restore.json，RestoreStarted=true, RestoreDone=false）时进程退出。
	snapDir := filepath.Join(records, done.BatchID)
	var before accessSnapshot
	if err := codexhistory.ReadPrivateRecord(snapDir, "before.json", &before); err != nil {
		t.Fatal(err)
	}
	before.Listener.Settings = ep.l.Settings
	before.ListenerAccessHash = ""
	if err := codexhistory.WritePrivateRecord(snapDir, "before.json", &before); err != nil {
		t.Fatal(err)
	}
	nowSnap := accessSnapshot{
		Files:              before.Files,
		Baselines:          before.Baselines,
		Listener:           ep.l,
		ListenerAccessHash: hashB,
	}
	if err := codexhistory.WritePrivateRecord(snapDir, "before-restore.json", &nowSnap); err != nil {
		t.Fatal(err)
	}
	st, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	st.RestoreStarted = true
	st.RestoreDone = false
	if err := m.save(&st); err != nil {
		t.Fatal(err)
	}
	m.Close()

	// 另一进程同端口轮换到 C（Revision = N+1）。
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash = hashC
	ep.activeHash = hashC

	// 重启后执行 undoRestore：必须识别外部密钥 C 并拒绝把 B 写回。
	m2 := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m2.Close)
	if _, err := m2.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
		t.Fatal("expected undoRestore to reject external C even when legacy before.json lacked ListenerAccessHash")
	}
	if ep.l.AccessHash != hashC {
		t.Fatalf("external key C %q must remain active, got %q", hashC, ep.l.AccessHash)
	}
}

func TestRound3P1_1_NoStageFileLeakAcrossLifecycle(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)

	// detach
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)

	// restoreCompleted
	if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
		t.Fatal(err)
	}
	assertNoStageFiles(t, home)
}

func TestRound3P1_3_RestoreFailedConfigVerifiesIdentityEvenWhenVerifiedTrue(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	cfgPath := filepath.Join(home, "config.toml")
	_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	userEdited := "model_provider = \"useredited\"\n"
	injected := false
	origPersist := m.persist
	m.persist = func(dir, name string, val any) error {
		if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
			injected = true
			// 在 t.Verified=true 持久化失败、自动补偿运行前模拟用户写入新配置。
			_ = os.WriteFile(cfgPath, []byte(userEdited), 0o600)
			return errors.New("simulated persist failure after Verified=true")
		}
		return origPersist(dir, name, val)
	}

	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || !injected || res.State != "interrupted" {
		t.Fatalf("expected execute compensation to abort keeping user edit, err=%v injected=%v res=%+v", err, injected, res)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != userEdited {
		t.Fatalf("user edit made when Verified persistence failed must be preserved, got %q", string(got))
	}
}

func TestRound3P1_4_ListenerAttemptFalseCompensateMidRestoreAndBeforeRestoreReadErr(t *testing.T) {
	// (a) ListenerAttempt=false 的 attach-main 失败补偿前外部轮换 C：不得写回已吊销的 URL A。
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
	secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	ep.l.AccessHash = hashA
	ep.activeHash = hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlA+"\"\n"), 0o600)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
	rotated := false
	ep.onSnapshot = func() error {
		if rotated {
			return nil
		}
		if raw, rerr := os.ReadFile(cfgPath); rerr == nil && !strings.Contains(string(raw), urlA) {
			rotated = true
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC
		}
		return nil
	}
	res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	ep.onSnapshot = nil
	if err != nil || !rotated || res.State != "interrupted" {
		t.Fatalf("expected execute interrupted avoiding writing revoked urlA, err=%v rotated=%v res=%+v", err, rotated, res)
	}
	rawCfg, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(rawCfg), urlA) {
		t.Fatalf("compensate on ListenerAttempt=false must NOT write revoked urlA back, got %q", string(rawCfg))
	}

	// (b) 参数化验证 ListenerAttempt=false 时读 before-restore.json 失败同样阻断并保持 RestoreDone=false，且中途轮换 C 也会被收尾拦下。
	for _, tc := range []struct {
		name            string
		listenerAttempt bool
		failRead        bool
	}{
		{name: "ListenerAttempt=false读失败", listenerAttempt: false, failRead: true},
		{name: "ListenerAttempt=false还原中途轮换C", listenerAttempt: false, failRead: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hSub := t.TempDir()
			recSub := filepath.Join(t.TempDir(), "rec")
			epSub := newStandardEndpoint(true, false)
			sec1, h1, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
			epSub.l.AccessHash = h1
			epSub.activeHash = h1
			u1 := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, sec1)
			cPath := filepath.Join(hSub, "config.toml")
			_ = os.WriteFile(cPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+u1+"\"\n"), 0o600)
			histSub := codexhistory.NewWithProcessChecks(hSub, filepath.Join(t.TempDir(), "hist"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			mgr := NewManager(t.Context(), recSub, epSub, histSub, nil)
			t.Cleanup(mgr.Close)

			pr, err := mgr.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil {
				t.Fatal(err)
			}
			dn, err := mgr.Do(t.Context(), Input{Action: "execute", Token: pr.Token})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.Do(t.Context(), Input{Action: "previewRestore", Token: dn.BatchID}); err != nil {
				t.Fatal(err)
			}

			if tc.failRead {
				once := false
				mgr.readRecord = func(dir, name string, dst any) error {
					if name == "before-restore.json" && !once {
						once = true
						return errors.New("simulated before-restore read failure")
					}
					return codexhistory.ReadPrivateRecord(dir, name, dst)
				}
			} else {
				_, h2, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
				snapCalls := 0
				epSub.onSnapshot = func() error {
					snapCalls++
					if snapCalls == 2 {
						epSub.l.Revision++
						epSub.l.AccessHash = h2
						epSub.activeHash = h2
					}
					return nil
				}
			}
			if _, err := mgr.Do(t.Context(), Input{Action: "restoreCompleted", Token: dn.BatchID}); err == nil {
				t.Fatalf("expected restoreCompleted failure for %s", tc.name)
			}
			stSub, err := mgr.read()
			if err != nil || stSub.RestoreDone {
				t.Fatalf("RestoreDone must remain false on %s, err=%v st=%+v", tc.name, err, stSub)
			}
			if !tc.failRead {
				gotRaw, _ := os.ReadFile(cPath)
				if strings.Contains(string(gotRaw), u1) {
					t.Fatalf("mid-restore rotation cleanup must not leave revoked u1 in config.toml, got %q", string(gotRaw))
				}
			}
		})
	}
}

func TestRound3P1_6_DetachedTokenAddedAndLegacyManagedTableBlocked(t *testing.T) {
	// (a) 无令牌主端口接入 -> detach -> 用户手动向 [model_providers.sinuoo] 添加 experimental_bearer_token -> 三处一致拦截且切订阅不删用户表。
	home1 := t.TempDir()
	real1, _ := filepath.EvalSymlinks(home1)
	ep1 := newStandardEndpoint(false, false)
	h1 := codexhistory.NewWithProcessChecks(real1, filepath.Join(t.TempDir(), "h1"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m1 := NewManager(t.Context(), filepath.Join(t.TempDir(), "r1"), ep1, h1, nil)
	t.Cleanup(m1.Close)

	p, _ := m1.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	_, _ = m1.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	pd, _ := m1.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	_, _ = m1.Do(t.Context(), Input{Action: "execute", Token: pd.Token})

	cfg1 := filepath.Join(real1, "config.toml")
	origRaw, _ := os.ReadFile(cfg1)
	withToken := string(origRaw) + "experimental_bearer_token = \"user-added-token\"\n"
	_ = os.WriteFile(cfg1, []byte(withToken), 0o600)

	st1, err := m1.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st1.StandardConflicts) == 0 {
		t.Fatalf("status must block after user added experimental_bearer_token, err=%v st=%+v", err, st1)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m1.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must block after user added token, err=%v prev=%+v", op, err, prev)
		}
	}

	// (b) 登记旧名 sinuo 但用户改动该表、当前未选中它 -> 三处一致拦截且绝不删表。
	home2 := t.TempDir()
	real2, _ := filepath.EvalSymlinks(home2)
	cfg2 := filepath.Join(real2, "config.toml")
	_ = os.WriteFile(cfg2, []byte("[model_providers.sinuo]\nbase_url = \"https://user-legacy.example/v1\"\n"), 0o600)
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(real2, filepath.Join(t.TempDir(), "h2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), filepath.Join(t.TempDir(), "r2"), ep2, h2, nil)
	t.Cleanup(m2.Close)

	s2 := state{Baselines: map[string]*ConfigBaseline{
		baselineKey(real2, ""): {
			Home: real2,
			Files: []ConfigBaselineFile{{
				LogicalPath:        cfg2,
				Path:               cfg2,
				ProviderRegistered: true,
				ProviderName:       "sinuo",
			}},
		},
	}}
	_ = m2.save(&s2)
	st2, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st2.StandardConflicts) == 0 {
		t.Fatalf("status must block customized legacy sinuo table, err=%v st=%+v", err, st2)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m2.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must block customized legacy sinuo table, err=%v prev=%+v", op, err, prev)
		}
	}
}

func TestRound3P1_7_StandardSubscriptionIgnoresExternalPausedURL(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	cfgPath := filepath.Join(realHome, "config.toml")
	externalURL := "https://external-relay.example.com/v1"
	_ = os.WriteFile(cfgPath, []byte("openai_base_url = \""+externalURL+"\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 高级模式暂停外部 openai_base_url -> detach -> 用户手动清掉 TOML 中的 openai_base_url。
	pAdv, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", CorrectURL: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pAdv.Token}); err != nil {
		t.Fatal(err)
	}
	pd, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	_, _ = m.Do(t.Context(), Input{Action: "execute", Token: pd.Token})
	// 删除 config.toml 中的 externalURL（保留空白配置）。
	_ = os.WriteFile(cfgPath, []byte(""), 0o600)

	// 标准订阅直通接入必须写入本机订阅代理地址，绝不可把遗留的外部 PausedURL 写回。
	pStd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil || len(pStd.StandardConflicts) != 0 || len(pStd.Issues) != 0 {
		t.Fatalf("expected clean standard subscription preview ignoring external PausedURL, got err=%v p=%+v", err, pStd)
	}
	dStd, err := m.Do(t.Context(), Input{Action: "execute", Token: pStd.Token})
	if err != nil || dStd.AccessURL == "" {
		t.Fatalf("standard subscription execute failed: err=%v d=%+v", err, dStd)
	}
	gotCfg, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(gotCfg), dStd.AccessURL) || strings.Contains(string(gotCfg), externalURL) {
		t.Fatalf("config.toml must contain local subscription URL %q and NEVER external PausedURL %q, got %q", dStd.AccessURL, externalURL, string(gotCfg))
	}
}

func TestStartManualEntryRejectsManagedOrUnresolvedProfileBeforeReadingListener(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	configFixture(t, filepath.Join(home, "config.toml"), "profile = 'work'\n")
	configFixture(t, filepath.Join(home, "work.config.toml"), "model_provider = 'sinuoo'\n")
	ep := newStandardEndpoint(true, true)
	ep.l.Mode = service.CodexSubscriptionProxyModePool
	h := codexhistory.NewWithProcessChecks(home, t.TempDir(), nil, nil)
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)
	s, err := m.read()
	if err != nil {
		t.Fatal(err)
	}
	s.Baselines[baselineKey(home, "work")] = &ConfigBaseline{Home: home, Profile: "work", Attached: true}
	if err := m.save(&s); err != nil {
		t.Fatal(err)
	}
	status, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || !status.Managed || status.Profile != "work" {
		t.Fatalf("status must resolve the managed default profile: %v", err)
	}
	before, activeHash := ep.l, ep.activeHash
	snapshotCalls, changeCalls := 0, 0
	ep.onSnapshot = func() error {
		snapshotCalls++
		return nil
	}
	ep.afterChange = func() { changeCalls++ }
	for _, tc := range []struct{ name, profile, want string }{
		{"default", "", "请在接入管理中切换或解除接入"},
		{"explicit", "work", "请在接入管理中切换或解除接入"},
		{"unresolved", "missing", "无法确认本机 Codex 接入状态"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Do(t.Context(), Input{Action: "startManualEntry", Profile: tc.profile})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if snapshotCalls != 0 || changeCalls != 0 {
				t.Fatalf("manual entry touched the listener: snapshotCalls=%d changeCalls=%d", snapshotCalls, changeCalls)
			}
			if ep.l.Settings != before.Settings || ep.l.Revision != before.Revision || ep.l.AccessHash != before.AccessHash || ep.activeHash != activeHash {
				t.Fatal("manual entry changed listener settings, revision, or key")
			}
		})
	}
}

func TestVerifyListenerForRestoreRejectsLegacySnapshotWithoutAccessHash(t *testing.T) {
	ep := newStandardEndpoint(true, true)
	legacy := &transaction{ListenerAttempt: true, ExpectedRevision: ep.l.Revision, Intent: intent{Desired: ep.l.Settings}}
	if err := verifyListenerForRestore(ep.l, legacy); err == nil || !strings.Contains(err.Error(), "旧快照缺少本批密钥摘要") {
		t.Fatalf("expected legacy snapshot without its key hash to be rejected, got %v", err)
	}
}

func TestRound4P0_ManualEntryAndListenerOnlyConfirmUseHashCheckedRestore(t *testing.T) {
	// (a) startManualEntry 首次初始化 B@1 启动失败后，在补偿调用 Restore 前另一写者删建 C@1：
	// 补偿通过 restoreEndpoint 携带 expectedHash=B，必须被拒绝并完整保留 C@1。
	t.Run("startManualEntry-preserves-recreated-C1", func(t *testing.T) {
		home := t.TempDir()
		ep := newStandardEndpoint(false, false)
		ep.failChangeOnly = true
		_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
		if err != nil {
			t.Fatal(err)
		}
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })

		// 在 RestoreChecked 内部校验前注入 C@1：通过自定义包装端点在 Snapshot 返回 B 后立刻切到 C@1。
		raceEp := &postSnapshotSwapEndpoint{
			standardEndpoint: ep,
			swapOnCall:       2, // 第 1 次为 startManualEntry 读前态，第 2 次为补偿读到 B@1 后立刻替换成 C@1
			swap: func() {
				ep.l.Initialized = true
				ep.l.Revision = 1
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
				ep.l.State = "running"
			},
		}
		mRace := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-race"), raceEp, h, nil)
		t.Cleanup(mRace.Close)

		if _, err := mRace.Do(t.Context(), Input{
			Action:   "startManualEntry",
			Settings: &Settings{Enabled: true, Mode: service.CodexSubscriptionProxyModeSubscription, ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: service.CodexSubscriptionProxyCompressionAuto},
		}); err == nil {
			t.Fatal("expected startManualEntry to fail")
		}
		if !ep.l.Initialized || ep.l.Revision != 1 || ep.l.AccessHash != hashC {
			t.Fatalf("startManualEntry compensation must preserve recreated C@1, got %+v", ep.l)
		}
	})

	// (b) 仅启停监听（s.Linked=false -> p.cfg == nil）首次初始化 B@1 失败补偿前另一写者删建 C@1：必须通过 restoreEndpoint 拒绝删掉 C@1。
	t.Run("listener-only-confirm-preserves-recreated-C1", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(false, false) // 未初始化，首次 enable 初始化为 B@1
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		var swapCount int
		raceEp := &postSnapshotSwapEndpoint{
			standardEndpoint: ep,
			swap: func() {
				swapCount++
				ep.l.Initialized = true
				ep.l.Revision = 1
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
				ep.l.State = "running"
			},
		}
		m := NewManager(t.Context(), records, raceEp, h, nil)
		t.Cleanup(m.Close)

		if _, err := m.Do(t.Context(), Input{Action: "preference", Linked: false}); err != nil {
			t.Fatal(err)
		}
		p, err := m.Do(t.Context(), Input{
			Action:    "preview",
			Operation: "enable",
			Settings:  &Settings{Enabled: true, Mode: service.CodexSubscriptionProxyModeSubscription, ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: service.CodexSubscriptionProxyCompressionAuto},
		})
		if err != nil || len(p.Issues) != 0 {
			t.Fatalf("preview failed: err=%v p=%+v", err, p)
		}
		ep.failChangeOnly = true
		// execute 内第 1 次 Snapshot 在 precheck，Change 写入 B@1 并失败，第 2 次 Snapshot 在补偿读到 B@1 后立刻删建为 C@1。
		raceEp.swapOnCall = raceEp.calls + 2
		if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil {
			t.Fatal("expected listener-only execute to fail")
		}
		if swapCount != 1 || !ep.l.Initialized || ep.l.Revision != 1 || ep.l.AccessHash != hashC {
			t.Fatalf("listener-only compensation must preserve recreated C@1 %q, swapCount=%d got=%+v", hashC, swapCount, ep.l)
		}
	})
}

type postSnapshotSwapEndpoint struct {
	*standardEndpoint
	calls      int
	swapOnCall int
	swap       func()
}

func (e *postSnapshotSwapEndpoint) Snapshot(ctx context.Context) (Listener, error) {
	e.calls++
	l, err := e.standardEndpoint.Snapshot(ctx)
	if e.calls == e.swapOnCall && e.swap != nil {
		e.swap()
	}
	return l, err
}

func TestRound4P1_1_KeepRestoreCurrentWithRealHistoryBeforeAndAfterWrite(t *testing.T) {
	for _, tc := range []struct {
		name             string
		interruptAtState string // "restoring" 或 "rolledBack"
	}{
		{name: "历史还原中途restoring中断", interruptAtState: "restoring"},
		{name: "历史已写完rolledBack且配置残余吊销urlB", interruptAtState: "rolledBack"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			records := filepath.Join(t.TempDir(), "records")
			historyRoot := filepath.Join(t.TempDir(), "history")
			dbFile, _ := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
				{id: "t-keep-1", provider: "sinuoo"},
			})
			cfgPath := filepath.Join(home, "config.toml")
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, historyRoot, nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), records, ep, h, nil)

			p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
			if err != nil {
				t.Fatal(err)
			}
			done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
			if err != nil || done.AccessURL == "" {
				t.Fatalf("execute failed: err=%v done=%+v", err, done)
			}
			urlB := done.AccessURL
			assertThreadProviders(t, dbFile, map[string]string{"t-keep-1": "openai"})

			if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
				t.Fatal(err)
			}

			// 构造历史批次中断状态与配置/监听状态。
			progressPath := filepath.Join(historyRoot, done.BatchID, "progress.json")
			rawProg, err := os.ReadFile(progressPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.interruptAtState == "restoring" {
				// 模拟进程在历史日志刚进入 restoring 时退出，同时客户端侧 RestoreStarted=true, RestoreDone=false。
				updated := strings.Replace(string(rawProg), `"state":"rolledBack"`, `"state":"restoring"`, 1)
				if updated == string(rawProg) {
					t.Fatalf("failed to rewrite progress state to restoring: %s", string(rawProg))
				}
				if err := os.WriteFile(progressPath, []byte(updated), 0o600); err != nil {
					t.Fatal(err)
				}
				st, _ := m.read()
				st.RestoreStarted = true
				st.RestoreDone = false
				st.RestoreHistory = true
				if err := m.save(&st); err != nil {
					t.Fatal(err)
				}
			} else {
				// 历史已完成 rolledBack，但 undoRestore 写回含 urlB 的配置后崩溃、未及收回且外部已轮换为 C。
				if err := os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlB+"\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				st, _ := m.read()
				st.RestoreStarted = true
				st.RestoreDone = true
				st.UndoStarted = true
				if err := m.save(&st); err != nil {
					t.Fatal(err)
				}
			}
			m.Close()

			// 外部轮换到 C。
			_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC

			// 重启后调用 keepRestoreCurrent：必须自动收尾 restoring 历史并清理残留吊销 urlB，
			// 且之后真实发起的新切换（attach-main）必须能实际执行成功！
			mRestart := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(mRestart.Close)
			kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
			if err != nil || kept.RestoreIncomplete || kept.CanUndoRestore {
				t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v", err, kept)
			}
			if tc.interruptAtState == "rolledBack" {
				gotCfg, _ := os.ReadFile(cfgPath)
				if strings.Contains(string(gotCfg), urlB) {
					t.Fatalf("keepRestoreCurrent must clean revoked urlB %q from config.toml, got %q", urlB, string(gotCfg))
				}
			}
			// 验证历史层已收尾：发起真实 attach-main 切换能够实际完成。
			pNext, err := mRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil || len(pNext.Issues) != 0 {
				t.Fatalf("next preview after keepRestoreCurrent failed: err=%v p=%+v", err, pNext)
			}
			dNext, err := mRestart.Do(t.Context(), Input{Action: "execute", Token: pNext.Token})
			if err != nil || dNext.State != "complete" {
				t.Fatalf("next execute after keepRestoreCurrent must succeed, err=%v res=%+v", err, dNext)
			}
			assertThreadProviders(t, dbFile, map[string]string{"t-keep-1": ManagedProvider})
			if ep.l.AccessHash != hashC {
				t.Fatalf("external key C must remain active, got %q", ep.l.AccessHash)
			}
		})
	}
}

func TestRound4P1_2_CompensateMidWriteRotationAndRollbackConfigError(t *testing.T) {
	// (a) ListenerAttempt=false 失败补偿：外部轮换发生在补偿预检通过之后、写文件完成前，
	// 写后复核必须发现轮换并收回已写回的吊销 urlA，且事务保持 interrupted 不得结束。
	t.Run("compensate-rotation-after-precheck", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
		secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.AccessHash = hashA
		ep.activeHash = hashA
		urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlA+"\"\n"), 0o600)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		// 让 execute 在持久化 Verified 时失败以进入 compensate -> restoreFailedConfig。
		injectedPersist := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injectedPersist && st.Active != nil && st.Active.Verified {
				injectedPersist = true
				return errors.New("simulated persist failure triggering compensate")
			}
			return origPersist(dir, name, val)
		}
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		rotatedInPut := false
		prevHook := testHookBeforeRestoreFailedPut
		testHookBeforeRestoreFailedPut = func(string) {
			if !rotatedInPut {
				rotatedInPut = true
				ep.l.Revision++
				ep.l.AccessHash = hashC
				ep.activeHash = hashC
			}
		}
		t.Cleanup(func() { testHookBeforeRestoreFailedPut = prevHook })

		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || !rotatedInPut || res.State != "interrupted" {
			t.Fatalf("expected interrupted state when rotation happened after precheck, err=%v rotated=%v res=%+v", err, rotatedInPut, res)
		}
		gotCfg, _ := os.ReadFile(cfgPath)
		if strings.Contains(string(gotCfg), urlA) {
			t.Fatalf("post-write check must roll back revoked urlA %q, got %q", urlA, string(gotCfg))
		}
	})

	// (b) undoRestore 遇到外部轮换且 rollbackUndoConfigs 写盘失败时，错误不得被吞且 UndoStarted 保持锁定。
	t.Run("rollbackUndoConfigs-propagates-write-error", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(true, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID})
		_, _ = m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})

		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		prevPutHook := testHookPutConfigImage
		t.Cleanup(func() { testHookPutConfigImage = prevPutHook })
		ep.afterRestore = func() {
			ep.l.Revision++
			ep.l.AccessHash = hashC
			ep.activeHash = hashC
			// 确定性注入权限写盘错误（跨 macOS / Linux root / Windows 可移植），触发 rollbackUndoConfigs 失败。
			testHookPutConfigImage = func(string) error { return fs.ErrPermission }
		}

		_, undoErr := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID})
		testHookPutConfigImage = prevPutHook
		if undoErr == nil || !errors.Is(undoErr, fs.ErrPermission) {
			t.Fatalf("expected rollbackUndoConfigs fs.ErrPermission to be surfaced in error, got %v", undoErr)
		}
		st, err := m.read()
		if err != nil || !st.UndoStarted || !st.RestoreStarted {
			t.Fatalf("UndoStarted/RestoreStarted must stay locked on rollback write error, err=%v st=%+v", err, st)
		}
	})
}

func TestRound4P1_3_CorruptedTOMLSameInodeVsReplacedInode(t *testing.T) {
	// (a) 本批已安装 inode 原地写坏为无效 TOML -> 维持既有整份恢复契约（TestFailedSwitchRestoresWholeConfig）。
	t.Run("same-inode-corrupted-restores", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		orig := "model_provider = \"openai\"\n"
		_ = os.WriteFile(cfgPath, []byte(orig), 0o600)
		ep := newStandardEndpoint(false, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		injected := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
				injected = true
				_ = os.WriteFile(cfgPath, []byte("unfinished = [\n"), 0o600) // 原地覆盖，保持同 inode
				return errors.New("simulated persist fail")
			}
			return origPersist(dir, name, val)
		}
		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || res.State != "failed" {
			t.Fatalf("expected same-inode corrupted file to recover cleanly, err=%v res=%+v", err, res)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != orig {
			t.Fatalf("expected original content %q, got %q", orig, string(got))
		}
	})

	// (b) 编辑器原子替换成不同 inode 的文件（即便有语法错误）-> 绝不可覆盖，必须保留用户新文件。
	t.Run("different-inode-corrupted-preserved", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(false, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, _ := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		brokenUserDraft := "unfinished = [\n# editor atomic save\n"
		injected := false
		origPersist := m.persist
		m.persist = func(dir, name string, val any) error {
			if st, ok := val.(*state); ok && !injected && st.Active != nil && st.Active.Verified {
				injected = true
				tmp := filepath.Join(home, ".editor-swap.tmp")
				_ = os.WriteFile(tmp, []byte(brokenUserDraft), 0o600)
				_ = os.Rename(tmp, cfgPath) // 原子替换为全新 inode
				return errors.New("simulated persist fail")
			}
			return origPersist(dir, name, val)
		}
		res, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil || res.State != "interrupted" {
			t.Fatalf("expected different-inode file to abort compensation, err=%v res=%+v", err, res)
		}
		got, _ := os.ReadFile(cfgPath)
		if string(got) != brokenUserDraft {
			t.Fatalf("editor-replaced file must be preserved byte-for-byte, got %q", string(got))
		}
	})
}

func TestRound4P1_5_StandardAttachMainMaintainDetachReEnrollZeroConflicts(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	ep := newStandardEndpoint(false, false)
	ep.mainPort = 8010
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 1) 空目录标准接入主端口 8010
	p1, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || len(p1.StandardConflicts) != 0 || len(p1.Issues) != 0 {
		t.Fatalf("step 1 preview failed: err=%v p=%+v", err, p1)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p1.Token}); err != nil {
		t.Fatalf("step 1 execute failed: %v", err)
	}

	// 2) 通过维护操作把主端口改到 8011
	ep.mainPort = 8011
	pm, err := m.Do(t.Context(), Input{Action: "preview", Operation: "maintain"})
	if err != nil || len(pm.Issues) != 0 {
		t.Fatalf("step 2 maintain preview failed: err=%v p=%+v", err, pm)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pm.Token}); err != nil {
		t.Fatalf("step 2 maintain execute failed: %v", err)
	}

	// 3) 解除接入（保留 sinuoo 表与基线）
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil || len(pd.Issues) != 0 {
		t.Fatalf("step 3 detach preview failed: err=%v p=%+v", err, pd)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatalf("step 3 detach execute failed: %v", err)
	}

	// 4) 再次标准接入主端口与状态检查：全程未手改 TOML，必须 0 冲突、0 阻塞。
	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st.StandardConflicts) != 0 {
		t.Fatalf("status after maintain+detach must have 0 conflicts, err=%v conflicts=%+v", err, st.StandardConflicts)
	}
	p2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || len(p2.StandardConflicts) != 0 || len(p2.Issues) != 0 {
		t.Fatalf("re-enroll after maintain+detach must have 0 conflicts/issues, err=%v p=%+v", err, p2)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p2.Token}); err != nil {
		t.Fatalf("step 4 execute failed: %v", err)
	}
}

func TestRound4P2_1_ResultJSONSerializesExplicitProfileLegacyFalse(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	_ = os.WriteFile(filepath.Join(realHome, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"profileLegacy":false`) {
		t.Fatalf("expected explicit \"profileLegacy\":false in marshaled Result JSON, got %s", string(raw))
	}
}

func TestRound5P1_1_CompensateRestartAndUndoSnapshotErrStillVerifyURL(t *testing.T) {
	// (a) ListenerAttempt=false 失败补偿：urlA 已落盘但写后核对前进程退出，随后轮换 C，
	// 重启后重试 restore（此时 writtenCount == 0）仍必须基于持久化写入记录核验并拒绝吊销的 urlA。
	t.Run("compensate-restart-verifies-already-written-urlA", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
		secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.AccessHash = hashA
		ep.activeHash = hashA
		urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
		cfgPath := filepath.Join(home, "config.toml")
		origContent := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
		_ = os.WriteFile(cfgPath, []byte(origContent), 0o600)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)

		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		// 构造“补偿已把 urlA 写回 config.toml，但进程在写后核对和结束批次前退出”的持久状态。
		st, err := m.read()
		if err != nil || st.LastSwitch == nil {
			t.Fatalf("expected LastSwitch, err=%v", err)
		}
		active := *st.LastSwitch
		active.State = "interrupted"
		st.Active = &active
		st.LastSwitch = nil
		if err := m.save(&st); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(cfgPath, []byte(origContent), 0o600) // 模拟补偿首次已写回 urlA
		m.Close()

		// 外部轮换到 C，使 urlA 吊销。
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC

		// 重启后再次恢复：磁盘虽已有 urlA（writtenCount=0），但必须拒绝结束批次！
		mRestart := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(mRestart.Close)
		if _, err := mRestart.Do(t.Context(), Input{Action: "restore", Token: done.BatchID}); err == nil {
			t.Fatal("expected restarted compensate to reject already-written revoked urlA")
		}
		stAfter, err := mRestart.read()
		if err != nil || stAfter.Active == nil {
			t.Fatalf("transaction must stay active/unfinished when revoked urlA is on disk, err=%v st=%+v", err, stAfter)
		}
	})

	// (b) ListenerAttempt=false 的 undoRestore：写后首次 Snapshot 报错时先收回配置并报错；
	// 若模拟崩溃后磁盘已遗留吊销地址且外部轮换 C，重启再次 undoRestore 仍必须拒绝。
	t.Run("undoRestore-snapshot-err-and-retry-verifies-url", func(t *testing.T) {
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		ep := newStandardEndpoint(true, false) // Enabled=false -> attach-main ListenerAttempt=false
		secretA, hashA, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.AccessHash = hashA
		ep.activeHash = hashA
		urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\nopenai_base_url = \""+urlA+"\"\n"), 0o600)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		// 切订阅（此处选已有停用入口且从主端口 attach-subscription 需要 ListenerAttempt=true；
		// 用反向场景：先 attach-main，再 restoreCompleted 回到含 urlA 的 before，再 undoRestore 回到主端口 —
		// 为了让 undoRestore 写回 urlA，构造“before.json 无 urlA、before-restore.json 含 urlA 且 ListenerAttempt=false”）。
		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		// 将 before-restore.json 的文件镜像设为含 urlA、before.json 设为不含 urlA，以测试 undoRestore 写回 urlA 时的 Snapshot 失败与重试。
		snapDir := filepath.Join(records, done.BatchID)
		var beforeSnap, nowSnap accessSnapshot
		if err := codexhistory.ReadPrivateRecord(snapDir, "before.json", &beforeSnap); err != nil {
			t.Fatal(err)
		}
		if err := codexhistory.ReadPrivateRecord(snapDir, "before-restore.json", &nowSnap); err != nil {
			t.Fatal(err)
		}
		beforeSnap.Files[0].Raw = []byte("model_provider = \"openai\"\n")
		nowSnap.Files[0].Raw = []byte("model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n")
		_ = codexhistory.WritePrivateRecord(snapDir, "before.json", &beforeSnap)
		_ = codexhistory.WritePrivateRecord(snapDir, "before-restore.json", &nowSnap)
		_ = os.WriteFile(cfgPath, beforeSnap.Files[0].Raw, 0o600)

		// 撤回写后回读失败。无用户编辑时收回写入，有并发保存时保留用户现场。
		snapshotErr := errors.New("simulated post-write snapshot failure")
		const userModel = "model = \"user-edited-during-undo\"\n"
		for _, editorSave := range []bool{false, true} {
			snapCalls := 0
			ep.onSnapshot = func() error {
				snapCalls++
				if snapCalls != 2 {
					return nil
				}
				if editorSave {
					raw, err := os.ReadFile(cfgPath)
					if err != nil || !strings.Contains(string(raw), urlA) {
						t.Fatalf("editor must save after the undo write, err=%v", err)
					}
					if err := os.WriteFile(cfgPath, append(raw, userModel...), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return snapshotErr
			}
			if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); !errors.Is(err, snapshotErr) {
				t.Fatalf("undoRestore must propagate the post-write snapshot error, got %v", err)
			}
			ep.onSnapshot = nil
			st, err := m.read()
			if err != nil || !st.UndoStarted {
				t.Fatalf("undoRestore must retain the recovery lock, err=%v", err)
			}
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if editorSave && !strings.Contains(string(raw), userModel) {
				t.Fatal("undoRestore rollback lost the concurrent editor save")
			}
			if !editorSave && strings.Contains(string(raw), urlA) {
				t.Fatal("undoRestore must roll back its unchanged write on snapshot failure")
			}
		}

		// 模拟进程崩溃前磁盘已遗留 urlA 且外部轮换为 C：再次调用 undoRestore 仍必须拒绝！
		_ = os.WriteFile(cfgPath, nowSnap.Files[0].Raw, 0o600)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
		if _, err := m.Do(t.Context(), Input{Action: "undoRestore", Token: done.BatchID}); err == nil {
			t.Fatal("expected retry undoRestore to reject revoked urlA already on disk")
		}
	})
}

func TestRound5P1_2_KeepRestoreCurrentEvidenceAndFieldPreservation(t *testing.T) {
	setupIncomplete := func(t *testing.T) (string, string, *standardEndpoint, *Manager, string, string) {
		t.Helper()
		home := t.TempDir()
		records := filepath.Join(t.TempDir(), "records")
		cfgPath := filepath.Join(home, "config.toml")
		_ = os.WriteFile(cfgPath, []byte("model_provider = \"openai\"\n"), 0o600)
		ep := newStandardEndpoint(true, false)
		h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), records, ep, h, nil)
		t.Cleanup(m.Close)

		p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
		if err != nil {
			t.Fatal(err)
		}
		done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
		if err != nil {
			t.Fatal(err)
		}
		urlB := done.AccessURL
		// 模拟用户在接入后、创建还原快照前新增了自定义字段。
		raw, _ := os.ReadFile(cfgPath)
		withUserField := string(raw) + "model = \"gpt-5-user-custom\"\n"
		_ = os.WriteFile(cfgPath, []byte(withUserField), 0o600)

		if _, err := m.Do(t.Context(), Input{Action: "previewRestore", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID}); err != nil {
			t.Fatal(err)
		}
		// 模拟撤回写盘后现场留着含 urlB + 用户新增字段的文件，同时处于 UndoStarted。
		_ = os.WriteFile(cfgPath, []byte(withUserField), 0o600)
		st, _ := m.read()
		st.RestoreStarted = true
		st.RestoreDone = true
		st.UndoStarted = true
		_ = m.save(&st)
		return cfgPath, records, ep, m, done.BatchID, urlB
	}

	// (a) 快照读失败时不得解除恢复门禁。
	t.Run("snapshot-read-error-keeps-lock", func(t *testing.T) {
		_, records, ep, m, batchID, _ := setupIncomplete(t)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC
		_ = os.Remove(filepath.Join(records, batchID, "before-restore.json"))

		if _, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID}); err == nil {
			t.Fatal("expected keepRestoreCurrent to fail when before-restore.json cannot be read")
		}
		st, _ := m.read()
		if !st.restoreIncomplete() {
			t.Fatal("restoreIncomplete must remain true on snapshot read error")
		}
	})

	// (b) 校验服务临时失败时不得把有效地址当吊销，且保持门禁。
	t.Run("verify-service-error-keeps-valid-url-and-lock", func(t *testing.T) {
		cfgPath, _, ep, m, batchID, urlB := setupIncomplete(t)
		ep.optionsErr = errors.New("temporary subscription options outage")
		if _, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID}); err == nil {
			t.Fatal("expected keepRestoreCurrent to fail when verification service errors")
		}
		ep.optionsErr = nil
		got, _ := os.ReadFile(cfgPath)
		if !strings.Contains(string(got), urlB) {
			t.Fatalf("valid urlB %q must remain untouched when options service errors, got %q", urlB, string(got))
		}
		st, _ := m.read()
		if !st.restoreIncomplete() {
			t.Fatal("restoreIncomplete must remain true when verification service errors")
		}
	})

	// (c) 确认 urlB 已吊销时，仅精确清理 openai_base_url 字段，保留用户新增字段 model = "gpt-5-user-custom" 并解除门禁。
	t.Run("confirmed-revoked-cleans-url-only-preserving-user-fields", func(t *testing.T) {
		cfgPath, _, ep, m, batchID, urlB := setupIncomplete(t)
		_, hashC, _ := service.GenerateCodexSubscriptionProxyAccessSecret()
		ep.l.Revision++
		ep.l.AccessHash = hashC
		ep.activeHash = hashC

		kept, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID})
		if err != nil || kept.RestoreIncomplete {
			t.Fatalf("keepRestoreCurrent failed: err=%v kept=%+v", err, kept)
		}
		got, _ := os.ReadFile(cfgPath)
		if strings.Contains(string(got), urlB) || strings.Contains(string(got), "openai_base_url") {
			t.Fatalf("revoked urlB must be removed, got %q", string(got))
		}
		if !strings.Contains(string(got), `model = "gpt-5-user-custom"`) {
			t.Fatalf("unrelated user field must be preserved, got %q", string(got))
		}
	})

	t.Run("matching-enrolled-config-stays-managed", func(t *testing.T) {
		cfgPath, records, ep, m, batchID, urlB := setupIncomplete(t)
		var beforeRestore accessSnapshot
		if err := codexhistory.ReadPrivateRecord(filepath.Join(records, batchID), "before-restore.json", &beforeRestore); err != nil {
			t.Fatal(err)
		}
		// 此处模拟撤回已经恢复配置和 B，只差最后的状态提交。
		ep.l = beforeRestore.Listener
		ep.l.AccessHash = beforeRestore.ListenerAccessHash
		ep.activeHash = beforeRestore.ListenerAccessHash
		kept, err := m.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: batchID})
		if err != nil || kept.RestoreIncomplete || !kept.Managed {
			t.Fatalf("kept enrolled config must stay managed, managed=%v locked=%v err=%v", kept.Managed, kept.RestoreIncomplete, err)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil || !strings.Contains(string(raw), urlB) {
			t.Fatalf("keep must preserve the still-valid enrolled address, err=%v", err)
		}
	})
}

func TestRound5P1_4_Head410fe00LegacyMaintainedBaselineUpgrade(t *testing.T) {
	// 固化一份 HEAD 410fe00 上执行 attach-main(8010) -> maintain(8011) -> detach 后实际落盘的 TOML 与基线：
	// 旧版 maintain 的 detach=true 删掉了 base_url 与 model_catalog_url 记录，仅保留其余 5 个受管字段。
	buildLegacyFixture := func(t *testing.T, tomlBody string) (string, *Manager) {
		t.Helper()
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		cfgPath := filepath.Join(realHome, "config.toml")
		if err := os.WriteFile(cfgPath, []byte(tomlBody), 0o600); err != nil {
			t.Fatal(err)
		}
		ep := newStandardEndpoint(false, false)
		ep.mainPort = 8011
		h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
		m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
		t.Cleanup(m.Close)

		tbl := []string{"model_providers", ManagedProvider}
		legacyFields := []ConfigFieldRecord{
			{Path: configFieldPath(tbl, "name"), Before: ConfigFieldValue{}, After: configScalar("OpenAI").saved(configFieldPath(tbl, "name"), false)},
			{Path: configFieldPath(tbl, "wire_api"), Before: ConfigFieldValue{}, After: configScalar("responses").saved(configFieldPath(tbl, "wire_api"), false)},
			{Path: configFieldPath(tbl, "requires_openai_auth"), Before: ConfigFieldValue{}, After: configScalar(true).saved(configFieldPath(tbl, "requires_openai_auth"), false)},
			{Path: configFieldPath(tbl, "supports_websockets"), Before: ConfigFieldValue{}, After: configScalar(false).saved(configFieldPath(tbl, "supports_websockets"), false)},
			{Path: configFieldPath(tbl, "stream_max_retries"), Before: ConfigFieldValue{}, After: configScalar(int64(20)).saved(configFieldPath(tbl, "stream_max_retries"), false)},
		}
		st := state{Baselines: map[string]*ConfigBaseline{
			baselineKey(realHome, ""): {
				Home:     realHome,
				Attached: false,
				Files: []ConfigBaselineFile{{
					LogicalPath:        cfgPath,
					Path:               cfgPath,
					ProviderRegistered: true,
					ProviderName:       ManagedProvider,
					Fields:             legacyFields,
				}},
			},
		}}
		if err := m.save(&st); err != nil {
			t.Fatal(err)
		}
		return cfgPath, m
	}

	validLegacyTOML := "[model_providers.sinuoo]\n" +
		"name = \"OpenAI\"\n" +
		"base_url = \"http://127.0.0.1:8011/v1\"\n" +
		"wire_api = \"responses\"\n" +
		"requires_openai_auth = true\n" +
		"supports_websockets = false\n" +
		"stream_max_retries = 20\n" +
		"model_catalog_url = \"http://127.0.0.1:8011/v1/models\"\n"

	// 正向：状态检查、标准主端口预览与标准订阅预览均应 0 冲突通过。
	_, mValid := buildLegacyFixture(t, validLegacyTOML)
	if st, err := mValid.Do(t.Context(), Input{Action: "status"}); err != nil || len(st.StandardConflicts) != 0 {
		t.Fatalf("legacy maintained baseline status must have 0 conflicts, err=%v conflicts=%+v", err, st.StandardConflicts)
	}
	for _, op := range []string{"attach-main", "attach-subscription"} {
		prev, err := mValid.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) != 0 || len(prev.Issues) != 0 {
			t.Fatalf("legacy maintained baseline preview %s must succeed without conflicts, err=%v prev=%+v", op, err, prev)
		}
		_, _ = mValid.Do(t.Context(), Input{Action: "cancel", Token: prev.Token})
	}

	// 反向：第三方 URL（含另一回环端口）、新增令牌、额外键仍必须全部拦住。
	for _, neg := range []struct {
		name string
		toml string
	}{
		{name: "外部base_url", toml: strings.Replace(validLegacyTOML, "http://127.0.0.1:8011/v1", "https://relay.example.com/v1", 2)},
		{name: "其他回环端口", toml: strings.ReplaceAll(validLegacyTOML, ":8011/", ":9123/")},
		{name: "同端口的另一回环地址", toml: strings.ReplaceAll(validLegacyTOML, "127.0.0.1:8011", "127.0.0.2:8011")},
		{name: "用户新增令牌", toml: validLegacyTOML + "experimental_bearer_token = \"user-secret\"\n"},
		{name: "额外未知键", toml: validLegacyTOML + "env_key = \"CUSTOM_KEY\"\n"},
	} {
		t.Run(neg.name, func(t *testing.T) {
			_, mNeg := buildLegacyFixture(t, neg.toml)
			if st, err := mNeg.Do(t.Context(), Input{Action: "status"}); err != nil || len(st.StandardConflicts) == 0 {
				t.Errorf("%s must still be blocked on status, err=%v conflicts=%d", neg.name, err, len(st.StandardConflicts))
			}
			for _, op := range []string{"attach-main", "attach-subscription"} {
				if prev, err := mNeg.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true}); err != nil || len(prev.StandardConflicts) == 0 {
					t.Errorf("%s must still be blocked on preview %s, err=%v conflicts=%d", neg.name, op, err, len(prev.StandardConflicts))
				}
			}
		})
	}
}

func TestKeepCurrentAfterInterruptedForwardRestoreRemovesRevokedURL(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	ep := newStandardEndpoint(true, false)
	secretA, hashA, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.AccessHash, ep.activeHash = hashA, hashA
	urlA := service.BuildCodexSubscriptionProxyAccessURL(service.CodexSubscriptionProxyConfig{ListenHost: "127.0.0.1", ListenPort: 28088}, secretA)
	cfgPath := filepath.Join(home, "config.toml")
	writeConfig := func(content string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	readConfig := func() string {
		t.Helper()
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	original := "model_provider = \"openai\"\nopenai_base_url = \"" + urlA + "\"\n"
	writeConfig(original)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	done, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	if err != nil || done.State != "complete" {
		t.Fatalf("attach-main failed: %v state=%s", err, done.State)
	}
	if strings.Contains(readConfig(), "openai_base_url") {
		t.Fatal("main-port image should not contain a subscription address")
	}

	postWrite := make(chan bool, 1)
	ep.onSnapshot = func() error {
		raw, err := os.ReadFile(cfgPath)
		if err == nil && string(raw) == original {
			postWrite <- true
			runtime.Goexit()
		}
		return err
	}
	finished := make(chan error, 1)
	go func() {
		defer close(finished)
		_, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: done.BatchID})
		finished <- err
	}()
	if err, returned := <-finished; returned {
		t.Fatalf("restore returned before the simulated exit: %v", err)
	}
	if len(postWrite) != 1 {
		t.Fatal("restore quit without reaching its post-write read")
	}
	ep.onSnapshot = nil
	st, err := m.read()
	if err != nil || !st.RestoreStarted || st.RestoreDone || st.UndoStarted {
		t.Fatalf("expected persisted forward restore in flight, err=%v", err)
	}
	var beforeRestore accessSnapshot
	if err := codexhistory.ReadPrivateRecord(filepath.Join(records, done.BatchID), "before-restore.json", &beforeRestore); err != nil {
		t.Fatal(err)
	}
	for _, image := range beforeRestore.Files {
		if image.Path == cfgPath && strings.Contains(string(image.Raw), "openai_base_url") {
			t.Fatal("before-restore image unexpectedly has a subscription address")
		}
	}
	m.Close()

	const model = "model = \"review-user-model\"\n"
	writeConfig(original + model)
	_, hashC, err := service.GenerateCodexSubscriptionProxyAccessSecret()
	if err != nil {
		t.Fatal(err)
	}
	ep.l.Revision++
	ep.l.AccessHash, ep.activeHash = hashC, hashC
	mRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(mRestart.Close)
	kept, err := mRestart.Do(t.Context(), Input{Action: "keepRestoreCurrent", Token: done.BatchID})
	if err != nil || kept.RestoreIncomplete {
		t.Fatalf("keepRestoreCurrent did not unlock: err=%v", err)
	}
	if kept.Managed || kept.CurrentProvider != "openai" {
		t.Errorf("kept pre-switch config must be unmanaged, managed=%v provider=%s", kept.Managed, kept.CurrentProvider)
	}
	after := readConfig()
	if !strings.Contains(after, model) {
		t.Error("keepRestoreCurrent removed unrelated model field")
	}
	if strings.Contains(after, urlA) {
		t.Error("keepRestoreCurrent unlocked but left the revoked URL written by forward restore")
	}

	mRestart.Close()
	afterRestart := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(afterRestart.Close)
	status, err := afterRestart.Do(t.Context(), Input{Action: "status"})
	if err != nil || status.Managed || status.RestoreIncomplete {
		t.Errorf("kept pre-switch config must remain unmanaged after restart, managed=%v locked=%v err=%v", status.Managed, status.RestoreIncomplete, err)
	}
	next, err := afterRestart.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || next.State != "preview" || len(next.Issues) != 0 || len(next.StandardConflicts) != 0 {
		t.Errorf("standard attach must be ready after restart, state=%s issues=%v conflicts=%d err=%v", next.State, next.Issues, len(next.StandardConflicts), err)
	}
}

func TestFailedForwardRestorePreservesConcurrentConfigSave(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit bool
	}{
		{name: "automatically-undo-own-write"},
		{name: "preserve-editor-save", edit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, records := t.TempDir(), filepath.Join(t.TempDir(), "records")
			path := filepath.Join(home, "config.toml")
			const before = "model_provider = \"openai\"\n"
			const edit = "model = \"user-saved-during-restore\"\n"
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(m.Close)
			preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
			if err != nil || preview.State != "preview" || len(preview.Issues) != 0 {
				t.Fatalf("preview failed: state=%s err=%v issues=%v", preview.State, err, preview.Issues)
			}
			batch, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
			if err != nil || batch.State != "complete" {
				t.Fatalf("attach failed: state=%s err=%v", batch.State, err)
			}
			installed, err := os.ReadFile(path)
			if err != nil || string(installed) == before {
				t.Fatalf("attach must write config before the test restore, err=%v", err)
			}

			snapshotErr := errors.New("forward restore post-write snapshot failed")
			ep.onSnapshot = func() error {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(raw) != before {
					return nil
				}
				ep.onSnapshot = nil
				if tc.edit {
					if err := os.WriteFile(path, []byte(before+edit), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return snapshotErr
			}
			if _, err := m.Do(t.Context(), Input{Action: "restoreCompleted", Token: batch.BatchID}); !errors.Is(err, snapshotErr) {
				t.Fatalf("restore must surface the original snapshot error, got %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := string(installed)
			if tc.edit {
				want = before + edit
			}
			if string(got) != want {
				t.Errorf("config after automatic undo = %q, want %q", got, want)
			}
			m.Close()
			restarted := NewManager(t.Context(), records, ep, h, nil)
			t.Cleanup(restarted.Close)
			status, err := restarted.Do(t.Context(), Input{Action: "status"})
			if err != nil || status.RestoreIncomplete != tc.edit {
				t.Fatalf("recovery lock after restart = %v, want %v, err=%v", status.RestoreIncomplete, tc.edit, err)
			}
		})
	}
}
