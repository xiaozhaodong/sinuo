package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/endpoint"
)

func TestForwarder_ForwardRequestToEndpoint(t *testing.T) {
	// 创建测试服务器
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 验证请求头
		if r.Header.Get("Authorization") == "" {
			t.Errorf("Expected Authorization header to be set")
		}

		// 验证Host头
		expectedHost := r.Host
		if expectedHost == "" {
			t.Errorf("Expected Host header to be set")
		}

		w.WriteHeader(http.StatusOK)
		w.Write([]byte("test response"))
	}))
	defer server.Close()

	// 创建配置
	cfg := &config.Config{}

	// 创建端点配置
	endpointConfig := config.EndpointConfig{
		Name:     "test-endpoint",
		URL:      server.URL,
		Token:    "test-token",
		Timeout:  30 * time.Second,
		Priority: 1,
	}

	// 创建端点管理器
	endpointManager := endpoint.NewManager(cfg)
	ep := &endpoint.Endpoint{Config: endpointConfig}

	// 创建Forwarder
	forwarder := NewForwarder(cfg, endpointManager)

	// 创建测试请求
	bodyBytes := []byte(`{"message": "test"}`)
	req := httptest.NewRequest("POST", "/test", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")

	// 执行转发
	ctx := context.Background()
	resp, err := forwarder.ForwardRequestToEndpoint(ctx, req, bodyBytes, ep)

	if err != nil {
		t.Fatalf("ForwardRequestToEndpoint failed: %v", err)
	}

	if resp == nil {
		t.Fatal("Expected response, got nil")
	}

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}

	// 验证响应体
	defer resp.Body.Close()
	body := make([]byte, 1024)
	n, _ := resp.Body.Read(body)
	responseBody := string(body[:n])

	if responseBody != "test response" {
		t.Errorf("Expected 'test response', got '%s'", responseBody)
	}
}

func TestForwarder_ForwardStreamingRequestToEndpoint_UsesIndependentContext(t *testing.T) {
	requestCancelled := make(chan struct{}, 1)
	releaseServer := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: message_start\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"message_start\"}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}

		select {
		case <-r.Context().Done():
			requestCancelled <- struct{}{}
		case <-releaseServer:
		}
	}))
	defer server.Close()

	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	ep := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "test-endpoint", URL: server.URL, Timeout: 30 * time.Second, Priority: 1}}
	forwarder := NewForwarder(cfg, endpointManager)

	bodyBytes := []byte(`{"message": "test"}`)
	parentCtx, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(bodyBytes)).WithContext(parentCtx)

	resp, upstreamCancel, err := forwarder.ForwardStreamingRequestToEndpoint(req, bodyBytes, ep)
	if err != nil {
		t.Fatalf("ForwardStreamingRequestToEndpoint failed: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response, got nil")
	}
	if upstreamCancel == nil {
		t.Fatal("expected upstream cancel func, got nil")
	}

	cancelParent()
	select {
	case <-requestCancelled:
		t.Fatal("expected upstream request context to outlive parent request cancellation")
	case <-time.After(120 * time.Millisecond):
	}

	upstreamCancel()
	select {
	case <-requestCancelled:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected upstream cancel func to cancel request context")
	}

	close(releaseServer)
	_ = resp.Body.Close()
}

func TestForwarder_ForwardRequestToEndpoint_IncludesUpstreamErrorDetail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("request-id", "req_upstream_123")
		w.Header().Set("Retry-After", "7")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"rate_limit_error","message":"quota exceeded"}}`))
	}))
	defer server.Close()

	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	ep := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "test-endpoint", URL: server.URL, Timeout: 30 * time.Second, Priority: 1}}
	forwarder := NewForwarder(cfg, endpointManager)

	bodyBytes := []byte(`{"message":"test"}`)
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(bodyBytes))

	resp, err := forwarder.ForwardRequestToEndpoint(context.Background(), req, bodyBytes, ep)
	if err == nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		t.Fatal("expected upstream error, got nil")
	}

	errorText := err.Error()
	expectedParts := []string{
		"endpoint=test-endpoint",
		"status=429",
		"request_id=req_upstream_123",
		"retry_after=7",
		"quota exceeded",
	}
	for _, part := range expectedParts {
		if !strings.Contains(errorText, part) {
			t.Fatalf("expected error to contain %q, got %q", part, errorText)
		}
	}
}

func TestForwarder_PrepareBodyForEndpointPreservesBodyWithoutRewriteRule(t *testing.T) {
	bodyBytes := []byte(`{
		"system": [
			{
				"type": "text",
				"text": "system prompt",
				"cache_control": {
					"type": "ephemeral",
					"ttl": "1h",
					"scope": "conversation",
					"vendor_extension": {
						"scope": "global"
					}
				}
			}
		],
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "hello",
						"cache_control": {
							"type": "ephemeral",
							"scope": "conversation",
							"rules": [
								{
									"scope": "global"
								}
							]
						}
					}
				]
			}
		],
		"tools": [
			{
				"name": "lookup",
				"cache_control": [
					{
						"type": "ephemeral",
						"scope": "global"
					}
				]
			}
		],
		"metadata": {
			"scope": "keep"
		}
	}`)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "relay-proxy"}}
	got, upstreamModel := prepareBodyForEndpoint("/v1/messages", bodyBytes, ep)
	if !bytes.Equal(got, bodyBytes) || upstreamModel != "" {
		t.Fatalf("body compatibility transforms must be removed, got %s (upstream=%q)", string(got), upstreamModel)
	}
}

func TestForwarder_PrepareBodyForEndpoint_RewritesConfiguredClaudeModel(t *testing.T) {
	bodyBytes := []byte(`{"model":"claude-sonnet-4-5","messages":[],"max_tokens":1024}`)
	rules := `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"claude-sonnet-4-5","to":"provider-sonnet"}]`
	ep := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "rewrite-endpoint", ModelRewriteRules: rules}}

	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
		got, upstreamModel := prepareBodyForEndpoint(path, bodyBytes, ep)
		if upstreamModel != "provider-sonnet" {
			t.Fatalf("path %s expected upstream model provider-sonnet, got %q", path, upstreamModel)
		}
		var payload map[string]any
		if err := json.Unmarshal(got, &payload); err != nil {
			t.Fatalf("unmarshal rewritten body failed: %v", err)
		}
		if payload["model"] != "provider-sonnet" {
			t.Fatalf("path %s expected provider-sonnet, got %v", path, payload["model"])
		}
	}

	if got, upstreamModel := prepareBodyForEndpoint("/v1/responses", bodyBytes, ep); !bytes.Equal(got, bodyBytes) || upstreamModel != "" {
		t.Fatalf("non-Claude path must stay unchanged, got %s", string(got))
	}
	if got, upstreamModel := prepareBodyForEndpoint("/v1/messages", []byte(`{"model":"claude-sonnet-4-5-latest"}`), ep); string(got) != `{"model":"claude-sonnet-4-5-latest"}` || upstreamModel != "" {
		t.Fatalf("exact rule must not match suffix model, got %s", string(got))
	}

	invalidRuleEndpoint := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "invalid-rules", ModelRewriteRules: `{"from":`}}
	if got, upstreamModel := prepareBodyForEndpoint("/v1/messages", bodyBytes, invalidRuleEndpoint); !bytes.Equal(got, bodyBytes) || upstreamModel != "" {
		t.Fatalf("invalid saved rules must preserve request body, got %s", string(got))
	}

	trailingJSONBody := []byte(`{"model":"claude-sonnet-4-5"}{"messages":[]}`)
	if got, upstreamModel := prepareBodyForEndpoint("/v1/messages", trailingJSONBody, ep); !bytes.Equal(got, trailingJSONBody) || upstreamModel != "" {
		t.Fatalf("body with trailing JSON must stay unchanged, got %s", string(got))
	}
}

func TestForwarder_PrepareBodyForEndpointWithModel_RouteAndChainedRewrite(t *testing.T) {
	bodyBytes := []byte(`{"model":"gemini-4-neon","tools":[{"type":"web_search_20250305","name":"web_search"}],"messages":[]}`)

	// 1. 仅路由级覆盖（目标端点无端点级改写规则）
	plainEp := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "deepseek"}}
	got, upstream := prepareBodyForEndpointWithModel("/v1/messages", bodyBytes, plainEp, "deepseek-flash")
	if upstream != "deepseek-flash" {
		t.Fatalf("expected upstream model deepseek-flash, got %q", upstream)
	}
	var payload map[string]any
	if err := json.Unmarshal(got, &payload); err != nil || payload["model"] != "deepseek-flash" {
		t.Fatalf("expected rewritten body model deepseek-flash, got %s err=%v", string(got), err)
	}

	// 2. 链式改写：路由覆盖 deepseek-flash 后，再叠加异构备端点的精确规则 deepseek-flash -> claude-haiku-4-5
	backupRules := `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"deepseek-flash","to":"claude-haiku-4-5"}]`
	backupEp := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "claude-backup", ModelRewriteRules: backupRules}}
	got, upstream = prepareBodyForEndpointWithModel("/v1/messages", bodyBytes, backupEp, "deepseek-flash")
	if upstream != "claude-haiku-4-5" {
		t.Fatalf("expected chained upstream model claude-haiku-4-5, got %q", upstream)
	}
	payload = nil
	if err := json.Unmarshal(got, &payload); err != nil || payload["model"] != "claude-haiku-4-5" {
		t.Fatalf("expected chained body model claude-haiku-4-5, got %s err=%v", string(got), err)
	}

	// 3. 路由覆盖模型与请求原模型一致时视为无改写
	sameBody := []byte(`{"model":"deepseek-flash","messages":[]}`)
	if got, upstream := prepareBodyForEndpointWithModel("/v1/messages", sameBody, plainEp, "deepseek-flash"); !bytes.Equal(got, sameBody) || upstream != "" {
		t.Fatalf("same model override must be a no-op, got body=%s upstream=%q", string(got), upstream)
	}

	// 4. 端点级规则损坏时不能丢弃路由级覆盖模型
	brokenEp := &endpoint.Endpoint{Config: config.EndpointConfig{Name: "broken", ModelRewriteRules: `{"from":`}}
	got, upstream = prepareBodyForEndpointWithModel("/v1/messages", bodyBytes, brokenEp, "deepseek-flash")
	if upstream != "deepseek-flash" {
		t.Fatalf("invalid endpoint rules must not drop route target model, got %q", upstream)
	}
}

func TestForwarder_ForwardForPipelineUsesAdmittedSnapshotAfterLiveEdit(t *testing.T) {
	oldRequest := make(chan http.Header, 1)
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldRequest <- r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(oldServer.Close)

	newRequest := make(chan struct{}, 1)
	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		newRequest <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(newServer.Close)

	cfg := &config.Config{}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	forwarder := NewForwarder(cfg, manager)
	target := acquireForwarderTestTarget(t, manager, config.EndpointConfig{
		Name:    "snapshot",
		URL:     oldServer.URL,
		Token:   "old-token",
		Headers: map[string]string{"X-Snapshot": "old"},
		Timeout: time.Second,
	})

	if err := manager.UpdateEndpointConfig("snapshot", config.EndpointConfig{
		Name:    "snapshot",
		URL:     newServer.URL,
		Token:   "new-token",
		Headers: map[string]string{"X-Snapshot": "new"},
		Timeout: time.Second,
	}); err != nil {
		t.Fatalf("update live endpoint: %v", err)
	}

	body := []byte(`{"model":"claude-test","messages":[]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
	resp, _, _, err := forwarder.ForwardForPipeline(context.Background(), req, body, target, "", false, false, nil)
	if err != nil {
		t.Fatalf("forward admitted snapshot: %v", err)
	}
	defer resp.Body.Close()

	select {
	case headers := <-oldRequest:
		if got := headers.Get("Authorization"); got != "Bearer old-token" {
			t.Fatalf("expected snapshotted token, got %q", got)
		}
		if got := headers.Get("X-Snapshot"); got != "old" {
			t.Fatalf("expected snapshotted custom header, got %q", got)
		}
	default:
		t.Fatal("expected request to reach the admitted URL")
	}
	select {
	case <-newRequest:
		t.Fatal("request must not use the live config edited after admission")
	default:
	}
}

func TestForwarder_CopyAttemptHeadersDoesNotResolveCredentialsAgain(t *testing.T) {
	cfg := &config.Config{}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	forwarder := NewForwarder(cfg, manager)
	target := acquireForwarderTestTarget(t, manager, config.EndpointConfig{
		Name:    "snapshot-empty-credential",
		URL:     "https://upstream.example.com",
		Timeout: time.Second,
	})
	if err := manager.AddEndpoint(config.EndpointConfig{
		Name:   "late-credential-source",
		Token:  "late-token",
		ApiKey: "late-key",
	}); err != nil {
		t.Fatalf("add late credential source: %v", err)
	}

	src := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	dst := httptest.NewRequest(http.MethodPost, "https://upstream.example.com/v1/messages", nil)
	forwarder.CopyAttemptHeaders(src, dst, target)
	if got := dst.Header.Get("Authorization"); got != "" {
		t.Fatalf("empty credential snapshot must stay empty, got authorization %q", got)
	}
	if got := dst.Header.Get("X-Api-Key"); got != "" {
		t.Fatalf("empty credential snapshot must stay empty, got api key %q", got)
	}
}

func TestForwarder_ForwardForPipeline_NonSSETimeoutCoversResponseBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	cfg := &config.Config{Streaming: config.StreamingConfig{ResponseHeaderTimeout: time.Second}}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	forwarder := NewForwarder(cfg, manager)
	target := acquireForwarderTestTarget(t, manager, config.EndpointConfig{
		Name:    "regular-timeout",
		URL:     server.URL,
		Timeout: 80 * time.Millisecond,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(`{"stream":false}`)))

	resp, release, _, err := forwarder.ForwardForPipeline(context.Background(), req, []byte(`{"stream":false}`), target, "", false, false, nil)
	if err != nil {
		t.Fatalf("expected response headers before timeout, got %v", err)
	}
	if release != nil {
		t.Fatal("non-SSE request must not detach upstream context")
	}
	defer resp.Body.Close()

	started := time.Now()
	_, err = io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("expected response body read to stop at endpoint timeout")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("response body timeout took too long: %v", elapsed)
	}
}

func TestForwarder_DetachedStreamBoundsOnlyErrorBody(t *testing.T) {
	const readTimeout = 80 * time.Millisecond
	for _, status := range []int{http.StatusBadRequest, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(3 * readTimeout):
					_, _ = io.WriteString(w, "tail")
				}
			}))
			defer server.Close()
			cfg := &config.Config{Streaming: config.StreamingConfig{ReadTimeout: readTimeout}}
			f := NewForwarder(cfg, nil)
			ctx, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			resp, release, _, err := f.ForwardClaudeSubscription(ctx, req, []byte("{}"), server.URL, true, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			defer resp.Body.Close()
			if status == http.StatusOK {
				disconnect() // 正常流允许下游离开后继续读取终态及用量。
			}
			body, err := io.ReadAll(resp.Body)
			if status == http.StatusBadRequest && err == nil {
				t.Fatal("等待错误正文超过流式读取时限后仍未中断")
			}
			if status == http.StatusOK && (err != nil || string(body) != "tail") {
				t.Fatalf("正常流未读到尾部，body=%q err=%v", body, err)
			}
		})
	}
}

func TestForwarder_ForwardForPipeline_SSEIgnoresEndpointTotalTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(120 * time.Millisecond)
		_, _ = w.Write([]byte("data: done\n\n"))
	}))
	defer server.Close()

	cfg := &config.Config{Streaming: config.StreamingConfig{ResponseHeaderTimeout: time.Second}}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	forwarder := NewForwarder(cfg, manager)
	target := acquireForwarderTestTarget(t, manager, config.EndpointConfig{
		Name:    "stream-no-total-timeout",
		URL:     server.URL,
		Timeout: 40 * time.Millisecond,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(`{"stream":true}`)))

	resp, release, _, err := forwarder.ForwardForPipeline(context.Background(), req, []byte(`{"stream":true}`), target, "", true, false, nil)
	if err != nil {
		t.Fatalf("SSE request should not use endpoint total timeout: %v", err)
	}
	if release != nil {
		t.Fatal("tail drain disabled should keep the caller context")
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("SSE body should outlive endpoint timeout: %v", err)
	}
	if string(body) != "data: done\n\n" {
		t.Fatalf("unexpected SSE body: %q", string(body))
	}
}

func acquireForwarderTestTarget(t *testing.T, manager *endpoint.Manager, cfg config.EndpointConfig) *endpoint.EndpointAttemptTarget {
	t.Helper()
	if err := manager.AddEndpoint(cfg); err != nil {
		t.Fatalf("add test endpoint: %v", err)
	}
	result := manager.PrepareRouteCandidates(context.Background(), endpoint.BuildRouteRequestProfile("/v1/messages", nil))
	if len(result.Plans) != 1 {
		t.Fatalf("expected one test attempt plan, got %d", len(result.Plans))
	}
	admission, err := manager.AcquireEndpointAttempt(result.Plans[0])
	if err != nil {
		t.Fatalf("acquire test attempt: %v", err)
	}
	t.Cleanup(admission.Release)
	return admission.Target
}

func TestForwarder_BuildStreamingTransport_ReusesTransport(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	first, err := forwarder.buildStreamingTransport()
	if err != nil {
		t.Fatalf("first buildStreamingTransport failed: %v", err)
	}
	second, err := forwarder.buildStreamingTransport()
	if err != nil {
		t.Fatalf("second buildStreamingTransport failed: %v", err)
	}

	if first == nil || second == nil {
		t.Fatal("expected non-nil transports")
	}
	if first != second {
		t.Fatal("expected buildStreamingTransport to reuse the same transport instance")
	}
	if first.MaxIdleConnsPerHost != 16 {
		t.Fatalf("expected MaxIdleConnsPerHost=16, got %d", first.MaxIdleConnsPerHost)
	}
	if first.MaxConnsPerHost != 32 {
		t.Fatalf("expected MaxConnsPerHost=32, got %d", first.MaxConnsPerHost)
	}
}

func TestForwarder_HeaderTimeoutChangePreservesActiveStream(t *testing.T) {
	finish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/active" {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-finish
			_, _ = io.WriteString(w, "tail")
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	resume := sync.OnceFunc(func() { close(finish) })
	defer resume()
	cfg := &config.Config{Streaming: config.StreamingConfig{ResponseHeaderTimeout: 2 * time.Second}}
	f := NewForwarderWithConfigSource(func() *config.Config { return cfg }, nil)
	stream := func(path string) (*http.Response, error) {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		resp, _, _, err := f.ForwardClaudeSubscription(t.Context(), req, []byte("{}"), server.URL, true, false, nil)
		return resp, err
	}
	active, err := stream("/active")
	if err != nil {
		t.Fatal(err)
	}
	defer active.Body.Close()
	cfg = &config.Config{Streaming: config.StreamingConfig{ResponseHeaderTimeout: 80 * time.Millisecond}}
	if resp, err := stream("/slow"); err == nil {
		resp.Body.Close()
		t.Error("新请求仍使用变更前的响应头超时")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	resume()
	if body, err := io.ReadAll(active.Body); err != nil || string(body) != "tail" {
		t.Fatalf("更新配置中断了在途请求，body=%q err=%v", body, err)
	}
}

func TestForwarder_CopyHeaders(t *testing.T) {
	// 创建配置
	cfg := &config.Config{}

	// 创建端点配置
	endpointConfig := config.EndpointConfig{
		Name:   "test-endpoint",
		URL:    "https://api.example.com",
		Token:  "test-token",
		ApiKey: "test-api-key",
		Headers: map[string]string{
			"X-Custom-Header": "custom-value",
		},
	}

	// 创建端点管理器
	endpointManager := endpoint.NewManager(cfg)
	ep := &endpoint.Endpoint{Config: endpointConfig}

	// 创建Forwarder
	forwarder := NewForwarder(cfg, endpointManager)

	// 创建源请求
	srcReq := httptest.NewRequest("POST", "/test", nil)
	srcReq.Header.Set("Content-Type", "application/json")
	srcReq.Header.Set("User-Agent", "Test-Client")
	srcReq.Header.Set("Authorization", "Bearer client-token") // 应该被覆盖
	srcReq.Header.Set("X-API-Key", "client-api-key")          // 应该被移除

	// 创建目标请求
	dstReq := httptest.NewRequest("POST", "https://api.example.com/test", nil)

	// 执行头部复制
	forwarder.CopyHeaders(srcReq, dstReq, ep)

	// 验证结果
	if dstReq.Header.Get("Content-Type") != "application/json" {
		t.Errorf("Expected Content-Type to be preserved")
	}

	if dstReq.Header.Get("User-Agent") != "Test-Client" {
		t.Errorf("Expected User-Agent to be preserved")
	}

	if dstReq.Header.Get("Authorization") != "Bearer test-token" {
		t.Errorf("Expected Authorization to be replaced with endpoint token")
	}

	if dstReq.Header.Get("X-Api-Key") != "test-api-key" {
		t.Errorf("Expected X-Api-Key to be set from endpoint config")
	}

	if dstReq.Header.Get("X-Custom-Header") != "custom-value" {
		t.Errorf("Expected custom header to be added")
	}

	if dstReq.Header.Get("Host") != "api.example.com" {
		t.Errorf("Expected Host header to be set correctly")
	}

	// 验证敏感头部被移除
	if dstReq.Header.Get("X-API-Key") == "client-api-key" {
		t.Errorf("Expected client X-API-Key to be removed")
	}
}

func TestForwarder_CopyHeaders_AddsAnyrouteBetaHeader(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{
		Name: "anyroute-endpoint",
		URL:  "https://anyrouter.top",
	}}
	srcReq := httptest.NewRequest("POST", "/v1/messages", nil)
	dstReq := httptest.NewRequest("POST", "https://anyrouter.top/v1/messages", nil)

	forwarder.CopyHeaders(srcReq, dstReq, ep)

	if got := dstReq.Header.Get("anthropic-beta"); got != "context-1m-2025-08-07" {
		t.Fatalf("Expected anyroute anthropic-beta header, got %q", got)
	}
}

func TestForwarder_CopyHeaders_DoesNotMatchAnyrouteByEndpointName(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{
		Name: "anyroute-endpoint",
		URL:  "https://example.com",
	}}
	srcReq := httptest.NewRequest("POST", "/v1/messages", nil)
	dstReq := httptest.NewRequest("POST", "https://example.com/v1/messages", nil)

	forwarder.CopyHeaders(srcReq, dstReq, ep)

	if got := dstReq.Header.Get("anthropic-beta"); got != "" {
		t.Fatalf("endpoint name must not trigger AnyRoute behavior, got %q", got)
	}
}

func TestForwarder_CopyHeaders_AppendsAnyrouteBetaFlagToConfiguredHeader(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{
		Name: "anyroute-endpoint",
		URL:  "https://anyrouter.top",
		Headers: map[string]string{
			"anthropic-beta": "custom-beta",
		},
	}}
	srcReq := httptest.NewRequest("POST", "/v1/messages", nil)
	dstReq := httptest.NewRequest("POST", "https://anyrouter.top/v1/messages", nil)

	forwarder.CopyHeaders(srcReq, dstReq, ep)

	if got := dstReq.Header.Get("anthropic-beta"); got != "custom-beta,context-1m-2025-08-07" {
		t.Fatalf("Expected anyroute beta flag appended to configured header, got %q", got)
	}
}

func TestForwarder_CopyHeaders_AppendsAnyrouteBetaFlagToClientHeader(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{
		Name: "anyroute-endpoint",
		URL:  "https://anyrouter.top",
	}}
	srcReq := httptest.NewRequest("POST", "/v1/messages", nil)
	srcReq.Header.Set("anthropic-beta", "claude-code-20250219,interleaved-thinking-2025-05-14")
	dstReq := httptest.NewRequest("POST", "https://anyrouter.top/v1/messages", nil)

	forwarder.CopyHeaders(srcReq, dstReq, ep)

	want := "claude-code-20250219,interleaved-thinking-2025-05-14,context-1m-2025-08-07"
	if got := dstReq.Header.Get("anthropic-beta"); got != want {
		t.Fatalf("Expected anyroute beta flag appended to client header, got %q", got)
	}
}

func TestForwarder_CopyHeaders_DoesNotDuplicateAnyrouteBetaFlag(t *testing.T) {
	cfg := &config.Config{}
	endpointManager := endpoint.NewManager(cfg)
	forwarder := NewForwarder(cfg, endpointManager)

	ep := &endpoint.Endpoint{Config: config.EndpointConfig{
		Name: "anyroute-endpoint",
		URL:  "https://anyrouter.top",
	}}
	srcReq := httptest.NewRequest("POST", "/v1/messages", nil)
	srcReq.Header.Set("anthropic-beta", "claude-code-20250219, Context-1M-2025-08-07")
	dstReq := httptest.NewRequest("POST", "https://anyrouter.top/v1/messages", nil)

	forwarder.CopyHeaders(srcReq, dstReq, ep)

	want := "claude-code-20250219, Context-1M-2025-08-07"
	if got := dstReq.Header.Get("anthropic-beta"); got != want {
		t.Fatalf("Expected anthropic-beta header unchanged when flag already present, got %q", got)
	}
}
