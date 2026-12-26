package endpoint

import (
	"context"
	"fmt"
	"strings"
	"time"

	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/upstream"
	"sinuo/internal/utils"
)

// ============================================================
// v5.0+ 端点存储管理 API (SQLite)
// ============================================================
// 这些 API 仅在 endpoints_storage.type 为 "sqlite" 时可用
// 提供端点的增删改查功能

// EndpointRecordInfo 端点记录信息（给前端用的结构体）
type EndpointRecordInfo struct {
	ID                            int64             `json:"id"`
	Name                          string            `json:"name"`
	URL                           string            `json:"url"`
	TokenMasked                   string            `json:"token_masked"` // 脱敏后的 Token（列表展示用）
	ApiKeyMasked                  string            `json:"api_key_masked"`
	Headers                       map[string]string `json:"headers"`
	Priority                      int               `json:"priority"`
	FailoverEnabled               bool              `json:"failover_enabled"`
	CooldownSeconds               *int              `json:"cooldown_seconds"`
	TimeoutSeconds                int               `json:"timeout_seconds"`
	SupportsCountTokens           bool              `json:"supports_count_tokens"`
	ModelRewriteRules             string            `json:"model_rewrite_rules"`
	SoftFailureWindowMinutes      *int              `json:"soft_failure_window_minutes"`
	SoftFailureThreshold          *int              `json:"soft_failure_threshold"`
	CostMultiplier                float64           `json:"cost_multiplier"`
	InputCostMultiplier           float64           `json:"input_cost_multiplier"`
	OutputCostMultiplier          float64           `json:"output_cost_multiplier"`
	CacheCreationCostMultiplier   float64           `json:"cache_creation_cost_multiplier"`
	CacheCreationCostMultiplier1h float64           `json:"cache_creation_cost_multiplier_1h"`
	CacheReadCostMultiplier       float64           `json:"cache_read_cost_multiplier"`
	AvailabilityEnabled           bool              `json:"availability_enabled"` // v8 硬启用状态
	CreatedAt                     string            `json:"created_at"`
	UpdatedAt                     string            `json:"updated_at"`
	// 运行时健康状态
	Healthy        bool    `json:"healthy"`
	NeverChecked   bool    `json:"never_checked"`
	LastCheck      string  `json:"last_check"` // 最近连通性测试时间
	ResponseTimeMs float64 `json:"response_time_ms"`
	// 冷却状态（请求级故障转移）
	InCooldown     bool   `json:"in_cooldown"`     // 是否处于冷却中
	CooldownUntil  string `json:"cooldown_until"`  // 冷却截止时间
	CooldownReason string `json:"cooldown_reason"` // 冷却原因
	// 手动解除冷却的持久化未完成标记（落库失败后置位，前端保留重试入口）
	CooldownPersistPending bool `json:"cooldown_persist_pending"`
}

// CreateEndpointInput 创建端点的输入参数
type CreateEndpointInput struct {
	Name                          string            `json:"name"`
	URL                           string            `json:"url"`
	Token                         string            `json:"token"`
	ApiKey                        string            `json:"api_key"`
	ClearToken                    bool              `json:"clear_token"`
	ClearApiKey                   bool              `json:"clear_api_key"`
	Headers                       map[string]string `json:"headers"`
	Priority                      int               `json:"priority"`
	FailoverEnabled               bool              `json:"failover_enabled"`
	AvailabilityEnabled           *bool             `json:"availability_enabled,omitempty"`
	CooldownSeconds               *int              `json:"cooldown_seconds"`
	TimeoutSeconds                int               `json:"timeout_seconds"`
	SupportsCountTokens           bool              `json:"supports_count_tokens"`
	ModelRewriteRules             string            `json:"model_rewrite_rules"`
	SoftFailureWindowMinutes      *int              `json:"soft_failure_window_minutes"`
	SoftFailureThreshold          *int              `json:"soft_failure_threshold"`
	CostMultiplier                float64           `json:"cost_multiplier"`
	InputCostMultiplier           float64           `json:"input_cost_multiplier"`
	OutputCostMultiplier          float64           `json:"output_cost_multiplier"`
	CacheCreationCostMultiplier   float64           `json:"cache_creation_cost_multiplier"`
	CacheCreationCostMultiplier1h float64           `json:"cache_creation_cost_multiplier_1h"`
	CacheReadCostMultiplier       float64           `json:"cache_read_cost_multiplier"`
}

// EndpointStorageStatus 端点存储状态
type EndpointStorageStatus struct {
	Enabled        bool   `json:"enabled"`         // 是否启用 SQLite 存储
	StorageType    string `json:"storage_type"`    // "yaml" 或 "sqlite"
	TotalCount     int    `json:"total_count"`     // 端点总数
	AvailableCount int    `json:"available_count"` // 硬启用端点数
}

// GetEndpointStorageStatus 获取端点存储状态
func (api API) GetEndpointStorageStatus() EndpointStorageStatus {
	d, release := api.read()
	defer release()

	status := EndpointStorageStatus{
		StorageType: "sqlite",
	}

	if d.Config != nil {
		status.StorageType = d.Config.EndpointsStorage.Type
	}

	// 如果使用 SQLite 存储且服务已初始化
	if d.Upstream.Service != nil {
		status.Enabled = true

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		records, err := d.Upstream.Service.ListEndpoints(ctx)
		if err == nil {
			status.TotalCount = len(records)
			for _, r := range records {
				if r.IsAvailabilityEnabled() {
					status.AvailableCount++
				}
			}
		}
	}

	return status
}

// GetEndpointRecords 获取所有端点记录（SQLite 存储）
func (api API) GetEndpointRecords() ([]EndpointRecordInfo, error) {
	d, release := api.read()
	defer release()

	if d.Upstream.Service == nil {
		return nil, fmt.Errorf("端点存储服务未启用 (需要设置 endpoints_storage.type: sqlite)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	records, err := d.Upstream.Service.ListEndpoints(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取端点列表失败: %w", err)
	}

	result := make([]EndpointRecordInfo, 0, len(records))
	for _, r := range records {
		info := recordToInfo(r)

		// 获取运行时健康状态
		if d.Upstream.Manager != nil {
			status := d.Upstream.Manager.GetEndpointStatus(r.Name)
			info.Healthy = status.Healthy
			info.NeverChecked = status.NeverChecked
			info.ResponseTimeMs = float64(status.ResponseTime.Milliseconds())
			// 格式化最后检查时间
			if !status.LastCheck.IsZero() {
				info.LastCheck = timezonepolicy.FormatAPI(status.LastCheck)
			}
			// 冷却状态（两个 scope 槽取生效且截止最晚者）
			if until, reason, active := status.EffectiveCooldown(time.Now()); active {
				info.InCooldown = true
				info.CooldownUntil = timezonepolicy.FormatAPI(until)
				info.CooldownReason = reason
			}
		}
		// 手动解除冷却的持久化 pending 态（endpoint ID 不匹配即 false）
		info.CooldownPersistPending = d.Cooldowns.isPending(r.Name, r.ID)

		result = append(result, info)
	}

	return result, nil
}

// GetEndpointRecord 获取单个端点详情
func (api API) GetEndpointRecord(name string) (EndpointRecordInfo, error) {
	d, release := api.read()
	defer release()

	if d.Upstream.Service == nil {
		return EndpointRecordInfo{}, fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	record, err := d.Upstream.Service.GetEndpoint(ctx, name)
	if err != nil {
		return EndpointRecordInfo{}, err
	}
	if record == nil {
		return EndpointRecordInfo{}, fmt.Errorf("端点 '%s' 不存在", name)
	}
	info := recordToInfo(record)
	info.CooldownPersistPending = d.Cooldowns.isPending(record.Name, record.ID)
	if d.Upstream.Manager != nil {
		status := d.Upstream.Manager.GetEndpointStatus(name)
		info.Healthy = status.Healthy
		info.NeverChecked = status.NeverChecked
		info.ResponseTimeMs = float64(status.ResponseTime.Milliseconds())
		if !status.LastCheck.IsZero() {
			info.LastCheck = timezonepolicy.FormatAPI(status.LastCheck)
		}
	}

	return info, nil
}

// CreateEndpointRecord 创建新端点
func (api API) CreateEndpointRecord(input CreateEndpointInput) error {
	d, release := api.read()
	defer release()

	if d.Upstream.Service == nil {
		return fmt.Errorf("端点存储服务未启用")
	}

	// 设置默认值
	if input.Priority == 0 {
		input.Priority = 1
	}
	if input.TimeoutSeconds == 0 {
		input.TimeoutSeconds = 300
	}
	availabilityEnabled := true
	if input.AvailabilityEnabled != nil {
		availabilityEnabled = *input.AvailabilityEnabled
	}

	record := &store.EndpointRecord{
		Name:                          input.Name,
		URL:                           input.URL,
		Token:                         input.Token,
		ApiKey:                        input.ApiKey,
		Headers:                       input.Headers,
		Priority:                      input.Priority,
		FailoverEnabled:               input.FailoverEnabled,
		CooldownSeconds:               input.CooldownSeconds,
		TimeoutSeconds:                input.TimeoutSeconds,
		SupportsCountTokens:           input.SupportsCountTokens,
		ModelRewriteRules:             strings.TrimSpace(input.ModelRewriteRules),
		SoftFailureWindowMinutes:      input.SoftFailureWindowMinutes,
		SoftFailureThreshold:          input.SoftFailureThreshold,
		CostMultiplier:                input.CostMultiplier,
		InputCostMultiplier:           input.InputCostMultiplier,
		OutputCostMultiplier:          input.OutputCostMultiplier,
		CacheCreationCostMultiplier:   input.CacheCreationCostMultiplier,
		CacheCreationCostMultiplier1h: input.CacheCreationCostMultiplier1h,
		CacheReadCostMultiplier:       input.CacheReadCostMultiplier,
		AvailabilityEnabled:           &availabilityEnabled,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := d.Upstream.Service.CreateEndpoint(ctx, record)
	if err != nil {
		return fmt.Errorf("创建端点失败: %w", err)
	}

	if d.Upstream.Logger != nil {
		d.Upstream.Logger.Info("✅ 端点已创建", "name", input.Name)
	}

	// v5.0: endpointService.CreateEndpoint 已经将端点添加到内存并触发健康检测
	// 不需要再次调用 AddEndpoint，否则会导致 "端点已存在" 错误

	return d.Upstream.SyncMultipliers(ctx)
}

// UpdateEndpointRecord 更新端点
func (api API) UpdateEndpointRecord(name string, input CreateEndpointInput) error {
	d, release := api.read()
	defer release()

	if d.Upstream.Service == nil {
		return fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// v5.0: 从数据库获取当前记录，用于保留敏感字段
	existingRecord, err := d.Upstream.Service.GetEndpoint(ctx, name)
	if err != nil {
		return fmt.Errorf("获取端点失败: %w", err)
	}
	if existingRecord == nil {
		return fmt.Errorf("端点 '%s' 不存在", name)
	}

	token, err := resolveSecretEdit(existingRecord.Token, input.Token, input.ClearToken, "Token")
	if err != nil {
		return err
	}
	apiKey, err := resolveSecretEdit(existingRecord.ApiKey, input.ApiKey, input.ClearApiKey, "API Key")
	if err != nil {
		return err
	}

	record := &store.EndpointRecord{
		Name:                          name, // 使用 URL 参数中的 name
		URL:                           input.URL,
		Token:                         token,  // 空值时保留原有值
		ApiKey:                        apiKey, // 空值时保留原有值
		Headers:                       input.Headers,
		Priority:                      input.Priority,
		FailoverEnabled:               input.FailoverEnabled,
		CooldownSeconds:               input.CooldownSeconds,
		TimeoutSeconds:                input.TimeoutSeconds,
		SupportsCountTokens:           input.SupportsCountTokens,
		ModelRewriteRules:             strings.TrimSpace(input.ModelRewriteRules),
		SoftFailureWindowMinutes:      input.SoftFailureWindowMinutes,
		SoftFailureThreshold:          input.SoftFailureThreshold,
		CostMultiplier:                input.CostMultiplier,
		InputCostMultiplier:           input.InputCostMultiplier,
		OutputCostMultiplier:          input.OutputCostMultiplier,
		CacheCreationCostMultiplier:   input.CacheCreationCostMultiplier,
		CacheCreationCostMultiplier1h: input.CacheCreationCostMultiplier1h,
		CacheReadCostMultiplier:       input.CacheReadCostMultiplier,
		AvailabilityEnabled:           existingRecord.AvailabilityEnabled, // v8: 硬启用状态只能通过 SetEndpointAvailability 修改，编辑保留原值
	}

	availabilityChanged := input.AvailabilityEnabled != nil && *input.AvailabilityEnabled != existingRecord.IsAvailabilityEnabled()
	if availabilityChanged && !*input.AvailabilityEnabled {
		// 停用必须先关闭 admission，再发布其余配置，避免编辑期间出现短暂可调度窗口。
		if err := d.Upstream.Service.SetEndpointAvailability(ctx, name, false); err != nil {
			return fmt.Errorf("更新端点硬启用状态失败: %w", err)
		}
		record.AvailabilityEnabled = input.AvailabilityEnabled
	}
	if err := d.Upstream.Service.UpdateEndpoint(ctx, record); err != nil {
		return fmt.Errorf("更新端点失败: %w", err)
	}
	if availabilityChanged && *input.AvailabilityEnabled {
		// 启用最后发布，确保新配置完整可见后才重新开放 admission。
		if err := d.Upstream.Service.SetEndpointAvailability(ctx, name, true); err != nil {
			return fmt.Errorf("更新端点硬启用状态失败: %w", err)
		}
	}

	if d.Upstream.Logger != nil {
		d.Upstream.Logger.Info("✅ 端点已更新", "name", name)
	}

	return d.Upstream.SyncMultipliers(ctx)
}

// PreviewEndpointDeleteImpact 预览删除端点对模型路由及全局手动路由的影响。
func (api API) PreviewEndpointDeleteImpact(name string) (upstream.UpstreamDeleteImpactInfo, error) {
	return api.snapshot().Upstream.PreviewEndpointDeleteImpact(name)
}

// DeleteEndpointRecord 删除未被模型路由引用的端点。
func (api API) DeleteEndpointRecord(name string) error {
	return api.snapshot().Upstream.DeleteEndpointRecord(name)
}

// DeleteEndpointRecordWithUnbind 根据预览结果解除路由绑定并删除端点。
func (api API) DeleteEndpointRecordWithUnbind(name string, expectedImpactToken string) (upstream.UpstreamDeleteResult, error) {
	return api.snapshot().Upstream.DeleteEndpointRecordWithUnbind(name, expectedImpactToken)
}

// recordToInfo 将数据库记录转换为前端 Info 结构
func recordToInfo(r *store.EndpointRecord) EndpointRecordInfo {
	info := EndpointRecordInfo{
		ID:                            r.ID,
		Name:                          r.Name,
		URL:                           r.URL,
		TokenMasked:                   maskToken(r.Token),
		ApiKeyMasked:                  maskToken(r.ApiKey),
		Headers:                       r.Headers,
		Priority:                      r.Priority,
		FailoverEnabled:               r.FailoverEnabled,
		CooldownSeconds:               r.CooldownSeconds,
		TimeoutSeconds:                r.TimeoutSeconds,
		SupportsCountTokens:           r.SupportsCountTokens,
		ModelRewriteRules:             r.ModelRewriteRules,
		SoftFailureWindowMinutes:      r.SoftFailureWindowMinutes,
		SoftFailureThreshold:          r.SoftFailureThreshold,
		CostMultiplier:                r.CostMultiplier,
		InputCostMultiplier:           r.InputCostMultiplier,
		OutputCostMultiplier:          r.OutputCostMultiplier,
		CacheCreationCostMultiplier:   r.CacheCreationCostMultiplier,
		CacheCreationCostMultiplier1h: r.CacheCreationCostMultiplier1h,
		CacheReadCostMultiplier:       r.CacheReadCostMultiplier,
		AvailabilityEnabled:           r.IsAvailabilityEnabled(),
	}

	info.CreatedAt = timezonepolicy.FormatAPI(r.CreatedAt)
	info.UpdatedAt = timezonepolicy.FormatAPI(r.UpdatedAt)

	return info
}

func resolveSecretEdit(current, replacement string, clear bool, field string) (string, error) {
	replacement = strings.TrimSpace(replacement)
	if clear && replacement != "" {
		return "", fmt.Errorf("%s 不能同时设置新值和清除标记", field)
	}
	if clear {
		return "", nil
	}
	if replacement == "" {
		return current, nil
	}
	return replacement, nil
}

// maskToken Token 脱敏显示
func maskToken(token string) string {
	return utils.MaskToken(token)
}
