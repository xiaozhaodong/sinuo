package tray

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// choiceEntry 是旧纯文本菜单（Windows / Linux）与 macOS B1 面板共用的候选项中间表示，
// 保证排序、过滤、勾选、禁用、冷却文案与 Action 在所有平台上只有一份真源。
type choiceEntry struct {
	SectionHeader string // 纯分组标题（不含字符画）；非空时代表分组头
	Title         string
	Meta          string
	MetaJoin      string // 旧菜单拼接单行时的分隔符，默认为 " · "
	Tone          string // "" | "warn" | "danger"
	Badge         string
	BadgeTone     string
	Checkable     bool
	Checked       bool
	Disabled      bool
	Action        Action
}

func sortedAvailableEndpoints(endpoints []Endpoint) []Endpoint {
	available := make([]Endpoint, 0, len(endpoints))
	for _, ep := range endpoints {
		if ep.Available {
			available = append(available, ep)
		}
	}
	order := nameOrder()
	sort.SliceStable(available, func(i, j int) bool {
		if available[i].Priority != available[j].Priority {
			return available[i].Priority < available[j].Priority
		}
		return order.CompareString(available[i].Name, available[j].Name) < 0
	})
	return available
}

func sortedClaudeBindings(bindings []Binding) (enabled []Binding, disabledCount int) {
	sorted := append([]Binding(nil), bindings...)
	order := nameOrder()
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if (a.Kind == "web_tools") != (b.Kind == "web_tools") {
			return a.Kind == "web_tools"
		}
		return order.CompareString(a.Name, b.Name) < 0
	})
	for _, b := range sorted {
		if !b.Enabled {
			disabledCount++
			continue
		}
		enabled = append(enabled, b)
	}
	return enabled, disabledCount
}

func sortedCodexBindings(bindings []Binding) (enabled []Binding, modelCount, disabledCount int) {
	sorted := append([]Binding(nil), bindings...)
	order := nameOrder()
	sort.SliceStable(sorted, func(i, j int) bool {
		if (sorted[i].Kind == "search") != (sorted[j].Kind == "search") {
			return sorted[i].Kind == "search"
		}
		return order.CompareString(sorted[i].Name, sorted[j].Name) < 0
	})
	for _, b := range sorted {
		if !b.Enabled {
			disabledCount++
			continue
		}
		if b.Kind != "search" {
			modelCount++
		}
		enabled = append(enabled, b)
	}
	return enabled, modelCount, disabledCount
}

func sortedAccounts(accounts []Account) []Account {
	sorted := append([]Account(nil), accounts...)
	order := nameOrder()
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if accountGroup(a) != accountGroup(b) {
			return accountGroup(a) < accountGroup(b)
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return order.CompareString(strconv.FormatInt(a.ID, 10), strconv.FormatInt(b.ID, 10)) < 0
	})
	return sorted
}

func accountsByID(accounts []Account) map[int64]Account {
	out := make(map[int64]Account, len(accounts))
	for _, a := range accounts {
		out[a.ID] = a
	}
	return out
}

func modelRoutingAction(target string, currentlyEnabled bool) Action {
	mode := "on"
	if currentlyEnabled {
		mode = "off"
	}
	return Action{Kind: "model_routing", Target: target, Mode: mode}
}

func operationSectionTitle(mode string) string {
	if mode == "manual_fixed" {
		return "固定 · 不可用时直接失败"
	}
	return "优选 · 不可用时回落"
}

func scopeNoteText(entry string) string {
	return entry + " 入口为订阅直通，以下策略只影响主端口"
}

func buildEndpointChoiceEntries(b Binding, kind string, now time.Time) []choiceEntry {
	auto := b.Mode == "auto" || b.Mode == ""
	entries := []choiceEntry{{
		Title: "自动调度", Checkable: true, Checked: auto, Disabled: auto,
		Action: Action{Kind: kind, ID: b.ID, Mode: "auto"},
	}}
	for _, mode := range []string{"manual_preferred", "manual_fixed"} {
		entries = append(entries, choiceEntry{SectionHeader: operationSectionTitle(mode)})
		if len(b.Endpoints) == 0 {
			entries = append(entries, choiceEntry{Title: "未选择任何端点", Disabled: true})
			continue
		}
		// 模型成员保留 API 顺序；健康、冷却、硬停用只标注，不增加页面没有的禁用条件。
		for _, ep := range b.Endpoints {
			var meta []string
			if ep.Name == b.LastTarget {
				meta = append(meta, "最近命中")
			}
			tone := ""
			if ep.Status != "" {
				meta = append(meta, withCooldown(ep.Status, ep.CooldownUntil, now))
				if ep.Status == cooldownStatus {
					tone = "warn"
				} else {
					tone = "danger"
				}
			}
			entries = append(entries, choiceEntry{
				Title:     ep.Name,
				Meta:      strings.Join(meta, " · "),
				MetaJoin:  " · ",
				Tone:      tone,
				Checkable: true,
				Checked:   b.Mode == mode && b.Target == ep.Name,
				Action:    Action{Kind: kind, ID: b.ID, Mode: mode, Target: ep.Name},
			})
		}
	}
	return entries
}

func buildCodexPoolChoiceEntries(accounts []Account, pinned, recent int64, now time.Time) []choiceEntry {
	entries := []choiceEntry{{
		Title: "自动调度（按编排）", Checkable: true, Checked: pinned == 0, Disabled: pinned == 0,
		Action: Action{Kind: "codex", Mode: "auto"},
	}}
	groupTitles := [3]string{"固定到 · 主组", "固定到 · 备组", "固定到 · 冷备"}
	previous := -1
	for _, a := range sortedAccounts(accounts) {
		group := accountGroup(a)
		if group != previous {
			entries = append(entries, choiceEntry{SectionHeader: groupTitles[group]})
			previous = group
		}
		meta := []string{accountQuota(a)}
		if a.ID == recent && a.ID != pinned {
			meta = append(meta, "最近命中")
		}
		if !a.Enabled {
			meta = append(meta, "已停用")
		}
		tone := ""
		authDisabled := strings.ToLower(strings.TrimSpace(a.State)) == accountAuthDisabled
		if authDisabled {
			meta = append(meta, "鉴权失效")
			tone = "danger"
		} else if a.Cooling {
			meta = append(meta, withCooldown(cooldownStatus, a.CooldownUntil, now))
			tone = "warn"
		}
		badge, badgeTone := "", ""
		if name, left, ok := tightestWindow(a); ok && left <= 20 {
			badge, badgeTone = fmt.Sprintf("%s %.0f%%", name, left), "danger"
		}
		entries = append(entries, choiceEntry{
			Title:     a.Name,
			Meta:      strings.Join(meta, " · "),
			MetaJoin:  "  ",
			Tone:      tone,
			Badge:     badge,
			BadgeTone: badgeTone,
			Checkable: true,
			Checked:   a.ID == pinned,
			Disabled:  !a.Enabled || authDisabled,
			Action:    Action{Kind: "codex", Mode: "manual_fixed", ID: a.ID},
		})
	}
	return entries
}

func buildCodexModelChoiceEntries(b Binding, accounts map[int64]Account, now time.Time) []choiceEntry {
	entries := []choiceEntry{{
		Title: "自动调度", Checkable: true, Checked: b.Mode == "auto", Disabled: b.Mode == "auto",
		Action: Action{Kind: "codex_binding", ID: b.ID, Mode: "auto"},
	}}
	for _, mode := range []string{"manual_preferred", "manual_fixed"} {
		entries = append(entries, choiceEntry{SectionHeader: operationSectionTitle(mode)})
		if len(b.AccountIDs) == 0 {
			entries = append(entries, choiceEntry{Title: "未选择任何账号", Disabled: true})
			continue
		}
		for _, id := range b.AccountIDs {
			account, exists := accounts[id]
			paused := false
			if enabled, ok := b.MemberEnabled[id]; ok {
				paused = !enabled
			}
			state := modelAccountState(account, exists, paused, now)
			tone := ""
			if account.Cooling {
				tone = "warn"
			} else if !exists || !account.Enabled || account.State == accountAuthDisabled || !account.HasCredential {
				tone = "danger"
			}
			// 与 CodexModelRoutingSwitcher 一致：仅暂停成员不能优选，其他状态由写入 API 校验。
			entries = append(entries, choiceEntry{
				Title:     fmt.Sprintf("%s #%d", modelAccountName(accounts, id), id),
				Meta:      state,
				MetaJoin:  " · ",
				Tone:      tone,
				Checkable: true,
				Checked:   b.Mode == mode && b.TargetID == id,
				Disabled:  mode == "manual_preferred" && paused,
				Action:    Action{Kind: "codex_binding", ID: b.ID, Mode: mode, Target: strconv.FormatInt(id, 10)},
			})
		}
	}
	return entries
}

// choiceEntriesToItems 将共享候选转换为跨平台纯文本 Item 列表（保持现有测试与 Win/Linux 外观完全一致）。
func choiceEntriesToItems(entries []choiceEntry) []Item {
	items := make([]Item, 0, len(entries))
	for _, e := range entries {
		if e.SectionHeader != "" {
			items = append(items, info("── "+e.SectionHeader+" ──"))
			continue
		}
		label := e.Title
		if e.Meta != "" {
			sep := e.MetaJoin
			if sep == "" {
				sep = " · "
			}
			label += sep + e.Meta
		}
		if e.Checkable {
			items = append(items, choice(label, e.Checked, e.Disabled, e.Action))
		} else {
			items = append(items, info(label))
		}
	}
	return items
}

// choiceEntriesToPanelSubItems 将共享候选转换为 macOS B1 面板的原生子菜单项。
func choiceEntriesToPanelSubItems(entries []choiceEntry) []PanelSubItem {
	items := make([]PanelSubItem, 0, len(entries))
	for _, e := range entries {
		if e.SectionHeader != "" {
			items = append(items, PanelSubItem{SectionHeader: e.SectionHeader})
			continue
		}
		var act *Action
		if e.Action.Kind != "" {
			a := e.Action
			act = &a
		}
		items = append(items, PanelSubItem{
			Title:     e.Title,
			Subtitle:  e.Meta,
			SubTone:   e.Tone,
			Badge:     e.Badge,
			BadgeTone: e.BadgeTone,
			Checked:   e.Checked,
			Disabled:  e.Disabled,
			Action:    act,
		})
	}
	return items
}

type formattedFailover struct {
	Time  string
	Text  string
	Count int
}

func formatFailovers(s Snapshot) []formattedFailover {
	if len(s.Failovers) == 0 {
		return nil
	}
	location := s.Location
	if location == nil {
		location = time.Local
	}
	today := s.Now.In(location).Format("2006-01-02")
	rows := make([]formattedFailover, 0, len(s.Failovers))
	for _, e := range s.Failovers {
		at := e.At.In(location)
		t := at.Format("15:04")
		if at.Format("2006-01-02") != today {
			t = at.Format("01-02 15:04")
		}
		rows = append(rows, formattedFailover{Time: t, Text: e.Text, Count: e.Count})
	}
	return rows
}

func statusTexts(s Snapshot) (menuLabel, panelStatus string) {
	base := "代理未运行"
	if s.Recovery {
		base = "迁移恢复中"
	}
	if s.StartupState != "" {
		base = s.StartupState
	}
	if s.Running && !s.Recovery {
		panelStatus = "代理运行中"
		menuLabel = "代理运行中 · " + s.Address
	} else {
		panelStatus = base
		menuLabel = base
	}
	if s.Waiting {
		wait := fmt.Sprintf("退出中，等待 %d 个请求", s.Active)
		return wait, wait
	}
	return menuLabel, panelStatus
}

func updateTexts(s Snapshot) (menuLabel, panelTitle string) {
	if s.UpdateVersion == "" {
		return "", ""
	}
	menuLabel, panelTitle = "有新版本 "+s.UpdateVersion+"…", "发现新版本"
	switch s.UpdateState {
	case "downloading", "installing":
		menuLabel, panelTitle = "正在下载 "+s.UpdateVersion+"…", "正在下载更新"
	case "ready", "waiting_idle", "restarting":
		menuLabel, panelTitle = "重启以更新到 "+s.UpdateVersion+"…", "重启以完成更新"
	}
	return menuLabel, panelTitle
}
