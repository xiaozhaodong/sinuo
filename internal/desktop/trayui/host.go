// Package trayui 装配桌面托盘、原生菜单、通知和窗口事件。
package trayui

import (
	"log/slog"

	"sinuo/internal/api/account"
	"sinuo/internal/api/claudeentry"
	"sinuo/internal/api/codexaccess"
	"sinuo/internal/api/endpoint"
	"sinuo/internal/api/privacy"
	"sinuo/internal/api/routing"
	"sinuo/internal/api/settings"
	"sinuo/internal/migration"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/updater"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Host 持有当前桌面实例的业务入口。启动期间 Migration 必须可直接读取，不等待应用写锁。
type Host struct {
	Wails     *application.App
	Settings  settings.API
	Accounts  account.API
	Endpoints endpoint.API
	Routing   routing.API
	Privacy   privacy.API
	Claude    *claudeentry.API
	Codex     *codexaccess.API

	Migration    func() migration.Status
	System       func() (running bool, host string, port int)
	Update       func() updater.AppUpdateStatus
	Policy       func() (*timezonepolicy.Policy, error)
	Today        func() (requests, failed int64, cost float64, err error)
	PrivacyReady func() bool
	Logger       func() *slog.Logger
	Emit         func(string, any)
	Notify       func(string, string, string)
	Restarting   func() bool
}

// New 初始化控制器和事件队列。原生资源及回调只在 Setup 时创建。
func New(host Host) *Controller {
	t := &Controller{
		host:    host,
		refresh: make(chan struct{}, 1), immediate: make(chan struct{}, 1),
		open: make(chan struct{}, 1), done: make(chan struct{}),
		icon: newTrayIcon(nil),
	}
	t.notify = newTrayNotify(t)
	return t
}
