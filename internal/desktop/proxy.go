package desktop

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"sinuo/internal/api/settings"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/utils"
)

// setupProxyHandler 设置代理处理器
func (a *Runtime) setupProxyHandler() {
	cfg := a.config.Load()
	// 创建代理处理器
	a.proxyHandler = proxy.NewHandler(a.endpointManager, cfg)
	a.proxyHandler.SetEventBus(a.eventBus)
	if a.settingsService != nil {
		a.proxyHandler.SetCodexIdentityProvider(a.settingsService)
	}

	// 创建中间件
	a.loggingMiddleware = middleware.NewLoggingMiddleware(a.logger.Load())
	a.loggingMiddleware.SetRequestIDGenerator(a.coreDatabase.NewRequestID)
	a.monitoringMiddleware = middleware.NewMonitoringMiddleware(a.endpointManager)
	a.tray.AttachMetrics(a.monitoringMiddleware.GetMetrics())
	a.authMiddleware = middleware.NewAuthMiddleware(cfg.Auth)
	a.lanAccessGate = middleware.NewLANAccessGate(a.logger.Load())
	a.settingsDependencies().SyncLANAccessGate()

	// 连接组件
	a.monitoringMiddleware.SetEventBus(a.eventBus)
	a.loggingMiddleware.SetUsageTracker(a.usageTracker)
	a.loggingMiddleware.SetMonitoringMiddleware(a.monitoringMiddleware)
	a.proxyHandler.SetMonitoringMiddleware(a.monitoringMiddleware)

	if a.usageTracker != nil {
		a.proxyHandler.SetUsageTracker(a.usageTracker)
	}

	if a.accountPoolService != nil {
		a.proxyHandler.SetAccountPoolService(a.accountPoolService)
	}
	if a.codexModelRoutingService != nil {
		a.proxyHandler.SetCodexModelRouter(a.codexModelRoutingService)
	}
	// 请求级故障转移推送到窗口内的全局 Toast；托盘同时记入「最近切换」，
	// 并在主窗口隐藏或最小化时发节流后的系统通知（回调在请求路径上，两者都不阻塞）。
	a.proxyHandler.SetOnFailoverTriggered(func(event proxy.FailoverEvent) {
		a.emitFailoverNotification(event)
		a.tray.Failover(event)
	})
	a.proxyHandler.SetOnClaudeSubscriptionQuota(a.ClaudeEntry().EmitClaudeSubscriptionRateLimit)
	// 🛡️ 注入出站隐私过滤（必须在 SetUsageTracker 之后，重建的 handler 会重新注入）
	if a.privacyService != nil {
		a.proxyHandler.SetPrivacyFilter(a.privacyService)
	}
	providers := settings.Providers{Service: a.settingsService, Logger: a.logger.Load}
	a.proxyHandler.SetCodexModelListProvider(providers)
	a.proxyHandler.SetClaudeModelListProvider(providers)
	a.proxyHandler.SetImageGenerationConfigProvider(providers)
}

// startProxyServer 启动 HTTP 代理服务器
func (a *Runtime) startProxyServer() {
	cfg := a.config.Load()
	mux := http.NewServeMux()

	// 注册监控端点
	a.monitoringMiddleware.RegisterHealthEndpoint(mux)

	// 注册使用追踪健康检查端点
	if a.usageTracker != nil {
		mux.HandleFunc("/health/usage-tracker", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()

			if err := a.usageTracker.HealthCheck(ctx); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				w.Write([]byte(fmt.Sprintf("Usage Tracker unhealthy: %v", err)))
				return
			}

			w.WriteHeader(http.StatusOK)
			w.Write([]byte("Usage Tracker healthy"))
		})
	}

	// 注册代理处理器
	mux.Handle("/", a.loggingMiddleware.Wrap(a.authMiddleware.Wrap(a.proxyHandler)))

	// v5.1+ 端口探测：自动寻找可用端口
	var actualPort int
	var listeners []net.Listener
	var err error
	lanAccess, _ := a.settingsDependencies().LANAccessState()

	if a.portManager != nil {
		// 使用 PortManager 进行端口探测
		listeners, actualPort, err = utils.FindAndBind(a.portManager.GetPreferredPort(), 10, lanAccess)
		if err != nil {
			a.logger.Load().Error("❌ 无法找到可用端口", "error", err)
			a.emitError("代理服务器启动失败", "无法找到可用端口: "+err.Error())
			return
		}
		a.portManager.SetActualPort(actualPort)
		a.portManager.SetLANAccessActive(lanAccess)
	} else {
		// 回退到传统方式（首选端口）
		actualPort = cfg.Server.Port
		listeners, actualPort, err = utils.FindAndBind(actualPort, 1, lanAccess)
		if err != nil {
			a.logger.Load().Error("❌ 端口绑定失败", "port", actualPort, "error", err)
			a.emitError("代理服务器启动失败", fmt.Sprintf("端口 %d 被占用: %v", actualPort, err))
			return
		}
		a.portManager = utils.NewPortManager(actualPort)
		a.portManager.SetActualPort(actualPort)
		a.portManager.SetLANAccessActive(lanAccess)
	}

	// 监听端口由探测结果决定，不能修改已经交给代理和端点管理器的配置。
	a.configMu.Lock()
	bound := *a.config.Load()
	bound.Server.Port = actualPort
	a.config.Store(&bound)
	a.configMu.Unlock()

	proxyHandler := http.Handler(mux)
	if a.lanAccessGate != nil {
		proxyHandler = a.lanAccessGate.Wrap(proxyHandler)
	}
	a.proxyRequests = newProxyRequestLifecycle(proxyHandler)
	a.proxyServer = &http.Server{
		Handler:      a.proxyRequests,
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 0, // 流式请求禁用写入超时
		IdleTimeout:  120 * time.Second,
	}

	// 在 goroutine 中启动服务器
	addresses := make([]string, 0, len(listeners))
	for _, listener := range listeners {
		addresses = append(addresses, listener.Addr().String())
		go func(listener net.Listener) {
			a.logger.Load().Info("🌐 HTTP 代理服务器启动中...", "address", listener.Addr().String())
			if err := a.proxyServer.Serve(listener); err != nil && err != http.ErrServerClosed {
				a.logger.Load().Error("代理服务器启动失败", "address", listener.Addr().String(), "error", err)
				a.emitError("代理服务器启动失败", err.Error())
			}
		}(listener)
	}

	// 等待服务器启动
	time.Sleep(100 * time.Millisecond)

	baseURL := fmt.Sprintf("http://%s:%d", cfg.Server.Host, actualPort)
	a.logger.Load().Info("✅ 代理服务器启动成功",
		"url", baseURL,
		"addresses", addresses)

	// 端口冲突提示
	if a.portManager != nil {
		portInfo := a.portManager.GetPortInfo()
		if portInfo.WasOccupied {
			a.logger.Load().Warn(fmt.Sprintf("⚠️ 首选端口 %d 被占用，已自动切换到端口 %d",
				portInfo.PreferredPort, portInfo.ActualPort))
		}
	}

	// 局域网访问状态提示
	if lanAccess {
		a.logger.Load().Info("局域网访问已开启，其他设备须携带 Token")
		if _, configured := a.settingsDependencies().LANAccessState(); !configured {
			a.logger.Load().Warn("局域网访问已开启，但未设置访问 Token，其他设备的请求会全部被拒绝")
		}
	}
}
