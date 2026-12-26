package trayui

import (
	"fmt"
	"strconv"

	"sinuo/internal/api/routing"
	"sinuo/internal/api/settings"
	"sinuo/internal/tray"
)

// executeTrayAction 只调用现有写入方法，不直接操作服务或数据库；confirm 用于入口操作与无启用映射时开启模型路由的确认。
// 解除冷却与端点页、账号页一致，一键执行、不弹确认。
func (t *Controller) executeTrayAction(action tray.Action, confirm trayConfirmFunc) error {
	switch action.Kind {
	case "claude":
		if action.Mode == "auto" {
			_, err := t.host.Routing.ClearClaudeRoutingOverride()
			return err
		}
		_, err := t.host.Routing.SetClaudeRoutingOverride(routing.SetClaudeRoutingOverrideInput{
			Mode: action.Mode, EndpointName: action.Target, FallbackEnabled: action.Mode == "manual_preferred",
		})
		return err
	case "claude_binding":
		return updateTrayClaudeBinding(t.host.Routing, action)
	case "codex_binding":
		return updateTrayCodexBinding(t.host.Routing, action)
	case "model_routing":
		return setTrayModelRouting(t.host.Routing, action, confirm)
	case "entry":
		_, err := t.host.Claude.SetClaudeCodeEntryMode(action.Mode)
		return err
	case "entry_enable", "entry_disable":
		return setTrayClaudeEntryEnabled(t.host.Claude, action.Kind == "entry_enable", confirm)
	case "codex_entry":
		return switchTrayCodexEntryMode(t.host.Codex, action, confirm)
	case "codex_entry_enable", "codex_entry_disable":
		if t.window == nil {
			return fmt.Errorf("桌面窗口未就绪")
		}
		target := "codex-access-disable"
		if action.Kind == "codex_entry_enable" {
			target = "codex-access-enable"
		}
		t.showWindow(target)
		return nil
	case "codex":
		return t.executeTrayCodexAction(action)
	case "endpoint_cooldown":
		return t.host.Endpoints.ClearEndpointCooldown(action.Target)
	case "account_cooldown":
		return t.host.Accounts.ClearUpstreamAccountCooldown(action.ID)
	case "menubar_label":
		if tray.NormalizeMenuBarMode(action.Mode) != action.Mode {
			return fmt.Errorf("未知的菜单栏文字模式: %s", action.Mode)
		}
		return t.host.Settings.UpdateSetting(settings.UpdateSettingInput{Category: "desktop", Key: "menubar_label", Value: action.Mode})
	case "close_to_tray":
		current, err := t.readTraySetting("close_to_tray", true)
		if err != nil {
			return err
		}
		return t.host.Settings.UpdateSetting(settings.UpdateSettingInput{Category: "desktop", Key: "close_to_tray", Value: strconv.FormatBool(!current)})
	case "privacy_mode":
		return setTrayPrivacyMode(t.host.Privacy, action.Mode)
	case "privacy_restore":
		return setTrayPrivacyRestore(t.host.Privacy, action.Mode)
	case "privacy_clear_dict":
		return clearTrayPrivacyDictionary(t.host.Privacy, confirm)
	}
	return fmt.Errorf("未知托盘操作: %s", action.Kind)
}

func (t *Controller) executeTrayCodexAction(action tray.Action) error {
	if action.Mode == "auto" {
		result, err := t.host.Accounts.EnableAutomaticAccountSelection()
		return trayActionResult(result.Success, result.Message, err)
	}
	result, err := t.host.Accounts.PinUpstreamAccountSelection(action.ID)
	return trayActionResult(result.Success, result.Message, err)
}

func trayActionResult(success bool, message string, err error) error {
	if err != nil {
		return err
	}
	if !success {
		return fmt.Errorf("操作未生效: %s", message)
	}
	return nil
}

type trayBindingAPI interface {
	ListModelRouteBindings() ([]routing.ModelRouteBindingInfo, error)
	UpdateModelRouteBinding(int64, routing.ModelRouteBindingInput) error
	ListCodexModelRouteBindings() ([]routing.CodexModelRouteBindingInfo, error)
	UpdateCodexModelRouteBinding(int64, routing.CodexModelRouteBindingInput) error
}

func updateTrayClaudeBinding(api trayBindingAPI, action tray.Action) error {
	bindings, err := api.ListModelRouteBindings()
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.AssignmentID != action.ID {
			continue
		}
		if !b.Enabled {
			return fmt.Errorf("模型映射已停用，请到主窗口启用")
		}
		names := make([]string, 0, len(b.Endpoints))
		for _, ep := range b.Endpoints {
			names = append(names, ep.Name)
		}
		target := action.Target
		if action.Mode == "auto" {
			target = ""
		}
		return api.UpdateModelRouteBinding(b.AssignmentID, routing.ModelRouteBindingInput{
			Kind: b.Kind, Model: b.Model, TargetModel: b.TargetModel, Endpoints: names, Enabled: b.Enabled, Note: b.Note,
			RouteMode: action.Mode, RouteTarget: target,
		})
	}
	return fmt.Errorf("模型映射已被删除，请重新打开托盘菜单")
}

func updateTrayCodexBinding(api trayBindingAPI, action tray.Action) error {
	bindings, err := api.ListCodexModelRouteBindings()
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.AssignmentID != action.ID {
			continue
		}
		if !b.Enabled {
			return fmt.Errorf("模型绑定已停用，请到主窗口启用")
		}
		target := int64(0)
		if action.Mode != "auto" {
			target, err = strconv.ParseInt(action.Target, 10, 64)
			if err != nil || target <= 0 {
				return fmt.Errorf("无效的托盘账号目标")
			}
		}
		return api.UpdateCodexModelRouteBinding(b.AssignmentID, routing.CodexModelRouteBindingInput{
			Kind: b.Kind, Model: b.Model, AccountIDs: b.AccountIDs, MemberEnabled: b.MemberEnabled, Enabled: b.Enabled, Note: b.Note,
			RouteMode: action.Mode, RouteTargetID: target,
		})
	}
	return fmt.Errorf("模型绑定已被删除，请重新打开托盘菜单")
}
