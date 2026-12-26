package account

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
)

// GetUpstreamAccounts 获取账号列表
func (api API) GetUpstreamAccounts() ([]UpstreamAccountInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return nil, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	records, err := d.Service.ListAccounts(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("获取账号列表失败: %w", err)
	}
	activeSelectionAccountID, hasActiveSelection, err := d.Service.GetActiveSelectionAccountID(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取当前选中账号失败: %w", err)
	}
	groupPreferredAccountIDs, err := d.Service.GetGroupPreferredAccountIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取组内首选账号失败: %w", err)
	}

	out := make([]UpstreamAccountInfo, 0, len(records))
	for _, rec := range records {
		groupKey := strings.TrimSpace(strings.ToLower(rec.GroupKey))
		isGroupPreferred := false
		if preferredID, ok := groupPreferredAccountIDs[groupKey]; ok && preferredID > 0 && preferredID == rec.ID {
			isGroupPreferred = true
		}
		out = append(out, UpstreamAccountInfo{
			ID:                            rec.ID,
			ProviderType:                  rec.ProviderType,
			AccountName:                   rec.AccountName,
			CredentialRaw:                 "",
			CredentialRawMasked:           maskCredentialRaw(rec.ProviderType, rec.CredentialRaw),
			HasCredential:                 strings.TrimSpace(rec.CredentialRaw) != "",
			IsActiveSelection:             hasActiveSelection && rec.ID == activeSelectionAccountID,
			IsGroupPreferred:              isGroupPreferred,
			BaseURL:                       rec.BaseURL,
			ModelRewriteRules:             rec.ModelRewriteRules,
			SoftFailureWindowMinutes:      rec.SoftFailureWindowMinutes,
			SoftFailureThreshold:          rec.SoftFailureThreshold,
			EnableRequestCompression:      rec.EnableRequestCompression,
			StripCodexInternalMetadata:    rec.StripCodexInternalMetadata,
			CostMultiplier:                rec.CostMultiplier,
			InputCostMultiplier:           rec.InputCostMultiplier,
			OutputCostMultiplier:          rec.OutputCostMultiplier,
			CacheCreationCostMultiplier:   rec.CacheCreationCostMultiplier,
			CacheCreationCostMultiplier1h: rec.CacheCreationCostMultiplier1h,
			CacheReadCostMultiplier:       rec.CacheReadCostMultiplier,
			GroupKey:                      rec.GroupKey,
			Priority:                      rec.Priority,
			Enabled:                       rec.Enabled,
			State:                         rec.State,
			CooldownUntil:                 timezonepolicy.FormatOptionalAPI(rec.CooldownUntil),
			FailCount:                     rec.FailCount,
			LastSuccessAt:                 timezonepolicy.FormatOptionalAPI(rec.LastSuccessAt),
			LastError:                     rec.LastError,
			PlanType:                      rec.PlanType,
			ChatGPTAccountID:              rec.ChatGPTAccountID,
			ChatGPTUserID:                 rec.ChatGPTUserID,
			OrganizationID:                rec.OrganizationID,
			Quota5HUsedPercent:            rec.Quota5HUsedPercent,
			Quota5HResetAt:                timezonepolicy.FormatOptionalAPI(rec.Quota5HResetAt),
			QuotaWeeklyUsedPercent:        rec.QuotaWeeklyUsedPercent,
			QuotaWeeklyResetAt:            timezonepolicy.FormatOptionalAPI(rec.QuotaWeeklyResetAt),
			QuotaStatus:                   rec.QuotaStatus,
			QuotaRefreshedAt:              timezonepolicy.FormatOptionalAPI(rec.QuotaRefreshedAt),
			Fingerprint:                   rec.Fingerprint,
			CreatedAt:                     timezonepolicy.FormatAPI(rec.CreatedAt),
			UpdatedAt:                     timezonepolicy.FormatAPI(rec.UpdatedAt),
		})
	}
	return out, nil
}

// GetUpstreamAccountCredential 显式读取单个账号的完整凭据。
func (api API) GetUpstreamAccountCredential(id int64) (UpstreamAccountCredentialInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return UpstreamAccountCredentialInfo{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rec, err := d.Service.GetAccount(ctx, id)
	if err != nil {
		return UpstreamAccountCredentialInfo{}, fmt.Errorf("读取账号凭据失败: %w", err)
	}
	if rec == nil {
		return UpstreamAccountCredentialInfo{}, fmt.Errorf("账号不存在: %d", id)
	}

	return UpstreamAccountCredentialInfo{
		ID:                  rec.ID,
		CredentialRaw:       rec.CredentialRaw,
		CredentialRawMasked: maskCredentialRaw(rec.ProviderType, rec.CredentialRaw),
		HasCredential:       strings.TrimSpace(rec.CredentialRaw) != "",
	}, nil
}

// RefreshUpstreamAccountProfile 刷新账号画像与 quota 信息
func (api API) RefreshUpstreamAccountProfile(id int64) (RefreshUpstreamAccountProfileResult, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return RefreshUpstreamAccountProfileResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	result, err := d.Service.RefreshAccountProfile(ctx, id)
	if err != nil {
		return RefreshUpstreamAccountProfileResult{}, err
	}
	return RefreshUpstreamAccountProfileResult{
		Success:     result.Success,
		Message:     result.Message,
		QuotaStatus: result.QuotaStatus,
	}, nil
}

// CreateUpstreamAccount 创建账号
func (api API) CreateUpstreamAccount(input CreateUpstreamAccountInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := d.Service.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:                  strings.TrimSpace(input.ProviderType),
		AccountName:                   strings.TrimSpace(input.AccountName),
		CredentialRaw:                 strings.TrimSpace(input.CredentialRaw),
		BaseURL:                       strings.TrimSpace(input.BaseURL),
		ModelRewriteRules:             strings.TrimSpace(input.ModelRewriteRules),
		SoftFailureWindowMinutes:      input.SoftFailureWindowMinutes,
		SoftFailureThreshold:          input.SoftFailureThreshold,
		EnableRequestCompression:      input.EnableRequestCompression && store.SupportsAccountRequestCompression(input.ProviderType),
		StripCodexInternalMetadata:    input.StripCodexInternalMetadata != nil && *input.StripCodexInternalMetadata,
		CostMultiplier:                input.CostMultiplier,
		InputCostMultiplier:           input.InputCostMultiplier,
		OutputCostMultiplier:          input.OutputCostMultiplier,
		CacheCreationCostMultiplier:   input.CacheCreationCostMultiplier,
		CacheCreationCostMultiplier1h: input.CacheCreationCostMultiplier1h,
		CacheReadCostMultiplier:       input.CacheReadCostMultiplier,
		GroupKey:                      strings.TrimSpace(input.GroupKey),
		Priority:                      input.Priority,
		Enabled:                       input.Enabled,
		State:                         "active",
	})
	if err != nil {
		return fmt.Errorf("创建账号失败: %w", err)
	}
	return d.SyncMultipliers(ctx)
}

// UpdateUpstreamAccount 更新账号
func (api API) UpdateUpstreamAccount(id int64, input CreateUpstreamAccountInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	existing, err := d.Service.GetAccount(ctx, id)
	if err != nil {
		return fmt.Errorf("读取账号失败: %w", err)
	}
	if existing == nil {
		return fmt.Errorf("账号不存在: %d", id)
	}

	existing.ProviderType = strings.TrimSpace(input.ProviderType)
	existing.AccountName = strings.TrimSpace(input.AccountName)
	existing.CredentialRaw = strings.TrimSpace(input.CredentialRaw)
	existing.BaseURL = strings.TrimSpace(input.BaseURL)
	existing.ModelRewriteRules = strings.TrimSpace(input.ModelRewriteRules)
	existing.SoftFailureWindowMinutes = input.SoftFailureWindowMinutes
	existing.SoftFailureThreshold = input.SoftFailureThreshold
	existing.EnableRequestCompression = input.EnableRequestCompression && store.SupportsAccountRequestCompression(input.ProviderType)
	if input.StripCodexInternalMetadata != nil {
		existing.StripCodexInternalMetadata = *input.StripCodexInternalMetadata
	}
	existing.CostMultiplier = input.CostMultiplier
	existing.InputCostMultiplier = input.InputCostMultiplier
	existing.OutputCostMultiplier = input.OutputCostMultiplier
	existing.CacheCreationCostMultiplier = input.CacheCreationCostMultiplier
	existing.CacheCreationCostMultiplier1h = input.CacheCreationCostMultiplier1h
	existing.CacheReadCostMultiplier = input.CacheReadCostMultiplier
	existing.GroupKey = strings.TrimSpace(input.GroupKey)
	existing.Priority = input.Priority
	existing.Enabled = input.Enabled
	if existing.Enabled && existing.State == "disabled_auth" {
		existing.State = "active"
	}
	if err := d.Service.UpdateAccount(ctx, existing); err != nil {
		return fmt.Errorf("更新账号失败: %w", err)
	}
	if d.Routing != nil {
		d.Routing.ClearNegativeHits(id)
	}
	return d.SyncMultipliers(ctx)
}

// ToggleUpstreamAccount 启停账号
func (api API) ToggleUpstreamAccount(id int64, enabled bool) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.Service.ToggleAccount(ctx, id, enabled)
}

// ClearUpstreamAccountCooldown 手动解除账号临时故障冷却。
func (api API) ClearUpstreamAccountCooldown(id int64) error {
	d, release := api.read()
	defer release()
	if d.Service == nil {
		return fmt.Errorf("账号池服务未启用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return d.Service.ClearAccountCooldown(ctx, id)
}

// TestUpstreamAccount 测试账号连通性
func (api API) TestUpstreamAccount(id int64) (TestUpstreamAccountResult, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return TestUpstreamAccountResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	err := d.Service.TestUpstreamAccount(ctx, id)
	if err != nil {
		return TestUpstreamAccountResult{
			Success: false,
			Message: err.Error(),
		}, nil
	}
	return TestUpstreamAccountResult{
		Success: true,
		Message: "连通性测试通过",
	}, nil
}

func maskCredentialRaw(providerType, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	if strings.HasPrefix(trimmed, "{") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
			for _, key := range []string{"refresh_token", "access_token", "id_token", "token"} {
				if value, ok := payload[key].(string); ok {
					payload[key] = maskSecret(value)
				}
			}
			masked, err := json.Marshal(payload)
			if err == nil {
				return string(masked)
			}
		}
	}

	if strings.EqualFold(strings.TrimSpace(providerType), "api_key") {
		return maskSecret(trimmed)
	}
	return maskSecret(trimmed)
}

func maskSecret(secret string) string {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		return ""
	}

	length := len(trimmed)
	switch {
	case length <= 6:
		return strings.Repeat("*", length)
	case length <= 12:
		return trimmed[:2] + strings.Repeat("*", length-4) + trimmed[length-2:]
	case length <= 20:
		return trimmed[:4] + strings.Repeat("*", length-8) + trimmed[length-4:]
	default:
		return trimmed[:6] + strings.Repeat("*", length-10) + trimmed[length-4:]
	}
}
