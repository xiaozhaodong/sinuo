package tray

import (
	"fmt"
	"time"
)

// PrivacyRecentDictLimit 是菜单栏最多展示的近期内存回填字典条数。
const PrivacyRecentDictLimit = 10

// PrivacyModeLabel 返回隐私保护模式的完整中文名称。
func PrivacyModeLabel(mode string) string {
	switch normalizePrivacyMode(mode) {
	case "detect":
		return "仅检测"
	case "redact":
		return "脱敏转发"
	default:
		return "关闭"
	}
}

func normalizePrivacyMode(mode string) string {
	switch mode {
	case "detect", "redact":
		return mode
	default:
		return "disabled"
	}
}

func shortRestoreToken(token string) string {
	if len(token) <= 18 {
		return token
	}
	return token[:12] + "…" + token[len(token)-6:]
}

func formatPrivacyTime(at, now time.Time, loc *time.Location) string {
	if at.IsZero() {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	local := at.In(loc)
	if !now.IsZero() && local.Format("2006-01-02") != now.In(loc).Format("2006-01-02") {
		return local.Format("01-02 15:04")
	}
	return local.Format("15:04:05")
}

func privacyDeliverySummary(entry PrivacyRestoreEntry, now time.Time, loc *time.Location) string {
	if entry.TextCount == 0 && entry.ToolCount == 0 {
		return "尚未回填"
	}
	summary := fmt.Sprintf("正文 %d 次 · 工具 %d 次", entry.TextCount, entry.ToolCount)
	if t := formatPrivacyTime(entry.LastRestoredAt, now, loc); t != "" {
		summary += " · " + t
	}
	return summary
}

func privacyEntryTitle(entry PrivacyRestoreEntry) string {
	short := shortRestoreToken(entry.Token)
	if entry.MaskedValue == "" {
		return short
	}
	return entry.MaskedValue + "  ·  " + short
}

func privacyRecentEntries(entries []PrivacyRestoreEntry) []PrivacyRestoreEntry {
	if len(entries) <= PrivacyRecentDictLimit {
		return entries
	}
	return entries[:PrivacyRecentDictLimit]
}

func privacyDictHeader(shown, total int) string {
	if total > shown && shown > 0 {
		return fmt.Sprintf("最近内存缓存（最新 %d / 共 %d 条）", shown, total)
	}
	if total > 0 {
		return fmt.Sprintf("最近内存缓存（共 %d 条）", total)
	}
	return "最近内存缓存"
}

func privacyRestoreNextMode(enabled bool) string {
	if enabled {
		return "off"
	}
	return "on"
}

func privacyRestoreSubtitle(mode string, restoreEnabled bool) string {
	if restoreEnabled && mode != "redact" {
		return "切换到「脱敏转发」后生效"
	}
	if restoreEnabled {
		return "流式与 JSON 响应自动还原占位符"
	}
	return "开启后在脱敏模式下自动回填响应"
}

// buildPanelPrivacy 构建 macOS 原生托盘面板的「隐私保护」区块。
func buildPanelPrivacy(s Snapshot) *PanelPrivacySection {
	if !s.PrivacyAvailable {
		return nil
	}
	if s.PrivacyError != "" {
		nav := Action{Kind: "navigate", Target: "privacy-protection"}
		return &PanelPrivacySection{
			Title:     "隐私保护",
			Icon:      iconPrivacy,
			Tint:      "warn",
			ErrorText: "读取失败",
			ErrorRow: &PanelRouteRow{
				Icon:  iconAlert,
				Tint:  "warn",
				Name:  "隐私保护读取失败",
				Value: "去查看",
				SubItems: []PanelSubItem{
					{Title: s.PrivacyError, Disabled: true},
					{Separator: true},
					{Title: "在主窗口管理隐私保护…", Action: &nav},
				},
			},
		}
	}

	mode := normalizePrivacyMode(s.PrivacyMode)
	tint := ""
	switch mode {
	case "redact":
		tint = "accent"
	case "detect":
		tint = "warn"
	}
	statusNote := ""
	if s.PrivacyStatus == "degraded" {
		statusNote = "降级"
	}

	offAct := Action{Kind: "privacy_mode", Mode: "disabled"}
	detectAct := Action{Kind: "privacy_mode", Mode: "detect"}
	redactAct := Action{Kind: "privacy_mode", Mode: "redact"}

	return &PanelPrivacySection{
		Title:      "隐私保护",
		Icon:       iconPrivacy,
		Tint:       tint,
		StatusNote: statusNote,
		Segments: []PanelSegment{
			{Label: "关闭", Selected: mode == "disabled", Disabled: mode == "disabled", Action: &offAct},
			{Label: "仅检测", Selected: mode == "detect", Disabled: mode == "detect", Action: &detectAct},
			{Label: "脱敏", Selected: mode == "redact", Disabled: mode == "redact", Action: &redactAct},
		},
		DictRow: buildPanelPrivacyDictRow(s, mode),
	}
}

func buildPanelPrivacyDictRow(s Snapshot, mode string) *PanelRouteRow {
	row := &PanelRouteRow{
		Icon: iconDict,
		Name: "内存回填字典",
	}
	switch {
	case s.PrivacyDictError != "":
		row.Tint = "warn"
		row.Value = "读取失败"
		row.ValueTone = "warn"
	case s.PrivacyDictEnabled:
		row.Tint = "accent"
		row.Mode = "回填开"
		row.Value = fmt.Sprintf("%d 条", s.PrivacyDictTotal)
	case s.PrivacyRestoreEnabled && mode != "redact":
		row.Tint = "warn"
		row.Mode = "回填开"
		row.Value = "待脱敏"
		row.ValueTone = "warn"
	default:
		row.Value = "未开启"
	}

	restoreAct := Action{Kind: "privacy_restore", Mode: privacyRestoreNextMode(s.PrivacyRestoreEnabled)}
	sub := []PanelSubItem{
		{SectionHeader: "响应回填"},
		{
			Title:    "开启响应回填",
			Subtitle: privacyRestoreSubtitle(mode, s.PrivacyRestoreEnabled),
			Checked:  s.PrivacyRestoreEnabled,
			Action:   &restoreAct,
		},
		{Separator: true},
	}

	recent := privacyRecentEntries(s.PrivacyDictEntries)
	sub = append(sub, PanelSubItem{SectionHeader: privacyDictHeader(len(recent), s.PrivacyDictTotal)})
	switch {
	case s.PrivacyDictError != "":
		sub = append(sub, PanelSubItem{Title: "字典读取失败", Subtitle: s.PrivacyDictError, SubTone: "warn", Disabled: true})
	case len(recent) == 0:
		switch {
		case s.PrivacyDictEnabled:
			sub = append(sub, PanelSubItem{Title: "当前内存中暂无映射", Subtitle: "下一次请求生成的占位符会显示在这里", Disabled: true})
		case s.PrivacyRestoreEnabled && mode != "redact":
			sub = append(sub, PanelSubItem{Title: "当前模式不支持回填", Subtitle: "切换到「脱敏转发」后生效", Disabled: true})
		default:
			sub = append(sub, PanelSubItem{Title: "响应回填未开启", Subtitle: "开启后仅在本次运行内存中保留映射", Disabled: true})
		}
	default:
		for _, entry := range recent {
			copyValueAct := Action{Kind: "privacy_copy_value", Target: entry.Token, Mode: entry.EntryID}
			copyTokenAct := Action{Kind: "copy", Target: entry.Token}
			children := []PanelSubItem{
				{SectionHeader: "对应原值"},
				{RevealToken: entry.Token, RevealEntryID: entry.EntryID, RevealMasked: entry.MaskedValue},
				{Title: "复制原值", Icon: iconCopy, Action: &copyValueAct},
				{Separator: true},
				{SectionHeader: "占位符"},
				{Title: entry.Token, Subtitle: "点击复制占位符", Icon: iconCopy, Action: &copyTokenAct},
			}
			if entry.TextCount > 0 || entry.ToolCount > 0 {
				lastSub := ""
				if t := formatPrivacyTime(entry.LastRestoredAt, s.Now, s.Location); t != "" {
					lastSub = "最近回填 " + t
				}
				children = append(children,
					PanelSubItem{Separator: true},
					PanelSubItem{
						Title:    fmt.Sprintf("正文 %d 次 · 工具参数 %d 次", entry.TextCount, entry.ToolCount),
						Subtitle: lastSub,
						Disabled: true,
					},
				)
			}
			sub = append(sub, PanelSubItem{
				Title:    privacyEntryTitle(entry),
				Subtitle: privacyDeliverySummary(entry, s.Now, s.Location),
				Children: children,
			})
		}
	}

	clearAct := Action{Kind: "privacy_clear_dict"}
	dictNav := Action{Kind: "navigate", Target: "privacy-restore"}
	rulesNav := Action{Kind: "navigate", Target: "privacy-protection"}
	sub = append(sub,
		PanelSubItem{Separator: true},
		PanelSubItem{
			Title:    "清空内存回填字典…",
			Icon:     iconTrash,
			Disabled: !s.PrivacyDictEnabled || s.PrivacyDictTotal == 0,
			Action:   &clearAct,
		},
		PanelSubItem{Title: "在主窗口打开完整字典…", Icon: iconDict, Action: &dictNav},
		PanelSubItem{Title: "管理隐私保护规则…", Icon: iconManage, Action: &rulesNav},
	)

	row.SubItems = sub
	return row
}

// buildPanelPrivacyMoreItem 在「偏好、复制与更多」提供原生键盘可达的隐私保护模式与回填开关。
func buildPanelPrivacyMoreItem(s Snapshot) *PanelSubItem {
	if !s.PrivacyAvailable || s.PrivacyError != "" {
		return nil
	}
	mode := normalizePrivacyMode(s.PrivacyMode)
	offAct := Action{Kind: "privacy_mode", Mode: "disabled"}
	detectAct := Action{Kind: "privacy_mode", Mode: "detect"}
	redactAct := Action{Kind: "privacy_mode", Mode: "redact"}
	restoreAct := Action{Kind: "privacy_restore", Mode: privacyRestoreNextMode(s.PrivacyRestoreEnabled)}
	navAct := Action{Kind: "navigate", Target: "privacy-protection"}
	return &PanelSubItem{
		Title:    "隐私保护",
		Subtitle: PrivacyModeLabel(mode),
		Icon:     iconPrivacy,
		Children: []PanelSubItem{
			{Title: "关闭", Checked: mode == "disabled", Disabled: mode == "disabled", Action: &offAct},
			{Title: "仅检测", Checked: mode == "detect", Disabled: mode == "detect", Action: &detectAct},
			{Title: "脱敏转发", Checked: mode == "redact", Disabled: mode == "redact", Action: &redactAct},
			{Separator: true},
			{Title: "开启响应回填", Subtitle: privacyRestoreSubtitle(mode, s.PrivacyRestoreEnabled), Checked: s.PrivacyRestoreEnabled, Action: &restoreAct},
			{Separator: true},
			{Title: "管理隐私保护规则…", Icon: iconManage, Action: &navAct},
		},
	}
}

// privacyItems 为跨平台经典菜单（Windows / Linux）构建隐私保护与内存回填字典项。
func privacyItems(s Snapshot) []Item {
	if !s.PrivacyAvailable {
		return nil
	}
	if s.PrivacyError != "" {
		return []Item{{
			Label: "隐私保护  读取失败",
			Icon:  iconPrivacy,
			Children: []Item{
				info(s.PrivacyError),
				separator(),
				navigate("在主窗口管理隐私保护…", "privacy-protection"),
			},
		}}
	}

	mode := normalizePrivacyMode(s.PrivacyMode)
	modeItem := Item{
		Label: "隐私保护  " + PrivacyModeLabel(mode),
		Icon:  iconPrivacy,
		Children: []Item{
			choice("关闭", mode == "disabled", mode == "disabled", Action{Kind: "privacy_mode", Mode: "disabled"}),
			choice("仅检测", mode == "detect", mode == "detect", Action{Kind: "privacy_mode", Mode: "detect"}),
			choice("脱敏转发", mode == "redact", mode == "redact", Action{Kind: "privacy_mode", Mode: "redact"}),
			separator(),
			choice("开启响应回填", s.PrivacyRestoreEnabled, false, Action{Kind: "privacy_restore", Mode: privacyRestoreNextMode(s.PrivacyRestoreEnabled)}),
			separator(),
			navigate("管理隐私保护规则…", "privacy-protection"),
		},
	}

	dictLabel := "内存回填字典  未开启"
	switch {
	case s.PrivacyDictError != "":
		dictLabel = "内存回填字典  读取失败"
	case s.PrivacyDictEnabled:
		dictLabel = fmt.Sprintf("内存回填字典  %d 条", s.PrivacyDictTotal)
	case s.PrivacyRestoreEnabled && mode != "redact":
		dictLabel = "内存回填字典  待脱敏"
	}

	var dictChildren []Item
	recent := privacyRecentEntries(s.PrivacyDictEntries)
	switch {
	case s.PrivacyDictError != "":
		dictChildren = append(dictChildren, info("字典读取失败: "+s.PrivacyDictError))
	case len(recent) == 0:
		switch {
		case s.PrivacyDictEnabled:
			dictChildren = append(dictChildren, info("当前内存中暂无映射"))
		case s.PrivacyRestoreEnabled && mode != "redact":
			dictChildren = append(dictChildren, info("切换到「脱敏转发」后生效"))
		default:
			dictChildren = append(dictChildren, info("响应回填未开启"))
		}
	default:
		dictChildren = append(dictChildren, info(privacyDictHeader(len(recent), s.PrivacyDictTotal)))
		for _, entry := range recent {
			entryChildren := []Item{
				{Label: "复制原值", Action: Action{Kind: "privacy_copy_value", Target: entry.Token, Mode: entry.EntryID}},
				{Label: "复制占位符  " + entry.Token, Action: Action{Kind: "copy", Target: entry.Token}},
				separator(),
				info(privacyDeliverySummary(entry, s.Now, s.Location)),
			}
			dictChildren = append(dictChildren, Item{
				Label:    privacyEntryTitle(entry),
				Children: entryChildren,
			})
		}
	}
	dictChildren = append(dictChildren,
		separator(),
		Item{Label: "清空内存回填字典…", Disabled: !s.PrivacyDictEnabled || s.PrivacyDictTotal == 0, Action: Action{Kind: "privacy_clear_dict"}},
		navigate("在主窗口打开完整字典…", "privacy-restore"),
	)

	return []Item{modeItem, {Label: dictLabel, Icon: iconDict, Children: dictChildren}}
}
