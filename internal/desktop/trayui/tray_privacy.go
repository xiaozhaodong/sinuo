package trayui

import (
	"fmt"
	"strings"

	privacyapi "sinuo/internal/api/privacy"
	"sinuo/internal/store"
)

type trayPrivacyAPI interface {
	PatchPrivacySettings(store.PrivacySettingsPatch) (privacyapi.PrivacySettingsInfo, bool, error)
	ClearPrivacyRestoreDictionary() error
}

func setTrayPrivacyMode(api trayPrivacyAPI, mode string) error {
	mode = strings.TrimSpace(strings.ToLower(mode))
	switch mode {
	case "disabled", "detect", "redact":
	default:
		return fmt.Errorf("未知的隐私保护模式: %s", mode)
	}
	_, changed, err := api.PatchPrivacySettings(store.PrivacySettingsPatch{Mode: &mode})
	if err != nil {
		return err
	}
	if !changed {
		return errTrayActionSkipped
	}
	return nil
}

func setTrayPrivacyRestore(api trayPrivacyAPI, mode string) error {
	var enabled bool
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case "on":
		enabled = true
	case "off":
		enabled = false
	default:
		return fmt.Errorf("未知的响应回填开关状态: %s", mode)
	}
	_, changed, err := api.PatchPrivacySettings(store.PrivacySettingsPatch{ResponseRestoreEnabled: &enabled})
	if err != nil {
		return err
	}
	if !changed {
		return errTrayActionSkipped
	}
	return nil
}

func clearTrayPrivacyDictionary(api trayPrivacyAPI, confirm trayConfirmFunc) error {
	if confirm == nil || !confirm(trayConfirm{
		Title:       "清空内存回填字典",
		Message:     "已发出的请求不受影响。清空后，此前只靠字典遮蔽的值会明文发出，旧占位符要等规则再次识别出原值才会换回。",
		Confirm:     "清空字典",
		Destructive: true,
	}) {
		return errTrayActionSkipped
	}
	return api.ClearPrivacyRestoreDictionary()
}
