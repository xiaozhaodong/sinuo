package main

import "sinuo/internal/api/usage"

// GetUsageHeatmap 查询近一年用量；独立于概览短时间范围快照，不写入 summary 缓存。
func (a *App) GetUsageHeatmap(params usage.UsageHeatmapQueryParams) (usage.UsageHeatmapData, error) {
	return a.runtime.Usage().GetUsageHeatmap(params)
}

// GetRequestTrendData 获取请求趋势（按 request_logs 时间分桶，含热池补偿）。
// 桶边界按配置时区对齐：1h 用 5 分钟桶、1d 用小时桶、7d/30d/90d 用业务日桶。
func (a *App) GetRequestTrendData(params usage.RequestTrendQueryParams) (usage.RequestTrendData, error) {
	return a.runtime.Usage().GetRequestTrendData(params)
}

// GetRequestTrendChart 保留旧 Wails 接口的进程内累计采样行为。
// Deprecated: 概览请使用 GetRequestTrendData 查询真实历史分桶。
func (a *App) GetRequestTrendChart(minutes int) []usage.ChartDataPoint {
	return a.runtime.Usage().GetRequestTrendChart(minutes)
}

// GetResponseTimeChart 获取响应时间图表数据
func (a *App) GetResponseTimeChart(minutes int) []usage.ChartDataPoint {
	return a.runtime.Usage().GetResponseTimeChart(minutes)
}

// GetConnectionActivityChart 获取连接活动图表数据
func (a *App) GetConnectionActivityChart(minutes int) []usage.ChartDataPoint {
	return a.runtime.Usage().GetConnectionActivityChart(minutes)
}

// GetEndpointHealthChart 获取端点最近连通性状态图表数据
func (a *App) GetEndpointHealthChart() usage.EndpointHealthData {
	return a.runtime.Usage().GetEndpointHealthChart()
}

// GetEndpointCosts 获取时间窗口内各上游的 Token 与成本（概览页上游成本排行）。
// 查询失败返回错误，由前端显示错误与重试，不以空列表冒充「暂无数据」。
func (a *App) GetEndpointCosts(params usage.EndpointCostQueryParams) ([]usage.EndpointCostItem, error) {
	return a.runtime.Usage().GetEndpointCosts(params)
}

// GetModelUsageStats 获取模型维度调用统计（概览页模型调用表与 Token 分布）。
// 指标口径由后端统一定义：次数、成功率与生成耗时只计生成口径（legacy + generation），
// Token 与成本含独立压缩（legacy + generation + compaction）；压缩专用模型保留
// 0 次调用行，不因次数为 0 丢行。
// 汇总字段覆盖全部模型，Rows 只保留请求数最高的 Limit 个。
func (a *App) GetModelUsageStats(params usage.ModelUsageQueryParams) (usage.ModelUsageStatsData, error) {
	return a.runtime.Usage().GetModelUsageStats(params)
}

// GetUsageSummary 获取使用统计摘要
// 当没有传递时间参数时，返回运行时统计（从内存）+ 全部历史请求总数（从数据库）
// 当传递时间参数时，返回历史数据（从数据库）
func (a *App) GetUsageSummary(startTimeStr, endTimeStr string) (usage.UsageSummary, error) {
	return a.runtime.Usage().GetUsageSummary(startTimeStr, endTimeStr)
}

// GetRequests 获取请求记录列表（热池+数据库双源查询）
// 支持筛选参数：时间范围、状态、模型等
func (a *App) GetRequests(params usage.RequestQueryParams) (usage.RequestListResult, error) {
	return a.runtime.Usage().GetRequests(params)
}

// GetRequestLifecycleDetail 获取单请求生命周期详情（桌面专用）。
// 行不存在时 Found=false；Request 为弹窗权威行数据（status/tokens/耗时/失败原因等）。
func (a *App) GetRequestLifecycleDetail(requestID string) (usage.RequestLifecycleDetail, error) {
	return a.runtime.Usage().GetRequestLifecycleDetail(requestID)
}

// GetUsageStats 获取使用统计（与 HTTP API 格式一致）
// 支持完整筛选参数，与前端 buildQueryParams() 配合
func (a *App) GetUsageStats(params usage.UsageStatsQueryParams) (usage.UsageStatsData, error) {
	return a.runtime.Usage().GetUsageStats(params)
}

// GetTokenUsage 获取当前 Token 使用统计（运行时内存数据）
func (a *App) GetTokenUsage() usage.TokenUsageData {
	return a.runtime.Usage().GetTokenUsage()
}

// GetRequestSessions 获取完整筛选集的会话排行（仅桌面端）。
func (a *App) GetRequestSessions(params usage.RequestSessionQueryParams) (usage.RequestSessionResult, error) {
	return a.runtime.Usage().GetRequestSessions(params)
}

// GetRequestSessionTrend 获取有界走势，selectedID 为空时默认选中全范围最大输入突增。
func (a *App) GetRequestSessionTrend(params usage.RequestQueryParams, selectedID string, page int) (usage.RequestSessionTrend, error) {
	return a.runtime.Usage().GetRequestSessionTrend(params, selectedID, page)
}

// GetRequestUpstreamOptions 返回请求页上游筛选候选。
// 参数与 GetRequests 相同，但只按时间范围、请求族、来源与种类收窄，忽略分页与上游 / 模型 / 状态 / 会话筛选：
// 候选若跟着当前页或当前选中的上游走，选中一个上游后就切不到别的上游。
func (a *App) GetRequestUpstreamOptions(params usage.RequestQueryParams) ([]usage.RequestUpstreamOption, error) {
	return a.runtime.Usage().GetRequestUpstreamOptions(params)
}
