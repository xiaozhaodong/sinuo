package clientaccess

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// legacyAttach 模拟旧版接入，按旧名称生成字段记录和磁盘配置。
func legacyAttach(t *testing.T, name, extra string) (ConfigOptions, string) {
	t.Helper()
	opts := testConfigOptions(t)
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider = 'local'\n")
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	raw, err := json.Marshal(enrolled.Baseline)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.ReplaceAll(string(raw), `"providerName":"sinuoo",`, "")
	legacy = strings.ReplaceAll(legacy, `"sinuoo"`, `"`+name+`"`)
	if strings.Contains(legacy, "providerName") || strings.Contains(legacy, "sinuoo") {
		t.Fatal("未能构造旧版基线", legacy)
	}
	var baseline ConfigBaseline
	if err := json.Unmarshal([]byte(legacy), &baseline); err != nil {
		t.Fatal(err)
	}
	configFixture(t, main, strings.ReplaceAll(configContents(t, main), "sinuoo", name)+extra)
	for i := range baseline.Files {
		for j := range baseline.Files[i].Fields {
			field := &baseline.Files[i].Fields[j]
			if isConfigSelection(field.Path) {
				field.After = configScalar(name).saved(field.Path, true)
			}
		}
	}
	opts.Baseline, opts.SubscriptionURL = &baseline, fixtureSubscriptionURL
	return opts, main
}

// 旧版基线没有表名时只认领 sinuo；用户自建的 sinuoo 表不能被当成 Sinuo 的表删除。
func TestLegacyBaselineKeepsUserManagedNameTable(t *testing.T) {
	opts, main := legacyAttach(t, "sinuo", "\n[model_providers.sinuoo]\nname = 'Mine'\n")
	opts.Action = ConfigResume
	applyConfigFixture(t, previewConfig(t, opts))
	got := configContents(t, main)
	if !strings.Contains(got, "[model_providers.sinuoo]\nname = 'Mine'") {
		t.Fatal("误删了用户自建的 sinuoo 表\n" + got)
	}
	if strings.Contains(got, "[model_providers.sinuo]") {
		t.Fatal("旧版登记的 sinuo 表未删除\n" + got)
	}
}

// 仍选用旧名的接入直接维护原表，不报缺表，也不新建现用名表。
func TestMaintainLegacyProviderTable(t *testing.T) {
	for _, name := range []string{"sinuo", "sinuo1"} {
		t.Run(name, func(t *testing.T) {
			opts, main := legacyAttach(t, name, "")
			opts.Action, opts.MainPort = ConfigMaintain, 9099
			p := previewConfig(t, opts)
			if len(p.Blockers) != 0 {
				t.Fatal(p.Blockers)
			}
			for _, c := range p.Changes {
				if strings.Contains(c.Field, "sinuoo") {
					t.Fatal("维护旧接入改到了现用名表", c.Field)
				}
			}
			applyConfigFixture(t, p)
			got := configContents(t, main)
			if !strings.Contains(got, "[model_providers."+name+"]") || !strings.Contains(got, "127.0.0.1:9099") || strings.Contains(got, "sinuoo") {
				t.Fatal("未在旧表上维护主端口地址\n" + got)
			}
		})
	}
}

// 预览表头显示本次实际管理的表：旧接入维护时是 sinuo，新接入是 sinuoo。
func TestPreviewHeaderUsesManagedTable(t *testing.T) {
	previewText := func(opts ConfigOptions) string {
		t.Helper()
		toml, err := previewConfig(t, opts).publicTOML()
		if err != nil {
			t.Fatal(err)
		}
		var parts []string
		for _, v := range toml {
			parts = append(parts, v)
		}
		return strings.Join(parts, "\n")
	}
	opts, _ := legacyAttach(t, "sinuo", "")
	opts.Action, opts.MainPort = ConfigMaintain, 9099
	if got := previewText(opts); !strings.Contains(got, "[model_providers.sinuo]") || strings.Contains(got, "sinuoo") {
		t.Fatal("旧接入维护预览的表头不符\n" + got)
	}
	fresh := testConfigOptions(t)
	configFixture(t, filepath.Join(fresh.Home, "config.toml"), "model_provider = 'local'\n")
	if got := previewText(fresh); !strings.Contains(got, "[model_providers.sinuoo]") {
		t.Fatal("新接入预览的表头不符\n" + got)
	}
}

// 两版旧记录都没有 ProviderName，撤回时只能清理字段实际所属的表。
func TestLegacyCreatedTableUsesRecordedFields(t *testing.T) {
	for _, name := range []string{"sinuo", "sinuo1"} {
		rec := ConfigFileRecord{CreatedTable: true, Fields: []ConfigFieldRecord{{Path: []string{"model_providers", name, "base_url"}}}}
		if got := rec.removableTables(false); got.Provider == nil || got.ProviderName != name {
			t.Fatalf("旧批次的表名为 %q，想要 %q", got.ProviderName, name)
		}
	}
	if got := (ConfigFileRecord{CreatedTable: true}).removableTables(false); got.Provider != nil {
		t.Fatal("没有表名或字段记录时不应删除表头")
	}
}
