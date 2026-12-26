package claudeentry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	"sinuo/internal/clientaccess"
	"sinuo/internal/endpoint"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/utils"

	_ "github.com/mattn/go-sqlite3"
)

type claudeTestHost struct {
	*API
	mu          sync.RWMutex
	config      *config.Config
	startup     Startup
	proxyServer *http.Server
	portManager *utils.PortManager
	closing     atomic.Bool
}

func (app *claudeTestHost) current() State {
	state := State{Proxy: app.startup.Proxy, Auth: app.config.Auth}
	if app.proxyServer != nil && app.portManager != nil && !app.closing.Load() {
		state.Listening = true
		state.ActualPort = app.portManager.GetActualPort()
	}
	return state
}

func (app *claudeTestHost) setup() {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.Setup(context.Background(), app.startup)
}

// newClaudeCodeEntryTestApp 使用独立的 Claude 配置目录和内存数据库，装配真实设置服务、代理和日志中间件。
func newClaudeCodeEntryTestApp(t *testing.T) *claudeTestHost {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	schemaSQL, err := os.ReadFile(filepath.Join("..", "..", "tracking", "schema.sql"))
	if err != nil {
		t.Fatalf("read schema failed: %v", err)
	}
	if _, err := db.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("exec schema failed: %v", err)
	}

	cfg := &config.Config{}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	app := &claudeTestHost{
		config: cfg,
		startup: Startup{
			Settings: store.NewSQLiteSettingsStore(db),
			Proxy:    proxy.NewHandler(manager, cfg),
			Logging:  middleware.NewLoggingMiddleware(logger),
			Logger:   logger,
		},
	}
	app.API = New(Host{
		Guard: &app.mu, Current: app.current, Closing: app.closing.Load,
		Emit: func(string, any) {},
	})
	var ids atomic.Uint32
	app.startup.Logging.SetRequestIDGenerator(func(context.Context) (string, error) {
		return fmt.Sprintf("req-%08x", ids.Add(1)), nil
	})
	t.Cleanup(func() {
		if err := app.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return app
}

func startClaudeAccessTestMain(t *testing.T, app *claudeTestHost, auth config.AuthConfig) string {
	t.Helper()
	app.config.Auth = auth
	main := httptest.NewServer(middleware.NewAuthMiddleware(auth).Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	t.Cleanup(main.Close)
	mainPort := main.Listener.Addr().(*net.TCPAddr).Port
	app.config.Server.Port = 8087
	app.proxyServer = main.Config
	app.portManager = utils.NewPortManager(8087)
	app.portManager.SetActualPort(mainPort)
	return main.URL
}

func applyClaudeAccessTest(t *testing.T, app *claudeTestHost, input ClaudeCodeEntryInput) (ClaudeCodeEntryInfo, error) {
	t.Helper()
	preview, err := app.PreviewClaudeCodeAccess(input)
	if err != nil {
		return ClaudeCodeEntryInfo{}, err
	}
	if preview.Blocker != "" {
		return ClaudeCodeEntryInfo{}, errors.New(preview.Blocker)
	}
	input.PreviewToken = preview.Token
	return app.SaveClaudeCodeEntrySettings(input)
}

func setClaudeAccessTestSettings(t *testing.T, raw string) string {
	t.Helper()
	path, err := clientaccess.ClaudeSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertClaudeAccessTestAddress(t *testing.T, path string, expected service.ClaudeBaseURL) {
	t.Helper()
	state, err := clientaccess.ReadClaudeSettings(path)
	if err != nil || state.BaseURL != expected {
		t.Fatalf("用户设置未指向预期地址: got=%v expected=%v err=%v", state.BaseURL, expected, err)
	}
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port failed: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func TestClaudeCodeAccess_RealListenerMainPortAndRestore(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	mainURL := startClaudeAccessTestMain(t, app, config.AuthConfig{})
	path := setClaudeAccessTestSettings(t, `{"theme":"dark","env":{"OTHER":"keep"}}`)
	app.setup()
	input := ClaudeCodeEntryInput{Enabled: true, ListenPort: freeLoopbackPort(t), Mode: "endpoint"}
	wantDedicated := fmt.Sprintf("http://127.0.0.1:%d", input.ListenPort)
	preview, err := app.PreviewClaudeCodeAccess(input)
	if err != nil || preview.Before != "未设置" || preview.After != wantDedicated || !preview.Changes || preview.Token == "" {
		t.Fatalf("首次启用预览错误: %+v %v", preview, err)
	}
	if _, err := app.SaveClaudeCodeEntrySettings(input); err == nil {
		t.Fatal("未经预览确认不得启用并改用户设置")
	}
	assertClaudeAccessTestAddress(t, path, service.ClaudeBaseURL{})
	// 修改不相关字段后，旧预览可按最新文件补丁，不应覆盖该字段。
	setClaudeAccessTestSettings(t, `{"theme":"light","env":{"OTHER":"keep"}}`)
	input.PreviewToken = preview.Token
	info, err := app.SaveClaudeCodeEntrySettings(input)
	if err != nil || !info.Running || !info.ClientManaged || !info.ClientRestart {
		t.Fatalf("启用失败: %+v %v", info, err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress(wantDedicated))
	client := &http.Client{Timeout: time.Second}
	response, err := client.Get(wantDedicated)
	if err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("专用端口应真实提供 HTTP 监听: err=%v", err)
	}
	_ = response.Body.Close()
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	badInput := input
	badInput.ListenPort = occupied.Addr().(*net.TCPAddr).Port
	if _, err := applyClaudeAccessTest(t, app, badInput); err == nil {
		t.Fatal("被占用的专用端口应拒绝应用")
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress(wantDedicated))
	if status, err := app.GetClaudeCodeEntryStatus(); err != nil || !status.Running || status.ListenPort != input.ListenPort {
		t.Fatalf("旧监听应仍可用: status=%+v err=%v", status, err)
	}
	input.ListenPort = freeLoopbackPort(t)
	info, err = applyClaudeAccessTest(t, app, input)
	if err != nil || !info.Running || !info.ClientRestart {
		t.Fatalf("改变专用端口失败: %+v %v", info, err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress(info.BaseURL))
	beforeMode, _ := os.Stat(path)
	if _, err := app.SetClaudeCodeEntryMode("subscription"); err != nil {
		t.Fatal(err)
	}
	afterMode, _ := os.Stat(path)
	if beforeMode == nil || afterMode == nil || !os.SameFile(beforeMode, afterMode) {
		t.Fatal("模式切换不应替换用户设置文件")
	}
	input.Mode, input.Enabled = "subscription", false
	info, err = applyClaudeAccessTest(t, app, input)
	if err != nil || info.Running || info.Enabled || !info.ClientRestart || info.ClientURL != mainURL {
		t.Fatalf("停用应切回实际在监听的主端口: %+v %v", info, err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress(mainURL))
	info, err = applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{AccessAction: claudeAccessDetach})
	if err != nil || info.ClientManaged || !info.ClientRestart {
		t.Fatalf("解除接入失败: %+v %v", info, err)
	}
	assertClaudeAccessTestAddress(t, path, service.ClaudeBaseURL{})
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), `"theme": "light"`) || !strings.Contains(string(raw), `"OTHER": "keep"`) {
		t.Fatalf("应保留其他用户设置: err=%v", err)
	}
}

func TestClaudeCodeAccess_AuthenticationAndManualAddress(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	mainURL := startClaudeAccessTestMain(t, app, config.AuthConfig{Enabled: true, Token: "expected"})
	path := setClaudeAccessTestSettings(t, `{"apiKeyHelper":"unused","env":{"ANTHROPIC_AUTH_TOKEN":"other","ANTHROPIC_API_KEY":"expected","ANTHROPIC_BASE_URL":"https://original.test/path?key=secret"}}`)
	app.setup()
	input := ClaudeCodeEntryInput{Enabled: true, ListenPort: freeLoopbackPort(t), Mode: "subscription"}
	preview, err := app.PreviewClaudeCodeAccess(input)
	if err != nil || !strings.Contains(preview.Blocker, "apiKeyHelper") || strings.Contains(preview.Before, "secret") {
		t.Fatalf("订阅鉴权冲突与地址遮挡: %+v %v", preview, err)
	}
	input.Mode = "endpoint"
	if _, err := applyClaudeAccessTest(t, app, input); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetClaudeCodeEntryMode("subscription"); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_AUTH_TOKEN") {
		t.Fatalf("请求页等切订阅须检查现有凭据: %v", err)
	}
	off := input
	off.Enabled = false
	preview, err = app.PreviewClaudeCodeAccess(off)
	if err != nil || preview.After != mainURL || !strings.Contains(preview.Blocker, "主端口已开启访问鉴权") {
		t.Fatalf("错误的优先令牌须阻止停用: %+v %v", preview, err)
	}
	off.PreviewToken = preview.Token
	if _, err := app.SaveClaudeCodeEntrySettings(off); err == nil {
		t.Fatal("鉴权不匹配时停用应拒绝")
	}
	current, _ := app.GetClaudeCodeEntryStatus()
	if !current.Running {
		t.Fatal("主端口鉴权校验失败应保留专用监听")
	}
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_AUTH_TOKEN":"expected","ANTHROPIC_BASE_URL":%q}}`, current.BaseURL))
	if _, err := applyClaudeAccessTest(t, app, off); err != nil {
		t.Fatal(err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress(mainURL))
	original := claudeLocalAddress("https://original.test/path?key=secret")
	if _, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{AccessAction: claudeAccessDetach}); err != nil {
		t.Fatal(err)
	}
	assertClaudeAccessTestAddress(t, path, original)
	if _, err := applyClaudeAccessTest(t, app, input); err != nil {
		t.Fatal(err)
	}
	manual := claudeLocalAddress("https://manual.test")
	setClaudeAccessTestSettings(t, `{"env":{"ANTHROPIC_BASE_URL":"https://manual.test"}}`)
	if _, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{AccessAction: claudeAccessDetach}); err != nil {
		t.Fatal(err)
	}
	if _, err := applyClaudeAccessTest(t, app, off); err != nil {
		t.Fatal(err)
	}
	assertClaudeAccessTestAddress(t, path, manual)
}

func TestClaudeCodeAccess_StartupReconcilesCommittedAddressWithoutAppLockRecursion(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	port := freeLoopbackPort(t)
	address := claudeLocalAddress(fmt.Sprintf("http://127.0.0.1:%d", port))
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, address.Value))
	_, settings, err := readClaudeClientSettings()
	if err != nil {
		t.Fatal(err)
	}
	serviceStore := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	before := service.DefaultClaudeCodeEntryConfig()
	next := service.ClaudeCodeEntryInput{Enabled: true, ListenPort: port, Mode: "endpoint"}
	journal := before
	journal.Pending = &service.ClaudeCodeAccessPending{
		Path: settings.ResolvedPath(), Before: service.ClaudeBaseURL{}, After: address, Next: next,
		Access: &service.ClaudeCodeAccess{Path: settings.ResolvedPath(), Applied: address},
	}
	if _, err := serviceStore.SaveState(context.Background(), before, journal); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	go func() {
		app.mu.Lock()
		defer app.mu.Unlock()
		app.Setup(context.Background(), app.startup)
		close(started)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("启动持有 App 锁时接入恢复发生死锁")
	}
	info, err := app.GetClaudeCodeEntryStatus()
	if err != nil || !info.Running || !info.ClientManaged || info.ClientPending || info.ListenPort != port {
		t.Fatalf("已落外部地址的操作应正常完成: %+v %v", info, err)
	}
}

func TestClaudeCodeAccess_LegacyEnableAndStalePreview(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	path := setClaudeAccessTestSettings(t, `{"env":{"ANTHROPIC_BASE_URL":"https://previous.test"}}`)
	port := freeLoopbackPort(t)
	settings := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	if _, err := settings.Save(context.Background(), service.ClaudeCodeEntryInput{Enabled: true, ListenPort: port, Mode: "endpoint"}); err != nil {
		t.Fatal(err)
	}
	app.setup()
	info, err := app.GetClaudeCodeEntryStatus()
	if err != nil || !info.Running || info.ClientManaged {
		t.Fatalf("旧版运行配置应启动并等用户接入: %+v %v", info, err)
	}
	input := ClaudeCodeEntryInput{AccessAction: claudeAccessConnect}
	preview, err := app.PreviewClaudeCodeAccess(input)
	if err != nil {
		t.Fatal(err)
	}
	input.PreviewToken = preview.Token
	setClaudeAccessTestSettings(t, `{"env":{"ANTHROPIC_BASE_URL":"https://changed.test"}}`)
	if _, err := app.SaveClaudeCodeEntrySettings(input); err == nil || !strings.Contains(err.Error(), "重新预览") {
		t.Fatalf("地址变化后旧预览不得执行: %v", err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress("https://changed.test"))
	if _, err := applyClaudeAccessTest(t, app, input); err != nil {
		t.Fatal(err)
	}
	if _, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{AccessAction: claudeAccessDetach}); err != nil {
		t.Fatal(err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress("https://changed.test"))
}

type failingClaudeFinalizeStore struct {
	store.SettingsStore
	failOnce bool
}

func (s *failingClaudeFinalizeStore) CompareAndSwapValue(ctx context.Context, category, key, before, after string) (bool, error) {
	if s.failOnce && category == service.CategoryClaudeCodeEntry && strings.Contains(before, `"pending":`) && !strings.Contains(after, `"pending":`) {
		s.failOnce = false
		return false, errors.New("测试注入：最终落库失败")
	}
	return s.SettingsStore.CompareAndSwapValue(ctx, category, key, before, after)
}

func TestClaudeCodeAccess_CompensatesWhenFinalSaveFails(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	injected := &failingClaudeFinalizeStore{SettingsStore: app.startup.Settings, failOnce: true}
	app.startup.Settings = injected
	path := setClaudeAccessTestSettings(t, `{"env":{"ANTHROPIC_BASE_URL":"https://previous.test"}}`)
	app.setup()
	input := ClaudeCodeEntryInput{Enabled: true, ListenPort: freeLoopbackPort(t), Mode: "endpoint"}
	if _, err := applyClaudeAccessTest(t, app, input); err == nil || !strings.Contains(err.Error(), "已恢复") || injected.failOnce {
		t.Fatalf("最终保存失败应当撤回字段和临时监听: %v", err)
	}
	assertClaudeAccessTestAddress(t, path, claudeLocalAddress("https://previous.test"))
	info, err := app.GetClaudeCodeEntryStatus()
	if err != nil || info.Running || info.ClientManaged || info.ClientPending {
		t.Fatalf("撤回后应清理待完成记录: %+v %v", info, err)
	}
	if info, err = applyClaudeAccessTest(t, app, input); err != nil || !info.Running || !info.ClientManaged {
		t.Fatalf("撤回后应可正常重试: %+v %v", info, err)
	}
}

func TestClaudeCodeAccess_StaleProcessCannotReplaceSavedAddressRecord(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	ctx := context.Background()
	serviceA := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	serviceB := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	previous, err := serviceA.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := previous
	next.Access = &service.ClaudeCodeAccess{
		Path: filepath.Join(t.TempDir(), "settings.json"), Applied: claudeLocalAddress("http://127.0.0.1:18088"),
		Original: claudeLocalAddress("https://previous.test"),
	}
	if _, err := serviceA.SaveState(ctx, previous, next); err != nil {
		t.Fatal(err)
	}
	if _, err := serviceB.SaveState(ctx, previous, previous); !errors.Is(err, service.ErrClaudeCodeEntryStateChanged) {
		t.Fatalf("旧的进程快照不应覆盖已落库的地址: %v", err)
	}
	found, err := serviceB.Load(ctx)
	if err != nil || found.Access == nil || *found.Access != *next.Access {
		t.Fatalf("先落库的恢复记录应保留: %+v %v", found.Access, err)
	}
}

func TestClaudeCodeAccess_RecognizesManuallyConfiguredRunningPorts(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	main := startClaudeAccessTestMain(t, app, config.AuthConfig{})
	app.setup()
	// 令首选端口与本次实际端口明确不同，避免断言依赖测试机上的端口分配。
	actual := app.portManager.GetActualPort()
	preferred := actual - 1
	app.portManager.SetPreferredPort(preferred)
	for _, tc := range []struct {
		name    string
		address string
		route   string
	}{
		{"实际主端口", main, claudeRouteMain},
		{"localhost 和末尾斜杠", strings.Replace(main, "127.0.0.1", "localhost", 1) + "/", claudeRouteMain},
		{"同端口但未监听 IPv6", fmt.Sprintf("http://[::1]:%d", actual), ""},
		{"仅匹配首选端口", fmt.Sprintf("http://127.0.0.1:%d", preferred), ""},
		{"外部地址", "https://example.test", ""},
		{"主端口添加路径", main + "/other", ""},
		{"空字符串", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, tc.address))
			info, err := app.GetClaudeCodeEntryStatus()
			if err != nil || info.ClientRoute != tc.route || info.ClientManaged {
				t.Fatalf("状态应匹配配置地址和实际监听，管理状态独立: %+v %v", info, err)
			}
		})
	}

	t.Run("实际主端口的 IPv6 回环", func(t *testing.T) {
		addr := fmt.Sprintf("[::1]:%d", actual)
		listener, err := net.Listen("tcp6", addr)
		if err != nil {
			t.Skipf("测试环境无法绑定 IPv6 回环: %v", err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, "http://"+addr+"/"))
		if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != claudeRouteMain || info.ClientManaged {
			t.Fatalf("监听中的 IPv6 回环也应报告主端口接入: %+v %v", info, err)
		}
	})

	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, main))
	if err := app.proxyServer.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != "" {
		t.Fatalf("已关闭的主端口不应报告接入: %+v %v", info, err)
	}
}

func TestClaudeCodeAccess_RecognizesDedicatedListenerIndependentlyOfManagement(t *testing.T) {
	app := newClaudeCodeEntryTestApp(t)
	main := startClaudeAccessTestMain(t, app, config.AuthConfig{})
	port := freeLoopbackPort(t)
	dedicatedURL := fmt.Sprintf("http://localhost:%d/", port)
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, dedicatedURL))
	settings := service.NewClaudeCodeEntrySettingsService(app.startup.Settings)
	if _, err := settings.Save(context.Background(), service.ClaudeCodeEntryInput{Enabled: true, ListenPort: port, Mode: "endpoint"}); err != nil {
		t.Fatal(err)
	}
	app.setup()
	if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != claudeRouteDedicated || info.ClientManaged {
		t.Fatalf("手动指向运行中的专用入口也算接入: %+v %v", info, err)
	}
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":"http://[::1]:%d"}}`, port))
	if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != "" {
		t.Fatalf("专用入口仅监听 IPv4: %+v %v", info, err)
	}
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, dedicatedURL))
	if _, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{AccessAction: claudeAccessConnect}); err != nil {
		t.Fatal(err)
	}
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, main))
	if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != claudeRouteMain ||
		!info.ClientManaged || !info.ClientChanged {
		t.Fatalf("同时报告已手改和真实主端口接入: %+v %v", info, err)
	}
	setClaudeAccessTestSettings(t, fmt.Sprintf(`{"env":{"ANTHROPIC_BASE_URL":%q}}`, dedicatedURL))
	if err := app.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if info, err := app.GetClaudeCodeEntryStatus(); err != nil || info.ClientRoute != "" {
		t.Fatalf("已关闭的专用入口不应报告接入: %+v %v", info, err)
	}
	if err := checkClaudeMainListener(context.Background(), strings.TrimPrefix(main, "http://")); err != nil {
		t.Fatalf("停用专用入口不能关闭主监听: %v", err)
	}
	if conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("停止后专用端口仍在接受连接")
	}
}

// pausedClaudeStore 在写入待完成记录后暂停，模拟提交用户文件前主入口发生变化。
type pausedClaudeStore struct {
	store.SettingsStore
	saved, resume chan struct{}
}

func (s *pausedClaudeStore) CompareAndSwapValue(ctx context.Context, category, key, before, after string) (bool, error) {
	ok, err := s.SettingsStore.CompareAndSwapValue(ctx, category, key, before, after)
	if ok && s.saved != nil && strings.Contains(after, `"pending":`) {
		close(s.saved)
		<-s.resume
	}
	return ok, err
}

func TestClaudeCodeAccess_ValidatesMainImmediatelyBeforeFileWrite(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"应用写锁正忙", "正在更新主端口状态"},
		{"端口已改变", "主端口状态已变化"},
		{"鉴权已开启", "主端口已开启访问鉴权"},
		{"监听已关闭", "连接失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newClaudeCodeEntryTestApp(t)
			st := &pausedClaudeStore{SettingsStore: app.startup.Settings}
			app.startup.Settings = st
			startClaudeAccessTestMain(t, app, config.AuthConfig{})
			path := setClaudeAccessTestSettings(t, `{}`)
			app.setup()
			enabled, err := applyClaudeAccessTest(t, app, ClaudeCodeEntryInput{Enabled: true, ListenPort: freeLoopbackPort(t), Mode: "endpoint"})
			if err != nil {
				t.Fatal(err)
			}
			off := ClaudeCodeEntryInput{AccessAction: "disable"}
			preview, err := app.PreviewClaudeCodeAccess(off)
			if err != nil || preview.Blocker != "" {
				t.Fatalf("切换主入口预览失败: %v", err)
			}
			off.PreviewToken = preview.Token
			st.saved, st.resume = make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() { _, err := app.SaveClaudeCodeEntrySettings(off); done <- err }()
			select {
			case <-st.saved:
			case err := <-done:
				t.Fatalf("未写入待完成记录就已返回: %v", err)
			case <-time.After(3 * time.Second):
				close(st.resume)
				t.Fatal("等待接入记录超时")
			}
			if !app.mu.TryLock() {
				close(st.resume)
				t.Fatal("保存期间不应一直持有应用读锁")
			}
			switch tc.name {
			case "端口已改变":
				app.portManager.SetActualPort(app.portManager.GetActualPort() - 1)
			case "鉴权已开启":
				app.config.Auth = config.AuthConfig{Enabled: true, Token: "synthetic-changed"}
			case "监听已关闭":
				_ = app.proxyServer.Close()
			}
			if tc.name != "应用写锁正忙" {
				app.mu.Unlock()
			}
			close(st.resume)
			select {
			case err = <-done:
			case <-time.After(3 * time.Second):
				err = errors.New("保存操作阻塞")
			}
			if tc.name == "应用写锁正忙" {
				app.mu.Unlock()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("写入前应拒绝失效的主入口: %v", err)
			}
			assertClaudeAccessTestAddress(t, path, claudeLocalAddress(enabled.BaseURL))
			if info, err := app.GetClaudeCodeEntryStatus(); err != nil || !info.Running || info.ClientPending {
				t.Fatalf("拒绝切换后应保留专用监听并撤销待完成记录: %v", err)
			}
		})
	}
}
