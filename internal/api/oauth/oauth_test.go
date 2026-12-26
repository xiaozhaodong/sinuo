package oauth

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/accountauth"
)

func newTestAPI() *API {
	app := New(func() (*config.Config, *slog.Logger) { return nil, nil })
	// 只允许显式指定的本地模拟服务接收兑换请求。
	app.tokenURL = ""
	return app
}

func TestBuildOpenAIOAuthURL(t *testing.T) {
	state := "state-123"
	verifier := "verifier-abc"
	redirectURI := "http://localhost:1455/auth/callback"

	authURL := buildOpenAIOAuthURL(state, verifier, redirectURI)
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("failed to parse authURL: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "auth.openai.com" {
		t.Fatalf("unexpected auth host: %s", parsed.Host)
	}

	query := parsed.Query()
	if query.Get("client_id") != openAIOAuthClientID {
		t.Fatalf("unexpected client_id: %s", query.Get("client_id"))
	}
	if query.Get("state") != state {
		t.Fatalf("unexpected state: %s", query.Get("state"))
	}
	if query.Get("redirect_uri") != redirectURI {
		t.Fatalf("unexpected redirect_uri: %s", query.Get("redirect_uri"))
	}
	scope := query.Get("scope")
	if !strings.Contains(scope, "offline_access") {
		t.Fatalf("scope should include offline_access, got: %s", scope)
	}
	if !strings.Contains(scope, "api.connectors.read") {
		t.Fatalf("scope should include api.connectors.read, got: %s", scope)
	}
	if !strings.Contains(scope, "api.connectors.invoke") {
		t.Fatalf("scope should include api.connectors.invoke, got: %s", scope)
	}
	if query.Get("originator") != "codex_cli_rs" {
		t.Fatalf("unexpected originator: %s", query.Get("originator"))
	}
	if query.Get("code_challenge") == "" {
		t.Fatal("code_challenge should not be empty")
	}
}

func TestExchangeChatGPTOAuthCallback_OAuthErrorFromQuery(t *testing.T) {
	app := newTestAPI()
	app.sessions = map[string]openAIOAuthSession{
		"sess-1": {
			State:        "state-1",
			CodeVerifier: "verifier-1",
			RedirectURI:  openAIOAuthDefaultRedirectURI,
			ExpiresAt:    time.Now().Add(5 * time.Minute),
		},
	}

	_, err := app.ExchangeChatGPTOAuthCallback(ExchangeChatGPTOAuthCallbackInput{
		SessionID:   "sess-1",
		CallbackURL: "http://localhost:1455/auth/callback?error=invalid_scope&error_description=scope+not+allowed&state=state-1",
	})
	if err == nil {
		t.Fatal("expected oauth error")
	}
	errText := err.Error()
	if !strings.Contains(errText, "OAuth 授权失败: invalid_scope") {
		t.Fatalf("unexpected oauth error: %s", errText)
	}
	if !strings.Contains(errText, "不允许该 scope") {
		t.Fatalf("expected invalid_scope hint, got: %s", errText)
	}
	if _, ok := app.sessions["sess-1"]; !ok {
		t.Fatal("错误回调不应消费会话")
	}
}

func TestExchangeChatGPTOAuthCallback_InvalidSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		query    string
		lifetime time.Duration
		wantErr  string
		retained bool
	}{
		{"缺少会话", "?code=mock&state=expected", 0, "不存在或已过期", false},
		{"会话过期", "?code=mock&state=expected", -time.Minute, "会话已过期", false},
		{"状态不符", "?code=mock&state=other", time.Minute, "state 校验失败", false},
		{"缺少状态", "?code=mock", time.Minute, "缺少 state", true},
		{"缺少授权码", "?state=expected", time.Minute, "缺少 code", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestAPI()
			app.current = func() (*config.Config, *slog.Logger) {
				if !app.sessionMu.TryLock() {
					t.Fatal("持有会话锁时读取宿主依赖会引入锁顺序问题")
				}
				app.sessionMu.Unlock()
				return nil, nil
			}
			if tc.lifetime != 0 {
				app.sessions["session"] = openAIOAuthSession{State: "expected", ExpiresAt: time.Now().Add(tc.lifetime)}
			}
			_, err := app.ExchangeChatGPTOAuthCallback(ExchangeChatGPTOAuthCallbackInput{
				SessionID: "session", CallbackURL: openAIOAuthDefaultRedirectURI + tc.query,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("未返回预期错误 %q", tc.wantErr)
			}
			if _, ok := app.sessions["session"]; ok != tc.retained {
				t.Fatalf("会话保留状态为 %t，期望 %t", ok, tc.retained)
			}
		})
	}
}

func TestExchangeChatGPTOAuthCallback_DirectCredentials(t *testing.T) {
	app := newTestAPI()
	for _, suffix := range []string{"?refresh_token=mock", "#rt=mock"} {
		result, err := app.ExchangeChatGPTOAuthCallback(ExchangeChatGPTOAuthCallbackInput{
			SessionID: "untracked", CallbackURL: openAIOAuthDefaultRedirectURI + suffix,
		})
		if err != nil || !result.Success || result.RefreshToken != "mock" {
			t.Fatal("直接导入凭据应保持原有校验条件")
		}
	}
}

func TestExchangeChatGPTOAuthCallback_ConcurrentConsumption(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"refresh_token": "mock"})
	}))
	defer server.Close()
	app := newTestAPI()
	app.tokenURL = server.URL
	app.sessions["expired"] = openAIOAuthSession{ExpiresAt: time.Now().Add(-time.Minute)}
	link, err := app.GenerateChatGPTOAuthLink()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := app.sessions["expired"]; ok {
		t.Fatal("生成链接时应清理过期会话")
	}
	parsed, err := url.Parse(link.AuthURL)
	if err != nil {
		t.Fatal("生成的授权链接无法解析")
	}
	query := url.Values{"code": {"mock"}, "state": {parsed.Query().Get("state")}}
	input := ExchangeChatGPTOAuthCallbackInput{SessionID: link.SessionID, CallbackURL: link.RedirectURI + "?" + query.Encode()}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			result, err := app.ExchangeChatGPTOAuthCallback(input)
			if err == nil && !result.Success {
				err = errors.New("兑换未成功")
			}
			results <- err
		}()
	}
	first, second := <-results, <-results
	if second == nil {
		first, second = second, first
	}
	if first != nil || second == nil || !strings.Contains(second.Error(), "不存在或已过期") || calls.Load() != 1 {
		t.Fatalf("同一授权回调应只兑换成功一次，实际发出 %d 次请求", calls.Load())
	}
}

func TestExchangeOpenAIOAuthCode_Canceled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("已取消的请求不应到达服务端")
	}))
	defer server.Close()
	app := newTestAPI()
	app.tokenURL = server.URL
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := app.exchangeOpenAIOAuthCode(ctx, "mock", "mock", openAIOAuthDefaultRedirectURI)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("兑换请求应返回上下文取消错误")
	}
}

func TestSha256CodeChallenge(t *testing.T) {
	challenge := sha256CodeChallenge("abc")
	if challenge == "" {
		t.Fatal("challenge should not be empty")
	}
	if strings.Contains(challenge, "=") {
		t.Fatalf("challenge should not include base64 padding: %s", challenge)
	}
}

func TestBuildOAuthCredentialResult_IncludesAccountIDAndCredentialRaw(t *testing.T) {
	idToken := testOAuthIDTokenWithProfile("team", "acc-test-1", "user-1", "org-1")
	result := buildOAuthCredentialResult(&openAIOAuthTokenResponse{
		AccessToken:  "at-1",
		IDToken:      idToken,
		RefreshToken: "rt-1",
		ExpiresIn:    3600,
	}, "ok")

	if !result.Success {
		t.Fatal("expected success=true")
	}
	if result.ChatGPTAccountID != "acc-test-1" {
		t.Fatalf("unexpected account id: %s", result.ChatGPTAccountID)
	}
	if result.PlanType != "team" {
		t.Fatalf("unexpected plan type: %s", result.PlanType)
	}
	if result.ChatGPTUserID != "user-1" {
		t.Fatalf("unexpected user id: %s", result.ChatGPTUserID)
	}
	if result.OrganizationID != "org-1" {
		t.Fatalf("unexpected organization id: %s", result.OrganizationID)
	}
	if !strings.Contains(result.CredentialRaw, `"refresh_token":"rt-1"`) {
		t.Fatal("credential_raw 缺少预期的 refresh_token")
	}
	if !strings.Contains(result.CredentialRaw, `"plan_type":"team"`) {
		t.Fatal("credential_raw 缺少预期的 plan_type")
	}
	if accountauth.ExtractChatGPTAccountID(result.CredentialRaw) != "acc-test-1" {
		t.Fatal("credential_raw 缺少预期的 chatgpt_account_id")
	}
}

func TestBuildOAuthCredentialResultFromValues_ParsesDirectTokenPayload(t *testing.T) {
	values := url.Values{}
	values.Set("refresh_token", "rt-direct")
	values.Set("access_token", "at-direct")
	values.Set("id_token", testOAuthIDToken("acc-direct"))
	values.Set("expires_in", "1800")

	result, ok := buildOAuthCredentialResultFromValues(values, "direct")
	if !ok {
		t.Fatal("expected result to be built from direct token payload")
	}
	if result.ChatGPTAccountID != "acc-direct" {
		t.Fatalf("unexpected account id: %s", result.ChatGPTAccountID)
	}
	if !strings.Contains(result.CredentialRaw, `"access_token":"at-direct"`) {
		t.Fatal("credential_raw 缺少预期的 access_token")
	}
}

func testOAuthIDToken(accountID string) string {
	return testOAuthIDTokenWithProfile("", accountID, "", "")
}

func testOAuthIDTokenWithProfile(planType, accountID, userID, organizationID string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_account_id":"` + accountID + `","chatgpt_plan_type":"` + planType + `","chatgpt_user_id":"` + userID + `","organization_id":"` + organizationID + `"}}`))
	return header + "." + payload + ".signature"
}

// 关闭自动 gzip 协商后，授权码兑换主动返回的压缩正文必须自行解码。
func TestExchangeOpenAIOAuthCode_DecodesGzipResponse(t *testing.T) {
	var receivedAcceptEncoding string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAcceptEncoding = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		writer := gzip.NewWriter(w)
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"access_token":  "at-gzip",
			"refresh_token": "rt-gzip",
			"id_token":      "id-gzip",
			"expires_in":    3600,
		})
		_ = writer.Close()
	}))
	defer server.Close()

	app := newTestAPI()
	app.tokenURL = server.URL
	tokenResp, err := app.exchangeOpenAIOAuthCode(context.Background(), "code-1", "verifier-1", openAIOAuthDefaultRedirectURI)
	if err != nil {
		t.Fatalf("exchangeOpenAIOAuthCode failed on gzip response: %v", err)
	}
	if tokenResp.AccessToken != "at-gzip" || tokenResp.RefreshToken != "rt-gzip" {
		t.Fatal("gzip 响应中的凭据与预期不符")
	}
	if receivedAcceptEncoding != "" {
		t.Fatalf("oauth exchange must not advertise Accept-Encoding, got %q", receivedAcceptEncoding)
	}
}
