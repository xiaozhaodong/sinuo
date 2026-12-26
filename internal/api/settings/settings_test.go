package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/codexidentity"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

func TestSettingsList_HidesDesktopSettingsNotSupportedHere(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	all, err := app.GetAllSettings()
	if err != nil {
		t.Fatal(err)
	}
	byCategory, err := app.GetSettingsByCategory(service.CategoryDesktop)
	if err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string][]SettingInfo{"GetAllSettings": all, "GetSettingsByCategory": byCategory} {
		listed := map[string]bool{}
		for _, item := range list {
			if item.Category == service.CategoryDesktop {
				listed[item.Key] = true
			}
		}
		if !listed["close_to_tray"] || listed["tray_hint_shown"] {
			t.Fatalf("%s: 关窗驻留应展示，内部提示标记不展示: %v", name, listed)
		}
		for _, key := range []string{"request_animation", "system_notifications", "menubar_label"} {
			if listed[key] != (runtime.GOOS == "darwin") {
				t.Fatalf("%s: %s 只在 macOS 展示（当前 %s）: %v", name, key, runtime.GOOS, listed)
			}
		}
	}
}

func TestSettingsAPI_IdentityPolicyUpdatedBeforeCallback(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	ctx := context.Background()
	before, err := app.Service.CodexIdentityPolicySnapshot(ctx)
	if err != nil || before.Mode() != codexidentity.IdentityModeAuto {
		t.Fatalf("预热自动身份策略失败: %v", err)
	}
	var published []codexidentity.Policy
	app.Service.SetOnChangeCallback(func() {
		current, err := app.Service.CodexIdentityPolicySnapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		published = append(published, current)
	})
	mode := UpdateSettingInput{Category: service.CategoryCodexIdentity, Key: "mode", Value: "enabled"}
	if err := app.UpdateSetting(mode); err != nil {
		t.Fatal(err)
	}
	if len(published) != 1 || published[0].Mode() != codexidentity.IdentityModeEnabled || before.Mode() != codexidentity.IdentityModeAuto {
		t.Fatal("同步回调应读取新策略，已取得的请求快照仍保持旧策略")
	}
	mode.Value = "disabled"
	if err := app.BatchUpdateSettings(BatchUpdateSettingsInput{Settings: []UpdateSettingInput{
		mode, {Category: service.CategoryCodexIdentity, Key: "compat_version", Value: "invalid"},
	}}); err == nil {
		t.Fatal("非法身份版本不能提交")
	}
	if current, err := app.Service.CodexIdentityPolicySnapshot(ctx); err != nil || current != published[0] || len(published) != 1 {
		t.Fatalf("无效批次不能发布新策略或触发回调: %v", err)
	}
	if err := app.ResetCategorySettings(service.CategoryCodexIdentity); err != nil {
		t.Fatal(err)
	}
	if len(published) != 2 || published[1] != before {
		t.Fatal("重置应恢复自动模式并保留原身份命名空间")
	}
	if err := app.Service.BatchSet(ctx, []*store.SettingRecord{{
		Category: service.CategoryCodexIdentity, Key: "mode", Value: "disabled",
	}}); err != nil {
		t.Fatal(err)
	}
	if current, err := app.Service.CodexIdentityPolicySnapshot(ctx); err != nil || current.Enabled || len(published) != 2 {
		t.Fatalf("BatchSet 应使缓存失效且不触发通用回调: %v", err)
	}
}

func TestSettingsAPI_ProvidersReadSavedCatalogs(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	providers := Providers{Service: app.Service}
	ctx := context.Background()
	claude := UpdateSettingInput{
		Category: service.CategoryClaudeModels, Key: service.ClaudeModelsCatalogKey,
		Value: `{"enabled":true,"models":[{"enabled":true,"id":" synthetic-claude ","display_name":" 测试模型 "}]}`,
	}
	if err := app.UpdateSetting(claude); err != nil {
		t.Fatal(err)
	}
	raw, err := providers.GetClaudeModelListResponse(ctx)
	var list service.ClaudeModelsListResponse
	if err != nil || json.Unmarshal(raw, &list) != nil || len(list.Data) != 1 || list.Data[0].ID != "synthetic-claude" || list.Data[0].DisplayName != "测试模型" {
		t.Fatalf("代理未读取规范化后的 Claude 模型: %v", err)
	}
	claude.Value = `{"models":[{"id":"bad model"}]}`
	if err := app.BatchUpdateSettings(BatchUpdateSettingsInput{Settings: []UpdateSettingInput{
		{Category: service.CategoryRetention, Key: "retention_days", Value: "7"}, claude,
	}}); err == nil || app.Service.GetInt(ctx, service.CategoryRetention, "retention_days", -1) != 0 {
		t.Fatal("模型名无效时不能部分保存同批其他设置")
	}
	input := SaveCodexModelCatalogInput{
		Enabled: true, Mode: service.CodexModelsModeLocal,
		Models: []CodexModelEntryInfo{{ID: "synthetic-codex", Enabled: true}},
	}
	if _, err := app.SaveCodexModelCatalog(input); err != nil {
		t.Fatal(err)
	}
	raw, local, err := providers.GetCodexModelListResponse(ctx)
	var codex service.CodexModelsListResponse
	if err != nil || !local || json.Unmarshal(raw, &codex) != nil || len(codex.Data) != 1 || codex.Data[0].ID != "synthetic-codex" {
		t.Fatalf("代理未读取最新的 Codex 模型目录: %v", err)
	}
	input.Mode = service.CodexModelsModePassthrough
	if _, err := app.SaveCodexModelCatalog(input); err != nil {
		t.Fatal(err)
	}
	if raw, local, err := providers.GetCodexModelListResponse(ctx); err != nil || local || raw != nil {
		t.Fatalf("切回透传后不应再返回本地目录: %v", err)
	}
}

func TestSettingsAPI_InputWindowSnapshotSurvivesCatalogChange(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	tracker, err := tracking.NewUsageTracker(&tracking.Config{
		Enabled: true, DatabasePath: ":memory:", BufferSize: 4, BatchSize: 1,
		FlushInterval: time.Hour, CleanupInterval: time.Hour, MaxRetry: 1,
		HotPool: &tracking.HotPoolSettings{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tracker.Close(); err != nil {
			t.Error(err)
		}
	})
	app.Config, app.Logger, app.Tracker = &config.Config{}, slog.Default(), tracker
	app.Service.SetOnChangeCallback(app.Apply)

	raw, err := os.ReadFile(filepath.Join("..", "..", "service", "testdata", "codex_capabilities_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Base json.RawMessage }
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	var metadata struct {
		Window int64 `json:"context_window"`
	}
	if err := json.Unmarshal(fixture.Base, &metadata); err != nil || metadata.Window <= 0 {
		t.Fatalf("测试目录应提供有效输入窗口: %v", err)
	}
	const model = "synthetic-window"
	input := SaveCodexModelCatalogInput{
		Enabled: true, Mode: service.CodexModelsModeLocal,
		Models: []CodexModelEntryInfo{{ID: model, Enabled: true, CapabilitiesJSON: string(fixture.Base)}},
	}
	if _, err := app.SaveCodexModelCatalog(input); err != nil {
		t.Fatal(err)
	}
	active := tracker.InputWindows.Snapshot()
	if active == nil || active(model) != metadata.Window {
		t.Fatal("保存本地模型后应同步发布输入窗口")
	}
	input.Mode = service.CodexModelsModePassthrough
	if _, err := app.SaveCodexModelCatalog(input); err != nil {
		t.Fatal(err)
	}
	if tracker.InputWindows.Snapshot() != nil || active(model) != metadata.Window {
		t.Fatal("切回透传应清空新请求的模型窗口，在途请求仍用旧快照")
	}
}
