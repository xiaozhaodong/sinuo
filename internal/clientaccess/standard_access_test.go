package clientaccess

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
)

func TestStandardAccessMissingCodexDirCreatesAndDetaches(t *testing.T) {
	parent := t.TempDir()
	home := filepath.Join(parent, ".codex") // 目录本身尚不存在
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil {
		t.Fatalf("status failed on missing dir: %v", err)
	}
	if st.ConfigExists {
		t.Fatalf("expected ConfigExists=false on empty dir")
	}

	preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-subscription", Standard: true})
	if err != nil {
		t.Fatalf("preview failed on missing dir: %v", err)
	}
	if len(preview.Issues) != 0 || preview.ConfigExists {
		t.Fatalf("unexpected preview issues=%v configExists=%v", preview.Issues, preview.ConfigExists)
	}

	done, err := m.Do(t.Context(), Input{Action: "execute", Token: preview.Token})
	if err != nil {
		t.Fatalf("execute failed on missing dir: %v", err)
	}
	if done.State != "complete" || !done.Managed || done.AccessURL == "" {
		t.Fatalf("unexpected execute result: %+v", done)
	}
	raw, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil || !strings.Contains(string(raw), "openai_base_url") {
		t.Fatalf("config.toml not created as expected: err=%v raw=%q", err, string(raw))
	}

	detachPreview, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil || len(detachPreview.Issues) != 0 {
		t.Fatalf("detach preview failed: err=%v issues=%v", err, detachPreview.Issues)
	}
	detached, err := m.Do(t.Context(), Input{Action: "execute", Token: detachPreview.Token})
	if err != nil || detached.State != "complete" || detached.Managed {
		t.Fatalf("detach execute failed: err=%v res=%+v", err, detached)
	}
	afterDetach, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("read detached config.toml: %v", err)
	}
	if strings.TrimSpace(string(afterDetach)) != "" {
		t.Fatalf("expected detached config.toml to have openai_base_url removed, got %q", string(afterDetach))
	}
}

func TestStandardAccessBlocksCustomConflicts(t *testing.T) {
	cases := []struct {
		name      string
		toml      string
		operation string
		wantKey   string
	}{
		{
			name:      "第三方 model_provider",
			toml:      "model_provider = \"myrelay\"\n",
			operation: "attach-main",
			wantKey:   "model_provider",
		},
		{
			name:      "外部 openai_base_url",
			toml:      "openai_base_url = \"https://relay.example.com/v1\"\n",
			operation: "attach-subscription",
			wantKey:   "openai_base_url",
		},
		{
			name:      "非受管同名 sinuoo 表",
			toml:      "[model_providers.sinuoo]\nbase_url = \"https://other.example.com/v1\"\n",
			operation: "attach-main",
			wantKey:   "model_providers.sinuoo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.toml), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			ep := newStandardEndpoint(true, false)
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
			t.Cleanup(m.Close)

			st, err := m.Do(t.Context(), Input{Action: "status"})
			if err != nil {
				t.Fatalf("status failed: %v", err)
			}
			if !st.ConfigExists || len(st.StandardConflicts) == 0 {
				t.Fatalf("expected status to report ConfigExists & StandardConflicts, got exists=%v conflicts=%+v", st.ConfigExists, st.StandardConflicts)
			}

			preview, err := m.Do(t.Context(), Input{Action: "preview", Operation: tc.operation, Standard: true})
			if err != nil {
				t.Fatalf("preview failed: %v", err)
			}
			if len(preview.StandardConflicts) == 0 || len(preview.Issues) == 0 {
				t.Fatalf("expected standard conflict blocker, got conflicts=%+v issues=%v", preview.StandardConflicts, preview.Issues)
			}
			if preview.AutoRotatedSecret || preview.CanCorrectURL || preview.CanAdopt {
				t.Fatalf("standard conflict must not enable auto-rotate/adopt/correctURL: %+v", preview)
			}
			matched := false
			for _, c := range preview.StandardConflicts {
				if c.Key == tc.wantKey {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("expected conflict key %q in %+v", tc.wantKey, preview.StandardConflicts)
			}
		})
	}
}

func TestGroup4UnifiedStandardConflictOwnership(t *testing.T) {
	checkThreeEntrypoints := func(t *testing.T, home string, baseline *ConfigBaseline, shared []*ConfigBaseline, wantConflict bool, wantPathSuffix string) {
		t.Helper()
		ep := newStandardEndpoint(true, false)
		opts := ConfigOptions{Home: home, Profile: "work", Baseline: baseline, SharedBaselines: shared}
		if len(shared) > 0 {
			opts.SharedBaseline = shared[0]
		}
		epOpts, err := ep.Options(t.Context(), ep.l.Settings, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		opts.MainPort = epOpts.MainPort
		opts.VerifySubscriptionURL = epOpts.VerifySubscriptionURL

		exists, conflicts, err := InspectStandardConfig(opts)
		if err != nil || !exists {
			t.Fatalf("InspectStandardConfig failed: exists=%v err=%v", exists, err)
		}
		if (len(conflicts) > 0) != wantConflict {
			t.Fatalf("InspectStandardConfig wantConflict=%v got %+v", wantConflict, conflicts)
		}
		if wantConflict && wantPathSuffix != "" && !strings.HasSuffix(conflicts[0].Path, wantPathSuffix) {
			t.Fatalf("expected conflict path suffix %q, got %+v", wantPathSuffix, conflicts)
		}

		for _, op := range []string{"attach-subscription", "attach-main"} {
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
			m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
			if baseline != nil || len(shared) > 0 {
				s := state{Baselines: map[string]*ConfigBaseline{}}
				if baseline != nil {
					s.Baselines[baselineKey(home, baseline.Profile)] = baseline
				}
				for _, sb := range shared {
					sbCopy := sb.clone()
					if sbCopy.Home != "" {
						if realHome, err := filepath.EvalSymlinks(sbCopy.Home); err == nil {
							sbCopy.Home = realHome
						}
					}
					s.Baselines[baselineKey(sbCopy.Home, sbCopy.Profile)] = sbCopy
				}
				_ = m.save(&s)
			}
			prevHash := ep.l.AccessHash
			p, err := m.Do(t.Context(), Input{Action: "preview", Operation: op, Profile: "work", Standard: true})
			m.Close()
			if err != nil {
				t.Fatalf("preview %s failed: %v", op, err)
			}
			if (len(p.StandardConflicts) > 0) != wantConflict {
				t.Fatalf("preview %s wantConflict=%v got %+v (issues=%v)", op, wantConflict, p.StandardConflicts, p.Issues)
			}
			if wantConflict && (p.AutoRotatedSecret || ep.l.AccessHash != prevHash) {
				t.Fatalf("blocked preview must not rotate secret")
			}
		}
	}

	t.Run("独立 work.config.toml 继承顶层第三方 provider", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"thirdparty\"\n"), 0o600)
		_ = os.WriteFile(filepath.Join(home, "work.config.toml"), []byte("model = \"gpt-5\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("旧式 profiles.work 继承顶层第三方 provider", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"thirdparty\"\n[profiles.work]\nmodel = \"gpt-5\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("自建并选用 sinuoo 在三处一致拦截", func(t *testing.T) {
		home := t.TempDir()
		_ = os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"sinuoo\"\n[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"https://custom.invalid/v1\"\n"), 0o600)
		checkThreeEntrypoints(t, home, nil, nil, true, "config.toml")
	})

	t.Run("基线仅登记旧 sinuo 但另有自建 sinuoo 表", func(t *testing.T) {
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		mainPath := filepath.Join(realHome, "config.toml")
		_ = os.WriteFile(mainPath, []byte("[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"https://custom.invalid/v1\"\n"), 0o600)
		shared := &ConfigBaseline{
			Home:    realHome,
			Profile: "other",
			Files:   []ConfigBaselineFile{{LogicalPath: mainPath, Path: mainPath, ProviderRegistered: true, ProviderName: "sinuo"}},
		}
		checkThreeEntrypoints(t, realHome, nil, []*ConfigBaseline{shared}, true, "config.toml")
	})

	t.Run("其他 Profile 合法登记共享 sinuoo 表时允许标准接入", func(t *testing.T) {
		home := t.TempDir()
		realHome, _ := filepath.EvalSymlinks(home)
		mainPath := filepath.Join(realHome, "config.toml")
		_ = os.WriteFile(mainPath, []byte("[profiles.work]\nmodel = \"gpt-5\"\n[model_providers.sinuoo]\nbase_url = \"http://127.0.0.1:8010/v1\"\n"), 0o600)
		shared := &ConfigBaseline{
			Home:    realHome,
			Profile: "other",
			Files:   []ConfigBaselineFile{{LogicalPath: mainPath, Path: mainPath, ProviderRegistered: true, ProviderName: ManagedProvider}},
		}
		checkThreeEntrypoints(t, realHome, nil, []*ConfigBaseline{shared}, false, "")
	})
}

func TestGroup6HeadGrowthConfirmationBinding(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(t.TempDir(), "records")
	historyRoot := filepath.Join(t.TempDir(), "history")
	dbFile, sessions := newStandardHistoryFixture(t, home, "model_provider = \"openai\"\n", []struct{ id, provider string }{
		{id: "short-1", provider: "local"},
	})

	ep := newStandardEndpoint(true, false)
	ep.l.Settings.Enabled = true
	ep.l.State = "running"
	ep.l.ListenAddr = "127.0.0.1:28088"
	running := false
	h := codexhistory.NewWithProcessChecks(home, historyRoot,
		nil,
		func(context.Context, []codexhistory.Store) error {
			if running {
				return errors.New("Codex 正在运行")
			}
			return nil
		})
	m := NewManager(t.Context(), records, ep, h, nil)
	t.Cleanup(m.Close)

	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || p.History == nil || p.History.Logs.GrownFiles == 0 {
		t.Fatalf("expected grownFiles > 0 preview, got err=%v h=%+v", err, p.History)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token, ConfirmHeadGrowth: false}); err == nil {
		t.Fatal("expected execute without ConfirmHeadGrowth to be rejected")
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local"})

	running = true
	pDefer, err := m.Do(t.Context(), Input{Action: "preview", Operation: "disable"})
	if err != nil || !pDefer.CanDefer || pDefer.History == nil || pDefer.History.Logs.GrownFiles == 0 {
		t.Fatalf("expected deferable preview with grownFiles > 0, got err=%v p=%+v", err, pDefer)
	}
	if _, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer.Token, ConfirmHeadGrowth: false}); err == nil {
		t.Fatal("expected defer without ConfirmHeadGrowth to be rejected")
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local"})

	deferred, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer.Token, ConfirmHeadGrowth: true})
	if err != nil || deferred.State != "pending" {
		t.Fatalf("defer with ConfirmHeadGrowth failed: err=%v res=%+v", err, deferred)
	}

	// 新增第二个短历史文件，改变增长文件清单指纹后，continue 必须落回 review。
	running = false
	rollout2 := filepath.Join(sessions, "short-2.jsonl")
	_ = os.WriteFile(rollout2, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"short-2\",\"model_provider\":\"local\"}}\n"), 0o600)
	dbURL2 := url.URL{Scheme: "file", Path: filepath.ToSlash(dbFile)}
	db, _ := sql.Open("sqlite", dbURL2.String())
	_, _ = db.Exec(`INSERT INTO threads VALUES('short-2', 'local', '/proj', ?, 0)`, rollout2)
	_ = db.Close()

	reviewed, err := m.Do(t.Context(), Input{Action: "continue", Token: deferred.BatchID})
	if err != nil || reviewed.Pending == nil || reviewed.Pending.State != "review" {
		t.Fatalf("expected review state when growth scope changed while waiting, got err=%v res=%+v", err, reviewed)
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": "local", "short-2": "local"})

	if _, err := m.Do(t.Context(), Input{Action: "reverse", Token: deferred.BatchID}); err != nil {
		t.Fatal(err)
	}
	running = true
	pDefer2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "disable"})
	if err != nil {
		t.Fatal(err)
	}
	deferred2, err := m.Do(t.Context(), Input{Action: "defer", Token: pDefer2.Token, ConfirmHeadGrowth: true})
	if err != nil || deferred2.State != "pending" {
		t.Fatal(err)
	}
	running = false
	done, err := m.Do(t.Context(), Input{Action: "continue", Token: deferred2.BatchID})
	if err != nil || done.State != "complete" {
		t.Fatalf("expected continue with unchanged growth scope to succeed, got err=%v res=%+v", err, done)
	}
	assertThreadProviders(t, dbFile, map[string]string{"short-1": ManagedProvider, "short-2": ManagedProvider})

	homeEq := t.TempDir()
	_, _ = newStandardHistoryFixture(t, homeEq, "model_provider = \"openai\"\n", []struct{ id, provider string }{{id: "eq-1", provider: "openai"}})
	epEq := newStandardEndpoint(false, false)
	hEq := codexhistory.NewWithProcessChecks(homeEq, filepath.Join(t.TempDir(), "history-eq"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mEq := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-eq"), epEq, hEq, nil)
	t.Cleanup(mEq.Close)
	pEq, err := mEq.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || pEq.History.Logs.GrownFiles != 0 {
		t.Fatalf("expected equal-length grownFiles=0, got err=%v h=%+v", err, pEq.History)
	}
	doneEq, err := mEq.Do(t.Context(), Input{Action: "execute", Token: pEq.Token, ConfirmHeadGrowth: false})
	if err != nil || doneEq.State != "complete" {
		t.Fatalf("equal-length execute without ConfirmHeadGrowth should succeed, got err=%v res=%+v", err, doneEq)
	}
}

func TestRound2P1_4_CustomizedDetachedSinuooTableBlocked(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 先主端口接入（写入 [model_providers.sinuoo]），再 detach 保留该表并保留 ProviderRegistered 基线。
	p, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatal(err)
	}

	// 用户自行篡改该保留下来的 [model_providers.sinuoo] 表为第三方中转。
	cfgPath := filepath.Join(realHome, "config.toml")
	customized := "[model_providers.sinuoo]\nname = \"MyRelay\"\nbase_url = \"https://relay.example.com/v1\"\nenv_key = \"CUSTOM_KEY\"\n"
	if err := os.WriteFile(cfgPath, []byte(customized), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st.StandardConflicts) == 0 {
		t.Fatalf("status must report standard conflict after detached sinuoo customized, err=%v st=%+v", err, st)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must report standard conflict after detached sinuoo customized, err=%v prev=%+v", op, err, prev)
		}
	}
}

func TestRound2P2_1_ConfigHomeAndLegacyProfileResult(t *testing.T) {
	homeEmpty := t.TempDir()
	realEmpty, _ := filepath.EvalSymlinks(homeEmpty)
	epEmpty := newStandardEndpoint(false, false)
	hEmpty := codexhistory.NewWithProcessChecks(realEmpty, filepath.Join(t.TempDir(), "history-empty"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mEmpty := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-empty"), epEmpty, hEmpty, nil)
	t.Cleanup(mEmpty.Close)

	stEmpty, err := mEmpty.Do(t.Context(), Input{Action: "status"})
	if err != nil || stEmpty.ConfigHome != realEmpty || len(stEmpty.ConfigPaths) != 0 {
		t.Fatalf("expected ConfigHome=%q for empty custom CODEX_HOME, got err=%v st=%+v", realEmpty, err, stEmpty)
	}

	homeLegacy := t.TempDir()
	realLegacy, _ := filepath.EvalSymlinks(homeLegacy)
	_ = os.WriteFile(filepath.Join(realLegacy, "config.toml"), []byte("[profiles.work]\nmodel = \"gpt-5\"\n"), 0o600)
	hLegacy := codexhistory.NewWithProcessChecks(realLegacy, filepath.Join(t.TempDir(), "history-legacy"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	mLegacy := NewManager(t.Context(), filepath.Join(t.TempDir(), "records-legacy"), newStandardEndpoint(false, false), hLegacy, nil)
	t.Cleanup(mLegacy.Close)

	stLegacy, err := mLegacy.Do(t.Context(), Input{Action: "status", Profile: "work"})
	if err != nil || !stLegacy.ProfileLegacy || stLegacy.ConfigHome != realLegacy {
		t.Fatalf("expected ProfileLegacy=true for [profiles.work], got err=%v st=%+v", err, stLegacy)
	}
	prevLegacy, err := mLegacy.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Profile: "work", Standard: true})
	if err != nil || !prevLegacy.ProfileLegacy || prevLegacy.ConfigHome != realLegacy {
		t.Fatalf("expected preview ProfileLegacy=true and ConfigHome=%q, got err=%v prev=%+v", realLegacy, err, prevLegacy)
	}
}

func TestRound3P1_6_DetachedTokenAddedAndLegacyManagedTableBlocked(t *testing.T) {
	// (a) 无令牌主端口接入 -> detach -> 用户手动向 [model_providers.sinuoo] 添加 experimental_bearer_token -> 三处一致拦截且切订阅不删用户表。
	home1 := t.TempDir()
	real1, _ := filepath.EvalSymlinks(home1)
	ep1 := newStandardEndpoint(false, false)
	h1 := codexhistory.NewWithProcessChecks(real1, filepath.Join(t.TempDir(), "h1"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m1 := NewManager(t.Context(), filepath.Join(t.TempDir(), "r1"), ep1, h1, nil)
	t.Cleanup(m1.Close)

	p, _ := m1.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	_, _ = m1.Do(t.Context(), Input{Action: "execute", Token: p.Token})
	pd, _ := m1.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	_, _ = m1.Do(t.Context(), Input{Action: "execute", Token: pd.Token})

	cfg1 := filepath.Join(real1, "config.toml")
	origRaw, _ := os.ReadFile(cfg1)
	withToken := string(origRaw) + "experimental_bearer_token = \"user-added-token\"\n"
	_ = os.WriteFile(cfg1, []byte(withToken), 0o600)

	st1, err := m1.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st1.StandardConflicts) == 0 {
		t.Fatalf("status must block after user added experimental_bearer_token, err=%v st=%+v", err, st1)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m1.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must block after user added token, err=%v prev=%+v", op, err, prev)
		}
	}

	// (b) 登记旧名 sinuo 但用户改动该表、当前未选中它 -> 三处一致拦截且绝不删表。
	home2 := t.TempDir()
	real2, _ := filepath.EvalSymlinks(home2)
	cfg2 := filepath.Join(real2, "config.toml")
	_ = os.WriteFile(cfg2, []byte("[model_providers.sinuo]\nbase_url = \"https://user-legacy.example/v1\"\n"), 0o600)
	ep2 := newStandardEndpoint(false, false)
	h2 := codexhistory.NewWithProcessChecks(real2, filepath.Join(t.TempDir(), "h2"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m2 := NewManager(t.Context(), filepath.Join(t.TempDir(), "r2"), ep2, h2, nil)
	t.Cleanup(m2.Close)

	s2 := state{Baselines: map[string]*ConfigBaseline{
		baselineKey(real2, ""): {
			Home: real2,
			Files: []ConfigBaselineFile{{
				LogicalPath:        cfg2,
				Path:               cfg2,
				ProviderRegistered: true,
				ProviderName:       "sinuo",
			}},
		},
	}}
	_ = m2.save(&s2)
	st2, err := m2.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st2.StandardConflicts) == 0 {
		t.Fatalf("status must block customized legacy sinuo table, err=%v st=%+v", err, st2)
	}
	for _, op := range []string{"attach-subscription", "attach-main"} {
		prev, err := m2.Do(t.Context(), Input{Action: "preview", Operation: op, Standard: true})
		if err != nil || len(prev.StandardConflicts) == 0 {
			t.Fatalf("preview %s must block customized legacy sinuo table, err=%v prev=%+v", op, err, prev)
		}
	}
}

func TestRound4P1_5_StandardAttachMainMaintainDetachReEnrollZeroConflicts(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	ep := newStandardEndpoint(false, false)
	ep.mainPort = 8010
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	// 1) 空目录标准接入主端口 8010
	p1, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || len(p1.StandardConflicts) != 0 || len(p1.Issues) != 0 {
		t.Fatalf("step 1 preview failed: err=%v p=%+v", err, p1)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p1.Token}); err != nil {
		t.Fatalf("step 1 execute failed: %v", err)
	}

	// 2) 通过维护操作把主端口改到 8011
	ep.mainPort = 8011
	pm, err := m.Do(t.Context(), Input{Action: "preview", Operation: "maintain"})
	if err != nil || len(pm.Issues) != 0 {
		t.Fatalf("step 2 maintain preview failed: err=%v p=%+v", err, pm)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pm.Token}); err != nil {
		t.Fatalf("step 2 maintain execute failed: %v", err)
	}

	// 3) 解除接入（保留 sinuoo 表与基线）
	pd, err := m.Do(t.Context(), Input{Action: "preview", Operation: "detach"})
	if err != nil || len(pd.Issues) != 0 {
		t.Fatalf("step 3 detach preview failed: err=%v p=%+v", err, pd)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: pd.Token}); err != nil {
		t.Fatalf("step 3 detach execute failed: %v", err)
	}

	// 4) 再次标准接入主端口与状态检查：全程未手改 TOML，必须 0 冲突、0 阻塞。
	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil || len(st.StandardConflicts) != 0 {
		t.Fatalf("status after maintain+detach must have 0 conflicts, err=%v conflicts=%+v", err, st.StandardConflicts)
	}
	p2, err := m.Do(t.Context(), Input{Action: "preview", Operation: "attach-main", Standard: true})
	if err != nil || len(p2.StandardConflicts) != 0 || len(p2.Issues) != 0 {
		t.Fatalf("re-enroll after maintain+detach must have 0 conflicts/issues, err=%v p=%+v", err, p2)
	}
	if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p2.Token}); err != nil {
		t.Fatalf("step 4 execute failed: %v", err)
	}
}

func TestRound4P2_1_ResultJSONSerializesExplicitProfileLegacyFalse(t *testing.T) {
	home := t.TempDir()
	realHome, _ := filepath.EvalSymlinks(home)
	_ = os.WriteFile(filepath.Join(realHome, "config.toml"), []byte("model_provider = \"openai\"\n"), 0o600)
	ep := newStandardEndpoint(false, false)
	h := codexhistory.NewWithProcessChecks(realHome, filepath.Join(t.TempDir(), "history"), nil, func(context.Context, []codexhistory.Store) error { return nil })
	m := NewManager(t.Context(), filepath.Join(t.TempDir(), "records"), ep, h, nil)
	t.Cleanup(m.Close)

	st, err := m.Do(t.Context(), Input{Action: "status"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"profileLegacy":false`) {
		t.Fatalf("expected explicit \"profileLegacy\":false in marshaled Result JSON, got %s", string(raw))
	}
}
