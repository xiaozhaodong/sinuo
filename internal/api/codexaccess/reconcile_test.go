package codexaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sinuo/internal/clientaccess"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

func TestSubscriptionProxyStatusWarnsOnlyOnReconciliation(t *testing.T) {
	app, port := setupRealSubscriptionProxyTestApp(t, "http://upstream.invalid/backend-api/codex")
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	settings := app.subscriptionProxySettingsService
	input := service.CodexSubscriptionProxyConfigInput(subscriptionProxyInput(true, port))
	initial, err := settings.Save(t.Context(), input, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initial.Config); err != nil {
		t.Fatal(err)
	}
	readStatus := func() {
		t.Helper()
		if _, err := app.GetCodexSubscriptionProxyStatus(); err != nil {
			t.Fatal(err)
		}
	}
	readStatus()
	if logs.Len() != 0 {
		t.Fatal("consistent status read must not log reconciliation")
	}

	revision := initial.Config.Revision
	for _, action := range []string{"重新应用", "停止"} {
		input.Mode = service.CodexSubscriptionProxyModePool
		input.Enabled = action == "重新应用"
		_, err := settings.Save(t.Context(), input, revision)
		if err != nil {
			t.Fatal(err)
		}
		readStatus()
		readStatus()
		if strings.Count(logs.String(), "\n") != 1 {
			t.Fatalf("expected one reconciliation warning for %s", action)
		}
		if strings.Contains(logs.String(), initial.AccessSecret) || strings.Contains(logs.String(), *initial.Config.LocalAccessHash) {
			t.Fatal("reconciliation warning disclosed a key or hash")
		}
		var entry map[string]any
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal("invalid reconciliation log JSON")
		}
		want := map[string]any{
			"level": "WARN", "msg": "Codex 订阅入口运行态对账", "action": action,
			"runtime_revision": float64(revision), "runtime_listen": initial.Config.ListenAddr(),
			"config_revision": float64(revision + 1), "config_enabled": input.Enabled,
			"config_listen": initial.Config.ListenAddr(), "error": nil,
		}
		for key, value := range want {
			if got, ok := entry[key]; !ok || got != value {
				t.Errorf("missing or incorrect reconciliation log field %q for %s", key, action)
			}
		}
		revision++
		logs.Reset()
	}
}

func TestSubscriptionProxyStatusReconcilesWhileAppMutexHeld(t *testing.T) {
	app, port := setupRealSubscriptionProxyTestApp(t, "http://upstream.invalid/backend-api/codex")
	var logs bytes.Buffer
	app.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	settings := app.subscriptionProxySettingsService
	input := service.CodexSubscriptionProxyConfigInput(subscriptionProxyInput(true, port))
	initial, err := settings.Save(t.Context(), input, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.applyCodexSubscriptionProxySnapshot(t.Context(), initial.Config); err != nil {
		t.Fatal(err)
	}
	input.Mode = service.CodexSubscriptionProxyModePool
	updated, err := settings.Save(t.Context(), input, initial.Config.Revision)
	if err != nil {
		t.Fatal(err)
	}

	type statusResult struct {
		status CodexSubscriptionProxyStatusInfo
		err    error
	}
	done := make(chan statusResult, 1)
	app.mu.Lock()
	defer app.mu.Unlock()
	go func() {
		status, err := app.GetCodexSubscriptionProxyStatus()
		done <- statusResult{status: status, err: err}
	}()
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.status.Mode != updated.Config.Mode || result.status.Revision != updated.Config.Revision {
			t.Fatal("status read did not reconcile to the persisted mode and revision")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("status reconciliation blocked for 2 seconds while app.mu was held")
	}

	var warning struct{ Level, Msg, Action string }
	if err := json.Unmarshal(logs.Bytes(), &warning); err != nil {
		t.Fatalf("could not read reconciliation warning: %v", err)
	}
	if warning.Level != "WARN" || warning.Msg != "Codex 订阅入口运行态对账" || warning.Action != "重新应用" {
		t.Fatal("expected a warning for reapplying the persisted configuration")
	}
}

// pausedSubscriptionSettingRead 在 SQLite 返回快照后、状态查询处理快照前暂停一次。
type pausedSubscriptionSettingRead struct {
	store.SettingsStore
	first  atomic.Bool
	read   chan bool
	resume chan struct{}
}

func (s *pausedSubscriptionSettingRead) Get(ctx context.Context, category, key string) (*store.SettingRecord, error) {
	row, err := s.SettingsStore.Get(ctx, category, key)
	if category == service.CategoryCodexSubscriptionProxy && key == service.CodexSubscriptionProxyConfigKey && s.first.CompareAndSwap(false, true) {
		s.read <- row != nil
		select {
		case <-s.resume:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return row, err
}

func TestCodexSubscriptionProxyLateStatusPreservesNewListener(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"response","status":"completed","output":[]}`)
	}))
	t.Cleanup(upstream.Close)
	for _, hasOldKey := range []bool{true, false} {
		name := "stale-uninitialized"
		if hasOldKey {
			name = "stale-key"
		}
		t.Run(name, func(t *testing.T) {
			app, port := setupRealSubscriptionProxyTestApp(t, upstream.URL+"/backend-api/codex")
			start := func() string {
				t.Helper()
				settings := clientaccess.Settings(subscriptionProxyInput(true, port))
				res, err := app.CodexClientAccess(t.Context(), clientaccess.Input{Action: "startManualEntry", Settings: &settings})
				if err != nil || res.AccessURL == "" {
					t.Fatalf("startManualEntry: %v", err)
				}
				return res.AccessURL
			}
			var oldURL string
			if hasOldKey {
				oldURL = start()
			}

			waiter := &pausedSubscriptionSettingRead{
				SettingsStore: app.settingsStore,
				read:          make(chan bool, 1),
				resume:        make(chan struct{}),
			}
			app.subscriptionProxyMu.Lock()
			app.subscriptionProxySettingsService = service.NewCodexSubscriptionProxySettingsService(waiter)
			app.subscriptionProxyMu.Unlock()
			_, runtime := app.subscriptionProxyDeps()
			type result struct {
				status CodexSubscriptionProxyStatusInfo
				err    error
			}
			statusResult := make(chan result, 1)
			go func() {
				st, err := app.GetCodexSubscriptionProxyStatus()
				statusResult <- result{st, err}
			}()
			released := false
			defer func() {
				if !released {
					close(waiter.resume)
					<-statusResult
				}
			}()
			select {
			case initialized := <-waiter.read:
				if initialized != hasOldKey {
					t.Fatalf("unexpected starting initialized=%v", initialized)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("status query didn't reach its read")
			}

			var newURL string
			if hasOldKey {
				rotated, err := app.RotateCodexSubscriptionProxyAccess(1)
				if err != nil || rotated.AccessURL == "" || rotated.RuntimeError != "" {
					t.Fatalf("rotate failed: err=%v runtime=%q", err, rotated.RuntimeError)
				}
				newURL = rotated.AccessURL
			} else {
				newURL = start()
			}

			checkHTTP := func(label, url string, want int) {
				t.Helper()
				req, err := http.NewRequest(http.MethodPost, url+"/responses", strings.NewReader(`{"model":"gpt-5","input":"check"}`))
				if err != nil {
					t.Fatal("bad test request")
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer dummy-sub-token")
				resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
				if err != nil {
					t.Errorf("%s: HTTP failed (%T)", label, err)
					return
				}
				defer resp.Body.Close()
				if resp.StatusCode != want {
					t.Errorf("%s: HTTP %d, want %d", label, resp.StatusCode, want)
				}
			}
			checkHTTP("new key, before late status", newURL, http.StatusOK)
			if hasOldKey {
				checkHTTP("old key, before late status", oldURL, http.StatusForbidden)
			}
			wantRev := runtime.Status().Revision
			close(waiter.resume)
			released = true
			got := <-statusResult
			if got.err != nil {
				t.Fatal(got.err)
			}

			cfg, err := app.GetCodexSubscriptionProxyConfig()
			live := runtime.Status()
			if err != nil || cfg.Revision != wantRev || !cfg.Initialized || !cfg.Enabled {
				t.Fatalf("control: database did not keep the new configuration: rev=%d err=%v", cfg.Revision, err)
			}
			if live.State != "running" || live.Revision != wantRev {
				t.Errorf("late status changed listener: database rev=%d runtime state=%s rev=%d query state=%s", cfg.Revision, live.State, live.Revision, got.status.State)
			}
			checkHTTP("new key, after late status", newURL, http.StatusOK)
			if hasOldKey {
				checkHTTP("old key, after late status", oldURL, http.StatusForbidden)
			}
		})
	}
}
