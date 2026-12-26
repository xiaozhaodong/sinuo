package desktop

import (
	"context"

	"sinuo/internal/api/claudeentry"
	"sinuo/internal/api/codexaccess"
)

// 独立入口的事件沿用启动前不广播的约定，不能在监听器回调中重入应用读锁。
func (a *Runtime) emitAccessEvent(name string, data any) {
	if a.ctx != nil {
		a.emit(name, data)
	}
}

func (a *Runtime) CodexAccess() *codexaccess.API {
	a.codexOnce.Do(func() {
		a.codexAccess = codexaccess.New(codexaccess.Host{
			Snapshot: a.codexAccessState, Context: func() context.Context { return a.ctx },
			Closing: a.closing.Load, Emit: a.emitAccessEvent, Logger: a.logger.Load,
			MainPort: func() int { return a.Settings().GetPortInfo().ActualPort }, Usage: a.Usage(),
		})
	})
	return a.codexAccess
}

func (a *Runtime) codexAccessState() codexaccess.State {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cfg := a.config.Load()
	state := codexaccess.State{
		AccountStore: a.accountPoolStore, Listening: a.proxyServer != nil, HasCore: a.coreDatabase != nil, Shutdown: a.shutdownDone != nil,
	}
	if cfg != nil {
		state.Auth = cfg.Auth
		state.PoolEnabled = cfg.AccountPool.Enabled
	}
	return state
}

func (a *Runtime) setupCodexSubscriptionProxy(ctx context.Context) {
	a.CodexAccess().Setup(ctx, codexaccess.Startup{
		Settings: a.settingsStore, Proxy: a.proxyHandler, Monitoring: a.monitoringMiddleware, Core: a.coreDatabase,
	})
}

func (a *Runtime) ClaudeEntry() *claudeentry.API {
	a.claudeOnce.Do(func() {
		a.claudeEntry = claudeentry.New(claudeentry.Host{
			Guard: &a.mu, Current: a.claudeMainStateLocked, Closing: a.closing.Load, Emit: a.emitAccessEvent,
		})
	})
	return a.claudeEntry
}

// claudeMainStateLocked 由启动写锁或入口读取时的读锁保护，专用入口额度只需要当前主处理器。
func (a *Runtime) claudeMainStateLocked() claudeentry.State {
	cfg := a.config.Load()
	state := claudeentry.State{Proxy: a.proxyHandler}
	if a.proxyServer != nil && cfg != nil && a.portManager != nil && a.shutdownDone == nil && !a.closing.Load() {
		state.ActualPort = a.portManager.GetActualPort()
		state.Listening = state.ActualPort > 0
		state.Auth = cfg.Auth
	}
	return state
}
