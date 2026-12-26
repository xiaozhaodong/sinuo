package desktop

import (
	"fmt"

	"sinuo/internal/desktop/trayui"
	"sinuo/internal/events"
	"sinuo/internal/proxy"
)

// frontendEventSender 只负责把已构造的事件交给窗口。广播条件和托盘通知统一由 emit 处理。
type frontendEventSender interface {
	Emit(name string, data ...any) bool
}

// 事件名称常量
const (
	EventSystemStatus  = "system:status"
	EventUsageUpdate   = "usage:update"
	EventRequestUpdate = "request:update"
	EventError         = "error"
	EventNotification  = "notification"
)

// wailsRequestBroadcaster 将内部请求生命周期事件桥接到 Wails WebView。
// 现有 EventBus 接口沿用 SSEBroadcaster 命名，处理 request 与隐私通知。
type wailsRequestBroadcaster struct {
	app *Runtime
}

// emit 是 Go 侧唯一的 Wails 事件出口。应用尚未完成 v3 runtime 初始化时静默跳过，
// 保留旧版 ctx nil 判断的语义。
func (a *Runtime) emit(name string, data any) {
	if a != nil {
		a.tray.Notify(name)
	}
	if a == nil || a.closing.Load() || a.ctx == nil || a.frontendEvents == nil {
		return
	}
	a.frontendEvents.Emit(name, data)
}

func (b *wailsRequestBroadcaster) BroadcastEvent(eventType string, data map[string]interface{}) {
	if b == nil || b.app == nil || b.app.ctx == nil {
		return
	}
	switch eventType {
	case "request":
		b.app.emit(EventRequestUpdate, data)
	case "notification":
		b.app.emitNotificationData(data)
	}
}

func (b *wailsRequestBroadcaster) IsEventManagerActive() bool {
	return b != nil && b.app != nil && b.app.ctx != nil && b.app.wailsApp != nil
}

// emitSystemStatus 发送系统状态更新到前端
func (a *Runtime) emitSystemStatus() {
	if a.ctx == nil || a.closing.Load() {
		return
	}

	status := a.GetSystemStatus()
	a.emit(EventSystemStatus, status)
	a.tray.NotifyRunning(status.ProxyRunning)
}

// emitEndpointUpdate 发送端点状态更新到前端
func (a *Runtime) emitEndpointUpdate() {
	if a.ctx == nil || a.closing.Load() {
		return
	}

	endpoints := a.Endpoints().GetEndpoints()
	// 包装为前端期望的格式 { endpoints: [...] }
	data := map[string]interface{}{
		"endpoints": endpoints,
	}

	if logger := a.logger.Load(); logger != nil {
		logger.Info("📡 [Wails Event] 推送端点更新", "count", len(endpoints))
	}

	a.emit(events.EventEndpointUpdate, data)
}

// emitUsageUpdate 发送使用统计更新到前端
func (a *Runtime) emitUsageUpdate() {
	if a.ctx == nil || a.closing.Load() {
		return
	}

	summary, _ := a.Usage().GetUsageSummary("", "")
	a.emit(EventUsageUpdate, summary)
}

// emitNotification 发送通知到前端
func (a *Runtime) emitNotification(level, title, message string) {
	a.emitNotificationData(map[string]interface{}{
		"level":   level, // "info", "warning", "error", "success"
		"title":   title,
		"message": message,
	})
}

// emitFailoverNotification 将请求级故障转移转换为窗口内全局 Toast 事件。
// 系统通知由托盘另发（trayui/tray_notify.go）：只在主窗口隐藏或最小化时发，且同类 10 分钟内只发一次。
func (a *Runtime) emitFailoverNotification(event proxy.FailoverEvent) {
	laneLabel := "CC 端点"
	if event.Lane == proxy.FailoverLaneCodex {
		laneLabel = "Codex 账号"
	}

	reason := trayui.FailoverReasonLabel(event)
	if event.ReasonDetail != "" {
		reason = fmt.Sprintf("%s（%s）", reason, event.ReasonDetail)
	}

	title := "发生故障转移"
	message := fmt.Sprintf("%s已从「%s」切换到「%s」。原因：%s", laneLabel, event.From, event.To, reason)
	if event.Lane == proxy.FailoverLaneCC {
		// v8 §13.5：临时 fallback 不得描述为"主端点已切换"
		title = "本次请求临时改用备用端点"
		message = fmt.Sprintf("本次请求临时改用「%s」。原因：%s（原端点「%s」）", event.To, reason, event.From)
	}

	a.emitNotificationData(map[string]interface{}{
		"level":         "warning",
		"title":         title,
		"message":       message,
		"kind":          event.Kind,
		"lane":          event.Lane,
		"from":          event.From,
		"to":            event.To,
		"reason_code":   event.ReasonCode,
		"reason_label":  reason,
		"reason_detail": event.ReasonDetail,
		"request_id":    event.RequestID,
		"request_path":  event.RequestPath,
		"attempt":       event.Attempt,
	})
}

func (a *Runtime) emitNotificationData(data map[string]interface{}) {
	if a.ctx == nil || a.closing.Load() {
		return
	}
	a.emit(EventNotification, data)
}
