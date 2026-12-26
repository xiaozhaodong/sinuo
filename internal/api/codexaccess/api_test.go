package codexaccess

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sinuo/config"
	"sinuo/internal/api/settings"
	"sinuo/internal/api/usage"
	"sinuo/internal/clientaccess"
	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
	"sinuo/internal/store"
	timezonepolicy "sinuo/internal/timezone"
	"sinuo/internal/tracking"
	"sinuo/internal/utils"
)

// 接入测试共享同一套 SQLite 设置存储和监听控制器，宿主锁独立于监听锁。
type accessTestApp struct {
	*API
	mu               sync.RWMutex
	logger           *slog.Logger
	config           *config.Config
	portManager      *utils.PortManager
	proxyServer      *http.Server
	accountPoolStore store.AccountPoolStore
	core             *tracking.CoreDatabase
	tracker          *tracking.UsageTracker
	settingsStore    store.SettingsStore
	settingsService  *service.SettingsService
	settingsAPI      settings.API
}

func newSubscriptionProxyTestApp(t *testing.T) *accessTestApp {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CODEX_SQLITE_HOME", t.TempDir())
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{DatabasePath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	require.NoError(t, core.InitSchema())
	app := &accessTestApp{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		core:   core, settingsStore: store.NewSQLiteSettingsStore(core.DB()),
	}
	app.settingsService = service.NewSettingsService(app.settingsStore)
	require.NoError(t, app.settingsService.InitDefaults(t.Context()))
	app.settingsAPI = settings.New(app.mu.RLocker(), func() settings.Dependencies {
		return settings.Dependencies{Config: app.config, PortManager: app.portManager, Service: app.settingsService, Logger: app.logger}
	})
	app.API = New(Host{
		Snapshot: func() State {
			app.mu.RLock()
			defer app.mu.RUnlock()
			state := State{Listening: app.proxyServer != nil, AccountStore: app.accountPoolStore, HasCore: app.core != nil}
			if app.config != nil {
				state.Auth = app.config.Auth
				state.PoolEnabled = app.config.AccountPool.Enabled
			}
			return state
		},
		Context:  func() context.Context { return nil },
		Closing:  func() bool { return false },
		Emit:     func(string, any) {},
		MainPort: func() int { return app.settingsAPI.GetPortInfo().ActualPort },
		Logger:   func() *slog.Logger { return app.logger },
		Usage: usage.New(app.mu.RLocker(), func() usage.Dependencies {
			return usage.Dependencies{
				CoreDB: app.core.DB(), Tracker: app.tracker,
				Policy: func() (*timezonepolicy.Policy, error) { return app.tracker.TimezonePolicy().Snapshot(), nil },
			}
		}),
	})
	app.subscriptionProxySettingsService = service.NewCodexSubscriptionProxySettingsService(app.settingsStore)
	return app
}

func TestCodexClientAccess_HistoryProgressBypassesListenerQueue(t *testing.T) {
	app := newSubscriptionProxyTestApp(t)
	app.CloseAccess()
	require.Nil(t, app.accessManagerInstance, "未装配监听时关闭不能创建接入管理器")
	manager := app.accessManager()
	t.Cleanup(manager.Close)
	app.historyManager().ConfigProgress("write", 1, 3)
	expected := &codexhistory.StageProgress{Phase: "write", Done: 1, Total: 3}
	manual, err := app.CodexHistory(t.Context(), CodexHistoryAction{Action: "progress"})
	require.NoError(t, err)
	require.Equal(t, expected, manual.Progress)
	// 接入操作持有队列时，轮询进度仍应即时读到同一历史管理器。
	result := make(chan *codexhistory.StageProgress, 1)
	err = manager.EditListener(func() error {
		go func() {
			linked, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "progress"})
			if err != nil {
				t.Errorf("读取接入进度失败: %v", err)
			}
			result <- linked.Progress
		}()
		select {
		case progress := <-result:
			require.Equal(t, expected, progress)
		case <-time.After(2 * time.Second):
			t.Fatal("读取进度被监听修改队列阻塞")
		}
		return nil
	})
	require.NoError(t, err)
}

func TestCodexClientAccess_StatusUsesCurrentRoute(t *testing.T) {
	app, port := setupRealSubscriptionProxyTestApp(t, "http://127.0.0.1:1/backend-api/codex")
	t.Cleanup(app.CloseAccess)
	tracker, err := tracking.NewUsageTracker(&tracking.Config{
		Enabled: true, DatabasePath: ":memory:", BufferSize: 16, BatchSize: 4, FlushInterval: 50 * time.Millisecond,
		MaxRetry: 3, CleanupInterval: 24 * time.Hour, RetentionDays: 30, HotPool: &tracking.HotPoolSettings{Enabled: true},
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })
	app.tracker = tracker
	do := func(in clientaccess.Input) clientaccess.Result {
		t.Helper()
		result, err := app.CodexClientAccess(t.Context(), in)
		require.NoError(t, err)
		return result
	}
	settings := clientaccess.Settings(subscriptionProxyInput(true, port))
	preview := do(clientaccess.Input{Action: "preview", Operation: "attach-subscription", Standard: true, Settings: &settings})
	require.Equal(t, "preview", preview.State)
	done := do(clientaccess.Input{Action: "execute", Token: preview.Token})
	require.Equal(t, "complete", done.State)
	state := do(clientaccess.Input{Action: "status"})
	require.False(t, state.Since.IsZero())
	seed := func(id, kind, origin string, when time.Time) {
		t.Helper()
		flow, err := tracking.MarshalRequestFlowBounded(&tracking.RequestFlow{Transport: tracking.FlowTransportHTTP, Origin: origin})
		require.NoError(t, err)
		_, err = tracker.GetWriteDB().Exec(`INSERT INTO request_logs
			(request_id, start_time, status, method, path, request_family, request_source, request_kind,
			 upstream_type, upstream_name, output_tokens, request_flow_json)
			VALUES (?, ?, 'completed', 'POST', '/v1/responses', 'codex', ?, ?, 'subscription', 'local', 10, ?)`,
			id, timezonepolicy.FormatStorage(when), tracking.RequestSourceCodexSubscriptionProxy, kind, flow)
		require.NoError(t, err)
	}
	seed("before", tracking.RequestKindGeneration, tracking.FlowOriginClientRequest, state.Since.Add(-time.Minute))
	seed("compaction", tracking.RequestKindCompaction, tracking.FlowOriginClientRequest, time.Now())
	seed("successor", tracking.RequestKindGeneration, tracking.FlowOriginServerSuccessor, time.Now())
	require.Empty(t, do(clientaccess.Input{Action: "status"}).GenerationRequestID)
	seed("client", tracking.RequestKindGeneration, tracking.FlowOriginClientRequest, time.Now())
	require.Equal(t, "client", do(clientaccess.Input{Action: "status"}).GenerationRequestID)
}
