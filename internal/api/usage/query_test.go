package usage

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/internal/middleware"
	"sinuo/internal/monitor"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
)

type usageTestApp struct {
	API
	Dependencies
}

func newUsageStatsTestApp(t *testing.T) *usageTestApp {
	t.Helper()
	tracker, err := tracking.NewUsageTracker(&tracking.Config{
		Enabled: true, DatabasePath: ":memory:", BufferSize: 16, BatchSize: 4, FlushInterval: 50 * time.Millisecond,
		MaxRetry: 3, CleanupInterval: 24 * time.Hour, RetentionDays: 30,
		HotPool: &tracking.HotPoolSettings{Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tracker.Close(); err != nil {
			t.Error(err)
		}
	})
	app := &usageTestApp{}
	app.Tracker = tracker
	app.Monitoring = middleware.NewMonitoringMiddleware(nil)
	app.Policy = func() (*timezonepolicy.Policy, error) { return tracker.TimezonePolicy().Snapshot(), nil }
	app.API = New(new(sync.RWMutex).RLocker(), func() Dependencies { return app.Dependencies })
	return app
}

func recordRuntimeStats(app *usageTestApp, tokens *monitor.TokenUsage) {
	connID := app.Monitoring.RecordRequest(testMonitorRequestID(), "endpoint-a", "127.0.0.1", "codex-cli", "POST", "/v1/messages")
	app.Monitoring.RecordResponse(connID, 200, 250*time.Millisecond, 128, "endpoint-a")
	if tokens != nil {
		app.Monitoring.GetMetrics().RecordTokenUsage(connID, "endpoint-a", tokens)
	}
}

// seededRequestLog 是 request_logs 播种行：先落库、再经查询 API 读回，
// 覆盖来源/种类两个新维度在查询侧的口径。
type seededRequestLog struct {
	ID           string
	Kind         string // legacy / generation / compaction
	Source       string // legacy_proxy / codex_subscription_proxy
	UpstreamType string // endpoint / account / subscription
	UpstreamName string
	Model        string
	Status       string
	InputTokens  int64
	OutputTokens int64
	Cost         float64
}

func insertRequestLogRow(t *testing.T, app *usageTestApp, row seededRequestLog) {
	t.Helper()
	if _, err := app.Tracker.GetWriteDB().Exec(`INSERT INTO request_logs (
		request_id, start_time, status, request_family, request_source, request_kind,
		upstream_type, upstream_name, model_name,
		input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, total_cost_usd
	) VALUES (?, ?, ?, 'codex', ?, ?, ?, ?, ?, ?, ?, 0, 0, ?)`,
		row.ID, timezonepolicy.FormatStorage(time.Now().UTC()), row.Status, row.Source, row.Kind,
		row.UpstreamType, row.UpstreamName, row.Model,
		row.InputTokens, row.OutputTokens, row.Cost); err != nil {
		t.Fatalf("failed to seed request log %s: %v", row.ID, err)
	}
}

func explicitUsageWindow() (string, string) {
	now := time.Now()
	return now.Add(-1 * time.Hour).Format("2006-01-02T15:04:05-07:00"),
		now.Add(1 * time.Hour).Format("2006-01-02T15:04:05-07:00")
}

var monitorTestID atomic.Uint32

func testMonitorRequestID() string {
	return fmt.Sprintf("req-%08x", monitorTestID.Add(1))
}

func TestTodayStatsWithoutUsageTracker(t *testing.T) {
	d := Dependencies{}
	api := New(new(sync.RWMutex).RLocker(), func() Dependencies { return d })
	if n, failed, cost, err := api.TodayStats(); err != nil || n != 0 || failed != 0 || cost != 0 {
		t.Fatalf("启动前不应要求数据库和时区，得到 %d %d %f %v", n, failed, cost, err)
	}
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := core.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := core.InitSchema(); err != nil {
		t.Fatal(err)
	}
	d.CoreDB = core.DB()
	d.Policy = func() (*timezonepolicy.Policy, error) { return timezonepolicy.New("Asia/Shanghai") }
	if _, err := d.CoreDB.Exec("INSERT INTO request_logs (request_id,start_time,status,total_cost_usd) VALUES(?,?,?,?)", "today-test", timezonepolicy.FormatStorage(time.Now()), "completed", 0.5); err != nil {
		t.Fatal(err)
	}
	if n, failed, cost, err := api.TodayStats(); err != nil || n != 1 || failed != 0 || cost != 0.5 {
		t.Fatalf("没有追踪器时应读取核心库，得到 %d %d %f %v", n, failed, cost, err)
	}
}
