package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"sinuo/internal/service"
)

type CodexModelEntryInfo struct {
	ID               string `json:"id"`
	Object           string `json:"object"`
	OwnedBy          string `json:"owned_by"`
	Source           string `json:"source"`
	Enabled          bool   `json:"enabled"`
	Deprecated       bool   `json:"deprecated"`
	DisplayName      string `json:"display_name"`
	Description      string `json:"description"`
	CapabilitiesJSON string `json:"capabilities_json"`
	// CapabilitiesError 只读：已保存能力无效的原因，保存时忽略。
	CapabilitiesError string `json:"capabilities_error"`
}

type CodexModelCatalogInfo struct {
	Enabled        bool                  `json:"enabled"`
	Mode           string                `json:"mode"`
	Models         []CodexModelEntryInfo `json:"models"`
	EffectiveCount int                   `json:"effective_count"`
}

type SaveCodexModelCatalogInput struct {
	Enabled bool                  `json:"enabled"`
	Mode    string                `json:"mode"`
	Models  []CodexModelEntryInfo `json:"models"`
}

func (api API) GetCodexModelCatalog() (CodexModelCatalogInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return CodexModelCatalogInfo{}, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	catalog, err := d.Service.GetCodexModelCatalog(ctx)
	if err != nil {
		return CodexModelCatalogInfo{}, err
	}
	return codexModelCatalogToInfo(catalog), nil
}

func (api API) SaveCodexModelCatalog(input SaveCodexModelCatalogInput) (CodexModelCatalogInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return CodexModelCatalogInfo{}, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	catalog, err := d.Service.SaveCodexModelCatalog(ctx, codexModelCatalogFromInput(input))
	if err != nil {
		return CodexModelCatalogInfo{}, err
	}
	if d.Logger != nil {
		d.Logger.Info("✅ Codex 模型目录已保存", "enabled", catalog.Enabled, "mode", catalog.Mode, "models", len(catalog.Models))
	}
	return codexModelCatalogToInfo(catalog), nil
}

func (api API) MergeDefaultCodexModelCatalog() (CodexModelCatalogInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return CodexModelCatalogInfo{}, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	catalog, err := d.Service.MergeDefaultCodexModelCatalog(ctx)
	if err != nil {
		return CodexModelCatalogInfo{}, err
	}
	if d.Logger != nil {
		d.Logger.Info("✅ Codex 官方模型预设已合并", "models", len(catalog.Models))
	}
	return codexModelCatalogToInfo(catalog), nil
}

func (api API) ResetCodexModelCatalog() (CodexModelCatalogInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return CodexModelCatalogInfo{}, fmt.Errorf("设置服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	catalog, err := d.Service.ResetCodexModelCatalog(ctx)
	if err != nil {
		return CodexModelCatalogInfo{}, err
	}
	if d.Logger != nil {
		d.Logger.Info("✅ Codex 模型目录已恢复官方预设", "models", len(catalog.Models))
	}
	return codexModelCatalogToInfo(catalog), nil
}

func (p Providers) GetCodexModelListResponse(ctx context.Context) ([]byte, bool, error) {
	if p.Service == nil {
		return nil, false, nil
	}

	catalog, err := p.Service.GetCodexModelCatalog(ctx)
	if err != nil {
		return nil, true, err
	}
	if !catalog.Enabled || catalog.Mode == service.CodexModelsModePassthrough {
		return nil, false, nil
	}

	response, skipped := catalog.BuildListResponse()
	if len(skipped) > 0 && p.Logger != nil {
		logger := p.Logger()
		for _, err := range skipped {
			logger.Warn("⚠️ Codex 模型能力无效，已从 models 中跳过", "error", err)
		}
	}
	payload, err := json.Marshal(response)
	if err != nil {
		return nil, true, fmt.Errorf("生成 Codex 模型列表失败: %w", err)
	}
	return payload, true, nil
}

func codexModelCatalogFromInput(input SaveCodexModelCatalogInput) service.CodexModelCatalog {
	models := make([]service.CodexModelEntry, 0, len(input.Models))
	for _, model := range input.Models {
		models = append(models, service.CodexModelEntry{
			ID:               model.ID,
			Object:           model.Object,
			OwnedBy:          model.OwnedBy,
			Source:           model.Source,
			Enabled:          model.Enabled,
			Deprecated:       model.Deprecated,
			DisplayName:      model.DisplayName,
			Description:      model.Description,
			CapabilitiesJSON: model.CapabilitiesJSON,
		})
	}
	return service.CodexModelCatalog{
		Enabled: input.Enabled,
		Mode:    input.Mode,
		Models:  models,
	}
}

func codexModelCatalogToInfo(catalog service.CodexModelCatalog) CodexModelCatalogInfo {
	normalized := service.NormalizeCodexModelCatalog(catalog)
	models := make([]CodexModelEntryInfo, 0, len(normalized.Models))
	for _, model := range normalized.Models {
		models = append(models, CodexModelEntryInfo{
			ID:                model.ID,
			Object:            model.Object,
			OwnedBy:           model.OwnedBy,
			Source:            model.Source,
			Enabled:           model.Enabled,
			Deprecated:        model.Deprecated,
			DisplayName:       model.DisplayName,
			Description:       model.Description,
			CapabilitiesJSON:  model.CapabilitiesJSON,
			CapabilitiesError: model.CapabilitiesError(),
		})
	}
	return CodexModelCatalogInfo{
		Enabled:        normalized.Enabled,
		Mode:           normalized.Mode,
		Models:         models,
		EffectiveCount: len(normalized.EffectiveModels()),
	}
}

// 目录只在设置加载或更新时解析。转发线程按模型读取不可变快照，无需启动数据库查询。
func (d Dependencies) applyInputWindows(ctx context.Context) {
	if !d.Tracker.TrackingEnabled() {
		return
	}
	catalog, err := d.Service.GetCodexModelCatalog(ctx)
	if err != nil {
		slog.Warn("输入构成无法读取模型窗口", "error", err)
		d.Tracker.InputWindows.Replace(nil)
		return
	}
	windows := make(map[string]int64)
	if catalog.Enabled && catalog.Mode == service.CodexModelsModeLocal {
		list, skipped := catalog.BuildListResponse()
		for _, err := range skipped {
			slog.Warn("输入构成跳过无效的模型窗口配置", "error", err)
		}
		for _, metadata := range list.Models {
			var entry struct {
				Model  string `json:"slug"`
				Window int64  `json:"context_window"`
			}
			if err := json.Unmarshal(metadata, &entry); err != nil {
				slog.Warn("无法解析模型窗口", "error", err)
				continue
			}
			if entry.Window > 0 && len(entry.Model) <= 256 {
				windows[entry.Model] = entry.Window
			}
		}
	}
	d.Tracker.InputWindows.Replace(windows)
}
