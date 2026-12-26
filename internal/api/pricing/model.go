package pricing

import (
	"context"
	"fmt"
	"time"

	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
)

// ============================================================
// v5.0+ 模型定价管理 API (SQLite)
// ============================================================

// ModelPricingInfo 模型定价信息（给前端用的结构体）
type ModelPricingInfo struct {
	ID                   int64   `json:"id"`
	ModelName            string  `json:"model_name"`
	DisplayName          string  `json:"display_name"`
	Description          string  `json:"description"`
	InputPrice           float64 `json:"input_price"`             // USD per 1M tokens
	OutputPrice          float64 `json:"output_price"`            // USD per 1M tokens
	CacheCreationPrice5m float64 `json:"cache_creation_price_5m"` // 5分钟缓存创建 (USD per 1M tokens)
	CacheCreationPrice1h float64 `json:"cache_creation_price_1h"` // 1小时缓存创建 (USD per 1M tokens)
	CacheReadPrice       float64 `json:"cache_read_price"`        // USD per 1M tokens
	IsDefault            bool    `json:"is_default"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`
}

// CreateModelPricingInput 创建模型定价的输入参数
type CreateModelPricingInput struct {
	ModelName            string  `json:"model_name"`
	DisplayName          string  `json:"display_name"`
	Description          string  `json:"description"`
	InputPrice           float64 `json:"input_price"`
	OutputPrice          float64 `json:"output_price"`
	CacheCreationPrice5m float64 `json:"cache_creation_price_5m"`
	CacheCreationPrice1h float64 `json:"cache_creation_price_1h"`
	CacheReadPrice       float64 `json:"cache_read_price"`
	IsDefault            bool    `json:"is_default"`
	MetadataOnly         bool    `json:"metadata_only,omitempty"` // 仅更新时使用
}

// ModelPricingStorageStatus 模型定价存储状态
type ModelPricingStorageStatus struct {
	Enabled    bool `json:"enabled"`     // 是否启用
	TotalCount int  `json:"total_count"` // 定价总数
	HasDefault bool `json:"has_default"` // 是否有默认定价
}

// GetModelPricingStorageStatus 获取模型定价存储状态
func (api API) GetModelPricingStorageStatus() ModelPricingStorageStatus {
	d, release := api.read()
	defer release()

	status := ModelPricingStorageStatus{
		Enabled: false,
	}

	if d.Service == nil {
		return status
	}

	status.Enabled = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	count, err := d.Service.GetPricingCount(ctx)
	if err == nil {
		status.TotalCount = count
	}

	defaultPricing := d.Service.GetDefaultPricing(ctx)
	status.HasDefault = defaultPricing != nil

	return status
}

// GetModelPricings 获取所有模型定价
func (api API) GetModelPricings() ([]ModelPricingInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return nil, fmt.Errorf("模型定价服务未启用 (需要设置 usage_tracking.enabled: true)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	records, err := d.Service.ListPricings(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取模型定价列表失败: %w", err)
	}

	result := make([]ModelPricingInfo, 0, len(records))
	for _, r := range records {
		result = append(result, pricingRecordToInfo(r))
	}

	return result, nil
}

// GetModelPricing 获取单个模型定价
func (api API) GetModelPricing(modelName string) (ModelPricingInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return ModelPricingInfo{}, fmt.Errorf("模型定价服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	record, err := d.Service.GetPricing(ctx, modelName)
	if err != nil {
		return ModelPricingInfo{}, fmt.Errorf("获取模型定价失败: %w", err)
	}
	if record == nil {
		return ModelPricingInfo{}, fmt.Errorf("模型定价 '%s' 不存在", modelName)
	}

	return pricingRecordToInfo(record), nil
}

// CreateModelPricing 创建新模型定价
func (api API) CreateModelPricing(input CreateModelPricingInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("模型定价服务未启用")
	}

	record := &store.ModelPricingRecord{
		ModelName:            input.ModelName,
		DisplayName:          input.DisplayName,
		Description:          input.Description,
		InputPrice:           input.InputPrice,
		OutputPrice:          input.OutputPrice,
		CacheCreationPrice5m: input.CacheCreationPrice5m,
		CacheCreationPrice1h: input.CacheCreationPrice1h,
		CacheReadPrice:       input.CacheReadPrice,
		IsDefault:            input.IsDefault,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := d.Service.CreatePricing(ctx, record)
	if err != nil {
		return fmt.Errorf("创建模型定价失败: %w", err)
	}

	// 成本计算读取的是 UsageTracker 的定价快照，写库后需立即同步，否则要重启才生效
	if err := d.SyncPricingToTracker(ctx); err != nil {
		return fmt.Errorf("定价已保存，加载基础费率失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 模型定价已创建", "model", input.ModelName)
	}

	return nil
}

// UpdateModelPricing 更新模型定价
func (api API) UpdateModelPricing(modelName string, input CreateModelPricingInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("模型定价服务未启用")
	}

	record := &store.ModelPricingRecord{
		ModelName:            modelName, // 使用参数中的 modelName
		MetadataOnly:         input.MetadataOnly,
		DisplayName:          input.DisplayName,
		Description:          input.Description,
		InputPrice:           input.InputPrice,
		OutputPrice:          input.OutputPrice,
		CacheCreationPrice5m: input.CacheCreationPrice5m,
		CacheCreationPrice1h: input.CacheCreationPrice1h,
		CacheReadPrice:       input.CacheReadPrice,
		IsDefault:            input.IsDefault,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := d.Service.UpdatePricing(ctx, record); err != nil {
		return fmt.Errorf("更新模型定价失败: %w", err)
	}

	// 仅编辑元信息也可能切换默认定价。
	if err := d.SyncPricingToTracker(ctx); err != nil {
		return fmt.Errorf("定价已保存，加载基础费率失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 模型定价已更新", "model", modelName)
	}

	return nil
}

// DeleteModelPricing 删除模型定价
func (api API) DeleteModelPricing(modelName string) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("模型定价服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := d.Service.DeletePricing(ctx, modelName); err != nil {
		return fmt.Errorf("删除模型定价失败: %w", err)
	}

	if err := d.SyncPricingToTracker(ctx); err != nil {
		return fmt.Errorf("定价已保存，加载基础费率失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 模型定价已删除", "model", modelName)
	}

	return nil
}

// SetDefaultModelPricing 设置默认模型定价
func (api API) SetDefaultModelPricing(modelName string) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("模型定价服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := d.Service.SetDefaultPricing(ctx, modelName); err != nil {
		return fmt.Errorf("设置默认定价失败: %w", err)
	}
	if err := d.SyncPricingToTracker(ctx); err != nil {
		return fmt.Errorf("默认定价已保存，加载基础费率失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 已设置默认模型定价", "model", modelName)
	}

	return nil
}

// pricingRecordToInfo 将数据库记录转换为前端 Info 结构
func pricingRecordToInfo(r *store.ModelPricingRecord) ModelPricingInfo {
	info := ModelPricingInfo{
		ID:                   r.ID,
		ModelName:            r.ModelName,
		DisplayName:          r.DisplayName,
		Description:          r.Description,
		InputPrice:           r.InputPrice,
		OutputPrice:          r.OutputPrice,
		CacheCreationPrice5m: r.CacheCreationPrice5m,
		CacheCreationPrice1h: r.CacheCreationPrice1h,
		CacheReadPrice:       r.CacheReadPrice,
		IsDefault:            r.IsDefault,
	}

	info.CreatedAt = timezonepolicy.FormatAPI(r.CreatedAt)
	info.UpdatedAt = timezonepolicy.FormatAPI(r.UpdatedAt)

	return info
}
