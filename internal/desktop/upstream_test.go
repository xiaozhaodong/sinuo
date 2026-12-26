package desktop

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/api/routing"
	"sinuo/internal/endpoint"
	"sinuo/internal/modelrouting"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
	"sinuo/internal/upstream"

	"github.com/stretchr/testify/require"
)

// 路由事件发送前会重新读取 Codex 绑定。测试使用真实单连接数据库和共享的写锁，
// 只将最终的窗口接收端替换为记录器，能发现持锁发布和重复发布。
type routingEventLog struct {
	names     []string
	changes   []routing.ModelRoutingSettingsInfo
	overrides []routing.ClaudeRoutingState
}

func (l *routingEventLog) Emit(name string, payload ...any) bool {
	l.names = append(l.names, name)
	switch name {
	case routing.EventModelRoutingUpdate:
		l.changes = append(l.changes, payload[0].(routing.ModelRoutingSettingsInfo))
	case routing.EventClaudeRoutingUpdate:
		l.overrides = append(l.overrides, payload[0].(routing.ClaudeRoutingState))
	}
	return true
}

func newUpstreamRuntime(t *testing.T) (*Runtime, *routingEventLog) {
	t.Helper()
	app := newUsageTestRuntime(t)
	app.ctx = t.Context()
	app.config.Store(&config.Config{Health: config.HealthConfig{Timeout: time.Second}})
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: filepath.Join(t.TempDir(), "upstream.db")})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	require.NoError(t, core.InitSchema())
	core.DB().SetMaxOpenConns(1)
	app.coreDatabase = core
	app.setupSettingsStore()
	app.endpointManager = endpoint.NewManager(app.config.Load())
	t.Cleanup(app.endpointManager.Stop)
	app.endpointStore = store.NewSQLiteEndpointStore(core.DB())
	app.endpointService = service.NewEndpointService(app.endpointStore, app.endpointManager)
	app.setupAccountPoolStore()
	t.Cleanup(func() { require.NoError(t, app.accountPoolService.Close()) })
	app.setupModelRoutingService(t.Context())
	require.Same(t, &app.upstreams, app.accountDependencies().Coordinator)
	require.Same(t, &app.upstreams, app.endpointDependencies().Upstream.Coordinator)
	require.Same(t, &app.upstreams, app.routingDependencies().Coordinator)
	on := true
	_, err = app.Routing().UpdateModelRoutingSettings(routing.UpdateModelRoutingSettingsInput{ClaudeEnabled: &on, CodexEnabled: &on})
	require.NoError(t, err)
	events := &routingEventLog{}
	app.frontendEvents = events
	return app, events
}

func timedDelete(t *testing.T, deleteFn func() (upstream.UpstreamDeleteResult, error)) (upstream.UpstreamDeleteResult, error) {
	t.Helper()
	done := make(chan upstreamDeleteTestOutcome, 1)
	go func() { result, err := deleteFn(); done <- upstreamDeleteTestOutcome{result: result, err: err} }()
	select {
	case outcome := <-done:
		return outcome.result, outcome.err
	case <-time.After(3 * time.Second):
		t.Fatal("删除或提交后的事件重入路由锁，未按时完成")
		return upstream.UpstreamDeleteResult{}, nil
	}
}

type unavailableMultiplierStore struct{ store.AccountPoolStore }

func (unavailableMultiplierStore) ListAccounts(context.Context, bool) ([]*store.UpstreamAccountRecord, error) {
	return nil, errors.New("模拟倍率读取失败")
}

func TestUpstream_AccountEventsAfterCommit(t *testing.T) {
	for _, failReload := range []bool{false, true} {
		name := "正常刷新"
		if failReload {
			name = "提交后倍率读取失败"
		}
		t.Run(name, func(t *testing.T) {
			app, events := newUpstreamRuntime(t)
			rec, err := app.accountPoolService.CreateAccount(t.Context(), &store.UpstreamAccountRecord{ProviderType: "api_key", AccountName: "sample", CredentialRaw: "fixture", Priority: 1, Enabled: true, State: "active"})
			require.NoError(t, err)
			_, err = app.Accounts().PinUpstreamAccountSelection(rec.ID)
			require.NoError(t, err)
			_, err = app.codexModelRoutingService.CreateBinding(t.Context(), service.CodexModelRouteBindingInput{Model: "sample", AccountIDs: []int64{rec.ID}, Enabled: true, RouteMode: modelrouting.RouteModeAuto})
			require.NoError(t, err)
			preview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(rec.ID)
			require.NoError(t, err)
			require.Equal(t, "pinned", preview.GlobalOverrideMode)
			del := func() (upstream.UpstreamDeleteResult, error) {
				return app.Accounts().DeleteUpstreamAccountWithUnbind(rec.ID, preview.ImpactToken)
			}
			_, err = app.coreDB().Exec("CREATE TRIGGER reject_account BEFORE DELETE ON upstream_accounts BEGIN SELECT RAISE(ABORT, 'rollback'); END")
			require.NoError(t, err)
			_, err = timedDelete(t, del)
			require.ErrorContains(t, err, "rollback")
			require.Empty(t, events.names)
			_, err = app.coreDB().Exec("DROP TRIGGER reject_account")
			require.NoError(t, err)
			if failReload {
				app.accountPoolStore = unavailableMultiplierStore{app.accountPoolStore}
			}
			result, err := timedDelete(t, del)
			if failReload {
				require.ErrorContains(t, err, "模拟倍率读取失败")
			} else {
				require.NoError(t, err)
				require.True(t, result.Deleted)
			}
			require.Equal(t, []string{routing.EventModelRoutingUpdate}, events.names)
			require.Equal(t, 0, events.changes[0].CodexBindingCount)
			require.True(t, events.changes[0].CodexEnabled)
			var count int
			require.NoError(t, app.coreDB().QueryRow("SELECT COUNT(*) FROM upstream_accounts WHERE id=?", rec.ID).Scan(&count))
			require.Zero(t, count)
			_, pinned, err := app.accountPoolService.GetActiveSelectionAccountID(t.Context())
			require.NoError(t, err)
			require.False(t, pinned)
		})
	}
}

func TestUpstream_EndpointEventsRollbackAndStale(t *testing.T) {
	app, events := newUpstreamRuntime(t)
	const name = "demo"
	_, err := app.endpointService.CreateEndpoint(t.Context(), &store.EndpointRecord{Name: name, URL: "http://127.0.0.1:1", Priority: 1, FailoverEnabled: true, TimeoutSeconds: 10, CostMultiplier: 1})
	require.NoError(t, err)
	_, err = app.modelRoutingService.CreateBinding(t.Context(), service.ModelRouteBindingInput{Model: "sample", Endpoints: []string{name}, RouteMode: modelrouting.RouteModeAuto, Enabled: true})
	require.NoError(t, err)
	app.endpointManager.SetClaudeRoutingOverride(endpoint.RouteOverrideState{Mode: endpoint.RouteModeManualFixed, EndpointName: name})
	preview, err := app.Endpoints().PreviewEndpointDeleteImpact(name)
	require.NoError(t, err)
	require.Equal(t, endpoint.RouteModeManualFixed, preview.GlobalOverrideMode)
	result, err := timedDelete(t, func() (upstream.UpstreamDeleteResult, error) {
		return app.Endpoints().DeleteEndpointRecordWithUnbind(name, "stale")
	})
	require.NoError(t, err)
	require.True(t, result.Stale)
	require.Equal(t, &preview, result.CurrentImpact)
	require.Empty(t, events.names)
	del := func() (upstream.UpstreamDeleteResult, error) {
		return app.Endpoints().DeleteEndpointRecordWithUnbind(name, preview.ImpactToken)
	}
	_, err = app.coreDB().Exec("CREATE TRIGGER reject_endpoint BEFORE DELETE ON endpoints BEGIN SELECT RAISE(ABORT, 'rollback'); END")
	require.NoError(t, err)
	_, err = timedDelete(t, del)
	require.ErrorContains(t, err, "rollback")
	require.Equal(t, []string{routing.EventClaudeRoutingUpdate, routing.EventClaudeRoutingUpdate}, events.names)
	require.Equal(t, endpoint.RouteModeAuto, events.overrides[0].Mode)
	require.Equal(t, endpoint.RouteModeManualFixed, events.overrides[1].Mode)
	require.Equal(t, name, events.overrides[1].EndpointName)
	require.Greater(t, events.overrides[1].Revision, events.overrides[0].Revision)
	_, err = app.coreDB().Exec("DROP TRIGGER reject_endpoint")
	require.NoError(t, err)
	*events = routingEventLog{}
	result, err = timedDelete(t, del)
	require.NoError(t, err)
	require.True(t, result.Deleted)
	require.Equal(t, []string{routing.EventClaudeRoutingUpdate, routing.EventModelRoutingUpdate}, events.names)
	require.Equal(t, endpoint.RouteModeAuto, events.overrides[0].Mode)
	require.Zero(t, events.changes[0].ClaudeBindingCount)
	require.True(t, events.changes[0].ClaudeEnabled)
}
