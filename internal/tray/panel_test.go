package tray

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildPanel_StoppedAndRecovery(t *testing.T) {
	s := runningSnapshot()
	s.Running = false
	p := BuildPanel(s)
	if p.Running || p.StatusText != "代理未运行" || p.Claude != nil || p.Codex != nil || len(p.Quotas) != 0 {
		t.Fatalf("未运行态不应输出运行区块: %+v", p)
	}
	s.Recovery = true
	if p = BuildPanel(s); p.Running || p.StatusText != "迁移恢复中" {
		t.Fatalf("迁移恢复态状态文案错误: %+v", p)
	}
	s.Recovery, s.StartupState = false, "正在启动"
	if p = BuildPanel(s); p.StatusText != "正在启动" {
		t.Fatalf("启动态状态文案错误: %+v", p)
	}
	s = runningSnapshot()
	s.Waiting, s.Active = true, 2
	p = BuildPanel(s)
	if !p.Waiting || p.StatusText != "退出中，等待 2 个请求" || p.QuitLabel != "退出 Sinuo…" {
		t.Fatalf("等待退出态应显示剩余请求数: %+v", p)
	}
}

func TestBuildPanel_QuotasAndTones(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	s := runningSnapshot()
	s.EntryEnabled, s.EntryRunning, s.EntryMode, s.EntryPort = true, true, "subscription", 18088
	s.EntryQuotaKnown = true
	s.EntryQuota5HLeft, s.EntryQuota7DLeft = f(62), f(80)
	s.Accounts = []Account{{ID: 1, Name: "team-main", Enabled: true, HasCredential: true, FiveHourUsed: f(38), WeeklyUsed: f(82)}}
	s.RecentAccountID = 1

	p := BuildPanel(s)
	if len(p.Quotas) != 2 {
		t.Fatalf("期望双列额度卡: %+v", p.Quotas)
	}
	if p.Quotas[0].Title != "Claude 订阅" || len(p.Quotas[0].Bars) != 2 || p.Quotas[0].Bars[0].Text != "62%" || p.Quotas[0].Bars[0].Tone != "ok" {
		t.Fatalf("Claude 订阅卡错误: %+v", p.Quotas[0])
	}
	if p.Quotas[1].Title != "Codex · team-main" || p.Quotas[1].Bars[1].Text != "18%" || p.Quotas[1].Bars[1].Tone != "danger" {
		t.Fatalf("Codex 低余量应标 danger: %+v", p.Quotas[1])
	}

	// free 账号只有 d7；api_key 账号显示无限额
	s.Accounts[0].Plan = "free"
	p = BuildPanel(s)
	if len(p.Quotas[1].Bars) != 1 || p.Quotas[1].Bars[0].Label != "d7" {
		t.Fatalf("free 账号只应显示 d7: %+v", p.Quotas[1])
	}
	s.Accounts[0].Provider = "api_key"
	p = BuildPanel(s)
	if p.Quotas[1].Note != "5h / d7 无限额" || len(p.Quotas[1].Bars) != 0 {
		t.Fatalf("api_key 应显示无限额说明: %+v", p.Quotas[1])
	}

	// Claude 重置与未知态
	s.EntryQuota5HReset, s.EntryQuota7DLeft = true, nil
	p = BuildPanel(s)
	if p.Quotas[0].Bars[0].Text != "待更新" || p.Quotas[0].Bars[1].Text != "未知" {
		t.Fatalf("重置与未知态展示错误: %+v", p.Quotas[0])
	}
}

func TestBuildPanel_AlertsQuickFixAndMultiCooldown(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	s := runningSnapshot()
	s.Now = now
	s.ClaudeMode = "auto"
	s.Endpoints = []Endpoint{{Name: "packycode", Available: true, Status: "冷却中", CooldownUntil: now.Add(3 * time.Minute)}}
	s.Accounts = []Account{
		{ID: 1, Name: "a", Enabled: true, HasCredential: true, Cooling: true, CooldownUntil: now.Add(5 * time.Minute)},
		{ID: 2, Name: "b", Enabled: true, HasCredential: true, Cooling: true, CooldownUntil: now.Add(10 * time.Minute)},
	}

	p := BuildPanel(s)
	if !p.Degraded || len(p.Alerts) != 2 {
		t.Fatalf("期望两侧各 1 条降级告警: %+v", p.Alerts)
	}
	if p.Alerts[0].QuickLabel != "解除冷却" || p.Alerts[0].QuickAction == nil || p.Alerts[0].QuickAction.Kind != "endpoint_cooldown" {
		t.Fatalf("仅单步解除冷却时应提供一键解除按钮: %+v", p.Alerts[0])
	}
	if p.Alerts[1].QuickAction != nil || len(p.Alerts[1].SubItems) < 3 {
		t.Fatalf("多目标冷却应提供子菜单选择解除: %+v", p.Alerts[1])
	}

	// 固定目标冷却时同时存在「解除冷却」与「改为自动调度」，告警应展开原生子菜单保留两条修复路径。
	s.ClaudeMode, s.ClaudeTarget = "manual_fixed", "packycode"
	s.Endpoints = []Endpoint{
		{Name: "packycode", Available: true, Status: "冷却中", CooldownUntil: now.Add(3 * time.Minute)},
		{Name: "backup", Available: true},
	}
	p = BuildPanel(s)
	if len(p.Alerts) < 1 || p.Alerts[0].QuickAction != nil {
		t.Fatalf("固定目标冷却应展开子菜单而非只留单按钮: %+v", p.Alerts)
	}
	hasClear := slices.ContainsFunc(p.Alerts[0].SubItems, func(it PanelSubItem) bool {
		return it.Action != nil && *it.Action == (Action{Kind: "endpoint_cooldown", Target: "packycode"}) && it.Subtitle != ""
	})
	hasAuto := slices.ContainsFunc(p.Alerts[0].SubItems, func(it PanelSubItem) bool {
		return it.Action != nil && *it.Action == (Action{Kind: "claude", Mode: "auto"}) && it.Title == "改为自动调度"
	})
	if !hasClear || !hasAuto {
		t.Fatalf("固定目标冷却子菜单应同时包含解除冷却与改为自动调度: %+v", p.Alerts[0].SubItems)
	}

	// 固定目标非冷却不可用（如缺失）只剩「切自动」单步修复，应保持一键内联按钮。
	s.ClaudeTarget = "missing"
	p = BuildPanel(s)
	if p.Alerts[0].QuickLabel != "切自动" || p.Alerts[0].QuickAction == nil || *p.Alerts[0].QuickAction != (Action{Kind: "claude", Mode: "auto"}) {
		t.Fatalf("固定目标非冷却不可用应提供一键切自动: %+v", p.Alerts[0])
	}
}

func TestBuildPanel_DisabledClaudeEntryAllowsModeSwitchBeforeEnable(t *testing.T) {
	s := runningSnapshot()
	s.EntryEnabled, s.EntryRunning, s.EntryMode, s.EntryPort = false, false, "subscription", 18088

	p := BuildPanel(s)
	entry := p.Claude.Entry
	if entry == nil || entry.Kind != "submenu" || entry.StatusText != "已停用" || entry.ModeText != "订阅直通" {
		t.Fatalf("停用态 Claude Code 入口应保留模式信息并展开子菜单: %+v", entry)
	}
	hasSubDisabled := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "订阅直通" && it.Checked && it.Disabled && it.Action != nil && *it.Action == (Action{Kind: "entry", Mode: "subscription"})
	})
	hasEndpointSwitch := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "端点" && !it.Checked && !it.Disabled && it.Action != nil && *it.Action == (Action{Kind: "entry", Mode: "endpoint"})
	})
	hasEnable := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "启用入口" && !it.Disabled && it.Action != nil && *it.Action == (Action{Kind: "entry_enable"})
	})
	if !hasSubDisabled || !hasEndpointSwitch || !hasEnable {
		t.Fatalf("停用态 Claude Code 入口子菜单应允许切换为端点并启用: %+v", entry.SubItems)
	}
}

func TestBuildPanel_StoppedCodexEntryMatchesClaudeSubmenuStyle(t *testing.T) {
	s := runningSnapshot()
	s.CodexEntryState, s.CodexEntryMode, s.CodexEntryPort, s.CodexEntryRevision = CodexEntryStopped, "subscription", 28088, 12

	p := BuildPanel(s)
	entry := p.Codex.Entry
	if entry == nil || entry.Kind != "submenu" || entry.Port != ":28088" || entry.StatusText != "已停用" || entry.ModeText != "订阅直通" {
		t.Fatalf("停用态 Codex 入口应与 Claude 一致展示已停用+模式并展开子菜单: %+v", entry)
	}
	hasSub := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "订阅直通" && it.Checked && it.Disabled && it.Action != nil &&
			*it.Action == (Action{Kind: "codex_entry", Mode: "subscription", ID: 12})
	})
	hasPool := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "账号池" && !it.Checked && it.Disabled && it.Action != nil &&
			*it.Action == (Action{Kind: "codex_entry", Mode: "pool", ID: 12})
	})
	hasEnable := slices.ContainsFunc(entry.SubItems, func(it PanelSubItem) bool {
		return it.Title == "启用入口…" && !it.Disabled && it.Action != nil &&
			*it.Action == (Action{Kind: "codex_entry_enable", ID: 12})
	})
	if !hasSub || !hasPool || !hasEnable {
		t.Fatalf("停用态 Codex 入口子菜单应只读展示已保存模式并提供启用: %+v", entry.SubItems)
	}
	if slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Action != nil && it.Action.Kind == "codex_entry_enable"
	}) {
		t.Fatalf("停用态 Codex 入口已为顶层原生子菜单，更多菜单不应重复出现启用项: %+v", p.MoreItems)
	}

	s.CodexEntryMode = "pool"
	if entry = BuildPanel(s).Codex.Entry; entry == nil || entry.ModeText != "账号池" {
		t.Fatalf("账号池停用态应保留账号池模式标签: %+v", entry)
	}
	s.CodexEntryMode = ""
	if entry = BuildPanel(s).Codex.Entry; entry == nil || entry.ModeText != "" {
		t.Fatalf("未知模式时停用态 ModeText 应留空以避免展示未知模式: %+v", entry)
	}
}

func TestBuildPanel_CodexPinnedAccountStatus(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		change func(*Account)
		mode   string
		value  string
		tone   string
	}{
		{"可调度", func(*Account) {}, "固定", "main", "fixed"},
		{"冷却中", func(a *Account) {
			a.Cooling, a.CooldownUntil = true, now.Add(3*time.Minute)
		}, "", "main · 冷却", "warn"},
		{"缺凭据", func(a *Account) { a.HasCredential = false }, "", "main · 无凭据", "warn"},
		{"鉴权失效", func(a *Account) { a.State = accountAuthDisabled }, "", "main · 已停用", "warn"},
		{"手动停用", func(a *Account) { a.Enabled = false }, "", "main · 已停用", "warn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := runningSnapshot()
			s.Now, s.RecentAccountID = now, 2
			s.Accounts = []Account{
				{ID: 1, Name: "main", Pinned: true, Enabled: true, HasCredential: true},
				{ID: 2, Name: "backup", Enabled: true, HasCredential: true},
			}
			tc.change(&s.Accounts[0])

			p := BuildPanel(s)
			row := p.Codex.Rows[0]
			if row.Mode != tc.mode || row.Value != tc.value || row.ValueTone != tc.tone {
				t.Fatalf("固定账号状态不符: %+v", row)
			}
			if p.Degraded || len(p.Alerts) != 0 {
				t.Fatalf("备用账号可调度时，整池不应降级: %+v", p.Alerts)
			}
			if !slices.ContainsFunc(row.SubItems, func(item PanelSubItem) bool {
				return item.Action != nil && *item.Action == (Action{Kind: "codex", Mode: "auto"}) && !item.Disabled && !item.Checked
			}) {
				t.Fatalf("固定状态下应能切回自动调度: %+v", row.SubItems)
			}
			s.Accounts = s.Accounts[:1]
			if p := BuildPanel(s); p.Degraded != (tc.tone == "warn") {
				t.Fatalf("整池降级应取决于是否存在可调度账号: %v", p.Degraded)
			}
		})
	}
}

func TestBuildPanel_ClaudeFixedEndpointStatus(t *testing.T) {
	s := runningSnapshot()
	s.ClaudeMode, s.ClaudeTarget = "manual_fixed", "deleted"
	if p := BuildPanel(s); !p.Degraded || p.Claude.Rows[0].Value != "deleted · 缺失" || p.Claude.Rows[0].ValueTone != "warn" || p.Claude.Rows[0].Mode != "" {
		t.Fatalf("全局固定端点缺失应告警，即使有其他端点: %+v", p.Claude.Rows[0])
	}

	s.ClaudeTarget = "relay"
	s.Endpoints[0].Available = false
	if p := BuildPanel(s); p.Claude.Rows[0].Value != "relay · 不可用" || p.Claude.Rows[0].ValueTone != "warn" {
		t.Fatalf("全局固定端点要求可用: %+v", p.Claude.Rows[0])
	}

	s.ClaudeModels = true
	s.ClaudeBindings = []Binding{{
		Name: "opus", Enabled: true, Mode: "manual_fixed", Target: "relay",
		Endpoints: []Endpoint{{Name: "relay", Status: "未参与自动调度"}},
	}}
	if p := BuildPanel(s); p.Degraded || p.Claude.Rows[0].Mode != "固定" || p.Claude.Rows[0].Value != "relay" || p.Claude.Rows[0].ValueTone != "fixed" {
		t.Fatalf("模型仍可固定到未参与自动调度的端点: %+v", p.Claude.Rows[0])
	}
}

func TestBuildPanel_RoutingEntriesMoreAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	s := runningSnapshot()
	s.Now = now
	s.MainURL, s.EntryURL = "http://127.0.0.1:8088", "http://127.0.0.1:18088"
	s.Active, s.TodayRequests, s.TodayFailed, s.TodayCost = 2, 128, 3, 12.4
	s.ClaudeModels = true
	s.ClaudeBindings = []Binding{
		{ID: 1, Name: "z-model", Enabled: true, Mode: "auto", LastTarget: "venlacy", Endpoints: []Endpoint{{Name: "venlacy"}}},
		{ID: 2, Name: "off", Enabled: false},
		{ID: 3, Name: "联网工具", Kind: "web_tools", Enabled: true, Mode: "manual_fixed", Target: "packycode", Endpoints: []Endpoint{{Name: "packycode", Status: "冷却中"}}},
	}
	s.EntryEnabled, s.EntryRunning, s.EntryMode, s.EntryPort = true, true, "subscription", 18088
	s.CodexEntryState, s.CodexEntryMode, s.CodexEntryPort, s.CodexEntryRevision = CodexEntryReady, "pool", 28088, 9
	s.MenuBarLabel = MenuBarCost
	s.UpdateVersion, s.UpdateState = "6.6.0", "available"
	s.Failovers = []FailoverEntry{{Key: "k", Text: "Claude 改用 venlacy", At: now.Add(-time.Minute), Count: 2}}

	p := BuildPanel(s)
	if p.PortBadge != ":8088" || p.StatsTarget != "requests-failed" || p.TodayCost != "$12.40" {
		t.Fatalf("头部指标与端口缩写错误: %+v", p)
	}
	if p.Claude == nil || !p.Claude.ShowToggle || !p.Claude.ToggleEnabled || p.Claude.DisabledNote != "1 条已停用" {
		t.Fatalf("Claude 分组头错误: %+v", p.Claude)
	}
	if len(p.Claude.Rows) != 2 || p.Claude.Rows[0].Name != "联网工具" || p.Claude.Rows[0].Value != "packycode · 冷却" || p.Claude.Rows[0].ValueTone != "warn" {
		t.Fatalf("联网工具应排最前且冷却标 warn: %+v", p.Claude.Rows)
	}
	if p.Claude.Entry == nil || p.Claude.Entry.Kind != "segmented" || len(p.Claude.Entry.Segments) != 2 || !p.Claude.Entry.Segments[0].Selected {
		t.Fatalf("Claude Code 运行中入口应为分段开关: %+v", p.Claude.Entry)
	}
	if p.Codex == nil || p.Codex.Entry == nil || p.Codex.Entry.Kind != "segmented" || p.Codex.Entry.Segments[0].Action.ID != 9 {
		t.Fatalf("Codex 入口应携带 revision: %+v", p.Codex)
	}
	if p.Update == nil || p.Update.Version != "6.6.0" || p.MoreBadge != "1 条切换" {
		t.Fatalf("更新与更多菜单徽章错误: update=%+v more=%q", p.Update, p.MoreBadge)
	}
	hasOpenKey := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.KeyEquivalent == "o" && it.Action != nil && *it.Action == (Action{Kind: "navigate", Target: ""})
	})
	hasQuitKey := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.KeyEquivalent == "q" && it.Action != nil && *it.Action == (Action{Kind: "quit"})
	})
	hasLogs := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Action != nil && *it.Action == (Action{Kind: "navigate", Target: "logs"})
	})
	hasClaudeModelToggle := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Title == "Claude 按模型路由" && it.Checked && !it.Disabled && it.Action != nil &&
			*it.Action == (Action{Kind: "model_routing", Target: "claude", Mode: "off"})
	})
	hasClaudeEntrySub := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Title == "Claude Code 入口" && slices.ContainsFunc(it.Children, func(c PanelSubItem) bool {
			return c.Title == "端点" && !c.Disabled && c.Action != nil && *c.Action == (Action{Kind: "entry", Mode: "endpoint"})
		})
	})
	hasCodexEntrySub := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Title == "Codex 入口" && slices.ContainsFunc(it.Children, func(c PanelSubItem) bool {
			return c.Title == "订阅直通" && !c.Disabled && c.Action != nil && *c.Action == (Action{Kind: "codex_entry", Mode: "subscription", ID: 9})
		})
	})
	if !hasOpenKey || !hasQuitKey || !hasLogs || !hasClaudeModelToggle || !hasClaudeEntrySub || !hasCodexEntrySub {
		t.Fatalf("更多子菜单应包含原生键盘可达的路由、入口与窗口项: %+v", p.MoreItems)
	}
	// 子菜单不应再包含字符画分段线
	for _, item := range p.Claude.Rows[0].SubItems {
		if strings.Contains(item.Title, "──") || strings.Contains(item.SectionHeader, "──") {
			t.Fatalf("B1 子菜单不应含字符画分段线: %+v", item)
		}
	}
	raw, err := json.Marshal(p)
	if err != nil || len(raw) == 0 {
		t.Fatalf("PanelModel 必须可序列化为 JSON: %v", err)
	}
}

func TestBuildPanel_SharesChoiceRulesWithBuild(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	used := 85.0
	s := runningSnapshot()
	s.Now = now
	s.ClaudeModels, s.CodexModels = false, false
	s.ClaudeMode, s.ClaudeTarget = "manual_preferred", "beta"
	s.Endpoints = []Endpoint{
		{Name: "hidden", Available: false},
		{Name: "beta", Priority: 1, Available: true, Status: "冷却中", CooldownUntil: now.Add(2 * time.Minute)},
		{Name: "alpha", Priority: 1, Available: true},
	}
	s.Accounts = []Account{
		{ID: 2, Name: "cold", Priority: 30, Enabled: true},
		{ID: 3, Name: "auth", Priority: 12, Enabled: true, State: "disabled_auth"},
		{ID: 1, Name: "main", Priority: 1, Enabled: true, Pinned: true, FiveHourUsed: &used},
	}
	legacy := Build(s)
	panel := BuildPanel(s)

	var legacyClaudeActs, panelClaudeActs []Action
	for _, c := range menuItem(t, legacy, "Claude  ").Children {
		if c.Action.Kind == "claude" {
			legacyClaudeActs = append(legacyClaudeActs, c.Action)
		}
	}
	for _, c := range panel.Claude.Rows[0].SubItems {
		if c.Action != nil && c.Action.Kind == "claude" {
			panelClaudeActs = append(panelClaudeActs, *c.Action)
		}
	}
	if len(legacyClaudeActs) == 0 || len(legacyClaudeActs) != len(panelClaudeActs) {
		t.Fatalf("Claude 候选项数量不一致: legacy=%+v panel=%+v", legacyClaudeActs, panelClaudeActs)
	}
	for i := range legacyClaudeActs {
		if legacyClaudeActs[i] != panelClaudeActs[i] {
			t.Fatalf("Claude 第 %d 项动作不一致: legacy=%+v panel=%+v", i, legacyClaudeActs[i], panelClaudeActs[i])
		}
	}

	var legacyCodexDisabled, panelCodexDisabled []bool
	for _, c := range menuItem(t, legacy, "Codex  ").Children {
		if c.Action.Kind == "codex" {
			legacyCodexDisabled = append(legacyCodexDisabled, c.Disabled)
		}
	}
	for _, c := range panel.Codex.Rows[0].SubItems {
		if c.Action != nil && c.Action.Kind == "codex" {
			panelCodexDisabled = append(panelCodexDisabled, c.Disabled)
		}
	}
	if len(legacyCodexDisabled) != len(panelCodexDisabled) {
		t.Fatalf("Codex 候选项数量不一致: legacy=%v panel=%v", legacyCodexDisabled, panelCodexDisabled)
	}
	for i := range legacyCodexDisabled {
		if legacyCodexDisabled[i] != panelCodexDisabled[i] {
			t.Fatalf("Codex 第 %d 项禁用状态不一致: legacy=%v panel=%v", i, legacyCodexDisabled, panelCodexDisabled)
		}
	}
}
