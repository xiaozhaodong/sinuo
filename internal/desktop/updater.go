package desktop

import (
	"context"

	"sinuo/internal/monitor"
	"sinuo/internal/updater"
)

func (a *Runtime) requestActivity() *monitor.RequestActivity {
	if a == nil || a.monitoringMiddleware == nil {
		return nil
	}
	return a.monitoringMiddleware.GetMetrics().RequestActivity()
}

func (a *Runtime) Updates() updater.API {
	return updater.New(a.build, func() *updater.Manager {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.appUpdate
	})
}

// setupAppUpdate 只在前端运行时与设置服务就绪后装配，管理器不持有应用或窗口。
func (a *Runtime) setupAppUpdate(ctx context.Context) {
	if a.wailsApp == nil || a.settingsService == nil {
		return
	}
	client := a.wailsApp.Updater
	a.appUpdate = updater.Setup(ctx, updater.Host{
		Build: a.build, Config: a.config.Load(), Settings: a.settingsService, Store: a.settingsStore,
		Logger: a.logger.Load, Activity: a.requestActivity(), Closing: &a.closing, Restarting: &a.updateRestarting,
		Emit: a.emit, Notify: a.emitNotification, Init: client.Init, Check: client.Check,
		Download: client.DownloadAndInstall, Restart: client.Restart,
	})
}
