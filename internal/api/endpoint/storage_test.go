package endpoint

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	runtimeendpoint "sinuo/internal/endpoint"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/upstream"

	_ "modernc.org/sqlite"
)

type endpointTestApp struct {
	API
	Dependencies
	guard sync.RWMutex
}

func newEndpointTestApp(t *testing.T) *endpointTestApp {
	t.Helper()
	app := &endpointTestApp{}
	app.Cooldowns = &Cooldowns{}
	app.Upstream = upstream.Endpoints{
		Coordinator:     &upstream.Coordinator{},
		RemoveCooldown:  app.Cooldowns.Remove,
		SyncMultipliers: func(context.Context) error { return nil },
	}
	app.EndpointChanged = func() {
		if !app.guard.TryLock() {
			t.Error("端点更新通知必须在释放应用读锁后触发")
			return
		}
		app.guard.Unlock()
	}
	app.API = New(app.guard.RLocker(), func() Dependencies {
		if app.guard.TryLock() {
			app.guard.Unlock()
			t.Fatal("读取端点依赖前应持有应用读锁")
		}
		return app.Dependencies
	})
	return app
}

func TestCreateEndpointRecord_PersistsModelRewriteRulesAndCacheCreationCostMultiplier1h(t *testing.T) {
	app, cleanup := newEndpointStorageAPITestApp(t)
	defer cleanup()
	availabilityEnabled := false

	input := CreateEndpointInput{
		Name:                          "ep-cache-1h",
		URL:                           "https://api.example.com",
		Token:                         "sk-test-token",
		Priority:                      10,
		FailoverEnabled:               true,
		AvailabilityEnabled:           &availabilityEnabled,
		TimeoutSeconds:                120,
		SupportsCountTokens:           true,
		ModelRewriteRules:             `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"claude-sonnet-4-5","to":"provider-sonnet"}]`,
		CostMultiplier:                1.2,
		InputCostMultiplier:           1.3,
		OutputCostMultiplier:          1.4,
		CacheCreationCostMultiplier:   1.5,
		CacheCreationCostMultiplier1h: 2.5,
		CacheReadCostMultiplier:       1.6,
	}

	if err := app.CreateEndpointRecord(input); err != nil {
		t.Fatalf("CreateEndpointRecord failed: %v", err)
	}

	records, err := app.GetEndpointRecords()
	if err != nil {
		t.Fatalf("GetEndpointRecords failed: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 endpoint record, got %d", len(records))
	}
	if got := records[0].CacheCreationCostMultiplier1h; got != 2.5 {
		t.Fatalf("expected list API cache_creation_cost_multiplier_1h=2.5, got %v", got)
	}
	if got := records[0].ModelRewriteRules; got != input.ModelRewriteRules {
		t.Fatalf("expected list API model_rewrite_rules=%q, got %q", input.ModelRewriteRules, got)
	}
	if records[0].AvailabilityEnabled {
		t.Fatal("expected list API availability_enabled=false")
	}

	record, err := app.GetEndpointRecord("ep-cache-1h")
	if err != nil {
		t.Fatalf("GetEndpointRecord failed: %v", err)
	}
	if got := record.CacheCreationCostMultiplier1h; got != 2.5 {
		t.Fatalf("expected detail API cache_creation_cost_multiplier_1h=2.5, got %v", got)
	}
	if got := record.ModelRewriteRules; got != input.ModelRewriteRules {
		t.Fatalf("expected detail API model_rewrite_rules=%q, got %q", input.ModelRewriteRules, got)
	}
	if record.AvailabilityEnabled {
		t.Fatal("expected detail API availability_enabled=false")
	}
	if runtimeEndpoint := app.Upstream.Manager.GetEndpointByNameAny("ep-cache-1h"); runtimeEndpoint == nil || app.Upstream.Manager.EndpointHardEnabled(runtimeEndpoint) {
		t.Fatalf("expected created endpoint to be hard disabled, got %+v", runtimeEndpoint)
	}

	update := input
	availabilityEnabled = true
	update.AvailabilityEnabled = &availabilityEnabled
	update.CacheCreationCostMultiplier1h = 3.5
	update.ModelRewriteRules = `[{"paths":["/v1/messages","/v1/messages/count_tokens"],"match":"exact","from":"claude-opus-4-1","to":"provider-opus"}]`
	if err := app.UpdateEndpointRecord("ep-cache-1h", update); err != nil {
		t.Fatalf("UpdateEndpointRecord failed: %v", err)
	}

	updated, err := app.GetEndpointRecord("ep-cache-1h")
	if err != nil {
		t.Fatalf("GetEndpointRecord after update failed: %v", err)
	}
	if got := updated.CacheCreationCostMultiplier1h; got != 3.5 {
		t.Fatalf("expected updated detail API cache_creation_cost_multiplier_1h=3.5, got %v", got)
	}
	if got := updated.ModelRewriteRules; got != update.ModelRewriteRules {
		t.Fatalf("expected updated detail API model_rewrite_rules=%q, got %q", update.ModelRewriteRules, got)
	}
	if !updated.AvailabilityEnabled {
		t.Fatal("expected updated detail API availability_enabled=true")
	}
	runtimeEndpoint := app.Upstream.Manager.GetEndpointByNameAny("ep-cache-1h")
	if runtimeEndpoint == nil || runtimeEndpoint.Config.ModelRewriteRules != update.ModelRewriteRules {
		t.Fatalf("expected runtime model rewrite rules to update immediately, got %+v", runtimeEndpoint)
	}
	if !app.Upstream.Manager.EndpointHardEnabled(runtimeEndpoint) {
		t.Fatal("expected updated endpoint to be hard enabled at runtime")
	}
}

func TestCreateEndpointRecord_DefaultsAvailabilityEnabledToTrue(t *testing.T) {
	app, cleanup := newEndpointStorageAPITestApp(t)
	defer cleanup()

	if err := app.CreateEndpointRecord(CreateEndpointInput{
		Name:            "default-availability",
		URL:             "https://default.example.com",
		Priority:        1,
		TimeoutSeconds:  30,
		CostMultiplier:  1,
		FailoverEnabled: true,
	}); err != nil {
		t.Fatalf("CreateEndpointRecord failed: %v", err)
	}

	record, err := app.GetEndpointRecord("default-availability")
	if err != nil {
		t.Fatalf("GetEndpointRecord failed: %v", err)
	}
	if !record.AvailabilityEnabled {
		t.Fatal("omitted availability_enabled must default to true")
	}

	availabilityEnabled := false
	if err := app.UpdateEndpointRecord("default-availability", CreateEndpointInput{
		URL:                 "https://default.example.com",
		Priority:            1,
		TimeoutSeconds:      30,
		CostMultiplier:      1,
		FailoverEnabled:     true,
		AvailabilityEnabled: &availabilityEnabled,
	}); err != nil {
		t.Fatalf("UpdateEndpointRecord hard disable failed: %v", err)
	}
	updated, err := app.GetEndpointRecord("default-availability")
	if err != nil {
		t.Fatalf("GetEndpointRecord after hard disable failed: %v", err)
	}
	if updated.AvailabilityEnabled {
		t.Fatal("explicit availability_enabled=false must persist")
	}
	runtimeEndpoint := app.Upstream.Manager.GetEndpointByNameAny("default-availability")
	if runtimeEndpoint == nil || app.Upstream.Manager.EndpointHardEnabled(runtimeEndpoint) {
		t.Fatalf("explicit availability_enabled=false must hard disable runtime endpoint, got %+v", runtimeEndpoint)
	}
}

func TestUpdateEndpointRecord_SecretEditRequiresExplicitClear(t *testing.T) {
	app, cleanup := newEndpointStorageAPITestApp(t)
	defer cleanup()

	if err := app.CreateEndpointRecord(CreateEndpointInput{
		Name:            "existing-endpoint",
		URL:             "https://existing.example.com",
		Token:           "sk-existing",
		ApiKey:          "api-existing",
		Priority:        1,
		TimeoutSeconds:  30,
		CostMultiplier:  1,
		FailoverEnabled: true,
	}); err != nil {
		t.Fatalf("create existing endpoint failed: %v", err)
	}

	baseUpdate := CreateEndpointInput{
		URL:             "https://updated.example.com",
		Priority:        2,
		TimeoutSeconds:  30,
		FailoverEnabled: true,
	}
	if err := app.UpdateEndpointRecord("existing-endpoint", baseUpdate); err != nil {
		t.Fatalf("update while preserving secrets failed: %v", err)
	}
	preserved, err := app.Upstream.Service.GetEndpoint(context.Background(), "existing-endpoint")
	if err != nil {
		t.Fatalf("get endpoint after preserving secrets failed: %v", err)
	}
	if preserved.Token != "sk-existing" || preserved.ApiKey != "api-existing" {
		t.Fatal("未提交密钥时应保留原值")
	}

	baseUpdate.ClearToken = true
	baseUpdate.ClearApiKey = true
	if err := app.UpdateEndpointRecord("existing-endpoint", baseUpdate); err != nil {
		t.Fatalf("explicit secret clear failed: %v", err)
	}
	cleared, err := app.Upstream.Service.GetEndpoint(context.Background(), "existing-endpoint")
	if err != nil {
		t.Fatalf("get endpoint after clear failed: %v", err)
	}
	if cleared.Token != "" || cleared.ApiKey != "" {
		t.Fatal("明确提交清除标记后应删除原值")
	}

	conflicting := baseUpdate
	conflicting.Token = "replacement"
	if err := app.UpdateEndpointRecord("existing-endpoint", conflicting); err == nil {
		t.Fatal("setting and clearing token in one update must fail")
	}
}

func TestUpdateEndpointRecord_MissingEndpointReturnsError(t *testing.T) {
	app, cleanup := newEndpointStorageAPITestApp(t)
	defer cleanup()

	err := app.UpdateEndpointRecord("missing-endpoint", CreateEndpointInput{
		URL:            "https://missing.example.com",
		Priority:       1,
		TimeoutSeconds: 30,
	})
	if err == nil || !strings.Contains(err.Error(), "端点 'missing-endpoint' 不存在") {
		t.Fatalf("missing endpoint error = %v", err)
	}
}

func TestEndpointDelete_RejectsRecreatedNameAndReportsSyncFailure(t *testing.T) {
	app, runtimeStore, _, cleanup := newEndpointCooldownAPITestApp(t)
	defer cleanup()
	const name = "cooldown-ep"
	original, err := app.PreviewEndpointDeleteImpact(name)
	if err != nil || original.ImpactToken == "" {
		t.Fatalf("初次删除预览失败: %v", err)
	}
	if err := app.DeleteEndpointRecord(name); err != nil {
		t.Fatal(err)
	}
	if err := app.CreateEndpointRecord(CreateEndpointInput{Name: name, URL: "https://recreated.example.invalid"}); err != nil {
		t.Fatal(err)
	}
	id := seedCooldown(t, app, runtimeStore, name)
	app.Cooldowns.setPending(name, id, 5, true)
	refreshErr := errors.New("模拟端点倍率同步失败")
	refreshes := 0
	app.Upstream.SyncMultipliers = func(context.Context) error {
		refreshes++
		if !app.guard.TryLock() {
			t.Fatal("删除后刷新倍率时不应持有应用读锁")
		}
		app.guard.Unlock()
		if !app.Upstream.Coordinator.WriteMutex().TryLock() {
			t.Fatal("删除后刷新倍率时不应持有路由写锁")
		}
		app.Upstream.Coordinator.WriteMutex().Unlock()
		return refreshErr
	}
	stale, err := app.DeleteEndpointRecordWithUnbind(name, original.ImpactToken)
	if err != nil || !stale.Stale || stale.Deleted || stale.CurrentImpact == nil || stale.CurrentImpact.TargetKey != fmt.Sprintf("%s#%d", name, id) {
		t.Fatalf("未装配模型路由服务时也应拒绝同名重建前的删除预览: %v", err)
	}
	if row, err := app.GetEndpointRecord(name); err != nil || !row.CooldownPersistPending || refreshes != 0 {
		t.Fatalf("预览过期不能删除记录、移除冷却标记或刷新倍率: %v", err)
	}
	if _, err := app.DeleteEndpointRecordWithUnbind(name, stale.CurrentImpact.ImpactToken); !errors.Is(err, refreshErr) {
		t.Fatalf("应向调用方返回已提交后的倍率刷新错误: %v", err)
	}
	if row, err := app.Store.Get(context.Background(), name); err != nil || row != nil || refreshes != 1 {
		t.Fatalf("倍率刷新失败不应回滚或重复执行已提交的删除: %v", err)
	}
	if app.Upstream.Manager.GetEndpointByNameAny(name) != nil || app.Cooldowns.isPending(name, id) {
		t.Fatal("删除提交后不应保留运行态或冷却重试标记")
	}
}

func newEndpointStorageAPITestApp(t *testing.T) (*endpointTestApp, func()) {
	t.Helper()

	tmpDir, err := os.MkdirTemp("", "endpoint_storage_api_test_*")
	if err != nil {
		t.Fatalf("create temp dir failed: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("open sqlite failed: %v", err)
	}

	schema := `
		CREATE TABLE IF NOT EXISTS endpoints (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT UNIQUE NOT NULL CHECK (length(trim(name)) > 0),
			url TEXT NOT NULL CHECK (length(trim(url)) > 0),
			token TEXT,
			api_key TEXT,
			headers TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(headers) AND json_type(headers) = 'object'),
			priority INTEGER NOT NULL DEFAULT 1 CHECK (priority >= 0),
			failover_enabled INTEGER NOT NULL DEFAULT 1 CHECK (failover_enabled IN (0, 1)),
			availability_enabled INTEGER NOT NULL DEFAULT 1 CHECK (availability_enabled IN (0, 1)),
			cooldown_seconds INTEGER,
			timeout_seconds INTEGER NOT NULL DEFAULT 300 CHECK (timeout_seconds > 0),
			supports_count_tokens INTEGER NOT NULL DEFAULT 0 CHECK (supports_count_tokens IN (0, 1)),
			model_rewrite_rules TEXT NOT NULL DEFAULT '',
			soft_failure_window_minutes INTEGER,
			soft_failure_threshold INTEGER,
			cost_multiplier REAL NOT NULL DEFAULT 1.0 CHECK (cost_multiplier > 0),
			input_cost_multiplier REAL NOT NULL DEFAULT 1.0 CHECK (input_cost_multiplier > 0),
			output_cost_multiplier REAL NOT NULL DEFAULT 1.0 CHECK (output_cost_multiplier > 0),
			cache_creation_cost_multiplier REAL NOT NULL DEFAULT 1.0 CHECK (cache_creation_cost_multiplier > 0),
			cache_creation_cost_multiplier_1h REAL NOT NULL DEFAULT 1.0 CHECK (cache_creation_cost_multiplier_1h > 0),
			cache_read_cost_multiplier REAL NOT NULL DEFAULT 1.0 CHECK (cache_read_cost_multiplier > 0),
			created_at DATETIME DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now', 'localtime') || '+08:00'),
			updated_at DATETIME DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now', 'localtime') || '+08:00')
		);
		CREATE INDEX IF NOT EXISTS idx_endpoints_priority ON endpoints(priority);
		CREATE INDEX IF NOT EXISTS idx_endpoints_failover ON endpoints(failover_enabled);
		CREATE INDEX IF NOT EXISTS idx_endpoints_availability ON endpoints(availability_enabled);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("create schema failed: %v", err)
	}

	cfg := &config.Config{
		Health: config.HealthConfig{
			Timeout: 5 * time.Second,
		},
		Endpoints: []config.EndpointConfig{},
	}

	manager := runtimeendpoint.NewManager(cfg)
	st := store.NewSQLiteEndpointStore(db)
	svc := service.NewEndpointService(st, manager)

	app := newEndpointTestApp(t)
	app.Config = cfg
	app.Upstream.Manager = manager
	app.Store = st
	app.Upstream.Service = svc
	app.Upstream.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))

	cleanup := func() {
		manager.Stop()
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
	}
	return app, cleanup
}
