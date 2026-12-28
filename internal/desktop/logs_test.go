package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"sinuo/config"
	"sinuo/internal/logging"
)

type logStreamRecorder struct {
	app      *Runtime
	mu       sync.Mutex
	messages []string
}

func (r *logStreamRecorder) Emit(name string, payload ...any) bool {
	if name != "log:batch" {
		return false
	}
	// Stop 会同步刷新最后一批，窗口读取状态和历史记录不能再次等待日志写锁。
	_ = r.app.GetLogStreamStatus()
	_ = r.app.GetRecentLogs(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range payload[0].([]logging.LogEntry) {
		r.messages = append(r.messages, entry.Message)
	}
	return true
}

func (r *logStreamRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.messages)
}

func newLogRuntime(t *testing.T) (*Runtime, *logStreamRecorder) {
	t.Helper()
	original := slog.Default()
	a := New(Options{})
	a.ctx = context.Background()
	recorder := &logStreamRecorder{app: a}
	a.frontendEvents = recorder
	t.Cleanup(func() {
		a.closing.Store(true)
		a.closeLogs()
		slog.SetDefault(original)
	})
	return a, recorder
}

func TestRuntimeLogs_ReloadCanLogFromFinalDelivery(t *testing.T) {
	a, events := newLogRuntime(t)
	cfg := config.LoggingConfig{Level: "info"}
	logger := a.replaceLogger(cfg)
	old := a.logHandler.Load().Emitter
	old.SetEmitFunc(func(name string, data any) {
		events.Emit(name, data)
		// 模拟窗口事件分发发现错误，又要写入日志。避免测试本身因回归而死锁。
		if !a.logMu.TryRLock() {
			t.Error("投递待发送日志时仍持有日志写锁")
			return
		}
		a.logMu.RUnlock()
		logger.Warn("during-delivery")
	})
	a.StartLogStream()
	logger.Info("before-reload")
	a.replaceLogger(cfg)
	a.logHandler.Load().Emitter.SetEmitFunc(func(name string, data any) {
		events.Emit(name, data)
		if !a.logMu.TryRLock() {
			t.Error("停止订阅时仍持有日志写锁")
			return
		}
		a.logMu.RUnlock()
		logger.Info("after-stop")
	})
	a.StopLogStream()
	if got := events.snapshot(); !slices.Equal(got, []string{"before-reload", "during-delivery"}) {
		t.Fatalf("日志切换时回调写入不完整 %v", got)
	}
}

func TestRuntimeLogs_FullBatchCanStopStream(t *testing.T) {
	// 固定时钟，确保第十条日志同步触发满批投递，定时器不会提前取走日志。
	synctest.Test(t, func(t *testing.T) {
		a, events := newLogRuntime(t)
		logger := a.replaceLogger(config.LoggingConfig{})
		a.logHandler.Load().Emitter.SetEmitFunc(func(name string, data any) {
			events.Emit(name, data)
			if !a.logMu.TryLock() {
				t.Error("满批投递时仍持有日志锁，回调无法停止订阅")
				return
			}
			a.logMu.Unlock()
			a.StopLogStream()
			logger.Info("after-stop")
		})
		a.StartLogStream()
		var want []string
		for i := range 10 {
			want = append(want, strconv.Itoa(i))
			logger.Info(want[i])
		}
		if got := events.snapshot(); !slices.Equal(got, want) || a.GetLogStreamStatus() {
			t.Fatalf("满批回调未同步完成，收到 %v，订阅状态 %v", got, a.GetLogStreamStatus())
		}
		if recent := a.GetRecentLogs(1); len(recent) != 1 || recent[0].Message != "after-stop" {
			t.Fatalf("回调中的日志未写入历史记录 %v", recent)
		}
	})
}

func TestRuntimeLogs_ShutdownWaitsForFullBatchOutsideRuntimeLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _ := newLogRuntime(t)
		logger := a.replaceLogger(config.LoggingConfig{})
		entered, resume := make(chan struct{}), make(chan struct{})
		a.logHandler.Load().Emitter.SetEmitFunc(func(string, any) {
			close(entered)
			<-resume
			if !a.mu.TryRLock() {
				t.Error("关停持有应用写锁等待日志回调，回调无法读取运行状态")
				return
			}
			a.mu.RUnlock()
			_ = a.IsProxyRunning()
		})
		a.StartLogStream()
		go func() {
			for range 10 {
				logger.Info("full")
			}
		}()
		<-entered
		done := make(chan struct{})
		go func() {
			a.shutdown(context.Background())
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("已取出的满批尚未投递完，关停就返回了")
		default:
		}
		close(resume)
		<-done
	})
}

func TestRuntimeLogs_ActiveStreamSurvivesTwoReloads(t *testing.T) {
	a, events := newLogRuntime(t)
	cfg := config.LoggingConfig{Level: "info", FileEnabled: true, MaxFileSize: "1MB"}
	dir := t.TempDir()
	cfg.FilePath = filepath.Join(dir, "0.log")
	logger := a.replaceLogger(cfg)
	derived := logger.With("component", "eventbus").WithGroup("request")
	a.StartLogStream()
	a.StartLogStream()
	derived.Info("synthetic-0")
	for i := 1; i <= 2; i++ {
		old := a.logHandler.Load()
		cfg.FilePath = filepath.Join(dir, strconv.Itoa(i)+".log")
		a.mu.Lock()
		reloaded := a.replaceLogger(cfg)
		a.mu.Unlock()
		if reloaded != slog.Default() || reloaded != a.logger.Load() {
			t.Fatal("默认日志与运行时日志不一致")
		}
		if old == a.logHandler.Load() || old.Emitter.IsEnabled() || !a.GetLogStreamStatus() {
			t.Fatalf("第 %d 次重载未切换已开启的订阅", i)
		}
		derived.Info(fmt.Sprintf("synthetic-%d", i))
	}
	a.StopLogStream()
	a.closeLogs()
	want := []string{"synthetic-0", "synthetic-1", "synthetic-2"}
	if got := events.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("前端收到 %v，预期 %v", got, want)
	}
	for i, message := range want {
		raw, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(i)+".log"))
		if err != nil || strings.Count(string(raw), "synthetic-") != 1 || !strings.Contains(string(raw), message) {
			t.Fatalf("第 %d 代文件输出不符 %q，错误 %v", i, raw, err)
		}
	}
}

func TestRuntimeLogs_InactiveAndPageReentry(t *testing.T) {
	a, events := newLogRuntime(t)
	a.StartLogStream()
	a.StopLogStream()
	if a.GetLogStreamStatus() || a.GetRecentLogs(1) == nil {
		t.Fatal("初始化前状态或空列表不符")
	}
	logger := a.replaceLogger(config.LoggingConfig{})
	a.replaceLogger(config.LoggingConfig{Level: "warn"})
	if a.GetLogStreamStatus() {
		t.Fatal("从未开启的日志页不应自动订阅")
	}
	logger.Error("inactive")
	a.StartLogStream()
	logger.Info("filtered")
	logger.Warn("visible")
	a.StopLogStream()
	a.StopLogStream()
	a.replaceLogger(config.LoggingConfig{Level: "debug"})
	logger.Info("hidden")
	if a.GetLogStreamStatus() {
		t.Fatal("切离日志页后不应恢复订阅")
	}
	a.StartLogStream()
	logger.Debug("visible-again")
	a.StopLogStream()
	if got := events.snapshot(); !slices.Equal(got, []string{"visible", "visible-again"}) {
		t.Fatalf("切页后收到 %v", got)
	}
}

func TestRuntimeLogs_ConcurrentReadsAndClose(t *testing.T) {
	a, events := newLogRuntime(t)
	logger := a.replaceLogger(config.LoggingConfig{})
	a.StartLogStream()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 100 {
				_ = a.GetLogStreamStatus()
				_ = a.GetRecentLogs(10)
				_ = a.logger.Load().Enabled(context.Background(), slog.LevelInfo)
			}
		})
	}
	wg.Go(func() {
		<-start
		for i := range 40 {
			logger.Info(fmt.Sprintf("concurrent-%02d", i))
		}
	})
	close(start)
	for range 10 {
		a.replaceLogger(config.LoggingConfig{})
	}
	wg.Wait()
	a.StopLogStream()
	got := events.snapshot()
	slices.Sort(got)
	if len(got) != 40 {
		t.Fatalf("重载期间收到 %d 条，预期 40 条", len(got))
	}
	for i, msg := range got {
		if msg != fmt.Sprintf("concurrent-%02d", i) {
			t.Fatalf("重载期间出现重复或遗漏 %v", got)
		}
	}
	a.StartLogStream()
	a.closing.Store(true)
	logger.Error("closing")
	previous := a.logHandler.Load()
	a.closeLogs()
	a.closeLogs()
	a.replaceLogger(config.LoggingConfig{})
	a.StartLogStream()
	logger.Error("closed")
	if a.GetLogStreamStatus() || previous.Emitter.IsEnabled() || a.logHandler.Load() != nil || len(a.GetRecentLogs(5)) != 0 {
		t.Fatal("关停后仍有活动的日志处理器")
	}
	if len(events.snapshot()) != len(got) {
		t.Fatal("关停后仍向窗口推送日志")
	}
}

func TestRuntimeLogs_RecentBounds(t *testing.T) {
	a, _ := newLogRuntime(t)
	handler := logging.NewBroadcastHandler(slog.DiscardHandler, 1200)
	a.logHandler.Store(handler)
	for i := range 1100 {
		if err := handler.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, strconv.Itoa(i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	for limit, want := range map[int]int{-1: 500, 0: 500, 1: 1, 1000: 1000, 2000: 1000} {
		if entries := a.GetRecentLogs(limit); len(entries) != want || entries[0].Message != strconv.Itoa(1100-want) || entries[want-1].Message != "1099" {
			t.Errorf("limit=%d，预期 %d 条按时间正序排列的最近日志", limit, want)
		}
	}
}
