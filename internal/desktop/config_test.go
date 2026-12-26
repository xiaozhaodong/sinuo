package desktop

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/api/settings"
	"sinuo/internal/endpoint"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/utils"

	"github.com/stretchr/testify/require"
)

func TestResolveStartupConfigPath_UsesExplicitPathWhenProvided(t *testing.T) {
	tempDir := t.TempDir()
	explicitPath := filepath.Join(tempDir, "custom.yaml")
	resolvedPath, created, err := resolveStartupConfigPath(explicitPath, true, filepath.Join(tempDir, "config"), []byte("embedded"))
	if err != nil {
		t.Fatalf("resolveStartupConfigPath failed: %v", err)
	}
	if created {
		t.Fatal("expected explicit config path to skip default file creation")
	}
	if resolvedPath != explicitPath {
		t.Fatalf("expected explicit path %q, got %q", explicitPath, resolvedPath)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "config", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("expected default desktop config to remain absent, stat err=%v", err)
	}
}

func TestResolveStartupConfigPath_CreatesPersistentConfigWhenMissing(t *testing.T) {
	tempDir := t.TempDir()
	configDir := filepath.Join(tempDir, "config")
	resolvedPath, created, err := resolveStartupConfigPath("", false, configDir, []byte("hello: world\n"))
	if err != nil {
		t.Fatalf("resolveStartupConfigPath failed: %v", err)
	}
	if !created {
		t.Fatal("expected config file to be created on first run")
	}
	wantPath := filepath.Join(configDir, "config.yaml")
	if resolvedPath != wantPath {
		t.Fatalf("expected resolved path %q, got %q", wantPath, resolvedPath)
	}
	content, err := os.ReadFile(resolvedPath)
	if err != nil {
		t.Fatalf("read created config failed: %v", err)
	}
	if string(content) != "hello: world\n" {
		t.Fatalf("unexpected created config content: %q", string(content))
	}
}

func TestResolveStartupConfigPath_PreservesExistingPersistentConfig(t *testing.T) {
	tempDir := t.TempDir()
	configDir := filepath.Join(tempDir, "config")
	configPath := filepath.Join(configDir, "config.yaml")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("mkdir config dir failed: %v", err)
	}
	if err := os.WriteFile(configPath, []byte("existing: true\n"), 0o644); err != nil {
		t.Fatalf("seed existing config failed: %v", err)
	}
	resolvedPath, created, err := resolveStartupConfigPath("", false, configDir, []byte("embedded: true\n"))
	if err != nil {
		t.Fatalf("resolveStartupConfigPath failed: %v", err)
	}
	if created {
		t.Fatal("expected existing config file to be preserved")
	}
	if resolvedPath != configPath {
		t.Fatalf("expected resolved path %q, got %q", configPath, resolvedPath)
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read existing config failed: %v", err)
	}
	if string(content) != "existing: true\n" {
		t.Fatalf("expected existing content to stay unchanged, got %q", string(content))
	}
}

// 账号固定记录的持久化和桌面设置都可进入同一个同步回调。
// 已发给读取者的配置必须始终保持本轮的一致状态。
func TestRuntime_SettingsPublishCompleteSnapshots(t *testing.T) {
	app := newSettingsTestRuntime(t)
	app.logger.Store(slog.New(slog.NewTextHandler(io.Discard, nil)))
	initial := &config.Config{GlobalTimeout: 10 * time.Second}
	app.config.Store(initial)
	app.portManager = utils.NewPortManager(40404)
	app.portManager.SetActualPort(40404)
	app.proxyServer = &http.Server{}
	app.settingsService.SetOnChangeCallback(app.applySettingsToConfig)

	var readers sync.WaitGroup
	done := make(chan struct{})
	readers.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			_ = app.ClaudeEntry().GetClaudeSubscriptionRateLimit()
			_ = app.codexAccessState()
			_ = app.GetConfig()
			cfg := app.config.Load()
			if cfg.Auth.Enabled != (cfg.GlobalTimeout == 20*time.Second) {
				t.Errorf("读取到了两次更新间的中间状态 %v / %s", cfg.Auth.Enabled, cfg.GlobalTimeout)
				return
			}
		}
	})
	defer func() { close(done); readers.Wait() }()
	for i := range 10 {
		enabled := i%2 == 0
		timeout := 10 * time.Second
		if enabled {
			timeout = 20 * time.Second
		}
		previous := app.config.Load()
		previousAuth := previous.Auth.Enabled
		err := app.Settings().BatchUpdateSettings(settings.BatchUpdateSettingsInput{Settings: []settings.UpdateSettingInput{
			{Category: service.CategoryAuth, Key: "enabled", Value: strconv.FormatBool(enabled)},
			{Category: service.CategoryRequest, Key: "global_timeout", Value: timeout.String()},
		}})
		require.NoError(t, err)
		require.Equal(t, previousAuth, previous.Auth.Enabled)
		require.Equal(t, enabled, app.GetConfig().AuthEnabled)
		require.Equal(t, enabled, app.codexAccessState().Auth.Enabled)
		require.Equal(t, timeout, app.config.Load().GlobalTimeout)
	}
}

// 只把本机 HTTP 探测和 count_tokens 请求放进热重载窗口，不需要真实端点或账号。
func TestRuntime_ConfigPublicationDuringRequests(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(local.Close)
	cfg := &config.Config{
		Health:    config.HealthConfig{Timeout: time.Second},
		Endpoints: []config.EndpointConfig{{Name: "local", URL: local.URL, Timeout: time.Second}},
	}
	app := newTestRuntime()
	app.config.Store(cfg)
	app.endpointManager = endpoint.NewManager(cfg)
	t.Cleanup(app.endpointManager.Stop)
	app.proxyHandler = proxy.NewHandler(app.endpointManager, cfg)
	var readers sync.WaitGroup
	readers.Go(func() {
		for range 12 {
			req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"local","messages":[]}`))
			resp := httptest.NewRecorder()
			app.proxyHandler.ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Errorf("本机计数响应状态码 %d", resp.Code)
				return
			}
			healthy, failed, err := app.endpointManager.BatchHealthCheckAll()
			if err != nil || healthy != 1 || failed != 0 {
				t.Errorf("本机健康检查结果 %d / %d，错误 %v", healthy, failed, err)
				return
			}
		}
	})
	for i := range 24 {
		next := *cfg
		next.TokenCounting.Enabled = i%2 == 0
		app.configMu.Lock()
		app.publishConfig(&next)
		app.configMu.Unlock()
	}
	readers.Wait()
}
