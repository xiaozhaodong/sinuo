package usage

import (
	"context"
	"time"

	"sinuo/internal/tracking"
)

// UsageStatsData 使用统计数据（与 HTTP API /api/v1/usage/stats 格式一致）
type UsageStatsData struct {
	Period           string  `json:"period"`
	TotalRequests    int     `json:"total_requests"`
	SuccessRate      float64 `json:"success_rate"`
	AvgDurationMs    float64 `json:"avg_duration_ms"`
	TotalCostUSD     float64 `json:"total_cost_usd"`
	TotalTokens      int64   `json:"total_tokens"`
	FailedCount      int     `json:"failed_requests"`
	InterruptedCount int     `json:"interrupted_requests"`
}

// UsageStatsQueryParams 使用统计查询参数
type UsageStatsQueryParams struct {
	SessionMissing bool   `json:"session_missing"`
	SessionID      string `json:"session_id"`
	Period         string `json:"period"`     // 时间周期: "1h", "1d", "7d", "30d", "90d"
	StartDate      string `json:"start_date"` // 开始时间（优先于 period）
	EndDate        string `json:"end_date"`   // 结束时间（优先于 period）
	Status         string `json:"status"`     // 可选：状态筛选
	Model          string `json:"model"`      // 可选：模型筛选
	RequestFamily  string `json:"request_family"`
	UpstreamName   string `json:"upstream_name"`
	SourceView     string `json:"source_view"` // 可选：endpoint/account/subscription/all，默认 endpoint
	// IncludeCompaction 可选：请求页把列表口径一起带进来，显式传值时次数与用量两项
	// 指标使用同一种范围（true=含独立压缩，false=仅生成），保证顶部汇总与列表一致；
	// 缺省（概览快照）才按指标分别取口径。
	IncludeCompaction *bool `json:"include_compaction"`
}

// GetUsageStats 获取使用统计（与 HTTP API 格式一致）
// 支持完整筛选参数，与前端 buildQueryParams() 配合
func (api API) GetUsageStats(params UsageStatsQueryParams) (UsageStatsData, error) {
	d, release := api.read()
	defer release()

	period := params.Period
	if period == "" {
		period = "30d"
	}
	normalizedSourceView := NormalizeSourceView(params.SourceView)

	result := UsageStatsData{
		Period: period,
	}

	policy, err := d.Policy()
	if err != nil {
		return result, err
	}

	// 优先使用自定义时间范围，否则按 period 计算
	var startTime, endTime time.Time
	normalizedPeriod := period
	if params.IncludeCompaction != nil && params.StartDate == "" && params.EndDate == "" {
		// 请求页显式指定列表种类口径；完全缺省日期时也与列表一起查今天。
		// 概览未指定此标志，继续使用上面的 period 区间。
		opts, err := resolveRequestQueryOptions(policy, RequestQueryParams{})
		if err != nil {
			return result, err
		}
		startTime, endTime = *opts.StartDate, *opts.EndDate
	} else {
		startTime, endTime, normalizedPeriod, err = ResolveUsageStatsRange(policy, period, params.StartDate, params.EndDate)
		if err != nil {
			return result, err
		}
	}
	result.Period = normalizedPeriod

	// 如果有 usageTracker，使用数据库聚合 + 热池补偿，避免加载大量明细到内存。
	// 指标口径由后端统一定义，前端不传种类：同一接口混合两类指标，不能把全部字段
	// 套进同一个 kind 条件 —— 次数、成功率与生成耗时只计生成口径；Token 与成本计入
	// 独立压缩的已报告用量与可计算成本。
	if d.Tracker != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		baseOpts := &tracking.QueryOptions{
			SessionMissing: params.SessionMissing,
			SessionID:      params.SessionID,
			StartDate:      &startTime,
			EndDate:        &endTime,
			ModelName:      params.Model,
			RequestFamily:  params.RequestFamily,
			UpstreamName:   params.UpstreamName,
			UpstreamType:   SourceViewToUpstreamType(normalizedSourceView),
			Status:         params.Status,
		}
		generationKinds := tracking.GenerationMetricRequestKinds()
		usageKinds := tracking.UsageMetricRequestKinds()
		if params.IncludeCompaction != nil {
			// 请求页：列表与顶部汇总同口径，不能只改 GetRequests。
			listKinds := tracking.UsageMetricRequestKinds()
			if !*params.IncludeCompaction {
				listKinds = tracking.GenerationMetricRequestKinds()
			}
			generationKinds, usageKinds = listKinds, listKinds
		}

		generationOpts := *baseOpts
		generationOpts.RequestKinds = generationKinds
		usageOpts := *baseOpts
		usageOpts.RequestKinds = usageKinds

		generationStats, err := d.Tracker.QueryAggregatedRequestStatsWithHotPool(ctx, &generationOpts)
		if err != nil {
			return result, err
		}
		usageStats, err := d.Tracker.QueryAggregatedRequestStatsWithHotPool(ctx, &usageOpts)
		if err != nil {
			return result, err
		}

		result.TotalRequests = int(generationStats.TotalRequests)
		result.FailedCount = int(generationStats.FailedRequests)
		result.InterruptedCount = int(generationStats.InterruptedRequests)
		if generationStats.TotalRequests > 0 {
			result.SuccessRate = float64(generationStats.SuccessRequests) / float64(generationStats.TotalRequests) * 100
		}
		if generationStats.DurationCount > 0 {
			result.AvgDurationMs = float64(generationStats.TotalDurationMs) / float64(generationStats.DurationCount)
		}
		// 只有独立压缩的窗口仍返回实际 Token 与成本，不因生成次数为 0 而清零。
		result.TotalTokens = usageStats.TotalTokens
		result.TotalCostUSD = usageStats.TotalCostUSD
		return result, nil
	}

	// 无 usageTracker（异常装配）时退回运行时统计；查询失败在上方直接返回错误，
	// 不能用不含种类信息的累计值兜底过滤结果。
	return d.getUsageStatsFromRuntime(period), nil
}

// getUsageStatsFromRuntime 从运行时内存获取统计数据
func (d Dependencies) getUsageStatsFromRuntime(period string) UsageStatsData {
	result := UsageStatsData{
		Period: period,
	}

	if d.Monitoring == nil {
		return result
	}

	metrics := d.Monitoring.GetMetrics()
	if metrics == nil {
		return result
	}

	stats := metrics.GetMetrics()

	// 从运行时统计计算
	result.TotalRequests = int(stats.TotalRequests)
	result.FailedCount = int(stats.FailedRequests)

	// 计算成功率
	if stats.TotalRequests > 0 {
		result.SuccessRate = float64(stats.SuccessfulRequests) / float64(stats.TotalRequests) * 100
	}

	// 计算总 Token
	result.TotalTokens = stats.TotalTokenUsage.TotalTokens()

	// 计算平均耗时（使用 Metrics 提供的方法）
	avgResponseTime := metrics.GetAverageResponseTime()
	result.AvgDurationMs = float64(avgResponseTime.Milliseconds())

	// 运行时不计算成本
	result.TotalCostUSD = 0

	return result
}

// ============================================================
// Token 使用统计 API
// ============================================================

// TokenUsageData Token 使用数据结构
type TokenUsageData struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
}

// GetTokenUsage 获取当前 Token 使用统计（运行时内存数据）
func (api API) GetTokenUsage() TokenUsageData {
	d, release := api.read()
	defer release()

	if d.Monitoring == nil {
		return TokenUsageData{}
	}

	metrics := d.Monitoring.GetMetrics()
	if metrics == nil {
		return TokenUsageData{}
	}

	tokenStats := metrics.GetTotalTokenStats()

	return TokenUsageData{
		InputTokens:         tokenStats.InputTokens,
		OutputTokens:        tokenStats.OutputTokens,
		CacheCreationTokens: tokenStats.CacheCreationTokens,
		CacheReadTokens:     tokenStats.CacheReadTokens,
		TotalTokens:         tokenStats.TotalTokens(),
	}
}
