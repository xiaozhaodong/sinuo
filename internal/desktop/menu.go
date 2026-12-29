package desktop

import (
	"sinuo/internal/desktop/trayui"
	timezonepolicy "sinuo/internal/timezone"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// SetupTray 在注册托盘与窗口回调前装配各业务入口。读取运行状态时才申请应用锁。
func (a *Runtime) SetupTray(window *application.WebviewWindow, icons trayui.ThemeIcons) {
	a.tray = trayui.New(trayui.Host{
		Wails: a.wailsApp, Settings: a.Settings(), Accounts: a.Accounts(), Endpoints: a.Endpoints(), Routing: a.Routing(),
		Privacy: a.Privacy(), Claude: a.ClaudeEntry(), Codex: a.CodexAccess(),
		Migration: a.GetMigrationStatus, Update: a.Updates().GetAppUpdateStatus,
		System: func() (bool, string, int) {
			status := a.GetSystemStatus()
			return status.ProxyRunning, status.ProxyHost, status.ProxyPort
		},
		Today: a.Usage().TodayStats,
		Policy: func() (*timezonepolicy.Policy, error) {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.activeTimezonePolicy()
		},
		PrivacyReady: func() bool { a.mu.RLock(); defer a.mu.RUnlock(); return a.privacyService != nil },
		Logger:       a.logger.Load, Emit: a.emit, Notify: a.emitNotification, Restarting: a.updateRestarting.Load,
	})
	a.tray.Setup(window)
	a.tray.BindThemeIcons(icons)
}

func (a *Runtime) ShouldQuit() bool {
	if a.tray == nil {
		return true
	}
	return a.tray.ShouldQuit()
}

// Attach 在注册服务前接入桌面事件和更新客户端。
func (a *Runtime) Attach(wailsApp *application.App) {
	a.wailsApp = wailsApp
	if wailsApp.Event != nil {
		a.frontendEvents = wailsApp.Event
	}
}

// ReportError 使用当前日志配置记录 Wails 运行时错误。
func (a *Runtime) ReportError(err error) {
	a.logger.Load().Error("Wails 运行时错误", "error", err)
}
