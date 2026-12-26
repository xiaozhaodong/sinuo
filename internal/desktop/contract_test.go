package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"sinuo/config"
	endpointapi "sinuo/internal/api/endpoint"
	"sinuo/internal/api/pricing"
	"sinuo/internal/api/usage"
	"sinuo/internal/endpoint"
	"sinuo/internal/middleware"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"

	"github.com/stretchr/testify/require"
)

func TestGetUsageHeatmap_EmptyDaysJSON(t *testing.T) {
	app := newTestRuntime()
	for _, tc := range []struct {
		zone    string
		wantErr string
	}{
		{"", "active timezone policy is not initialized"},
		{"Asia/Shanghai", ""},
	} {
		app.config.Store(&config.Config{Timezone: tc.zone})
		got, err := app.Usage().GetUsageHeatmap(usage.UsageHeatmapQueryParams{Weeks: 1})
		if tc.wantErr == "" && err != nil {
			t.Fatal(err)
		}
		if tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
			t.Fatalf("时区 %q 查询错误 = %v，期望 %q", tc.zone, err, tc.wantErr)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if got.Timezone != tc.zone || string(fields["days"]) != "[]" {
			t.Fatalf("时区 %q 的空结果不符合前端契约：%s", tc.zone, raw)
		}
	}
}

func TestGetUsageHeatmap_ActiveTimezonePrecedence(t *testing.T) {
	app := newUsageTestRuntime(t)
	app.config.Store(&config.Config{Timezone: "UTC"})
	policy, err := timezonepolicy.New("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		policy *timezonepolicy.Policy
		want   string
	}{
		{nil, app.usageTracker.TimezonePolicy().Name()},
		{policy, policy.Name()},
	} {
		app.timezonePolicy = tc.policy
		got, err := app.Usage().GetUsageHeatmap(usage.UsageHeatmapQueryParams{Weeks: 1})
		if err != nil || got.Timezone != tc.want || len(got.Days) < 1 || len(got.Days) > 7 {
			t.Fatalf("期望使用 %s，实际为 %s，天数 %d，错误 %v", tc.want, got.Timezone, len(got.Days), err)
		}
	}
}

func TestGetUsageHeatmap_HoldsReadLockDuringQuery(t *testing.T) {
	app := newUsageTestRuntime(t)
	db := app.usageTracker.GetReadDB()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// 占住唯一连接，用等待计数确认查询已进入数据库，再探测热重载所需的写锁。
	waits := db.Stats().WaitCount
	done := make(chan error, 1)
	go func() {
		_, err := app.Usage().GetUsageHeatmap(usage.UsageHeatmapQueryParams{Weeks: 1})
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for db.Stats().WaitCount == waits && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if db.Stats().WaitCount == waits {
		t.Error("热力图查询未进入数据库等待")
	}
	if app.mu.TryLock() {
		app.mu.Unlock()
		t.Error("查询结束前释放了应用读锁")
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("归还数据库连接后热力图查询仍未结束")
	}
	if !app.mu.TryLock() {
		t.Fatal("查询结束后仍持有应用读锁")
	}
	app.mu.Unlock()
}

func newUsageTestRuntime(t *testing.T) *Runtime {
	t.Helper()

	app := newTestRuntime()
	app.monitoringMiddleware = middleware.NewMonitoringMiddleware(nil)

	tracker, err := tracking.NewUsageTracker(&tracking.Config{
		Enabled:         true,
		DatabasePath:    ":memory:",
		BufferSize:      16,
		BatchSize:       4,
		FlushInterval:   50 * time.Millisecond,
		MaxRetry:        3,
		CleanupInterval: 24 * time.Hour,
		RetentionDays:   30,
		HotPool: &tracking.HotPoolSettings{
			Enabled: true,
		},
	})
	if err != nil {
		t.Fatalf("failed to create usage tracker: %v", err)
	}
	t.Cleanup(func() {
		_ = tracker.Close()
	})

	app.usageTracker = tracker
	return app
}

func newSettingsTestRuntime(t *testing.T) *Runtime {
	t.Helper()
	db := newDesktopTestDB(t)
	settingsStore := store.NewSQLiteSettingsStore(db)
	settingsService := service.NewSettingsService(settingsStore)
	if err := settingsService.InitDefaults(context.Background()); err != nil {
		t.Fatalf("init defaults failed: %v", err)
	}
	return &Runtime{settingsStore: settingsStore, settingsService: settingsService}
}

func TestChannelPricingAPI_SaveReloadAndSettleZero(t *testing.T) {
	a := newUsageTestRuntime(t)
	db := a.usageTracker.GetWriteDB()
	a.modelPricingStore = store.NewSQLiteModelPricingStore(db)
	a.modelPricingService = service.NewModelPricingService(a.modelPricingStore)
	a.endpointStore = store.NewSQLiteEndpointStore(db)
	manager := endpoint.NewManager(&config.Config{Failover: config.FailoverConfig{Enabled: true, MaxCandidateAttempts: 3}, Health: config.HealthConfig{Timeout: time.Second}})
	t.Cleanup(manager.Stop)
	a.endpointManager = manager
	a.endpointService = service.NewEndpointService(a.endpointStore, manager)
	require.NoError(t, a.Endpoints().CreateEndpointRecord(endpointapi.CreateEndpointInput{Name: "billing-local", FailoverEnabled: true, URL: "http://127.0.0.1:1", InputCostMultiplier: .5, CostMultiplier: 0}))
	ep, err := a.endpointStore.Get(t.Context(), "billing-local")
	require.NoError(t, err)
	require.Positive(t, ep.ID)
	require.Zero(t, ep.CostMultiplier)
	require.NoError(t, a.Endpoints().UpdateEndpointRecord(ep.Name, endpointapi.CreateEndpointInput{Name: ep.Name, URL: ep.URL, FailoverEnabled: true, TimeoutSeconds: 30, CostMultiplier: 0, InputCostMultiplier: .5}))
	plan := manager.PrepareRouteCandidates(t.Context(), endpoint.RouteRequestProfile{})
	require.NotEmpty(t, plan.Plans)
	admission, err := manager.AcquireEndpointAttempt(plan.Plans[0])
	require.NoError(t, err)
	defer admission.Release()
	target := admission.Target.Config()
	require.Equal(t, ep.ID, target.ID)
	n := func(v float64) *float64 { return &v }
	const model = "api-sample"
	require.NoError(t, a.Pricing().PublishModelRateSheet(model, store.RateSourceOfficial, store.RateSheet{Rows: []store.RateRow{{Input: n(2), Output: n(0)}, {Fast: true, Input: n(6), Output: n(0)}}}))
	sheet, err := a.Pricing().GetModelRateSheet(model)
	require.NoError(t, err)
	require.Len(t, sheet.Rows, 2)
	editor, err := a.Pricing().GetModelRateSheetEditor(model)
	require.NoError(t, err)
	require.True(t, editor.Structured)
	require.Positive(t, editor.VersionID)
	require.Equal(t, store.RateSourceOfficial, editor.Source)
	require.Equal(t, *sheet, editor.Sheet)
	require.Nil(t, editor.Sheet.Rows[0].CacheRead)
	require.Equal(t, n(0), editor.Sheet.Rows[0].Output)
	require.NoError(t, a.Pricing().UpdateModelPricing(model, pricing.CreateModelPricingInput{DisplayName: "新显示名", MetadataOnly: true}))
	afterEdit, err := a.Pricing().GetModelRateSheetEditor(model)
	require.NoError(t, err)
	require.Equal(t, editor, afterEdit)
	c := store.BillingChannel{Type: "endpoint", ID: target.ID, Name: target.Name}
	for i, fast := range []*float64{nil, n(0), nil} {
		require.NoError(t, a.Pricing().SaveChannelModelRule(c, model, store.ChannelModelRule{FastMultiplier: fast}))
		saved, err := a.Pricing().GetChannelModelRule(c, model)
		require.NoError(t, err)
		require.Equal(t, fast, saved.FastMultiplier)
		id := fmt.Sprintf("billing-api-%d", i)
		req := proxy.NewRequestLifecycleManager(a.usageTracker, nil, id, nil)
		req.SetModel(model)
		req.StartRequest("127.0.0.1", "api-test", "POST", "/v1/messages", false)
		req.SetEndpointAttempt(target.Name, target.ID, admission.Target.Revision())
		req.SetFirstTokenStartTime(time.Now())
		req.SetResponseReasoning("speed:fast")
		req.CompleteRequest(&tracking.TokenUsage{InputTokens: 100000})
		details, _, err := a.usageTracker.QueryRequestDetailsWithHotPool(t.Context(), &tracking.QueryOptions{RequestID: id})
		require.NoError(t, err)
		require.Len(t, details, 1)
		require.True(t, details[0].CostKnown)
		require.InDelta(t, []float64{.3, 0, .3}[i], details[0].TotalCostUSD, 1e-9)
		lifecycle, err := a.Usage().GetRequestLifecycleDetail(id)
		require.NoError(t, err)
		require.NotNil(t, lifecycle.OfficialRecalculation)
		require.True(t, lifecycle.OfficialRecalculation.Available)
		require.NotNil(t, lifecycle.BillingMultipliers)
		require.Equal(t, .5, lifecycle.BillingMultipliers.Input)
	}
	bad := store.ChannelModelRule{Tiers: []store.ChannelTier{{Threshold: new(int64)}}}
	require.Error(t, a.Pricing().SaveChannelModelRule(c, model, bad))
}
