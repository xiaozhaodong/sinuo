// Package proxy - Codex 订阅代理：订阅凭据直通（HTTP）
// 创建时间: 2026-09-10
//
// 本文件只负责“客户端凭据透传”的 HTTP 转发：models、compact、search、images、
// History/Notes 与语音建连。Responses 在订阅模式下也走这里，池模式下改由
// subscription_pool.go 处理。
//
// 出站请求头一律从空集合按订阅白名单重建，客户端 Cookie / x-api-key /
// X-Forwarded-* / Origin 等在进入本文件前已被剥离；正文规范化复用旧入口的
// zstd 处理，出站长度按最终正文重新计算。
package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"sinuo/config"
	"sinuo/internal/accountauth"
	"sinuo/internal/privacy"
	"sinuo/internal/proxy/handlers"
	"sinuo/internal/reasoning"
	"sinuo/internal/service"
	"sinuo/internal/tracking"
	"sinuo/internal/transport"

	"github.com/tidwall/gjson"
)

const (
	// subscriptionResponseHeaderTimeout 出站响应头超时；流式正文不设总超时。
	subscriptionResponseHeaderTimeout = 60 * time.Second
	// subscriptionCopyBufferSize 直通复制缓冲区大小。
	subscriptionCopyBufferSize = 32 << 10
)

// subscriptionPassthrough 订阅直通转发器；出站 client 与 transport 惰性创建并复用。
type subscriptionPassthrough struct {
	observe func(SubscriptionUpstreamObservation)
	proxy   *Handler
	logger  *slog.Logger
	baseURL string

	clientOnce sync.Once
	client     *http.Client
	clientErr  error
}

// SubscriptionUpstreamObservation 仅用于订阅入口诊断。身份和凭据不会以明文离开转发层。
type SubscriptionUpstreamObservation struct {
	AccountKey, CredentialKey   [32]byte
	RequestID, Client, PlanType string
	Status                      int
	Revision                    int64
	Accepted, AuthRejection     bool
	ClientActivityOnly          bool
}

// newSubscriptionPassthrough 创建直通转发器；baseURL 固定为 ChatGPT Codex 后端。
func newSubscriptionPassthrough(proxy *Handler, logger *slog.Logger, baseURL string) *subscriptionPassthrough {
	return &subscriptionPassthrough{proxy: proxy, logger: logger, baseURL: baseURL}
}

// serve 执行一次直通转发。
func (p *subscriptionPassthrough) serve(w http.ResponseWriter, r *http.Request, route *subscriptionRoute, requestID string) {
	if route == nil {
		writeAccountPipelineError(w, http.StatusNotFound, "codex_subscription_operation_not_supported", "unsupported operation")
		return
	}
	observer := newSubscriptionTrackingObserver(nil, nil)
	if p.proxy != nil {
		observer = newSubscriptionTrackingObserver(p.proxy.usageTracker, p.proxy.eventBus)
	}
	kind, family, toolRequest := subscriptionHTTPTrackingKind(route.Kind)
	if r.Context().Err() != nil {
		return
	}
	track := observer.StartHTTP(SubscriptionHTTPStart{
		RequestID: requestID, StartedAt: time.Now(), Method: r.Method, Path: route.InternalPath,
		ClientIP: subscriptionRemoteIP(r.RemoteAddr), UserAgent: truncateSubscriptionText(r.UserAgent(), 50),
		RequestKind: kind, RequestFamily: family, IsStreaming: strings.Contains(r.Header.Get("Accept"), "text/event-stream"),
		SessionID: clientSessionID(r),
		Transport: tracking.FlowTransportHTTP,
		Origin:    tracking.FlowOriginClientRequest,
	})
	w = track.WrapDownstreamWriter(w)
	var copyOutcome string
	defer func() { track.finishDownstreamDelivery(copyOutcome) }()
	defer track.Complete(nil, "")
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		status := http.StatusUnauthorized
		track.Complete(&status, "subscription_unauthorized")
		writeAccountPipelineError(w, http.StatusUnauthorized, "codex_subscription_unauthorized",
			"missing client authorization; the Codex subscription proxy does not substitute local credentials")
		return
	}

	body, bodyErr := normalizeRequestBodyWithMetadata(w, r, p.config())
	if bodyErr != nil {
		track.Complete(&bodyErr.StatusCode, bodyErr.Code)
		p.logger.Debug(fmt.Sprintf("⚠️ [Codex 订阅代理] [%s] 请求体不可用: %s", requestID, bodyErr.Code),
			"conn_id", requestID, "kind", string(route.Kind))
		writeAccountPipelineError(w, bodyErr.StatusCode, bodyErr.Code, bodyErr.Message)
		return
	}
	// v6.3：请求模型与思考串在 start 之后才可得，补写进同一行；stream 标记与之前一致
	requestModel, requestReasoning := reasoning.ParseRequest(route.InternalPath, body.normalizedBody)
	if route.Kind == subscriptionRouteImagesEdits {
		requestModel = imageEditRequestModel(body.normalizedBody, r.Header.Get("Content-Type"), requestModel)
	}
	var streaming bool
	if family == tracking.RequestFamilyImage {
		streaming = imageAPIRequestStreamEnabled(r, body.normalizedBody)
	} else {
		streaming = strings.Contains(r.Header.Get("Accept"), "text/event-stream") || gjson.GetBytes(body.normalizedBody, "stream").Bool()
	}
	track.setRequestProfile(requestModel, requestReasoning, streaming)
	if track.active {
		track.setInputComposition(captureInput(observer.tracker, route.InternalPath, body.normalizedBody, requestModel))
	}
	privacyState := handlers.NewPrivacyRequestState(requestID)
	privacyState.SessionID = clientSessionID(r)
	privacyState.SetSummaryRecorder(track.recordPrivacySummary)
	defer privacyState.ReleaseRestore()
	r = withSubscriptionPrivacyState(r, privacyState)
	streamRequested := route.Kind == subscriptionRouteResponses && p.proxy.detectSSERequest(r, body.normalizedBody)
	r = handlers.WithPrivacyAttempt(r, streamRequested)
	filteredBody, privacyErr := applySubscriptionPrivacy(p.privacyFilter(), r, route.InternalPath, body.normalizedBody)
	if privacyErr != nil {
		if policyErr := handlers.AsPrivacyPolicyError(privacyErr); policyErr != nil {
			track.Complete(&policyErr.StatusCode, policyErr.Code)
			p.logger.Warn("⚠️ [Codex 订阅代理] 请求被隐私策略阻断",
				"conn_id", requestID, "kind", string(route.Kind), "code", policyErr.Code)
			handlers.WritePrivacyPolicyErrorResponse(w, policyErr)
			return
		}
		status := http.StatusUnprocessableEntity
		track.Complete(&status, privacy.CodeScanFailed)
		p.logger.Warn("⚠️ [Codex 订阅代理] 隐私处理失败",
			"conn_id", requestID, "kind", string(route.Kind), "code", privacy.CodeScanFailed)
		writeAccountPipelineError(w, http.StatusUnprocessableEntity, privacy.CodeScanFailed, "privacy scan failed")
		return
	}
	body.normalizedBody = filteredBody
	wireBody, outboundEncoding, bodyMode, compressionErr := p.prepareOutboundBody(route, body)
	if compressionErr != nil {
		privacyState.ReleaseRestore()
		status := http.StatusInternalServerError
		track.Complete(&status, "subscription_compression_failed")
		writeAccountPipelineError(w, status, "subscription_compression_failed", "failed to encode request body")
		return
	}
	p.logger.Debug(fmt.Sprintf("🗜️ [Codex 订阅代理] [%s] 出站正文编码: %s", requestID, bodyMode),
		"conn_id", requestID, "kind", string(route.Kind), "mode", bodyMode,
		"plaintext_bytes", len(body.normalizedBody), "wire_bytes", len(wireBody))
	track.setOutboundBytes(int64(len(wireBody)))
	traceCtx, _ := handlers.WithUpstreamTrace(r.Context(), track)
	r = r.WithContext(traceCtx)

	resp, cancel, err := p.roundTrip(r, route, wireBody, outboundEncoding)
	if err != nil {
		privacyState.ReleaseRestore()
		if reject := handlers.AsPrivacyPolicyError(err); reject != nil {
			track.Complete(&reject.StatusCode, reject.Code)
			handlers.WritePrivacyPolicyErrorResponse(w, reject)
			return
		}
		status, reason := http.StatusBadGateway, "subscription_upstream_unreachable"
		if r.Context().Err() != nil {
			status, reason = 499, "subscription_client_closed"
		} else if errors.Is(err, context.DeadlineExceeded) {
			status, reason = http.StatusGatewayTimeout, "subscription_upstream_timeout"
		}
		track.Complete(&status, reason)
		p.writeTransportError(w, r, route, requestID, err)
		return
	}
	defer cancel()
	defer resp.Body.Close()
	track.SetUpstreamResponse(resp)
	track.SetHTTPStatus(resp.StatusCode)
	p.observeUpstream(r, route, resp, requestID)
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		track.SetStreaming(true)
	}
	var capture *subscriptionResponseCapture
	var toolResponse *subscriptionToolResponse
	var responseBytes int64
	if kind != "" && resp.Body != nil {
		capture = &subscriptionResponseCapture{
			compaction: kind == tracking.RequestKindCompaction, httpStatus: resp.StatusCode,
			onResult:      track.ApplyParseResult,
			phaseObserver: track.ObserveStreamResult,
			onOutput:      func(at time.Time) { track.MarkFirstOutput(responseBytes, at) },
			onWarning: func(code string) {
				level, message := slog.LevelWarn, "⚠️ [Codex 订阅代理] 响应用量解析受限"
				if toolRequest {
					message = "[Codex 订阅代理] 响应元数据观察受限"
					// 正常图片 JSON 可能超过观察上限；格式、编码和流事件异常仍保留告警。
					if code == "subscription_response_capture_limit" {
						level = slog.LevelDebug
					}
				}
				p.logger.Log(r.Context(), level, message, "conn_id", requestID, "code", code)
			},
		}
		if toolRequest {
			toolResponse = &subscriptionToolResponse{path: route.InternalPath, track: track}
			capture.parsePayload = toolResponse.parsePayload
			capture.onResult = toolResponse.observe
			capture.onOversizedEvent = func(event string) { toolResponse.observe(toolResponse.parseEvent(event)) }
			capture.phaseObserver = nil
		}
		if path, view := handlers.ResponseRestore(resp); view != nil && route.Kind == subscriptionRouteResponses {
			deliverSubscriptionHTTP(w, r, resp, path, view, streamRequested, capture, &responseBytes, track)
			return
		}
		if encoding := strings.TrimSpace(resp.Header.Get("Content-Encoding")); encoding != "" && encoding != "identity" {
			capture.mode = "opaque"
			capture.warn("subscription_response_encoding_unsupported")
		}
		resp.Body = &subscriptionObservedBody{ReadCloser: resp.Body, capture: capture, bytes: &responseBytes, onBytes: track.MarkResponseBytes}
	}

	if requestID != "" {
		level := slog.LevelDebug
		if resp.StatusCode >= http.StatusBadRequest {
			level = slog.LevelWarn
		}
		p.logger.Log(r.Context(), level, fmt.Sprintf("📥 [Codex 订阅代理] [%s] 上游响应 %d", requestID, resp.StatusCode),
			"conn_id", requestID, "kind", string(route.Kind), "status_code", resp.StatusCode)
	}
	copyErr := p.writeResponse(w, resp)
	copyOutcome = tracking.FlowDeliveryDelivered
	if copyErr != nil {
		copyOutcome = tracking.FlowDeliveryPartialOrFailed
	}
	if capture != nil {
		// 下游可能在最后一块上写失败；由真实 EOF 或完整 Content-Length 判断上游读取是否完成。
		upstreamComplete := copyErr == nil || capture.readEOF
		if resp.ContentLength >= 0 {
			upstreamComplete = responseBytes == resp.ContentLength
		}
		if capture.mode != "json" || upstreamComplete {
			capture.Finish()
		}
	}
	if toolResponse != nil {
		toolResponse.finish(resp.StatusCode, capture.mode, copyErr, r.Context().Err())
		return
	}
	if copyErr != nil {
		track.Complete(&resp.StatusCode, "subscription_response_interrupted")
	} else if resp.StatusCode >= 400 {
		track.Complete(&resp.StatusCode, "subscription_http_error")
	} else {
		track.Complete(&resp.StatusCode, "")
	}
}

func (p *subscriptionPassthrough) observeUpstream(r *http.Request, route *subscriptionRoute, resp *http.Response, requestID string) {
	info := subscriptionRequestInfoFromContext(r.Context())
	if p.observe == nil || info == nil || info.Mode != service.CodexSubscriptionProxyModeSubscription ||
		(route.Kind != subscriptionRouteResponses && route.Kind != subscriptionRouteResponsesCompact) || resp.Request == nil {
		return
	}
	sent := resp.Request
	expected, err := url.Parse(p.baseURL + "/" + route.Operation)
	if err != nil || sent.URL == nil || sent.Method != http.MethodPost ||
		sent.URL.Scheme != expected.Scheme || !strings.EqualFold(sent.URL.Host, expected.Host) ||
		sent.URL.EscapedPath() != expected.EscapedPath() {
		return
	}
	signal := SubscriptionUpstreamObservation{RequestID: requestID, Revision: info.Revision, Client: sent.UserAgent(), Status: resp.StatusCode}
	authorization, accountHeaders := sent.Header.Values("Authorization"), sent.Header.Values("ChatGPT-Account-ID")
	if auth := strings.Fields(sent.Header.Get("Authorization")); len(authorization) == 1 && len(accountHeaders) <= 1 &&
		len(auth) == 2 && strings.EqualFold(auth[0], "Bearer") {
		// JWT 只用于归属；上层要求固定上游先接受这一凭据，才能用后续失败建议切换。
		profile := accountauth.ExtractOpenAIAccountProfileFromIDToken(auth[1])
		accountHeader := strings.TrimSpace(sent.Header.Get("ChatGPT-Account-ID"))
		if profile.ChatGPTAccountID != "" && (accountHeader == "" || accountHeader == profile.ChatGPTAccountID) {
			signal.AccountKey = sha256.Sum256([]byte(profile.ChatGPTAccountID + "\x00" + profile.ChatGPTUserID))
			signal.CredentialKey = sha256.Sum256([]byte(auth[1]))
			signal.PlanType = profile.PlanType
		}
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	isJSON := mediaType == "application/json" || (strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json"))
	signal.Accepted = resp.StatusCode >= 200 && resp.StatusCode < 300 && (isJSON || mediaType == "text/event-stream")
	signal.AuthRejection = isJSON && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden)
	p.observe(signal)
}

// prepareOutboundBody 按客户端入站压缩决定出站正文，返回正文、Content-Encoding 与摘要模式：
// 内容未变复用客户端原始 zstd 帧（reuse_original），变化后按新正文重压（recompress），
// 客户端未压缩或路由不规范化正文时明文转发（plaintext）。内容是否变化按规范化时的摘要判断，不比较切片。
func (p *subscriptionPassthrough) prepareOutboundBody(route *subscriptionRoute, body *normalizedRequestBodyMetadata) ([]byte, string, string, error) {
	if body == nil {
		return nil, "", "plaintext", nil
	}
	if !route.NormalizeBody || body.inboundContentEncoding != requestContentEncodingZstd {
		return body.normalizedBody, "", "plaintext", nil
	}
	if body.canReuseOriginalCompressed(body.normalizedBody) {
		return body.originalCompressedBody, requestContentEncodingZstd, "reuse_original", nil
	}
	compressed, err := compressNormalizedRequestBody(body, body.normalizedBody)
	if err != nil {
		return nil, "", "", err
	}
	return compressed, requestContentEncodingZstd, "recompress", nil
}

// roundTrip 构造并发送上游请求；返回的 cancel 必须由调用方执行。
func (p *subscriptionPassthrough) roundTrip(r *http.Request, route *subscriptionRoute, wireBody []byte, outboundEncoding string) (*http.Response, context.CancelFunc, error) {
	targetURL := strings.TrimSuffix(p.baseURL, "/") + "/" + route.Operation
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	ctx := r.Context()
	cancel := context.CancelFunc(func() {})
	if route.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, route.Timeout)
	}

	req, err := http.NewRequestWithContext(ctx, r.Method, targetURL, bytes.NewReader(wireBody))
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	req.Header = buildSubscriptionPassthroughHeaders(r.Header, route)
	req.Host = ""
	if outboundEncoding != "" {
		req.Header.Set("Content-Encoding", outboundEncoding)
	}
	req.ContentLength = int64(len(wireBody))

	client, err := p.httpClient()
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	resp, err := handlers.SendPrivacyRequest(client, r, req)
	if err != nil {
		cancel()
		return nil, func() {}, err
	}
	return resp, cancel, nil
}

// writeResponse 原样回传上游状态、响应头与正文（含 401/403/429 等协议语义）。
func (p *subscriptionPassthrough) writeResponse(w http.ResponseWriter, resp *http.Response) error {
	copySubscriptionResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if resp.Body == nil {
		return nil
	}
	// 正文不做改写，Content-Length 保持上游值；逐块 flush 以便 SSE 立即下行。
	writer := subscriptionFlushingWriter{w: w}
	if _, err := io.CopyBuffer(writer, resp.Body, make([]byte, subscriptionCopyBufferSize)); err != nil {
		// 下游断开或上游中断：状态与已写字节已经反映在传输层，这里只记录。
		if p.logger != nil && !errors.Is(err, context.Canceled) {
			p.logger.Debug("⚠️ [Codex 订阅代理] 直通响应复制中断", "code", "subscription_response_copy_interrupted")
		}
		return err
	}
	return nil
}

type subscriptionObservedBody struct {
	io.ReadCloser
	capture *subscriptionResponseCapture
	bytes   *int64
	onBytes func(int64)
}

func (b *subscriptionObservedBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	*b.bytes += int64(n)
	if b.onBytes != nil {
		b.onBytes(*b.bytes)
	}
	if b.capture != nil && err == io.EOF {
		b.capture.readEOF = true
	}
	if n > 0 && b.capture != nil {
		_, _ = b.capture.Write(data[:n])
	}
	return n, err
}

// writeTransportError 本地传输失败的安全错误；不泄露内部地址与错误详情。
func (p *subscriptionPassthrough) writeTransportError(w http.ResponseWriter, r *http.Request, route *subscriptionRoute, requestID string, err error) {
	if r.Context().Err() != nil {
		writeAccountPipelineError(w, 499, "codex_subscription_client_closed", "client closed the request before the upstream responded")
		return
	}
	status := http.StatusBadGateway
	code := "codex_subscription_upstream_unreachable"
	message := "failed to reach the Codex subscription upstream"
	if errors.Is(err, context.DeadlineExceeded) {
		status = http.StatusGatewayTimeout
		code = "codex_subscription_upstream_timeout"
		message = "the Codex subscription upstream did not respond in time"
	}
	p.logger.Warn(fmt.Sprintf("⚠️ [Codex 订阅代理] [%s] 直通失败: %s", requestID, code),
		"conn_id", requestID, "kind", string(route.Kind))
	writeAccountPipelineError(w, status, code, message)
}

func (p *subscriptionPassthrough) privacyFilter() handlers.PrivacyFilter {
	if p == nil || p.proxy == nil {
		return nil
	}
	return p.proxy.privacyFilter
}

// httpClient 返回直通共用 client：禁用自动压缩与总超时，只限制响应头等待。
func (p *subscriptionPassthrough) httpClient() (*http.Client, error) {
	p.clientOnce.Do(func() {
		cfg := p.config()
		if cfg == nil {
			p.clientErr = fmt.Errorf("proxy handler config is nil")
			return
		}
		httpTransport, err := transport.CreateTransport(cfg)
		if err != nil {
			p.clientErr = fmt.Errorf("failed to create subscription proxy transport: %w", err)
			return
		}
		httpTransport.DisableCompression = true
		httpTransport.ResponseHeaderTimeout = subscriptionResponseHeaderTimeout
		p.client = &http.Client{Transport: httpTransport}
	})
	return p.client, p.clientErr
}

func (p *subscriptionPassthrough) config() *config.Config {
	if p.proxy == nil {
		return nil
	}
	return p.proxy.currentConfig()
}

// subscriptionFlushingWriter 每写一块就 flush，保证 SSE 与长响应及时下行。
type subscriptionFlushingWriter struct {
	w http.ResponseWriter
}

func (f subscriptionFlushingWriter) Write(data []byte) (int, error) {
	n, err := f.w.Write(data)
	if err == nil {
		_ = http.NewResponseController(f.w).Flush()
	}
	return n, err
}

// subscriptionResponseCapture 只暂存有界事件/JSON，不保留整段流，也不改动转发正文。
// SSE 仅在此分帧，终态和元数据交给 Responses 或工具解析器解释。
type subscriptionResponseCapture struct {
	readEOF          bool
	mode             string
	pending          []byte
	parser           *TokenParser
	eventBytes       int
	skipEvent        bool
	discardLine      bool
	afterCR          bool // CR 已经结束当前行，紧随的 LF 属于同一分隔符，可跨读取块。
	eventType        string
	compaction       bool
	httpStatus       int
	onResult         func(*ParseResult)
	onOutput         func(time.Time)
	onWarning        func(string)
	phaseObserver    func(*ParseResult, int, time.Time)
	phaseReadBytes   int                               // 模式识别前的空白也计入流速总读取上限
	parsePayload     func(string, []byte) *ParseResult // 工具接口仅观察元数据，复用有界 JSON/SSE 分帧
	eventData        []byte
	onOversizedEvent func(string) // 超大工具事件只观察明确的类型与事件边界
}

const subscriptionCaptureLimit = 16 << 20

func (c *subscriptionResponseCapture) warn(code string) {
	if c.onWarning != nil {
		c.onWarning(code)
	}
}

func (c *subscriptionResponseCapture) Write(data []byte) (int, error) {
	size := len(data)
	if c.mode == "opaque" {
		return size, nil
	}
	c.phaseReadBytes += size
	if c.mode == "" {
		c.pending = append(c.pending, data...)
		prefix := bytes.TrimSpace(c.pending)
		if len(prefix) == 0 {
			c.pending = nil
			return size, nil
		}
		if prefix[0] == '{' || prefix[0] == '[' {
			c.mode = "json"
		} else if len(prefix) < 6 {
			return size, nil
		} else if bytes.HasPrefix(prefix, []byte("event:")) || bytes.HasPrefix(prefix, []byte("data:")) || prefix[0] == ':' {
			c.mode = "sse"
			data, c.pending = c.pending, nil
		} else {
			c.mode, c.pending = "opaque", nil
			c.warn("subscription_response_format_unknown")
			return size, nil
		}
	} else if c.mode == "json" {
		if len(c.pending)+len(data) > subscriptionCaptureLimit {
			c.mode, c.pending = "opaque", nil
			c.warn("subscription_response_capture_limit")
			return size, nil
		}
		c.pending = append(c.pending, data...)
	}
	if c.mode == "json" {
		// 工具 JSON 首响按首段正文到达计时，不依赖整段解析或有界缓存能否容纳图片。
		if c.parsePayload != nil && c.onOutput != nil {
			c.onOutput(time.Now())
			c.onOutput = nil
		}
		if len(c.pending) > subscriptionCaptureLimit {
			c.mode, c.pending = "opaque", nil
			c.warn("subscription_response_capture_limit")
		}
		return size, nil
	}
	if c.phaseObserver != nil {
		c.phaseObserver(nil, c.phaseReadBytes, time.Now())
		c.phaseReadBytes = 0
	}
	for len(data) > 0 {
		if c.afterCR {
			c.afterCR = false
			if data[0] == '\n' {
				data = data[1:]
				continue
			}
		}
		newline := bytes.IndexAny(data, "\r\n")
		part := data
		if newline >= 0 {
			part = data[:newline]
		}
		if c.eventBytes+len(c.pending)+len(part) > subscriptionCaptureLimit {
			if !c.skipEvent {
				c.warn("subscription_response_event_limit")
				if c.onOversizedEvent != nil && c.eventType == "" {
					// data-only 图片事件的 type 常在大图字段之前；丢弃正文前保留已读到的完整类型。
					prefix := bytes.TrimSpace(c.pending)
					if len(prefix) == 0 {
						prefix = bytes.TrimSpace(part)
					}
					if bytes.HasPrefix(prefix, []byte("data:")) {
						value := gjson.GetBytes(bytes.TrimSpace(prefix[5:]), "type")
						if value.Type == gjson.String && json.Valid([]byte(value.Raw)) {
							c.eventType = value.String()
						}
					}
				}
			}
			c.skipEvent = true
			c.discardLine = true
			c.pending = nil
		} else if !c.skipEvent {
			c.pending = append(c.pending, part...)
		}
		if c.skipEvent && len(bytes.TrimSpace(part)) > 0 {
			c.discardLine = true
		}
		if newline < 0 {
			break
		}
		if c.skipEvent {
			// 超大事件之后必须跳过到空行，不能把截断片段喂给解析器。
			if !c.discardLine && len(bytes.TrimSpace(part)) == 0 {
				// 只有到达完整事件边界才观察类型，截断的大图事件不能据此判定完成。
				if c.onOversizedEvent != nil {
					c.onOversizedEvent(c.eventType)
				}
				c.skipEvent, c.eventBytes, c.parser = false, 0, nil
				c.eventData = nil
				c.eventType = ""
			}
			c.discardLine = false
		} else {
			c.line(string(c.pending))
		}
		c.pending = nil
		c.afterCR = data[newline] == '\r'
		data = data[newline+1:]
	}
	return size, nil
}

func (c *subscriptionResponseCapture) line(line string) {
	if c.parser == nil && c.parsePayload == nil {
		c.parser = NewTokenParser()
	}
	c.eventBytes += len(line)
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "event:") {
		c.eventType = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
	} else if strings.HasPrefix(trimmed, "data:") && c.eventType == "" {
		c.eventType = responsesEventType([]byte(strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))))
	}
	var result *ParseResult
	if c.parsePayload != nil {
		if strings.HasPrefix(trimmed, "data:") {
			c.eventData = append(c.eventData, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))...)
			c.eventData = append(c.eventData, '\n')
		} else if trimmed == "" {
			result = c.parsePayload(c.eventType, c.eventData)
			c.eventData = nil
		}
	} else {
		result = c.parser.ParseSSELineV2(line)
	}
	if isFirstResponseDataLine(line) && c.onOutput != nil {
		c.onOutput(time.Now())
		c.onOutput = nil
	}
	if result != nil && c.phaseObserver != nil {
		c.phaseObserver(result, 0, time.Now())
	}
	if trimmed == "" {
		c.eventBytes, c.eventType = 0, ""
	}
	if result != nil && c.onResult != nil {
		c.onResult(result)
	}
}

func (c *subscriptionResponseCapture) Finish() {
	defer func() { c.pending, c.parser, c.eventData = nil, nil, nil }()
	if c.mode == "sse" {
		if c.skipEvent {
			return
		}
		if len(c.pending) > 0 {
			c.line(string(c.pending))
		}
		c.line("")
		return
	}
	if c.mode != "json" || !json.Valid(c.pending) {
		return
	}
	if c.parsePayload != nil {
		if c.onResult != nil {
			c.onResult(c.parsePayload("", c.pending))
		}
		return
	}
	var envelope struct {
		Type   string          `json:"type"`
		Object string          `json:"object"`
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
		Output json.RawMessage `json:"output"`
	}
	if json.Unmarshal(c.pending, &envelope) != nil {
		return
	}
	event := envelope.Type
	if len(envelope.Error) > 0 && string(envelope.Error) != "null" || c.httpStatus >= 400 {
		event = "error"
	} else if event == "" {
		switch envelope.Status {
		case "completed":
			event = "response.completed"
		case "failed":
			event = "response.failed"
		case "incomplete":
			event = "response.incomplete"
		case "cancelled", "canceled":
			event = "response.cancelled"
		default:
			if c.compaction && (envelope.Object == "response.compaction" || len(envelope.Output) > 0) {
				event = "response.completed"
			}
		}
	}
	if event != "" && c.onResult != nil {
		c.onResult(ParseResponsesEventJSON(event, c.pending))
	}
}
