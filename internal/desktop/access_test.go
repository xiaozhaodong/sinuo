package desktop

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/internal/service"
	"sinuo/internal/store"
)

func TestSetupCodexSubscriptionProxyReturnsWithStartupLockHeld(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CODEX_SQLITE_HOME", t.TempDir())
	app := newSettingsTestRuntime(t)
	app.logger.Store(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte("model_provider = 'openai'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := &startupCodexSettingsRead{SettingsStore: app.settingsStore, statusRead: make(chan struct{})}
	app.settingsStore = settings
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	app.ctx = ctx

	setupDone := make(chan struct{})
	go func() {
		defer close(setupDone)
		app.mu.Lock()
		defer app.mu.Unlock()
		app.setupCodexSubscriptionProxy(ctx)
	}()
	select {
	case <-setupDone:
	case <-time.After(2 * time.Second):
		// 测试夹具只关闭独立的 SQLite，不会等待仍持有 Runtime 锁的 goroutine。
		t.Fatal("Codex subscription proxy setup blocked on the startup lock")
	}
	select {
	case <-settings.statusRead:
	case <-time.After(2 * time.Second):
		t.Fatal("Codex access status was not checked after startup")
	}

	cancel()
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.ServiceShutdown() }()
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("application shutdown blocked while closing the Codex access manager")
	}
}

type startupCodexSettingsRead struct {
	store.SettingsStore
	reads      atomic.Int64
	statusRead chan struct{}
}

func (s *startupCodexSettingsRead) Get(ctx context.Context, category, key string) (*store.SettingRecord, error) {
	// 未配置入口时，启动应用只读一次，第二次读取来自客户端状态核对。
	if category == service.CategoryCodexSubscriptionProxy && key == service.CodexSubscriptionProxyConfigKey && s.reads.Add(1) == 2 {
		close(s.statusRead)
	}
	return s.SettingsStore.Get(ctx, category, key)
}
