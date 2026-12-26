package main

import (
	"sinuo/internal/api/pricing"
	"sinuo/internal/api/settings"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

// GetSettingsStorageStatus 获取设置存储状态
func (a *App) GetSettingsStorageStatus() settings.SettingsStorageStatus {
	return a.runtime.Settings().GetSettingsStorageStatus()
}

// GetSettingCategories 获取所有设置分类
func (a *App) GetSettingCategories() []settings.CategoryInfo {
	return a.runtime.Settings().GetSettingCategories()
}

// GetAllSettings 获取所有设置
func (a *App) GetAllSettings() ([]settings.SettingInfo, error) {
	return a.runtime.Settings().GetAllSettings()
}

// GetSettingsByCategory 获取指定分类的设置
func (a *App) GetSettingsByCategory(category string) ([]settings.SettingInfo, error) {
	return a.runtime.Settings().GetSettingsByCategory(category)
}

// GetSetting 获取单个设置
func (a *App) GetSetting(category, key string) (settings.SettingInfo, error) {
	return a.runtime.Settings().GetSetting(category, key)
}

// UpdateSetting 更新单个设置
func (a *App) UpdateSetting(input settings.UpdateSettingInput) error {
	return a.runtime.Settings().UpdateSetting(input)
}

// BatchUpdateSettings 批量更新设置
func (a *App) BatchUpdateSettings(input settings.BatchUpdateSettingsInput) error {
	return a.runtime.Settings().BatchUpdateSettings(input)
}

// ResetCategorySettings 重置分类设置为默认值
func (a *App) ResetCategorySettings(category string) error {
	return a.runtime.Settings().ResetCategorySettings(category)
}

// GetPortInfo 获取端口信息
func (a *App) GetPortInfo() settings.PortInfo {
	return a.runtime.Settings().GetPortInfo()
}

// UpdatePreferredPort 更新首选端口（需要重启生效）
func (a *App) UpdatePreferredPort(port int) error {
	return a.runtime.Settings().UpdatePreferredPort(port)
}

// CheckPortAvailable 检查端口是否可用
func (a *App) CheckPortAvailable(port int) bool {
	return a.runtime.Settings().CheckPortAvailable(port)
}

func (a *App) GetCodexModelCatalog() (settings.CodexModelCatalogInfo, error) {
	return a.runtime.Settings().GetCodexModelCatalog()
}

func (a *App) SaveCodexModelCatalog(input settings.SaveCodexModelCatalogInput) (settings.CodexModelCatalogInfo, error) {
	return a.runtime.Settings().SaveCodexModelCatalog(input)
}

func (a *App) MergeDefaultCodexModelCatalog() (settings.CodexModelCatalogInfo, error) {
	return a.runtime.Settings().MergeDefaultCodexModelCatalog()
}

func (a *App) ResetCodexModelCatalog() (settings.CodexModelCatalogInfo, error) {
	return a.runtime.Settings().ResetCodexModelCatalog()
}

// GetModelPricingStorageStatus 获取模型定价存储状态
func (a *App) GetModelPricingStorageStatus() pricing.ModelPricingStorageStatus {
	return a.runtime.Pricing().GetModelPricingStorageStatus()
}

// GetModelPricings 获取所有模型定价
func (a *App) GetModelPricings() ([]pricing.ModelPricingInfo, error) {
	return a.runtime.Pricing().GetModelPricings()
}

// GetModelPricing 获取单个模型定价
func (a *App) GetModelPricing(modelName string) (pricing.ModelPricingInfo, error) {
	return a.runtime.Pricing().GetModelPricing(modelName)
}

// CreateModelPricing 创建新模型定价
func (a *App) CreateModelPricing(input pricing.CreateModelPricingInput) error {
	return a.runtime.Pricing().CreateModelPricing(input)
}

// UpdateModelPricing 更新模型定价
func (a *App) UpdateModelPricing(modelName string, input pricing.CreateModelPricingInput) error {
	return a.runtime.Pricing().UpdateModelPricing(modelName, input)
}

// DeleteModelPricing 删除模型定价
func (a *App) DeleteModelPricing(modelName string) error {
	return a.runtime.Pricing().DeleteModelPricing(modelName)
}

// SetDefaultModelPricing 设置默认模型定价
func (a *App) SetDefaultModelPricing(modelName string) error {
	return a.runtime.Pricing().SetDefaultModelPricing(modelName)
}

// PublishModelRateSheet 发布完整价表，已有请求继续引用旧版本。
func (a *App) PublishModelRateSheet(model, source string, sheet store.RateSheet) error {
	return a.runtime.Pricing().PublishModelRateSheet(model, source, sheet)
}

func (a *App) SaveChannelModelRule(channel store.BillingChannel, model string, rule store.ChannelModelRule) error {
	return a.runtime.Pricing().SaveChannelModelRule(channel, model, rule)
}

func (a *App) GetChannelModelRule(channel store.BillingChannel, model string) (store.ChannelModelRule, error) {
	return a.runtime.Pricing().GetChannelModelRule(channel, model)
}

// GetChannelModelRules 返回编辑页展示的当前渠道模型规则。
func (a *App) GetChannelModelRules(channel store.BillingChannel) (map[string]store.ChannelModelRule, error) {
	return a.runtime.Pricing().GetChannelModelRules(channel)
}

func (a *App) GetModelRateSheet(model string) (*store.RateSheet, error) {
	return a.runtime.Pricing().GetModelRateSheet(model)
}

func (a *App) GetRequestOfficialCost(requestID string) (tracking.OfficialReferenceCost, error) {
	return a.runtime.Pricing().GetRequestOfficialCost(requestID)
}

// GetModelRateSheetEditor 一次读取当前版本、来源及各档单价。旧基础价保持 NULL 与零的区别。
func (a *App) GetModelRateSheetEditor(model string) (pricing.ModelRateSheetEditor, error) {
	return a.runtime.Pricing().GetModelRateSheetEditor(model)
}

// GetBuiltinModelRateSheet 供已有自定义价格的模型显式采用官方价表。
func (a *App) GetBuiltinModelRateSheet(model string) (store.RateSheet, error) {
	return a.runtime.Pricing().GetBuiltinModelRateSheet(model)
}
