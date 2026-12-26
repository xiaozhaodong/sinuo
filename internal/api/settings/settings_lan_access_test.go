package settings

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"sinuo/config"
	"sinuo/internal/middleware"
	"sinuo/internal/service"
	"sinuo/internal/utils"
)

func TestLANAccessSettings_ValidateEffectiveBatch(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	app.Config = &config.Config{}
	ctx := context.Background()

	err := app.validateLANAccessSettingUpdates(ctx, []UpdateSettingInput{{
		Category: service.CategoryServer, Key: "lan_access", Value: "true",
	}})
	if err == nil || !strings.Contains(err.Error(), "请先在「访问鉴权」中设置 Token") {
		t.Fatalf("expected missing-token validation error, got %v", err)
	}

	err = app.validateLANAccessSettingUpdates(ctx, []UpdateSettingInput{
		{Category: service.CategoryServer, Key: "lan_access", Value: "true"},
		{Category: service.CategoryAuth, Key: "token", Value: "  secret  "},
	})
	if err != nil {
		t.Fatalf("enabling LAN access with token should pass: %v", err)
	}

	if err := app.settingsStore.Set(ctx, service.CategoryServer, "lan_access", "true"); err != nil {
		t.Fatal(err)
	}
	if err := app.settingsStore.Set(ctx, service.CategoryAuth, "token", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := app.validateLANAccessSettingUpdates(ctx, []UpdateSettingInput{{
		Category: service.CategoryAuth, Key: "token", Value: "   ",
	}}); err == nil {
		t.Fatal("clearing token while LAN access is enabled should fail")
	}
}

func TestLANAccessSettings_UpdateAndResetGuards(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	app.Config = &config.Config{Auth: config.AuthConfig{Token: "secret"}}
	app.Logger = slog.Default()
	app.LANGate = middleware.NewLANAccessGate(app.Logger)
	app.PortManager = utils.NewPortManager(8087)
	app.LANGate.Update(true, "secret")
	if err := app.settingsStore.Set(context.Background(), service.CategoryServer, "lan_access", "true"); err != nil {
		t.Fatal(err)
	}
	if err := app.ResetCategorySettings(service.CategoryAuth); err == nil {
		t.Fatal("resetting auth while LAN access is enabled should fail")
	}

	if err := app.UpdateSetting(UpdateSettingInput{Category: service.CategoryServer, Key: "lan_access", Value: "false"}); err != nil {
		t.Fatalf("saving LAN access=false failed: %v", err)
	}
	enabled, _ := app.LANGate.State()
	if enabled {
		t.Fatal("saving LAN access=false should update the gate immediately")
	}
}

func TestGetPortInfo_ReportsLANRuntimeState(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	app.Config = &config.Config{Server: config.ServerConfig{Port: 8087}}
	app.PortManager = utils.NewPortManager(8087)
	app.PortManager.SetActualPort(8090)
	app.PortManager.SetLANAccessActive(true)
	app.LANGate = middleware.NewLANAccessGate(slog.Default())
	app.LANGate.Update(true, "secret")
	info := app.GetPortInfo()
	if !info.LANAccess || !info.LANAccessActive || !info.LANTokenConfigured || info.ActualPort != 8090 {
		t.Fatalf("unexpected port info: %+v", info)
	}
	if len(info.LANAddresses) == 0 {
		t.Log("no private LAN interface is available in this test environment")
	}
}

func TestLANAccessSettings_SingleAndBatchCallbacks(t *testing.T) {
	app := newImageGenerationSettingsTestApp(t)
	app.Config = &config.Config{}
	app.Logger = slog.Default()
	app.LANGate = middleware.NewLANAccessGate(app.Logger)
	app.PortManager = utils.NewPortManager(8087)
	app.PortManager.SetActualPort(8087)
	calls := 0
	app.Service.SetOnChangeCallback(func() {
		calls++
		app.Apply()
		app.SyncLANAccessGate()
	})
	for _, port := range []int{0, 65536} {
		if err := app.UpdatePreferredPort(port); err == nil {
			t.Fatal("非法首选端口不应保存")
		}
	}
	if err := app.UpdatePreferredPort(8091); err != nil {
		t.Fatal(err)
	}
	if info := app.GetPortInfo(); calls != 0 || info.PreferredPort != 8091 || info.ActualPort != 8087 {
		t.Fatal("首选端口应在重启后生效，单项保存不应触发通用回调")
	}
	lan := UpdateSettingInput{Category: service.CategoryServer, Key: "lan_access", Value: "true"}
	if err := app.BatchUpdateSettings(BatchUpdateSettingsInput{Settings: []UpdateSettingInput{
		lan, {Category: service.CategoryAuth, Key: "token", Value: "synthetic-lan-token"},
	}}); err != nil {
		t.Fatal(err)
	}
	if enabled, configured := app.LANAccessState(); calls != 1 || !enabled || !configured {
		t.Fatal("批量开启局域网并填写令牌应当只应用一次且立即生效")
	}
	lan.Value = "false"
	if err := app.UpdateSetting(lan); err != nil {
		t.Fatal(err)
	}
	if enabled, _ := app.LANAccessState(); enabled || calls != 1 {
		t.Fatal("单项关闭局域网必须立即关停访问，且跳过通用回调")
	}
	if err := app.ResetCategorySettings(service.CategoryAuth); err != nil || calls != 2 {
		t.Fatalf("关闭局域网后应允许重置鉴权并触发一次回调: %v", err)
	}
}
