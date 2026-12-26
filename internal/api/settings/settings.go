package settings

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"sinuo/internal/service"
	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/utils"
)

// ============================================================
// v5.1+ 系统设置管理 API (SQLite)
// ============================================================

// SettingInfo 设置信息（给前端用的结构体）
type SettingInfo struct {
	ID               int64  `json:"id"`
	Category         string `json:"category"`
	Key              string `json:"key"`
	Value            string `json:"value"`
	ValueType        string `json:"value_type"`
	Label            string `json:"label"`
	Description      string `json:"description"`
	DisplayOrder     int    `json:"display_order"`
	RequiresRestart  bool   `json:"requires_restart"`
	SecretConfigured bool   `json:"secret_configured"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

// CategoryInfo 分类信息
type CategoryInfo struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	Order       int    `json:"order"`
}

// SettingsStorageStatus 设置存储状态
type SettingsStorageStatus struct {
	Enabled       bool `json:"enabled"`
	TotalCount    int  `json:"total_count"`
	CategoryCount int  `json:"category_count"`
	IsInitialized bool `json:"is_initialized"`
}

// UpdateSettingInput 更新单个设置的输入
type UpdateSettingInput struct {
	Category string `json:"category"`
	Key      string `json:"key"`
	Value    string `json:"value"`
}

// BatchUpdateSettingsInput 批量更新设置的输入
type BatchUpdateSettingsInput struct {
	Settings []UpdateSettingInput `json:"settings"`
}

// PortInfo 端口信息
type PortInfo struct {
	PreferredPort      int      `json:"preferred_port"`
	ActualPort         int      `json:"actual_port"`
	IsDefault          bool     `json:"is_default"`
	WasOccupied        bool     `json:"was_occupied"`
	LANAccess          bool     `json:"lan_access"`
	LANAccessActive    bool     `json:"lan_access_active"`
	LANTokenConfigured bool     `json:"lan_token_configured"`
	LANAddresses       []string `json:"lan_addresses"`
}

// GetSettingsStorageStatus 获取设置存储状态
func (api API) GetSettingsStorageStatus() SettingsStorageStatus {
	d, release := api.read()
	defer release()

	status := SettingsStorageStatus{
		Enabled: false,
	}

	if d.Service == nil {
		return status
	}

	status.Enabled = true

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 获取统计信息
	initialized, _ := d.Service.IsInitialized(ctx)
	status.IsInitialized = initialized

	records, err := d.Service.GetAll(ctx)
	if err == nil {
		status.TotalCount = len(records)
	}

	categories := d.Service.GetCategories()
	status.CategoryCount = len(categories)

	return status
}

// GetSettingCategories 获取所有设置分类
func (api API) GetSettingCategories() []CategoryInfo {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return []CategoryInfo{}
	}

	serviceCategories := d.Service.GetCategories()
	result := make([]CategoryInfo, 0, len(serviceCategories))

	for _, cat := range serviceCategories {
		result = append(result, CategoryInfo{
			Name:        cat.Name,
			Label:       cat.Label,
			Description: cat.Description,
			Icon:        cat.Icon,
			Order:       cat.Order,
		})
	}

	return result
}

// GetAllSettings 获取所有设置
func (api API) GetAllSettings() ([]SettingInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return nil, fmt.Errorf("设置服务未启用 (需要设置 usage_tracking.enabled: true)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	records, err := d.Service.GetAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("获取设置列表失败: %w", err)
	}

	result := make([]SettingInfo, 0, len(records))
	for _, r := range records {
		// 受保护分类（Codex 订阅代理）由专用设置页独占：通用列表不返回，
		// 既不让它混进通用表单，也不让单行 JSON 配置走普通读取路径。
		// 桌面内部标记与当前平台不生效的桌面设置同样不返回。
		if service.IsProtectedSettingsCategory(r.Category) || !service.SettingVisible(r.Category, r.Key, runtime.GOOS) {
			continue
		}
		if !d.Service.IsRegisteredSetting(r.Category, r.Key) {
			continue
		}
		result = append(result, settingRecordToInfo(r))
	}

	return result, nil
}

// GetSettingsByCategory 获取指定分类的设置
func (api API) GetSettingsByCategory(category string) ([]SettingInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return nil, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	records, err := d.Service.GetByCategory(ctx, category)
	if err != nil {
		return nil, fmt.Errorf("获取分类设置失败: %w", err)
	}

	result := make([]SettingInfo, 0, len(records))
	for _, r := range records {
		if !service.SettingVisible(r.Category, r.Key, runtime.GOOS) {
			continue
		}
		result = append(result, settingRecordToInfo(r))
	}

	return result, nil
}

// GetSetting 获取单个设置
func (api API) GetSetting(category, key string) (SettingInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return SettingInfo{}, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	record, err := d.Service.Get(ctx, category, key)
	if err != nil {
		return SettingInfo{}, fmt.Errorf("获取设置失败: %w", err)
	}
	if record == nil {
		return SettingInfo{}, fmt.Errorf("设置 '%s.%s' 不存在", category, key)
	}

	return settingRecordToInfo(record), nil
}

// prepareUpdates 在写入前校验整组设置。批量保存始终读取图像配置，单项保存仅在修改图像设置时读取。
func (d Dependencies) prepareUpdates(ctx context.Context, updates []UpdateSettingInput, checkImage bool) ([]*store.SettingRecord, error) {
	if err := d.validateLANAccessSettingUpdates(ctx, updates); err != nil {
		return nil, err
	}
	if err := validateRetentionSettingUpdates(updates); err != nil {
		return nil, err
	}
	if checkImage {
		if err := d.validateImageGenerationSettingUpdates(ctx, updates); err != nil {
			return nil, err
		}
	}
	records := make([]*store.SettingRecord, 0, len(updates))
	for i := range updates {
		if err := normalizeClaudeModelSetting(&updates[i]); err != nil {
			return nil, err
		}
		s := updates[i]
		if s.Category == service.CategoryImageGeneration {
			if s.Key == "api_key" && s.Value == "" {
				continue
			}
			s.Value = strings.TrimSpace(s.Value)
		}
		records = append(records, &store.SettingRecord{Category: s.Category, Key: s.Key, Value: s.Value})
	}
	return records, nil
}

// UpdateSetting 更新单个设置
func (api API) UpdateSetting(input UpdateSettingInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	records, err := d.prepareUpdates(ctx, []UpdateSettingInput{input}, input.Category == service.CategoryImageGeneration)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}
	record := records[0]
	if err := d.Service.Set(ctx, record.Category, record.Key, record.Value); err != nil {
		return fmt.Errorf("更新设置失败: %w", err)
	}
	if input.Category == service.CategoryServer && input.Key == "lan_access" {
		// 单项开关跳过通用回调。校验和保存期间可能已有另一批设置发布，
		// 与发布共用锁，取得最新配置后再同步，不能持锁调用 Service.Set。
		if d.ConfigLock != nil {
			d.ConfigLock.Lock()
			defer d.ConfigLock.Unlock()
		}
		api.current().SyncLANAccessGate()
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 设置已更新", "category", input.Category, "key", input.Key)
	}

	return nil
}

// BatchUpdateSettings 批量更新设置
func (api API) BatchUpdateSettings(input BatchUpdateSettingsInput) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	records, err := d.prepareUpdates(ctx, input.Settings, true)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}
	if err := d.Service.UpdateAndApply(ctx, records); err != nil {
		return fmt.Errorf("批量更新设置失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 设置已批量更新并应用", "count", len(records))
	}

	return nil
}

// ResetCategorySettings 重置分类设置为默认值
func (api API) ResetCategorySettings(category string) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.validateLANAccessReset(ctx, category); err != nil {
		return err
	}

	if err := d.Service.ResetCategory(ctx, category); err != nil {
		return fmt.Errorf("重置设置失败: %w", err)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 设置分类已重置", "category", category)
	}

	return nil
}

// GetPortInfo 获取端口信息
func (api API) GetPortInfo() PortInfo {
	d, release := api.read()
	defer release()

	// 默认值
	info := PortInfo{
		PreferredPort: 8087,
		ActualPort:    8087,
		IsDefault:     true,
		WasOccupied:   false,
		LANAddresses:  []string{},
	}
	if d.Config != nil {
		info.PreferredPort = d.Config.Server.Port
		info.ActualPort = d.Config.Server.Port
	}

	if d.PortManager != nil {
		portInfo := d.PortManager.GetPortInfo()
		info = PortInfo{
			PreferredPort:   portInfo.PreferredPort,
			ActualPort:      portInfo.ActualPort,
			IsDefault:       portInfo.IsDefault,
			WasOccupied:     portInfo.WasOccupied,
			LANAccessActive: portInfo.LANAccessActive,
			LANAddresses:    []string{},
		}
	}
	info.LANAccess, info.LANTokenConfigured = d.LANAccessState()
	if info.LANAccessActive {
		info.LANAddresses = privateLANAddresses(info.ActualPort)
	}

	return info
}

func privateLANAddresses(port int) []string {
	addresses := make(map[string]struct{})
	interfaces, err := net.Interfaces()
	if err != nil {
		return []string{}
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		ifaceAddresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, ifaceAddress := range ifaceAddresses {
			prefix, err := netip.ParsePrefix(ifaceAddress.String())
			if err != nil {
				continue
			}
			addr := prefix.Addr().Unmap()
			if !addr.Is4() || !addr.IsPrivate() {
				continue
			}
			addresses["http://"+net.JoinHostPort(addr.String(), strconv.Itoa(port))] = struct{}{}
		}
	}
	result := make([]string, 0, len(addresses))
	for address := range addresses {
		result = append(result, address)
	}
	sort.Strings(result)
	return result
}

// UpdatePreferredPort 更新首选端口（需要重启生效）
func (api API) UpdatePreferredPort(port int) error {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return fmt.Errorf("设置服务未启用")
	}

	// 验证端口范围
	if port < 1 || port > 65535 {
		return fmt.Errorf("端口号必须在 1-65535 之间")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := d.Service.Set(ctx, service.CategoryServer, "preferred_port", fmt.Sprintf("%d", port)); err != nil {
		return fmt.Errorf("更新首选端口失败: %w", err)
	}

	// 更新 PortManager
	if d.PortManager != nil {
		d.PortManager.SetPreferredPort(port)
	}

	if d.Logger != nil {
		d.Logger.Info("✅ 首选端口已更新（需要重启生效）", "port", port)
	}

	return nil
}

// CheckPortAvailable 检查端口是否可用
func (api API) CheckPortAvailable(port int) bool {
	return utils.IsPortAvailable(port)
}

// settingRecordToInfo 将数据库记录转换为前端 Info 结构
func settingRecordToInfo(r *store.SettingRecord) SettingInfo {
	info := SettingInfo{
		ID:              r.ID,
		Category:        r.Category,
		Key:             r.Key,
		Value:           r.Value,
		ValueType:       r.ValueType,
		Label:           r.Label,
		Description:     r.Description,
		DisplayOrder:    r.DisplayOrder,
		RequiresRestart: r.RequiresRestart,
	}
	if r.ValueType == service.ValueTypePassword {
		info.SecretConfigured = r.Value != ""
		info.Value = ""
	}

	info.CreatedAt = timezonepolicy.FormatAPI(r.CreatedAt)
	info.UpdatedAt = timezonepolicy.FormatAPI(r.UpdatedAt)

	return info
}
