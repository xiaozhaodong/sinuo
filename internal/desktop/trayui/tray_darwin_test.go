//go:build darwin && !server

package trayui

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"sinuo/internal/tray"
)

func TestTray_DarwinPanelSyncAndActionBridge(t *testing.T) {
	// 验证在无 AppKit 主循环的单测环境下安装钩子、注册图标与写入面板模型不会阻塞或崩溃。
	installDarwinTrayMenuHooks()
	if darwinTrayHasPermanentMenu() {
		t.Fatal("未创建 NSStatusItem 时不应报告常驻菜单已绑定")
	}
	registerDarwinTrayIcons()
	syncDarwinTrayPanel(tray.BuildPanel(tray.Snapshot{
		Running:       true,
		Address:       "127.0.0.1:8088",
		MainURL:       "http://127.0.0.1:8088",
		CloseToTray:   true,
		Active:        1,
		TodayRequests: 42,
		TodayCost:     3.25,
	}))

	var received tray.Action
	bindDarwinTrayActionHandler(func(action tray.Action) {
		received = action
	})
	t.Cleanup(unbindDarwinTrayActionHandler)

	if !dispatchDarwinTrayActionJSON(`{"Kind":"claude_binding","ID":7,"Mode":"manual_preferred","Target":"venlacy"}`) {
		t.Fatal("合法动作 JSON 应成功分发")
	}
	want := tray.Action{Kind: "claude_binding", ID: 7, Mode: "manual_preferred", Target: "venlacy"}
	if received != want {
		t.Fatalf("动作解析错误: got=%+v want=%+v", received, want)
	}
	if dispatchDarwinTrayActionJSON(`{}`) || dispatchDarwinTrayActionJSON(`not-json`) {
		t.Fatal("非法或空 Kind 的动作不得分发")
	}

	copied := ""
	ok := true
	bindDarwinTrayCopyHandler(func(text string) bool {
		copied = text
		return ok
	})
	t.Cleanup(unbindDarwinTrayCopyHandler)
	if !dispatchDarwinTrayCopyText("http://127.0.0.1:8088") || copied != "http://127.0.0.1:8088" {
		t.Fatalf("同步复制成功应返回 true: copied=%q", copied)
	}
	ok = false
	if dispatchDarwinTrayCopyText("http://127.0.0.1:8088") {
		t.Fatal("同步复制失败应返回 false")
	}

	refreshed := false
	bindDarwinTrayRefreshHandler(func() { refreshed = true })
	t.Cleanup(unbindDarwinTrayRefreshHandler)
	dispatchDarwinTrayRefreshBeforeOpen()
	if !refreshed {
		t.Fatal("打开前同步刷新回调未触发")
	}

	bindDarwinTrayRevealHandler(func(token, entryID string) (string, error) {
		if token == "{{SNU_0123456789abcdef0123456789abcdef}}" && entryID == "42" {
			return "sk-secret-synthetic-value", nil
		}
		return "", json.Unmarshal([]byte("bad"), new(any))
	})
	t.Cleanup(unbindDarwinTrayRevealHandler)
	if val, err := dispatchDarwinTrayRevealPrivacyValue("{{SNU_0123456789abcdef0123456789abcdef}}", "42"); err != nil || val != "sk-secret-synthetic-value" {
		t.Fatalf("按需查看原值回调异常: val=%q err=%v", val, err)
	}
	if _, err := dispatchDarwinTrayRevealPrivacyValue("", "42"); err == nil {
		t.Fatal("空 token 不得返回原值")
	}
}

func TestTray_DarwinRevealCardCopyRevalidatesEntry(t *testing.T) {
	const token = "{{SNU_0123456789abcdef0123456789abcdef}}"
	const entryID = "42"
	const secret = "sk-synthetic-live-value"

	valid := true
	copied := ""
	bindDarwinTrayRevealHandler(func(tok, id string) (string, error) {
		if !valid || tok != token || id != entryID {
			return "", errors.New("这条映射已失效，请刷新字典")
		}
		return secret, nil
	})
	t.Cleanup(unbindDarwinTrayRevealHandler)
	bindDarwinTrayCopyPrivacyHandler(func(tok, id string) error {
		if !valid || tok != token || id != entryID {
			return errors.New("这条映射已失效，请刷新字典")
		}
		copied = secret
		return nil
	})
	t.Cleanup(unbindDarwinTrayCopyPrivacyHandler)

	type cardCopyReport struct {
		RevealedAfterReveal     bool   `json:"revealed_after_reveal"`
		RevealedAfterCopy       bool   `json:"revealed_after_copy"`
		HasCachedValueAfterCopy bool   `json:"has_cached_value_after_copy"`
		ErrorAfterCopy          string `json:"error_after_copy"`
		CopyGreenFeedback       bool   `json:"copy_green_feedback"`
	}

	// 1. 映射有效时：先展开原值，再点击「复制」，校验通过并写入剪贴板。
	raw := testDarwinRevealCardCopyForTest(token, entryID, "sk-syn…alue")
	var okReport cardCopyReport
	if err := json.Unmarshal(raw, &okReport); err != nil {
		t.Fatalf("解析有效复制报告失败: %v", err)
	}
	if !okReport.RevealedAfterReveal || !okReport.RevealedAfterCopy || !okReport.CopyGreenFeedback || copied != secret {
		t.Fatalf("有效映射复制异常: report=%+v copied=%q", okReport, copied)
	}

	// 2. 展开后映射失效：点击「复制」必须拒绝写剪贴板，并清空卡片里的旧原值缓存。
	copied = ""
	bindDarwinTrayRevealHandler(func(tok, id string) (string, error) {
		// 模拟刚展开时有效，随后在点击复制前字典被清空或条目被淘汰。
		valid = false
		return secret, nil
	})
	raw = testDarwinRevealCardCopyForTest(token, entryID, "sk-syn…alue")
	var expiredReport cardCopyReport
	if err := json.Unmarshal(raw, &expiredReport); err != nil {
		t.Fatalf("解析失效复制报告失败: %v", err)
	}
	if !expiredReport.RevealedAfterReveal {
		t.Fatalf("展开阶段应先成功展示原值: %+v", expiredReport)
	}
	if copied != "" || expiredReport.RevealedAfterCopy || expiredReport.HasCachedValueAfterCopy ||
		expiredReport.CopyGreenFeedback || expiredReport.ErrorAfterCopy != "这条映射已失效，请刷新字典" {
		t.Fatalf("映射失效后原值卡片不得复制旧缓存且须清空已展示原值: report=%+v copied=%q", expiredReport, copied)
	}
}

func TestTray_DarwinOpenUsesOneFastSnapshot(t *testing.T) {
	snapshot := tray.Snapshot{}
	panel := tray.BuildPanel(snapshot)
	tc := &Controller{
		panel:        tray.BuildPanel(tray.Snapshot{StartupState: "正在启动"}),
		panelRefresh: make(chan struct{}, 1),
		immediate:    make(chan struct{}, 1),
		tooltip:      trayTooltip(panel.StatusText, tray.EvaluateIcon(snapshot)),
	}
	processed := make(chan struct{})
	reads := 0
	go func() {
		defer close(processed)
		select {
		case <-tc.panelRefresh:
			tc.refreshDarwinPanel(func() tray.Snapshot {
				reads++
				return snapshot
			}, true)
		case <-time.After(time.Second):
		}
	}()

	tc.refreshBeforeOpen()
	tc.panelRefreshMu.Lock()
	pending := tc.panelRefreshDone != nil
	tc.panelRefreshMu.Unlock()
	if pending {
		t.Fatal("快速快照应在打开前发布")
	}
	<-processed
	if reads != 1 || !reflect.DeepEqual(tc.panel, panel) || len(tc.immediate) != 0 {
		t.Fatalf("打开前应读取并发布一次快照: reads=%d panel=%+v immediate=%d", reads, tc.panel, len(tc.immediate))
	}
}

func TestTray_DarwinOpenTimeoutReusesBackgroundSnapshot(t *testing.T) {
	snapshot := tray.Snapshot{}
	panel := tray.BuildPanel(snapshot)
	tc := &Controller{
		panel:        tray.BuildPanel(tray.Snapshot{StartupState: "正在启动"}),
		panelRefresh: make(chan struct{}, 1),
		immediate:    make(chan struct{}, 1),
		tooltip:      trayTooltip(panel.StatusText, tray.EvaluateIcon(snapshot)),
	}
	started := make(chan struct{})
	release := make(chan struct{}, 1)
	defer func() {
		select {
		case release <- struct{}{}:
		default:
		}
	}()
	processed := make(chan struct{})
	go func() {
		defer close(processed)
		tc.refreshDarwinPanel(func() tray.Snapshot {
			close(started)
			<-release
			return snapshot
		}, false)
	}()
	<-started
	wait := tc.requestPanelRefresh()

	opened := make(chan struct{})
	go func() {
		tc.refreshBeforeOpen()
		close(opened)
	}()
	select {
	case <-opened:
	case <-time.After(time.Second):
		t.Fatal("打开等待应在后台读取完成前超时")
	}
	if !reflect.DeepEqual(tc.panel, tray.BuildPanel(tray.Snapshot{StartupState: "正在启动"})) ||
		tc.requestPanelRefresh() != wait || len(tc.panelRefresh) != 0 || len(tc.immediate) != 0 {
		t.Fatal("打开超时应保留旧视图，复用正在读取的快照")
	}
	release <- struct{}{}
	<-processed
	if !reflect.DeepEqual(tc.panel, panel) {
		t.Fatal("超时后，后台完成的快照应供下次打开使用")
	}

	wait = tc.requestPanelRefresh()
	tc.refreshDarwinPanel(func() tray.Snapshot { return snapshot }, false)
	<-wait
	<-tc.panelRefresh
	tc.refreshDarwinPanel(func() tray.Snapshot {
		t.Fatal("已经由后台处理的打开请求不得再次读快照")
		return snapshot
	}, true)
}

type darwinMenuItemReport struct {
	Title               string                 `json:"title"`
	AccessibilityTitle  string                 `json:"accessibility_title"`
	PortTag             string                 `json:"port_tag"`
	Enabled             bool                   `json:"enabled"`
	Hidden              bool                   `json:"hidden"`
	AllowsKeyWhenHidden bool                   `json:"allows_key_when_hidden"`
	KeyEquivalent       string                 `json:"key_equivalent"`
	HasCmd              bool                   `json:"has_cmd"`
	HasAction           bool                   `json:"has_action"`
	ActionJSON          string                 `json:"action_json"`
	PerformedJSON       string                 `json:"performed_json"`
	ViewClass           string                 `json:"view_class"`
	Submenu             []darwinMenuItemReport `json:"submenu"`
}

type darwinMenuReport struct {
	Items      []darwinMenuItemReport `json:"items"`
	CmdOAction string                 `json:"cmd_o_action"`
	CmdQAction string                 `json:"cmd_q_action"`
}

func inspectDarwinMenu(t *testing.T, s tray.Snapshot) darwinMenuReport {
	t.Helper()
	raw := inspectDarwinTrayMenuForTest(tray.BuildPanel(s))
	if len(raw) == 0 {
		t.Fatal("trayPanelInspectMenuForTest 返回空结果")
	}
	var report darwinMenuReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("解析原生菜单检查结果失败: %v, raw=%s", err, string(raw))
	}
	return report
}

func decodeReportAction(t *testing.T, raw string) tray.Action {
	t.Helper()
	var act tray.Action
	if err := json.Unmarshal([]byte(raw), &act); err != nil {
		t.Fatalf("解析菜单项动作 JSON 失败: %v, raw=%q", err, raw)
	}
	return act
}

func findNativePerformedAction(t *testing.T, items []darwinMenuItemReport, want tray.Action) bool {
	t.Helper()
	for _, it := range items {
		if it.ViewClass == "" && !it.Hidden && it.Enabled && it.PerformedJSON != "" && decodeReportAction(t, it.PerformedJSON) == want {
			return true
		}
		if len(it.Submenu) > 0 && findNativePerformedAction(t, it.Submenu, want) {
			return true
		}
	}
	return false
}

func assertNoCustomViewOuterActions(t *testing.T, items []darwinMenuItemReport) {
	t.Helper()
	for _, it := range items {
		if it.ViewClass != "" && it.HasAction {
			t.Fatalf("自定义视图菜单项不得绑定外层 action（防止方向键高亮但回车/空格不执行）: %+v", it)
		}
		if len(it.Submenu) > 0 {
			assertNoCustomViewOuterActions(t, it.Submenu)
		}
	}
}

func TestTray_DarwinMenuKeyboardActionsAndShortcuts(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	// 1. 停止态：使用原生「打开 Sinuo (⌘O)」与「退出 Sinuo (⌘Q)」，方向键与快捷键均原生可用。
	stopped := inspectDarwinMenu(t, tray.Snapshot{Running: false})
	assertNoCustomViewOuterActions(t, stopped.Items)
	if stopped.CmdOAction == "" || decodeReportAction(t, stopped.CmdOAction) != (tray.Action{Kind: "navigate", Target: ""}) ||
		stopped.CmdQAction == "" || decodeReportAction(t, stopped.CmdQAction) != (tray.Action{Kind: "quit"}) {
		t.Fatalf("停止态原生菜单 ⌘O/⌘Q 分发动作错误: cmdO=%q cmdQ=%q", stopped.CmdOAction, stopped.CmdQAction)
	}
	if !findNativePerformedAction(t, stopped.Items, tray.Action{Kind: "navigate", Target: ""}) ||
		!findNativePerformedAction(t, stopped.Items, tray.Action{Kind: "quit"}) {
		t.Fatalf("停止态应提供原生可执行的打开与退出菜单项: %+v", stopped.Items)
	}

	// 2. 运行态：保留 4 格 Dock 与 B1 控件视觉，自定义视图不挂外层假 action；
	//    模型路由开关、入口切换、单步告警、固定目标冷却告警与 4 格动作全部有原生可执行 NSMenuItem。
	running := inspectDarwinMenu(t, tray.Snapshot{
		Running:               true,
		Now:                   now,
		Address:               "127.0.0.1:8088",
		MainURL:               "http://127.0.0.1:8088",
		ClaudeMode:            "manual_fixed",
		ClaudeTarget:          "packycode",
		Endpoints:             []tray.Endpoint{{Name: "packycode", Available: true, Status: "冷却中", CooldownUntil: now.Add(3 * time.Minute)}, {Name: "backup", Available: true}},
		Accounts:              []tray.Account{{ID: 1, Name: "cool", Enabled: true, HasCredential: true, Cooling: true, CooldownUntil: now.Add(4 * time.Minute)}},
		CodexRoutingAvailable: true,
		EntryEnabled:          false,
		EntryMode:             "subscription",
		EntryPort:             18088,
		CodexEntryState:       tray.CodexEntryReady,
		CodexEntryMode:        "pool",
		CodexEntryPort:        28088,
		CodexEntryRevision:    5,
		PrivacyAvailable:      true,
		PrivacyMode:           "redact",
		PrivacyRestoreEnabled: true,
		PrivacyDictEnabled:    true,
		PrivacyDictTotal:      1,
		PrivacyDictEntries: []tray.PrivacyRestoreEntry{{
			Token:          "{{SNU_0123456789abcdef0123456789abcdef}}",
			EntryID:        "9",
			MaskedValue:    "sk-pro…a1b2",
			TextCount:      2,
			LastRestoredAt: now,
		}},
	})
	assertNoCustomViewOuterActions(t, running.Items)
	if running.CmdOAction == "" || decodeReportAction(t, running.CmdOAction) != (tray.Action{Kind: "navigate", Target: ""}) ||
		running.CmdQAction == "" || decodeReportAction(t, running.CmdQAction) != (tray.Action{Kind: "quit"}) {
		t.Fatalf("运行态原生菜单 ⌘O/⌘Q 分发动作错误: cmdO=%q cmdQ=%q", running.CmdOAction, running.CmdQAction)
	}

	// 保留 4 格 Dock、分组头开关、入口分段与隐私保护模式自定义视图
	for _, cls := range []string{"SinuoDockView", "SinuoSectionHeaderView", "SinuoEntryView", "SinuoPrivacyModeView"} {
		if !slices.ContainsFunc(running.Items, func(it darwinMenuItemReport) bool {
			return it.ViewClass == cls && it.Enabled && !it.Hidden && !it.HasAction
		}) {
			t.Fatalf("运行态应保留 %s 且不绑定外层假 action: %+v", cls, running.Items)
		}
	}
	// 字典子项内嵌按需查看原值视图（同样不绑外层假 action）
	var hasRevealView func([]darwinMenuItemReport) bool
	hasRevealView = func(items []darwinMenuItemReport) bool {
		for _, it := range items {
			if it.ViewClass == "SinuoPrivacyRevealView" && it.Enabled && !it.HasAction {
				return true
			}
			if len(it.Submenu) > 0 && hasRevealView(it.Submenu) {
				return true
			}
		}
		return false
	}
	if !hasRevealView(running.Items) {
		t.Fatalf("内存回填字典子项应包含 SinuoPrivacyRevealView: %+v", running.Items)
	}

	// 顶层隐藏快捷键项使用 allowsKeyEquivalentWhenHidden，确保菜单追踪期原生触发
	hasHiddenCmdO := slices.ContainsFunc(running.Items, func(it darwinMenuItemReport) bool {
		return it.Hidden && it.AllowsKeyWhenHidden && it.KeyEquivalent == "o" && it.HasCmd && it.HasAction
	})
	hasHiddenCmdQ := slices.ContainsFunc(running.Items, func(it darwinMenuItemReport) bool {
		return it.Hidden && it.AllowsKeyWhenHidden && it.KeyEquivalent == "q" && it.HasCmd && it.HasAction
	})
	if !hasHiddenCmdO || !hasHiddenCmdQ {
		t.Fatalf("运行态应配置原生隐藏 ⌘O/⌘Q 菜单项: %+v", running.Items)
	}

	// 停用态 Claude Code 入口应为顶层原生子菜单，并带等宽端口样式
	if !slices.ContainsFunc(running.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Claude Code") &&
			it.PortTag == ":18088" && it.AccessibilityTitle == "Claude Code :18088，已停用 · 订阅直通" && len(it.Submenu) > 0
	}) {
		t.Fatalf("停用态 Claude Code 入口应为原生子菜单并渲染端口标签: %+v", running.Items)
	}

	// 单步告警直接为顶层原生可执行菜单项（无 custom view），方向键 + 回车/空格原生触发
	if !slices.ContainsFunc(running.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && !it.Hidden && it.Enabled && it.PerformedJSON != "" &&
			decodeReportAction(t, it.PerformedJSON) == (tray.Action{Kind: "account_cooldown", ID: 1})
	}) {
		t.Fatalf("单步告警应为顶层原生可执行菜单项: %+v", running.Items)
	}

	// 所有核心动作均存在原生可执行 NSMenuItem（经 performActionForItemAtIndex 实测分发）
	for _, want := range []tray.Action{
		{Kind: "model_routing", Target: "claude", Mode: "on"},
		{Kind: "model_routing", Target: "codex", Mode: "on"},
		{Kind: "entry", Mode: "endpoint"},
		{Kind: "entry_enable"},
		{Kind: "codex_entry", Mode: "subscription", ID: 5},
		{Kind: "codex_entry_disable", ID: 5},
		{Kind: "endpoint_cooldown", Target: "packycode"},
		{Kind: "claude", Mode: "auto"},
		{Kind: "navigate", Target: "requests"},
		{Kind: "navigate", Target: "logs"},
		{Kind: "navigate", Target: ""},
		{Kind: "privacy_mode", Mode: "disabled"},
		{Kind: "privacy_mode", Mode: "detect"},
		{Kind: "privacy_restore", Mode: "off"},
		{Kind: "privacy_copy_value", Target: "{{SNU_0123456789abcdef0123456789abcdef}}", Mode: "9"},
		{Kind: "copy", Target: "{{SNU_0123456789abcdef0123456789abcdef}}"},
		{Kind: "privacy_clear_dict"},
		{Kind: "navigate", Target: "privacy-restore"},
		{Kind: "navigate", Target: "privacy-protection"},
		{Kind: "quit"},
	} {
		if !findNativePerformedAction(t, running.Items, want) {
			t.Fatalf("缺少可经原生 NSMenuItem 触发的动作 %+v", want)
		}
	}

	// 3. Claude Code 运行中与 Codex 停用态：运行中入口在「更多」中保留原生动作；停用态 Codex 入口直接为顶层原生子菜单并带端口标签；不可用的 Codex 模型路由项保持禁用。
	mixed := inspectDarwinMenu(t, tray.Snapshot{
		Running:               true,
		EntryEnabled:          true,
		EntryRunning:          true,
		EntryMode:             "subscription",
		EntryPort:             18088,
		CodexRoutingAvailable: false,
		CodexEntryState:       tray.CodexEntryStopped,
		CodexEntryMode:        "subscription",
		CodexEntryPort:        28088,
		CodexEntryRevision:    11,
	})
	assertNoCustomViewOuterActions(t, mixed.Items)
	codexIdx := slices.IndexFunc(mixed.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Codex 入口") &&
			it.PortTag == ":28088" && it.AccessibilityTitle == "Codex 入口 :28088，已停用 · 订阅直通" && len(it.Submenu) > 0
	})
	if codexIdx < 0 {
		t.Fatalf("停用态 Codex 入口应与 Claude 一致为顶层原生子菜单并渲染端口标签: %+v", mixed.Items)
	}
	codexSub := mixed.Items[codexIdx].Submenu
	if !slices.ContainsFunc(codexSub, func(it darwinMenuItemReport) bool { return it.Title == "订阅直通" && !it.Enabled }) ||
		!slices.ContainsFunc(codexSub, func(it darwinMenuItemReport) bool { return it.Title == "账号池" && !it.Enabled }) ||
		!slices.ContainsFunc(codexSub, func(it darwinMenuItemReport) bool {
			return it.Title == "启用入口…" && it.Enabled && it.PerformedJSON != "" &&
				decodeReportAction(t, it.PerformedJSON) == (tray.Action{Kind: "codex_entry_enable", ID: 11})
		}) {
		t.Fatalf("停用态 Codex 子菜单应只读显示模式并原生可执行启用: %+v", codexSub)
	}
	for _, want := range []tray.Action{
		{Kind: "entry", Mode: "endpoint"},
		{Kind: "entry_disable"},
		{Kind: "codex_entry_enable", ID: 11},
	} {
		if !findNativePerformedAction(t, mixed.Items, want) {
			t.Fatalf("混合状态下缺少原生可执行动作 %+v", want)
		}
	}
	for _, forbidden := range []tray.Action{
		{Kind: "codex_entry", Mode: "subscription", ID: 11},
		{Kind: "codex_entry", Mode: "pool", ID: 11},
		{Kind: "model_routing", Target: "codex", Mode: "on"},
	} {
		if findNativePerformedAction(t, mixed.Items, forbidden) {
			t.Fatalf("禁用或不可用动作不得原生可执行: %+v", forbidden)
		}
	}

	// 4. 异常/链接态入口：Claude 监听失败（error+子菜单）与 Codex 不可用（link 非级联）均应透传端口并保留完整无障碍标题。
	degraded := inspectDarwinMenu(t, tray.Snapshot{
		Running:          true,
		EntryEnabled:     true,
		EntryRunning:     false,
		EntryMode:        "subscription",
		EntryPort:        18088,
		EntryListenError: "端口 18088 已被占用",
		CodexEntryState:  tray.CodexEntryUnavailable,
		CodexEntryLabel:  "尚未完成设置",
		CodexEntryPort:   28088,
	})
	assertNoCustomViewOuterActions(t, degraded.Items)
	if !slices.ContainsFunc(degraded.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Claude Code") &&
			it.PortTag == ":18088" && it.AccessibilityTitle == "Claude Code :18088，监听失败" && len(it.Submenu) > 0
	}) {
		t.Fatalf("Claude 监听失败入口应透传端口标签并保留无障碍标题: %+v", degraded.Items)
	}
	if !slices.ContainsFunc(degraded.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Codex 入口") &&
			it.PortTag == ":28088" && it.AccessibilityTitle == "Codex 入口 :28088，尚未完成设置" &&
			len(it.Submenu) == 0 && it.PerformedJSON != "" &&
			decodeReportAction(t, it.PerformedJSON) == (tray.Action{Kind: "navigate", Target: "codex-access"})
	}) {
		t.Fatalf("Codex 不可用链接入口应透传端口标签、保留无障碍标题并可跳转: %+v", degraded.Items)
	}

	// 5. 无端口的非级联错误项与极端长状态文案（窄宽度藏端口保入口名）均不得丢失无障碍标题。
	const longStatus = "一个非常长的异常状态描述用于验证窄宽度隐藏端口不截断入口名"
	narrow := inspectDarwinMenu(t, tray.Snapshot{
		Running:         true,
		EntryError:      "读取配置失败",
		EntryPort:       0,
		CodexEntryState: tray.CodexEntryUnavailable,
		CodexEntryLabel: longStatus,
		CodexEntryPort:  28088,
	})
	assertNoCustomViewOuterActions(t, narrow.Items)
	if !slices.ContainsFunc(narrow.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Claude Code") &&
			it.PortTag == "" && !it.Enabled && it.AccessibilityTitle == "Claude Code，读取失败"
	}) {
		t.Fatalf("无端口的非级联错误入口仍应保留包含右列状态的无障碍标题: %+v", narrow.Items)
	}
	if !slices.ContainsFunc(narrow.Items, func(it darwinMenuItemReport) bool {
		return it.ViewClass == "" && strings.HasPrefix(it.Title, "Codex 入口") &&
			it.PortTag == "" && it.AccessibilityTitle == "Codex 入口 :28088，"+longStatus
	}) {
		t.Fatalf("窄宽度隐藏端口时应保完整入口名并保留含端口的完整无障碍标题: %+v", narrow.Items)
	}
}
