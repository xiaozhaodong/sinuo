package desktop

import (
	"time"

	"sinuo/internal/events"
)

// setupEventBus 设置事件总线
func (a *Runtime) setupEventBus() {
	a.eventBus = events.NewEventBus(a.logger.Load())
	// 请求追踪页使用 Wails 事件驱动刷新；其他前端状态仍沿用各自现有推送路径。
	a.eventBus.SetSSEBroadcaster(&wailsRequestBroadcaster{app: a})
	if err := a.eventBus.Start(); err != nil {
		a.logger.Load().Error("事件总线启动失败", "error", err)
	}
}

// setupEventBridges 设置事件桥接
// 将内部 EventBus 事件转发到 Wails 前端
func (a *Runtime) setupEventBridges() {
	// 注意：当前 EventBus 实现不支持订阅回调
	// 我们使用定时轮询来更新前端状态
	a.background.Go(func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-a.ctx.Done():
				return
			case <-ticker.C:
				if !a.closing.Load() {
					a.emitSystemStatus()
				}
			}
		}
	})

	a.logger.Load().Info("📡 事件桥接已启用")
}

// startHistoryCollector 启动历史数据收集器
// 定期收集 Metrics 历史数据点，用于图表显示
func (a *Runtime) startHistoryCollector() {
	if a.monitoringMiddleware == nil {
		a.logger.Load().Warn("⚠️  监控中间件未初始化，跳过历史数据收集器启动")
		return
	}

	// 立即收集一次初始数据点
	// 注意：必须直接在原始 *Metrics 上调用 AddHistoryDataPoints()
	// 不能调用 GetMetrics() 获取副本，因为那样修改的是副本而不是原始数据
	metrics := a.monitoringMiddleware.GetMetrics()
	if metrics != nil {
		metrics.AddHistoryDataPoints()
		a.logger.Load().Info("📊 初始历史数据点已收集")
	}

	a.background.Go(func() {
		ticker := time.NewTicker(30 * time.Second) // 每30秒收集一次
		defer ticker.Stop()

		a.logger.Load().Info("📊 历史数据收集器已启动 (30秒间隔)")

		for {
			select {
			case <-a.ctx.Done():
				a.logger.Load().Info("📊 历史数据收集器已停止")
				return
			case <-ticker.C:
				// 收集历史数据点
				// 直接在原始 *Metrics 上调用，而不是获取副本
				metrics := a.monitoringMiddleware.GetMetrics()
				if metrics != nil {
					metrics.AddHistoryDataPoints()
				}
			}
		}
	})
}

// emitError 发送错误通知到前端
func (a *Runtime) emitError(title, message string) {
	if a.ctx != nil {
		a.emit("error", map[string]string{
			"title":   title,
			"message": message,
		})
	}
}

// emitConfigReloaded 通知前端配置已重载
func (a *Runtime) emitConfigReloaded() {
	if a.ctx != nil {
		a.emit(events.EventConfigReloaded, nil)
	}
}
