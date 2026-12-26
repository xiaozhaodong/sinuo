// Package claudeentry 管理 Claude Code 专用监听、客户端接入与订阅额度。
// 专用入口复用主代理和日志中间件，独立执行入口校验和请求标记。
package claudeentry

import (
	"context"
	"log/slog"
	"sync"

	"sinuo/config"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

// Host 提供主入口和应用生命周期。Current 调用方持有 Guard，Closing 与 Emit 不得再获取此锁。
type Host struct {
	Guard   *sync.RWMutex
	Current func() State
	Closing func() bool
	Emit    func(string, any)
}

// State 表示主代理的实时状态，端口取当前实际监听值。
type State struct {
	Listening  bool
	ActualPort int
	Auth       config.AuthConfig
	Proxy      *proxy.Handler
}

// Startup 为宿主启动阶段已经装配好的组件。
type Startup struct {
	Settings store.SettingsStore
	Proxy    *proxy.Handler
	Logging  *middleware.LoggingMiddleware
	Logger   *slog.Logger
}

// API 通过独立的入口锁串行化配置保存、监听切换及关停。
type API struct {
	host       Host
	mu         sync.Mutex
	settings   *service.ClaudeCodeEntrySettingsService
	runtime    *proxy.ClaudeCodeEntryRuntime
	quotaProxy *proxy.Handler // 切换额度开关时使用装配时的代理，避免持入口锁再获取应用锁。
}

// New 为当前运行实例创建入口，监听在 Setup 时按配置启动。
func New(host Host) *API {
	return &API{host: host}
}

// Stop 在独立入口锁内排空专用监听，主代理由宿主单独关闭。
func (a *API) Stop(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runtime == nil {
		return nil
	}
	return a.runtime.Stop(ctx)
}
