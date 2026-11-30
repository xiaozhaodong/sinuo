package clientaccess

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func configFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0640); err != nil {
		t.Fatal(err)
	}
}

func configContents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
