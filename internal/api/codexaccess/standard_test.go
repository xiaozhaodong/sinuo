package codexaccess

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/clientaccess"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/utils"
)

func setupRealSubscriptionProxyTestApp(t *testing.T, upstreamURL string) (*accessTestApp, int) {
	t.Helper()
	app := newSubscriptionProxyTestApp(t)
	port := freeAppLoopbackPort(t)
	var seq atomic.Int64
	var rt *proxy.CodexSubscriptionProxyRuntime
	handler := proxy.NewCodexSubscriptionProxyHandler(proxy.SubscriptionProxyHandlerOptions{
		Proxy:  proxy.NewHandler(nil, &config.Config{}),
		Logger: app.logger,
		NewRequestID: func(context.Context) (string, error) {
			return "req-" + time.Now().Format("150405.000") + "-" + string(rune('a'+seq.Add(1)%26)), nil
		},
		UpstreamBaseURL: upstreamURL,
		Snapshot: func() *proxy.SubscriptionProxySnapshot {
			if rt == nil {
				return nil
			}
			return rt.Snapshot()
		},
	})
	rt = proxy.NewCodexSubscriptionProxyRuntime(handler, app.logger)
	app.subscriptionProxyMu.Lock()
	app.subscriptionProxyHandler = handler
	app.subscriptionProxyRuntime = rt
	app.subscriptionProxyMu.Unlock()
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Stop(stopCtx)
	})
	return app, port
}

func TestAppStandardSubscriptionAttachForcesSubscriptionModeFromPool(t *testing.T) {
	for _, tc := range []struct {
		name           string
		initialEnabled bool
	}{
		{name: "从运行中 pool 切订阅直通", initialEnabled: true},
		{name: "从已停用 pool 切订阅直通", initialEnabled: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var upstreamHits atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
			}))
			t.Cleanup(upstream.Close)

			app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
			// 初始化为 mode=pool（模拟已有独立入口停留在账号池模式）。
			initCfg := clientaccess.Settings{
				Enabled:       tc.initialEnabled,
				Mode:          service.CodexSubscriptionProxyModePool,
				ListenHost:    "127.0.0.1",
				ListenPort:    port,
				WSCompression: service.CodexSubscriptionProxyCompressionAuto,
			}
			if _, err := (accessEndpoint{app.API}).Change(t.Context(), initCfg, 0, ""); err != nil {
				t.Fatalf("init pool listener failed: %v", err)
			}

			// 标准订阅直通接入（不传 Settings，验证后端自行强制 Mode=subscription 并自动轮换密钥）。
			prev, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
				Action:    "preview",
				Operation: "attach-subscription",
				Standard:  true,
			})
			if err != nil || !prev.AutoRotatedSecret || len(prev.Issues) != 0 {
				t.Fatalf("preview failed: err=%v prev=%+v", err, prev)
			}
			done, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
				Action: "execute",
				Token:  prev.Token,
			})
			if err != nil || done.State != "complete" {
				t.Fatalf("execute failed: err=%v done=%+v", err, done)
			}
			if done.Listener.Mode != service.CodexSubscriptionProxyModeSubscription || done.Listener.State != "running" {
				t.Fatalf("expected mode=subscription and running, got %+v", done.Listener)
			}
			statusInfo, err := app.GetCodexSubscriptionProxyStatus()
			if err != nil || statusInfo.Mode != service.CodexSubscriptionProxyModeSubscription || statusInfo.State != "running" {
				t.Fatalf("expected runtime status mode=subscription running, got err=%v st=%+v", err, statusInfo)
			}

			// 实际发一条请求验证走的是 subscription 上游（而非因无账号池返回 503）。
			req, _ := http.NewRequest(http.MethodPost, done.AccessURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"ping"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer dummy-sub-token")
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 routed to subscription upstream, got err=%v resp=%+v", err, resp)
			}
			_ = resp.Body.Close()
			if upstreamHits.Load() != 1 {
				t.Fatalf("expected 1 subscription upstream hit, got %d", upstreamHits.Load())
			}
		})
	}
}

func TestAppStartManualEntryContract(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)

	app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
	// 预先设置 Linked=false，验证 startManualEntry 不篡改全局联动偏好；放一份现有配置验证不被修改。
	if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "preference", Linked: false}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	initialTOML := "model_provider = \"myrelay\"\n"
	if err := os.WriteFile(cfgPath, []byte(initialTOML), 0o600); err != nil {
		t.Fatal(err)
	}

	checkLiveURL := func(accessURL string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, accessURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"manual"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer dummy-sub-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("manual accessURL request failed: err=%v resp=%+v", err, resp)
		}
		_ = resp.Body.Close()
	}

	// 1) 未初始化状态下调用 startManualEntry
	res1, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
		Action: "startManualEntry",
		Settings: &clientaccess.Settings{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		},
	})
	if err != nil || res1.State != "complete" || res1.AccessURL == "" || res1.Listener.Mode != service.CodexSubscriptionProxyModeSubscription || res1.Listener.State != "running" {
		t.Fatalf("startManualEntry from uninitialized failed: err=%v res=%+v", err, res1)
	}
	if res1.Linked {
		t.Fatalf("startManualEntry must not alter Linked preference")
	}
	checkLiveURL(res1.AccessURL)

	// 2) 停用且模式被改成 pool 后（模拟页面残留旧 URL 时）再次调用 startManualEntry
	stopped, err := (accessEndpoint{app.API}).Change(t.Context(), clientaccess.Settings{
		Enabled:       false,
		Mode:          service.CodexSubscriptionProxyModePool,
		ListenHost:    "127.0.0.1",
		ListenPort:    port,
		WSCompression: service.CodexSubscriptionProxyCompressionAuto,
	}, res1.Listener.Revision, "")
	if err != nil {
		t.Fatal(err)
	}
	res2, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
		Action:   "startManualEntry",
		Revision: &stopped.Revision,
		Settings: &clientaccess.Settings{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		},
	})
	if err != nil || res2.AccessURL == "" || res2.AccessURL == res1.AccessURL || res2.Listener.Mode != service.CodexSubscriptionProxyModeSubscription || res2.Listener.State != "running" {
		t.Fatalf("startManualEntry from stopped pool failed: err=%v res=%+v", err, res2)
	}
	checkLiveURL(res2.AccessURL)

	// 3) 已运行状态下重新签发：旧地址失效，新地址可用，配置文件与联动偏好保持原样。
	res3, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
		Action:   "startManualEntry",
		Revision: &res2.Listener.Revision,
	})
	if err != nil || res3.AccessURL == "" || res3.AccessURL == res2.AccessURL || res3.Listener.State != "running" {
		t.Fatalf("startManualEntry rotate while running failed: err=%v res=%+v", err, res3)
	}
	checkLiveURL(res3.AccessURL)
	oldReq, _ := http.NewRequest(http.MethodPost, res2.AccessURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"stale"}`))
	oldReq.Header.Set("Content-Type", "application/json")
	oldResp, err := http.DefaultClient.Do(oldReq)
	if err != nil || (oldResp.StatusCode != http.StatusUnauthorized && oldResp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected old manual URL to fail with 401/403, got err=%v resp=%+v", err, oldResp)
	}
	_ = oldResp.Body.Close()

	gotTOML, _ := os.ReadFile(cfgPath)
	if string(gotTOML) != initialTOML {
		t.Fatalf("startManualEntry must not modify config.toml, got %q", string(gotTOML))
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("expected 3 upstream hits, got %d", upstreamHits.Load())
	}
}

type stubCountingPoolStore struct {
	store.AccountPoolStore
	countCalls atomic.Int64
	listCalls  atomic.Int64
	countErr   error
	countVal   int
}

func (s *stubCountingPoolStore) CountSchedulableAccountsWithCredential(context.Context, time.Time) (int, error) {
	s.countCalls.Add(1)
	return s.countVal, s.countErr
}

func (s *stubCountingPoolStore) ListSchedulableAccounts(context.Context, time.Time) ([]*store.UpstreamAccountRecord, error) {
	s.listCalls.Add(1)
	return nil, errors.New("ListSchedulableAccounts should not be called when CountSchedulableAccountsWithCredential is implemented")
}

func TestAppClientAccessAccountPoolStatus(t *testing.T) {
	app, _ := setupRealSubscriptionProxyTestApp(t, "http://upstream.invalid/backend-api/codex")
	stub := &stubCountingPoolStore{countVal: 2}
	app.config = &config.Config{AccountPool: config.AccountPoolConfig{Enabled: true}}
	app.accountPoolStore = stub

	// progress 动作不得查询账号池
	if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "progress"}); err != nil {
		t.Fatalf("progress failed: %v", err)
	}
	if stub.countCalls.Load() != 0 || stub.listCalls.Load() != 0 {
		t.Fatalf("progress must not query account pool: countCalls=%d listCalls=%d", stub.countCalls.Load(), stub.listCalls.Load())
	}

	for _, tc := range []struct {
		name       string
		enabled    bool
		store      store.AccountPoolStore
		count      int
		countErr   error
		wantErr    string
		countCalls int64
	}{
		{name: "disabled", store: stub},
		{name: "store-not-ready", enabled: true, wantErr: "Codex 账号池存储未就绪"},
		{name: "empty", enabled: true, store: stub, countCalls: 1},
		{name: "available", enabled: true, store: stub, count: 2, countCalls: 1},
		{name: "query-failed", enabled: true, store: stub, countErr: errors.New("sqlite busy"), wantErr: "sqlite busy", countCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app.config.AccountPool.Enabled, app.accountPoolStore = tc.enabled, tc.store
			stub.countVal, stub.countErr = tc.count, tc.countErr
			stub.countCalls.Store(0)
			st, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "status"})
			if err != nil {
				t.Fatalf("status failed: %v", err)
			}
			if st.PoolEnabled != tc.enabled || st.PoolAvailableCount != tc.count || st.PoolStatusError != tc.wantErr {
				t.Fatalf("unexpected pool status: enabled=%t count=%d error=%q", st.PoolEnabled, st.PoolAvailableCount, st.PoolStatusError)
			}
			if stub.countCalls.Load() != tc.countCalls || stub.listCalls.Load() != 0 {
				t.Fatalf("unexpected pool queries: countCalls=%d listCalls=%d", stub.countCalls.Load(), stub.listCalls.Load())
			}
		})
	}
}

func TestAppClientAccessStandard_PausedURLInvalidatedAfterSecretRotation(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)

	app, subPort := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
	mainLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mainLn.Close() })
	go func() {
		for {
			c, aerr := mainLn.Accept()
			if aerr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	mainPort := mainLn.Addr().(*net.TCPAddr).Port
	app.portManager = utils.NewPortManager(mainPort)
	app.portManager.SetActualPort(mainPort)
	app.proxyServer = &http.Server{}
	app.config = &config.Config{AccountPool: config.AccountPoolConfig{Enabled: true}}
	app.accountPoolStore = &stubCountingPoolStore{countVal: 1}

	do := func(in clientaccess.Input) clientaccess.Result {
		t.Helper()
		res, err := app.CodexClientAccess(t.Context(), in)
		if err != nil {
			t.Fatalf("CodexClientAccess(%s) failed: %v", in.Action, err)
		}
		return res
	}

	// 1) 标准订阅直通首次接入，签发 secret A -> URL A。
	pSub := do(clientaccess.Input{
		Action:    "preview",
		Operation: "attach-subscription",
		Standard:  true,
		Settings: &clientaccess.Settings{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    subPort,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		},
	})
	dSub := do(clientaccess.Input{Action: "execute", Token: pSub.Token})
	urlA := dSub.AccessURL
	if urlA == "" {
		t.Fatal("expected initial subscription AccessURL")
	}

	// 2) 切到主端口：暂停并保存 urlA 至 baseline.PausedURL。
	pMain := do(clientaccess.Input{Action: "preview", Operation: "attach-main", Standard: true})
	if len(pMain.Issues) != 0 {
		t.Fatalf("attach-main preview unexpected issues: %+v", pMain)
	}
	dMain := do(clientaccess.Input{Action: "execute", Token: pMain.Token})
	if dMain.State != "complete" || dMain.CurrentProvider != clientaccess.ManagedProvider {
		t.Fatalf("attach-main failed: %+v", dMain)
	}

	// 3) 停用状态下轮换独立入口密钥为 secret B -> urlB（同端口）。
	rotated, err := app.RotateCodexSubscriptionProxyAccess(dMain.Listener.Revision)
	if err != nil || rotated.AccessURL == "" || rotated.AccessURL == urlA {
		t.Fatalf("rotate failed: err=%v rotated=%+v", err, rotated)
	}
	urlB := rotated.AccessURL

	// 4) 切回订阅入口不带新密钥时，绝不可恢复已失效的 PausedURL (urlA)，必须要求输入新密钥 (NeedsSecret=true)。
	pResumeStale := do(clientaccess.Input{Action: "preview", Operation: "enable"})
	if !pResumeStale.NeedsSecret || len(pResumeStale.Issues) == 0 {
		t.Fatalf("expected revoked PausedURL to be discarded with NeedsSecret=true, got %+v", pResumeStale)
	}
	if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "execute", Token: pResumeStale.Token}); err == nil {
		t.Fatal("execute without valid secret must fail when PausedURL is revoked")
	}

	// 5) 传入新密钥 B 后完成切换：config.toml 写入 urlB（非 urlA），urlA 返回 403，urlB 直达上游返回 200。
	pResumeValid := do(clientaccess.Input{Action: "preview", Operation: "enable", AccessSecret: rotated.AccessSecret})
	if len(pResumeValid.Issues) != 0 || pResumeValid.NeedsSecret {
		t.Fatalf("expected valid secret preview without issues, got %+v", pResumeValid)
	}
	dResume := do(clientaccess.Input{Action: "execute", Token: pResumeValid.Token})
	if dResume.State != "complete" || dResume.CurrentProvider != "openai" {
		t.Fatalf("resume execute failed: %+v", dResume)
	}
	rawCfg, err := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawCfg), urlB) || strings.Contains(string(rawCfg), urlA) {
		t.Fatalf("config.toml must contain urlB %q and NEVER revoked urlA %q, got:\n%s", urlB, urlA, string(rawCfg))
	}

	reqA, _ := http.NewRequest(http.MethodPost, urlA+"/responses", strings.NewReader(`{"model":"gpt-5","input":"stale"}`))
	reqA.Header.Set("Content-Type", "application/json")
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil || respA.StatusCode != http.StatusForbidden {
		t.Fatalf("expected revoked urlA to return 403, got err=%v resp=%+v", err, respA)
	}
	_ = respA.Body.Close()

	reqB, _ := http.NewRequest(http.MethodPost, urlB+"/responses", strings.NewReader(`{"model":"gpt-5","input":"fresh"}`))
	reqB.Header.Set("Content-Type", "application/json")
	reqB.Header.Set("Authorization", "Bearer dummy-sub-token")
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil || respB.StatusCode != http.StatusOK {
		t.Fatalf("expected fresh urlB to return 200, got err=%v resp=%+v", err, respB)
	}
	_ = respB.Body.Close()
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected 1 upstream hit via urlB, got %d", upstreamHits.Load())
	}
}
