package desktop

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/api/settings"
	"sinuo/internal/endpoint"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/updater"

	"github.com/stretchr/testify/require"
	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
)

func TestRuntime_AccountClientUsesPublishedTimeoutAfterWarmup(t *testing.T) {
	var requests atomic.Int32
	cancelled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if requests.Add(1) > 1 {
			select {
			case <-r.Context().Done():
				cancelled <- struct{}{}
				return
			case <-time.After(750 * time.Millisecond):
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"local","model":"gpt-4.1","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer server.Close()
	app, _ := newAccountPoolAPITestApp(t)
	require.NoError(t, app.settingsService.InitDefaults(t.Context()))
	_, err := app.accountPoolService.CreateAccount(t.Context(), &store.UpstreamAccountRecord{
		ProviderType: "api_key", AccountName: "local", CredentialRaw: t.Name(), BaseURL: server.URL,
		Enabled: true, Priority: 1,
	})
	require.NoError(t, err)
	cfg := &config.Config{AccountPool: config.AccountPoolConfig{Enabled: true}, GlobalTimeout: 3 * time.Second}
	app.config.Store(cfg)
	app.endpointManager = endpoint.NewManager(cfg)
	defer app.endpointManager.Stop()
	app.proxyHandler = proxy.NewHandler(app.endpointManager, cfg)
	app.proxyHandler.SetAccountPoolService(app.accountPoolService)
	app.settingsService.SetOnChangeCallback(app.applySettingsToConfig)
	request := func() int {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-4.1","input":"hello","stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.proxyHandler.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusOK, request())
	require.NoError(t, app.Settings().BatchUpdateSettings(settings.BatchUpdateSettingsInput{Settings: []settings.UpdateSettingInput{
		{Category: service.CategoryRequest, Key: "global_timeout", Value: "100ms"},
	}}))
	require.Equal(t, 100*time.Millisecond, app.config.Load().GlobalTimeout)
	require.NotEqual(t, http.StatusOK, request(), "配置已更新，但账号池仍沿用首次请求的旧超时")
	require.Equal(t, int32(2), requests.Load())
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("超时后未取消本机上游请求")
	}
}

// 只暂停指定设置的第一次读取，其他读写仍走真实 SQLite。
type pausedSettingStore struct {
	store.SettingsStore
	category, key   string
	paused          atomic.Bool
	started, resume chan struct{}
}

func (s *pausedSettingStore) Get(ctx context.Context, category, key string) (*store.SettingRecord, error) {
	if category == s.category && key == s.key && s.paused.CompareAndSwap(false, true) {
		close(s.started)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.SettingsStore.Get(ctx, category, key)
}

func TestRuntime_SingleLANSaveUsesLatestPublishedToken(t *testing.T) {
	app := newSettingsTestRuntime(t)
	app.logger.Store(slog.Default())
	app.lanAccessGate = middleware.NewLANAccessGate(app.logger.Load())
	app.config.Store(&config.Config{})
	db := &pausedSettingStore{
		SettingsStore: app.settingsStore, category: service.CategoryServer, key: "lan_access",
		started: make(chan struct{}), resume: make(chan struct{}),
	}
	app.settingsService = service.NewSettingsService(db)
	app.settingsService.SetOnChangeCallback(app.applySettingsToConfig)
	api := app.Settings()
	resume := sync.OnceFunc(func() { close(db.resume) })
	defer resume()
	done := make(chan error, 1)
	go func() {
		done <- api.UpdateSetting(settings.UpdateSettingInput{Category: service.CategoryServer, Key: "lan_access", Value: "false"})
	}()
	select {
	case <-db.started:
	case <-time.After(2 * time.Second):
		t.Fatal("未进入单项设置校验")
	}
	require.NoError(t, api.BatchUpdateSettings(settings.BatchUpdateSettingsInput{Settings: []settings.UpdateSettingInput{
		{Category: service.CategoryAuth, Key: "token", Value: t.Name()},
	}}))
	require.True(t, api.GetPortInfo().LANTokenConfigured)
	resume()
	require.NoError(t, <-done)
	info := api.GetPortInfo()
	require.False(t, info.LANAccess)
	require.True(t, info.LANTokenConfigured, "单项开关保存覆盖了刚刚发布的访问设置")
}

// 第一次读取完成、配置尚未发布时让第二批值落库。只控制提交时机，读写仍走真实 SQLite。
type interleavedSettingsStore struct {
	store.SettingsStore
	afterRead func()
}

func (s interleavedSettingsStore) Get(ctx context.Context, category, key string) (*store.SettingRecord, error) {
	row, err := s.SettingsStore.Get(ctx, category, key)
	if category == service.CategoryHealth && key == "timeout" {
		s.afterRead()
	}
	return row, err
}

func (s interleavedSettingsStore) GetAll(ctx context.Context) ([]*store.SettingRecord, error) {
	rows, err := s.SettingsStore.GetAll(ctx)
	s.afterRead()
	return rows, err
}

func TestRuntime_ConcurrentSettingsPublishOneCommittedBatch(t *testing.T) {
	app := newSettingsTestRuntime(t)
	app.logger.Store(slog.Default())
	app.config.Store(&config.Config{})
	save := func(value string) {
		require.NoError(t, app.settingsStore.BatchUpdateValues(t.Context(), []*store.SettingRecord{
			{Category: service.CategoryHealth, Key: "timeout", Value: value},
			{Category: service.CategoryRequest, Key: "global_timeout", Value: value},
		}))
	}
	save("31s")
	app.settingsService = service.NewSettingsService(interleavedSettingsStore{
		SettingsStore: app.settingsStore,
		afterRead:     sync.OnceFunc(func() { save("62s") }),
	})
	for _, want := range []time.Duration{31 * time.Second, 62 * time.Second} {
		app.applySettingsToConfig()
		cfg := app.config.Load()
		require.Equal(t, want, cfg.Health.Timeout)
		require.Equal(t, want, cfg.GlobalTimeout)
	}
}

func TestRuntime_ShutdownWaitsForSettingsSnapshot(t *testing.T) {
	app, _ := newUpstreamRuntime(t)
	before := app.config.Load()
	// 占用唯一连接，让不持应用读锁的设置回调在通过 closing 检查后等待读库。
	wait, release := holdUpstreamDeleteTestConnection(t, app.coreDB())
	defer release()
	applied := make(chan struct{})
	go func() {
		app.applySettingsToConfig()
		close(applied)
	}()
	wait()
	requireShutdownWaitsForSettings(t, app, release)
	select {
	case <-applied:
		require.NotSame(t, before, app.config.Load(), "关库前应完成已受理的配置发布")
	case <-time.After(2 * time.Second):
		t.Fatal("释放数据库连接后设置回调未完成")
	}
}

func TestRuntime_ShutdownWaitsForPinnedAccountUpdateCheck(t *testing.T) {
	app, _ := newUpstreamRuntime(t)
	account, err := app.accountPoolService.CreateAccount(t.Context(), &store.UpstreamAccountRecord{
		ProviderType: "api_key", AccountName: "local", CredentialRaw: t.Name(), Enabled: true, Priority: 1,
	})
	require.NoError(t, err)
	db := &pausedSettingStore{
		SettingsStore: app.settingsStore, category: service.CategoryAppUpdate, key: "auto_check",
		started: make(chan struct{}), resume: make(chan struct{}),
	}
	// 初始化时正常读取，随后暂停固定账号触发的更新器读库。
	db.paused.Store(true)
	app.appUpdate = updater.Setup(t.Context(), updater.Host{
		Settings: service.NewSettingsService(db), Store: app.settingsStore, Config: app.config.Load(),
		Closing: &app.closing, Restarting: &app.updateRestarting,
		Init: func(wailsupdater.Config) error { return nil },
	})
	t.Cleanup(app.appUpdate.Stop)
	require.NoError(t, app.settingsStore.Set(t.Context(), db.category, db.key, "false"))
	db.paused.Store(false)
	release := sync.OnceFunc(func() { close(db.resume) })
	defer release()
	pinned := make(chan error, 1)
	go func() {
		_, err := app.Accounts().PinUpstreamAccountSelection(account.ID)
		pinned <- err
	}()
	select {
	case <-db.started:
	case <-time.After(2 * time.Second):
		t.Fatal("固定账号未触发更新器设置读取")
	}
	require.True(t, app.configMu.TryLock(), "更新器读库时应已释放配置锁")
	app.configMu.Unlock()
	requireShutdownWaitsForSettings(t, app, release)
	select {
	case err := <-pinned:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("固定账号未完成")
	}
	require.False(t, app.Updates().GetAppUpdateStatus().AutoCheck, "更新器未在关库前读到新设置")
}

func requireShutdownWaitsForSettings(t *testing.T, app *Runtime, release func()) {
	t.Helper()
	core, usage := app.coreDB(), app.usageTracker.GetDB()
	done := make(chan error, 1)
	go func() { done <- app.ServiceShutdown() }()
	require.Eventually(t, app.closing.Load, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("设置回调仍在读库时关停已经结束")
	case <-time.After(25 * time.Millisecond):
	}
	require.NoError(t, usage.Ping())
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("设置回调结束后关停未完成")
	}
	require.Error(t, core.Ping())
	require.Error(t, usage.Ping())
}

func TestRuntime_SettingsReadFailureKeepsPublishedConfig(t *testing.T) {
	db := newDesktopTestDB(t)
	app := newTestRuntime()
	app.settingsService = service.NewSettingsService(store.NewSQLiteSettingsStore(db))
	app.lanAccessGate = middleware.NewLANAccessGate(app.logger.Load())
	require.NoError(t, app.settingsService.InitDefaults(t.Context()))
	require.NoError(t, app.settingsService.UpdateAndApply(t.Context(), []*store.SettingRecord{
		{Category: service.CategoryRequest, Key: "global_timeout", Value: "23s"},
		{Category: service.CategoryAuth, Key: "token", Value: t.Name()},
		{Category: service.CategoryServer, Key: "lan_access", Value: "true"},
	}))
	app.config.Store(&config.Config{})
	app.applySettingsToConfig()
	previous := app.config.Load()
	require.Equal(t, 23*time.Second, previous.GlobalTimeout)
	require.NoError(t, db.Close())

	app.applySettingsToConfig()
	require.Same(t, previous, app.config.Load())
	enabled, configured := app.lanAccessGate.State()
	require.True(t, enabled && configured)
	file := &config.Config{Timezone: "UTC"}
	require.ErrorContains(t, app.reloadConfig(file), "读取运行设置快照失败")
	require.Same(t, previous, app.config.Load())
	require.Nil(t, app.logHandler.Load())
}

func TestRuntime_FileReloadKeepsDatabaseSettingsAndUpdatesYAML(t *testing.T) {
	home := isolateListenerHome(t)
	app := newSettingsTestRuntime(t)
	app.ctx = t.Context()
	app.logger.Store(slog.Default())
	app.configPath = filepath.Join(home, "config.yaml")
	writeConfig := func(level, heartbeat string) {
		data := fmt.Sprintf(`timezone: UTC
server:
  host: 127.0.0.1
endpoints_storage:
  type: sqlite
usage_tracking:
  enabled: false
streaming:
  heartbeat_interval: %s
logging:
  level: %s
  file_enabled: false
`, heartbeat, level)
		require.NoError(t, os.WriteFile(app.configPath, []byte(data), 0600))
	}
	writeConfig("info", "7s")
	require.NoError(t, app.loadRuntimeConfig(filepath.Join(home, "test.db")))
	require.NoError(t, app.settingsService.Set(t.Context(), service.CategoryRequest, "global_timeout", "1s"))
	require.NoError(t, app.settingsService.Set(t.Context(), service.CategoryStreaming, "response_header_timeout", "2s"))
	app.applySettingsToConfig()
	check := func(cfg *config.Config, heartbeat time.Duration) {
		require.Equal(t, time.Second, cfg.GlobalTimeout)
		require.Equal(t, 2*time.Second, cfg.Streaming.ResponseHeaderTimeout)
		require.Equal(t, heartbeat, cfg.Streaming.HeartbeatInterval)
	}
	initial := app.config.Load()
	check(initial, 7*time.Second)
	original := slog.Default()
	defer slog.SetDefault(original)
	app.setupLogger()
	defer app.closeLogs()
	app.setupConfigReload()
	require.NotNil(t, app.configWatcher)
	defer app.configWatcher.Close()
	// 单项保存已标记为需要重启。在此之前，不能因改了日志级别就提前使用这项值。
	app.settingsService.SetOnChangeCallback(app.applySettingsToConfig)
	require.NoError(t, app.Settings().UpdateSetting(settings.UpdateSettingInput{
		Category: service.CategoryRequest, Key: "global_timeout", Value: "17s",
	}))
	check(app.config.Load(), 7*time.Second)
	for _, change := range []struct {
		level     string
		heartbeat time.Duration
	}{{"warn", 7 * time.Second}, {"error", 9 * time.Second}} {
		writeConfig(change.level, change.heartbeat.String())
		require.Eventually(t, func() bool {
			return app.configWatcher.GetConfig().Logging.Level == change.level
		}, 4*time.Second, 10*time.Millisecond)
		check(app.config.Load(), change.heartbeat)
		check(initial, 7*time.Second)
	}
}
