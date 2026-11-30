package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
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
	"sinuo/internal/codexhistory"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/utils"
)

func setupRealSubscriptionProxyTestApp(t *testing.T, upstreamURL string) (*App, int) {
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

func TestAppStandardAccessFreshEnrollRestoreAndUndoRestoreRoundTrip(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)

	app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
	do := func(in clientaccess.Input) clientaccess.Result {
		t.Helper()
		res, err := app.CodexClientAccess(t.Context(), in)
		if err != nil {
			t.Fatalf("CodexClientAccess(%s) failed: %v", in.Action, err)
		}
		return res
	}

	preview := do(clientaccess.Input{
		Action:    "preview",
		Operation: "attach-subscription",
		Standard:  true,
		Settings: &clientaccess.Settings{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		},
	})
	if preview.ConfigExists || len(preview.Issues) != 0 {
		t.Fatalf("expected clean blank preview, got %+v", preview)
	}
	done := do(clientaccess.Input{Action: "execute", Token: preview.Token})
	if done.State != "complete" || !done.Managed || done.AccessURL == "" {
		t.Fatalf("expected complete execute with AccessURL, got %+v", done)
	}
	firstURL := done.AccessURL
	cfgPath := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
	if raw, err := os.ReadFile(cfgPath); err != nil || !strings.Contains(string(raw), firstURL) {
		t.Fatalf("config.toml missing firstURL: err=%v raw=%q", err, string(raw))
	}

	// 验证首次 URL 可达上游
	req1, _ := http.NewRequest(http.MethodPost, firstURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"hi"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer dummy-sub-token")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 via firstURL, got err=%v resp=%+v", err, resp1)
	}
	_ = resp1.Body.Close()

	// 还原：应删除设置行、停机并删除新建的 config.toml
	_ = do(clientaccess.Input{Action: "previewRestore", Token: done.BatchID})
	rolled := do(clientaccess.Input{Action: "restoreCompleted", Token: done.BatchID})
	if rolled.State != "rolledBack" || rolled.Listener.Initialized || rolled.Listener.State != "stopped" {
		t.Fatalf("expected rolledBack uninitialized stopped listener, got %+v", rolled)
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected newly created config.toml removed on restore, got %v", err)
	}

	// 撤回还原：走真实 CodexSubscriptionProxySettingsService 重建设置行并恢复最初签发的同一个 URL
	undone := do(clientaccess.Input{Action: "undoRestore", Token: done.BatchID})
	if !undone.Managed || !undone.Listener.Initialized || undone.Listener.State != "running" {
		t.Fatalf("expected managed running listener after undoRestore, got %+v", undone)
	}
	if raw, err := os.ReadFile(cfgPath); err != nil || !strings.Contains(string(raw), firstURL) {
		t.Fatalf("config.toml after undoRestore must contain same firstURL: err=%v raw=%q", err, string(raw))
	}

	// 核心断言：撤回后最初签发的同一个 URL 必须依然可用并打到订阅上游
	req2, _ := http.NewRequest(http.MethodPost, firstURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"hi again"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer dummy-sub-token")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 via firstURL after undoRestore, got err=%v resp=%+v", err, resp2)
	}
	_ = resp2.Body.Close()
	if upstreamHits.Load() != 2 {
		t.Fatalf("expected 2 upstream hits across enroll and undoRestore, got %d", upstreamHits.Load())
	}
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
			if _, err := (accessEndpoint{app}).Change(t.Context(), initCfg, 0, ""); err != nil {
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
	stopped, err := (accessEndpoint{app}).Change(t.Context(), clientaccess.Settings{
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

func TestAppRound4P0_RealServiceCallersProtectRecreatedC1(t *testing.T) {
	var upstreamHits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)

	postCheck := func(t *testing.T, rawURL string, wantStatus int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, rawURL+"/responses", strings.NewReader(`{"model":"gpt-5","input":"check"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer dummy-sub-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s failed: %v", rawURL, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("POST %s status=%d want=%d", rawURL, resp.StatusCode, wantStatus)
		}
	}

	// (1) 标准接入预览针对 B@1，执行前被另一服务实例删建同设置/同状态的 C@1：
	// 执行必须被拒绝，C@1 保持 200 可用，B 保持失效且 config.toml 未被覆盖。
	t.Run("forward-standard-preview-rejects-recreated-C1", func(t *testing.T) {
		app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
		svcPeer := service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
		baseInput := service.CodexSubscriptionProxyConfigInput{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		}
		initB, err := svcPeer.Save(t.Context(), baseInput, 0)
		if err != nil || initB.Config.Revision != 1 {
			t.Fatalf("init B@1 failed: err=%v cfg=%+v", err, initB.Config)
		}
		if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initB.Config); err != nil {
			t.Fatal(err)
		}
		urlB := service.BuildCodexSubscriptionProxyAccessURL(initB.Config, initB.AccessSecret)

		prev, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
			Action:    "preview",
			Operation: "attach-subscription",
			Standard:  true,
		})
		if err != nil || len(prev.Issues) != 0 || !prev.AutoRotatedSecret {
			t.Fatalf("expected clean standard auto-rotate preview against B@1, err=%v prev=%+v", err, prev)
		}

		// 另一写者删除 B@1 并以完全相同的配置与运行态重建 C@1。
		if err := svcPeer.UndoInitialization(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		initC, err := svcPeer.Save(t.Context(), baseInput, 0)
		if err != nil || initC.Config.Revision != 1 {
			t.Fatalf("init C@1 failed: err=%v cfg=%+v", err, initC.Config)
		}
		if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initC.Config); err != nil {
			t.Fatal(err)
		}
		urlC := service.BuildCodexSubscriptionProxyAccessURL(initC.Config, initC.AccessSecret)

		if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "execute", Token: prev.Token}); err == nil {
			t.Fatal("expected execute to reject recreated C@1 instead of overwriting it")
		}
		if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("config.toml must remain absent after rejection, got %v", err)
		}
		postCheck(t, urlC, http.StatusOK)
		postCheck(t, urlB, http.StatusForbidden)
	})

	// (2) 旧版首次初始化批次（缺少 ExpectedAccessHash）在现场已变成同设置 C@1 时，
	// previewRestore 与 restoreCompleted 均必须在动文件和历史前拒绝删除 C@1。
	t.Run("legacy-first-init-restore-rejects-recreated-C1", func(t *testing.T) {
		app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
		prev, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
			Action:    "preview",
			Operation: "attach-subscription",
			Standard:  true,
			Settings: &clientaccess.Settings{
				Enabled:       true,
				Mode:          service.CodexSubscriptionProxyModeSubscription,
				ListenHost:    "127.0.0.1",
				ListenPort:    port,
				WSCompression: service.CodexSubscriptionProxyCompressionAuto,
			},
		})
		if err != nil || len(prev.Issues) != 0 {
			t.Fatalf("preview failed: err=%v prev=%+v", err, prev)
		}
		done, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "execute", Token: prev.Token})
		if err != nil || done.State != "complete" {
			t.Fatalf("execute failed: err=%v done=%+v", err, done)
		}
		urlB := done.AccessURL
		cfgPath := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
		beforeRaw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		// 模拟旧版 state.json 中的 LastSwitch 缺失 ExpectedAccessHash，且现场设置被重建为同设置 C@1。
		svcPeer := service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
		if err := svcPeer.UndoInitialization(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		initC, err := svcPeer.Save(t.Context(), service.CodexSubscriptionProxyConfigInput{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initC.Config); err != nil {
			t.Fatal(err)
		}
		urlC := service.BuildCodexSubscriptionProxyAccessURL(initC.Config, initC.AccessSecret)

		statePath := filepath.Join(codexhistory.PrivateRecordDir("client-access"), "access.json")
		rawState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		// 移除持久化状态中的 ExpectedAccessHash 字段以模拟旧版本批次。
		idx := strings.Index(string(rawState), `"ExpectedAccessHash":"`)
		if idx < 0 {
			t.Fatalf("access.json missing ExpectedAccessHash: %s", string(rawState))
		}
		end := strings.Index(string(rawState)[idx+len(`"ExpectedAccessHash":"`):], `"`)
		if end < 0 {
			t.Fatalf("malformed ExpectedAccessHash in access.json")
		}
		oldField := string(rawState)[idx : idx+len(`"ExpectedAccessHash":"`)+end+1]
		cleaned := strings.Replace(string(rawState), oldField, `"ExpectedAccessHash":""`, 1)
		if err := os.WriteFile(statePath, []byte(cleaned), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "previewRestore", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "旧快照缺少本批密钥摘要") {
			t.Fatalf("expected previewRestore to reject legacy missing-hash batch, got %v", err)
		}
		if _, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "restoreCompleted", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "旧快照缺少本批密钥摘要") {
			t.Fatalf("expected restoreCompleted to reject legacy missing-hash batch, got %v", err)
		}
		afterRaw, err := os.ReadFile(cfgPath)
		if err != nil || string(afterRaw) != string(beforeRaw) {
			t.Fatalf("config.toml must remain untouched on rejected legacy restore")
		}
		postCheck(t, urlC, http.StatusOK)
		postCheck(t, urlB, http.StatusForbidden)
	})

	// (3) P0-1: 旧版未完成 Active 事务（缺失 ExpectedAccessHash / OriginalAccessHash）重启后点恢复，
	// 面对另一服务实例重建的同设置 C@1，必须拒绝删库并保留 C@1、config.toml 与历史现场。
	t.Run("legacy-active-transaction-restore-rejects-recreated-C1", func(t *testing.T) {
		app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
		// 使用真实会话库和日志，验证收尾会解除历史批次的联动标记。
		home := os.Getenv("CODEX_HOME")
		db, err := sql.Open("sqlite", filepath.Join(os.Getenv("CODEX_SQLITE_HOME"), "state_5.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Exec(`CREATE TABLE threads (
			id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL,
			rollout_path TEXT NOT NULL, archived INTEGER NOT NULL
		)`); err != nil {
			t.Fatal(err)
		}
		sessions := filepath.Join(home, "sessions")
		if err := os.MkdirAll(sessions, 0o700); err != nil {
			t.Fatal(err)
		}
		rollout := filepath.Join(sessions, "legacy-keep-thread.jsonl")
		if err := os.WriteFile(rollout, []byte(`{"type":"session_meta","payload":{"id":"legacy-keep-thread","model_provider":"openai","history_mode":"paginated"}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO threads VALUES (?, ?, ?, ?, 0)`, "legacy-keep-thread", "openai", "/proj", rollout); err != nil {
			t.Fatal(err)
		}
		prev, err := app.CodexClientAccess(t.Context(), clientaccess.Input{
			Action:    "preview",
			Operation: "attach-subscription",
			Standard:  true,
			Settings: &clientaccess.Settings{
				Enabled:       true,
				Mode:          service.CodexSubscriptionProxyModeSubscription,
				ListenHost:    "127.0.0.1",
				ListenPort:    port,
				WSCompression: service.CodexSubscriptionProxyCompressionAuto,
			},
		})
		if err != nil || len(prev.Issues) != 0 {
			t.Fatalf("preview failed: err=%v prev=%+v", err, prev)
		}
		done, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "execute", Token: prev.Token})
		if err != nil || done.State != "complete" {
			t.Fatalf("execute failed: err=%v done=%+v", err, done)
		}
		urlB := done.AccessURL
		cfgPath := filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
		beforeCfg, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}

		// 另一服务实例删除 B@1 并以完全相同的设置重建 C@1。
		svcPeer := service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
		if err := svcPeer.UndoInitialization(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		initC, err := svcPeer.Save(t.Context(), service.CodexSubscriptionProxyConfigInput{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initC.Config); err != nil {
			t.Fatal(err)
		}
		urlC := service.BuildCodexSubscriptionProxyAccessURL(initC.Config, initC.AccessSecret)

		// 把 access.json 中的 LastSwitch 改写成“旧版未完成 Active 事务”（缺失 ExpectedAccessHash 和 OriginalAccessHash），
		// 并模拟进程重启（关闭原 manager 并用新 manager 实例读取磁盘状态）。
		accessDir := codexhistory.PrivateRecordDir("client-access")
		statePath := filepath.Join(accessDir, "access.json")
		rawState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(rawState, &doc); err != nil {
			t.Fatal(err)
		}
		lastSwitch, ok := doc["LastSwitch"].(map[string]any)
		if !ok || lastSwitch == nil {
			t.Fatalf("expected LastSwitch in access.json, got %s", string(rawState))
		}
		lastSwitch["state"] = "interrupted"
		delete(lastSwitch, "ExpectedAccessHash")
		delete(lastSwitch, "OriginalAccessHash")
		doc["Active"] = lastSwitch
		delete(doc, "LastSwitch")
		updatedState, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(statePath, updatedState, 0o600); err != nil {
			t.Fatal(err)
		}

		historyDir := codexhistory.PrivateRecordDir("codex-history")
		progressPath := filepath.Join(historyDir, done.BatchID, "progress.json")
		progress, err := os.ReadFile(progressPath)
		if err != nil {
			t.Fatal(err)
		}
		openProgress := strings.Replace(string(progress), `"linkedFinalized":true`, `"linkedFinalized":false`, 1)
		if openProgress == string(progress) {
			t.Fatal("expected an existing finalized history batch")
		}
		if err := os.WriteFile(progressPath, []byte(openProgress), 0o600); err != nil {
			t.Fatal(err)
		}

		// 新建 Manager 模拟升级重启后点击恢复（Action: "restore"）。
		restarted := clientaccess.NewManager(t.Context(), accessDir, accessEndpoint{app}, app.historyManager(), nil)
		t.Cleanup(restarted.Close)
		if _, err := restarted.Do(t.Context(), clientaccess.Input{Action: "restore", Token: done.BatchID}); err == nil || !strings.Contains(err.Error(), "入口版本或设置已被他人更改，保留当前监听并等待核对") {
			t.Fatalf("expected listener ownership verification to reject legacy Active restore, got %v", err)
		}
		afterCfg, err := os.ReadFile(cfgPath)
		if err != nil || string(afterCfg) != string(beforeCfg) {
			t.Fatalf("config.toml must remain untouched on rejected legacy Active restore")
		}
		postCheck(t, urlC, http.StatusOK)
		postCheck(t, urlB, http.StatusForbidden)
		const userModel = "model = \"keep-user-model\"\n"
		userConfig := append(afterCfg, userModel...)
		if err := os.WriteFile(cfgPath, userConfig, 0o600); err != nil {
			t.Fatal(err)
		}
		status, err := restarted.Do(t.Context(), clientaccess.Input{Action: "status"})
		if err != nil || status.Pending == nil || !status.Pending.CanKeepCurrent {
			t.Fatalf("legacy recovery must be shown, err=%v", err)
		}
		historyBatch := filepath.Dir(progressPath)
		for _, tc := range []struct {
			name, missing string
			beforeHistory bool
			wantPending   bool
		}{
			{name: "history-not-yet-created", missing: historyBatch, beforeHistory: true},
			{name: "written-history-directory-missing", missing: historyBatch, wantPending: true},
			{name: "history-manifest-missing", missing: filepath.Join(historyBatch, "manifest.json"), wantPending: true},
			{name: "history-progress-missing", missing: progressPath, wantPending: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				held := filepath.Join(t.TempDir(), "held-record")
				if err := os.Rename(tc.missing, held); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Rename(held, tc.missing); err != nil {
						t.Errorf("restore test history record: %v", err)
					}
					if err := os.WriteFile(statePath, updatedState, 0o600); err != nil {
						t.Errorf("reset test access record: %v", err)
					}
					if err := os.WriteFile(cfgPath, userConfig, 0o600); err != nil {
						t.Errorf("reset test config: %v", err)
					}
				})
				if tc.beforeHistory {
					early := maps.Clone(lastSwitch)
					for _, key := range []string{"Verified", "Files", "Next", "Threads", "BackupBytes"} {
						delete(early, key)
					}
					earlyDoc := maps.Clone(doc)
					earlyDoc["Active"] = early
					raw, err := json.Marshal(earlyDoc)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(statePath, raw, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				m := clientaccess.NewManager(t.Context(), accessDir, accessEndpoint{app}, app.historyManager(), nil)
				t.Cleanup(m.Close)
				_, err := m.Do(t.Context(), clientaccess.Input{Action: "keep", Token: done.BatchID})
				if (err != nil) != tc.wantPending {
					t.Errorf("keep error = %v, want blocked = %v", err, tc.wantPending)
				}
				m.Close()
				again := clientaccess.NewManager(t.Context(), accessDir, accessEndpoint{app}, app.historyManager(), nil)
				t.Cleanup(again.Close)
				result, err := again.Do(t.Context(), clientaccess.Input{Action: "status"})
				if err != nil || (result.Pending != nil) != tc.wantPending {
					t.Errorf("restarted pending = %v, want %v, err=%v", result.Pending != nil, tc.wantPending, err)
				}
				raw, err := os.ReadFile(cfgPath)
				if err != nil || string(raw) != string(userConfig) {
					t.Errorf("keep must retain the existing config in this history case, err=%v", err)
				}
				postCheck(t, urlC, http.StatusOK)
				postCheck(t, urlB, http.StatusForbidden)
			})
		}
		kept, err := restarted.Do(t.Context(), clientaccess.Input{Action: "keep", Token: status.Pending.ID})
		if err != nil || kept.Pending != nil {
			t.Fatalf("explicit keep must close legacy recovery, err=%v", err)
		}
		raw, err := os.ReadFile(cfgPath)
		if err != nil || !strings.Contains(string(raw), userModel) || strings.Contains(string(raw), urlB) {
			t.Fatalf("keep must preserve the user model and clear only the revoked address, err=%v", err)
		}
		if state, finished, err := app.historyManager().LinkedBatchState(done.BatchID); err != nil || state != "complete" || !finished {
			t.Fatalf("history was not closed: state=%s finished=%v err=%v", state, finished, err)
		}
		if _, err := os.Stat(filepath.Join(accessDir, done.BatchID, "before.json")); err != nil {
			t.Fatalf("keep must preserve the config backup, err=%v", err)
		}
		postCheck(t, urlC, http.StatusOK)
		postCheck(t, urlB, http.StatusForbidden)

		restarted.Close()
		afterRestart := clientaccess.NewManager(t.Context(), accessDir, accessEndpoint{app}, app.historyManager(), nil)
		t.Cleanup(afterRestart.Close)
		next, err := afterRestart.Do(t.Context(), clientaccess.Input{Action: "preview", Operation: "attach-subscription", AccessSecret: initC.AccessSecret})
		if err != nil || next.State != "preview" || len(next.Issues) != 0 {
			t.Fatalf("legacy recovery must unblock preview after restart, err=%v issues=%v", err, next.Issues)
		}
		enrolled, err := afterRestart.Do(t.Context(), clientaccess.Input{Action: "execute", Token: next.Token})
		if err != nil || enrolled.State != "complete" {
			t.Fatalf("new access must complete after restart, state=%s err=%v", enrolled.State, err)
		}
		postCheck(t, urlC, http.StatusOK)
		postCheck(t, urlB, http.StatusForbidden)
	})

	// (4) P0-2: 数据库已是 C@1，但本进程 HTTP 监听仍持有同端口同版本旧快照 B@1：
	// 系统必须识别摘要分歧（返回 inconsistent 阻断误判成功），并立即将监听切至权威 C 使旧 urlB 返回 403、urlC 返回 200。
	t.Run("runtime-vs-db-hash-divergence-detected-and-reconciled", func(t *testing.T) {
		app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
		svcPeer := service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
		baseInput := service.CodexSubscriptionProxyConfigInput{
			Enabled:       true,
			Mode:          service.CodexSubscriptionProxyModeSubscription,
			ListenHost:    "127.0.0.1",
			ListenPort:    port,
			WSCompression: service.CodexSubscriptionProxyCompressionAuto,
		}
		initB, err := svcPeer.Save(t.Context(), baseInput, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initB.Config); err != nil {
			t.Fatal(err)
		}
		urlB := service.BuildCodexSubscriptionProxyAccessURL(initB.Config, initB.AccessSecret)
		postCheck(t, urlB, http.StatusOK)

		// 第二个服务实例在共享库删建同版本 C@1，刻意不更新 app 的内存运行态快照（模拟另一进程写入，本进程仍持旧快照 B@1）。
		if err := svcPeer.UndoInitialization(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		initC, err := svcPeer.Save(t.Context(), baseInput, 0)
		if err != nil {
			t.Fatal(err)
		}
		urlC := service.BuildCodexSubscriptionProxyAccessURL(initC.Config, initC.AccessSecret)

		// 在核对前，旧运行态确实仍接受 B、拒绝 C。
		postCheck(t, urlB, http.StatusOK)
		postCheck(t, urlC, http.StatusForbidden)

		// 触发后端接入状态核对：必须识别 DB(C@1) 与监听(B@1) 分歧并报告 inconsistent，同时将监听同步至权威 C。
		st, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "status"})
		if err != nil {
			t.Fatalf("status failed: %v", err)
		}
		if st.Listener.State != "inconsistent" {
			t.Fatalf("expected Listener.State=inconsistent on DB/runtime hash divergence, got %+v", st.Listener)
		}
		// 收尾后旧地址 B 必须立即失效返回 403，权威新地址 C 必须生效返回 200。
		postCheck(t, urlB, http.StatusForbidden)
		postCheck(t, urlC, http.StatusOK)

		// 再次查询状态应恢复一致为 running。
		st2, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "status"})
		if err != nil || st2.Listener.State != "running" {
			t.Fatalf("expected reconciled Listener.State=running, err=%v listener=%+v", err, st2.Listener)
		}
	})
}

func TestSubscriptionProxyStatusWarnsOnlyOnReconciliation(t *testing.T) {
	app, port := setupRealSubscriptionProxyTestApp(t, "http://upstream.invalid/backend-api/codex")
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	settings := app.subscriptionProxySettingsService
	input := service.CodexSubscriptionProxyConfigInput(subscriptionProxyInput(true, port))
	initial, err := settings.Save(t.Context(), input, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initial.Config); err != nil {
		t.Fatal(err)
	}
	readStatus := func() {
		t.Helper()
		if _, err := app.GetCodexSubscriptionProxyStatus(); err != nil {
			t.Fatal(err)
		}
	}
	readStatus()
	if logs.Len() != 0 {
		t.Fatal("consistent status read must not log reconciliation")
	}

	revision := initial.Config.Revision
	for _, action := range []string{"重新应用", "停止"} {
		input.Mode = service.CodexSubscriptionProxyModePool
		input.Enabled = action == "重新应用"
		_, err := settings.Save(t.Context(), input, revision)
		if err != nil {
			t.Fatal(err)
		}
		readStatus()
		readStatus()
		if strings.Count(logs.String(), "\n") != 1 {
			t.Fatalf("expected one reconciliation warning for %s", action)
		}
		if strings.Contains(logs.String(), initial.AccessSecret) || strings.Contains(logs.String(), *initial.Config.LocalAccessHash) {
			t.Fatal("reconciliation warning disclosed a key or hash")
		}
		var entry map[string]any
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal("invalid reconciliation log JSON")
		}
		want := map[string]any{
			"level": "WARN", "msg": "Codex 订阅入口运行态对账", "action": action,
			"runtime_revision": float64(revision), "runtime_listen": initial.Config.ListenAddr(),
			"config_revision": float64(revision + 1), "config_enabled": input.Enabled,
			"config_listen": initial.Config.ListenAddr(), "error": nil,
		}
		for key, value := range want {
			if got, ok := entry[key]; !ok || got != value {
				t.Errorf("missing or incorrect reconciliation log field %q for %s", key, action)
			}
		}
		revision++
		logs.Reset()
	}
}

func TestSubscriptionProxyStatusReconcilesWhileAppMutexHeld(t *testing.T) {
	app, port := setupRealSubscriptionProxyTestApp(t, "http://upstream.invalid/backend-api/codex")
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	settings := app.subscriptionProxySettingsService
	input := service.CodexSubscriptionProxyConfigInput(subscriptionProxyInput(true, port))
	initial, err := settings.Save(t.Context(), input, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initial.Config); err != nil {
		t.Fatal(err)
	}
	input.Mode = service.CodexSubscriptionProxyModePool
	updated, err := settings.Save(t.Context(), input, initial.Config.Revision)
	if err != nil {
		t.Fatal(err)
	}

	type statusResult struct {
		status CodexSubscriptionProxyStatusInfo
		err    error
	}
	done := make(chan statusResult, 1)
	app.mu.Lock()
	defer app.mu.Unlock()
	go func() {
		status, err := app.GetCodexSubscriptionProxyStatus()
		done <- statusResult{status: status, err: err}
	}()
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.status.Mode != updated.Config.Mode || result.status.Revision != updated.Config.Revision {
			t.Fatal("status read did not reconcile to the persisted mode and revision")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("status reconciliation blocked for 2 seconds while app.mu was held")
	}

	var warning struct{ Level, Msg, Action string }
	if err := json.Unmarshal(logs.Bytes(), &warning); err != nil {
		t.Fatalf("could not read reconciliation warning: %v", err)
	}
	if warning.Level != "WARN" || warning.Msg != "Codex 订阅入口运行态对账" || warning.Action != "重新应用" {
		t.Fatal("expected a warning for reapplying the persisted configuration")
	}
}

func TestSetupCodexSubscriptionProxyReturnsWithStartupLockHeld(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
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
		// 测试夹具只关闭独立的 SQLite，不会等待仍持有 App 锁的 goroutine。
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

// pausedSubscriptionSettingRead 在 SQLite 返回快照后、状态查询处理快照前暂停一次。
type pausedSubscriptionSettingRead struct {
	store.SettingsStore
	first  atomic.Bool
	read   chan bool
	resume chan struct{}
}

func (s *pausedSubscriptionSettingRead) Get(ctx context.Context, category, key string) (*store.SettingRecord, error) {
	row, err := s.SettingsStore.Get(ctx, category, key)
	if category == service.CategoryCodexSubscriptionProxy && key == service.CodexSubscriptionProxyConfigKey && s.first.CompareAndSwap(false, true) {
		s.read <- row != nil
		select {
		case <-s.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return row, err
}

func TestCodexSubscriptionProxyLateStatusPreservesNewListener(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)
	for _, hasOldKey := range []bool{true, false} {
		name := "stale-uninitialized"
		if hasOldKey {
			name = "stale-key"
		}
		t.Run(name, func(t *testing.T) {
			app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
			start := func() string {
				t.Helper()
				settings := clientaccess.Settings(subscriptionProxyInput(true, port))
				res, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "startManualEntry", Settings: &settings})
				if err != nil || res.AccessURL == "" {
					t.Fatalf("startManualEntry: %v", err)
				}
				return res.AccessURL
			}
			var oldURL string
			if hasOldKey {
				oldURL = start()
			}

			waiter := &pausedSubscriptionSettingRead{
				SettingsStore: app.settingsStore,
				read:          make(chan bool, 1),
				resume:        make(chan struct{}),
			}
			app.subscriptionProxyMu.Lock()
			app.subscriptionProxySettingsService = service.NewCodexSubscriptionProxySettingsService(waiter)
			app.subscriptionProxyMu.Unlock()
			_, runtime := app.subscriptionProxyDeps()
			type result struct {
				status CodexSubscriptionProxyStatusInfo
				err    error
			}
			statusResult := make(chan result, 1)
			go func() {
				st, err := app.GetCodexSubscriptionProxyStatus()
				statusResult <- result{st, err}
			}()
			released := false
			defer func() {
				if !released {
					close(waiter.resume)
					<-statusResult
				}
			}()
			select {
			case initialized := <-waiter.read:
				if initialized != hasOldKey {
					t.Fatalf("unexpected starting initialized=%v", initialized)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("status query didn't reach its read")
			}

			var newURL string
			if hasOldKey {
				rotated, err := app.RotateCodexSubscriptionProxyAccess(1)
				if err != nil || rotated.AccessURL == "" || rotated.RuntimeError != "" {
					t.Fatalf("rotate failed: err=%v runtime=%q", err, rotated.RuntimeError)
				}
				newURL = rotated.AccessURL
			} else {
				newURL = start()
			}

			checkHTTP := func(label, url string, want int) {
				t.Helper()
				req, err := http.NewRequest(http.MethodPost, url+"/responses", strings.NewReader(`{"model":"gpt-5","input":"check"}`))
				if err != nil {
					t.Fatal("bad test request")
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer dummy-sub-token")
				resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
				if err != nil {
					t.Errorf("%s: HTTP failed (%T)", label, err)
					return
				}
				defer resp.Body.Close()
				if resp.StatusCode != want {
					t.Errorf("%s: HTTP %d, want %d", label, resp.StatusCode, want)
				}
			}
			checkHTTP("new key, before late status", newURL, http.StatusOK)
			if hasOldKey {
				checkHTTP("old key, before late status", oldURL, http.StatusForbidden)
			}
			wantRev := runtime.Status().Revision
			close(waiter.resume)
			released = true
			got := <-statusResult
			if got.err != nil {
				t.Fatal(got.err)
			}

			cfg, err := app.GetCodexSubscriptionProxyConfig()
			live := runtime.Status()
			if err != nil || cfg.Revision != wantRev || !cfg.Initialized || !cfg.Enabled {
				t.Fatalf("control: database did not keep the new configuration: rev=%d err=%v", cfg.Revision, err)
			}
			if live.State != "running" || live.Revision != wantRev {
				t.Errorf("late status changed listener: database rev=%d runtime state=%s rev=%d query state=%s", cfg.Revision, live.State, live.Revision, got.status.State)
			}
			checkHTTP("new key, after late status", newURL, http.StatusOK)
			if hasOldKey {
				checkHTTP("old key, after late status", oldURL, http.StatusForbidden)
			}
		})
	}
}
