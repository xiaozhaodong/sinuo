package tray

import "time"

func claudeItems(s Snapshot) []Item {
	if s.ClaudeError != "" {
		return []Item{{Label: "Claude  读取失败", Icon: iconClaude, Children: []Item{info(s.ClaudeError).withIcon(iconAlert), manage("在主窗口管理端点…", "endpoints")}}}
	}
	if !s.ClaudeModels {
		return []Item{claudeGlobalMenu(s)}
	}
	items := []Item{{Label: "Claude  模型路由", Icon: iconClaude,
		Children: scopeNote("Claude Code", s.claudeEntrySubscription(), routingHeader("claude", s.ClaudeBindings, true))}}
	return append(items, claudeBindings(s)...)
}

func claudeGlobalMenu(s Snapshot) Item {
	endpoints := sortedAvailableEndpoints(s.Endpoints)
	items := endpointChoices(Binding{Mode: s.ClaudeMode, Target: s.ClaudeTarget, LastTarget: s.ClaudeLastTarget, Endpoints: endpoints}, "claude", s.Now)
	if len(endpoints) == 0 {
		items = []Item{info("无可用 Claude 端点")}
	}
	items = append([]Item{routingToggle("claude", false, true), separator()}, items...)
	items = append(items, separator(), navigate("在主窗口管理端点…", "endpoints"))
	return Item{Label: "Claude  " + routeLabel(s.ClaudeMode, s.ClaudeTarget, s.ClaudeLastTarget), Icon: iconClaude,
		Children: scopeNote("Claude Code", s.claudeEntrySubscription(), items)}
}

func claudeBindings(s Snapshot) []Item {
	enabled, _ := sortedClaudeBindings(s.ClaudeBindings)
	items := []Item{}
	for _, b := range enabled {
		label, icon := b.Name+"  "+routeLabel(b.Mode, b.Target, b.LastTarget), iconModel
		if b.Kind == "web_tools" {
			icon = iconWebTools
		}
		choices := append(endpointChoices(b, "claude_binding", s.Now), separator(), navigate("管理模型映射…", "claude-model-routing"))
		items = append(items, Item{Label: label, Icon: icon, Children: scopeNote("Claude Code", s.claudeEntrySubscription(), choices)})
	}
	if len(items) == 0 {
		items = append(items, info("尚无启用的模型映射，Claude 请求将返回未分配错误").withIcon(iconAlert))
	}
	return items
}

func endpointChoices(b Binding, kind string, now time.Time) []Item {
	return choiceEntriesToItems(buildEndpointChoiceEntries(b, kind, now))
}
