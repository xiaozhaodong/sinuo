package desktop

import (
	"fmt"
	"log/slog"
	"os"

	"sinuo/config"
	"sinuo/internal/logging"
	"sinuo/internal/utils"
)

func (a *Runtime) setupLogger() {
	cfg := a.config.Load()
	logger := a.replaceLogger(cfg.Logging)
	utils.SetDebugConfig(cfg)
	logger.Info("✅ 日志系统初始化完成",
		"level", cfg.Logging.Level,
		"file_enabled", cfg.Logging.FileEnabled)
}

// replaceLogger 用于初始化，已有处理器的热重载由调用方在应用锁外收尾。
func (a *Runtime) replaceLogger(cfg config.LoggingConfig) *slog.Logger {
	logger, old := a.swapLogger(cfg)
	if old != nil {
		old.Close()
	}
	return logger
}

// swapLogger 与启停订阅共用日志锁，返回旧发射器供调用方在锁外完成投递。
func (a *Runtime) swapLogger(cfg config.LoggingConfig) (*slog.Logger, *logging.EventEmitter) {
	a.logMu.Lock()
	if a.closing.Load() {
		a.logMu.Unlock()
		return a.logger.Load(), nil
	}
	logger := a.logger.Load()
	old := a.logHandler.Load()
	if old != nil {
		// 文件写入已完成，关闭后才能重开同一路径。窗口投递在锁外完成。
		closeLogFile(old)
	} else {
		logger = logging.NewDesktopLogger(a.logMu.RLocker(), &a.logHandler)
	}
	handler := logging.NewDesktopHandler(cfg)
	// 热重载不能丢弃已取出的旧批次。emit 统一处理应用关闭时的事件抑制。
	handler.Emitter.SetEmitFunc(a.emit)
	if old != nil && old.Emitter.IsEnabled() {
		handler.Emitter.Start(a.ctx)
	}
	a.logHandler.Store(handler)
	a.logger.Store(logger)
	a.logMu.Unlock()
	// 标准库在替换默认输出时会加锁，不能与正在写日志的调用方反向等待。
	slog.SetDefault(logger)
	if old != nil {
		return logger, old.Emitter
	}
	return logger, nil
}

func closeLogFile(handler *logging.BroadcastHandler) {
	if err := handler.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "关闭日志文件失败: %v\n", err)
	}
}

func (a *Runtime) closeLogs() {
	a.logMu.Lock()
	handler := a.logHandler.Swap(nil)
	if handler != nil {
		handler.Emitter.SetEmitFunc(nil)
		closeLogFile(handler)
	}
	a.logMu.Unlock()
	if handler != nil {
		handler.Emitter.Close()
	}
}

// ============================================
// 日志管理相关 Wails 绑定方法
// ============================================

// GetRecentLogs 获取最近的日志（初始加载）
// @param limit 获取的日志数量（默认500，最大1000）
// @return []logging.LogEntry 日志列表
func (a *Runtime) GetRecentLogs(limit int) []logging.LogEntry {
	if limit <= 0 {
		limit = 500 // 默认500条
	}
	if limit > 1000 {
		limit = 1000 // 最多1000条
	}

	// 从 BroadcastHandler 获取日志
	if handler := a.logHandler.Load(); handler != nil {
		return handler.GetRecentLogs(limit)
	}

	return []logging.LogEntry{}
}

// StartLogStream 启动日志实时流
// 前端调用后，开始通过 Wails Events 推送新日志
func (a *Runtime) StartLogStream() {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if handler := a.logHandler.Load(); handler != nil && !a.closing.Load() {
		handler.Emitter.Start(a.ctx)
	}
}

// StopLogStream 停止日志实时流
func (a *Runtime) StopLogStream() {
	a.logMu.Lock()
	handler := a.logHandler.Load()
	if handler == nil {
		a.logMu.Unlock()
		return
	}
	flush := handler.Emitter.Pause()
	a.logMu.Unlock()
	flush()
}

// GetLogStreamStatus 获取日志流状态
// @return bool true=运行中, false=已停止
func (a *Runtime) GetLogStreamStatus() bool {
	handler := a.logHandler.Load()
	return handler != nil && handler.Emitter.IsEnabled()
}
