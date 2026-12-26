package trayui

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"sinuo/internal/api/account"
	"sinuo/internal/api/endpoint"
	"sinuo/internal/api/routing"
	"sinuo/internal/api/settings"
	appevents "sinuo/internal/events"
	"sinuo/internal/monitor"
	"sinuo/internal/proxy"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tray"
	"sinuo/internal/upstream"

	"github.com/stretchr/testify/require"
)

var monitorTestID atomic.Uint32

func testMonitorRequestID() string {
	return fmt.Sprintf("req-%08x", monitorTestID.Add(1))
}

// 未装配业务服务时也走真实的 API，确保托盘保留它们的错误和默认值。
func newTrayTestController() *Controller {
	guard := new(sync.RWMutex).RLocker()
	return New(Host{
		Accounts:   account.New(guard, func() upstream.Accounts { return upstream.Accounts{} }),
		Endpoints:  endpoint.New(guard, func() endpoint.Dependencies { return endpoint.Dependencies{} }),
		Settings:   settings.New(guard, func() settings.Dependencies { return settings.Dependencies{} }),
		Routing:    routing.New(func() routing.Dependencies { return routing.Dependencies{} }),
		Today:      func() (int64, int64, float64, error) { return 0, 0, 0, nil },
		Restarting: func() bool { return false },
	})
}

func TestTray_NilAndStoppedControllersIgnoreCallbacks(t *testing.T) {
	var absent *Controller
	absent.Setup(nil)
	absent.Refresh()
	absent.Notify(appevents.EventEndpointUpdate)
	absent.NotifyRunning(true)
	absent.Failover(proxy.FailoverEvent{})
	absent.AttachMetrics(monitor.NewMetrics())
	absent.Stop()
	require.True(t, absent.ShouldQuit())

	instance := newTrayTestController()
	require.Nil(t, instance.native)
	instance.quit.Choose(tray.QuitWait, 1)
	var stops sync.WaitGroup
	for range 4 {
		stops.Go(instance.Stop)
	}
	stops.Wait()
	// 事件在关闭后才到达时，不能重新订阅、排入菜单刷新或再次调用 Wails.Quit。
	instance.Setup(nil)
	instance.AttachMetrics(monitor.NewMetrics())
	instance.Notify(appevents.EventEndpointUpdate)
	instance.NotifyRunning(true)
	instance.Failover(proxy.FailoverEvent{})
	instance.handleActiveConnectionChange()
	require.True(t, instance.ShouldQuit())
	require.Nil(t, instance.metrics.Load())
	require.Empty(t, instance.refresh)
	require.Empty(t, instance.failovers)
	require.False(t, instance.autoQuit.Load())
}

func TestTray_RestartDoesNotStartAnotherDrain(t *testing.T) {
	instance := newTrayTestController()
	t.Cleanup(instance.Stop)
	instance.host.Restarting = func() bool { return true }
	metrics := monitor.NewMetrics()
	instance.AttachMetrics(metrics)
	activity := metrics.RequestActivity()
	lease, ok := activity.TryStart()
	require.True(t, ok)
	defer lease.End()
	require.True(t, instance.ShouldQuit())
	require.True(t, activity.AcceptAuxiliary())

	// 更新排空和托盘等待同时生效时，取消托盘退出不应恢复接收。
	activity.BeginDrain("update-restart")
	require.False(t, instance.chooseQuit(tray.QuitWait))
	require.False(t, instance.chooseQuit(tray.QuitCancel))
	require.False(t, activity.AcceptAuxiliary())
	activity.CancelDrain("update-restart")
	require.True(t, activity.AcceptAuxiliary())
}

func TestTray_DeliverPendingNavigationOnce(t *testing.T) {
	var targets []string
	instance := New(Host{Emit: func(name string, value any) {
		require.Equal(t, "desktop:navigate", name)
		targets = append(targets, value.(string))
	}})
	instance.pendingNavigation = "requests"
	instance.deliverNavigation()
	require.Empty(t, targets)
	instance.pendingNavigation = "settings"
	instance.navigationBecameReady()
	instance.navigationBecameReady()
	require.Equal(t, []string{"settings"}, targets)
	instance.Stop()
	instance.pendingNavigation = "requests"
	instance.navigationBecameReady()
	require.Equal(t, []string{"settings"}, targets)
}

func newTrayModelRoutingApp(t *testing.T, codexAvailable bool) *Controller {
	t.Helper()
	return newTrayRoutingController(t, codexAvailable, nil)
}

type codexSearchAccountsStore struct {
	store.AccountPoolStore
	accounts []*store.UpstreamAccountRecord
}

func (s codexSearchAccountsStore) ListAccounts(context.Context, bool) ([]*store.UpstreamAccountRecord, error) {
	return s.accounts, nil
}

func newCodexSearchRoutingApp(t *testing.T) *Controller {
	t.Helper()
	accounts := []*store.UpstreamAccountRecord{{ID: 1, AccountName: "test-oauth", ProviderType: "chatgpt_refresh_token", Enabled: true, CredentialRaw: "test-credential"}}
	pool := service.NewAccountPoolService(codexSearchAccountsStore{accounts: accounts}, nil)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return newTrayRoutingController(t, true, pool)
}

func newTrayRoutingController(t *testing.T, codexAvailable bool, pool *service.AccountPoolService) *Controller {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	modelStore := store.NewSQLiteModelRoutingStore(db)
	d := routing.Dependencies{
		Claude:      service.NewModelRoutingService(modelStore),
		Coordinator: new(upstream.Coordinator),
	}
	on := true
	_, err = d.Claude.UpdateSettings(t.Context(), store.ModelRoutingSettingsPatch{ClaudeEnabled: &on, CodexEnabled: &on})
	require.NoError(t, err)
	if codexAvailable {
		if pool == nil {
			d.Codex = service.NewCodexModelRoutingService(modelStore, nil)
		} else {
			d.Codex = service.NewCodexModelRoutingService(modelStore, pool.ListAccounts)
		}
	}
	d.Coordinator.Bind(d.Claude, d.Codex)
	if d.Codex != nil {
		require.NoError(t, d.Codex.Initialize(t.Context()))
	}
	app := newTrayTestController()
	app.host.Routing = routing.New(func() routing.Dependencies { return d })
	app.host.Accounts = account.New(new(sync.RWMutex).RLocker(), func() upstream.Accounts {
		return upstream.Accounts{Coordinator: d.Coordinator, Service: pool, Routing: d.Codex}
	})
	return app
}
