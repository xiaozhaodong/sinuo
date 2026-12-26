package codexaccess

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/api/usage"
	"sinuo/internal/clientaccess"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/tracking"
)

func signalTestResult(revision int64, mode string) clientaccess.Result {
	return clientaccess.Result{Listener: clientaccess.Listener{Settings: clientaccess.Settings{Mode: mode}, Revision: revision, State: "running"}}
}

func TestSubscriptionAccessSignalsAuthAndAttribution(t *testing.T) {
	a, b := sha256.Sum256([]byte("account-a")), sha256.Sum256([]byte("account-b"))
	first, refreshed := sha256.Sum256([]byte("first")), sha256.Sum256([]byte("refreshed"))
	for _, tc := range []struct {
		name                                  string
		account, firstToken, secondToken      [32]byte
		acceptedAccount, acceptedToken        [32]byte
		secondAccount                         [32]byte
		delay                                 time.Duration
		interveningStatus                     int
		duplicate, challenge, notice, suggest bool
	}{
		{name: "已验证当前账号", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: a, notice: true, suggest: true},
		{name: "请求身份未经上游验证", account: a, firstToken: first, secondToken: first, secondAccount: a, notice: true},
		{name: "不同账号", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: b},
		{name: "不同凭据", account: a, firstToken: first, secondToken: refreshed, acceptedAccount: a, acceptedToken: first, secondAccount: a},
		{name: "HTML 挑战仅诊断", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: a, challenge: true, notice: true},
		{name: "匿名诊断", notice: true},
		{name: "重复请求标识", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: a, duplicate: true},
		{name: "失败间隔过长", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: a, delay: 6 * time.Minute},
		{name: "上游其他响应打断", account: a, firstToken: first, secondToken: first, acceptedAccount: a, acceptedToken: first, secondAccount: a, interveningStatus: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var signals accessSignals
			now := time.Now()
			record := func(account, credential [32]byte, status int, id string, at time.Time) bool {
				return signals.observe(at, proxy.SubscriptionUpstreamObservation{
					AccountKey: account, CredentialKey: credential, Status: status,
					Accepted: status == http.StatusOK, AuthRejection: (status == http.StatusUnauthorized || status == http.StatusForbidden) &&
						!(tc.challenge && id == "failed-one"), RequestID: id, Revision: 1, Client: "codex_cli_rs",
				})
			}
			if tc.acceptedToken != ([32]byte{}) {
				record(tc.acceptedAccount, tc.acceptedToken, http.StatusOK, "accepted", now)
			}
			record(tc.account, tc.firstToken, http.StatusUnauthorized, "failed-one", now.Add(time.Second))
			if tc.interveningStatus != 0 {
				record(tc.account, tc.firstToken, tc.interveningStatus, "other", now.Add(2*time.Second))
			}
			now = now.Add(3*time.Second + tc.delay)
			id := "failed-two"
			if tc.duplicate {
				id = "failed-one"
			}
			published := record(tc.secondAccount, tc.secondToken, http.StatusForbidden, id, now)
			result := signalTestResult(1, service.CodexSubscriptionProxyModeSubscription)
			signals.describe(now, &result)
			if (result.Notice != "") != tc.notice || result.SuggestMain != tc.suggest || published != tc.notice {
				t.Fatalf("异常提示 %q，建议 %t，已通知 %t", result.Notice, result.SuggestMain, published)
			}
			if tc.notice && result.RequestID != id {
				t.Fatalf("未关联真实请求：%+v", result)
			}
		})
	}
}

func TestSubscriptionAccessSignalsPlanAndThrottle(t *testing.T) {
	a, b := sha256.Sum256([]byte("account-a")), sha256.Sum256([]byte("account-b"))
	paid, free := sha256.Sum256([]byte("paid-token")), sha256.Sum256([]byte("free-token"))
	for _, tc := range []struct {
		name              string
		nextAccount       [32]byte
		status            int
		plan              string
		accepted, suggest bool
	}{
		{"同账号成功认证后变为免费", a, http.StatusOK, "free", true, true},
		{"付费额度用尽", a, http.StatusTooManyRequests, "plus", false, false},
		{"收到未认证的免费声明", a, http.StatusUnauthorized, "free", false, false},
		{"切换另一免费账号", b, http.StatusOK, "free", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var signals accessSignals
			now := time.Now()
			signals.observe(now, proxy.SubscriptionUpstreamObservation{AccountKey: a, CredentialKey: paid, Status: http.StatusOK, Accepted: true, PlanType: "plus", Revision: 1})
			now = now.Add(time.Second)
			next := proxy.SubscriptionUpstreamObservation{
				AccountKey: tc.nextAccount, CredentialKey: free, Status: tc.status,
				Accepted: tc.accepted, PlanType: tc.plan, Revision: 1, RequestID: "new-plan",
			}
			signals.observe(now, next)
			result := signalTestResult(1, service.CodexSubscriptionProxyModeSubscription)
			signals.describe(now, &result)
			if result.SuggestMain != tc.suggest {
				t.Fatalf("预期建议 %t，得到 %+v", tc.suggest, result)
			}
			if !tc.suggest {
				return
			}
			if !strings.Contains(result.Notice, "变为免费") || result.RequestID != "new-plan" {
				t.Fatalf("无有效套餐证据：%+v", result)
			}
			if signals.observe(now.Add(time.Second), next) {
				t.Fatal("重复状态不应重复推送")
			}
			for _, result := range []clientaccess.Result{
				signalTestResult(2, service.CodexSubscriptionProxyModeSubscription),
				signalTestResult(1, service.CodexSubscriptionProxyModePool),
			} {
				signals.describe(now, &result)
				if result.SuggestMain || result.Notice != "" {
					t.Fatalf("过时入口或者池模式取到了订阅提示：%+v", result)
				}
			}
		})
	}
}

func TestSubscriptionAccessObservesOnlyUpstreamResponses(t *testing.T) {
	const localKey = "isolated-listener-access"
	var observations []proxy.SubscriptionUpstreamObservation
	var status atomic.Int64
	status.Store(http.StatusOK)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("redirect") != "" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Query().Get("challenge") != "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "<html>Challenge</html>")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(status.Load()))
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)
	snapshot := proxy.SubscriptionProxySnapshot{
		Revision: 1, Enabled: true, Mode: service.CodexSubscriptionProxyModeSubscription, ListenHost: "127.0.0.1", ListenPort: 28088,
		AccessHash: service.HashCodexSubscriptionProxyAccessSecret(localKey), WSCompression: service.CodexSubscriptionProxyCompressionAuto,
	}
	seq := 0
	handler := proxy.NewCodexSubscriptionProxyHandler(proxy.SubscriptionProxyHandlerOptions{
		Proxy: proxy.NewHandler(nil, &config.Config{}), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewRequestID:    func(context.Context) (string, error) { seq++; return fmt.Sprintf("observation-%d", seq), nil },
		UpstreamBaseURL: upstream.URL + "/backend-api/codex",
		Snapshot:        func() *proxy.SubscriptionProxySnapshot { return &snapshot },
		ObserveUpstream: func(observation proxy.SubscriptionUpstreamObservation) {
			observations = append(observations, observation)
		},
	})
	account := "fixture-account"
	token := "test." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"fixture-account","chatgpt_user_id":"fixture-user","chatgpt_plan_type":"plus"}}`)) + ".test"
	send := func(method, path, key, authorization, accountID string) {
		t.Helper()
		req := httptest.NewRequest(method, "http://127.0.0.1:28088/subscription/"+key+"/backend-api/codex/"+path, strings.NewReader(`{"model":"fixture","input":"ping"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", authorization)
		req.Header.Set("ChatGPT-Account-ID", accountID)
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}
	send(http.MethodPost, "responses", localKey, "Bearer "+token, account)
	if len(observations) != 1 || !observations[0].Accepted || observations[0].AccountKey == ([32]byte{}) || observations[0].PlanType != "plus" {
		t.Fatalf("未从真实固定上游观测认证响应：%+v", observations)
	}
	status.Store(http.StatusForbidden)
	send(http.MethodPost, "responses", localKey, "Bearer "+token, "mismatched")
	if len(observations) != 2 || observations[1].Accepted || !observations[1].AuthRejection || observations[1].AccountKey != ([32]byte{}) ||
		observations[1].CredentialKey != ([32]byte{}) {
		t.Fatalf("冲突的账号头不得作为归属证据：%+v", observations)
	}
	send(http.MethodPost, "responses?challenge=1", localKey, "Bearer "+token, account)
	if len(observations) != 3 || observations[2].Status != http.StatusForbidden || observations[2].AuthRejection {
		t.Fatalf("HTML 挑战应只作诊断：%+v", observations)
	}
	send(http.MethodGet, "models", localKey, "Bearer "+token, account)
	send(http.MethodPost, "responses", "wrong-local-key", "Bearer "+token, account)
	send(http.MethodPost, "responses", localKey, "", account)
	send(http.MethodPost, "responses?redirect=1", localKey, "Bearer "+token, account)
	snapshot.Mode = service.CodexSubscriptionProxyModePool
	snapshot.Revision = 2
	send(http.MethodPost, "responses/compact", localKey, "Bearer "+token, account)
	ws := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:28088/subscription/"+localKey+"/backend-api/codex/responses", nil)
	ws.Header.Set("Upgrade", "websocket")
	ws.Header.Set("Connection", "Upgrade")
	ws.Header.Set("User-Agent", "codex_cli_rs")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, ws)
	if rec.Code != http.StatusUpgradeRequired || len(observations) != 5 {
		t.Fatalf("本地拒绝、探活、跳转或池模式混入了诊断：%+v", observations)
	}
	var signals accessSignals
	now := time.Now()
	for _, activity := range observations[3:] {
		if !activity.ClientActivityOnly || activity.Status != 0 || activity.AccountKey != ([32]byte{}) {
			t.Fatalf("池模式仅报告本地入口活动：%+v", activity)
		}
		signals.observe(now, activity)
	}
	pool := signalTestResult(2, service.CodexSubscriptionProxyModePool)
	signals.describe(now, &pool)
	if pool.Notice != "" || pool.SuggestMain || !strings.Contains(strings.Join(pool.Listener.Clients, ","), "终端 CLI") {
		t.Fatalf("池模式应显示活动客户端且不产生订阅提示：%+v", pool)
	}
}

func TestClientAccessGenerationOnlyCountsExpectedRoute(t *testing.T) {
	base := usage.RequestRecord{RequestID: "completed-generation", Path: "/v1/responses", Method: http.MethodPost, Status: "completed",
		RequestFamily: tracking.RequestFamilyCodex, UpstreamType: "subscription", RequestSource: tracking.RequestSourceCodexSubscriptionProxy,
		RequestKind: tracking.RequestKindGeneration, OutputTokens: 10}
	for _, tc := range []struct {
		name   string
		change func(*usage.RequestRecord)
	}{
		{"探活", func(r *usage.RequestRecord) { r.Path = "/health" }},
		{"模型目录", func(r *usage.RequestRecord) { r.Path = "/v1/models" }},
		{"压缩", func(r *usage.RequestRecord) { r.RequestKind = tracking.RequestKindCompaction }},
		{"账号池", func(r *usage.RequestRecord) { r.UpstreamType = "account" }},
		{"其他入口", func(r *usage.RequestRecord) { r.RequestSource = tracking.RequestSourceLegacyProxy }},
		{"预热无生成", func(r *usage.RequestRecord) { r.OutputTokens = 0 }},
		{"失败", func(r *usage.RequestRecord) { r.Status = "failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := base
			tc.change(&row)
			if accessGenerationMatches(row, "subscription", tracking.RequestSourceCodexSubscriptionProxy) {
				t.Fatal("记录不得作为联动后的订阅生成证据")
			}
		})
	}
	if !accessGenerationMatches(base, "subscription", tracking.RequestSourceCodexSubscriptionProxy) {
		t.Fatal("真实订阅生成被排除")
	}
	base.UpstreamType, base.RequestSource, base.RequestKind = "account", tracking.RequestSourceLegacyProxy, tracking.RequestKindLegacy
	mainPort := clientaccess.Result{CurrentProvider: "sinuoo"}
	upstream, source := accessGenerationRoute(&mainPort)
	if !accessGenerationMatches(base, upstream, source) {
		t.Fatal("主端口实际生成被排除")
	}
	pool := signalTestResult(1, service.CodexSubscriptionProxyModePool)
	pool.CurrentProvider = "openai"
	upstream, source = accessGenerationRoute(&pool)
	if upstream != "account" || source != tracking.RequestSourceCodexSubscriptionProxy {
		t.Fatal("独立入口池模式应核对本入口实际生成")
	}
	base.UpstreamType, base.RequestSource, base.RequestKind = "account", tracking.RequestSourceCodexSubscriptionProxy, tracking.RequestKindGeneration
	if !accessGenerationMatches(base, upstream, source) {
		t.Fatal("独立入口池模式 HTTP 续聊未被纳入")
	}
}
