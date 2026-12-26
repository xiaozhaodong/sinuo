package desktop

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/api/claudeentry"
	"sinuo/internal/endpoint"
	"sinuo/internal/events"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func isolateListenerHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_DATA_HOME"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"CODEX_HOME", "CODEX_SQLITE_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, t.TempDir())
	}
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"} {
		t.Setenv(key, "")
	}

	return home
}

// 仅装配桌面代理所需的真实组件，避免启动窗口、全局迁移、客户端接入或自动更新。
func startListenerRuntime(t *testing.T, upstream string, conflict bool) (*Runtime, string) {
	t.Helper()
	home := isolateListenerHome(t)
	app := New(Options{})
	app.ctx, app.stopBackground = context.WithCancel(t.Context())
	ctx := app.ctx
	t.Cleanup(func() {
		app.stopBackground()
		done := make(chan error, 1)
		go func() { done <- app.ServiceShutdown() }()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("重复关停未返回")
		}
	})
	defer close(app.startupDone)
	app.mu.Lock()
	defer app.mu.Unlock()

	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: filepath.Join(home, "test.db")})
	require.NoError(t, err)
	app.coreDatabase = core
	require.NoError(t, core.InitSchema())
	app.settingsStore = store.NewSQLiteSettingsStore(core.DB())
	app.settingsService = service.NewSettingsService(app.settingsStore)
	require.NoError(t, app.settingsService.InitDefaults(ctx))

	// 同时保留三个随机端口，防止系统把刚释放的同一端口分给不同入口。
	reserve := func() (int, func()) {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		release := sync.OnceFunc(func() { require.NoError(t, l.Close()) })
		t.Cleanup(release)
		return l.Addr().(*net.TCPAddr).Port, release
	}
	mainPort, releaseMain := reserve()
	codexPort, releaseCodex := reserve()
	claudePort, releaseClaude := reserve()
	if conflict {
		codexPort, claudePort = mainPort, mainPort
	}
	saved, err := service.NewCodexSubscriptionProxySettingsService(app.settingsStore).Save(ctx, service.CodexSubscriptionProxyConfigInput{
		Enabled: true, ListenHost: "127.0.0.1", ListenPort: codexPort,
		Mode: service.CodexSubscriptionProxyModePool, WSCompression: service.CodexSubscriptionProxyCompressionAuto,
	}, 0)
	require.NoError(t, err)
	_, err = service.NewClaudeCodeEntrySettingsService(app.settingsStore).Save(ctx, service.ClaudeCodeEntryInput{
		Enabled: true, ListenPort: claudePort, Mode: endpoint.ClaudeCodeEntryModeEndpoint,
	})
	require.NoError(t, err)

	cfg := &config.Config{
		Server:        config.ServerConfig{Host: "127.0.0.1", Port: mainPort},
		Failover:      config.FailoverConfig{Enabled: true},
		GlobalTimeout: 10 * time.Second,
	}
	if upstream != "" {
		cfg.Endpoints = []config.EndpointConfig{{Name: "loopback", URL: upstream, Timeout: 10 * time.Second}}
	}
	app.config.Store(cfg)
	app.endpointManager = endpoint.NewManager(cfg)
	app.setupProxyHandler()
	releaseMain()
	app.startProxyServer()
	require.NotNil(t, app.proxyServer)
	releaseCodex()
	app.setupCodexSubscriptionProxy(ctx)
	releaseClaude()
	app.ClaudeEntry().Setup(ctx, claudeentry.Startup{
		Settings: app.settingsStore, Proxy: app.proxyHandler, Logging: app.loggingMiddleware, Logger: app.logger.Load(),
	})
	app.isRunning = true
	return app, service.BuildCodexSubscriptionProxyAccessURL(saved.Config, saved.AccessSecret)
}

func checkListenerResponse(t *testing.T, client *http.Client, url string, status int, marker string) {
	t.Helper()
	resp, err := client.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, status, resp.StatusCode)
	require.Contains(t, string(body), marker)
}

func requireListenerClosed(t *testing.T, address string) {
	t.Helper()
	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp4", address, 200*time.Millisecond)
		if err != nil {
			netErr, ok := err.(net.Error)
			return ok && !netErr.Timeout()
		}
		_ = conn.Close()
		return false
	}, 3*time.Second, 10*time.Millisecond, "端口仍可接收新连接 %s", address)
}

func postListenerRequest(client *http.Client, target string, body io.Reader, want int) <-chan error {
	done := make(chan error, 1)
	go func() {
		resp, err := client.Post(target, "application/json", body)
		if err == nil {
			defer resp.Body.Close()
			_, err = io.Copy(io.Discard, resp.Body)
			if err == nil && resp.StatusCode != want {
				err = fmt.Errorf("代理返回 %s，期望 %d", resp.Status, want)
			}
		} else if u, ok := err.(*url.Error); ok {
			// 访问地址包含测试生成的临时本地密钥，只返回底层错误。
			err = u.Err
		}
		done <- err
	}()
	return done
}

func finishListenerRequest(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("在途请求未完成")
	}
}

// 池模式下提交未结束的 JSON 正文，等入口确认接收后再关闭正文。
// 解析会在本地返回 400，既能观察真实的在途请求，又不会进入任何外部账号链路。
func holdCodexRequest(t *testing.T, app *Runtime, client *http.Client, localURL string) func() {
	t.Helper()
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	done := postListenerRequest(client, localURL+"/responses", io.MultiReader(strings.NewReader("{"), reader), http.StatusBadRequest)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		status, err := app.CodexAccess().GetCodexSubscriptionProxyStatus()
		require.NoError(c, err)
		require.Equal(c, int64(1), status.ActiveRequests)
	}, 3*time.Second, 10*time.Millisecond)
	return func() {
		require.NoError(t, writer.Close())
		finishListenerRequest(t, done)
	}
}

// 模拟上游接收请求后等待放行，用于精确观察每个入口停止接收与排空的先后关系。
func holdListenerRequest(t *testing.T, client *http.Client, address string, entered <-chan chan struct{}) func() {
	t.Helper()
	done := postListenerRequest(client, "http://"+address+"/v1/messages", strings.NewReader(`{"model":"claude-test","messages":[]}`), http.StatusOK)
	select {
	case unblock := <-entered:
		release := sync.OnceFunc(func() { close(unblock) })
		t.Cleanup(release)
		return func() {
			release()
			finishListenerRequest(t, done)
		}
	case err := <-done:
		t.Fatalf("请求到达模拟上游前已结束: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("请求没有到达模拟上游")
	}
	return nil
}

func TestDesktopListeners_ServiceShutdownDrainsInOrder(t *testing.T) {
	for _, updating := range []bool{false, true} {
		t.Run(fmt.Sprintf("updating=%t", updating), func(t *testing.T) {
			checkListenerDrainOrder(t, updating)
		})
	}
}

func checkListenerDrainOrder(t *testing.T, updating bool) {
	t.Helper()
	entered := make(chan chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		release := make(chan struct{})
		select {
		case entered <- release:
		case <-r.Context().Done():
			return
		}
		select {
		case <-release:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"type":"message","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)
	app, localURL := startListenerRuntime(t, upstream.URL, false)
	main := fmt.Sprintf("127.0.0.1:%d", app.portManager.GetActualPort())
	codex, err := app.CodexAccess().GetCodexSubscriptionProxyStatus()
	require.NoError(t, err)
	require.Equal(t, proxy.SubscriptionProxyStateRunning, codex.State)
	require.Equal(t, service.CodexSubscriptionProxyModePool, codex.Mode)
	claude, err := app.ClaudeEntry().GetClaudeCodeEntryStatus()
	require.NoError(t, err)
	require.True(t, claude.Running)
	dedicated := fmt.Sprintf("127.0.0.1:%d", claude.ListenPort)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	checkListenerResponse(t, client, "http://"+main+"/health", http.StatusOK, "total_endpoints")
	checkListenerResponse(t, client, "http://"+codex.ListenAddr+"/health", http.StatusNotFound, "codex_subscription_path_not_found")
	checkListenerResponse(t, client, "http://"+dedicated+"/v1/messages", http.StatusMethodNotAllowed, "invalid_request_error")
	finishClaude := holdListenerRequest(t, client, dedicated, entered)
	finishMain := holdListenerRequest(t, client, main, entered)
	finishCodex := holdCodexRequest(t, app, client, localURL)

	// Wails 会先取消服务上下文，关停过程须独立等待在途请求。
	app.updateRestarting.Store(updating)
	app.stopBackground()
	const callers = 4
	done := make(chan error, callers)
	for range callers {
		go func() { done <- app.ServiceShutdown() }()
	}
	requireListenerClosed(t, codex.ListenAddr)
	checkListenerResponse(t, client, "http://"+dedicated+"/v1/messages", http.StatusMethodNotAllowed, "invalid_request_error")
	require.Empty(t, done, "Codex 入口仍有请求，不应提前返回")
	finishCodex()
	requireListenerClosed(t, dedicated)
	checkListenerResponse(t, client, "http://"+main+"/health", http.StatusOK, "total_endpoints")
	require.NoError(t, app.coreDatabase.Ping(t.Context()))
	require.Empty(t, done, "专用入口仍有请求，不应提前返回")
	finishClaude()
	requireListenerClosed(t, main)
	require.NoError(t, app.coreDatabase.Ping(t.Context()))
	require.Empty(t, done, "主入口仍有请求，不应提前返回")
	finishMain()

	deadline := time.After(5 * time.Second)
	for range callers {
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-deadline:
			t.Fatal("并发关停未返回")
		}
	}
	require.Nil(t, app.coreDatabase.DB())
	require.False(t, app.requestActivity().AcceptAuxiliary())
	for _, addr := range []string{main, codex.ListenAddr, dedicated} {
		requireListenerClosed(t, addr)
	}
}

func TestDesktopListeners_OccupiedDedicatedPortsLeaveMainRunning(t *testing.T) {
	app, _ := startListenerRuntime(t, "", true)
	codex, err := app.CodexAccess().GetCodexSubscriptionProxyStatus()
	require.NoError(t, err)
	require.Equal(t, proxy.SubscriptionProxyStateFailed, codex.State)
	require.NotEmpty(t, codex.LastError)
	claude, err := app.ClaudeEntry().GetClaudeCodeEntryStatus()
	require.NoError(t, err)
	require.True(t, claude.Enabled)
	require.False(t, claude.Running)
	require.NotEmpty(t, claude.Error)
	main := fmt.Sprintf("127.0.0.1:%d", app.portManager.GetActualPort())
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}
	checkListenerResponse(t, client, "http://"+main+"/health", http.StatusOK, "total_endpoints")
}

// 在真实的 HTTP handler 内暂停一个同步回调。客户端连接即使被强制关闭，
// 应用仍需等回调返回和 handler 结算后，才能关闭共用的数据库。
type listenerSettlementBarrier struct {
	events.EventBus
	entered chan chan struct{}
	settled chan error
	core    *tracking.CoreDatabase
	stop    <-chan struct{}
}

func (b *listenerSettlementBarrier) Publish(event events.Event) {
	if event.Type != events.EventRequestStarted {
		return
	}
	release := make(chan struct{})
	b.entered <- release
	select {
	case <-release:
		b.settled <- b.core.Ping(context.Background())
	case <-b.stop:
	}
}

func TestDesktopListeners_ForcedShutdownWaitsForSettlement(t *testing.T) {
	app, localURL := startListenerRuntime(t, "", false)
	barrier := &listenerSettlementBarrier{
		entered: make(chan chan struct{}, 3), settled: make(chan error, 3),
		core: app.coreDatabase, stop: t.Context().Done(),
	}
	app.proxyHandler.SetEventBus(barrier)
	codex, err := app.CodexAccess().GetCodexSubscriptionProxyStatus()
	require.NoError(t, err)
	require.Equal(t, proxy.SubscriptionProxyStateRunning, codex.State)
	require.Equal(t, service.CodexSubscriptionProxyModePool, codex.Mode)
	claude, err := app.ClaudeEntry().GetClaudeCodeEntryStatus()
	require.NoError(t, err)
	require.True(t, claude.Running)
	dedicated := fmt.Sprintf("127.0.0.1:%d", claude.ListenPort)
	main := fmt.Sprintf("127.0.0.1:%d", app.portManager.GetActualPort())
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	start := func(target string) func() {
		done := postListenerRequest(client, target, strings.NewReader("{"), http.StatusBadRequest)
		select {
		case unblock := <-barrier.entered:
			release := sync.OnceFunc(func() { close(unblock) })
			t.Cleanup(release)
			return release
		case err := <-done:
			t.Fatalf("请求尚未进入处理阶段: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("请求未进入处理阶段")
		}
		return nil
	}
	finishCodex := start(localURL + "/responses")
	finishClaude := start("http://" + dedicated + "/v1/messages")
	finishMain := start("http://" + main + "/v1/messages")
	app.stopBackground()
	app.updateRestarting.Store(true)
	app.closing.Store(true)
	activity := app.requestActivity()
	require.Equal(t, 3, activity.Count())

	// 复用更新退出的实际外层等待逻辑，只将测试总时限缩短。
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	outer := make(chan error, 1)
	cleaned := make(chan struct{})
	go func() {
		outer <- runAppShutdown(ctx, app.startupDone, func(ctx context.Context) {
			defer close(cleaned)
			app.shutdown(ctx)
		})
	}()
	select {
	case err := <-outer:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(3 * time.Second):
		t.Fatal("更新退出未在截止后释放外层等待")
	}
	for _, addr := range []string{codex.ListenAddr, dedicated, main} {
		requireListenerClosed(t, addr)
	}

	// 主请求先返回，两个专用入口都还在处理。每次只放行一个，最后才可清理共享资源。
	for i, release := range []func(){finishMain, finishClaude, finishCodex} {
		want := 3 - i
		require.Eventually(t, func() bool { return activity.Count() == want }, 3*time.Second, 10*time.Millisecond)
		select {
		case <-cleaned:
			t.Fatalf("仍有 %d 个在途请求，应用已提前清理", want)
		default:
		}
		require.NoError(t, app.coreDatabase.Ping(t.Context()))
		release()
		select {
		case err := <-barrier.settled:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("请求回调没有完成结算")
		}
	}
	select {
	case <-cleaned:
		require.Zero(t, activity.Count())
		require.False(t, activity.AcceptAuxiliary())
		require.Nil(t, app.coreDatabase.DB())
	case <-time.After(3 * time.Second):
		t.Fatal("请求全部完成后仍未清理")
	}
}

// 两个入口都应在强制关停时打断上游读，即使流式请求正在等待 4xx 的错误正文。
func TestDesktopListeners_ForcedShutdownCancelsStalledErrorBodies(t *testing.T) {
	headers := make(chan struct{}, 2)
	aborted := make(chan struct{}, 2)
	unblock := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.(http.Flusher).Flush()
		headers <- struct{}{}
		select {
		case <-r.Context().Done():
			aborted <- struct{}{}
		case <-unblock:
		}
	}))
	defer upstream.Close()
	defer close(unblock)
	app, _ := startListenerRuntime(t, upstream.URL, false)
	dedicated, err := app.ClaudeEntry().GetClaudeCodeEntryStatus()
	require.NoError(t, err)
	require.True(t, dedicated.Running)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 15 * time.Second}
	for _, port := range []int{dedicated.ListenPort, app.portManager.GetActualPort()} {
		body := strings.NewReader(`{"model":"claude-test","stream":true,"messages":[]}`)
		done := postListenerRequest(client, fmt.Sprintf("http://127.0.0.1:%d/v1/messages", port), body, http.StatusBadRequest)
		select {
		case <-headers:
		case err := <-done:
			t.Fatalf("上游响应头到达前请求已结束: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("上游未收到请求")
		}
	}
	activity := app.requestActivity()
	require.Equal(t, 2, activity.Count())
	app.stopBackground()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟优雅退出期限耗尽。
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		app.shutdown(ctx)
	}()
	for range 2 {
		select {
		case <-aborted:
		case <-time.After(3 * time.Second):
			t.Fatal("强制退出未取消仍在等待正文的上游请求")
		}
	}
	select {
	case <-stopped:
		require.Zero(t, activity.Count())
		require.Nil(t, app.coreDatabase.DB())
	case <-time.After(3 * time.Second):
		t.Fatal("上游已断开，仍未完成结算和关闭")
	}
}

// 桌面端会从首选端口向后探测十次。全部占用时应保留应用运行标志，
// 实际监听状态必须为 false，不能把占用这些端口的其他服务当成主代理。
func TestDesktopListeners_OccupiedMainPortRange(t *testing.T) {
	isolateListenerHome(t)
	app, coordinator := newReadyMigrationTestApp(t, false)
	app.ctx, app.stopBackground = context.WithCancel(t.Context())
	require.NoError(t, app.prepareMigratedRuntime(app.ctx, coordinator))
	cfg := *app.config.Load()
	cfg.UsageTracking.Enabled = false
	cfg.Server.Host = "127.0.0.1"
	port := occupyMainPortRange(t)
	cfg.Server.Port = port
	app.config.Store(&cfg)
	settings := service.NewSettingsService(store.NewSQLiteSettingsStore(app.coreDB()))
	require.NoError(t, settings.InitDefaults(app.ctx))
	require.NoError(t, settings.Set(app.ctx, service.CategoryServer, "preferred_port", strconv.Itoa(port)))
	app.mu.Lock()
	app.startOperationalComponentsLocked(app.ctx)
	app.mu.Unlock()
	close(app.startupDone)
	t.Cleanup(func() { require.NoError(t, app.ServiceShutdown()) })
	require.Equal(t, port, app.portManager.GetPreferredPort())
	require.Nil(t, app.proxyServer)
	require.True(t, app.IsProxyRunning())
	require.False(t, app.GetSystemStatus().ProxyRunning)
}

func occupyMainPortRange(t *testing.T) int {
	t.Helper()
	for range 10 {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		require.NoError(t, err)
		start := listener.Addr().(*net.TCPAddr).Port
		held := []net.Listener{listener}
		for i := 1; i < 10; i++ {
			next, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", start+i))
			if err != nil {
				break
			}
			held = append(held, next)
		}
		release := func() {
			for _, l := range held {
				_ = l.Close()
			}
		}
		if len(held) == 10 {
			t.Cleanup(release)
			return start
		}
		release()
	}
	t.Fatal("无法为主代理测试保留连续的十个本地端口")
	return 0
}
