package desktop

import (
	"context"
	"time"
)

const appUpdateShutdownTimeout = 20 * time.Second

// ServiceShutdown 使用独立上下文，Wails 在调用前已经取消应用上下文。
func (a *Runtime) ServiceShutdown() error {
	a.closing.Store(true)
	a.tray.Stop()
	ctx, cancel := appShutdownContext(a.updateRestarting.Load())
	defer cancel()
	// 与启动钩子串行发布上下文；未启动过的服务无需等待，退出后也不能重新启动。
	a.startupOnce.Do(func() {})
	var started <-chan struct{}
	if a.stopBackground != nil {
		a.stopBackground()
		started = a.startupDone
	}
	if err := runAppShutdown(ctx, started, a.shutdown); err != nil {
		a.logger.Load().Error("更新关停已到总时限，结束 ServiceShutdown 以免助手放弃更新", "error", err)
	}
	return nil
}

func appShutdownContext(updating bool) (context.Context, context.CancelFunc) {
	if updating {
		// 助手只等父进程 30 秒；留 10 秒给 Wails/native 退出及调度余量。
		return context.WithTimeout(context.Background(), appUpdateShutdownTimeout)
	}
	return context.Background(), func() {}
}

func runAppShutdown(ctx context.Context, startupDone <-chan struct{}, shutdown func(context.Context)) error {
	work := func() {
		if startupDone != nil {
			select {
			case <-startupDone:
			case <-ctx.Done():
				return
			}
		}
		shutdown(ctx)
	}
	if ctx.Done() == nil {
		work()
		return nil
	}
	done := make(chan struct{})
	go func() { defer close(done); work() }()
	// Wait/Close 不全支持 ctx；总时限也必须覆盖这些步骤和启动锁等待。
	select {
	case <-done:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// shutdown 在 Wails 应用关闭时调用
func (a *Runtime) shutdown(ctx context.Context) {
	a.mu.Lock()
	if a.shutdownDone != nil {
		done := a.shutdownDone
		a.mu.Unlock()
		<-done
		return
	}
	done := make(chan struct{})
	a.shutdownDone = done
	a.closing.Store(true)
	watcher := a.configWatcher
	server, requests := a.proxyServer, a.proxyRequests
	appUpdate := a.appUpdate
	a.mu.Unlock()
	defer close(done)

	a.logger.Load().Info("🛑 正在关闭 Sinuo...")
	access := a.CodexAccess()
	access.CloseAccess()
	if appUpdate != nil {
		appUpdate.Stop()
	}

	// 0. 先停 Codex 订阅代理新入口：它持有独立 listener 与 WS 连接，
	//    停用只关闭自己的资源，不影响仍被旧入口使用的账号池与追踪服务。
	access.Stop(ctx)

	// 专用入口复用主代理的处理器，必须先停止。
	stopCtx, cancelEntry := context.WithTimeout(ctx, 10*time.Second)
	if err := a.ClaudeEntry().Stop(stopCtx); err != nil {
		a.logger.Load().Error("Claude Code 入口停用失败", "error", err)
	}
	cancelEntry()

	// 1. 停止接收新请求
	if server != nil {
		shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var err error
		if requests != nil {
			err = requests.shutdown(shutdownCtx, server)
		} else {
			err = server.Shutdown(shutdownCtx)
		}
		if err != nil {
			a.logger.Load().Error("代理服务器关闭失败", "error", err)
		}
	}
	a.waitForRequestSettlement()

	// 配置回调和连通性检查可重入应用锁。先取消网络探测，等所有后台读写完成后再释放数据库。
	if watcher != nil {
		if err := watcher.Close(); err != nil {
			a.logger.Load().Error("配置监听关闭失败", "error", err)
		}
	}
	// 账号固定时的设置回调不持有应用锁。closing 已阻止新回调，
	// 这里等配置发布结束，确保后续读库任务已在 background.Wait 前登记。
	a.configMu.Lock()
	a.configMu.Unlock()
	if a.endpointManager != nil {
		a.endpointManager.Stop()
	}
	a.background.Wait()

	a.mu.Lock()

	// 2. 关闭账号池服务后台任务
	if a.accountPoolService != nil {
		if err := a.accountPoolService.Close(); err != nil {
			a.logger.Load().Error("账号池服务关闭失败", "error", err)
		}
	}

	// 3. 停止隐私配置同步并刷写追踪数据。
	if a.privacyService != nil {
		a.privacyService.CloseConfigSourceSync()
	}
	if a.usageTracker != nil {
		if err := a.usageTracker.Close(); err != nil {
			a.logger.Load().Error("使用追踪器关闭失败", "error", err)
		}
	}

	// 4. 关闭核心数据库；它独立于 UsageTracker 生命周期并最后释放。
	if a.coreDatabase != nil {
		if err := a.coreDatabase.Close(); err != nil {
			a.logger.Load().Error("核心数据库关闭失败", "error", err)
		}
	}

	// 5. 关闭事件总线
	if a.eventBus != nil {
		if err := a.eventBus.Stop(); err != nil {
			a.logger.Load().Error("事件总线关闭失败", "error", err)
		}
	}

	a.isRunning = false
	a.mu.Unlock()

	// 已开始的窗口投递可能读取运行状态，不能持有应用写锁等它返回。
	a.logger.Load().Info("✅ Sinuo 已关闭")
	a.closeLogs()
}

// 两个专用入口强制关闭连接后仍可能在结算。三个入口共享业务请求计数，
// 停止受理后等在途业务请求归零。更新重启只限制外层等待，不提前销毁写入服务。
func (a *Runtime) waitForRequestSettlement() {
	activity := a.requestActivity()
	if activity == nil || activity.BeginDrain("desktop-shutdown") == 0 {
		return
	}
	changes, unsubscribe := activity.Subscribe()
	defer unsubscribe()
	for activity.Count() != 0 {
		<-changes
	}
}
