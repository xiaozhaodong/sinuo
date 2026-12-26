package usage

import (
	"fmt"
	"strings"
	"time"

	timezonepolicy "sinuo/internal/timezone"
)

// NormalizeSourceView 将来源筛选值归一到支持的视图。
func NormalizeSourceView(sourceView string) string {
	switch strings.ToLower(strings.TrimSpace(sourceView)) {
	case "account":
		return "account"
	case "subscription":
		return "subscription"
	case "all":
		return "all"
	default:
		// 向后兼容：未传或非法值都按 endpoint 处理
		return "endpoint"
	}
}

// SourceViewToUpstreamType 将视图映射为追踪器的上游筛选值。
func SourceViewToUpstreamType(sourceView string) string {
	switch NormalizeSourceView(sourceView) {
	case "account":
		return "account"
	case "subscription":
		return "subscription"
	case "all":
		return ""
	default:
		return "endpoint"
	}
}

// ResolveRequestRange 为列表、会话和统计补全省略的业务日边界。
func ResolveRequestRange(policy *timezonepolicy.Policy, from, to string) (time.Time, time.Time, error) {
	var startTime, endTime time.Time
	var err error

	if from != "" {
		if startTime, err = policy.ParseInput(from); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if to != "" {
		if endTime, err = policy.ParseInput(to); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if startTime.IsZero() || endTime.IsZero() {
		dayStart, dayEnd, err := policy.DayRange(policy.BusinessDate(time.Now()))
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		if startTime.IsZero() {
			startTime = dayStart
		}
		if endTime.IsZero() {
			endTime = dayEnd
		}
	}
	if !endTime.After(startTime) {
		return time.Time{}, time.Time{}, fmt.Errorf("开始时间需要早于结束时间")
	}

	return startTime, endTime, nil
}

// ResolveUsageStatsRange 解析统计查询的时间范围：显式 start/end 优先，否则按 period 计算。
// 未知 period 回退到 30 天，与 GetUsageStats 的既有口径一致。
func ResolveUsageStatsRange(policy *timezonepolicy.Policy, period, startDateStr, endDateStr string) (time.Time, time.Time, string, error) {
	var startTime, endTime time.Time
	if startDateStr != "" || endDateStr != "" {
		// 自定义区间与请求列表共用缺省边界和校验，不能把缺失的一端变成零时刻。
		start, end, err := ResolveRequestRange(policy, startDateStr, endDateStr)
		if err != nil {
			return startTime, endTime, period, err
		}
		return start, end, period, nil
	}

	endTime = time.Now()
	switch period {
	case "1h":
		startTime = endTime.Add(-1 * time.Hour)
	case "1d":
		startTime = endTime.AddDate(0, 0, -1)
	case "7d":
		startTime = endTime.AddDate(0, 0, -7)
	case "30d":
		startTime = endTime.AddDate(0, 0, -30)
	case "90d":
		startTime = endTime.AddDate(0, 0, -90)
	default:
		startTime = endTime.AddDate(0, 0, -30)
		period = "30d"
	}
	return startTime, endTime, period, nil
}
