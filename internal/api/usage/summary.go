package usage

import (
	"context"
	"time"

	"sinuo/internal/tracking"
)

// UsageSummary 使用统计摘要
type UsageSummary struct {
	TotalRequests        int64   `json:"total_requests"`          // 运行时请求数
	AllTimeTotalRequests int64   `json:"all_time_total_requests"` // 全部历史请求数（数据库）
	TodayRequests        int64   `json:"today_requests"`          // 今日请求数（数据库）
	SuccessRequests      int64   `json:"success_requests"`
	FailedRequests       int64   `json:"failed_requests"`
	TotalInputTokens     int64   `json:"total_input_tokens"`
	TotalOutputTokens    int64   `json:"total_output_tokens"`
	TotalCost            float64 `json:"total_cost"`            // 运行时成本
	TodayCost            float64 `json:"today_cost"`            // 今日成本（数据库）
	AllTimeTotalCost     float64 `json:"all_time_total_cost"`   // 全部历史成本（数据库）
	TodayTokens          int64   `json:"today_tokens"`          // 今日 tokens（数据库）
	AllTimeTotalTokens   int64   `json:"all_time_total_tokens"` // 全部历史 tokens（数据库）
}

// GetUsageSummary 获取使用统计摘要
// 当没有传递时间参数时，返回运行时统计（从内存）+ 全部历史请求总数（从数据库）
// 当传递时间参数时，返回历史数据（从数据库）
func (api API) GetUsageSummary(startTimeStr, endTimeStr string) (UsageSummary, error) {
	d, release := api.read()
	defer release()

	if startTimeStr == "" && endTimeStr == "" {
		return d.runtimeSummary()
	}

	// 传递了时间参数，从数据库查询历史数据
	if d.Tracker == nil {
		return UsageSummary{}, nil
	}

	// 解析时间范围
	var startTime, endTime time.Time
	var err error

	policy, err := d.Policy()
	if err != nil {
		return UsageSummary{}, err
	}
	if startTimeStr != "" {
		startTime, err = policy.ParseInput(startTimeStr)
		if err != nil {
			return UsageSummary{}, err
		}
	} else {
		startTime = time.Now().AddDate(0, 0, -7)
	}

	if endTimeStr != "" {
		endTime, err = policy.ParseInput(endTimeStr)
		if err != nil {
			return UsageSummary{}, err
		}
	} else {
		endTime = time.Now()
	}

	ctx := context.Background()
	summaries, err := d.Tracker.GetUsageSummary(ctx, startTime, endTime)
	if err != nil {
		return UsageSummary{}, err
	}

	// 聚合所有摘要
	result := UsageSummary{}
	for _, s := range summaries {
		result.TotalRequests += int64(s.RequestCount)
		result.SuccessRequests += int64(s.SuccessCount)
		result.FailedRequests += int64(s.ErrorCount)
		result.TotalInputTokens += s.TotalInputTokens
		result.TotalOutputTokens += s.TotalOutputTokens
		result.TotalCost += s.TotalCostUSD
	}

	return result, nil
}

// runtimeSummary 保留进程内成功和失败计数，只从核心库补齐今日及全部历史的统计。
func (d Dependencies) runtimeSummary() (UsageSummary, error) {
	if d.Monitoring == nil {
		return UsageSummary{}, nil
	}
	stats := d.Monitoring.GetMetrics().GetMetrics()
	result := UsageSummary{
		TotalRequests:     stats.TotalRequests,
		SuccessRequests:   stats.SuccessfulRequests,
		FailedRequests:    stats.FailedRequests,
		TotalInputTokens:  stats.TotalTokenUsage.InputTokens,
		TotalOutputTokens: stats.TotalTokenUsage.OutputTokens,
	}
	if d.Tracker == nil {
		return result, nil
	}
	policy, err := d.Policy()
	if err != nil {
		return UsageSummary{}, err
	}
	result.AllTimeTotalCost, result.AllTimeTotalTokens, result.AllTimeTotalRequests = d.requestLogTotals(time.Time{}, time.Time{})
	start, end, err := policy.DayRange(policy.BusinessDate(time.Now()))
	if err != nil {
		return UsageSummary{}, err
	}
	result.TodayCost, result.TodayTokens, result.TodayRequests = d.requestLogTotals(start, end)
	return result, nil
}

// requestLogTotals 沿用概览的容错行为，单次查询失败时只将对应范围的统计置零。
func (d Dependencies) requestLogTotals(start, end time.Time) (cost float64, tokens, requests int64) {
	if d.CoreDB == nil {
		return 0, 0, 0
	}
	cost, tokens, requests, err := tracking.QueryRequestLogTotals(context.Background(), d.CoreDB, start, end)
	if err != nil {
		if d.Logger != nil {
			d.Logger.Debug("查询 request_logs(all) 失败", "error", err)
		}
		return 0, 0, 0
	}
	return cost, tokens, requests
}

// TodayStats 用核心库读取业务日统计，关闭追踪后托盘仍可看到已入库的记录。
func (api API) TodayStats() (requests, failed int64, cost float64, err error) {
	d, release := api.read()
	if d.CoreDB == nil {
		release()
		return 0, 0, 0, nil
	}
	policy, err := d.Policy()
	// 宿主锁只保护依赖快照，托盘查询不阻塞配置重载或关停。
	release()
	if err != nil {
		return 0, 0, 0, err
	}
	return tracking.QueryDailyRequestStats(context.Background(), d.CoreDB, policy, time.Now())
}
