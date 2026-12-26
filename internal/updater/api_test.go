package updater

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"sinuo/config"
	"sinuo/internal/api/settings"
	"sinuo/internal/monitor"
	"sinuo/internal/service"
	"sinuo/internal/store"

	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
	_ "modernc.org/sqlite"
)

const testVersion = "1.2.3"

func testBuild() Build {
	return Build{
		Version: testVersion, Commit: "unknown", BuildTime: "test",
		PublicKey: base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize)),
	}
}

type updateTestApp struct {
	API
	host     Host
	settings settings.API
	metrics  *monitor.Metrics
}

func newUpdateTestApp(t *testing.T) *updateTestApp {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile(filepath.Join("..", "tracking", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	st := store.NewSQLiteSettingsStore(db)
	svc := service.NewSettingsService(st)
	if err := svc.InitDefaults(context.Background()); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := monitor.NewMetrics()
	host := Host{
		Build: testBuild(), Config: &config.Config{}, Settings: svc, Store: st,
		Logger: func() *slog.Logger { return logger }, Activity: metrics.RequestActivity(),
		Closing: &atomic.Bool{}, Restarting: &atomic.Bool{},
	}
	api := settings.New(new(sync.RWMutex).RLocker(), func() settings.Dependencies {
		return settings.Dependencies{Service: svc}
	})
	return &updateTestApp{host: host, settings: api, metrics: metrics}
}

func updateTestManager(t *testing.T) (*updateTestApp, *Manager) {
	t.Helper()
	app := newUpdateTestApp(t)
	manager := newManager(context.Background(), app.host, true)
	app.API = New(app.host.Build, func() *Manager { return manager })
	t.Cleanup(manager.Stop)
	return app, manager
}

func startUpdateRequest(t *testing.T, activity *monitor.RequestActivity) *monitor.RequestLease {
	t.Helper()
	lease, ok := activity.TryStart()
	if !ok {
		t.Fatal("请求应能正常进入")
	}
	return lease
}

func TestAppUpdate_BeforeSetup(t *testing.T) {
	build := testBuild()
	api := New(build, func() *Manager { return nil })
	want := AppUpdateStatus{CurrentVersion: build.Version, Commit: build.Commit, BuildTime: build.BuildTime, LocalBuild: true, State: "idle"}
	if got := api.GetAppUpdateStatus(); got != want {
		t.Fatalf("初始化前状态为 %+v", got)
	}
	status, checkErr := api.CheckAppUpdate()
	result, restartErr := api.RestartToUpdate("now")
	if status != want || result != (RestartToUpdateResult{}) {
		t.Fatalf("初始化前检查或重启返回值不符，状态 %+v，重启结果 %+v", status, result)
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{checkErr, "软件更新检查暂不可用"},
		{api.SkipAppUpdateVersion("2.0"), "软件更新检查暂不可用"},
		{api.DownloadAppUpdate(), "一键更新暂不可用"},
		{api.CancelAppUpdateDownload(), "没有正在下载的更新"},
		{restartErr, "没有已就绪的更新"},
		{api.CancelAppUpdateRestart(), "没有等待中的更新重启"},
	} {
		if tc.err == nil || tc.err.Error() != tc.want {
			t.Errorf("初始化前应返回 %q，实际为 %v", tc.want, tc.err)
		}
	}
}

func TestAppUpdate_SetupConsumesPendingBeforeTransportFailure(t *testing.T) {
	app, previous := updateTestManager(t)
	if err := previous.writePending(testVersion, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	previous.Stop()
	app.host.Config.Proxy.Enabled = true
	app.host.Config.Proxy.Type = "invalid"
	var notified bool
	var emitted AppUpdateStatus
	app.host.Notify = func(level, title, message string) {
		if notified || level != "success" || title != "已更新到 "+testVersion {
			t.Fatalf("回执通知异常 %s %s", level, title)
		}
		notified = true
	}
	app.host.Emit = func(event string, payload any) {
		if !notified || event != EventAppUpdateStatus {
			t.Fatalf("收到事件 %s，回执已通知 %v", event, notified)
		}
		emitted = payload.(AppUpdateStatus)
	}
	manager := Setup(context.Background(), app.host)
	t.Cleanup(manager.Stop)
	api := New(app.host.Build, func() *Manager { return manager })
	status, err := api.CheckAppUpdate()
	if err == nil || status.State != "error" || status.Error != "无法连接 GitHub，请检查网络或代理设置" ||
		err.Error() != status.Error || status != emitted || api.GetAppUpdateStatus() != status {
		t.Fatalf("网络初始化失败后的状态 %+v，事件 %+v，错误 %v", status, emitted, err)
	}
	for _, key := range []string{appUpdatePendingVersionKey, appUpdatePendingFromKey} {
		if got, err := manager.readSetting(key); err != nil || got != "" {
			t.Fatalf("回执 %s 未清空，实际为 %q，错误 %v", key, got, err)
		}
	}
}

func TestAppUpdate_SetupUsesHostBuildAndReleaseSource(t *testing.T) {
	app := newUpdateTestApp(t)
	if err := app.settings.UpdateSetting(settings.UpdateSettingInput{Category: service.CategoryAppUpdate, Key: "auto_check", Value: "false"}); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/repos/xiaozhaodong/sinuo/releases/latest" {
			t.Errorf("检查路径不符 %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	app.host.Build.APIBase = server.URL
	app.host.Build.Commit = "test-commit"
	checker := wailsupdater.New(appUpdateTestHost{t})
	app.host.Init = func(cfg wailsupdater.Config) error {
		if cfg.CurrentVersion != testVersion || cfg.Window != wailsupdater.WindowNone ||
			base64.StdEncoding.EncodeToString(cfg.PublicKey) != app.host.Build.PublicKey {
			t.Fatal("运行时收到的构建信息或窗口模式不符")
		}
		return checker.Init(cfg)
	}
	app.host.Check = checker.Check
	manager := Setup(context.Background(), app.host)
	t.Cleanup(manager.Stop)
	api := New(app.host.Build, func() *Manager { return manager })
	status, err := api.CheckAppUpdate()
	if err != nil || status.AutoCheck || status.LocalBuild || status.Commit != app.host.Build.Commit ||
		status.State != "up_to_date" || requests.Load() != 1 {
		t.Fatalf("检查状态 %+v，请求数 %d，错误 %v", status, requests.Load(), err)
	}
}
