package usage

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"sinuo/internal/inputcomposition"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
)

// RequestRecord 请求记录
type RequestRecord struct {
	tracking.CacheWriteDurations
	PrivacyWarnings []string `json:"privacy_warnings,omitempty"`

	UpstreamWriteMs         *int64  `json:"upstream_write_ms"`          // 最终尝试写完偏移（毫秒），列表首字起点
	FirstContentMs          *int64  `json:"first_content_ms"`           // 首个内容偏移（毫秒），只写一次
	FirstTextMs             *int64  `json:"first_text_ms"`              // 首个正文偏移（毫秒），只写一次
	StreamFlowMs            *int64  `json:"stream_flow_ms"`             // data内容字节中间80%到达跨度乘10/8（毫秒）
	StopReason              *string `json:"stop_reason"`                // 上游结束原因原文
	FirstContentAt          string  `json:"first_content_at,omitempty"` // 首个内容时刻，只有热池请求才有，供生成位跑秒起算
	SessionID               string  `json:"session_id,omitempty"`
	ID                      string  `json:"id"`
	RequestID               string  `json:"request_id"`
	Timestamp               string  `json:"timestamp"`
	RequestFamily           string  `json:"request_family"`
	UserAgent               string  `json:"user_agent,omitempty"`
	Endpoint                string  `json:"endpoint"` // Claude 路由诊断兼容字段
	Model                   string  `json:"model"`
	Status                  string  `json:"status"`
	HTTPStatus              *int    `json:"http_status"`                // 无 HTTP 响应（如订阅 WS 内生成）为 null
	UpstreamFirstDispatchMs *int64  `json:"upstream_first_dispatch_ms"` // 非空表示重试次数采用联系上游新口径
	RetryCount              int     `json:"retry_count"`                // 重试次数
	FailureReason           string  `json:"failure_reason,omitempty"`   // 失败原因
	CancelReason            string  `json:"cancel_reason,omitempty"`    // 取消原因
	Path                    string  `json:"path"`                       // 规范化请求路径
	Method                  string  `json:"method"`                     // 请求方法（订阅 WS 内生成为 GET）
	RequestSource           string  `json:"request_source"`             // legacy_proxy / codex_subscription_proxy
	RequestKind             string  `json:"request_kind"`               // legacy / generation / compaction
	UsageKnown              bool    `json:"usage_known"`                // false 表示未收到用量，token 列的 0 是未知而非真实零
	CostKnown               bool    `json:"cost_known"`                 // false 表示未收到成本，cost 的 0 是未知而非真实零
	UpstreamType            string  `json:"upstream_type"`              // endpoint/account/subscription
	UpstreamSourceName      string  `json:"upstream_source_name"`       // 订阅源
	UpstreamName            string  `json:"upstream_name"`              // 账号名/端点名
	UpstreamID              int64   `json:"upstream_id"`                // 账号ID（可空）
	RouteMode               string  `json:"route_mode,omitempty"`
	RequestedEndpoint       string  `json:"requested_endpoint,omitempty"`
	EffectiveEndpoint       string  `json:"effective_endpoint,omitempty"`
	FallbackReason          string  `json:"fallback_reason,omitempty"`
	RouteDecisionAt         string  `json:"route_decision_at,omitempty"`
	FirstTokenStartAt       string  `json:"first_token_start_at,omitempty"` // 首响计时起点，只有进行中的热池请求才有，供首响位跑秒起算
	FirstTokenAt            string  `json:"first_token_at,omitempty"`       // 首个事件到达时刻，只有进行中的热池请求才有，供旧口径生成位跑秒起算
	InputTokens             int64   `json:"input_tokens"`
	OutputTokens            int64   `json:"output_tokens"`
	CacheCreationTokens     *int64  `json:"cache_creation_tokens"`    // 总缓存创建（向后兼容）
	CacheCreation5mTokens   *int64  `json:"cache_creation_5m_tokens"` // v5.0.1: 5分钟缓存
	CacheCreation1hTokens   *int64  `json:"cache_creation_1h_tokens"` // v5.0.1: 1小时缓存
	CacheReadTokens         int64   `json:"cache_read_tokens"`
	ResponseTime            int64   `json:"response_time"`
	FirstTokenMs            *int64  `json:"first_token_ms"`
	CompletionMs            *int64  `json:"completion_ms"` // 首个有效流式响应到流式完成耗时（毫秒）
	IsStreaming             bool    `json:"is_streaming"`
	Cost                    float64 `json:"cost"`

	// v6.3 模型一致性监控：一致性判定由前端派生，后端只透传原始列
	RequestModel      string `json:"request_model,omitempty"`      // 客户端原始请求模型
	UpstreamModel     string `json:"upstream_model,omitempty"`     // 最终 attempt 实际上游模型（空 = 与请求相同）
	ResponseModel     string `json:"response_model,omitempty"`     // 仅由响应解析写入
	RequestReasoning  string `json:"request_reasoning,omitempty"`  // 请求思考配置（归一化串）
	ResponseReasoning string `json:"response_reasoning,omitempty"` // 响应思考信息（归一化串）
}

// RequestListResult 请求列表结果
type RequestListResult struct {
	Requests []RequestRecord `json:"requests"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

// RequestQueryParams 请求查询参数
type RequestQueryParams struct {
	SessionMissing  bool   `json:"session_missing"`
	TargetRequestID string `json:"target_request_id"`
	SessionID       string `json:"session_id"`
	Page            int    `json:"page"`
	PageSize        int    `json:"page_size"`
	StartDate       string `json:"start_date"` // 格式：2025-12-05T00:00 或 2025-12-05T00:00:00+08:00
	EndDate         string `json:"end_date"`   // 格式：2025-12-05T23:59 或 2025-12-05T23:59:59+08:00
	Status          string `json:"status"`     // 可选：completed, failed, pending 等
	Model           string `json:"model"`      // 可选：模型名称
	RequestFamily   string `json:"request_family"`
	UpstreamName    string `json:"upstream_name"`
	SourceView      string `json:"source_view"` // 可选：endpoint/account/subscription/all，默认 endpoint
	// IncludeCompaction 可选：显式 false 时列表只保留生成口径（legacy + generation）。
	// 概览的次数指标是生成口径，跳转时收窄列表避免行数对不上；缺省承载全部落库记录。
	IncludeCompaction *bool `json:"include_compaction"`
}

// GetRequests 获取请求记录列表（热池+数据库双源查询）
// 支持筛选参数：时间范围、状态、模型等
func (api API) GetRequests(params RequestQueryParams) (RequestListResult, error) {
	d, release := api.read()
	defer release()

	if d.Tracker == nil {
		return RequestListResult{}, nil
	}

	page := params.Page
	pageSize := params.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	offset := (page - 1) * pageSize

	ctx := context.Background()

	policy, err := d.Policy()
	if err != nil {
		return RequestListResult{}, err
	}
	opts, err := resolveRequestQueryOptions(policy, params)
	if err != nil {
		return RequestListResult{}, err
	}
	opts.Limit = pageSize
	opts.Offset = offset
	if params.TargetRequestID != "" {
		page, err = d.Tracker.LocateRequestPage(ctx, opts, params.TargetRequestID, pageSize)
		if err != nil {
			return RequestListResult{}, err
		}
		opts.Offset = (page - 1) * pageSize
	}

	// 使用热池+数据库双源查询（与 HTTP API 一致）
	opts.SkipArchivedBillingBasis = true
	requests, total, err := d.Tracker.QueryRequestDetailsWithHotPool(ctx, opts)
	if err != nil {
		return RequestListResult{}, err
	}

	result := RequestListResult{
		Requests: make([]RequestRecord, 0, len(requests)),
		Page:     page,
		PageSize: pageSize,
		Total:    int(total),
	}

	for _, r := range requests {
		result.Requests = append(result.Requests, requestDetailToRecord(r))
	}

	return result, nil
}

// resolveRequestQueryOptions 请求列表与上游筛选候选共用的查询条件（不含分页）。
// 未传开始时间时查今天，未传结束时间时截至今天结束；include_compaction 显式 false 时只保留生成口径。
func resolveRequestQueryOptions(policy *timezonepolicy.Policy, params RequestQueryParams) (*tracking.QueryOptions, error) {
	if params.SessionMissing && params.SessionID != "" {
		return nil, fmt.Errorf("无会话 ID 筛选不能与会话 ID 同时使用")
	}
	startTime, endTime, err := ResolveRequestRange(policy, params.StartDate, params.EndDate)
	if err != nil {
		return nil, err
	}
	opts := &tracking.QueryOptions{
		SessionMissing: params.SessionMissing,
		SessionID:      params.SessionID,
		StartDate:      &startTime,
		EndDate:        &endTime,
		ModelName:      params.Model,
		RequestFamily:  params.RequestFamily,
		UpstreamName:   params.UpstreamName,
		UpstreamType:   SourceViewToUpstreamType(params.SourceView),
		Status:         params.Status,
		RequestKinds:   tracking.UsageMetricRequestKinds(),
	}
	if params.IncludeCompaction != nil && !*params.IncludeCompaction {
		opts.RequestKinds = tracking.GenerationMetricRequestKinds()
	}
	return opts, nil
}

// requestDetailToRecord 将 tracking.RequestDetail 映射为 Wails RequestRecord。
// 列表与生命周期详情两出口共用，字段演进天然同步。
// timezonepolicy.FormatAPI 的真实契约：零值返回空串，非零值经 FormatStorage 输出固定微秒精度 UTC ISO。
func requestDetailToRecord(r tracking.RequestDetail) RequestRecord {
	record := RequestRecord{
		PrivacyWarnings:         r.PrivacyWarnings,
		RequestID:               r.RequestID,
		Timestamp:               timezonepolicy.FormatAPI(r.StartTime),
		RequestFamily:           r.RequestFamily,
		UserAgent:               r.UserAgent,
		Endpoint:                r.EndpointName,
		Model:                   r.ModelName,
		Status:                  r.Status,
		RetryCount:              r.RetryCount,
		UpstreamFirstDispatchMs: r.UpstreamFirstDispatchMs,
		UpstreamWriteMs:         r.UpstreamWriteMs,
		FirstContentMs:          r.FirstContentMs,
		FirstTextMs:             r.FirstTextMs,
		StreamFlowMs:            r.StreamFlowMs,
		StopReason:              r.StopReason,
		FailureReason:           r.FailureReason,
		CancelReason:            r.CancelReason,
		UpstreamType:            r.UpstreamType,
		UpstreamSourceName:      r.UpstreamSourceName,
		UpstreamName:            r.UpstreamName,
		UpstreamID:              r.UpstreamID,
		RouteMode:               r.RouteMode,
		RequestedEndpoint:       r.RequestedEndpoint,
		EffectiveEndpoint:       r.EffectiveEndpoint,
		FallbackReason:          r.FallbackReason,
		Path:                    r.Path,
		Method:                  r.Method,
		RequestSource:           r.RequestSource,
		RequestKind:             r.RequestKind,
		UsageKnown:              r.UsageKnown,
		CostKnown:               r.CostKnown,
		InputTokens:             r.InputTokens,
		OutputTokens:            r.OutputTokens,
		CacheWriteDurations:     r.CacheWriteDurations,
		CacheReadTokens:         r.CacheReadTokens,
		IsStreaming:             r.IsStreaming,
		Cost:                    r.TotalCostUSD,
		RequestModel:            r.RequestModel,
		UpstreamModel:           r.UpstreamModel,
		ResponseModel:           r.ResponseModel,
		RequestReasoning:        r.RequestReasoning,
		ResponseReasoning:       r.ResponseReasoning,
		SessionID:               r.SessionID,
	}

	// 处理指针字段
	record.CacheCreationTokens, record.CacheCreation5mTokens, record.CacheCreation1hTokens = r.CacheCreationCounts()
	record.HTTPStatus = r.HTTPStatusCode
	if r.DurationMs != nil {
		record.ResponseTime = *r.DurationMs
	}
	if r.RouteDecisionAt != nil {
		record.RouteDecisionAt = timezonepolicy.FormatAPI(*r.RouteDecisionAt)
	}
	if r.FirstTokenStartAt != nil {
		record.FirstTokenStartAt = timezonepolicy.FormatAPI(*r.FirstTokenStartAt)
	}
	if r.FirstTokenAt != nil {
		record.FirstTokenAt = timezonepolicy.FormatAPI(*r.FirstTokenAt)
	}
	if r.FirstContentAt != nil {
		record.FirstContentAt = timezonepolicy.FormatAPI(*r.FirstContentAt)
	}
	record.FirstTokenMs = r.FirstTokenMs
	record.CompletionMs = r.CompletionMs
	return record
}

// RequestLifecycleDetail 请求生命周期详情（弹窗权威数据源）。
// 内容计时与首次取连接偏移同时供列表使用；思考信号与上游请求ID仅详情返回。
type RequestLifecycleDetail struct {
	OfficialRecalculation   *tracking.OfficialRecalculationAvailability `json:"official_recalculation,omitempty"`
	BillingMultipliers      *tracking.AppliedBillingMultipliers         `json:"billing_multipliers,omitempty"`
	BillingRateID           int64                                       `json:"billing_rate_id,omitempty"`
	BillingDecision         *tracking.BillingDecision                   `json:"billing_decision,omitempty"`
	FirstReasoningMs        *int64                                      `json:"first_reasoning_ms"`  // 首个可见思考偏移（毫秒），只写一次
	ReasoningHidden         *bool                                       `json:"reasoning_hidden"`    // 是否观测到不可见思考，只写一次
	UpstreamRequestID       *string                                     `json:"upstream_request_id"` // 最终尝试响应头请求ID
	Found                   bool                                        `json:"found"`
	Source                  string                                      `json:"source,omitempty"` // hot_pool | database
	Request                 *RequestRecord                              `json:"request,omitempty"`
	UpstreamWriteMs         *int64                                      `json:"upstream_write_ms,omitempty"`
	UpstreamFirstDispatchMs *int64                                      `json:"upstream_first_dispatch_ms,omitempty"`
	UpstreamDispatchMs      *int64                                      `json:"upstream_dispatch_ms,omitempty"`
	UpstreamConnMs          *int64                                      `json:"upstream_conn_ms,omitempty"`
	ScheduleSnapshotJSON    string                                      `json:"schedule_snapshot_json,omitempty"`
	InputCompositionJSON    string                                      `json:"input_composition_json,omitempty"`
	PrivacyScanJSON         string                                      `json:"privacy_scan_json,omitempty"`
	RequestRevision         int64                                       `json:"request_revision"`
	Flow                    *tracking.RequestFlow                       `json:"flow,omitempty"`
	Integrity               tracking.RequestIntegrity                   `json:"integrity"`
}

// GetRequestLifecycleDetail 获取单请求生命周期详情（桌面专用）。
// 行不存在时 Found=false；Request 为弹窗权威行数据（status/tokens/耗时/失败原因等）。
func (api API) GetRequestLifecycleDetail(requestID string) (RequestLifecycleDetail, error) {
	d, release := api.read()
	defer release()

	if d.Tracker == nil || strings.TrimSpace(requestID) == "" {
		return RequestLifecycleDetail{}, nil
	}

	data, err := d.Tracker.GetRequestLifecycleData(context.Background(), requestID)
	if err != nil {
		return RequestLifecycleDetail{}, err
	}
	if data == nil {
		return RequestLifecycleDetail{}, nil
	}

	record := requestDetailToRecord(data.Detail)
	composition := data.InputCompositionJSON
	if record.RequestFamily == "claude" || record.Path == "/v1/messages" {
		composition, err = inputcomposition.WithHistoricalMessagesWindow(composition,
			record.ResponseModel, record.UpstreamModel, record.RequestModel, record.Model)
		if err != nil {
			slog.Warn("无法解析历史输入构成", "request_id", requestID, "error", err)
			composition = data.InputCompositionJSON
		}
	}
	return RequestLifecycleDetail{
		OfficialRecalculation:   data.OfficialRecalculation,
		BillingMultipliers:      data.BillingMultipliers,
		BillingRateID:           data.Detail.BillingRateID,
		BillingDecision:         data.Detail.BillingDecision,
		FirstReasoningMs:        data.FirstReasoningMs,
		ReasoningHidden:         data.ReasoningHidden,
		UpstreamRequestID:       data.UpstreamRequestID,
		Found:                   true,
		Source:                  data.Source,
		Request:                 &record,
		UpstreamWriteMs:         data.UpstreamWriteMs,
		UpstreamFirstDispatchMs: data.UpstreamFirstDispatchMs,
		UpstreamDispatchMs:      data.UpstreamDispatchMs,
		UpstreamConnMs:          data.UpstreamConnMs,
		ScheduleSnapshotJSON:    data.ScheduleSnapshotJSON,
		InputCompositionJSON:    composition,
		PrivacyScanJSON:         data.PrivacyScanJSON,
		RequestRevision:         data.RequestRevision,
		Flow:                    data.Flow,
		Integrity:               data.Integrity,
	}, nil
}
