package main

import (
	"sinuo/internal/api/oauth"
	privacyapi "sinuo/internal/api/privacy"
	"sinuo/internal/privacy"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

// GetPrivacySettings 读取全局设置与服务状态
func (a *App) GetPrivacySettings() (privacyapi.PrivacySettingsInfo, error) {
	return a.runtime.Privacy().GetPrivacySettings()
}

// UpdatePrivacySettings 按列级 patch 更新全局设置并热生效，未指定字段保持当前值。
func (a *App) UpdatePrivacySettings(input privacyapi.PrivacySettingsInput) (privacyapi.PrivacySettingsInfo, error) {
	return a.runtime.Privacy().UpdatePrivacySettings(input)
}

// ListPrivacyRules 列出全部规则
func (a *App) ListPrivacyRules() ([]privacyapi.PrivacyRuleInfo, error) {
	return a.runtime.Privacy().ListPrivacyRules()
}

// CreatePrivacyRule 新增规则（编译失败不落库）
func (a *App) CreatePrivacyRule(input privacyapi.PrivacyRuleInput) (privacyapi.PrivacyRuleInfo, error) {
	return a.runtime.Privacy().CreatePrivacyRule(input)
}

// UpdatePrivacyRule 更新规则（编译失败不落库）
func (a *App) UpdatePrivacyRule(id int64, input privacyapi.PrivacyRuleInput) (privacyapi.PrivacyRuleInfo, error) {
	return a.runtime.Privacy().UpdatePrivacyRule(id, input)
}

// DeletePrivacyRule 删除规则
func (a *App) DeletePrivacyRule(id int64) error {
	return a.runtime.Privacy().DeletePrivacyRule(id)
}

// ReorderPrivacyRules 批量更新规则优先级
func (a *App) ReorderPrivacyRules(input []privacyapi.PrivacyRuleOrderInput) error {
	return a.runtime.Privacy().ReorderPrivacyRules(input)
}

// TestPrivacyRules 测试面板：对一段文本执行当前规则（忽略全局模式）。
// 测试文本不记录日志、不写数据库。
func (a *App) TestPrivacyRules(input privacyapi.PrivacyRuleTestInput) (privacyapi.PrivacyRuleTestResult, error) {
	return a.runtime.Privacy().TestPrivacyRules(input)
}

// ListPrivacyPresets 列出内置预设
func (a *App) ListPrivacyPresets() ([]privacyapi.PrivacyPresetInfo, error) {
	return a.runtime.Privacy().ListPrivacyPresets()
}

// ImportPrivacyPreset 导入预设规则集，返回实际新增或同步更新的规则
func (a *App) ImportPrivacyPreset(presetID string) ([]privacyapi.PrivacyRuleInfo, error) {
	return a.runtime.Privacy().ImportPrivacyPreset(presetID)
}

// ExportPrivacyRules 导出设置与全部规则
func (a *App) ExportPrivacyRules() (privacyapi.PrivacyRuleExportInfo, error) {
	return a.runtime.Privacy().ExportPrivacyRules()
}

// GetPrivacyRuntimeStats 运行期命中聚合统计（不含命中原文）
func (a *App) GetPrivacyRuntimeStats() (privacyapi.PrivacyRuntimeStatsInfo, error) {
	return a.runtime.Privacy().GetPrivacyRuntimeStats()
}

// ListPrivacyExactSecrets 列出本地精确敏感值，不返回明文。
func (a *App) ListPrivacyExactSecrets() ([]privacyapi.PrivacyExactSecretInfo, error) {
	return a.runtime.Privacy().ListPrivacyExactSecrets()
}

// CreatePrivacyExactSecret 新增本地精确敏感值并热生效。
func (a *App) CreatePrivacyExactSecret(input privacyapi.PrivacyExactSecretInput) (privacyapi.PrivacyExactSecretInfo, error) {
	return a.runtime.Privacy().CreatePrivacyExactSecret(input)
}

// UpdatePrivacyExactSecret 更新本地精确敏感值；secret_value 为空时仅更新元数据。
func (a *App) UpdatePrivacyExactSecret(id int64, input privacyapi.PrivacyExactSecretInput) (privacyapi.PrivacyExactSecretInfo, error) {
	return a.runtime.Privacy().UpdatePrivacyExactSecret(id, input)
}

// DeletePrivacyExactSecret 删除单条本地精确敏感值。
func (a *App) DeletePrivacyExactSecret(id int64) error {
	return a.runtime.Privacy().DeletePrivacyExactSecret(id)
}

// ClearPrivacyExactSecrets 清空本地精确敏感值库，要求确认文案。
func (a *App) ClearPrivacyExactSecrets(confirmText string) error {
	return a.runtime.Privacy().ClearPrivacyExactSecrets(confirmText)
}

// ListPrivacySecretImportCandidates 列出端点/账号中的可导入候选，不返回明文。
func (a *App) ListPrivacySecretImportCandidates() ([]privacyapi.PrivacySecretImportCandidateInfo, error) {
	return a.runtime.Privacy().ListPrivacySecretImportCandidates()
}

// ImportPrivacySecretCandidate 从候选来源复制一份明文到本地精确敏感值库。
func (a *App) ImportPrivacySecretCandidate(input privacyapi.ImportPrivacySecretCandidateInput) (privacyapi.PrivacyExactSecretInfo, error) {
	return a.runtime.Privacy().ImportPrivacySecretCandidate(input)
}

// PreviewPrivacyConfigImport 本机解析配置并生成候选，不写库，不返回敏感值原文。
func (a *App) PreviewPrivacyConfigImport(files []privacyapi.PrivacyConfigImportFile) (privacyapi.PrivacyConfigImportPreview, error) {
	return a.runtime.Privacy().PreviewPrivacyConfigImport(files)
}

// CommitPrivacyConfigImport 事务追加选中项，并发布一次运行快照。
func (a *App) CommitPrivacyConfigImport(previewID string, candidateIDs []string) (privacyapi.PrivacyConfigImportResult, error) {
	return a.runtime.Privacy().CommitPrivacyConfigImport(previewID, candidateIDs)
}

// CancelPrivacyConfigImport 释放本次预览中的临时敏感值。
func (a *App) CancelPrivacyConfigImport(previewID string) error {
	return a.runtime.Privacy().CancelPrivacyConfigImport(previewID)
}

// ListPrivacyRestoreDictionary 分页读取当前进程的占位符、掩码和实际交付次数。
func (a *App) ListPrivacyRestoreDictionary(offset, limit int) (privacy.RestoreDictionaryPage, error) {
	return a.runtime.Privacy().ListPrivacyRestoreDictionary(offset, limit)
}

// RevealPrivacyRestoreValue 按占位符和本次驻留标识读取单项原值。
func (a *App) RevealPrivacyRestoreValue(token, entryID string) (string, error) {
	return a.runtime.Privacy().RevealPrivacyRestoreValue(token, entryID)
}

// ClearPrivacyRestoreDictionary 清空后续请求使用的内存回填字典。
func (a *App) ClearPrivacyRestoreDictionary() error {
	return a.runtime.Privacy().ClearPrivacyRestoreDictionary()
}

// ListPrivacyConfigSources 仅返回登记路径、同步状态和数量，不返回文件内容。
func (a *App) ListPrivacyConfigSources() (service.PrivacyConfigSourceState, error) {
	return a.runtime.Privacy().ListPrivacyConfigSources()
}

// SavePrivacyConfigSource 登记用户明确指定的位置；保存后由后台扫描并记录同步结果。
func (a *App) SavePrivacyConfigSource(input store.PrivacyConfigSourceRecord) (*store.PrivacyConfigSourceRecord, error) {
	return a.runtime.Privacy().SavePrivacyConfigSource(input)
}

// DeletePrivacyConfigSource 移除登记，已导入敏感值保留。
func (a *App) DeletePrivacyConfigSource(id int64) error {
	return a.runtime.Privacy().DeletePrivacyConfigSource(id)
}

// SyncPrivacyConfigSources 立即检查一个来源；id=0 表示全部启用来源。
func (a *App) SyncPrivacyConfigSources(id int64) error {
	return a.runtime.Privacy().SyncPrivacyConfigSources(id)
}

// PreviewPrivacyConfigSourceImport 预览已登记来源，只返回掩码候选，无需前端重新选文件。
func (a *App) PreviewPrivacyConfigSourceImport(sourceID int64) (privacyapi.PrivacyConfigImportPreview, error) {
	return a.runtime.Privacy().PreviewPrivacyConfigSourceImport(sourceID)
}

// GenerateChatGPTOAuthLink 生成 OpenAI OAuth 授权链接（用于手动粘贴回调URL提取 RT）。
func (a *App) GenerateChatGPTOAuthLink() (oauth.GenerateChatGPTOAuthLinkResult, error) {
	return a.runtime.OAuth().GenerateChatGPTOAuthLink()
}

// ExchangeChatGPTOAuthCallback 用回调 URL 兑换 RT。
func (a *App) ExchangeChatGPTOAuthCallback(input oauth.ExchangeChatGPTOAuthCallbackInput) (oauth.ExchangeChatGPTOAuthCallbackResult, error) {
	return a.runtime.OAuth().ExchangeChatGPTOAuthCallback(input)
}
