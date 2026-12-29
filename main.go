// main.go - Sinuo Wails 应用入口
// 保留原有的核心功能，添加 Wails 桌面应用支持

package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"

	"sinuo/internal/appdir"
	"sinuo/internal/desktop/trayui"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

// 版本信息
var (
	Version   = "6.6.3"
	Commit    = "unknown"
	BuildTime = "unknown"
)

// 正式发布签名公钥；私钥只保存在 GitHub Secret SINUO_UPDATE_SIGNING_KEY 与维护者的离线备份中。
// 更换密钥会使已安装版本无法校验之后的更新，须先发布一个携带新公钥、仍由旧私钥签名的过渡版本。
var appUpdatePublicKey = "UdJdmnIbI/PpATa4oMtF9e7goPX0C3E93MwhbfNPoL4="

// 仅供隔离真机验收通过 ldflags 覆盖；空值使用 api.github.com。
var appUpdateAPIBase = ""

// 命令行参数
var (
	configPath  = flag.String("config", "config/config.yaml", "配置文件路径")
	showVersion = flag.Bool("version", false, "显示版本信息")
)

// 嵌入前端资源
//
//go:embed all:frontend/dist
var assets embed.FS

// 嵌入应用图标
//
//go:embed build/appicon.png
var icon []byte

//go:embed build/appicon-light.png
var lightIcon []byte

// 网页和非 macOS 彩色托盘共用 48 像素浅色图标。
//
//go:embed frontend/public/favicon-light.png
var lightTrayIcon []byte

// 嵌入默认配置文件
//
//go:embed config/config.yaml
var defaultConfigContent []byte

func main() {
	// 助手进程是 App 自身重新执行，必须在 flag、数据迁移和任何业务初始化前退出。
	updater.HandleHelperMode()
	flag.Parse()

	// 处理版本标志
	if *showVersion {
		fmt.Printf("Sinuo Desktop\n")
		fmt.Printf("Version: %s\n", Version)
		fmt.Printf("Commit: %s\n", Commit)
		fmt.Printf("Built: %s\n", BuildTime)
		os.Exit(0)
	}

	if err := runWithAppDataMigration(runDesktop, showAppDataMigrationError); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// runWithAppDataMigration 是业务初始化的唯一前置门槛；失败不能进入正常桌面启动。
func runWithAppDataMigration(start func() error, showError func(error)) error {
	migrated, err := appdir.MigrateLegacyAppDataDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "应用数据目录迁移失败（旧数据仍保留在原目录）: %v\n", err)
		showError(err)
		return err
	}
	if migrated {
		fmt.Printf("✅ 应用数据目录已迁移: %s -> %s\n", appdir.LegacyDesktopName, appdir.DesktopName)
	}
	return start()
}

// showAppDataMigrationError 只运行原生事件循环，不注册业务服务、窗口或托盘。
// v3 Dialog.Show 需要已就绪的原生主线程，因此等 ApplicationStarted 后再弹框。
func showAppDataMigrationError(migrationErr error) {
	dialogApp := application.New(application.Options{Name: "Sinuo", Icon: icon})
	dialogApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		dialog := dialogApp.Dialog.Error().SetTitle("Sinuo 数据目录迁移失败")
		dialog.SetMessage(fmt.Sprintf("请先完全退出 AI Switchboard（菜单栏图标 → 退出）后再启动 %s；若旧 App 已退出仍提示，请打开一次旧 App 再正常退出。\n\n旧数据仍保留在原目录。\n%v", appdir.DesktopName, migrationErr))
		buttonLabel := "退出"
		if runtime.GOOS == "windows" {
			// v3 Windows MessageBox 只按固定英文响应名匹配回调。
			buttonLabel = "Ok"
		}
		dialog.AddButton(buttonLabel).SetAsDefault().SetAsCancel().OnClick(func() {
			go dialogApp.Quit()
		})
		dialog.Show()
	})
	if err := dialogApp.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "无法显示迁移错误对话框: %v\n", err)
	}
}

func runDesktop() error {
	// 创建应用实例
	app := NewApp()
	// 创建 v3 应用实例。ServiceStartup 只登记上下文并异步初始化业务组件，
	// 这样迁移恢复页可以在后台启动期间正常显示。
	wailsApp := application.New(application.Options{
		Name:         "Sinuo",
		Description:  fmt.Sprintf("AI 编程工具的本地网关\n版本 %s", Version),
		Icon:         icon,
		MarshalError: marshalWailsError,
		ShouldQuit:   app.runtime.ShouldQuit,
		ErrorHandler: app.runtime.ReportError,
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Windows: application.WindowsOptions{DisableQuitOnLastWindowClosed: true},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true},
	})
	app.runtime.Attach(wailsApp)
	if runtime.GOOS == "darwin" {
		menu := wailsApp.NewMenu()
		menu.AddRole(application.AppMenu)
		menu.AddRole(application.EditMenu)
		menu.AddRole(application.WindowMenu)
		wailsApp.Menu.Set(menu)
	}

	window := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "",
		Width:     1280,
		Height:    800,
		MinWidth:  1024,
		MinHeight: 600,
		Hidden:    runtime.GOOS == "windows",
		// 背景色在窗口创建到 WebView 首帧之间可见；v3 默认构建下透明配置为空操作，
		// 因此保持窗口不透明并使用暗色 canvas #0b1120，避免首帧前显示 clearColor。
		BackgroundColour: application.NewRGBA(11, 17, 32, 255),
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropNormal,
			// 统一工具栏：红绿灯下移到 52pt 工具栏的竖直中线，前端侧边栏顶部与内容区工具栏同高。
			TitleBar: application.MacTitleBarHiddenInsetUnified,
		},
		Windows: application.WindowsWindow{
			DisableIcon:  false,
			BackdropType: application.None,
		},
		URL: "/",
	})
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(_ *application.WindowEvent) {
		app.runtime.DomReady()
	})
	app.runtime.SetupTray(window, trayui.ThemeIcons{Dark: icon, Light: lightIcon, LightTray: lightTrayIcon})
	wailsApp.RegisterService(application.NewService(app))

	return wailsApp.Run()
}

// formatWailsError 提供给 MarshalError 的错误字段结构。
// v3 前端最终收到的是 Error 实例，message 来自 err.Error()。
func formatWailsError(err error) map[string]any {
	if err == nil {
		return nil
	}
	return map[string]any{"message": err.Error()}
}

// marshalWailsError：v3 前端收到的是 Error 实例，message 来自 err.Error()；
// MarshalError 只决定序列化后的 cause 字段。
func marshalWailsError(err error) []byte {
	if err == nil {
		return nil
	}
	payload, marshalErr := json.Marshal(formatWailsError(err))
	if marshalErr != nil {
		return nil
	}
	return payload
}
