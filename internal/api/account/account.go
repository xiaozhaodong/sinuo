package account

import "sinuo/internal/upstream"

// UpstreamAccountInfo 上游账号信息
type UpstreamAccountInfo struct {
	ID                            int64    `json:"id"`
	ProviderType                  string   `json:"provider_type"`
	AccountName                   string   `json:"account_name"`
	CredentialRaw                 string   `json:"credential_raw"`
	CredentialRawMasked           string   `json:"credential_raw_masked"`
	HasCredential                 bool     `json:"has_credential"`
	IsActiveSelection             bool     `json:"is_active_selection"`
	IsGroupPreferred              bool     `json:"is_group_preferred"`
	BaseURL                       string   `json:"base_url"`
	ModelRewriteRules             string   `json:"model_rewrite_rules"`
	SoftFailureWindowMinutes      *int     `json:"soft_failure_window_minutes"`
	SoftFailureThreshold          *int     `json:"soft_failure_threshold"`
	EnableRequestCompression      bool     `json:"enable_request_compression"`
	StripCodexInternalMetadata    bool     `json:"strip_codex_internal_metadata"`
	CostMultiplier                float64  `json:"cost_multiplier"`
	InputCostMultiplier           float64  `json:"input_cost_multiplier"`
	OutputCostMultiplier          float64  `json:"output_cost_multiplier"`
	CacheCreationCostMultiplier   float64  `json:"cache_creation_cost_multiplier"`
	CacheCreationCostMultiplier1h float64  `json:"cache_creation_cost_multiplier_1h"`
	CacheReadCostMultiplier       float64  `json:"cache_read_cost_multiplier"`
	GroupKey                      string   `json:"group_key"`
	Priority                      int      `json:"priority"`
	Enabled                       bool     `json:"enabled"`
	State                         string   `json:"state"`
	CooldownUntil                 string   `json:"cooldown_until"`
	FailCount                     int      `json:"fail_count"`
	LastSuccessAt                 string   `json:"last_success_at"`
	LastError                     string   `json:"last_error"`
	PlanType                      string   `json:"plan_type"`
	ChatGPTAccountID              string   `json:"chatgpt_account_id"`
	ChatGPTUserID                 string   `json:"chatgpt_user_id"`
	OrganizationID                string   `json:"organization_id"`
	Quota5HUsedPercent            *float64 `json:"quota_5h_used_percent,omitempty"`
	Quota5HResetAt                string   `json:"quota_5h_reset_at"`
	QuotaWeeklyUsedPercent        *float64 `json:"quota_weekly_used_percent,omitempty"`
	QuotaWeeklyResetAt            string   `json:"quota_weekly_reset_at"`
	QuotaStatus                   string   `json:"quota_status"`
	QuotaRefreshedAt              string   `json:"quota_refreshed_at"`
	Fingerprint                   string   `json:"fingerprint"`
	CreatedAt                     string   `json:"created_at"`
	UpdatedAt                     string   `json:"updated_at"`
}

// CreateUpstreamAccountInput 创建/更新账号输入
type CreateUpstreamAccountInput struct {
	ProviderType                  string  `json:"provider_type"`
	AccountName                   string  `json:"account_name"`
	CredentialRaw                 string  `json:"credential_raw"`
	BaseURL                       string  `json:"base_url"`
	ModelRewriteRules             string  `json:"model_rewrite_rules"`
	SoftFailureWindowMinutes      *int    `json:"soft_failure_window_minutes"`
	SoftFailureThreshold          *int    `json:"soft_failure_threshold"`
	EnableRequestCompression      bool    `json:"enable_request_compression"`
	StripCodexInternalMetadata    *bool   `json:"strip_codex_internal_metadata,omitempty"`
	CostMultiplier                float64 `json:"cost_multiplier"`
	InputCostMultiplier           float64 `json:"input_cost_multiplier"`
	OutputCostMultiplier          float64 `json:"output_cost_multiplier"`
	CacheCreationCostMultiplier   float64 `json:"cache_creation_cost_multiplier"`
	CacheCreationCostMultiplier1h float64 `json:"cache_creation_cost_multiplier_1h"`
	CacheReadCostMultiplier       float64 `json:"cache_read_cost_multiplier"`
	GroupKey                      string  `json:"group_key"`
	Priority                      int     `json:"priority"`
	Enabled                       bool    `json:"enabled"`
}

// TestUpstreamAccountResult 测试连通性结果
type TestUpstreamAccountResult struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// UpstreamAccountCredentialInfo 单账号显式查看凭据响应。
type UpstreamAccountCredentialInfo struct {
	ID                  int64  `json:"id"`
	CredentialRaw       string `json:"credential_raw"`
	CredentialRawMasked string `json:"credential_raw_masked"`
	HasCredential       bool   `json:"has_credential"`
}

// RefreshUpstreamAccountProfileResult 刷新账号画像结果
type RefreshUpstreamAccountProfileResult struct {
	Success     bool   `json:"success"`
	Message     string `json:"message"`
	QuotaStatus string `json:"quota_status,omitempty"`
}

// MoveUpstreamAccountToTierResult 手动主备切换结果。
type MoveUpstreamAccountToTierResult struct {
	Success bool   `json:"success"`
	Changed bool   `json:"changed"`
	Message string `json:"message"`
}

// SwapUpstreamAccountGroupsResult 调度编排整组交换结果。
type SwapUpstreamAccountGroupsResult struct {
	Success bool   `json:"success"`
	Changed bool   `json:"changed"`
	Message string `json:"message"`
}

// SetGroupActiveAccountResult 调度编排中的组内首选账号设置结果。
type SetGroupActiveAccountResult struct {
	Success bool   `json:"success"`
	Changed bool   `json:"changed"`
	Message string `json:"message"`
}

// PinUpstreamAccountSelectionResult 固定具体账号选择结果。
type PinUpstreamAccountSelectionResult struct {
	Success bool   `json:"success"`
	Changed bool   `json:"changed"`
	Message string `json:"message"`
}

// EnableAutomaticAccountSelectionResult 启用编排自动选择结果。
type EnableAutomaticAccountSelectionResult struct {
	Success bool   `json:"success"`
	Changed bool   `json:"changed"`
	Message string `json:"message"`
}

// AccountScheduleCandidateDecisionInfo 最近一次调度候选账号决策信息
type AccountScheduleCandidateDecisionInfo struct {
	AccountID               int64    `json:"account_id"`
	AccountName             string   `json:"account_name"`
	ProviderType            string   `json:"provider_type"`
	Priority                int      `json:"priority"`
	TierIndex               int      `json:"tier_index"`
	TierLabel               string   `json:"tier_label"`
	QuotaStatus             string   `json:"quota_status"`
	EffectiveQuotaRemaining *float64 `json:"effective_quota_remaining,omitempty"`
	FailCount               int      `json:"fail_count"`
	LastSuccessAt           string   `json:"last_success_at"`
	Decision                string   `json:"decision"`
	Reason                  string   `json:"reason"`
	ReasonDetail            string   `json:"reason_detail"`
	RuntimeOutcome          string   `json:"runtime_outcome,omitempty"`
	RuntimeError            string   `json:"runtime_error,omitempty"`
}

// LatestAccountScheduleSnapshotInfo 最近一次调度快照信息
type LatestAccountScheduleSnapshotInfo struct {
	HasSnapshot             bool                                   `json:"has_snapshot"`
	RequestID               string                                 `json:"request_id,omitempty"`
	CapturedAt              string                                 `json:"captured_at"`
	UpdatedAt               string                                 `json:"updated_at"`
	RequestPath             string                                 `json:"request_path"`
	SelectedPriority        int                                    `json:"selected_priority"`
	SelectedTierIndex       int                                    `json:"selected_tier_index"`
	SelectedTierLabel       string                                 `json:"selected_tier_label"`
	DegradedToLowerPriority bool                                   `json:"degraded_to_lower_priority"`
	SelectedAccountID       int64                                  `json:"selected_account_id"`
	SelectedAccountName     string                                 `json:"selected_account_name"`
	FinalOutcome            string                                 `json:"final_outcome"`
	FinalError              string                                 `json:"final_error"`
	Summary                 string                                 `json:"summary"`
	RequestModel            string                                 `json:"request_model,omitempty"`
	ModelRoutingFamily      string                                 `json:"model_routing_family,omitempty"`
	ModelRoutingVersion     int64                                  `json:"model_routing_version,omitempty"`
	RouteScopeKind          string                                 `json:"route_scope_kind,omitempty"`
	RouteScopeGroupID       int64                                  `json:"route_scope_group_id,omitempty"`
	RouteScopeGroupName     string                                 `json:"route_scope_group_name,omitempty"`
	RouteMode               string                                 `json:"route_mode,omitempty"`
	RouteTargetAccountID    int64                                  `json:"route_target_account_id,omitempty"`
	Candidates              []AccountScheduleCandidateDecisionInfo `json:"candidates"`
}

// PreviewUpstreamAccountDeleteImpact 预览删除账号对 Codex 模型路由及全局固定状态的影响。
func (api API) PreviewUpstreamAccountDeleteImpact(id int64) (upstream.UpstreamDeleteImpactInfo, error) {
	return api.snapshot().PreviewUpstreamAccountDeleteImpact(id)
}

// DeleteUpstreamAccount 删除账号，存在模型路由引用时拒绝删除。
func (api API) DeleteUpstreamAccount(id int64) error {
	return api.snapshot().DeleteUpstreamAccount(id)
}

// DeleteUpstreamAccountWithUnbind 校验预览指纹后，在同一事务内解除模型路由绑定并删除账号。
func (api API) DeleteUpstreamAccountWithUnbind(id int64, expectedImpactToken string) (upstream.UpstreamDeleteResult, error) {
	return api.snapshot().DeleteUpstreamAccountWithUnbind(id, expectedImpactToken)
}
