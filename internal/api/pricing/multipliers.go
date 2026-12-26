package pricing

import (
	"context"
	"fmt"
	"strings"

	"sinuo/internal/tracking"
)

// SyncEndpointMultipliersToTracker 同步端点倍率到 UsageTracker
// 成本计算公式：模型基础定价 * 端点倍率
func (d Dependencies) SyncEndpointMultipliersToTracker(ctx context.Context) error {
	d.MultiplierLock.Lock()
	defer d.MultiplierLock.Unlock()
	if d.Tracker == nil || d.Endpoints == nil {
		return nil
	}

	endpoints, err := d.Endpoints.List(ctx)
	if err != nil {
		return fmt.Errorf("同步端点倍率: %w", err)
	}

	// 转换为 tracking.EndpointMultiplier 格式
	multipliers := make(map[string]tracking.EndpointMultiplier)
	for _, ep := range endpoints {
		multipliers[ep.Name] = tracking.EndpointMultiplier{
			EndpointID:                    ep.ID,
			CostMultiplier:                ep.CostMultiplier,
			InputCostMultiplier:           ep.InputCostMultiplier,
			OutputCostMultiplier:          ep.OutputCostMultiplier,
			CacheCreationCostMultiplier:   ep.CacheCreationCostMultiplier,
			CacheCreationCostMultiplier1h: ep.CacheCreationCostMultiplier1h,
			CacheReadCostMultiplier:       ep.CacheReadCostMultiplier,
		}
	}

	// 更新 UsageTracker 的端点倍率缓存
	d.Tracker.UpdateEndpointMultipliers(multipliers)
	d.Logger.Debug("已同步端点倍率到 UsageTracker", "count", len(multipliers))
	return nil
}

// SyncAccountMultipliersToTracker 同步账号倍率到 UsageTracker
// 成本计算公式：模型基础定价 * 账号倍率
func (d Dependencies) SyncAccountMultipliersToTracker(ctx context.Context) error {
	d.MultiplierLock.Lock()
	defer d.MultiplierLock.Unlock()
	if d.Tracker == nil || d.Accounts == nil {
		return nil
	}

	accounts, err := d.Accounts.ListAccounts(ctx, true)
	if err != nil {
		return fmt.Errorf("同步账号倍率: %w", err)
	}

	multipliers := make(map[int64]tracking.EndpointMultiplier)
	for _, acc := range accounts {
		if acc == nil || acc.ID <= 0 {
			continue
		}
		if strings.TrimSpace(strings.ToLower(acc.ProviderType)) != "api_key" {
			continue
		}
		multipliers[acc.ID] = tracking.EndpointMultiplier{
			CostMultiplier:                acc.CostMultiplier,
			InputCostMultiplier:           acc.InputCostMultiplier,
			OutputCostMultiplier:          acc.OutputCostMultiplier,
			CacheCreationCostMultiplier:   acc.CacheCreationCostMultiplier,
			CacheCreationCostMultiplier1h: acc.CacheCreationCostMultiplier1h,
			CacheReadCostMultiplier:       acc.CacheReadCostMultiplier,
		}
	}

	d.Tracker.UpdateAccountMultipliers(multipliers)
	d.Logger.Debug("已同步账号倍率到 UsageTracker", "count", len(multipliers))
	return nil
}
