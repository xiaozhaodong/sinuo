package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sinuo/config"
)

// NewDesktopLogger 供长期持有 logger 的中间件、事件总线和后台任务使用。
// 每次写入都读取同一个当前处理器，重载时不保留上一代文件或发射器。
func NewDesktopLogger(read sync.Locker, current *atomic.Pointer[BroadcastHandler]) *slog.Logger {
	return slog.New(&desktopHandler{read: read, current: current})
}

type desktopHandler struct {
	read    sync.Locker
	current *atomic.Pointer[BroadcastHandler]
}

func (h *desktopHandler) Enabled(ctx context.Context, level slog.Level) bool {
	handler := h.current.Load()
	return handler != nil && handler.Enabled(ctx, level)
}

func (h *desktopHandler) Handle(ctx context.Context, r slog.Record) error {
	flush, err := h.record(ctx, r)
	// 窗口回调可能停止订阅或再次写日志，不能持有日志读锁。
	if flush != nil {
		flush()
	}
	return err
}

func (h *desktopHandler) record(ctx context.Context, r slog.Record) (func(), error) {
	h.read.Lock()
	defer h.read.Unlock()
	// Enabled 与 Handle 之间可能发生重载，按最新级别复核。
	current := h.current.Load()
	if current == nil || !current.Enabled(ctx, r.Level) {
		return nil, nil
	}
	return current.record(ctx, r)
}

// 原 SimpleHandler 仅格式化单条记录的属性，不累积上下文属性和组名。
// 派生 logger 同样跟随当前处理器，不能绑定到旧文件或发射器。
func (h *desktopHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *desktopHandler) WithGroup(string) slog.Handler      { return h }

// Close 由桌面层在停止发射器且已排除并发写入后调用。
func (h *BroadcastHandler) Close() error {
	if closer, ok := h.fileHandler.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// NewDesktopHandler 按桌面日志配置创建控制台、文件和最近 1000 条日志的处理器。
func NewDesktopHandler(cfg config.LoggingConfig) *BroadcastHandler {
	var level slog.Level
	switch cfg.Level {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	var fileRotator *FileRotator
	// 设置文件日志
	if cfg.FileEnabled {
		maxSize, err := ParseSize(cfg.MaxFileSize)
		if err != nil {
			fmt.Printf("警告：无法解析日志文件大小配置 '%s'，使用默认值 100MB: %v\n", cfg.MaxFileSize, err)
			maxSize = 100 * 1024 * 1024
		}

		fileRotator, err = NewFileRotator(cfg.FilePath, maxSize, cfg.MaxFiles, cfg.CompressRotated)
		if err != nil {
			fmt.Printf("警告：无法创建日志文件轮转器: %v\n", err)
			fileRotator = nil
		}
	}

	// 创建 SimpleHandler（文件和控制台输出）
	simpleHandler := &SimpleHandler{
		level:                    level,
		fileRotator:              fileRotator,
		disableFileResponseLimit: cfg.FileEnabled && cfg.DisableResponseLimit,
	}

	// 用 BroadcastHandler 包装（添加日志查看功能）
	broadcastHandler := NewBroadcastHandler(simpleHandler, 1000)

	if cfg.FileEnabled {
		fmt.Printf("🔧 文件日志已启用: 路径=%s\n", cfg.FilePath)
	}

	return broadcastHandler
}

// SimpleHandler 简化的日志处理器
type SimpleHandler struct {
	level                    slog.Level
	fileRotator              *FileRotator
	disableFileResponseLimit bool
}

func (h *SimpleHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *SimpleHandler) Handle(_ context.Context, r slog.Record) error {
	message := r.Message

	var attrs []string
	r.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, fmt.Sprintf("%s=%v", a.Key, a.Value))
		return true
	})

	if len(attrs) > 0 {
		message = message + " " + strings.Join(attrs, " ")
	}

	timestamp := time.Now().Format("2006-01-02 15:04:05.000")
	pid := os.Getpid()
	gid := getGoroutineID()
	level := "INFO"
	switch r.Level {
	case slog.LevelDebug:
		level = "DEBUG"
	case slog.LevelWarn:
		level = "WARN"
	case slog.LevelError:
		level = "ERROR"
	}

	// 文件输出
	if h.fileRotator != nil {
		fileMessage := message
		if !h.disableFileResponseLimit && len(message) > 500 {
			fileMessage = message[:500] + "... (文件日志截断)"
		}
		formattedMessage := fmt.Sprintf("[%s] [PID:%d] [GID:%d] [%s] %s\n", timestamp, pid, gid, level, fileMessage)
		h.fileRotator.Write([]byte(formattedMessage))
	}

	// 控制台输出
	displayMessage := message
	if len(displayMessage) > 500 {
		displayMessage = displayMessage[:500] + "... (显示截断)"
	}

	consoleMessage := fmt.Sprintf("[%s] [PID:%d] [GID:%d] [%s] %s", timestamp, pid, gid, level, displayMessage)
	fmt.Println(consoleMessage)

	return nil
}

func (h *SimpleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return h
}

func (h *SimpleHandler) WithGroup(name string) slog.Handler {
	return h
}

func (h *SimpleHandler) Close() error {
	if h.fileRotator != nil {
		return errors.Join(h.fileRotator.Sync(), h.fileRotator.Close())
	}
	return nil
}

func getGoroutineID() int {
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	idField := strings.Fields(string(buf))[1]
	id, err := strconv.Atoi(idField)
	if err != nil {
		return 0
	}
	return id
}
