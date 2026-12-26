package pricing

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
)

func TestModelPricingAPI_SyncsTrackerPricingOnWrite(t *testing.T) {
	app := newPricingTrackerTestApp(t)

	const model = "claude-opus-5-5"
	input := CreateModelPricingInput{
		ModelName:            model,
		InputPrice:           4.0,
		OutputPrice:          20.0,
		CacheCreationPrice5m: 5.0,
		CacheCreationPrice1h: 8.0,
		CacheReadPrice:       0.2,
	}

	if err := app.CreateModelPricing(input); err != nil {
		t.Fatalf("create pricing failed: %v", err)
	}
	want := tracking.ModelPricing{Input: 4.0, Output: 20.0, CacheCreation: 5.0, CacheCreation1h: 8.0, CacheRead: 0.2}
	if got := app.Tracker.GetPricing(model); got != want {
		t.Fatalf("tracker pricing after create = %+v, want %+v", got, want)
	}

	input.InputPrice = 5.0
	input.OutputPrice = 25.0
	if err := app.UpdateModelPricing(model, input); err != nil {
		t.Fatalf("update pricing failed: %v", err)
	}
	want = tracking.ModelPricing{Input: 5.0, Output: 25.0, CacheCreation: 5.0, CacheCreation1h: 8.0, CacheRead: 0.2}
	if got := app.Tracker.GetPricing(model); got != want {
		t.Fatalf("tracker pricing after update = %+v, want %+v", got, want)
	}

	if err := app.DeleteModelPricing(model); err != nil {
		t.Fatalf("delete pricing failed: %v", err)
	}
	if slices.Contains(app.Tracker.GetConfiguredModels(), model) {
		t.Fatalf("tracker still has pricing for %s after delete", model)
	}
}

func TestModelPricingAPI_ExplicitZeroIsPublished(t *testing.T) {
	app := newPricingTrackerTestApp(t)
	const model = "zero-base"
	if err := app.CreateModelPricing(CreateModelPricingInput{ModelName: model, InputPrice: 2}); err != nil {
		t.Fatal(err)
	}
	first := app.Tracker.GetPricing(model)
	if first.Input != 2 || first.Output != 0 || first.CacheCreation1h != 0 {
		t.Fatalf("显式零价被改写: %+v", first)
	}
	if err := app.UpdateModelPricing(model, CreateModelPricingInput{}); err != nil {
		t.Fatal(err)
	}
	if got := app.Tracker.GetPricing(model); got != (tracking.ModelPricing{}) {
		t.Fatalf("免费行包含非零单价: %+v", got)
	}
}

func TestChannelPricingAPI_ListCurrentAccountOverrides(t *testing.T) {
	a := newModelPricingDefaultsTestApp(t)
	account := store.BillingChannel{Type: "account", ID: 83, Name: "显示名称"}
	other := store.BillingChannel{Type: "endpoint", ID: 83}
	zero, one := 0.0, 1.0
	override := store.ChannelModelRule{FastMultiplier: &one}
	zeroFast := store.ChannelModelRule{FastMultiplier: &zero}
	for _, model := range []string{"astra", "sol", "reset", "removed"} {
		require.NoError(t, a.CreateModelPricing(CreateModelPricingInput{ModelName: model, InputPrice: 2}))
		require.NoError(t, a.SaveChannelModelRule(account, model, override))
	}
	require.NoError(t, a.SaveChannelModelRule(account, "sol", zeroFast))
	require.NoError(t, a.SaveChannelModelRule(account, "reset", store.ChannelModelRule{}))
	require.NoError(t, a.SaveChannelModelRule(other, "reset", override))
	require.NoError(t, a.DeleteModelPricing("removed"))

	account.Name = "改名后"
	got, err := a.GetChannelModelRules(account)
	require.NoError(t, err)
	require.Equal(t, map[string]store.ChannelModelRule{"astra": override, "sol": zeroFast}, got)
	got, err = a.GetChannelModelRules(other)
	require.NoError(t, err)
	require.Equal(t, map[string]store.ChannelModelRule{"reset": override}, got)
}

func TestModelPricingAPI_TrackerFailureAfterCommit(t *testing.T) {
	app := newPricingTrackerTestApp(t)
	const model = "refresh-test"
	require.NoError(t, app.CreateModelPricing(CreateModelPricingInput{ModelName: model, InputPrice: 2}))

	// 服务写库成功，追踪器从已关闭的连接加载目录失败。
	original := app.Store
	closed, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	app.Store = store.NewSQLiteModelPricingStore(closed)
	err = app.UpdateModelPricing(model, CreateModelPricingInput{InputPrice: 4})
	require.ErrorContains(t, err, "定价已保存，加载基础费率失败")
	current, err := original.CurrentBaseRate(t.Context(), model)
	require.NoError(t, err)
	require.Equal(t, 4.0, current.Input)
	require.Equal(t, 2.0, app.Tracker.GetPricing(model).Input)

	app.Store = original
	require.NoError(t, app.SyncPricingToTracker(t.Context()))
	require.Equal(t, 4.0, app.Tracker.GetPricing(model).Input)
}

func TestChannelPricingAPI_RequestsKeepTheirOriginalRate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	app := openPricingTrackerTestApp(t, path)
	const model = "version-test"
	publish := func(input float64) {
		zero := 0.0
		sheet := store.RateSheet{Rows: []store.RateRow{{Input: &input, Output: &zero}}}
		require.NoError(t, app.PublishModelRateSheet(model, store.RateSourceOfficial, sheet))
	}
	publish(2)
	app.Tracker.RecordRequestStart("before", "127.0.0.1", "billing-test", "POST", "/v1/responses", false)
	publish(4)
	app.Tracker.RecordRequestStart("after", "127.0.0.1", "billing-test", "POST", "/v1/responses", false)

	for _, id := range []string{"before", "after"} {
		app.Tracker.RecordRequestSuccessWithDiagnostics(id, model, &tracking.TokenUsage{InputTokens: 100000}, time.Second, "", nil)
	}
	assertCosts := func(tracker *tracking.UsageTracker) {
		t.Helper()
		for id, expected := range map[string]float64{"before": .2, "after": .4} {
			rows, _, err := tracker.QueryRequestDetailsWithHotPool(t.Context(), &tracking.QueryOptions{RequestID: id})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.True(t, rows[0].CostKnown)
			require.InDelta(t, expected, rows[0].TotalCostUSD, 1e-9, id)
		}
	}
	assertCosts(app.Tracker)
	require.NoError(t, app.Tracker.Close())
	reopened := openPricingTrackerTestApp(t, path)
	require.NoError(t, reopened.SyncPricingToTracker(t.Context()))
	require.Equal(t, 4.0, reopened.Tracker.GetPricing(model).Input)
	assertCosts(reopened.Tracker)
}

type failingPricingListStore struct {
	store.ModelPricingStore
	err error
}

func (s failingPricingListStore) List(context.Context) ([]*store.ModelPricingRecord, error) {
	return nil, s.err
}

func TestChannelPricingAPI_RateSheetPublicationFailures(t *testing.T) {
	app := newPricingTrackerTestApp(t)
	const model = "publication-test"
	require.NoError(t, app.CreateModelPricing(CreateModelPricingInput{ModelName: model, InputPrice: 2}))
	initial, err := app.Store.CurrentBaseRate(t.Context(), model)
	require.NoError(t, err)
	failure := errors.New("模拟缓存加载失败")
	app.Service = service.NewModelPricingService(failingPricingListStore{app.Store, failure})
	_, err = app.GetModelPricing(model)
	require.NoError(t, err)

	// 无效价表不应产生新版本，也不应继续刷新服务缓存。
	err = app.PublishModelRateSheet(model, store.RateSourceCustom, store.RateSheet{})
	require.Error(t, err)
	require.NotErrorIs(t, err, failure)
	current, err := app.Store.CurrentBaseRate(t.Context(), model)
	require.NoError(t, err)
	require.Equal(t, initial.ID, current.ID)
	require.Equal(t, 2.0, app.Tracker.GetPricing(model).Input)

	// 缓存刷新位于持久化和追踪器发布之后，失败时两者都已更新。
	input, zero := 4.0, 0.0
	sheet := store.RateSheet{Rows: []store.RateRow{{Input: &input, Output: &zero}}}
	err = app.PublishModelRateSheet(model, store.RateSourceCustom, sheet)
	require.ErrorIs(t, err, failure)
	current, err = app.Store.CurrentBaseRate(t.Context(), model)
	require.NoError(t, err)
	require.NotEqual(t, initial.ID, current.ID)
	require.Equal(t, 4.0, current.Input)
	require.Equal(t, 4.0, app.Tracker.GetPricing(model).Input)
	cached, err := app.GetModelPricing(model)
	require.NoError(t, err)
	require.Equal(t, 2.0, cached.InputPrice)
}

type multiplierTestStore struct {
	store.EndpointStore
	store.AccountPoolStore
	t    *testing.T
	lock *sync.Mutex
}

func (s multiplierTestStore) List(context.Context) ([]*store.EndpointRecord, error) {
	require.False(s.t, s.lock.TryLock(), "读取端点时未持有倍率同步锁")
	return []*store.EndpointRecord{{Name: "ep", ID: 10, CostMultiplier: 0, InputCostMultiplier: .5}}, nil
}

func (s multiplierTestStore) ListAccounts(_ context.Context, includeDisabled bool) ([]*store.UpstreamAccountRecord, error) {
	require.False(s.t, s.lock.TryLock(), "读取账号时未持有倍率同步锁")
	require.True(s.t, includeDisabled)
	return []*store.UpstreamAccountRecord{
		nil,
		{ID: 0, ProviderType: "api_key", CostMultiplier: .2},
		{ID: 10, ProviderType: " API_KEY ", CostMultiplier: 0, CacheCreationCostMultiplier1h: .25},
		{ID: 11, ProviderType: "oauth", CostMultiplier: .5},
	}, nil
}

func TestModelPricingAPI_SharedMultiplierLockAndProviderFilter(t *testing.T) {
	app := newPricingTrackerTestApp(t)
	source := multiplierTestStore{t: t, lock: new(sync.Mutex)}
	app.Endpoints, app.Accounts, app.MultiplierLock = source, source, source.lock
	require.NoError(t, app.SyncEndpointMultipliersToTracker(t.Context()))
	require.NoError(t, app.SyncAccountMultipliersToTracker(t.Context()))
	require.Equal(t, tracking.EndpointMultiplier{EndpointID: 10, InputCostMultiplier: .5}, app.Tracker.GetEndpointMultiplier("ep"))
	require.Equal(t, tracking.EndpointMultiplier{CacheCreationCostMultiplier1h: .25}, app.Tracker.GetAccountMultiplier(10))
	require.Equal(t, tracking.DefaultEndpointMultiplier(), app.Tracker.GetAccountMultiplier(0))
	require.Equal(t, tracking.DefaultEndpointMultiplier(), app.Tracker.GetAccountMultiplier(11))
}
