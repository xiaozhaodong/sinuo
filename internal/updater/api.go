// Package updater 负责桌面更新的检查、签名校验、安装和重启。
package updater

import (
	"context"
	"log/slog"
	"sync/atomic"

	"sinuo/config"
	"sinuo/internal/monitor"
	"sinuo/internal/service"
	"sinuo/internal/store"

	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
)

// EventAppUpdateStatus 向前端和托盘发送带版本号的完整更新状态。
const EventAppUpdateStatus = "app-update:status"

// Build 由启动入口传入。发布公钥与隔离验收地址仍沿用原链接变量。
type Build struct {
	Version   string
	Commit    string
	BuildTime string
	PublicKey string
	APIBase   string
}

// Host 提供设置存储、共用请求活动、关闭标志和更新运行时操作。
type Host struct {
	Build      Build
	Config     *config.Config
	Settings   *service.SettingsService
	Store      store.SettingsStore
	Logger     func() *slog.Logger
	Activity   *monitor.RequestActivity
	Closing    *atomic.Bool
	Restarting *atomic.Bool
	Emit       func(string, any)
	Notify     func(string, string, string)
	Init       func(wailsupdater.Config) error
	Check      func(context.Context) (*wailsupdater.Release, error)
	Download   func(context.Context) error
	Restart    func(context.Context) error
}

// API 在更新管理器尚未就绪时仍可提供构建信息。
type API struct {
	build   Build
	current func() *Manager
}

// New 由宿主在自己的读锁内获取当前管理器，后续操作不持有宿主锁。
func New(build Build, current func() *Manager) API {
	return API{build: build, current: current}
}

func (api API) manager() *Manager {
	if api.current == nil {
		return nil
	}
	return api.current()
}
