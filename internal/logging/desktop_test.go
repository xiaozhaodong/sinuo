package logging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/config"
)

func TestDesktopHandler_Levels(t *testing.T) {
	for name, minLevel := range map[string]slog.Level{
		"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn,
		"error": slog.LevelError, "invalid": slog.LevelInfo,
	} {
		handler := NewDesktopHandler(config.LoggingConfig{Level: name})
		for _, level := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
			if handler.Enabled(context.Background(), level) != (level >= minLevel) {
				t.Errorf("配置 %q，级别 %s 的过滤结果异常", name, level)
			}
		}
	}
}

func TestDesktopHandler_FileAndDisplayFormatting(t *testing.T) {
	for _, unlimited := range []bool{false, true} {
		t.Run(fmt.Sprintf("unlimited=%t", unlimited), func(t *testing.T) {
			dir := t.TempDir()
			cfg := config.LoggingConfig{
				FileEnabled: true, FilePath: filepath.Join(dir, "desktop.log"),
				MaxFileSize: "1MB", DisableResponseLimit: unlimited,
			}
			handler := NewDesktopHandler(cfg)
			file := handler.fileHandler.(*SimpleHandler).fileRotator.currentFile
			console, err := os.Create(filepath.Join(dir, "display.log"))
			if err != nil {
				t.Fatal(err)
			}
			message := strings.Repeat("a", 501)
			func() {
				previous := os.Stdout
				os.Stdout = console
				defer func() { os.Stdout = previous }()
				logger := slog.New(handler)
				logger.Info("hello", "key", "value")
				logger.Warn(message)
			}()
			if err := errors.Join(console.Close(), handler.Close()); err != nil {
				t.Fatal(err)
			}
			if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("日志句柄未关闭，错误 %v", err)
			}
			prefix := regexp.MustCompile(fmt.Sprintf("(?m)^\\[\\d{4}-\\d{2}-\\d{2} \\d{2}:\\d{2}:\\d{2}\\.\\d{3}\\] \\[PID:%d\\] \\[GID:\\d+\\] ", os.Getpid()))
			wantFile := message
			if !unlimited {
				wantFile = message[:500] + "... (文件日志截断)"
			}
			for path, want := range map[string]string{cfg.FilePath: wantFile, console.Name(): message[:500] + "... (显示截断)"} {
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if prefix.ReplaceAllString(string(raw), "") != "[INFO] hello key=value\n[WARN] "+want+"\n" {
					t.Fatalf("日志 %s 格式或截断不符，实际为 %q", filepath.Base(path), raw)
				}
			}
			if got := handler.GetRecentLogs(2); len(got) != 2 || got[0].Attrs["key"] != "value" || got[1].Message != message {
				t.Fatalf("历史记录不应受显示截断影响，实际为 %+v", got)
			}
		})
	}
}

func TestDesktopLogger_DerivedLoggersFollowCurrentHandler(t *testing.T) {
	var guard sync.RWMutex
	var current atomic.Pointer[BroadcastHandler]
	first := NewDesktopHandler(config.LoggingConfig{Level: "debug"})
	current.Store(first)
	logger := NewDesktopLogger(guard.RLocker(), &current)
	child := logger.With("scope", "ignored").WithGroup("sub")
	child.Debug("first", "key", "one")
	next := NewDesktopHandler(config.LoggingConfig{Level: "error"})
	current.Store(next)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	child.Warn("filtered")
	// 模拟过滤检查后、实际写入前恰好发生重载。
	if err := child.Handler().Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelWarn, "filtered-again", 0)); err != nil {
		t.Fatal(err)
	}
	child.Error("second", "key", "two")
	for h, want := range map[*BroadcastHandler]string{first: "first", next: "second"} {
		got := h.GetRecentLogs(5)
		if len(got) != 1 || got[0].Message != want || len(got[0].Attrs) != 1 || got[0].Attrs["key"] == "" {
			t.Fatalf("派生 logger 的历史记录 %+v，预期仅包含 %q 和记录本身的属性", got, want)
		}
	}
	current.Store(nil)
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	child.Error("closed")
	if child.Enabled(context.Background(), slog.LevelError) || len(next.GetRecentLogs(5)) != 1 {
		t.Fatal("关闭后派生 logger 仍然写入旧处理器")
	}
}
