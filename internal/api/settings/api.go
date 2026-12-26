// Package settings 管理桌面设置、模型目录及供代理读取的配置。
package settings

import (
	"log/slog"
	"sync"

	"sinuo/config"
	"sinuo/internal/middleware"
	"sinuo/internal/service"
	"sinuo/internal/tracking"
	"sinuo/internal/utils"
)

// Dependencies 表示宿主当前的设置服务及运行时组件。
type Dependencies struct {
	Service     *service.SettingsService
	Config      *config.Config
	ConfigLock  sync.Locker // 与宿主发布配置共用，只保护单项开关保存后的同步。
	Tracker     *tracking.UsageTracker
	PortManager *utils.PortManager
	Logger      *slog.Logger
	LANGate     *middleware.LANAccessGate
}

// API 在宿主读锁内取得本次操作使用的依赖。
type API struct {
	guard   sync.Locker
	current func() Dependencies
}

// New 接收宿主读锁和动态依赖，保存设置时沿用服务的同步回调。
func New(guard sync.Locker, current func() Dependencies) API {
	return API{guard: guard, current: current}
}

func (api API) read() (Dependencies, func()) {
	api.guard.Lock()
	return api.current(), api.guard.Unlock
}

// Providers 为代理提供 Claude、Codex 模型列表及图像生成配置，直接读取同一设置服务。
type Providers struct {
	Service *service.SettingsService
	Logger  func() *slog.Logger
}
