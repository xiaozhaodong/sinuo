package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"

	"sinuo/config"
	"sinuo/internal/endpoint"
	"sinuo/internal/modelrewrite"
	"sinuo/internal/transport"
)

const (
	anthropicBetaHeader     = "anthropic-beta"
	anyrouteContextBetaFlag = "context-1m-2025-08-07"
)

// Forwarder 负责HTTP请求转发和头部处理
type Forwarder struct {
	currentConfig   func() *config.Config
	endpointManager *endpoint.Manager
	transportMu     sync.Mutex
	transportProxy  config.ProxyConfig
	httpTransport   *http.Transport
	// 🛡️ 出站隐私过滤（可选注入，nil 时不影响原有链路）
	privacyFilter PrivacyFilter
}

// SetPrivacyFilter 注入出站隐私过滤依赖
func (f *Forwarder) SetPrivacyFilter(filter PrivacyFilter) {
	f.privacyFilter = filter
}

// NewForwarder 创建新的Forwarder实例
func NewForwarder(cfg *config.Config, endpointManager *endpoint.Manager) *Forwarder {
	return NewForwarderWithConfigSource(func() *config.Config { return cfg }, endpointManager)
}

// NewForwarderWithConfigSource 让转发器和接入它的代理共享当前配置。
func NewForwarderWithConfigSource(current func() *config.Config, endpointManager *endpoint.Manager) *Forwarder {
	return &Forwarder{currentConfig: current, endpointManager: endpointManager}
}

// ForwardRequestToEndpoint 转发请求到指定端点
func (f *Forwarder) ForwardRequestToEndpoint(ctx context.Context, r *http.Request, bodyBytes []byte, ep *endpoint.Endpoint) (*http.Response, error) {
	if f.privacyFilter != nil {
		r = WithPrivacyAttempt(r, false)
	}
	bodyBytes, _ = prepareBodyForEndpoint(r.URL.Path, bodyBytes, ep)

	// 🛡️ 出站隐私过滤（PolicyError 由调用方短路，不进入 retry/failover）
	bodyBytes, err := ApplyPrivacyFilterForEndpoint(f.privacyFilter, r, bodyBytes, ep)
	if err != nil {
		return nil, err
	}

	// 创建目标URL
	targetURL := ep.Config.URL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, r.Method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 复制和修改头部
	f.CopyHeaders(r, req, ep)

	// 创建HTTP传输
	httpTransport, err := f.buildStreamingTransport()
	if err != nil {
		return nil, fmt.Errorf("failed to create transport: %w", err)
	}

	client := &http.Client{
		Timeout:   0, // 流式请求无超时
		Transport: httpTransport,
	}

	// 执行请求
	resp, err := SendPrivacyRequest(client, r, req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}

	// 检查响应状态
	if resp.StatusCode >= 400 {
		detail := BuildUpstreamErrorDetail(resp, ep.Config.Name, defaultUpstreamErrorPreviewLimit)
		resp.Body.Close()
		if detail == "" {
			return nil, fmt.Errorf("endpoint returned error: %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("endpoint returned error: %d %s", resp.StatusCode, detail)
	}

	return resp, nil
}

// ForwardStreamingRequestToEndpoint 为流式请求创建独立的 upstream context。
// 这样下游客户端断开后，调用方仍可短时继续 drain 上游尾部，以补齐终止事件和 usage。
func (f *Forwarder) ForwardStreamingRequestToEndpoint(r *http.Request, bodyBytes []byte, ep *endpoint.Endpoint, onWroteRequest ...func(time.Time)) (*http.Response, context.CancelFunc, error) {
	upstreamCtx, release := context.WithCancel(context.Background())
	if len(onWroteRequest) > 0 && onWroteRequest[0] != nil {
		trace := &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) {
				onWroteRequest[0](time.Now())
			},
		}
		upstreamCtx = httptrace.WithClientTrace(upstreamCtx, trace)
	}
	if f.privacyFilter != nil {
		r = WithPrivacyAttempt(r, true)
	}
	bodyBytes, _ = prepareBodyForEndpoint(r.URL.Path, bodyBytes, ep)

	// 🛡️ 出站隐私过滤（PolicyError 由调用方短路，不进入 retry/failover）
	bodyBytes, err := ApplyPrivacyFilterForEndpoint(f.privacyFilter, r, bodyBytes, ep)
	if err != nil {
		release()
		return nil, nil, err
	}

	// 创建目标URL
	targetURL := ep.Config.URL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	req, err := http.NewRequestWithContext(upstreamCtx, r.Method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		release()
		return nil, nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 复制和修改头部
	f.CopyHeaders(r, req, ep)

	httpTransport, err := f.buildStreamingTransport()
	if err != nil {
		release()
		return nil, nil, fmt.Errorf("failed to create transport: %w", err)
	}

	client := &http.Client{
		Timeout:   0,
		Transport: httpTransport,
	}

	resp, err := SendPrivacyRequest(client, r, req)
	if err != nil {
		release()
		return nil, nil, fmt.Errorf("request failed: %w", err)
	}

	if resp.StatusCode >= 400 {
		detail := BuildUpstreamErrorDetail(resp, ep.Config.Name, defaultUpstreamErrorPreviewLimit)
		resp.Body.Close()
		release()
		if detail == "" {
			return nil, nil, fmt.Errorf("endpoint returned error: %d", resp.StatusCode)
		}
		return nil, nil, fmt.Errorf("endpoint returned error: %d %s", resp.StatusCode, detail)
	}

	return resp, release, nil
}

// prepareBodyForEndpoint 应用端点级模型改写；第二个返回值是改写后的上游模型，未改写时为空串。
func prepareBodyForEndpoint(path string, bodyBytes []byte, ep *endpoint.Endpoint) ([]byte, string) {
	return prepareBodyForEndpointWithModel(path, bodyBytes, ep, "")
}

// prepareBodyForEndpointWithModel 先应用路由层覆盖模型（如联网工具目标模型），再叠加端点级模型改写；
// 第二个返回值是最终发往上游的模型，未发生有效改写时为空串。
func prepareBodyForEndpointWithModel(path string, bodyBytes []byte, ep *endpoint.Endpoint, routeTargetModel string) ([]byte, string) {
	return rewriteEndpointModel(path, bodyBytes, ep, routeTargetModel)
}

func rewriteEndpointModel(path string, bodyBytes []byte, ep *endpoint.Endpoint, routeTargetModel string) ([]byte, string) {
	routeTarget := strings.TrimSpace(routeTargetModel)
	hasEndpointRules := ep != nil && strings.TrimSpace(ep.Config.ModelRewriteRules) != ""
	if (routeTarget == "" && !hasEndpointRules) || !isClaudeMessagesPath(path) || len(bytes.TrimSpace(bodyBytes)) == 0 {
		return bodyBytes, ""
	}

	var payload map[string]any
	if !decodeSingleJSON(bodyBytes, &payload) {
		return bodyBytes, ""
	}
	originalModel, ok := payload["model"].(string)
	if !ok {
		return bodyBytes, ""
	}
	trimmedOriginal := strings.TrimSpace(originalModel)
	if trimmedOriginal == "" {
		return bodyBytes, ""
	}

	effectiveModel := trimmedOriginal
	if routeTarget != "" {
		effectiveModel = routeTarget
	}
	if hasEndpointRules {
		target, rewritten, err := modelrewrite.Rewrite(ep.Config.ModelRewriteRules, path, effectiveModel)
		if err != nil {
			slog.Warn("⚠️ [端点模型改写] 忽略无效规则", "endpoint", ep.Config.Name, "error", err)
		} else if rewritten {
			effectiveModel = target
		}
	}
	if effectiveModel == trimmedOriginal {
		return bodyBytes, ""
	}

	payload["model"] = effectiveModel
	rewrittenBody, err := json.Marshal(payload)
	if err != nil {
		return bodyBytes, ""
	}
	endpointName := ""
	if ep != nil {
		endpointName = ep.Config.Name
	}
	slog.Debug("🔀 [端点模型改写] 已替换上游模型",
		"endpoint", endpointName, "from", trimmedOriginal, "route_target", routeTarget, "to", effectiveModel, "path", path)
	return rewrittenBody, effectiveModel
}

func isClaudeMessagesPath(path string) bool {
	return path == "/v1/messages" || path == "/v1/messages/count_tokens"
}

func decodeSingleJSON(bodyBytes []byte, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(bodyBytes))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return false
	}
	var trailing any
	return decoder.Decode(&trailing) == io.EOF
}

func (f *Forwarder) buildStreamingTransport() (*http.Transport, error) {
	f.transportMu.Lock()
	defer f.transportMu.Unlock()
	cfg := f.currentConfig()
	timeout := cfg.Streaming.ResponseHeaderTimeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	if prev := f.httpTransport; prev != nil {
		if prev.ResponseHeaderTimeout == timeout && f.transportProxy == cfg.Proxy {
			return prev, nil
		}
		// 不修改在途请求使用的 Transport，也不因日志等无关设置重建连接池。
		prev.CloseIdleConnections()
		f.httpTransport = nil
	}
	httpTransport, err := transport.CreateTransport(cfg)
	if err != nil {
		return nil, err
	}

	// 优化传输设置用于流式处理
	httpTransport.DisableKeepAlives = false
	httpTransport.MaxIdleConns = 10
	httpTransport.MaxIdleConnsPerHost = 16
	httpTransport.MaxConnsPerHost = 32
	httpTransport.IdleConnTimeout = 0 // 无空闲超时
	httpTransport.TLSHandshakeTimeout = 10 * time.Second
	httpTransport.ExpectContinueTimeout = 1 * time.Second

	httpTransport.ResponseHeaderTimeout = timeout

	httpTransport.DisableCompression = true // 禁用压缩以防缓冲延迟
	httpTransport.WriteBufferSize = 4096    // 较小的写缓冲区
	httpTransport.ReadBufferSize = 4096     // 较小的读缓冲区

	f.transportProxy = cfg.Proxy
	f.httpTransport = httpTransport
	return f.httpTransport, nil
}

// CopyHeaders 复制头部逻辑
func (f *Forwarder) CopyHeaders(src *http.Request, dst *http.Request, ep *endpoint.Endpoint) {
	f.copyHeaders(src, dst, ep.Config.URL, ep.Config.Headers,
		f.endpointManager.GetTokenForEndpoint(ep), f.endpointManager.GetApiKeyForEndpoint(ep))
}

// CopyAttemptHeaders 只使用 admission 快照中已解析的凭据与 headers。
// 即使快照凭据为空，也不得回退到运行态组内继承。
func (f *Forwarder) CopyAttemptHeaders(src *http.Request, dst *http.Request, target *endpoint.EndpointAttemptTarget) {
	cfg := target.Config()
	f.copyHeaders(src, dst, cfg.URL, cfg.Headers, cfg.Token, cfg.ApiKey)
}

func (f *Forwarder) copyHeaders(src *http.Request, dst *http.Request, targetURL string, headers map[string]string, token, apiKey string) {
	// List of headers to skip/remove
	skipHeaders := map[string]bool{
		"host":          true, // We'll set this based on target endpoint
		"authorization": true, // We'll add our own if configured
		"x-api-key":     true, // Remove sensitive client API keys
	}

	// Claude Code 入口的端点模式与订阅直通共用来源头边界；主端口保持原有透传
	fromEntry := endpoint.IsClaudeCodeEntry(src.Context())

	// Copy all headers except those we want to skip
	for key, values := range src.Header {
		lower := strings.ToLower(key)
		if skipHeaders[lower] || (fromEntry && isClientSourceHeader(lower)) {
			continue
		}

		for _, value := range values {
			dst.Header.Add(key, value)
		}
	}
	// Claude Code 以订阅登录经专用入口进来、按端点模式转发给第三方时，
	// OAuth capability 对端点凭据没有意义，也不必让第三方知道客户端用的是订阅登录。
	// 只清客户端带来的值，因此放在端点自定义头之前：端点配置显式写的 anthropic-beta 以配置为准
	if fromEntry {
		stripClientOAuthBetaValues(dst.Header)
	}

	// Set Host header based on target endpoint URL
	if u, err := url.Parse(targetURL); err == nil {
		dst.Header.Set("Host", u.Host)
		// Also set the Host field directly on the request for proper HTTP/1.1 behavior
		dst.Host = u.Host
	}

	// Add or override Authorization header
	if token != "" {
		dst.Header.Set("Authorization", "Bearer "+token)
	}

	// Add or override X-Api-Key header
	if apiKey != "" {
		dst.Header.Set("X-Api-Key", apiKey)
	}

	// Add custom headers from endpoint configuration
	for key, value := range headers {
		dst.Header.Set(key, value)
	}
	if isAnyRouteURL(targetURL) {
		ensureBetaFlag(dst.Header, anyrouteContextBetaFlag)
	}

	// Remove hop-by-hop headers
	hopByHopHeaders := []string{
		"Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Te",
		"Trailers",
		"Transfer-Encoding",
		"Upgrade",
	}

	for _, header := range hopByHopHeaders {
		dst.Header.Del(header)
	}
}

var anyRouteHosts = map[string]struct{}{
	"anyrouter.top":                      {},
	"a-ocnfniawgw.cn-shanghai.fcapp.run": {},
}

func isAnyRouteURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	_, ok := anyRouteHosts[strings.ToLower(parsed.Hostname())]
	return ok
}

// ensureBetaFlag 确保 anthropic-beta 头包含指定标志：
// 头不存在时直接设置；已存在但缺该标志时追加，保留客户端原有标志；已包含则不动。
func ensureBetaFlag(header http.Header, flag string) {
	existing := header.Get(anthropicBetaHeader)
	if existing == "" {
		header.Set(anthropicBetaHeader, flag)
		return
	}
	for _, part := range strings.Split(existing, ",") {
		if strings.EqualFold(strings.TrimSpace(part), flag) {
			return
		}
	}
	header.Set(anthropicBetaHeader, existing+","+flag)
}

// ForwardForPipeline 新端点转发管线专用（方案 §4.4）：
//   - 挂载 GetConn / GotConn / TLSHandshakeDone / WroteHeaders / WroteRequest trace，
//     供决策表以 WroteHeaders 判定重放安全边界；
//   - 保留 4xx/5xx 响应结构（分类交给决策表，不在此转换为 error）；
//   - detachUpstream 为 true 时创建独立 upstream context（下游断开后仍可短时 drain 尾部），返回其 release；
//   - 非 SSE 请求恢复端点级总超时，SSE 保持无总超时，避免长流被硬切断。
func (f *Forwarder) ForwardForPipeline(ctx context.Context, r *http.Request, bodyBytes []byte, target *endpoint.EndpointAttemptTarget, routeTargetModel string, isSSE, detachUpstream bool, recorder UpstreamTraceRecorder) (*http.Response, context.CancelFunc, *UpstreamTraceState, error) {
	// Config 返回 admission 快照的独立副本；后续 helper 继续复用既有逻辑，
	// 但不会再读取 Manager 持有的可变 Endpoint 或动态凭据状态。
	if f.privacyFilter != nil {
		r = WithPrivacyAttempt(r, isSSE)
	}
	ep := &endpoint.Endpoint{Config: target.Config()}
	bodyBytes, upstreamModel := prepareBodyForEndpointWithModel(r.URL.Path, bodyBytes, ep, routeTargetModel)

	// 🛡️ 出站隐私过滤（PolicyError 由调用方短路，不进入换候选/标记）
	bodyBytes, err := ApplyPrivacyFilterForEndpoint(f.privacyFilter, r, bodyBytes, ep)
	if err != nil {
		return nil, nil, nil, err
	}

	requestTimeout := time.Duration(0)
	if !isSSE {
		requestTimeout = ep.Config.Timeout
	}
	return f.sendUpstream(ctx, r, bodyBytes, upstreamSend{
		baseURL:       ep.Config.URL,
		timeout:       requestTimeout,
		detach:        detachUpstream,
		recorder:      recorder,
		upstreamModel: upstreamModel,
		copyHeaders:   func(dst *http.Request) { f.CopyAttemptHeaders(r, dst, target) },
	})
}

// upstreamSend 一次出站请求的目标与头部策略；正文已完成改写与隐私过滤
type upstreamSend struct {
	baseURL       string
	timeout       time.Duration // 0 表示不设总超时（SSE）
	detach        bool          // 独立 upstream context，下游断开后仍可短时 drain 尾部
	recorder      UpstreamTraceRecorder
	upstreamModel string
	copyHeaders   func(dst *http.Request)
}

// sendUpstream 端点管线与订阅直通共用的出站核心：挂 trace、构造请求、按调用方策略写头并发送
func (f *Forwarder) sendUpstream(ctx context.Context, r *http.Request, bodyBytes []byte, send upstreamSend) (*http.Response, context.CancelFunc, *UpstreamTraceState, error) {
	requestCtx := ctx
	var release context.CancelFunc
	if send.detach {
		requestCtx, release = detachedUpstreamContext(ctx)
	}
	requestCtx, traceState := WithUpstreamTrace(requestCtx, send.recorder)
	traceState.setUpstreamModel(send.upstreamModel)
	fail := func(err error) (*http.Response, context.CancelFunc, *UpstreamTraceState, error) {
		if release != nil {
			release()
		}
		return nil, nil, traceState, err
	}

	targetURL := send.baseURL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	req, err := http.NewRequestWithContext(requestCtx, r.Method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return fail(fmt.Errorf("failed to create request: %w", err))
	}
	send.copyHeaders(req)

	httpTransport, err := f.buildStreamingTransport()
	if err != nil {
		return fail(fmt.Errorf("failed to create transport: %w", err))
	}
	client := &http.Client{
		Timeout:   send.timeout,
		Transport: httpTransport,
	}

	resp, err := SendPrivacyRequest(client, r, req)
	if err != nil {
		return fail(fmt.Errorf("request failed: %w", err))
	}
	if release != nil && resp.StatusCode >= http.StatusBadRequest {
		// 错误响应不会进入流式处理器，窥读分类样本和透传正文也必须能结束。
		timeout := f.currentConfig().Streaming.ReadTimeout
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		cancel := release
		timer := time.AfterFunc(timeout, cancel)
		release = func() {
			timer.Stop()
			cancel()
		}
	}
	return resp, release, traceState, nil
}
