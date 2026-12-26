package pricing

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

func TestEnsureGPT56ModelPricing_InsertsOfficialPrices(t *testing.T) {
	app := newPricingTrackerTestApp(t)
	ctx := context.Background()

	inserted, err := app.EnsureGPT56ModelPricing(ctx)
	if err != nil {
		t.Fatalf("ensure GPT-5.6 pricing failed: %v", err)
	}
	if inserted != 4 {
		t.Fatalf("expected 4 inserted prices, got %d", inserted)
	}

	require.NoError(t, app.Tracker.LoadBaseRates(ctx, app.Store))
	tests := []struct {
		model      string
		input      float64
		output     float64
		cacheWrite float64
		cacheRead  float64
	}{
		{model: "gpt-5.6", input: 5.0, output: 30.0, cacheWrite: 6.25, cacheRead: 0.50},
		{model: "gpt-5.6-sol", input: 5.0, output: 30.0, cacheWrite: 6.25, cacheRead: 0.50},
		{model: "gpt-5.6-terra", input: 2.5, output: 15.0, cacheWrite: 3.125, cacheRead: 0.25},
		{model: "gpt-5.6-luna", input: 1.0, output: 6.0, cacheWrite: 1.25, cacheRead: 0.10},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			rate, err := app.Store.CurrentBaseRate(ctx, tt.model)
			require.NoError(t, err)
			require.Equal(t, store.RateSourceOfficial, rate.Source)
			tracker := app.Tracker
			tracker.RecordRequestStart(tt.model, "127.0.0.1", "billing-test", "POST", "/v1/responses", false)
			tracker.RecordRequestSuccessWithDiagnostics(tt.model, tt.model, &tracking.TokenUsage{InputTokens: 100000}, time.Second, "", nil)
			ref, err := tracker.RecalculateOfficialCost(ctx, tt.model)
			require.NoError(t, err)
			require.InDelta(t, tt.input/10, ref.TotalCost, 1e-12)
			record, err := app.Service.GetPricing(ctx, tt.model)
			if err != nil {
				t.Fatalf("get pricing failed: %v", err)
			}
			if record == nil {
				t.Fatal("expected pricing record")
			}
			if record.InputPrice != tt.input || record.OutputPrice != tt.output ||
				record.CacheCreationPrice5m != tt.cacheWrite || record.CacheCreationPrice1h != tt.cacheWrite ||
				record.CacheReadPrice != tt.cacheRead {
				t.Fatalf("unexpected pricing: %+v", record)
			}
		})
	}
}

func TestEnsureGPT56ModelPricing_PreservesExistingUserPrice(t *testing.T) {
	app := newModelPricingDefaultsTestApp(t)
	ctx := context.Background()

	_, err := app.Service.CreatePricing(ctx, &store.ModelPricingRecord{
		ModelName:            "gpt-5.6-terra",
		DisplayName:          "自定义 Terra",
		Description:          "用户自定义价格",
		InputPrice:           9.0,
		OutputPrice:          18.0,
		CacheCreationPrice5m: 11.25,
		CacheCreationPrice1h: 11.25,
		CacheReadPrice:       0.90,
	})
	if err != nil {
		t.Fatalf("create custom pricing failed: %v", err)
	}

	inserted, err := app.EnsureGPT56ModelPricing(ctx)
	if err != nil {
		t.Fatalf("ensure GPT-5.6 pricing failed: %v", err)
	}
	if inserted != 3 {
		t.Fatalf("expected only 3 missing prices to be inserted, got %d", inserted)
	}

	rate, err := app.Store.CurrentBaseRate(ctx, "gpt-5.6-terra")
	require.NoError(t, err)
	require.Equal(t, store.RateSourceCustom, rate.Source)
	record, err := app.Service.GetPricing(ctx, "gpt-5.6-terra")
	if err != nil {
		t.Fatalf("get custom pricing failed: %v", err)
	}
	if record == nil || record.InputPrice != 9.0 || record.OutputPrice != 18.0 || record.DisplayName != "自定义 Terra" {
		t.Fatalf("expected custom pricing to remain unchanged, got %+v", record)
	}

	inserted, err = app.EnsureGPT56ModelPricing(ctx)
	if err != nil {
		t.Fatalf("second ensure GPT-5.6 pricing failed: %v", err)
	}
	if inserted != 0 {
		t.Fatalf("expected idempotent ensure to insert 0 prices, got %d", inserted)
	}
}

type pricingTestApp struct {
	API
	Dependencies
}

func newPricingTestApp(db *sql.DB, tracker *tracking.UsageTracker) *pricingTestApp {
	app := &pricingTestApp{}
	app.Store = store.NewSQLiteModelPricingStore(db)
	app.Service = service.NewModelPricingService(app.Store)
	app.Tracker = tracker
	app.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	app.MultiplierLock = new(sync.Mutex)
	app.API = New(new(sync.RWMutex).RLocker(), func() Dependencies { return app.Dependencies })
	return app
}

func newModelPricingDefaultsTestApp(t *testing.T) *pricingTestApp {
	t.Helper()
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{DatabasePath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	require.NoError(t, core.InitSchema())
	return newPricingTestApp(core.DB(), nil)
}

func newPricingTrackerTestApp(t *testing.T) *pricingTestApp {
	t.Helper()
	return openPricingTrackerTestApp(t, ":memory:")
}

func openPricingTrackerTestApp(t *testing.T, path string) *pricingTestApp {
	t.Helper()
	tracker, err := tracking.NewUsageTracker(&tracking.Config{
		Enabled: true, DatabasePath: path, BufferSize: 16, BatchSize: 4, FlushInterval: 50 * time.Millisecond,
		MaxRetry: 3, CleanupInterval: 24 * time.Hour, RetentionDays: 30,
		HotPool: &tracking.HotPoolSettings{Enabled: true},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })
	return newPricingTestApp(tracker.GetWriteDB(), tracker)
}

func TestEnsureGPT56ModelPricing_UpgradesOfficialFlatRateOnce(t *testing.T) {
	app := newModelPricingDefaultsTestApp(t)
	ctx := t.Context()
	p := gpt56ModelPricingDefaults()[3]
	_, err := app.Store.Create(ctx, p)
	require.NoError(t, err)
	previous, err := app.Store.CurrentBaseRate(ctx, p.ModelName)
	require.NoError(t, err)
	require.Nil(t, previous.Sheet)
	_, err = app.EnsureGPT56ModelPricing(ctx)
	require.NoError(t, err)
	current, err := app.Store.CurrentBaseRate(ctx, p.ModelName)
	require.NoError(t, err)
	require.NotEqual(t, previous.ID, current.ID)
	require.Equal(t, 1.25, *current.Sheet.Rows[0].Cache30m)
	require.Equal(t, 2.50, *current.Sheet.Rows[0].Cache12h)
	_, err = app.EnsureGPT56ModelPricing(ctx)
	require.NoError(t, err)
	after, err := app.Store.CurrentBaseRate(ctx, p.ModelName)
	require.NoError(t, err)
	require.Equal(t, current.ID, after.ID)
}

func TestInitDefaultModelPricing_MarksOfficialModelsAndNilStoreSyncSafe(t *testing.T) {
	app := newModelPricingDefaultsTestApp(t)
	ctx := t.Context()
	app.InitDefaultModelPricing(ctx)

	for _, model := range []string{
		"claude-sonnet-4-20250514",
		"claude-opus-4-20250514",
		"claude-3-5-sonnet-20241022",
		"claude-sonnet-4-5-20250929",
	} {
		rate, err := app.Store.CurrentBaseRate(ctx, model)
		require.NoError(t, err, model)
		require.Equal(t, store.RateSourceOfficial, rate.Source, model)
	}

	nilStoreApp := newPricingTrackerTestApp(t)
	nilStoreApp.Store = nil
	require.NoError(t, nilStoreApp.SyncPricingToTracker(ctx))
}
