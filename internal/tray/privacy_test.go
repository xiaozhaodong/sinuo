package tray

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildPanel_PrivacySectionAndRecentDictionary(t *testing.T) {
	now := time.Date(2026, 12, 4, 14, 20, 0, 0, time.UTC)
	s := runningSnapshot()
	s.Now = now
	s.Location = time.UTC
	s.PrivacyAvailable = true
	s.PrivacyMode = "redact"
	s.PrivacyRestoreEnabled = true
	s.PrivacyStatus = "degraded"
	s.PrivacyDictEnabled = true
	s.PrivacyDictTotal = 12
	for i := range 12 {
		s.PrivacyDictEntries = append(s.PrivacyDictEntries, PrivacyRestoreEntry{
			Token:          "{{SNU_0123456789abcdef0123456789abcd" + string(rune('a'+i)) + "f}}",
			EntryID:        string(rune('1' + i)),
			MaskedValue:    "sk-pro…a1b2",
			TextCount:      int64(i),
			ToolCount:      1,
			LastRestoredAt: now.Add(-time.Minute),
		})
	}

	p := BuildPanel(s)
	if p.Privacy == nil || len(p.Privacy.Segments) != 3 || !p.Privacy.Segments[2].Selected || p.Privacy.Tint != "accent" || p.Privacy.StatusNote != "降级" {
		t.Fatalf("隐私保护面板区块异常: %+v", p.Privacy)
	}
	if p.Privacy.DictRow == nil || p.Privacy.DictRow.Mode != "回填开" || p.Privacy.DictRow.Value != "12 条" {
		t.Fatalf("内存回填字典摘要异常: %+v", p.Privacy.DictRow)
	}

	// 只展示最近 10 条，且每条带按需展开查看原值与复制动作，不包含任何明文原值字段。
	entryCount := 0
	for _, item := range p.Privacy.DictRow.SubItems {
		if len(item.Children) > 0 {
			entryCount++
			hasReveal := slices.ContainsFunc(item.Children, func(c PanelSubItem) bool {
				return c.RevealToken != "" && c.RevealEntryID != "" && c.RevealMasked == "sk-pro…a1b2"
			})
			hasCopyVal := slices.ContainsFunc(item.Children, func(c PanelSubItem) bool {
				return c.Action != nil && c.Action.Kind == "privacy_copy_value"
			})
			hasCopyTok := slices.ContainsFunc(item.Children, func(c PanelSubItem) bool {
				return c.Action != nil && c.Action.Kind == "copy" && strings.HasPrefix(c.Action.Target, "{{SNU_")
			})
			if !hasReveal || !hasCopyVal || !hasCopyTok {
				t.Fatalf("字典子项缺少查看原值/复制能力: %+v", item.Children)
			}
		}
	}
	if entryCount != PrivacyRecentDictLimit {
		t.Fatalf("近期缓存条数应限制为 %d，实际 %d", PrivacyRecentDictLimit, entryCount)
	}

	// 「更多」里提供原生键盘可达的隐私保护模式与响应回填切换。
	hasPrivacyMore := slices.ContainsFunc(p.MoreItems, func(it PanelSubItem) bool {
		return it.Title == "隐私保护" && it.Subtitle == "脱敏转发" && slices.ContainsFunc(it.Children, func(c PanelSubItem) bool {
			return c.Title == "关闭" && !c.Disabled && c.Action != nil && *c.Action == (Action{Kind: "privacy_mode", Mode: "disabled"})
		})
	})
	if !hasPrivacyMore {
		t.Fatalf("更多子菜单应包含隐私保护原生键盘切换项: %+v", p.MoreItems)
	}

	raw, err := json.Marshal(p)
	if err != nil || len(raw) == 0 {
		t.Fatalf("PanelModel 序列化失败: %v", err)
	}
}

func TestBuildPanel_PrivacyWaitingRedactAndClassicMenu(t *testing.T) {
	s := runningSnapshot()
	s.PrivacyAvailable = true
	s.PrivacyMode = "detect"
	s.PrivacyRestoreEnabled = true
	s.PrivacyDictEnabled = false

	p := BuildPanel(s)
	if p.Privacy == nil || p.Privacy.Tint != "warn" || !p.Privacy.Segments[1].Selected {
		t.Fatalf("仅检测模式应标 warn: %+v", p.Privacy)
	}
	if p.Privacy.DictRow.Value != "待脱敏" || p.Privacy.DictRow.ValueTone != "warn" {
		t.Fatalf("仅检测下回填开启应提示待脱敏: %+v", p.Privacy.DictRow)
	}

	items := Build(s)
	modeMenu := menuItem(t, items, "隐私保护  仅检测")
	if !menuItem(t, modeMenu.Children, "仅检测").Checked || !menuItem(t, modeMenu.Children, "开启响应回填").Checked {
		t.Fatalf("经典菜单隐私保护勾选异常: %+v", modeMenu.Children)
	}
	dictMenu := menuItem(t, items, "内存回填字典  待脱敏")
	if !menuItem(t, dictMenu.Children, "清空内存回填字典…").Disabled {
		t.Fatalf("空字典时清空项应禁用: %+v", dictMenu.Children)
	}
}

func TestPrivacyReceipts(t *testing.T) {
	for _, tc := range []struct {
		receipt SwitchReceipt
		title   string
		bodySub string
		target  string
	}{
		{SwitchReceipt{Kind: "privacy_mode", Mode: "disabled", Subject: "dict_cleared"}, "隐私保护已关闭", "字典已清空", "privacy-protection"},
		{SwitchReceipt{Kind: "privacy_mode", Mode: "detect"}, "隐私保护已切换为仅检测", "不改写", "privacy-protection"},
		{SwitchReceipt{Kind: "privacy_mode", Mode: "redact", Subject: "restore_active"}, "隐私保护已切换为脱敏转发", "响应回填已生效", "privacy-protection"},
		{SwitchReceipt{Kind: "privacy_restore", Mode: "on", Subject: "waiting_redact"}, "响应回填已开启", "脱敏转发", "privacy-restore"},
		{SwitchReceipt{Kind: "privacy_restore", Mode: "off"}, "响应回填已关闭", "字典已清空", "privacy-restore"},
		{SwitchReceipt{Kind: "privacy_clear_dict"}, "内存回填字典已清空", "不受影响", "privacy-restore"},
	} {
		if !IsSwitchAction(tc.receipt.Kind) {
			t.Fatalf("%s 应计入切换回执", tc.receipt.Kind)
		}
		notice, ok := ReceiptNotice(tc.receipt)
		if !ok || notice.Title != tc.title || !strings.Contains(notice.Body, tc.bodySub) || notice.Target != tc.target {
			t.Fatalf("回执不符: got=%+v ok=%v wantTitle=%q wantSub=%q", notice, ok, tc.title, tc.bodySub)
		}
	}
}
