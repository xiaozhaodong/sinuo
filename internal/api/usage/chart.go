// chart.go - 图表数据 API
// 包含请求趋势、响应时间、端点健康状态、端点成本等图表数据

package usage

import (
	"context"
	"strings"
	"time"

	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
)

// ============================================================
// 图表数据 API
// ============================================================

// ChartDataPoint 图表数据点
type ChartDataPoint struct {
	Time      string  `json:"time"`
	Total     int64   `json:"total"`
	Success   int64   `json:"success"`
	Fail      int64   `json:"fail"`
	Avg       float64 `json:"avg"`
	Min       float64 `json:"min"`
	Max       float64 `json:"max"`
	Value     int64   `json:"value"`
	Timestamp string  `json:"timestamp"`
}

// ============================================================
// 请求趋势（按 request_logs 时间分桶）
// ============================================================

// RequestTrendQueryParams 请求趋势查询参数
type RequestTrendQueryParams struct {
	Period        string `json:"period"`     // 1h/1d/7d/30d/90d，默认 1d
	StartDate     string `json:"start_date"` // 优先于 period
	EndDate       string `json:"end_date"`   // 优先于 period
	Model         string `json:"model"`      // 可选：模型精确匹配
	RequestFamily string `json:"request_family"`
	SourceView    string `json:"source_view"` // endpoint/account/all
	UpstreamName  string `json:"upstream_name"`
}

// RequestTrendPoint 趋势数据点：一个时间桶的请求数 / 成功 / 失败。
type RequestTrendPoint struct {
	Time          string  `json:"time"` // 桶起点（UTC ISO）
	Total         int64   `json:"total"`
	Success       int64   `json:"success"`
	Fail          int64   `json:"fail"`
	AvgDurationMs float64 `json:"avg_duration_ms"`
	DurationCount int64   `json:"duration_count"`
}

// RequestTrendData 请求趋势结果
type RequestTrendData struct {
	Period      string              `json:"period"`
	Granularity string              `json:"granularity"` // minute/hour/day
	StartTime   string              `json:"start_time"`
	EndTime     string              `json:"end_time"`
	Points      []RequestTrendPoint `json:"points"`
}

func trendGranularityForPeriod(period string) tracking.TrendGranularity {
	switch period {
	case "1h":
		return tracking.TrendGranularityMinute
	case "1d":
		return tracking.TrendGranularityHour
	default:
		return tracking.TrendGranularityDay
	}
}

// GetRequestTrendData 获取请求趋势（按 request_logs 时间分桶，含热池补偿）。
// 桶边界按配置时区对齐：1h 用 5 分钟桶、1d 用小时桶、7d/30d/90d 用业务日桶。
func (api API) GetRequestTrendData(params RequestTrendQueryParams) (RequestTrendData, error) {
	d, release := api.read()
	defer release()

	result := RequestTrendData{Points: []RequestTrendPoint{}}

	policy, err := d.Policy()
	if err != nil {
		return result, err
	}

	period := strings.TrimSpace(params.Period)
	if period == "" {
		period = "1d"
	}
	startTime, endTime, normalizedPeriod, err := resolveOverviewStatsRange(policy, period, params.StartDate, params.EndDate)
	if err != nil {
		return result, err
	}
	result.Period = normalizedPeriod
	result.StartTime = timezonepolicy.FormatAPI(startTime)
	result.EndTime = timezonepolicy.FormatAPI(endTime)

	granularity := trendGranularityForPeriod(normalizedPeriod)
	result.Granularity = string(granularity)

	if d.Tracker == nil {
		return result, nil
	}

	buckets, err := tracking.BuildTrendBuckets(policy, startTime, endTime, granularity, trendMaxBuckets)
	if err != nil {
		return result, err
	}
	if len(buckets) == 0 {
		return result, nil
	}

	opts := &tracking.QueryOptions{
		StartDate:     &startTime,
		EndDate:       &endTime,
		ModelName:     params.Model,
		RequestFamily: params.RequestFamily,
		UpstreamName:  params.UpstreamName,
		UpstreamType:  SourceViewToUpstreamType(params.SourceView),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	stats, err := d.Tracker.QueryRequestTrendBuckets(ctx, opts, buckets)
	if err != nil {
		return result, err
	}

	result.Points = make([]RequestTrendPoint, 0, len(stats))
	for _, bucket := range stats {
		result.Points = append(result.Points, RequestTrendPoint{
			Time:          timezonepolicy.FormatAPI(bucket.Start),
			Total:         bucket.Total,
			Success:       bucket.Success,
			Fail:          bucket.Failed,
			AvgDurationMs: bucket.AvgDurationMs,
			DurationCount: bucket.DurationCount,
		})
	}

	return result, nil
}

// GetRequestTrendChart 保留旧 Wails 接口的进程内累计采样行为。
// Deprecated: 概览请使用 GetRequestTrendData 查询真实历史分桶。
func (api API) GetRequestTrendChart(minutes int) []ChartDataPoint {
	d, release := api.read()
	defer release()

	if d.Monitoring == nil {
		if d.Logger != nil {
			d.Logger.Warn("GetRequestTrendChart: monitoringMiddleware is nil")
		}
		return []ChartDataPoint{}
	}

	metrics := d.Monitoring.GetMetrics()
	if metrics == nil {
		if d.Logger != nil {
			d.Logger.Warn("GetRequestTrendChart: metrics is nil")
		}
		return []ChartDataPoint{}
	}

	// 直接在原始 *Metrics 上调用，而不是获取副本
	requestHistory := metrics.GetChartDataForRequestHistory(minutes)

	if d.Logger != nil {
		d.Logger.Info("📊 GetRequestTrendChart",
			"minutes", minutes,
			"history_points", len(requestHistory))
	}

	result := make([]ChartDataPoint, len(requestHistory))
	for i, point := range requestHistory {
		timestamp := timezonepolicy.FormatAPI(point.Timestamp)
		result[i] = ChartDataPoint{
			Time:      timestamp,
			Total:     point.Total,
			Success:   point.Successful,
			Fail:      point.Failed,
			Timestamp: timestamp,
		}
	}

	return result
}

// GetResponseTimeChart 获取响应时间图表数据
func (api API) GetResponseTimeChart(minutes int) []ChartDataPoint {
	d, release := api.read()
	defer release()

	if d.Monitoring == nil {
		return []ChartDataPoint{}
	}

	metrics := d.Monitoring.GetMetrics()
	responseHistory := metrics.GetChartDataForResponseTime(minutes)

	result := make([]ChartDataPoint, len(responseHistory))
	for i, point := range responseHistory {
		timestamp := timezonepolicy.FormatAPI(point.Timestamp)
		result[i] = ChartDataPoint{
			Time:      timestamp,
			Avg:       float64(point.AverageTime) / float64(time.Millisecond),
			Min:       float64(point.MinTime) / float64(time.Millisecond),
			Max:       float64(point.MaxTime) / float64(time.Millisecond),
			Timestamp: timestamp,
		}
	}

	return result
}

// GetConnectionActivityChart 获取连接活动图表数据
func (api API) GetConnectionActivityChart(minutes int) []ChartDataPoint {
	d, release := api.read()
	defer release()

	if d.Monitoring == nil {
		return []ChartDataPoint{}
	}

	// 连接活动图表使用请求历史数据
	metrics := d.Monitoring.GetMetrics()
	requestHistory := metrics.GetChartDataForRequestHistory(minutes)

	result := make([]ChartDataPoint, len(requestHistory))
	for i, point := range requestHistory {
		timestamp := timezonepolicy.FormatAPI(point.Timestamp)
		result[i] = ChartDataPoint{
			Time:      timestamp,
			Value:     point.Total, // 使用总请求数作为连接活动指标
			Timestamp: timestamp,
		}
	}

	return result
}

// ============================================================
// 端点最近连通性状态图表 API
// ============================================================

// EndpointHealthData 端点最近连通性状态数据结构
type EndpointHealthData struct {
	Healthy   int `json:"healthy"`
	Unhealthy int `json:"unhealthy"`
	Total     int `json:"total"`
}

// GetEndpointHealthChart 获取端点最近连通性状态图表数据
func (api API) GetEndpointHealthChart() EndpointHealthData {
	d, release := api.read()
	defer release()

	if d.Endpoints == nil {
		return EndpointHealthData{}
	}

	endpoints := d.Endpoints.GetAllEndpoints()

	healthyCount := 0
	unhealthyCount := 0

	for _, endpoint := range endpoints {
		status := endpoint.GetStatus()
		if status.NeverChecked {
			continue
		}
		if status.Healthy {
			healthyCount++
		} else {
			unhealthyCount++
		}
	}

	return EndpointHealthData{
		Healthy:   healthyCount,
		Unhealthy: unhealthyCount,
		Total:     len(endpoints),
	}
}

// ============================================================
// 端点成本图表 API
// ============================================================

// EndpointCostItem 端点成本数据项（用于前端图表）
type EndpointCostItem struct {
	Name          string  `json:"name"`
	RequestFamily string  `json:"request_family"`
	UpstreamType  string  `json:"upstream_type"`
	Tokens        int64   `json:"tokens"`
	Cost          float64 `json:"cost"`
}

// EndpointCostQueryParams 上游成本排行查询参数；概览页与模型调用统计传同一个时间窗口
type EndpointCostQueryParams struct {
	Period    string `json:"period"`     // 1h/1d/7d/30d，默认 1d
	StartDate string `json:"start_date"` // 优先于 period
	EndDate   string `json:"end_date"`   // 优先于 period
}

// GetEndpointCosts 获取时间窗口内各上游的 Token 与成本（概览页上游成本排行）。
// 查询失败返回错误，由前端显示错误与重试，不以空列表冒充「暂无数据」。
func (api API) GetEndpointCosts(params EndpointCostQueryParams) ([]EndpointCostItem, error) {
	d, release := api.read()
	defer release()

	result := []EndpointCostItem{}
	policy, err := d.Policy()
	if err != nil {
		return result, err
	}
	period := strings.TrimSpace(params.Period)
	if period == "" {
		period = modelUsageDefaultPeriod
	}
	startTime, endTime, _, err := resolveOverviewStatsRange(policy, period, params.StartDate, params.EndDate)
	if err != nil {
		return result, err
	}
	if d.Tracker == nil {
		return result, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	costs, err := d.Tracker.GetEndpointCostsForRange(ctx, startTime, endTime)
	if err != nil {
		return result, err
	}
	for _, cost := range costs {
		result = append(result, newEndpointCostItem(cost))
	}
	return result, nil
}

// newEndpointCostItem 转换为前端排行使用的格式：空名称与空类型给出展示兜底
func newEndpointCostItem(cost tracking.EndpointCostSummary) EndpointCostItem {
	name := cost.UpstreamName
	if name == "" {
		name = "未知上游"
	}
	upstreamType := strings.TrimSpace(cost.UpstreamType)
	if upstreamType == "" {
		upstreamType = "endpoint"
	}
	return EndpointCostItem{
		Name:          name,
		RequestFamily: cost.RequestFamily,
		UpstreamType:  upstreamType,
		Tokens:        cost.TotalTokens,
		Cost:          cost.TotalCostUSD,
	}
}
