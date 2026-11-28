package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

func newSubscriptionProxyTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CODEX_SQLITE_HOME", t.TempDir())
	app := newImageGenerationSettingsTestApp(t)
	app.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	app.subscriptionProxySettingsService = service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
	return app
}

func freeAppLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("获取空闲端口失败: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func subscriptionProxyInput(enabled bool, port int) CodexSubscriptionProxyConfigInput {
	return CodexSubscriptionProxyConfigInput{
		Enabled:       enabled,
		Mode:          service.CodexSubscriptionProxyModeSubscription,
		ListenHost:    "127.0.0.1",
		ListenPort:    port,
		WSCompression: service.CodexSubscriptionProxyCompressionAuto,
	}
}

func TestCodexSubscriptionProxyConfigFirstSaveReturnsSecretOnce(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	port := freeAppLoopbackPort(t)

	before, err := app.GetCodexSubscriptionProxyConfig()
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if before.Initialized {
		t.Fatal("首次读取不应已初始化")
	}
	if before.Mode != service.CodexSubscriptionProxyModeSubscription || before.ListenPort == 0 {
		t.Fatalf("默认值不符: %+v", before)
	}

	saved, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port), 0)
	if err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	if saved.AccessSecret == "" {
		t.Fatal("首次初始化应返回一次访问密钥")
	}
	if !strings.Contains(saved.AccessURL, saved.AccessSecret) {
		t.Fatalf("接入地址应包含访问密钥: %q", saved.AccessURL)
	}
	if !strings.Contains(saved.AccessURL, "/backend-api/codex") {
		t.Fatalf("接入地址应保留 provider 后缀: %q", saved.AccessURL)
	}
	// 前端在“改监听地址但不轮换”时会用同一格式本地重建地址，这里把格式钉死。
	wantURL := fmt.Sprintf("http://127.0.0.1:%d/subscription/%s/backend-api/codex", port, saved.AccessSecret)
	if saved.AccessURL != wantURL {
		t.Fatalf("接入地址格式不符:\n got %q\nwant %q", saved.AccessURL, wantURL)
	}
	if saved.Config.Revision != 1 || !saved.Config.Initialized || !saved.Config.AccessConfigured {
		t.Fatalf("保存结果不符: %+v", saved.Config)
	}

	again, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port), saved.Config.Revision)
	if err != nil {
		t.Fatalf("二次保存失败: %v", err)
	}
	if again.AccessSecret != "" || again.AccessURL != "" {
		t.Fatal("非初始化保存不应再返回访问密钥")
	}
	if again.Config.Revision != 2 {
		t.Fatalf("revision 应递增: %d", again.Config.Revision)
	}

	loaded, err := app.GetCodexSubscriptionProxyConfig()
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if !loaded.AccessConfigured || loaded.Enabled {
		t.Fatalf("读取结果不符: %+v", loaded)
	}
}

func TestCodexSubscriptionProxyConfigRejectsStaleRevision(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	port := freeAppLoopbackPort(t)

	saved, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port), 0)
	if err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}

	_, err = app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port), 0)
	if !errors.Is(err, service.ErrCodexSubscriptionProxyRevisionConflict) {
		t.Fatalf("过期 revision 应返回冲突: %v", err)
	}

	if _, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(true, port), saved.Config.Revision); err == nil || !strings.Contains(err.Error(), "联动预览") {
		t.Fatalf("保存绕过启停预览: %v", err)
	}
	updated, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port+1), saved.Config.Revision)
	if err != nil || updated.Config.ListenPort != port+1 {
		t.Fatal(updated.Config, err)
	}
}

func TestCodexSubscriptionProxySetEnabledAndRotateAccess(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	port := freeAppLoopbackPort(t)

	created, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, port), 0)
	if err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	oldSecret := created.AccessSecret

	if _, err := app.SetCodexSubscriptionProxyEnabled(true, created.Config.Revision); err == nil || !strings.Contains(err.Error(), "联动预览") {
		t.Fatalf("旧启停接口未提示预览: %v", err)
	}
	disabled, err := app.SetCodexSubscriptionProxyEnabled(false, created.Config.Revision)
	if err != nil {
		t.Fatalf("停用失败: %v", err)
	}
	if disabled.Config.Enabled {
		t.Fatal("停用意图未保存")
	}

	rotated, err := app.RotateCodexSubscriptionProxyAccess(disabled.Config.Revision)
	if err != nil {
		t.Fatalf("轮换失败: %v", err)
	}
	if rotated.AccessSecret == "" || rotated.AccessSecret == oldSecret {
		t.Fatalf("轮换应返回新的访问密钥: %q", rotated.AccessSecret)
	}
	if rotated.Config.Revision != disabled.Config.Revision+1 {
		t.Fatalf("轮换应递增 revision: %d", rotated.Config.Revision)
	}
	if rotated.Config.Enabled {
		t.Fatal("轮换不应改变启用意图")
	}

	settings, _ := app.subscriptionProxyDeps()
	state, err := settings.Load(context.Background())
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	hash := state.Config.AccessHashBytes()
	if service.VerifyCodexSubscriptionProxyAccessSecret(hash, oldSecret) {
		t.Fatal("旧密钥应立即失效")
	}
	if !service.VerifyCodexSubscriptionProxyAccessSecret(hash, rotated.AccessSecret) {
		t.Fatal("新密钥应可校验")
	}
}

func TestCodexSubscriptionProxySaveRejectsListenChangeWhileRunning(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	port := freeAppLoopbackPort(t)

	runtime := proxy.NewCodexSubscriptionProxyRuntime(nil, app.logger)
	app.subscriptionProxyMu.Lock()
	app.subscriptionProxyRuntime = runtime
	app.subscriptionProxyMu.Unlock()
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = runtime.Stop(stopCtx)
	})

	created, err := (accessEndpoint{app}).Change(t.Context(), clientaccess.Settings(subscriptionProxyInput(true, port)), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	applyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	settings, _ := app.subscriptionProxyDeps()
	persisted, err := settings.Load(applyCtx)
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	snapshot := &proxy.SubscriptionProxySnapshot{
		Revision:      persisted.Config.Revision,
		Enabled:       true,
		Mode:          persisted.Config.Mode,
		ListenHost:    persisted.Config.ListenHost,
		ListenPort:    persisted.Config.ListenPort,
		WSCompression: persisted.Config.WSCompression,
		AccessHash:    persisted.Config.AccessHashBytes(),
	}
	if err := runtime.Apply(applyCtx, snapshot); err != nil {
		t.Fatalf("启动运行态失败: %v", err)
	}

	_, err = app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(true, port+1), created.Revision)
	if !errors.Is(err, proxy.ErrSubscriptionProxyListenAddressLocked) {
		t.Fatalf("运行中改端口应被拒绝: %v", err)
	}

	loaded, err := app.GetCodexSubscriptionProxyConfig()
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if loaded.Revision != created.Revision || loaded.ListenPort != port {
		t.Fatalf("被拒绝的保存不应写入配置: %+v", loaded)
	}

	// 停用意图可以带着新端口保存，运行态随后停止。
	stopped, err := (accessEndpoint{app}).Change(t.Context(), clientaccess.Settings(subscriptionProxyInput(false, port+1)), created.Revision, "")
	if err != nil {
		t.Fatalf("停用并改端口应被允许: %v", err)
	}
	if stopped.ListenPort != port+1 || stopped.Enabled {
		t.Fatalf("配置不符: %+v", stopped)
	}
}

func TestCodexSubscriptionProxyConfigStaysOutOfGenericSettingsReads(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)

	if _, err := app.SaveCodexSubscriptionProxyConfig(subscriptionProxyInput(false, freeAppLoopbackPort(t)), 0); err != nil {
		t.Fatalf("初始化配置失败: %v", err)
	}

	all, err := app.GetAllSettings()
	if err != nil {
		t.Fatalf("读取设置列表失败: %v", err)
	}
	for _, item := range all {
		if item.Category == service.CategoryCodexSubscriptionProxy {
			t.Fatalf("受保护分类不应出现在通用设置列表: %+v", item)
		}
	}

	// 通用写入入口对该分类仍然明确拒绝，不会出现“列表看不到但能改”。
	if err := app.settingsService.Set(context.Background(), service.CategoryCodexSubscriptionProxy, service.CodexSubscriptionProxyConfigKey, "{}"); !errors.Is(err, service.ErrProtectedSettingsCategory) {
		t.Fatalf("通用写入应被拒绝: %v", err)
	}
	if err := app.settingsService.ResetCategory(context.Background(), service.CategoryCodexSubscriptionProxy); !errors.Is(err, service.ErrProtectedSettingsCategory) {
		t.Fatalf("通用重置应被拒绝: %v", err)
	}
}

func TestCodexSubscriptionProxyStatusWithoutRuntime(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)

	status, err := app.GetCodexSubscriptionProxyStatus()
	if err != nil {
		t.Fatalf("读取状态失败: %v", err)
	}
	if status.State != proxy.SubscriptionProxyStateStopped {
		t.Fatalf("未装配运行态应为 stopped: %+v", status)
	}
	if status.AccessConfigured {
		t.Fatal("未初始化时不应显示已配置访问密钥")
	}
}

// 验证 Wails 的同一入口同时使用真实的设置存储、回环监听与字段写入。
func TestCodexClientAccessFirstSubscription(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(map[bool]string{false: "启用和解除", true: "端口占用补偿"}[busy], func(t *testing.T) {
			app := newSubscriptionProxyTestApp(t)
			main := httptest.NewServer(nil)
			t.Cleanup(main.Close)
			app.proxyServer = main.Config
			app.config = &config.Config{}
			app.config.Server.Port = main.Listener.Addr().(*net.TCPAddr).Port
			app.config.AccountPool.Enabled = true
			pool, _ := newAccountPoolAPITestApp(t)
			app.accountPoolStore = pool.accountPoolStore
			_, err := app.accountPoolStore.CreateAccount(t.Context(), &store.UpstreamAccountRecord{
				ProviderType: "api_key", AccountName: "测试", CredentialRaw: "fixture", Enabled: true, State: "active", QuotaStatus: "ok",
			})
			if err != nil {
				t.Fatal(err)
			}
			home := os.Getenv("CODEX_HOME")
			path := filepath.Join(home, "config.toml")
			const initial = "# 保留注释\nmodel_provider = 'local'\n"
			if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			app.historyOnce.Do(func() {
				app.historySync = codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"),
					func(context.Context, string, []codexhistory.Store) ([]codexhistory.StoreUse, error) { return nil, nil },
					func(context.Context, []codexhistory.Store) error { return nil })
			})
			rt := proxy.NewCodexSubscriptionProxyRuntime(nil, app.logger)
			app.subscriptionProxyRuntime = rt
			t.Cleanup(func() { _ = rt.Stop(context.Background()) })
			t.Cleanup(app.accessManager().Close)
			port := freeAppLoopbackPort(t)
			if busy {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				port = listener.Addr().(*net.TCPAddr).Port
			}
			do := func(in clientaccess.Input) clientaccess.Result {
				t.Helper()
				r, err := app.CodexClientAccess(t.Context(), in)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			desired := clientaccess.Settings(subscriptionProxyInput(true, port))
			r := do(clientaccess.Input{Action: "preview", Operation: "enable", Settings: &desired})
			if r.State != "preview" || len(r.Issues) > 0 || r.AccessURL != "" || r.Running != "" {
				t.Fatalf("首次预览未就绪：%s %v %s", r.State, r.Issues, r.Running)
			}
			token := r.Token
			r = do(clientaccess.Input{Action: "execute", Token: token})
			actual, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if busy {
				state, err := app.GetCodexSubscriptionProxyConfig()
				if err != nil || state.Initialized || r.State != "failed" || string(actual) != initial || r.Pending != nil {
					t.Fatalf("启动失败后未回到初始状态：%s %s %v", r.State, r.Message, err)
				}
				return
			}
			if r.State != "complete" || !r.Listener.Enabled || r.Listener.State != "running" || r.AccessURL == "" || !strings.Contains(string(actual), r.AccessURL) {
				t.Fatalf("首次接入未通过：%s %s", r.State, r.Message)
			}
			if dup := do(clientaccess.Input{Action: "execute", Token: token}); dup.AccessURL != "" || dup.BatchID != r.BatchID {
				t.Fatal("重复执行披露凭据或创建了第二笔批次")
			}
			journal, err := os.ReadFile(filepath.Join(codexhistory.PrivateRecordDir("client-access"), "access.json"))
			if err != nil || strings.Contains(string(journal), r.AccessURL) {
				t.Fatalf("私有记录不符合预期：%v", err)
			}
			for _, op := range []string{"attach-main", "attach-subscription"} {
				p := do(clientaccess.Input{Action: "preview", Operation: op})
				if len(p.Issues) != 0 {
					t.Fatal(op, p.Issues)
				}
				done := do(clientaccess.Input{Action: "execute", Token: p.Token})
				wantRunning := op == "attach-subscription"
				address := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
				c, dialErr := net.DialTimeout("tcp", address, time.Second)
				if c != nil {
					c.Close()
				}
				if done.State != "complete" || done.Listener.Enabled != wantRunning || (dialErr == nil) != wantRunning {
					t.Fatal(op, done.State, done.Message, dialErr)
				}
			}
			d := do(clientaccess.Input{Action: "preview", Operation: "detach"})
			d = do(clientaccess.Input{Action: "execute", Token: d.Token})
			actual, err = os.ReadFile(path)
			if err != nil || d.State != "complete" || d.CurrentProvider != "local" || !d.Listener.Enabled || !strings.HasPrefix(string(actual), initial) || strings.Contains(string(actual), "openai_base_url") || !strings.Contains(string(actual), "[model_providers.sinuoo]") {
				t.Fatalf("解除接入结果异常：%s %s %v", d.State, d.Message, err)
			}
		})
	}
}

func TestCodexSubscriptionProxyRotateReturnsNewURLWithListenFailure(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	// 模拟持久设置已启用、启动时端口被占用。
	port := taken.Addr().(*net.TCPAddr).Port
	previous, err := app.subscriptionProxySettingsService.Save(t.Context(), service.CodexSubscriptionProxyConfigInput(subscriptionProxyInput(true, port)), 0)
	if err != nil {
		t.Fatal(err)
	}
	app.subscriptionProxyRuntime = proxy.NewCodexSubscriptionProxyRuntime(nil, app.logger)
	rotated, err := app.RotateCodexSubscriptionProxyAccess(previous.Config.Revision)
	if err != nil || rotated.RuntimeError == "" || rotated.AccessSecret == "" || rotated.AccessSecret == previous.AccessSecret || !strings.Contains(rotated.AccessURL, rotated.AccessSecret) {
		t.Fatalf("监听失败时，轮换结果须同时交付新地址和错误：%v", err)
	}
}

func TestCodexSubscriptionProxyRetryRestoringOccupiedListener(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	rt := proxy.NewCodexSubscriptionProxyRuntime(nil, app.logger)
	app.subscriptionProxyRuntime = rt
	t.Cleanup(func() { _ = rt.Stop(context.Background()) })
	e := accessEndpoint{app}
	port := freeAppLoopbackPort(t)
	initial, err := e.Change(t.Context(), clientaccess.Settings(subscriptionProxyInput(true, port)), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	off := initial.Settings
	off.Enabled = false
	stopped, err := e.Change(t.Context(), off, initial.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", initial.ListenAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Close() })
	if err = e.Restore(t.Context(), initial, stopped.Revision); err == nil {
		t.Fatal("端口被占用时应保留待恢复状态")
	}
	retry, err := e.Snapshot(t.Context())
	if err != nil || retry.Settings != initial.Settings || retry.Revision != stopped.Revision+1 {
		t.Fatalf("补偿意图未保存 %v", err)
	}
	if err = taken.Close(); err != nil {
		t.Fatal(err)
	}
	if err = e.Restore(t.Context(), initial, retry.Revision); err != nil {
		t.Fatal(err)
	}
	final, err := e.Snapshot(t.Context())
	if err != nil || final.State != "running" || final.Revision != retry.Revision {
		t.Fatal("重试只应重新监听", final, err)
	}
}
