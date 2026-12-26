package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type watcherLogs chan string

func (logs watcherLogs) Write(p []byte) (int, error) {
	logs <- string(p)
	return len(p), nil
}

func (logs watcherLogs) waitFor(t *testing.T, fragment string) {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		select {
		case line := <-logs:
			if strings.Contains(line, fragment) {
				return
			}
		case <-deadline:
			t.Fatalf("没有收到日志 %q", fragment)
		}
	}
}

func watcherConfig(port int) string {
	return fmt.Sprintf("timezone: UTC\nserver:\n  port: %d\nendpoints_storage:\n  type: sqlite\n", port)
}

func newTestConfigWatcher(t *testing.T) (*ConfigWatcher, watcherLogs) {
	t.Helper()
	path := writeConfigFixture(t, watcherConfig(8100))
	// 保证第一次写入的修改时间晚于初始文件，不依赖文件系统的时间精度。
	initial := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, initial, initial); err != nil {
		t.Fatal(err)
	}
	logs := make(watcherLogs, 32)
	watcher, err := NewConfigWatcher(path, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := watcher.Close(); err != nil {
			t.Error(err)
		}
	})
	return watcher, logs
}

func writeWatchedConfig(t *testing.T, watcher *ConfigWatcher, port int) {
	t.Helper()
	if err := os.WriteFile(watcher.configPath, []byte(watcherConfig(port)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForWatcher[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(4 * time.Second):
		t.Fatal("等待配置监听器超时")
		var zero T
		return zero
	}
}

func TestConfigWatcher_CloseWaitsForCallback(t *testing.T) {
	t.Parallel()
	w, _ := newTestConfigWatcher(t)
	started, finish, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(release)
	w.AddReloadCallback(func(*Config) error {
		close(started)
		<-finish
		close(done)
		return nil
	})
	writeWatchedConfig(t, w, 8101)
	waitForWatcher(t, started)
	closed := make(chan error, 4)
	for range cap(closed) {
		go func() { closed <- w.Close() }()
	}
	waitForWatcher(t, w.stop)
	// 等待回调时，原配置仍可读，注册和日志更新也能完成。
	read := make(chan int, 1)
	go func() {
		w.AddReloadCallback(func(*Config) error { return nil })
		w.UpdateLogger(slog.New(slog.DiscardHandler))
		read <- w.GetConfig().Server.Port
	}()
	if old := waitForWatcher(t, read); old != 8100 {
		t.Fatalf("回调结束前发布了配置 %d", old)
	}
	select {
	case err := <-closed:
		t.Fatalf("回调仍在执行时 Close 已返回 %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	for range cap(closed) {
		if err := waitForWatcher(t, closed); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
	default:
		t.Fatal("Close 未等待回调完成")
	}
}

func TestConfigWatcher_ReloadsAreSerial(t *testing.T) {
	t.Parallel()
	w, originalLogs := newTestConfigWatcher(t)
	nextLogs := make(watcherLogs, 32)
	nextLogger := slog.New(slog.NewTextHandler(nextLogs, nil))
	applied := make(chan [2]int, 4)
	finish := make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(release)
	w.AddReloadCallback(func(cfg *Config) error {
		w.UpdateLogger(nextLogger)
		applied <- [2]int{w.GetConfig().Server.Port, cfg.Server.Port}
		if cfg.Server.Port == 8101 {
			<-finish
		}
		return nil
	})
	writeWatchedConfig(t, w, 8101)
	originalLogs.waitFor(t, "检测到配置文件变更")
	if got := waitForWatcher(t, applied); got != [2]int{8100, 8101} {
		t.Fatalf("首次重载 %v", got)
	}
	writeWatchedConfig(t, w, 8102)
	select {
	case got := <-applied:
		t.Fatalf("第一份配置尚未发布时已执行第二次回调 %v", got)
	case <-time.After(650 * time.Millisecond):
	}
	release()
	nextLogs.waitFor(t, "服务器端口变更")
	nextLogs.waitFor(t, "配置文件重新加载成功")
	if got := waitForWatcher(t, applied); got != [2]int{8101, 8102} {
		t.Fatalf("第二次重载 %v", got)
	}
	nextLogs.waitFor(t, "配置文件重新加载成功")
	if port := w.GetConfig().Server.Port; port != 8102 {
		t.Fatalf("第二次重载后配置被覆盖 %d", port)
	}
}

func TestConfigWatcher_DebounceAndFailedReload(t *testing.T) {
	t.Parallel()
	w, logs := newTestConfigWatcher(t)
	applied := make(chan int, 4)
	w.AddReloadCallback(func(cfg *Config) error {
		applied <- cfg.Server.Port
		if cfg.Server.Port == 8102 {
			return errors.New("测试拒绝配置")
		}
		return nil
	})
	writeWatchedConfig(t, w, 8101)
	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	writeWatchedConfig(t, w, 8102)
	logs.waitFor(t, "测试拒绝配置")
	if got := waitForWatcher(t, applied); got != 8102 || time.Since(start) < 500*time.Millisecond {
		t.Fatalf("没有合并连续写入或过早执行，端口 %d", got)
	}
	if port := w.GetConfig().Server.Port; port != 8100 {
		t.Fatalf("回调失败后仍发布了配置 %d", port)
	}
	writeWatchedConfig(t, w, 8103)
	logs.waitFor(t, "配置文件重新加载成功")
	if got := waitForWatcher(t, applied); got != 8103 || w.GetConfig().Server.Port != 8103 {
		t.Fatalf("失败后的重试没有应用最新配置 %d", got)
	}
}

func TestConfigWatcher_CloseCancelsPendingReload(t *testing.T) {
	t.Parallel()
	w, _ := newTestConfigWatcher(t)
	applied := make(chan int, 1)
	w.AddReloadCallback(func(cfg *Config) error {
		applied <- cfg.Server.Port
		return nil
	})
	writeWatchedConfig(t, w, 8101)
	time.Sleep(100 * time.Millisecond)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeWatchedConfig(t, w, 8102)
	select {
	case got := <-applied:
		t.Fatalf("关闭后仍应用了端口 %d", got)
	case <-time.After(550 * time.Millisecond):
	}
}

func TestConfigWatcher_ConcurrentLoggerReplacement(t *testing.T) {
	first, second := slog.New(slog.DiscardHandler), slog.New(slog.DiscardHandler)
	w := &ConfigWatcher{}
	w.UpdateLogger(first)
	before := &Config{Server: ServerConfig{Port: 8100}}
	after := &Config{Server: ServerConfig{Port: 8101}}
	var group sync.WaitGroup
	group.Go(func() {
		for range 100 {
			w.UpdateLogger(second)
			w.UpdateLogger(first)
		}
	})
	for range 100 {
		w.logConfigChanges(before, after)
	}
	group.Wait()
}
