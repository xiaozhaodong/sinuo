package trayui

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	privacyapi "sinuo/internal/api/privacy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tray"

	_ "modernc.org/sqlite"
)

type trayPrivacyAPIFake struct {
	settings  privacyapi.PrivacySettingsInfo
	readErr   error
	writeErr  error
	clearErr  error
	lastPatch store.PrivacySettingsPatch
	writes    int
	clears    int
}

func (f *trayPrivacyAPIFake) GetPrivacySettings() (privacyapi.PrivacySettingsInfo, error) {
	return f.settings, f.readErr
}

func (f *trayPrivacyAPIFake) PatchPrivacySettings(patch store.PrivacySettingsPatch) (privacyapi.PrivacySettingsInfo, bool, error) {
	f.lastPatch = patch
	if f.writeErr != nil {
		return privacyapi.PrivacySettingsInfo{}, false, f.writeErr
	}
	changed := false
	if patch.Mode != nil && *patch.Mode != f.settings.Mode {
		f.settings.Mode = *patch.Mode
		changed = true
	}
	if patch.ResponseRestoreEnabled != nil && *patch.ResponseRestoreEnabled != f.settings.ResponseRestoreEnabled {
		f.settings.ResponseRestoreEnabled = *patch.ResponseRestoreEnabled
		changed = true
	}
	if changed {
		f.writes++
	}
	return f.settings, changed, nil
}

func (f *trayPrivacyAPIFake) ClearPrivacyRestoreDictionary() error {
	f.clears++
	return f.clearErr
}

func TestTray_PrivacyModeAndRestorePatchOnlyTargetField(t *testing.T) {
	fake := &trayPrivacyAPIFake{
		settings: privacyapi.PrivacySettingsInfo{
			Mode:                   "disabled",
			ResponseRestoreEnabled: true,
		},
	}

	if err := setTrayPrivacyMode(fake, "redact"); err != nil {
		t.Fatalf("切换脱敏失败: %v", err)
	}
	if fake.writes != 1 || fake.lastPatch.Mode == nil || *fake.lastPatch.Mode != "redact" || fake.lastPatch.ResponseRestoreEnabled != nil {
		t.Fatalf("切换模式只应提交 Mode 列: %+v", fake.lastPatch)
	}
	if err := setTrayPrivacyMode(fake, "redact"); !errors.Is(err, errTrayActionSkipped) {
		t.Fatalf("重复切换相同模式应跳过: %v", err)
	}
	if err := setTrayPrivacyMode(fake, "unknown"); err == nil {
		t.Fatal("未知隐私模式应报错")
	}

	if err := setTrayPrivacyRestore(fake, "off"); err != nil {
		t.Fatalf("关闭响应回填失败: %v", err)
	}
	if fake.writes != 2 || fake.lastPatch.ResponseRestoreEnabled == nil || *fake.lastPatch.ResponseRestoreEnabled || fake.lastPatch.Mode != nil {
		t.Fatalf("切换响应回填只应提交 ResponseRestoreEnabled 列: %+v", fake.lastPatch)
	}
	if err := setTrayPrivacyRestore(fake, "off"); !errors.Is(err, errTrayActionSkipped) {
		t.Fatalf("重复切换相同响应回填状态应跳过: %v", err)
	}
}

func TestTray_PrivacyRestoreToggleDoesNotOverwriteConcurrentModeChange(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := service.NewPrivacyService(store.NewSQLitePrivacyStore(db))
	if err := svc.Initialize(context.Background()); err != nil {
		t.Fatalf("init privacy service failed: %v", err)
	}
	app := privacyapi.New(new(sync.RWMutex).RLocker(), func() privacyapi.Dependencies {
		return privacyapi.Dependencies{Privacy: svc}
	}, func(any) {})
	controller := newTrayTestController()
	controller.host.Privacy = app
	t.Cleanup(controller.Stop)

	// 初始为脱敏转发、回填关闭
	modeRedact, modeDetect := "redact", "detect"
	restoreOff := false
	if _, err := app.UpdatePrivacySettings(privacyapi.PrivacySettingsInput{
		Mode:                   &modeRedact,
		ResponseRestoreEnabled: &restoreOff,
	}); err != nil {
		t.Fatalf("seed settings failed: %v", err)
	}

	// 1. 主窗口将模式切为仅检测，随后托盘仅开启响应回填：模式必须保持仅检测，不被旧值写回脱敏转发。
	if _, err := app.UpdatePrivacySettings(privacyapi.PrivacySettingsInput{Mode: &modeDetect}); err != nil {
		t.Fatalf("main window update failed: %v", err)
	}
	restore := tray.Action{Kind: "privacy_restore", Mode: "on"}
	if err := controller.executeTrayAction(restore, nil); err != nil {
		t.Fatalf("tray toggle restore failed: %v", err)
	}
	if got := resolveSwitchReceipt(controller.receiptSources(), restore); got.Subject != "waiting_redact" {
		t.Fatalf("托盘回执应读取当前仅检测模式: %+v", got)
	}

	after, err := app.GetPrivacySettings()
	if err != nil {
		t.Fatalf("get settings failed: %v", err)
	}
	if after.Mode != "detect" || !after.ResponseRestoreEnabled {
		t.Fatalf("托盘开启回填不应覆盖主窗口刚保存的模式: %+v", after)
	}

	// 2. 反向场景：托盘切到脱敏并保持回填开启，主窗口仅修改扫描上限，不得覆盖脱敏与回填开关。
	redact := tray.Action{Kind: "privacy_mode", Mode: "redact"}
	if err := controller.executeTrayAction(redact, nil); err != nil {
		t.Fatalf("tray enable redact failed: %v", err)
	}
	if got := resolveSwitchReceipt(controller.receiptSources(), redact); got.Subject != "restore_active" {
		t.Fatalf("托盘回执应读取当前响应回填开关: %+v", got)
	}
	newScanMax := int64(8 * 1024 * 1024)
	if _, err := app.UpdatePrivacySettings(privacyapi.PrivacySettingsInput{ScanMaxBytes: &newScanMax}); err != nil {
		t.Fatalf("main window scan limit update failed: %v", err)
	}
	after, err = app.GetPrivacySettings()
	if err != nil {
		t.Fatalf("get settings after scan update failed: %v", err)
	}
	if after.Mode != "redact" || !after.ResponseRestoreEnabled || after.ScanMaxBytes != newScanMax {
		t.Fatalf("主窗口仅改扫描上限不应覆盖托盘刚开启的脱敏和回填: %+v", after)
	}
}

func TestTray_PrivacyClearDictRequiresConfirm(t *testing.T) {
	fake := &trayPrivacyAPIFake{}
	if err := clearTrayPrivacyDictionary(fake, func(c trayConfirm) bool {
		if !c.Destructive || c.Confirm != "清空字典" {
			t.Errorf("清空字典确认框配置异常: %+v", c)
		}
		return false
	}); !errors.Is(err, errTrayActionSkipped) {
		t.Fatalf("取消确认应返回跳过: %v", err)
	}
	if fake.clears != 0 {
		t.Fatal("取消确认不得清空字典")
	}
	if err := clearTrayPrivacyDictionary(fake, func(trayConfirm) bool { return true }); err != nil {
		t.Fatalf("确认后应成功清空: %v", err)
	}
	if fake.clears != 1 {
		t.Fatalf("应调用一次清空字典，实际 %d", fake.clears)
	}
}

func TestTray_PrivacyReceiptResolvesCurrentSettings(t *testing.T) {
	type combinedFake struct {
		*trayReceiptAPIFake
		*trayPrivacyAPIFake
	}
	fake := combinedFake{
		trayReceiptAPIFake: newTrayReceiptAPIFake(),
		trayPrivacyAPIFake: &trayPrivacyAPIFake{
			settings: privacyapi.PrivacySettingsInfo{Mode: "redact", ResponseRestoreEnabled: true},
		},
	}
	r := resolveSwitchReceipt(fake, tray.Action{Kind: "privacy_mode", Mode: "redact"})
	if r.Subject != "restore_active" {
		t.Fatalf("脱敏且回填开启时应标记 restore_active: %+v", r)
	}

	fake.settings = privacyapi.PrivacySettingsInfo{Mode: "detect", ResponseRestoreEnabled: true}
	r = resolveSwitchReceipt(fake, tray.Action{Kind: "privacy_restore", Mode: "on"})
	if r.Subject != "waiting_redact" {
		t.Fatalf("非脱敏模式下开启回填应标记 waiting_redact: %+v", r)
	}
}
