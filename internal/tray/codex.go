package tray

import (
	"fmt"
	"strings"
	"time"
)

func codexItems(s Snapshot) []Item {
	if s.CodexError != "" {
		return []Item{{Label: "Codex  读取失败", Icon: iconCodex, Children: []Item{info(s.CodexError).withIcon(iconAlert), manage("在主窗口管理账号池…", "account-pool")}}}
	}
	if !s.CodexModels {
		return []Item{codexGlobalMenu(s)}
	}
	items := []Item{{Label: "Codex  模型路由", Icon: iconCodex,
		Children: scopeNote("Codex", s.codexEntrySubscription(), routingHeader("codex", s.CodexBindings, s.CodexRoutingAvailable))}}
	return append(items, codexBindings(s)...)
}

func codexGlobalMenu(s Snapshot) Item {
	label, pinned := "自动", int64(0)
	if account, ok := s.currentCodexAccount(); ok {
		label = "自动 → " + account.Name
		if account.Pinned {
			label, pinned = "固定 → "+account.Name, account.ID
		}
		if name, left, ok := tightestWindow(account); ok {
			label += fmt.Sprintf(" · %s 剩 %.0f%%", name, left)
		}
	}
	items := choiceEntriesToItems(buildCodexPoolChoiceEntries(s.Accounts, pinned, s.RecentAccountID, s.Now))
	if len(s.Accounts) == 0 {
		items = []Item{info("无可用 Codex 账号")}
	}
	items = append([]Item{routingToggle("codex", false, s.CodexRoutingAvailable), separator()}, items...)
	items = append(items, separator(), navigate("在主窗口管理账号池…", "account-pool"))
	return Item{Label: "Codex  " + label, Icon: iconCodex, Children: scopeNote("Codex", s.codexEntrySubscription(), items)}
}

func accountGroup(a Account) int {
	switch strings.ToLower(strings.TrimSpace(a.Group)) {
	case "primary", "主组":
		return 0
	case "backup", "备组":
		return 1
	case "cold", "冷备":
		return 2
	}
	if a.Priority <= 10 {
		return 0
	}
	if a.Priority <= 20 {
		return 1
	}
	return 2
}

func accountQuota(a Account) string {
	if a.Provider == "api_key" {
		return "5h / d7 无限额"
	}
	if strings.EqualFold(a.Plan, "free") {
		return "d7 " + remaining(a.WeeklyUsed)
	}
	return "5h " + remaining(a.FiveHourUsed) + " · d7 " + remaining(a.WeeklyUsed)
}

// currentCodexAccount：全局账号池模式下的当前账号，固定账号优先，否则取最近一次调度命中的账号。
func (s Snapshot) currentCodexAccount() (Account, bool) {
	var recent *Account
	for i, account := range s.Accounts {
		if account.Pinned {
			return account, true
		}
		if account.ID == s.RecentAccountID {
			recent = &s.Accounts[i]
		}
	}
	if recent == nil {
		return Account{}, false
	}
	return *recent, true
}

// tightestWindow 取剩余更少的额度窗口（相同时取 5h），与请求页角标同一口径；
// free 只有 d7，api_key 无限额与读数未知时返回 false。
func tightestWindow(a Account) (name string, left float64, ok bool) {
	if a.Provider == "api_key" {
		return "", 0, false
	}
	windows := []struct {
		name string
		used *float64
	}{{"5h", a.FiveHourUsed}, {"d7", a.WeeklyUsed}}
	if strings.EqualFold(a.Plan, "free") {
		windows = windows[1:]
	}
	for _, window := range windows {
		if window.used == nil {
			continue
		}
		if value := remainingPercent(*window.used); !ok || value < left {
			name, left, ok = window.name, value, true
		}
	}
	return name, left, ok
}

func codexBindings(s Snapshot) []Item {
	enabled, modelCount, _ := sortedCodexBindings(s.CodexBindings)
	accounts := accountsByID(s.Accounts)
	items := []Item{}
	for _, b := range enabled {
		target := ""
		if b.TargetID != 0 {
			target = modelAccountName(accounts, b.TargetID)
		}
		choices := append(choiceEntriesToItems(buildCodexModelChoiceEntries(b, accounts, s.Now)), separator(), navigate("管理模型映射…", "codex-model-routing"))
		icon := iconModel
		if b.Kind == "search" {
			icon = iconWebTools
		}
		items = append(items, Item{Label: b.Name + "  " + routeLabel(b.Mode, target, ""), Icon: icon,
			Children: scopeNote("Codex", s.codexEntrySubscription(), choices)})
	}
	if modelCount == 0 {
		items = append(items, info("尚无启用的模型绑定，未匹配的模型将返回未分配错误").withIcon(iconAlert))
	}
	return items
}

func modelAccountName(accounts map[int64]Account, id int64) string {
	if account, ok := accounts[id]; ok && account.Name != "" {
		return account.Name
	}
	return fmt.Sprintf("账号 %d", id)
}

func modelAccountState(a Account, exists, paused bool, now time.Time) string {
	if paused {
		return "未参与自动调度"
	}
	if !exists {
		return "账号不存在"
	}
	if !a.Enabled || a.State == accountAuthDisabled {
		return "已停用"
	}
	if !a.HasCredential {
		return "无凭据"
	}
	if a.Cooling {
		return withCooldown(cooldownStatus, a.CooldownUntil, now)
	}
	return "可参与"
}
