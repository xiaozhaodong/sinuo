package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/internal/migration"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
	"sinuo/internal/updater"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// 桌面包的全部测试均隔离用户目录，防止默认配置路径污染正在运行的 Runtime。
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "desktop-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_DATA_HOME"} {
		if err := os.Setenv(key, dir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func newTestRuntime() *Runtime {
	return New(Options{Build: updater.Build{Version: "test"}})
}

func TestShutdown_ClosesAllUsageDatabasePools(t *testing.T) {
	for _, hotPool := range []bool{false, true} {
		t.Run(fmt.Sprintf("hotPool=%v", hotPool), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.db")
			core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: path})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = core.Close() })
			tracker, err := tracking.NewUsageTracker(&tracking.Config{
				Enabled: true, DatabasePath: path, HotPool: &tracking.HotPoolSettings{Enabled: hotPool},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tracker.Close() })
			coreDB, usageDB := core.DB(), tracker.GetDB()
			if coreDB == usageDB || usageDB != tracker.GetReadDB() || usageDB != tracker.GetWriteDB() {
				t.Fatal("应有两个独立连接池；tracker 的读、写引用共用一个池")
			}
			if _, err := coreDB.Exec("CREATE TABLE shutdown_marker(v TEXT); INSERT INTO shutdown_marker VALUES ('kept')"); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(path + suffix); err != nil {
					t.Fatalf("关闭前侧车必须存在 %s: %v", suffix, err)
				}
			}
			app := newTestRuntime()
			app.coreDatabase, app.usageTracker = core, tracker
			app.shutdown(context.Background())
			if coreDB.Ping() == nil || usageDB.Ping() == nil || coreDB.Stats().OpenConnections != 0 || usageDB.Stats().OpenConnections != 0 {
				t.Fatal("shutdown 必须关闭两个连接池的全部连接")
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
					t.Fatalf("shutdown 后侧车必须消失 %s: %v", suffix, err)
				}
			}
		})
	}
}

// 用同一个临时目录完成首次启动、后置 schema 失败、修复后重试、配置重载和退出。
// 所有入口只使用回环地址，不访问实际账号、客户端目录或远程更新。
func TestRuntime_RetryReloadAndShutdown(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_DATA_HOME"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"CODEX_HOME", "CODEX_SQLITE_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, t.TempDir())
	}
	original := slog.Default()
	t.Cleanup(func() { slog.SetDefault(original) })
	yaml := func(zone string) []byte {
		return []byte("timezone: " + zone + "\nserver:\n  host: 127.0.0.1\nendpoints_storage:\n  type: sqlite\nusage_tracking:\n  enabled: false\nlogging:\n  level: info\n  file_enabled: false\n")
	}
	options := Options{DefaultConfig: yaml("UTC"), Build: updater.Build{Version: "test"}}
	setup := New(options)
	require.NoError(t, setup.prepareCoreDatabaseAndMigration(t.Context()))
	t.Cleanup(func() { _ = setup.coreDatabase.Close() })
	require.True(t, strings.HasPrefix(setup.configPath, home+string(filepath.Separator)))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	db := setup.coreDB()
	settings := service.NewSettingsService(store.NewSQLiteSettingsStore(db))
	require.NoError(t, settings.InitDefaults(t.Context()))
	require.NoError(t, settings.Set(t.Context(), service.CategoryServer, "preferred_port", strconv.Itoa(port)))
	_, err = db.Exec("DROP INDEX idx_usage_summary_kind; CREATE TABLE idx_usage_summary_kind (marker INTEGER)")
	require.NoError(t, err)
	require.NoError(t, setup.coreDatabase.Close())

	a := New(options)
	events := &logStreamRecorder{app: a}
	a.frontendEvents = events
	require.NoError(t, a.ServiceStartup(t.Context(), application.ServiceOptions{}))
	t.Cleanup(func() { require.NoError(t, a.ServiceShutdown()) })
	require.NoError(t, a.ServiceStartup(t.Context(), application.ServiceOptions{}))
	// 初次启动持有运行时写锁，状态轮询仍可读取路径与迁移阶段。
	require.Eventually(t, func() bool {
		_ = a.GetSystemStatus()
		_ = a.GetMigrationStatus()
		select {
		case <-a.startupDone:
			return true
		default:
			return false
		}
	}, 5*time.Second, time.Millisecond)
	status := a.GetMigrationStatus()
	require.Equal(t, migration.StartupMigrationFailed, status.State)
	require.True(t, status.RetryAllowed)
	require.Contains(t, status.Error, "idx_usage_summary_kind")
	require.Nil(t, a.proxyServer)
	require.Nil(t, a.settingsService)
	require.Nil(t, a.appUpdate)
	require.Nil(t, a.logHandler.Load())
	db = a.coreDB()
	_, err = db.Exec("DROP TABLE idx_usage_summary_kind")
	require.NoError(t, err)
	status, err = a.RetryStartupMigration()
	require.NoError(t, err)
	require.Equal(t, migration.StartupReady, status.State)
	require.NotNil(t, a.proxyServer)
	require.Nil(t, a.usageTracker)
	require.NoError(t, db.Ping())
	actual := a.GetSystemStatus()
	require.True(t, actual.ProxyRunning)
	server := a.proxyServer
	_, err = a.RetryStartupMigration()
	require.NoError(t, err)
	require.Same(t, server, a.proxyServer)
	require.NotNil(t, a.configWatcher)
	a.StartLogStream()
	for i, zone := range []string{"Asia/Shanghai", "UTC"} {
		a.logger.Load().Info(fmt.Sprintf("before-reload-%d", i))
		require.NoError(t, os.WriteFile(setup.configPath, yaml(zone), 0600))
		require.Eventually(t, func() bool { return a.GetConfig().Timezone == zone }, 5*time.Second, 10*time.Millisecond)
		require.True(t, a.GetLogStreamStatus())
		current := a.GetSystemStatus()
		assert.Equal(t, actual.ProxyPort, current.ProxyPort)
		assert.True(t, current.ProxyRunning)
		assert.Equal(t, zone, a.timezonePolicy.Name())
	}
	a.logger.Load().Info("after-reload")
	a.StopLogStream()
	var received []string
	for _, msg := range events.snapshot() {
		if strings.HasPrefix(msg, "before-reload-") || msg == "after-reload" {
			received = append(received, msg)
		}
	}
	require.Equal(t, []string{"before-reload-0", "before-reload-1", "after-reload"}, received)

	require.NoError(t, a.ServiceShutdown())
	require.Error(t, db.Ping())
	require.Nil(t, a.logHandler.Load())
	require.False(t, a.IsProxyRunning())
	status, err = a.RetryStartupMigration()
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, migration.StartupReady, status.State)
	require.False(t, a.IsProxyRunning())
}

func TestRuntime_ShutdownWaitsForBackgroundChecks(t *testing.T) {
	a := newTestRuntime()
	db, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: ":memory:"})
	require.NoError(t, err)
	a.coreDatabase = db
	t.Cleanup(func() { _ = db.Close() })
	started := make(chan struct{})
	blocked := make(chan struct{})
	release := sync.OnceFunc(func() { close(blocked) })
	defer release()
	checked := make(chan error, 1)
	a.startupAccountCheckRunner = func() {
		close(started)
		<-blocked
		a.mu.RLock()
		defer a.mu.RUnlock()
		checked <- db.Ping(context.Background())
	}
	a.scheduleStartupConnectivityChecks()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("后台检查没有启动")
	}
	done := make(chan error, 1)
	go func() { done <- a.ServiceShutdown() }()
	require.Eventually(t, a.closing.Load, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("后台写回结束前关闭了核心数据库")
	case <-time.After(25 * time.Millisecond):
	}
	release()
	select {
	case err := <-checked:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("关停等待时不应占用应用写锁")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("检查完成后关停未返回")
	}
	require.Nil(t, db.DB())
}
