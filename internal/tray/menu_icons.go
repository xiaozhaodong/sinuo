package tray

import "strings"

// 菜单项图标名即 assets/menu 下的文件名，由 scripts/generate-tray-icons.py 从 lucide 生成（brand 取自 BrandMark）。
// 改动这里时同步脚本中的 MENU_LUCIDE。
const (
	iconStatus    = "activity"
	iconStats     = "chart-no-axes-column"
	iconClaude    = "sparkle"
	iconEntry     = "plug"
	iconSubscribe = "key-round"
	iconEndpoint  = "route"
	iconQuota     = "gauge"
	iconCodex     = "code-xml"
	iconApp       = "brand"
	iconRequests  = "waypoints"
	iconLogs      = "scroll-text"
	iconMenuBar   = "panel-top"
	iconQuit      = "power"
	iconAuto      = "wand-sparkles"
	iconModel     = "box"
	iconWebTools  = "globe"
	iconManage    = "settings-2"
	iconAlert     = "circle-alert"
	iconInfo      = "info"
	iconEnable    = "circle-play"
	iconDisable   = "circle-stop"
	iconPool      = "user-round"
	// 解除冷却与复制接入地址
	iconClearCooldown = "timer-reset"
	iconCopy          = "copy"
	// 最近切换与菜单栏文字
	iconHistory     = "history"
	iconMenuBarText = "type"
	// 隐私保护与内存回填字典
	iconPrivacy = "shield-check"
	iconDict    = "book-open"
	iconTrash   = "trash-2"
)

var menuIcons = loadMenuIcons()

func loadMenuIcons() map[string][]byte {
	entries, err := assets.ReadDir("assets/menu")
	if err != nil {
		panic("托盘菜单图标资源缺失: " + err.Error())
	}
	icons := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		icons[strings.TrimSuffix(entry.Name(), ".png")] = mustAsset("menu/" + entry.Name())
	}
	return icons
}

// MenuIcon 返回菜单项图标（32px、144dpi 的黑色透明图，即 16pt @2x）；未知名称返回 nil。
func MenuIcon(name string) []byte { return menuIcons[name] }

// MenuIconNames 返回全部内置菜单图标名称，供原生渲染层预注册。
func MenuIconNames() []string {
	names := make([]string, 0, len(menuIcons))
	for name := range menuIcons {
		names = append(names, name)
	}
	return names
}

func (i Item) withIcon(icon string) Item {
	i.Icon = icon
	return i
}
