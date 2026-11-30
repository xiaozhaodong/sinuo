// app_subscription_proxy.go - Codex 订阅代理运行态装配
// 创建时间: 2026-09-10
//
// 装配顺序：专用配置服务 → 新入口处理器 → 运行态。启动时读取持久化配置，
// 只有 enabled=true 才绑定独立回环 listener；启动失败保留真实错误并推送状态摘要，
// 不影响旧入口、Claude 转发与账号池。
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"sinuo/internal/clientaccess"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
)

// setupCodexSubscriptionProxy 装配新入口；必须在 setupProxyHandler 之后调用。
func (a *App) setupCodexSubscriptionProxy(ctx context.Context) {
	if a.settingsStore == nil {
		a.logger.Warn("⚠️ Codex 订阅代理未装配：设置存储不可用")
		return
	}

	settingsService := service.NewCodexSubscriptionProxySettingsService(a.settingsStore)

	var subscriptionRuntime *proxy.CodexSubscriptionProxyRuntime
	handler := proxy.NewCodexSubscriptionProxyHandler(proxy.SubscriptionProxyHandlerOptions{
		Proxy:           a.proxyHandler,
		Monitoring:      a.monitoringMiddleware,
		Logger:          a.logger,
		NewRequestID:    a.coreDatabase.NewRequestID,
		ObserveUpstream: a.observeSubscriptionResponse,
		Snapshot: func() *proxy.SubscriptionProxySnapshot {
			if subscriptionRuntime == nil {
				return nil
			}
			return subscriptionRuntime.Snapshot()
		},
	})
	subscriptionRuntime = proxy.NewCodexSubscriptionProxyRuntime(handler, a.logger)

	a.subscriptionProxyMu.Lock()
	a.subscriptionProxySettingsService = settingsService
	a.subscriptionProxyHandler = handler
	a.subscriptionProxyRuntime = subscriptionRuntime
	a.subscriptionProxyMu.Unlock()

	a.startCodexSubscriptionProxy(ctx)
	go a.checkCodexClientAccessAfterStartup(ctx)
}

func (a *App) checkCodexClientAccessAfterStartup(ctx context.Context) {
	// 首次启动和迁移恢复都持有 a.mu 写锁，等锁释放后再核对。
	a.mu.RLock()
	shuttingDown := a.shutdownDone != nil
	logger := a.logger
	a.mu.RUnlock()
	if shuttingDown || a.closing.Load() || ctx.Err() != nil {
		return
	}

	// 生命周期只读核对上一批；退出观察仅在用户本次明确延期后启动。
	r, err := a.accessManager().Do(ctx, clientaccess.Input{Action: "status"})
	if a.closing.Load() || ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		logger.Warn("Codex 客户端接入对账失败", "error", err)
	} else if r.Pending != nil && a.ctx != nil {
		a.emit("codex:client-access-changed", nil)
	}
}

// startCodexSubscriptionProxy 按持久化配置启动新入口；未初始化或未启用时不监听。
func (a *App) startCodexSubscriptionProxy(ctx context.Context) {
	obs, err := a.updateSubscriptionProxyRuntime(ctx, subscriptionApply, nil)
	if err != nil {
		a.logger.Error("❌ Codex 订阅代理启动失败", "error", err)
	} else if obs.runtime.State == proxy.SubscriptionProxyStateRunning {
		a.logger.Info("✅ Codex 订阅代理已启动", "listen", obs.runtime.ListenAddr, "mode", obs.runtime.Mode)
	} else {
		return
	}
	a.emitCodexSubscriptionProxyStatus()
}

type subscriptionRuntimeAction uint8

const (
	subscriptionReconcile subscriptionRuntimeAction = iota
	subscriptionApply
	subscriptionStop
	subscriptionUndoInitialization
)

type subscriptionProxyObservation struct {
	config     service.CodexSubscriptionProxyConfigState
	runtime    proxy.SubscriptionProxyStatus
	reconciled bool
}

// 查询先读一次现状。发现分歧时，由写入口在锁内重新读库，旧快照不能用来更新监听。
func (a *App) observeSubscriptionProxy(ctx context.Context) (subscriptionProxyObservation, error) {
	settings, runtime := a.subscriptionProxyDeps()
	obs := subscriptionProxyObservation{runtime: runtime.Status()}
	if settings == nil {
		return obs, nil
	}
	state, err := settings.Load(ctx)
	if err != nil {
		return obs, err
	}
	obs.config, obs.runtime = state, runtime.Status()
	if obs.runtime.State != proxy.SubscriptionProxyStateRunning || subscriptionRuntimeMatches(runtime.Snapshot(), state) {
		return obs, nil
	}
	op, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	return a.updateSubscriptionProxyRuntime(op, subscriptionReconcile, nil)
}

func subscriptionRuntimeMatches(live *proxy.SubscriptionProxySnapshot, state service.CodexSubscriptionProxyConfigState) bool {
	c := state.Config
	return live != nil && state.Initialized && c.Enabled &&
		live.Revision == c.Revision && live.ListenAddr() == c.ListenAddr() &&
		live.Mode == c.Mode && live.WSCompression == c.WSCompression &&
		subtle.ConstantTimeCompare(live.AccessHash, c.AccessHashBytes()) == 1
}

func sameSubscriptionProxyConfig(a, b service.CodexSubscriptionProxyConfig) bool {
	sameHash := subtle.ConstantTimeCompare(a.AccessHashBytes(), b.AccessHashBytes()) == 1
	a.LocalAccessHash, b.LocalAccessHash = nil, nil
	return sameHash && a == b
}

// updateSubscriptionProxyRuntime 串行化监听变更。正常操作只对自己保存或核验过的配置执行指定动作；
// 跨进程写者若在应用期间改变配置，则按最新持久意图重新对账。
func (a *App) updateSubscriptionProxyRuntime(ctx context.Context, action subscriptionRuntimeAction, expected *service.CodexSubscriptionProxyConfig) (subscriptionProxyObservation, error) {
	a.subscriptionProxyUpdateMu.Lock()
	defer a.subscriptionProxyUpdateMu.Unlock()

	settings, runtime := a.subscriptionProxyDeps()
	obs := subscriptionProxyObservation{runtime: runtime.Status()}
	if settings == nil || runtime == nil {
		return obs, nil
	}
	state, err := settings.Load(ctx)
	if err != nil {
		return obs, err
	}

	var runningAddr string
	if obs.runtime.State == proxy.SubscriptionProxyStateRunning {
		runningAddr = obs.runtime.ListenAddr
	}
	var updateErr error
	for {
		obs.config = state
		if err := ctx.Err(); err != nil {
			return obs, errors.Join(updateErr, err)
		}
		if expected != nil && (!state.Initialized || !sameSubscriptionProxyConfig(state.Config, *expected)) {
			updateErr = errors.Join(updateErr, service.ErrCodexSubscriptionProxyRevisionConflict)
			action, expected = subscriptionReconcile, nil
		}
		cfg := state.Config
		var opErr error
		switch action {
		case subscriptionReconcile:
			// 查询只对账已运行过的监听，避免把一次状态读取变成启动命令。
			if runningAddr == "" || subscriptionRuntimeMatches(runtime.Snapshot(), state) {
				return obs, updateErr
			}
			obs.reconciled = true
			opErr = a.reconcileSubscriptionProxy(ctx, runtime, obs, runningAddr)
		case subscriptionApply:
			if !state.Initialized {
				return obs, nil
			}
			opErr = applySubscriptionProxyConfig(ctx, runtime, cfg)
		case subscriptionStop:
			opErr = runtime.Stop(ctx)
		case subscriptionUndoInitialization:
			// 停止失败时保留初始化的配置，供原批次重试。
			opErr = runtime.Stop(ctx)
			if opErr == nil {
				var hash string
				if cfg.LocalAccessHash != nil {
					hash = *cfg.LocalAccessHash
				}
				opErr = settings.UndoInitializationWithHash(ctx, cfg.Revision, hash)
				if opErr == nil {
					obs.config = service.CodexSubscriptionProxyConfigState{Config: service.DefaultCodexSubscriptionProxyConfig()}
					expected = nil
				}
			}
		}
		obs.runtime = runtime.Status()
		if obs.runtime.State == proxy.SubscriptionProxyStateRunning {
			runningAddr = obs.runtime.ListenAddr
		}
		fresh, loadErr := settings.Load(ctx)
		if loadErr != nil {
			return obs, errors.Join(updateErr, opErr, loadErr)
		}
		if fresh.Initialized == obs.config.Initialized && sameSubscriptionProxyConfig(fresh.Config, obs.config.Config) {
			return obs, errors.Join(updateErr, opErr)
		}
		updateErr = errors.Join(updateErr, opErr)
		state, action = fresh, subscriptionReconcile
	}
}

func (a *App) reconcileSubscriptionProxy(ctx context.Context, runtime *proxy.CodexSubscriptionProxyRuntime, obs subscriptionProxyObservation, runningAddr string) error {
	cfg := obs.config.Config
	action := "重新应用"
	var err error
	if !obs.config.Initialized || !cfg.Enabled || runningAddr != cfg.ListenAddr() {
		action = "停止"
		err = runtime.Stop(ctx)
	} else if err = applySubscriptionProxyConfig(ctx, runtime, cfg); err != nil {
		action = "重新应用失败后停止"
		err = errors.Join(err, runtime.Stop(ctx))
	}
	// 启动路径可能持有 a.mu 写锁，对账日志不能再次获取这把锁。
	a.logger.WarnContext(ctx, "Codex 订阅入口运行态对账",
		"action", action, "runtime_revision", obs.runtime.Revision, "runtime_listen", obs.runtime.ListenAddr,
		"config_revision", cfg.Revision, "config_enabled", cfg.Enabled, "config_listen", cfg.ListenAddr(), "error", err)
	return err
}

// applyCodexSubscriptionProxySnapshot 应用已保存的配置，并拒绝使用被并发写入替换的快照。
func (a *App) applyCodexSubscriptionProxySnapshot(ctx context.Context, cfg service.CodexSubscriptionProxyConfig) error {
	_, err := a.updateSubscriptionProxyRuntime(ctx, subscriptionApply, &cfg)
	return err
}

func applySubscriptionProxyConfig(ctx context.Context, runtime *proxy.CodexSubscriptionProxyRuntime, cfg service.CodexSubscriptionProxyConfig) error {
	snapshot, err := codexSubscriptionProxySnapshot(cfg)
	if err != nil {
		return err
	}
	return runtime.Apply(ctx, snapshot)
}

// stopCodexSubscriptionProxy 关闭应用时停用新入口。
func (a *App) stopCodexSubscriptionProxy(ctx context.Context) {
	a.subscriptionProxyUpdateMu.Lock()
	defer a.subscriptionProxyUpdateMu.Unlock()
	_, runtime := a.subscriptionProxyDeps()
	if runtime == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := runtime.Stop(stopCtx); err != nil {
		a.logger.Error("Codex 订阅代理停用失败", "error", err)
	}
}

// codexSubscriptionProxySnapshot 把持久化配置转成运行态快照。
func codexSubscriptionProxySnapshot(cfg service.CodexSubscriptionProxyConfig) (*proxy.SubscriptionProxySnapshot, error) {
	hash := cfg.AccessHashBytes()
	if cfg.Enabled && len(hash) == 0 {
		return nil, fmt.Errorf("Codex 订阅代理缺少可用访问密钥，请重新初始化或轮换后再启用")
	}
	return &proxy.SubscriptionProxySnapshot{
		Revision:      cfg.Revision,
		Enabled:       cfg.Enabled,
		Mode:          cfg.Mode,
		ListenHost:    cfg.ListenHost,
		ListenPort:    cfg.ListenPort,
		WSCompression: cfg.WSCompression,
		AccessHash:    hash,
	}, nil
}

// emitCodexSubscriptionProxyStatus 只推送运行态摘要，不触发请求列表刷新。
func (a *App) emitCodexSubscriptionProxyStatus() {
	if a.ctx == nil {
		return
	}
	status, err := a.GetCodexSubscriptionProxyStatus()
	if err != nil {
		a.logger.Warn("⚠️ Codex 订阅代理状态读取失败", "error", err)
		return
	}
	a.emit(EventCodexSubscriptionProxyStatus, status)
}
