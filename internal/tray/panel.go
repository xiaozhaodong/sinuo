package tray

import (
	"fmt"
	"math"
	"net"
	"strings"
	"time"
)

// PanelModel 是 macOS B1 控制中心风原生托盘菜单的纯数据模型。
// 排序、过滤、勾选、禁用与动作规则全部复用 choices.go 中的唯一真源，
// 本文件仅负责把共享规则整理为 B1 面板的区块结构。
type PanelModel struct {
	Running       bool                 `json:"running"`
	Degraded      bool                 `json:"degraded"`
	Waiting       bool                 `json:"waiting"`
	StatusText    string               `json:"status_text"`
	PortBadge     string               `json:"port_badge,omitempty"`
	CopyMainURL   string               `json:"copy_main_url,omitempty"`
	StatsError    bool                 `json:"stats_error"`
	Active        int                  `json:"active"`
	TodayRequests int64                `json:"today_requests"`
	TodayFailed   int64                `json:"today_failed"`
	TodayCost     string               `json:"today_cost"`
	StatsTarget   string               `json:"stats_target"`
	Quotas        []QuotaCard          `json:"quotas,omitempty"`
	Alerts        []PanelAlert         `json:"alerts,omitempty"`
	Claude        *PanelSection        `json:"claude,omitempty"`
	Codex         *PanelSection        `json:"codex,omitempty"`
	Privacy       *PanelPrivacySection `json:"privacy,omitempty"`
	Update        *PanelUpdate         `json:"update,omitempty"`
	MoreTitle     string               `json:"more_title,omitempty"`
	MoreBadge     string               `json:"more_badge,omitempty"`
	MoreItems     []PanelSubItem       `json:"more_items,omitempty"`
	QuitLabel     string               `json:"quit_label"`
}

// QuotaCard 是顶部双列额度模块中的单张卡片（Claude 订阅或 Codex 当前账号）。
type QuotaCard struct {
	Title string     `json:"title"`
	Note  string     `json:"note,omitempty"`
	Bars  []QuotaBar `json:"bars,omitempty"`
}

// QuotaBar 是一条 5h / d7 剩余额度细进度条。
type QuotaBar struct {
	Label   string `json:"label"`
	Percent *int   `json:"percent,omitempty"`
	Text    string `json:"text"`
	Tone    string `json:"tone"` // ok | warn | danger | muted
}

// PanelAlert 是降级告警：单步修复放内联按钮，存在多条修复选项时展开原生子菜单。
type PanelAlert struct {
	Reason      string         `json:"reason"`
	QuickLabel  string         `json:"quick_label,omitempty"`
	QuickAction *Action        `json:"quick_action,omitempty"`
	SubItems    []PanelSubItem `json:"sub_items,omitempty"`
}

// PanelSection 是 Claude 或 Codex 区块（分组头带按模型路由开关 + 路由行 + 独立入口行）。
type PanelSection struct {
	Title           string          `json:"title"`
	Tint            string          `json:"tint"` // claude | codex
	DisabledNote    string          `json:"disabled_note,omitempty"`
	ErrorText       string          `json:"error_text,omitempty"`
	ShowToggle      bool            `json:"show_toggle"`
	ToggleEnabled   bool            `json:"toggle_enabled"`
	ToggleAvailable bool            `json:"toggle_available"`
	ToggleAction    *Action         `json:"toggle_action,omitempty"`
	Rows            []PanelRouteRow `json:"rows,omitempty"`
	Entry           *PanelEntry     `json:"entry,omitempty"`
}

// PanelRouteRow 是一条标准原生级联菜单项（左柔色圆角图标 + 名称 + 右对齐策略值 + 子菜单）。
type PanelRouteRow struct {
	Icon      string         `json:"icon"`
	Tint      string         `json:"tint,omitempty"` // claude | codex | warn | ""
	Name      string         `json:"name"`
	Mode      string         `json:"mode,omitempty"`
	Value     string         `json:"value,omitempty"`
	ValueTone string         `json:"value_tone,omitempty"` // "" | fixed | warn
	Badge     string         `json:"badge,omitempty"`
	BadgeTone string         `json:"badge_tone,omitempty"`
	Disabled  bool           `json:"disabled,omitempty"`
	Action    *Action        `json:"action,omitempty"`
	SubItems  []PanelSubItem `json:"sub_items,omitempty"`
}

// PanelEntry 是独立入口行（运行中内联两段热切；停用展开原生模式/启用子菜单；异常只读或展开详情）。
type PanelEntry struct {
	Title      string         `json:"title"`
	Port       string         `json:"port,omitempty"`
	Kind       string         `json:"kind"` // segmented | submenu | link | error
	StatusText string         `json:"status_text,omitempty"`
	ModeText   string         `json:"mode_text,omitempty"`
	Segments   []PanelSegment `json:"segments,omitempty"`
	Action     *Action        `json:"action,omitempty"`
	SubItems   []PanelSubItem `json:"sub_items,omitempty"`
}

// PanelSegment 是独立入口内联分段控件的一个选项。
type PanelSegment struct {
	Label    string  `json:"label"`
	Selected bool    `json:"selected"`
	Disabled bool    `json:"disabled,omitempty"`
	Action   *Action `json:"action,omitempty"`
}

// PanelPrivacySection 是隐私保护区块：行内三段模式切换 + 内存回填字典级联菜单。
type PanelPrivacySection struct {
	Title      string         `json:"title"`
	Icon       string         `json:"icon"`
	Tint       string         `json:"tint,omitempty"` // "" | warn | accent
	StatusNote string         `json:"status_note,omitempty"`
	ErrorText  string         `json:"error_text,omitempty"`
	Segments   []PanelSegment `json:"segments,omitempty"`
	DictRow    *PanelRouteRow `json:"dict_row,omitempty"`
	ErrorRow   *PanelRouteRow `json:"error_row,omitempty"`
}

// PanelUpdate 是有新版本时的顶层显式入口。
type PanelUpdate struct {
	Title   string `json:"title"`
	Version string `json:"version"`
	Action  Action `json:"action"`
}

// PanelSubItem 是原生二级/偏好子菜单项，支持 macOS 14+ 分组标题、副标题与胶囊角标。
type PanelSubItem struct {
	Separator     bool           `json:"separator,omitempty"`
	SectionHeader string         `json:"section_header,omitempty"`
	Title         string         `json:"title,omitempty"`
	Subtitle      string         `json:"subtitle,omitempty"`
	SubTone       string         `json:"sub_tone,omitempty"` // "" | warn | danger
	Badge         string         `json:"badge,omitempty"`
	BadgeTone     string         `json:"badge_tone,omitempty"` // "" | danger | warn | accent
	Icon          string         `json:"icon,omitempty"`
	KeyEquivalent string         `json:"key_equivalent,omitempty"`
	Checked       bool           `json:"checked,omitempty"`
	Disabled      bool           `json:"disabled,omitempty"`
	RevealToken   string         `json:"reveal_token,omitempty"`
	RevealEntryID string         `json:"reveal_entry_id,omitempty"`
	RevealMasked  string         `json:"reveal_masked,omitempty"`
	Action        *Action        `json:"action,omitempty"`
	Children      []PanelSubItem `json:"children,omitempty"`
}

// BuildPanel 按当前快照构建 B1 原生控制中心菜单模型。
func BuildPanel(s Snapshot) PanelModel {
	_, status := statusTexts(s)
	quitLabel := "退出 Sinuo"
	if s.Waiting {
		quitLabel = "退出 Sinuo…"
	}
	model := PanelModel{
		Running:    s.Running && !s.Recovery,
		Waiting:    s.Waiting,
		StatusText: status,
		QuitLabel:  quitLabel,
	}
	if !s.Running || s.Recovery {
		return model
	}

	problems := Diagnose(s)
	model.Degraded = len(problems) > 0
	model.PortBadge = shortPortBadge(s.Address)
	model.CopyMainURL = s.MainURL
	model.StatsError = s.StatsError != ""
	model.Active = s.Active
	model.TodayRequests = s.TodayRequests
	model.TodayFailed = s.TodayFailed
	model.TodayCost = fmt.Sprintf("$%.2f", s.TodayCost)
	model.StatsTarget = "requests"
	if s.TodayFailed > 0 {
		model.StatsTarget = "requests-failed"
	}

	model.Quotas = buildPanelQuotas(s)
	model.Alerts = buildPanelAlerts(problems, s.Now)
	model.Claude = buildPanelClaude(s)
	model.Codex = buildPanelCodex(s)
	model.Privacy = buildPanelPrivacy(s)
	model.Update = buildPanelUpdate(s)
	model.MoreTitle, model.MoreBadge, model.MoreItems = buildPanelMore(s)
	return model
}

func shortPortBadge(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if host, port, err := net.SplitHostPort(address); err == nil && port != "" {
		switch host {
		case "", "0.0.0.0", "::", "127.0.0.1", "localhost", "::1":
			return ":" + port
		}
	}
	return address
}

func makeQuotaBar(label string, left *float64, reset bool) QuotaBar {
	if reset {
		return QuotaBar{Label: label, Text: "待更新", Tone: "muted"}
	}
	if left == nil {
		return QuotaBar{Label: label, Text: "未知", Tone: "muted"}
	}
	pct := int(math.Round(math.Max(0, math.Min(100, *left))))
	tone := "ok"
	if pct <= 20 {
		tone = "danger"
	} else if pct <= 45 {
		tone = "warn"
	}
	return QuotaBar{Label: label, Percent: &pct, Text: fmt.Sprintf("%d%%", pct), Tone: tone}
}

func remainingPtr(used *float64) *float64 {
	if used == nil {
		return nil
	}
	v := remainingPercent(*used)
	return &v
}

func buildPanelQuotas(s Snapshot) []QuotaCard {
	var cards []QuotaCard
	if s.EntryError == "" && s.EntryEnabled && s.EntryMode == "subscription" {
		card := QuotaCard{Title: "Claude 订阅"}
		if !s.EntryQuotaKnown {
			card.Note = "尚无额度数据"
		} else {
			card.Bars = []QuotaBar{
				makeQuotaBar("5h", s.EntryQuota5HLeft, s.EntryQuota5HReset),
				makeQuotaBar("d7", s.EntryQuota7DLeft, s.EntryQuota7DReset),
			}
		}
		cards = append(cards, card)
	}
	if !s.CodexModels && s.CodexError == "" {
		if account, ok := s.currentCodexAccount(); ok {
			card := QuotaCard{Title: "Codex · " + account.Name}
			switch {
			case account.Provider == "api_key":
				card.Note = "5h / d7 无限额"
			case strings.EqualFold(account.Plan, "free"):
				card.Bars = []QuotaBar{makeQuotaBar("d7", remainingPtr(account.WeeklyUsed), false)}
			default:
				card.Bars = []QuotaBar{
					makeQuotaBar("5h", remainingPtr(account.FiveHourUsed), false),
					makeQuotaBar("d7", remainingPtr(account.WeeklyUsed), false),
				}
			}
			cards = append(cards, card)
		}
	}
	return cards
}

func buildPanelAlerts(problems []Problem, now time.Time) []PanelAlert {
	if len(problems) == 0 {
		return nil
	}
	alerts := make([]PanelAlert, 0, len(problems))
	for _, p := range problems {
		alert := PanelAlert{Reason: p.Reason}
		switch {
		case len(p.Cooling) > 1 || (len(p.Cooling) == 1 && p.Auto != nil):
			sub := make([]PanelSubItem, 0, len(p.Cooling)+5)
			if len(p.Cooling) == 1 {
				target := p.Cooling[0]
				act := target.Action
				sub = append(sub, PanelSubItem{
					Title:    "解除 " + target.Name + " 的冷却",
					Subtitle: cooldownLeft(target.Until, now),
					SubTone:  "warn",
					Icon:     iconClearCooldown,
					Action:   &act,
				})
			} else {
				sub = append(sub, PanelSubItem{SectionHeader: "解除冷却"})
				for _, target := range p.Cooling {
					act := target.Action
					sub = append(sub, PanelSubItem{Title: target.Name, Subtitle: cooldownLeft(target.Until, now), SubTone: "warn", Action: &act})
				}
			}
			if p.Auto != nil {
				act := *p.Auto
				if len(p.Cooling) > 1 {
					sub = append(sub, PanelSubItem{Separator: true})
				}
				sub = append(sub, PanelSubItem{Title: "改为自动调度", Icon: iconAuto, Action: &act})
			}
			nav := Action{Kind: "navigate", Target: p.Page}
			alert.SubItems = append(sub, PanelSubItem{Separator: true}, PanelSubItem{Title: problemPageLabels[p.Page], Action: &nav})
		case len(p.Cooling) == 1:
			act := p.Cooling[0].Action
			alert.QuickLabel, alert.QuickAction = "解除冷却", &act
		case p.Auto != nil:
			act := *p.Auto
			alert.QuickLabel, alert.QuickAction = "切自动", &act
		default:
			nav := Action{Kind: "navigate", Target: p.Page}
			alert.QuickLabel, alert.QuickAction = "去查看", &nav
		}
		alerts = append(alerts, alert)
	}
	return alerts
}

func buildPanelClaude(s Snapshot) *PanelSection {
	sec := &PanelSection{Title: "Claude", Tint: "claude", Entry: buildPanelClaudeEntry(s)}
	if s.ClaudeError != "" {
		nav := Action{Kind: "navigate", Target: "endpoints"}
		sec.ErrorText = "读取失败"
		sec.Rows = []PanelRouteRow{{
			Icon: iconAlert, Tint: "warn", Name: "Claude 读取失败", Value: "去查看",
			SubItems: []PanelSubItem{{Title: s.ClaudeError, Disabled: true}, {Separator: true}, {Title: "在主窗口管理端点…", Action: &nav}},
		}}
		return sec
	}

	toggleAct := modelRoutingAction("claude", s.ClaudeModels)
	sec.ShowToggle, sec.ToggleEnabled, sec.ToggleAvailable, sec.ToggleAction = true, s.ClaudeModels, true, &toggleAct

	if s.ClaudeModels {
		enabled, disabledCount := sortedClaudeBindings(s.ClaudeBindings)
		if disabledCount > 0 {
			sec.DisabledNote = fmt.Sprintf("%d 条已停用", disabledCount)
		}
		for _, b := range enabled {
			icon := iconModel
			if b.Kind == "web_tools" {
				icon = iconWebTools
			}
			downStatus := panelFixedEndpointDown(b.Mode, b.Target, b.Endpoints, func(ep Endpoint) bool {
				return !bindingEndpointDown[ep.Status]
			})
			modeLbl, val, valTone := panelRouteDisplay(b.Mode, b.Target, b.LastTarget, downStatus)
			nav := Action{Kind: "navigate", Target: "claude-model-routing"}
			sub := append(choiceEntriesToPanelSubItems(buildEndpointChoiceEntries(b, "claude_binding", s.Now)),
				PanelSubItem{Separator: true}, PanelSubItem{Title: "管理模型映射…", Action: &nav})
			sec.Rows = append(sec.Rows, PanelRouteRow{
				Icon: icon, Tint: "claude", Name: b.Name, Mode: modeLbl, Value: val, ValueTone: valTone,
				SubItems: panelScopeNote("Claude Code", s.claudeEntrySubscription(), sub),
			})
		}
		if len(sec.Rows) == 0 {
			nav := Action{Kind: "navigate", Target: "claude-model-routing"}
			sec.Rows = []PanelRouteRow{{Icon: iconAlert, Tint: "warn", Name: "尚无启用的模型映射", Value: "去配置", ValueTone: "warn", Action: &nav}}
		}
		return sec
	}

	endpoints := sortedAvailableEndpoints(s.Endpoints)
	downStatus := panelFixedEndpointDown(s.ClaudeMode, s.ClaudeTarget, s.Endpoints, globalEndpointUsable)
	modeLbl, val, valTone := panelRouteDisplay(s.ClaudeMode, s.ClaudeTarget, s.ClaudeLastTarget, downStatus)
	var sub []PanelSubItem
	if len(endpoints) == 0 {
		sub = []PanelSubItem{{Title: "无可用 Claude 端点", Disabled: true}}
	} else {
		b := Binding{Mode: s.ClaudeMode, Target: s.ClaudeTarget, LastTarget: s.ClaudeLastTarget, Endpoints: endpoints}
		sub = choiceEntriesToPanelSubItems(buildEndpointChoiceEntries(b, "claude", s.Now))
	}
	nav := Action{Kind: "navigate", Target: "endpoints"}
	sub = append(sub, PanelSubItem{Separator: true}, PanelSubItem{Title: "在主窗口管理端点…", Action: &nav})
	sec.Rows = []PanelRouteRow{{
		Icon: iconClaude, Tint: "claude", Name: "全局端点", Mode: modeLbl, Value: val, ValueTone: valTone,
		SubItems: panelScopeNote("Claude Code", s.claudeEntrySubscription(), sub),
	}}
	return sec
}

func buildPanelCodex(s Snapshot) *PanelSection {
	sec := &PanelSection{Title: "Codex", Tint: "codex", Entry: buildPanelCodexEntry(s)}
	if s.CodexError != "" {
		nav := Action{Kind: "navigate", Target: "account-pool"}
		sec.ErrorText = "读取失败"
		sec.Rows = []PanelRouteRow{{
			Icon: iconAlert, Tint: "warn", Name: "Codex 读取失败", Value: "去查看",
			SubItems: []PanelSubItem{{Title: s.CodexError, Disabled: true}, {Separator: true}, {Title: "在主窗口管理账号池…", Action: &nav}},
		}}
		return sec
	}

	toggleAct := modelRoutingAction("codex", s.CodexModels)
	sec.ShowToggle, sec.ToggleEnabled, sec.ToggleAvailable, sec.ToggleAction = true, s.CodexModels, s.CodexRoutingAvailable, &toggleAct

	if s.CodexModels {
		accounts := accountsByID(s.Accounts)
		enabled, modelCount, disabledCount := sortedCodexBindings(s.CodexBindings)
		if disabledCount > 0 {
			sec.DisabledNote = fmt.Sprintf("%d 条已停用", disabledCount)
		}
		for _, b := range enabled {
			icon := iconModel
			if b.Kind == "search" {
				icon = iconWebTools
			}
			target, downStatus := "", ""
			if b.TargetID != 0 {
				target = modelAccountName(accounts, b.TargetID)
				if b.Mode == "manual_fixed" {
					account, exists := accounts[b.TargetID]
					downStatus = panelFixedAccountDown(account, exists, s.Now)
				}
			}
			modeLbl, val, valTone := panelRouteDisplay(b.Mode, target, "", downStatus)
			nav := Action{Kind: "navigate", Target: "codex-model-routing"}
			sub := append(choiceEntriesToPanelSubItems(buildCodexModelChoiceEntries(b, accounts, s.Now)),
				PanelSubItem{Separator: true}, PanelSubItem{Title: "管理模型映射…", Action: &nav})
			sec.Rows = append(sec.Rows, PanelRouteRow{
				Icon: icon, Tint: "codex", Name: b.Name, Mode: modeLbl, Value: val, ValueTone: valTone,
				SubItems: panelScopeNote("Codex", s.codexEntrySubscription(), sub),
			})
		}
		if modelCount == 0 {
			nav := Action{Kind: "navigate", Target: "codex-model-routing"}
			sec.Rows = append(sec.Rows, PanelRouteRow{Icon: iconAlert, Tint: "warn", Name: "尚无启用的模型绑定", Value: "去配置", ValueTone: "warn", Action: &nav})
		}
		return sec
	}

	pinned, modeLbl, val, valTone := int64(0), "", "自动", ""
	if account, ok := s.currentCodexAccount(); ok {
		modeLbl, val = "自动", account.Name
		if account.Pinned {
			pinned = account.ID
			downStatus := panelFixedAccountDown(account, true, s.Now)
			modeLbl, val, valTone = panelRouteDisplay("manual_fixed", account.Name, "", downStatus)
		}
	}
	var sub []PanelSubItem
	if len(s.Accounts) == 0 {
		sub = []PanelSubItem{{Title: "无可用 Codex 账号", Disabled: true}}
	} else {
		sub = choiceEntriesToPanelSubItems(buildCodexPoolChoiceEntries(s.Accounts, pinned, s.RecentAccountID, s.Now))
	}
	nav := Action{Kind: "navigate", Target: "account-pool"}
	sub = append(sub, PanelSubItem{Separator: true}, PanelSubItem{Title: "在主窗口管理账号池…", Action: &nav})
	sec.Rows = []PanelRouteRow{{
		Icon: iconCodex, Tint: "codex", Name: "账号池调度", Mode: modeLbl, Value: val, ValueTone: valTone,
		SubItems: panelScopeNote("Codex", s.codexEntrySubscription(), sub),
	}}
	return sec
}

func panelFixedEndpointDown(mode, target string, endpoints []Endpoint, usable func(Endpoint) bool) string {
	if mode != "manual_fixed" {
		return ""
	}
	for _, ep := range endpoints {
		if ep.Name != target {
			continue
		}
		if usable(ep) {
			return ""
		}
		if ep.Status != "" {
			if ep.Status == cooldownStatus {
				return "冷却"
			}
			return ep.Status
		}
		return "不可用"
	}
	return "缺失"
}

func panelFixedAccountDown(account Account, exists bool, now time.Time) string {
	if exists && accountUsable(account) {
		return ""
	}
	if exists && account.Enabled && account.State != accountAuthDisabled && account.HasCredential && account.Cooling {
		return "冷却"
	}
	return modelAccountState(account, exists, false, now)
}

func panelRouteDisplay(mode, target, last, downStatus string) (modeLbl, value, tone string) {
	modeLbl = "自动"
	switch mode {
	case "manual_fixed":
		modeLbl, tone = "固定", "fixed"
	case "manual_preferred":
		modeLbl = "优选"
	default:
		target = last
	}
	value = target
	if value == "" {
		value, modeLbl = modeLbl, ""
	}
	if downStatus != "" {
		if value != "" {
			value += " · " + downStatus
		} else {
			value = downStatus
		}
		modeLbl, tone = "", "warn"
	}
	return modeLbl, value, tone
}

func buildPanelClaudeEntry(s Snapshot) *PanelEntry {
	port := ""
	if s.EntryPort > 0 {
		port = fmt.Sprintf(":%d", s.EntryPort)
	}
	if s.EntryError != "" {
		return &PanelEntry{Title: "Claude Code", Port: port, Kind: "error", StatusText: "读取失败"}
	}
	subAct, epAct := Action{Kind: "entry", Mode: "subscription"}, Action{Kind: "entry", Mode: "endpoint"}
	if !s.EntryEnabled {
		enAct := Action{Kind: "entry_enable"}
		modeText := ""
		if s.EntryMode == "subscription" || s.EntryMode == "endpoint" {
			modeText = claudeEntryModeLabel(s.EntryMode)
		}
		return &PanelEntry{
			Title: "Claude Code", Port: port, Kind: "submenu", StatusText: "已停用", ModeText: modeText,
			SubItems: []PanelSubItem{
				{Title: "订阅直通", Icon: modeIcon("subscription", iconEndpoint), Checked: s.EntryMode == "subscription", Disabled: s.EntryMode == "subscription", Action: &subAct},
				{Title: "端点", Icon: modeIcon("endpoint", iconEndpoint), Checked: s.EntryMode == "endpoint", Disabled: s.EntryMode == "endpoint", Action: &epAct},
				{Separator: true},
				{Title: "启用入口", Icon: iconEnable, Action: &enAct},
			},
		}
	}
	if !s.EntryRunning {
		reason := s.EntryListenError
		if reason == "" {
			reason = "入口未在监听"
		}
		disAct := Action{Kind: "entry_disable"}
		return &PanelEntry{
			Title: "Claude Code", Port: port, Kind: "error", StatusText: "监听失败",
			SubItems: []PanelSubItem{
				{Title: reason, Disabled: true}, {Separator: true},
				{Title: "订阅直通", Icon: modeIcon("subscription", iconEndpoint), Checked: s.EntryMode == "subscription", Disabled: s.EntryMode == "subscription", Action: &subAct},
				{Title: "端点", Icon: modeIcon("endpoint", iconEndpoint), Checked: s.EntryMode == "endpoint", Disabled: s.EntryMode == "endpoint", Action: &epAct},
				{Separator: true}, {Title: "停用入口…", Icon: iconDisable, Action: &disAct},
			},
		}
	}
	return &PanelEntry{
		Title: "Claude Code", Port: port, Kind: "segmented",
		Segments: []PanelSegment{
			{Label: "订阅直通", Selected: s.EntryMode == "subscription", Disabled: s.EntryMode == "subscription", Action: &subAct},
			{Label: "端点", Selected: s.EntryMode != "subscription", Disabled: s.EntryMode != "subscription", Action: &epAct},
		},
	}
}

func buildPanelCodexEntry(s Snapshot) *PanelEntry {
	port := ""
	if s.CodexEntryPort > 0 {
		port = fmt.Sprintf(":%d", s.CodexEntryPort)
	}
	switch s.CodexEntryState {
	case CodexEntryHidden:
		return nil
	case CodexEntryUnavailable:
		nav := Action{Kind: "navigate", Target: "codex-access"}
		return &PanelEntry{Title: "Codex 入口", Port: port, Kind: "link", StatusText: s.CodexEntryLabel, Action: &nav}
	case CodexEntryStopped:
		subAct := Action{Kind: "codex_entry", Mode: "subscription", ID: s.CodexEntryRevision}
		poolAct := Action{Kind: "codex_entry", Mode: "pool", ID: s.CodexEntryRevision}
		enAct := Action{Kind: "codex_entry_enable", ID: s.CodexEntryRevision}
		modeText := ""
		if s.CodexEntryMode == "subscription" || s.CodexEntryMode == "pool" {
			modeText = CodexEntryModeLabel(s.CodexEntryMode)
		}
		return &PanelEntry{
			Title: "Codex 入口", Port: port, Kind: "submenu", StatusText: "已停用", ModeText: modeText,
			SubItems: []PanelSubItem{
				{Title: "订阅直通", Icon: modeIcon("subscription", iconPool), Checked: s.CodexEntryMode == "subscription", Disabled: true, Action: &subAct},
				{Title: "账号池", Icon: modeIcon("pool", iconPool), Checked: s.CodexEntryMode == "pool", Disabled: true, Action: &poolAct},
				{Separator: true},
				{Title: "启用入口…", Icon: iconEnable, Action: &enAct},
			},
		}
	default:
		subAct := Action{Kind: "codex_entry", Mode: "subscription", ID: s.CodexEntryRevision}
		poolAct := Action{Kind: "codex_entry", Mode: "pool", ID: s.CodexEntryRevision}
		return &PanelEntry{
			Title: "Codex 入口", Port: port, Kind: "segmented",
			Segments: []PanelSegment{
				{Label: "订阅直通", Selected: s.CodexEntryMode == "subscription", Disabled: s.CodexEntryMode == "subscription", Action: &subAct},
				{Label: "账号池", Selected: s.CodexEntryMode == "pool", Disabled: s.CodexEntryMode == "pool", Action: &poolAct},
			},
		}
	}
}

func buildPanelUpdate(s Snapshot) *PanelUpdate {
	_, title := updateTexts(s)
	if title == "" {
		return nil
	}
	return &PanelUpdate{Title: title, Version: s.UpdateVersion, Action: Action{Kind: "navigate", Target: "settings-update"}}
}

func buildPanelMore(s Snapshot) (title, badge string, items []PanelSubItem) {
	title = "偏好、复制与更多"
	if rows := formatFailovers(s); len(rows) > 0 {
		title = "偏好、复制与最近切换"
		badge = fmt.Sprintf("%d 条切换", len(rows))
		items = append(items, PanelSubItem{SectionHeader: "最近切换"})
		for _, r := range rows {
			sub := r.Time
			if r.Count > 1 {
				sub += fmt.Sprintf(" · ×%d", r.Count)
			}
			items = append(items, PanelSubItem{Title: r.Text, Subtitle: sub, Disabled: true})
		}
		req := Action{Kind: "navigate", Target: "requests"}
		items = append(items, PanelSubItem{Title: "打开请求追踪", Action: &req}, PanelSubItem{Separator: true})
	}

	if s.MainURL != "" {
		items = append(items, PanelSubItem{SectionHeader: "复制接入地址"})
		mainAct := Action{Kind: "copy", Target: s.MainURL}
		items = append(items, PanelSubItem{Title: "主端口", Subtitle: s.MainURL, Action: &mainAct})
		if s.EntryURL != "" {
			entryAct := Action{Kind: "copy", Target: s.EntryURL}
			items = append(items, PanelSubItem{Title: "Claude Code 入口", Subtitle: s.EntryURL, Action: &entryAct})
		}
		items = append(items, PanelSubItem{Separator: true})
	}

	var routingAndEntries []PanelSubItem
	if s.ClaudeError == "" {
		act := modelRoutingAction("claude", s.ClaudeModels)
		routingAndEntries = append(routingAndEntries, PanelSubItem{
			Title:   "Claude 按模型路由",
			Icon:    iconModel,
			Checked: s.ClaudeModels,
			Action:  &act,
		})
	}
	if s.CodexError == "" {
		act := modelRoutingAction("codex", s.CodexModels)
		routingAndEntries = append(routingAndEntries, PanelSubItem{
			Title:    "Codex 按模型路由",
			Icon:     iconModel,
			Checked:  s.CodexModels,
			Disabled: !s.CodexRoutingAvailable,
			Action:   &act,
		})
	}
	if s.EntryError == "" && s.EntryEnabled {
		subAct := Action{Kind: "entry", Mode: "subscription"}
		epAct := Action{Kind: "entry", Mode: "endpoint"}
		disAct := Action{Kind: "entry_disable"}
		routingAndEntries = append(routingAndEntries, PanelSubItem{
			Title:    "Claude Code 入口",
			Subtitle: claudeEntryModeLabel(s.EntryMode),
			Icon:     iconEntry,
			Children: []PanelSubItem{
				{Title: "订阅直通", Icon: modeIcon("subscription", iconEndpoint), Checked: s.EntryMode == "subscription", Disabled: s.EntryMode == "subscription", Action: &subAct},
				{Title: "端点", Icon: modeIcon("endpoint", iconEndpoint), Checked: s.EntryMode == "endpoint", Disabled: s.EntryMode == "endpoint", Action: &epAct},
				{Separator: true},
				{Title: "停用入口…", Icon: iconDisable, Action: &disAct},
			},
		})
	}
	if s.CodexEntryState == CodexEntryReady {
		subAct := Action{Kind: "codex_entry", Mode: "subscription", ID: s.CodexEntryRevision}
		poolAct := Action{Kind: "codex_entry", Mode: "pool", ID: s.CodexEntryRevision}
		disAct := Action{Kind: "codex_entry_disable", ID: s.CodexEntryRevision}
		routingAndEntries = append(routingAndEntries, PanelSubItem{
			Title:    "Codex 入口",
			Subtitle: CodexEntryModeLabel(s.CodexEntryMode),
			Icon:     iconEntry,
			Children: []PanelSubItem{
				{Title: "订阅直通", Icon: modeIcon("subscription", iconPool), Checked: s.CodexEntryMode == "subscription", Disabled: s.CodexEntryMode == "subscription", Action: &subAct},
				{Title: "账号池", Icon: modeIcon("pool", iconPool), Checked: s.CodexEntryMode == "pool", Disabled: s.CodexEntryMode == "pool", Action: &poolAct},
				{Separator: true},
				{Title: "停用入口…", Icon: iconDisable, Action: &disAct},
			},
		})
	}
	if privacyMore := buildPanelPrivacyMoreItem(s); privacyMore != nil {
		routingAndEntries = append(routingAndEntries, *privacyMore)
	}
	if len(routingAndEntries) > 0 {
		items = append(items, PanelSubItem{SectionHeader: "路由与入口"})
		items = append(items, routingAndEntries...)
		items = append(items, PanelSubItem{Separator: true})
	}

	closeAct := Action{Kind: "close_to_tray"}
	items = append(items,
		PanelSubItem{SectionHeader: "桌面偏好"},
		PanelSubItem{Title: "关闭窗口后保留在菜单栏", Checked: s.CloseToTray, Disabled: s.SettingsError != "", Action: &closeAct},
	)
	if s.MenuBarLabel != "" {
		items = append(items, PanelSubItem{SectionHeader: "菜单栏文字"})
		for _, m := range menuBarModes {
			current := s.MenuBarLabel == m.mode
			act := Action{Kind: "menubar_label", Mode: m.mode}
			items = append(items, PanelSubItem{Title: m.label, Checked: current, Disabled: current || s.SettingsError != "", Action: &act})
		}
	}
	reqAct := Action{Kind: "navigate", Target: "requests"}
	logsAct := Action{Kind: "navigate", Target: "logs"}
	openAct := Action{Kind: "navigate", Target: ""}
	quitAct := Action{Kind: "quit"}
	quitLabel := "退出 Sinuo"
	if s.Waiting {
		quitLabel = "退出 Sinuo…"
	}
	items = append(items,
		PanelSubItem{Separator: true},
		PanelSubItem{SectionHeader: "窗口与应用"},
		PanelSubItem{Title: "打开请求追踪", Icon: iconRequests, Action: &reqAct},
		PanelSubItem{Title: "打开日志", Icon: iconLogs, Action: &logsAct},
		PanelSubItem{Title: "打开 Sinuo", Icon: iconApp, KeyEquivalent: "o", Action: &openAct},
		PanelSubItem{Title: quitLabel, Icon: iconQuit, KeyEquivalent: "q", Action: &quitAct},
	)
	return title, badge, items
}

func panelScopeNote(entry string, subscription bool, items []PanelSubItem) []PanelSubItem {
	if !subscription {
		return items
	}
	return append([]PanelSubItem{{Title: scopeNoteText(entry), Disabled: true}, {Separator: true}}, items...)
}
