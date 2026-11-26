package clientaccess

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
)

type sharedURLEndpoint struct{ historyIntegrationEndpoint }

func (e *sharedURLEndpoint) Options(ctx context.Context, settings Settings, initial, secret, token string) (ConfigOptions, error) {
	opts, err := e.historyIntegrationEndpoint.Options(ctx, settings, initial, secret, token)
	opts.SubscriptionURL = fixtureSubscriptionURL
	return opts, err
}

func TestSharedURLDetachAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		name, first, original string
		interrupt             bool
	}{
		{"创建者先解除", "a", "", false},
		{"复用者先解除", "b", "", false},
		{"恢复原地址", "a", "https://api.openai.com/v1", false},
		{"恢复含密钥的自建代理地址", "a", "https://proxy.example.com/custom/v1?token=synthetic-old", false},
		{"用户自有地址", "a", fixtureSubscriptionURL, false},
		{"解除提交中断后重启续做", "a", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, private := t.TempDir(), t.TempDir()
			t.Setenv("CODEX_SQLITE_HOME", "")
			main := filepath.Join(home, "config.toml")
			raw := "model_provider='local' # 默认入口\n"
			if tc.original != "" {
				raw += "openai_base_url='" + tc.original + "' # 原地址\n"
			}
			configFixture(t, main, raw+"[profiles.a]\nmodel_provider='local'\n")
			configFixture(t, filepath.Join(home, "b.config.toml"), "model_provider='local'\n")
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(private, "history"),
				func(ctx context.Context, _ string, _ []codexhistory.Store) ([]codexhistory.StoreUse, error) {
					return nil, ctx.Err()
				},
				func(ctx context.Context, _ []codexhistory.Store) error { return ctx.Err() })
			e := &sharedURLEndpoint{historyIntegrationEndpoint{current: Listener{
				Settings:    Settings{Enabled: true, Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"},
				Initialized: true, Revision: 1, State: "running",
			}}}
			open := func() *Manager { return NewManager(t.Context(), filepath.Join(private, "access"), e, h, nil) }
			m := open()
			defer func() { m.Close() }()
			run := func(op, profile string, wantEdit bool) {
				t.Helper()
				p := invokeAccess(t, m, Input{Action: "preview", Operation: op, Profile: profile, CorrectURL: true})
				edit := slices.ContainsFunc(p.Diff, func(d Diff) bool { return d.Key == "openai_base_url" })
				if len(p.Issues) != 0 || edit != wantEdit {
					t.Fatalf("%s %s: 地址进入 diff=%t，预期 %t，issues=%v", op, profile, edit, wantEdit, p.Issues)
				}
				interrupted := tc.interrupt && op == "detach" && profile == tc.first
				if interrupted {
					m.persist = func(dir, name string, value any) error {
						if value.(*state).Active == nil {
							return errors.New("合成最终提交失败")
						}
						return codexhistory.WritePrivateRecord(dir, name, value)
					}
				}
				r := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
				if interrupted {
					if r.State != "interrupted" || r.Pending == nil {
						t.Fatal("未中断在最终提交")
					}
					m.Close()
					m = open()
					status := invokeAccess(t, m, Input{Action: "status", Profile: profile})
					if !status.Managed || status.Pending == nil {
						t.Fatal("完成批次前不应交接恢复记录")
					}
					r = invokeAccess(t, m, Input{Action: "continue", Token: r.Pending.ID})
					if r.Managed || r.Pending != nil {
						t.Fatal("明确继续批次后未完成解除")
					}
					return
				}
				if r.State != "complete" || r.Managed != (op != "detach") {
					t.Fatalf("%s %s: %s %s", op, profile, r.State, r.Message)
				}
			}
			managedURL := tc.original != fixtureSubscriptionURL
			run("attach-subscription", "a", managedURL)
			run("attach-subscription", "b", false)
			run("detach", tc.first, false)
			last := "b"
			if tc.first == last {
				last = "a"
			}
			if d, err := h.ResolveLinkedConfig(last); err != nil || d.Target != "openai" || !strings.Contains(configContents(t, main), fixtureSubscriptionURL) {
				t.Fatal("另一 profile 的订阅配置发生变化", err)
			}
			m.Close()
			m = open()
			run("detach", last, managedURL)
			got := configContents(t, main)
			if !strings.HasPrefix(got, raw) || strings.Contains(got, fixtureSubscriptionURL) == managedURL || (tc.original == "" && strings.Contains(got, "openai_base_url")) {
				t.Fatal("最后一个 profile 解除后未恢复原始地址")
			}
		})
	}
}

func TestSharedURLUnmanagedProfiles(t *testing.T) {
	const legacyB = "[profiles.b]\nmodel_provider='openai'\n"
	for _, tc := range []struct {
		name, root, legacy, overlay string
		keep                        bool
	}{
		{"旧式 profile 复用", "model_provider='local'\n", legacyB, "", true},
		{"独立 profile 复用", "model_provider='local'\n", "", "model_provider='openai'\n", true},
		{"独立文件优先", "model_provider='local'\n", legacyB, "model_provider='local'\n", false},
		{"独立地址", "model_provider='local'\n", "", "model_provider='openai'\nopenai_base_url='https://api.openai.com/v1'\n", false},
		{"默认配置复用", "", "", "", true},
		{"默认配置选中当前 profile", "profile='a'\n", "", "", false},
		{"默认 profile 缺失时回退主配置", "profile='missing'\n", "", "", true},
		{"兄弟 profile 继承默认 provider", "profile='a'\n", "", "model='fixture'\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testConfigOptions(t)
			opts.EnrollTarget, opts.SubscriptionURL, opts.Profile = "openai", fixtureSubscriptionURL, "a"
			main := filepath.Join(opts.Home, "config.toml")
			configFixture(t, main, tc.root+tc.legacy)
			configFixture(t, filepath.Join(opts.Home, "a.config.toml"), "model_provider='local'\n")
			enrolled := applyConfigFixture(t, previewConfig(t, opts))
			if tc.overlay != "" {
				configFixture(t, filepath.Join(opts.Home, "b.config.toml"), tc.overlay)
			}
			opts.Action, opts.Baseline = ConfigDetach, enrolled.Baseline
			preview := previewConfig(t, opts)
			if noted := strings.Contains(strings.Join(preview.Notes, "\n"), "保留共用的 openai_base_url"); noted != tc.keep {
				t.Fatalf("保留提示=%t，预期 %t", noted, tc.keep)
			}
			result := applyConfigFixture(t, preview)
			if result.Baseline.Attached || len(result.Conflicts) != 0 || strings.Contains(configContents(t, main), fixtureSubscriptionURL) != tc.keep {
				t.Fatal("解除结果与其他 profile 的有效配置不一致")
			}
		})
	}
}

func TestSharedURLRecheckBeforeDetach(t *testing.T) {
	opts := testConfigOptions(t)
	opts.EnrollTarget, opts.SubscriptionURL = "openai", fixtureSubscriptionURL
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider='local'\n")
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	opts.Action, opts.Baseline = ConfigDetach, enrolled.Baseline
	p := previewConfig(t, opts)
	original := configContents(t, main)
	_, err := p.Apply(t.Context(), ConfigApplyOptions{BeforeWrite: func(ConfigFileRecord) error {
		configFixture(t, filepath.Join(opts.Home, "b.config.toml"), "model_provider='openai'\n")
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "重新预览") || configContents(t, main) != original {
		t.Fatal("预览后出现使用者时仍提交了旧的恢复操作", err)
	}
	if err := p.Validate(); err == nil {
		t.Fatal("旧预览仍能通过确认")
	}

	configFixture(t, main, strings.Replace(original, fixtureSubscriptionURL, "https://api.openai.com/v1", 1))
	result := applyConfigFixture(t, previewConfig(t, opts))
	if len(result.Conflicts) != 1 || result.Conflicts[0].Field != "openai_base_url" || !strings.Contains(configContents(t, main), "https://api.openai.com/v1") {
		t.Fatal("共用地址被手动修改后应保留并报告字段冲突")
	}
}

func TestSharedURLRetryAfterUnreadableProfile(t *testing.T) {
	opts := testConfigOptions(t)
	opts.EnrollTarget, opts.SubscriptionURL = "openai", fixtureSubscriptionURL
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider='local'\n")
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	opts.Action, opts.Baseline = ConfigDetach, enrolled.Baseline
	sibling := filepath.Join(opts.Home, "b.config.toml")
	configFixture(t, sibling, "model_provider=[")
	partial := applyConfigFixture(t, previewConfig(t, opts))
	if !partial.Baseline.Attached || len(partial.Conflicts) != 1 || partial.Conflicts[0].Field != "openai_base_url" || !strings.Contains(configContents(t, main), fixtureSubscriptionURL) {
		t.Fatal("无法确认其他 profile 时应保留地址和可重试的恢复记录")
	}
	configFixture(t, sibling, "model_provider='local'\n")
	opts.Baseline = partial.Baseline
	complete := applyConfigFixture(t, previewConfig(t, opts))
	if complete.Baseline.Attached || len(complete.Conflicts) != 0 || strings.Contains(configContents(t, main), "openai_base_url") {
		t.Fatal("核对 profile 后未按原始基线解除接入")
	}
}

func TestSharedURLConflictingRestorationRecords(t *testing.T) {
	opts := testConfigOptions(t)
	opts.EnrollTarget, opts.SubscriptionURL = "openai", fixtureSubscriptionURL
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider='local'\n")
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	peer := enrolled.Baseline.clone()
	peer.Profile = "b"
	record := peer.find(main)
	i := slices.IndexFunc(record.Fields, isSubscriptionAddress)
	record.Fields[i].Before = configScalar("https://api.openai.com/v1").saved(subscriptionAddress, true)
	opts.Action, opts.Baseline, opts.sharedURLPeer = ConfigDetach, enrolled.Baseline, record
	result := applyConfigFixture(t, previewConfig(t, opts))
	if len(result.Conflicts) != 1 || !result.Baseline.Attached || !strings.Contains(configContents(t, main), fixtureSubscriptionURL) {
		t.Fatal("两个 profile 记录了不同原值时应保留地址和恢复记录")
	}
}
