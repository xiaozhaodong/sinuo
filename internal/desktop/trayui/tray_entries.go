package trayui

import (
	"errors"
	"fmt"

	"sinuo/internal/api/claudeentry"
	"sinuo/internal/api/codexaccess"
	"sinuo/internal/tray"
)

// 托盘对两个独立入口（Claude Code 入口、Codex 独立入口）的读取与写入。
// 写入前重新读取最新状态；Codex 带上菜单展示时的 revision，配置已变化就拒绝，不按过期菜单写入。

// trayConfirm 是写入前的原生确认框；Destructive 时默认按钮为「取消」。
type trayConfirm struct {
	Title, Message, Confirm string
	Destructive             bool
}

// trayConfirmFunc 弹出确认并返回是否继续；测试中注入假实现。
type trayConfirmFunc func(trayConfirm) bool

// trayWarning 表示写入已生效、但结果需要提醒（例如已保存但运行态未确认），用警告框而不是错误框展示。
type trayWarning struct{ message string }

func (w trayWarning) Error() string { return w.message }

var errTrayCodexEntryStale = errors.New("Codex 独立入口状态已变化，请重新打开托盘菜单")

type trayClaudeEntryAPI interface {
	GetClaudeCodeEntryStatus() (claudeentry.ClaudeCodeEntryInfo, error)
	PreviewClaudeCodeAccess(claudeentry.ClaudeCodeEntryInput) (claudeentry.ClaudeCodeAccessPreview, error)
	SaveClaudeCodeEntrySettings(claudeentry.ClaudeCodeEntryInput) (claudeentry.ClaudeCodeEntryInfo, error)
}

type trayCodexEntryAPI interface {
	GetCodexSubscriptionProxyConfig() (codexaccess.CodexSubscriptionProxyConfigInfo, error)
	GetCodexSubscriptionProxyStatus() (codexaccess.CodexSubscriptionProxyStatusInfo, error)
	SaveCodexSubscriptionProxyConfig(codexaccess.CodexSubscriptionProxyConfigInput, int64) (codexaccess.CodexSubscriptionProxySaveResultInfo, error)
}

func setTrayClaudeEntryEnabled(api trayClaudeEntryAPI, enabled bool, confirm trayConfirmFunc) error {
	current, err := api.GetClaudeCodeEntryStatus()
	if err != nil || current.Enabled == enabled {
		return err
	}
	input := claudeentry.ClaudeCodeEntryInput{Enabled: enabled, AccessAction: "enable"}
	if !enabled {
		input.AccessAction = "disable"
	}
	preview, err := api.PreviewClaudeCodeAccess(input)
	if err != nil {
		return err
	}
	if preview.Blocker != "" {
		return errors.New(preview.Blocker)
	}
	label := "启用"
	if !enabled {
		label = "停用"
	}
	message := fmt.Sprintf("%s\n\n用户设置：%s\n原地址：%s\n目标地址：%s", preview.Message, preview.Path, preview.Before, preview.After)
	if preview.Changes {
		message += "\n\n地址变更后请重启 Claude Code。"
	}
	if !confirm(trayConfirm{Title: label + " Claude Code 入口", Confirm: label, Destructive: !enabled, Message: message}) {
		return nil
	}
	input.PreviewToken = preview.Token
	info, err := api.SaveClaudeCodeEntrySettings(input)
	if err != nil {
		return err
	}
	if info.ClientRestart {
		return trayWarning{"Claude Code 地址已更新。请重启 Claude Code。"}
	}
	return nil
}

var codexEntryStateLabels = map[string]string{"stopped": "未运行", "starting": "启动中", "draining": "停用中", "failed": "启动失败"}

// codexEntryState 与请求页 modeSwitchBlockReason 同一口径：运行中且配置与运行态一致才可切换模式；
// 配置停用且运行态已停稳是正常终态，可以重新启用；其余状态只读。
func codexEntryState(config codexaccess.CodexSubscriptionProxyConfigInfo, status codexaccess.CodexSubscriptionProxyStatusInfo) (state, label string) {
	switch {
	case !config.Initialized:
		return tray.CodexEntryHidden, ""
	case !config.AccessConfigured || config.Revision < 1:
		return tray.CodexEntryUnavailable, "尚未完成设置"
	case !config.Enabled && status.State == "stopped":
		return tray.CodexEntryStopped, ""
	case !config.Enabled && status.State == "running":
		return tray.CodexEntryUnavailable, "停用中"
	case status.State != "running":
		if label = codexEntryStateLabels[status.State]; label == "" {
			label = "状态未知"
		}
		return tray.CodexEntryUnavailable, label
	case !status.Enabled || status.Mode != config.Mode || status.Revision != config.Revision ||
		(config.Mode != "pool" && config.Mode != "subscription"):
		return tray.CodexEntryUnavailable, "状态待确认"
	}
	return tray.CodexEntryReady, ""
}

func readTrayCodexEntry(api trayCodexEntryAPI) (codexaccess.CodexSubscriptionProxyConfigInfo, codexaccess.CodexSubscriptionProxyStatusInfo, error) {
	config, err := api.GetCodexSubscriptionProxyConfig()
	if err != nil || !config.Initialized {
		return config, codexaccess.CodexSubscriptionProxyStatusInfo{}, err
	}
	status, err := api.GetCodexSubscriptionProxyStatus()
	return config, status, err
}

func (t *Controller) readCodexEntry(s *tray.Snapshot) {
	config, status, err := readTrayCodexEntry(t.host.Codex)
	if err != nil {
		s.CodexEntryState, s.CodexEntryLabel = tray.CodexEntryUnavailable, "读取失败"
		return
	}
	s.CodexEntryState, s.CodexEntryLabel = codexEntryState(config, status)
	s.CodexEntryMode, s.CodexEntryPort, s.CodexEntryRevision = config.Mode, config.ListenPort, config.Revision
}

// readCodexEntryAt 读取最新状态，并要求 revision 与菜单一致、状态为 want。
func readCodexEntryAt(api trayCodexEntryAPI, revision int64, want string) (codexaccess.CodexSubscriptionProxyConfigInfo, codexaccess.CodexSubscriptionProxyStatusInfo, error) {
	config, status, err := readTrayCodexEntry(api)
	if err != nil {
		return config, status, err
	}
	state, label := codexEntryState(config, status)
	switch {
	case config.Revision != revision:
		return config, status, errTrayCodexEntryStale
	case state == tray.CodexEntryUnavailable:
		return config, status, fmt.Errorf("Codex 独立入口%s，请到主窗口查看", label)
	case state != want:
		return config, status, errTrayCodexEntryStale
	}
	return config, status, nil
}

func codexModeConfirm(config codexaccess.CodexSubscriptionProxyConfigInfo, status codexaccess.CodexSubscriptionProxyStatusInfo, mode string) trayConfirm {
	effect := "Responses 使用客户端自带的本次凭据直连 ChatGPT Codex 后端。正文按当前隐私设置处理，账号池策略继续供主端口使用。"
	if mode == "pool" {
		effect = "Responses 发往账号池选中的上游，客户端身份头始终剥离；正文按当前隐私设置处理。账号不可用时按现有池策略处理，不会自动切回订阅。"
	}
	target := tray.CodexEntryModeLabel(mode)
	return trayConfirm{
		Title: fmt.Sprintf("Codex 独立入口：%s → %s", tray.CodexEntryModeLabel(config.Mode), target),
		Message: fmt.Sprintf("全局生效于所有使用独立入口（:%d）的 Codex 客户端，仅切换精确匹配的 Responses 请求；主端口的账号池路由不受影响。\n\n%s\n\n"+
			"HTTP 从下一请求生效，已建立的 WS 在重连后生效，其他接口继续订阅透传，在途请求保持原行为。当前底层 WS 连接数：%d（含上下游两侧）。",
			config.ListenPort, effect, status.ActiveWebSockets),
		Confirm: "确认切换到" + target,
	}
}

func switchTrayCodexEntryMode(api trayCodexEntryAPI, action tray.Action, confirm trayConfirmFunc) error {
	config, status, err := readCodexEntryAt(api, action.ID, tray.CodexEntryReady)
	if err != nil || config.Mode == action.Mode {
		return err
	}
	if !confirm(codexModeConfirm(config, status, action.Mode)) {
		return nil
	}
	// 只改模式，启用意图、监听地址与 WS 压缩沿用读到的配置；后端按 revision 做 CAS
	result, err := api.SaveCodexSubscriptionProxyConfig(codexaccess.CodexSubscriptionProxyConfigInput{Enabled: config.Enabled, Mode: action.Mode,
		ListenHost: config.ListenHost, ListenPort: config.ListenPort, WSCompression: config.WSCompression}, config.Revision)
	if err != nil {
		return err
	}
	after, afterStatus, err := readTrayCodexEntry(api)
	if err == nil {
		state, _ := codexEntryState(after, afterStatus)
		if state == tray.CodexEntryReady && after.Mode == action.Mode && after.Revision == result.Config.Revision {
			return nil
		}
	}
	detail := "配置或运行态已变化"
	if err != nil {
		detail = err.Error()
	} else if afterStatus.LastError != "" {
		detail = afterStatus.LastError
	}
	return trayWarning{fmt.Sprintf("模式已保存，但尚未确认运行态：%s。请到主窗口刷新查看，已有 WS 在重连后生效。", detail)}
}
