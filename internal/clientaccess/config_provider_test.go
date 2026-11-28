package clientaccess

import (
	"path/filepath"
	"strings"
	"testing"
)

const managedProviderHeader = "[model_providers.sinuoo]"

// enrollWorkProfile 用旧式表 profile work 接入主端口，返回可直接切回订阅入口的选项。
func enrollWorkProfile(t *testing.T, root, extra string) (ConfigOptions, string) {
	t.Helper()
	opts := testConfigOptions(t)
	opts.Profile = "work"
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, root+"[profiles.work]\nmodel_provider='local'\n"+extra)
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	if !strings.Contains(configContents(t, main), managedProviderHeader) {
		t.Fatal("接入主端口后未写入 sinuo 表")
	}
	opts.Action, opts.Baseline, opts.SubscriptionURL = ConfigResume, enrolled.Baseline, fixtureSubscriptionURL
	return opts, main
}

func expectWorkSwitchedToOpenAI(t *testing.T, p *ConfigPlan) {
	t.Helper()
	if len(p.Blockers) != 0 {
		t.Fatal(p.Blockers)
	}
	for _, c := range p.Changes {
		if c.Field == "profiles.work.model_provider" && c.Before == `"sinuoo"` && c.After == `"openai"` {
			return
		}
	}
	t.Fatalf("work 未切回订阅入口：%+v", p.Changes)
}

func TestDropProviderKeepsTableForUnregisteredUsers(t *testing.T) {
	const legacyFast = "[profiles.fast]\nmodel_provider='sinuoo'\n"
	for _, tc := range []struct {
		name, root, legacy, overlay string
		keep                        bool
	}{
		{"复制的旧式 profile", "model_provider='local'\n", legacyFast, "", true},
		{"独立 profile 文件", "model_provider='local'\n", "", "model_provider='sinuoo'\n", true},
		{"独立文件优先于同名旧式表", "model_provider='local'\n", legacyFast, "model_provider='local'\n", false},
		{"继承顶层的 sinuo", "model_provider='sinuoo'\n", "", "model='fixture'\n", true},
		{"无其他使用者照常删表", "model_provider='local'\n", "", "model_provider='local'\n", false},
		{"无法读取的 profile 时保留", "model_provider='local'\n", "", "model_provider=[", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, main := enrollWorkProfile(t, tc.root, tc.legacy)
			if tc.overlay != "" {
				configFixture(t, filepath.Join(opts.Home, "fast.config.toml"), tc.overlay)
			}
			plan := previewConfig(t, opts)
			expectWorkSwitchedToOpenAI(t, plan)
			if noted := strings.Contains(strings.Join(plan.Notes, "\n"), "保留 sinuoo 表"); noted != tc.keep {
				t.Fatalf("保留提示=%t，预期 %t，notes=%v", noted, tc.keep, plan.Notes)
			}
			result := applyConfigFixture(t, plan)
			if got := strings.Contains(configContents(t, main), managedProviderHeader); got != tc.keep {
				t.Fatalf("sinuo 表保留=%t，预期 %t", got, tc.keep)
			}
			if f := result.Baseline.find(main); f != nil && f.ProviderRegistered {
				t.Fatal("切回订阅入口后仍登记 sinuo 表，之后可能被自动删除")
			}
		})
	}
}

func TestDropProviderRecheckBeforeWrite(t *testing.T) {
	opts, main := enrollWorkProfile(t, "model_provider='local'\n", "")
	plan := previewConfig(t, opts)
	original := configContents(t, main)
	_, err := plan.Apply(t.Context(), ConfigApplyOptions{BeforeWrite: func(ConfigFileRecord) error {
		configFixture(t, filepath.Join(opts.Home, "fast.config.toml"), "model_provider='sinuoo'\n")
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "重新预览") || configContents(t, main) != original {
		t.Fatal("预览后出现 sinuo 使用者时仍删除了 sinuo 表", err)
	}
	result := applyConfigFixture(t, previewConfig(t, opts))
	if !strings.Contains(configContents(t, main), managedProviderHeader) || len(result.Conflicts) != 0 {
		t.Fatal("重新预览后应保留 sinuo 表并完成切换")
	}
}
