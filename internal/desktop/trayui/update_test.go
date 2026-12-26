package trayui

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"

	"sinuo/config"
	"sinuo/internal/migration"
	"sinuo/internal/monitor"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/tracking"
	"sinuo/internal/updater"

	"github.com/stretchr/testify/require"
	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
)

// 联用真实的更新状态和托盘快照，只替换发布源及窗口初始化，不连接外网。
func TestTray_KnownReleaseSurvivesCheckingAndErrors(t *testing.T) {
	core, err := tracking.OpenCoreDatabase(tracking.DatabaseConfig{Type: "sqlite", DatabasePath: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, core.Close()) })
	require.NoError(t, core.InitSchema())
	st := store.NewSQLiteSettingsStore(core.DB())
	svc := service.NewSettingsService(st)
	require.NoError(t, svc.InitDefaults(t.Context()))
	require.NoError(t, svc.Set(t.Context(), service.CategoryAppUpdate, "auto_check", "false"))
	var closing, restarting atomic.Bool
	build := updater.Build{Version: "1.0.0", Commit: "unknown", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	var check func() (*wailsupdater.Release, error)
	manager := updater.Setup(t.Context(), updater.Host{
		Build: build, Config: &config.Config{}, Settings: svc, Store: st, Logger: slog.Default, Activity: &monitor.RequestActivity{},
		Closing: &closing, Restarting: &restarting, Init: func(wailsupdater.Config) error { return nil },
		Check: func(context.Context) (*wailsupdater.Release, error) { return check() },
	})
	t.Cleanup(manager.Stop)
	api := updater.New(build, func() *updater.Manager { return manager })
	controller := New(Host{
		Migration: func() migration.Status { return migration.Status{State: migration.StartupReady} },
		System:    func() (bool, string, int) { return false, "127.0.0.1", 0 },
		Update:    api.GetAppUpdateStatus, Restarting: restarting.Load,
	})
	for _, skip := range []bool{false, true} {
		check = func() (*wailsupdater.Release, error) { return &wailsupdater.Release{Version: "99.0.0"}, nil }
		_, err := api.CheckAppUpdate()
		require.NoError(t, err)
		want := "99.0.0"
		if skip {
			require.NoError(t, api.SkipAppUpdateVersion(want))
			want = ""
		}
		require.Equal(t, want, controller.snapshot().UpdateVersion)
		check = func() (*wailsupdater.Release, error) {
			require.Equal(t, "checking", api.GetAppUpdateStatus().State)
			require.Equal(t, want, controller.snapshot().UpdateVersion)
			return nil, errors.New("network is unreachable")
		}
		_, err = api.CheckAppUpdate()
		require.Error(t, err)
		require.Equal(t, want, controller.snapshot().UpdateVersion)
		check = func() (*wailsupdater.Release, error) { return nil, nil }
		_, err = api.CheckAppUpdate()
		require.NoError(t, err)
		require.Empty(t, controller.snapshot().UpdateVersion)
	}
}
