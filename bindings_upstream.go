package main

import (
	accountapi "sinuo/internal/api/account"
	endpointapi "sinuo/internal/api/endpoint"
	"sinuo/internal/api/routing"
	"sinuo/internal/upstream"
)

// GetUpstreamAccounts 获取账号列表
func (a *App) GetUpstreamAccounts() ([]accountapi.UpstreamAccountInfo, error) {
	return a.runtime.Accounts().GetUpstreamAccounts()
}

// GetUpstreamAccountCredential 显式读取单个账号的完整凭据。
func (a *App) GetUpstreamAccountCredential(id int64) (accountapi.UpstreamAccountCredentialInfo, error) {
	return a.runtime.Accounts().GetUpstreamAccountCredential(id)
}

// GetLatestAccountScheduleSnapshot 获取最近一次账号池调度快照
func (a *App) GetLatestAccountScheduleSnapshot() (accountapi.LatestAccountScheduleSnapshotInfo, error) {
	return a.runtime.Accounts().GetLatestAccountScheduleSnapshot()
}

// MoveUpstreamAccountToTier 将账号切到主组/备组。
func (a *App) MoveUpstreamAccountToTier(id int64, targetTier string) (accountapi.MoveUpstreamAccountToTierResult, error) {
	return a.runtime.Accounts().MoveUpstreamAccountToTier(id, targetTier)
}

// SwapUpstreamAccountGroups 调度编排中的整组交换。
func (a *App) SwapUpstreamAccountGroups(sourceGroup, targetGroup string) (accountapi.SwapUpstreamAccountGroupsResult, error) {
	return a.runtime.Accounts().SwapUpstreamAccountGroups(sourceGroup, targetGroup)
}

// SetGroupActiveAccount 设置某个组的首选活跃账号，仅在该组被命中时优先生效。
func (a *App) SetGroupActiveAccount(groupKey string, id int64) (accountapi.SetGroupActiveAccountResult, error) {
	return a.runtime.Accounts().SetGroupActiveAccount(groupKey, id)
}

// PinUpstreamAccountSelection 固定具体账号，直到其严格不可用。
func (a *App) PinUpstreamAccountSelection(id int64) (accountapi.PinUpstreamAccountSelectionResult, error) {
	return a.runtime.Accounts().PinUpstreamAccountSelection(id)
}

// EnableAutomaticAccountSelection 清除全局固定账号，恢复按编排自动调度。
func (a *App) EnableAutomaticAccountSelection() (accountapi.EnableAutomaticAccountSelectionResult, error) {
	return a.runtime.Accounts().EnableAutomaticAccountSelection()
}

// RefreshUpstreamAccountProfile 刷新账号画像与 quota 信息
func (a *App) RefreshUpstreamAccountProfile(id int64) (accountapi.RefreshUpstreamAccountProfileResult, error) {
	return a.runtime.Accounts().RefreshUpstreamAccountProfile(id)
}

// CreateUpstreamAccount 创建账号
func (a *App) CreateUpstreamAccount(input accountapi.CreateUpstreamAccountInput) error {
	return a.runtime.Accounts().CreateUpstreamAccount(input)
}

// UpdateUpstreamAccount 更新账号
func (a *App) UpdateUpstreamAccount(id int64, input accountapi.CreateUpstreamAccountInput) error {
	return a.runtime.Accounts().UpdateUpstreamAccount(id, input)
}

// PreviewUpstreamAccountDeleteImpact 预览删除账号对 Codex 模型路由及全局固定状态的影响。
func (a *App) PreviewUpstreamAccountDeleteImpact(id int64) (upstream.UpstreamDeleteImpactInfo, error) {
	return a.runtime.Accounts().PreviewUpstreamAccountDeleteImpact(id)
}

// DeleteUpstreamAccount 删除账号（存在模型路由引用时拒绝，保持向后兼容）
func (a *App) DeleteUpstreamAccount(id int64) error {
	return a.runtime.Accounts().DeleteUpstreamAccount(id)
}

// DeleteUpstreamAccountWithUnbind 校验预览指纹后，在同一 SQLite 事务内解除 Codex 模型路由绑定并删除账号。
// 若预览后影响清单已变化，不执行任何写入，返回 Stale=true 及最新影响清单供用户再次确认。
func (a *App) DeleteUpstreamAccountWithUnbind(id int64, expectedImpactToken string) (upstream.UpstreamDeleteResult, error) {
	return a.runtime.Accounts().DeleteUpstreamAccountWithUnbind(id, expectedImpactToken)
}

// ToggleUpstreamAccount 启停账号
func (a *App) ToggleUpstreamAccount(id int64, enabled bool) error {
	return a.runtime.Accounts().ToggleUpstreamAccount(id, enabled)
}

// ClearUpstreamAccountCooldown 手动解除账号临时故障冷却。
func (a *App) ClearUpstreamAccountCooldown(id int64) error {
	return a.runtime.Accounts().ClearUpstreamAccountCooldown(id)
}

// TestUpstreamAccount 测试账号连通性
func (a *App) TestUpstreamAccount(id int64) (accountapi.TestUpstreamAccountResult, error) {
	return a.runtime.Accounts().TestUpstreamAccount(id)
}

// GetEndpoints 获取所有端点状态
func (a *App) GetEndpoints() []endpointapi.EndpointInfo {
	return a.runtime.Endpoints().GetEndpoints()
}

// GetLatestEndpointScheduleSnapshot 获取最近一次端点调度快照（Phase 5 观测 API）。
func (a *App) GetLatestEndpointScheduleSnapshot() (endpointapi.LatestEndpointScheduleSnapshotInfo, error) {
	return a.runtime.Endpoints().GetLatestEndpointScheduleSnapshot()
}

// SetEndpointPriority 设置端点优先级
func (a *App) SetEndpointPriority(name string, priority int) error {
	return a.runtime.Endpoints().SetEndpointPriority(name, priority)
}

// TriggerHealthCheck 手动触发连通性测试
// 为兼容既有前端绑定，保留原函数名。
func (a *App) TriggerHealthCheck(name string) error {
	return a.runtime.Endpoints().TriggerHealthCheck(name)
}

// BatchHealthCheckAll 批量检查所有端点的连通性状态
func (a *App) BatchHealthCheckAll() endpointapi.BatchHealthCheckResult {
	return a.runtime.Endpoints().BatchHealthCheckAll()
}

// SetEndpointAvailability 设置端点硬启用状态；false 时任何路由模式都不可使用（D7）
func (a *App) SetEndpointAvailability(name string, enabled bool) error {
	return a.runtime.Endpoints().SetEndpointAvailability(name, enabled)
}

// SetEndpointAutoSchedule 设置端点是否参与自动调度（D6）；
// 关闭后 Auto 模式不自动选择，但仍可手动优选或固定使用
func (a *App) SetEndpointAutoSchedule(name string, enabled bool) error {
	return a.runtime.Endpoints().SetEndpointAutoSchedule(name, enabled)
}

// ClearEndpointCooldown 手动解除端点冷却：推进故障 epoch、清内存冷却与软失败计数，
// 并同步事务化写入持久化 tombstone。仅当落库成功才报告成功；
// 落库失败置位 pending 标记并推送更新，前端保留稳定重试入口。
func (a *App) ClearEndpointCooldown(name string) error {
	return a.runtime.Endpoints().ClearEndpointCooldown(name)
}

// GetEndpointStorageStatus 获取端点存储状态
func (a *App) GetEndpointStorageStatus() endpointapi.EndpointStorageStatus {
	return a.runtime.Endpoints().GetEndpointStorageStatus()
}

// GetEndpointRecords 获取所有端点记录（SQLite 存储）
func (a *App) GetEndpointRecords() ([]endpointapi.EndpointRecordInfo, error) {
	return a.runtime.Endpoints().GetEndpointRecords()
}

// GetEndpointRecord 获取单个端点详情
func (a *App) GetEndpointRecord(name string) (endpointapi.EndpointRecordInfo, error) {
	return a.runtime.Endpoints().GetEndpointRecord(name)
}

// CreateEndpointRecord 创建新端点
func (a *App) CreateEndpointRecord(input endpointapi.CreateEndpointInput) error {
	return a.runtime.Endpoints().CreateEndpointRecord(input)
}

// UpdateEndpointRecord 更新端点
func (a *App) UpdateEndpointRecord(name string, input endpointapi.CreateEndpointInput) error {
	return a.runtime.Endpoints().UpdateEndpointRecord(name, input)
}

// PreviewEndpointDeleteImpact 预览删除端点对 Claude 模型路由及全局手动路由的影响。
func (a *App) PreviewEndpointDeleteImpact(name string) (upstream.UpstreamDeleteImpactInfo, error) {
	return a.runtime.Endpoints().PreviewEndpointDeleteImpact(name)
}

// DeleteEndpointRecord 删除端点（存在模型路由引用时拒绝，保持向后兼容）
func (a *App) DeleteEndpointRecord(name string) error {
	return a.runtime.Endpoints().DeleteEndpointRecord(name)
}

// DeleteEndpointRecordWithUnbind 校验预览指纹后，在同一 SQLite 事务内解除 Claude 模型路由绑定并删除端点。
// 若预览后影响清单已变化，不执行任何写入，返回 Stale=true 及最新影响清单供用户再次确认。
func (a *App) DeleteEndpointRecordWithUnbind(name string, expectedImpactToken string) (upstream.UpstreamDeleteResult, error) {
	return a.runtime.Endpoints().DeleteEndpointRecordWithUnbind(name, expectedImpactToken)
}

func (a *App) GetClaudeRoutingState() (routing.ClaudeRoutingState, error) {
	return a.runtime.Routing().GetClaudeRoutingState()
}

func (a *App) SetClaudeRoutingOverride(input routing.SetClaudeRoutingOverrideInput) (routing.ClaudeRoutingState, error) {
	return a.runtime.Routing().SetClaudeRoutingOverride(input)
}

func (a *App) ClearClaudeRoutingOverride() (routing.ClaudeRoutingState, error) {
	return a.runtime.Routing().ClearClaudeRoutingOverride()
}

func (a *App) ClearNegativeHitCache(endpointName string) error {
	return a.runtime.Routing().ClearNegativeHitCache(endpointName)
}

func (a *App) GetModelRoutingSettings() (routing.ModelRoutingSettingsInfo, error) {
	return a.runtime.Routing().GetModelRoutingSettings()
}

func (a *App) UpdateModelRoutingSettings(input routing.UpdateModelRoutingSettingsInput) (routing.ModelRoutingSettingsInfo, error) {
	return a.runtime.Routing().UpdateModelRoutingSettings(input)
}

func (a *App) ListModelRouteBindings() ([]routing.ModelRouteBindingInfo, error) {
	return a.runtime.Routing().ListModelRouteBindings()
}

func (a *App) CreateModelRouteBinding(input routing.ModelRouteBindingInput) (routing.ModelRouteBindingInfo, error) {
	return a.runtime.Routing().CreateModelRouteBinding(input)
}

func (a *App) UpdateModelRouteBinding(assignmentID int64, input routing.ModelRouteBindingInput) error {
	return a.runtime.Routing().UpdateModelRouteBinding(assignmentID, input)
}

func (a *App) DeleteModelRouteBinding(assignmentID int64) error {
	return a.runtime.Routing().DeleteModelRouteBinding(assignmentID)
}

func (a *App) ListCodexModelRouteBindings() ([]routing.CodexModelRouteBindingInfo, error) {
	return a.runtime.Routing().ListCodexModelRouteBindings()
}

func (a *App) CreateCodexModelRouteBinding(input routing.CodexModelRouteBindingInput) (routing.CodexModelRouteBindingInfo, error) {
	return a.runtime.Routing().CreateCodexModelRouteBinding(input)
}

func (a *App) DeleteCodexModelRouteBinding(assignmentID int64) error {
	return a.runtime.Routing().DeleteCodexModelRouteBinding(assignmentID)
}

func (a *App) UpdateCodexModelRouteBinding(assignmentID int64, input routing.CodexModelRouteBindingInput) error {
	return a.runtime.Routing().UpdateCodexModelRouteBinding(assignmentID, input)
}

func (a *App) TestModelRouting(input routing.ModelRoutingTestInput) (routing.ModelRoutingTestResult, error) {
	return a.runtime.Routing().TestModelRouting(input)
}

func (a *App) TestCodexModelRouting(input routing.CodexModelRoutingTestInput) (routing.CodexModelRoutingTestResult, error) {
	return a.runtime.Routing().TestCodexModelRouting(input)
}
