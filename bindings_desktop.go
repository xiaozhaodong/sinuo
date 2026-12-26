package main

import (
	"context"

	"sinuo/internal/api/claudeentry"
	"sinuo/internal/api/codexaccess"
	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
	"sinuo/internal/desktop"
	"sinuo/internal/logging"
	"sinuo/internal/migration"
	"sinuo/internal/updater"
)

// GetCodexSubscriptionProxyConfig 读取配置；不返回访问密钥。
func (a *App) GetCodexSubscriptionProxyConfig() (codexaccess.CodexSubscriptionProxyConfigInfo, error) {
	return a.runtime.CodexAccess().GetCodexSubscriptionProxyConfig()
}

// SaveCodexSubscriptionProxyConfig 保存完整配置；expectedRevision 不匹配时拒绝覆盖。
func (a *App) SaveCodexSubscriptionProxyConfig(input codexaccess.CodexSubscriptionProxyConfigInput, expectedRevision int64) (codexaccess.CodexSubscriptionProxySaveResultInfo, error) {
	return a.runtime.CodexAccess().SaveCodexSubscriptionProxyConfig(input, expectedRevision)
}

// SetCodexSubscriptionProxyEnabled 为旧调用方核对当前意图，实际启停统一进入联动预览。
func (a *App) SetCodexSubscriptionProxyEnabled(enabled bool, expectedRevision int64) (codexaccess.CodexSubscriptionProxySaveResultInfo, error) {
	return a.runtime.CodexAccess().SetCodexSubscriptionProxyEnabled(enabled, expectedRevision)
}

// RotateCodexSubscriptionProxyAccess 轮换访问密钥；旧接入地址立即失效，新明文只返回一次。
func (a *App) RotateCodexSubscriptionProxyAccess(expectedRevision int64) (codexaccess.CodexSubscriptionProxySaveResultInfo, error) {
	return a.runtime.CodexAccess().RotateCodexSubscriptionProxyAccess(expectedRevision)
}

// GetCodexSubscriptionProxyStatus 返回运行态与访问密钥配置状态。
func (a *App) GetCodexSubscriptionProxyStatus() (codexaccess.CodexSubscriptionProxyStatusInfo, error) {
	return a.runtime.CodexAccess().GetCodexSubscriptionProxyStatus()
}

// CodexClientAccess 接受操作及后端预览标识，实际补丁和历史清单由后端重新核验。
func (a *App) CodexClientAccess(ctx context.Context, in clientaccess.Input) (clientaccess.Result, error) {
	return a.runtime.CodexAccess().CodexClientAccess(ctx, in)
}

func (a *App) CodexHistory(ctx context.Context, input codexaccess.CodexHistoryAction) (codexhistory.Report, error) {
	return a.runtime.CodexAccess().CodexHistory(ctx, input)
}

// GetClaudeCodeEntryStatus 返回入口配置与运行态
func (a *App) GetClaudeCodeEntryStatus() (claudeentry.ClaudeCodeEntryInfo, error) {
	return a.runtime.ClaudeEntry().GetClaudeCodeEntryStatus()
}

// PreviewClaudeCodeAccess 预览此次启停、端口变更或单独接入操作，供页面和托盘共用。
func (a *App) PreviewClaudeCodeAccess(input claudeentry.ClaudeCodeEntryInput) (claudeentry.ClaudeCodeAccessPreview, error) {
	return a.runtime.ClaudeEntry().PreviewClaudeCodeAccess(input)
}

// SaveClaudeCodeEntrySettings 保存配置并立即应用，涉及客户端配置或切换监听时核验预览标识。
func (a *App) SaveClaudeCodeEntrySettings(input claudeentry.ClaudeCodeEntryInput) (claudeentry.ClaudeCodeEntryInfo, error) {
	return a.runtime.ClaudeEntry().SaveClaudeCodeEntrySettings(input)
}

// SetClaudeCodeEntryMode 供入口页、请求页和托盘热切换，只改已有配置里的模式。
func (a *App) SetClaudeCodeEntryMode(mode string) (claudeentry.ClaudeCodeEntryInfo, error) {
	return a.runtime.ClaudeEntry().SetClaudeCodeEntryMode(mode)
}

// GetClaudeSubscriptionRateLimit 返回当前订阅额度状态；代理未就绪时返回 null
func (a *App) GetClaudeSubscriptionRateLimit() *claudeentry.ClaudeSubscriptionRateLimitInfo {
	return a.runtime.ClaudeEntry().GetClaudeSubscriptionRateLimit()
}

// RefreshClaudeSubscriptionRateLimit 手动查询官方额度；冷却中、正在查询或没有凭据时返回错误，查询失败写在 last_error
func (a *App) RefreshClaudeSubscriptionRateLimit() (*claudeentry.ClaudeSubscriptionRateLimitInfo, error) {
	return a.runtime.ClaudeEntry().RefreshClaudeSubscriptionRateLimit()
}

// GetAppUpdateStatus 获取软件更新状态。
func (a *App) GetAppUpdateStatus() updater.AppUpdateStatus {
	return a.runtime.Updates().GetAppUpdateStatus()
}

// CheckAppUpdate 手动检查更新，返回完整状态。
func (a *App) CheckAppUpdate() (updater.AppUpdateStatus, error) {
	return a.runtime.Updates().CheckAppUpdate()
}

// SkipAppUpdateVersion 跳过当前版本；传空字符串取消跳过。
func (a *App) SkipAppUpdateVersion(version string) error {
	return a.runtime.Updates().SkipAppUpdateVersion(version)
}

// DownloadAppUpdate 只接受已签名的已知版本，后台执行下载、校验和解压。
func (a *App) DownloadAppUpdate() error {
	return a.runtime.Updates().DownloadAppUpdate()
}

// CancelAppUpdateDownload 取消下载；等待该任务结束再允许重试，防止旧回调覆盖新状态。
func (a *App) CancelAppUpdateDownload() error {
	return a.runtime.Updates().CancelAppUpdateDownload()
}

// RestartToUpdate 空 mode 空闲时直接重启；前端必须先完成用户确认。
func (a *App) RestartToUpdate(mode string) (updater.RestartToUpdateResult, error) {
	return a.runtime.Updates().RestartToUpdate(mode)
}

// CancelAppUpdateRestart 取消等待，已经开始的重启不能取消。
func (a *App) CancelAppUpdateRestart() error {
	return a.runtime.Updates().CancelAppUpdateRestart()
}

// GetSystemStatus 获取系统状态
func (a *App) GetSystemStatus() desktop.SystemStatus {
	return a.runtime.GetSystemStatus()
}

// GetConfig 获取当前配置（脱敏）
func (a *App) GetConfig() desktop.ConfigInfo {
	return a.runtime.GetConfig()
}

// GetProxyURL 获取代理 URL
func (a *App) GetProxyURL() string {
	return a.runtime.GetProxyURL()
}

// IsProxyRunning 检查代理是否运行中
func (a *App) IsProxyRunning() bool {
	return a.runtime.IsProxyRunning()
}

// GetMigrationStatus 返回启动迁移与恢复状态。迁移失败时前端只依赖此只读 API。
func (a *App) GetMigrationStatus() migration.Status {
	return a.runtime.GetMigrationStatus()
}

// RetryStartupMigration 仅重试协调器允许的幂等阶段；成功后启动此前被阻断的运行态组件。
func (a *App) RetryStartupMigration() (migration.Status, error) {
	return a.runtime.RetryStartupMigration()
}

// GetRecentLogs 获取最近的日志（初始加载）
// @param limit 获取的日志数量（默认500，最大1000）
// @return []logging.LogEntry 日志列表
func (a *App) GetRecentLogs(limit int) []logging.LogEntry {
	return a.runtime.GetRecentLogs(limit)
}

// StartLogStream 启动日志实时流
// 前端调用后，开始通过 Wails Events 推送新日志
func (a *App) StartLogStream() {
	a.runtime.StartLogStream()
}

// StopLogStream 停止日志实时流
func (a *App) StopLogStream() {
	a.runtime.StopLogStream()
}

// GetLogStreamStatus 获取日志流状态
// @return bool true=运行中, false=已停止
func (a *App) GetLogStreamStatus() bool {
	return a.runtime.GetLogStreamStatus()
}
