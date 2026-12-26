// Package codexaccess 管理 Codex 本地订阅监听、客户端接入以及会话历史恢复。
package codexaccess

import (
	"context"
	"log/slog"
	"sync"

	"sinuo/config"
	"sinuo/internal/api/usage"
	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

// EventCodexSubscriptionProxyStatus 只推运行态摘要，请求列表仍用 request:update。
const EventCodexSubscriptionProxyStatus = "codex-subscription-proxy:status"

// Host 由同一个桌面运行实例提供。Setup 可能已持有宿主写锁，
// Logger、Context 和 Emit 不能再次申请宿主读锁。
type Host struct {
	Snapshot func() State
	Context  func() context.Context
	Closing  func() bool
	Emit     func(string, any)
	MainPort func() int
	Usage    usage.API
	Logger   func() *slog.Logger
}

// State 在宿主读锁内取得，供客户端操作和启动后的异步核对使用。
type State struct {
	Auth         config.AuthConfig
	PoolEnabled  bool
	AccountStore store.AccountPoolStore
	Listening    bool
	HasCore      bool
	Shutdown     bool
}

// Startup 由主代理完成初始化后直接传入，装配期间不需要回读宿主。
type Startup struct {
	Settings   store.SettingsStore
	Proxy      *proxy.Handler
	Monitoring *middleware.MonitoringMiddleware
	Core       *tracking.CoreDatabase
}

// API 的接入操作和手动同步共用一个历史管理器，监听修改共用同一操作队列。
type API struct {
	host                  Host
	accessOnce            sync.Once
	accessManagerInstance *clientaccess.Manager
	accessSignals         accessSignals
	historyOnce           sync.Once
	historySync           *codexhistory.Manager

	subscriptionProxyMu              sync.RWMutex
	subscriptionProxyUpdateMu        sync.Mutex
	subscriptionProxySettingsService *service.CodexSubscriptionProxySettingsService
	subscriptionProxyHandler         *proxy.CodexSubscriptionProxyHandler
	subscriptionProxyRuntime         *proxy.CodexSubscriptionProxyRuntime
}

// New 为一个运行实例创建唯一的接入控制器。
func New(host Host) *API { return &API{host: host} }

// HasRuntime 表示订阅代理已经完成装配，监听可以处于停止状态。
func (a *API) HasRuntime() bool {
	_, runtime := a.subscriptionProxyDeps()
	return runtime != nil
}

// CloseAccess 在停止监听前取消接入流程，未完成装配时不创建管理器。
func (a *API) CloseAccess() {
	if a.HasRuntime() {
		a.accessManager().Close()
	}
}
