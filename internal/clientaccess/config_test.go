package clientaccess

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const fixtureSubscriptionURL = "http://127.0.0.1:28088/subscription/synthetic-sub-key/backend-api/codex"
const fixtureMainBearer = "synthetic-test-bearer"

func testConfigOptions(t *testing.T) ConfigOptions {
	t.Helper()
	return ConfigOptions{
		Home: t.TempDir(), Action: ConfigEnroll, EnrollTarget: "sinuoo", MainPort: 8088, RequireMainAuth: true,
		MainBearerToken: fixtureMainBearer, VerifySubscriptionURL: func(raw string) bool { return raw == fixtureSubscriptionURL },
	}
}

func configFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0640); err != nil {
		t.Fatal(err)
	}
}

func configContents(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func previewConfig(t *testing.T, opts ConfigOptions) *ConfigPlan {
	t.Helper()
	p, err := PlanConfig(opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func applyConfigFixture(t *testing.T, p *ConfigPlan) ConfigResult {
	t.Helper()
	if len(p.Blockers) > 0 {
		t.Fatal(p.Blockers)
	}
	result, err := p.Apply(t.Context(), ConfigApplyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestConfigFourActionsPreserveLocal(t *testing.T) {
	opts := testConfigOptions(t)
	path := filepath.Join(opts.Home, "config.toml")
	base := "  'model_provider'  =  'local' # note\r\n" +
		"openai_base_url = '" + fixtureSubscriptionURL + "'\r\n" +
		"[mcp_servers.test]\r\ncommand = 'synthetic'\r\n\r\n" +
		"[model_providers.local]\r\nname = 'Local Display'\r\nstream_max_retries = 14\r\n" +
		"experimental_bearer_token = 'synthetic-unverified-template-token'\r\n" +
		"other_field = '''synthetic\r\nunchanged'''\r\n"
	configFixture(t, path, base)
	enroll := previewConfig(t, opts)
	if enroll.CurrentProvider != "local" || enroll.TargetProvider != "sinuoo" || enroll.SelectionPath != path {
		t.Fatal(enroll)
	}
	if current := configContents(t, path); current != base {
		t.Fatal("预览修改了文件")
	}
	enrolled := applyConfigFixture(t, enroll)
	managed := configContents(t, path)
	wantPrefix := strings.Replace(base, "'local' # note", "\"sinuoo\" # note", 1)
	wantPrefix = strings.Replace(wantPrefix, "openai_base_url = '"+fixtureSubscriptionURL+"'\r\n", "", 1)
	if !strings.HasPrefix(managed, wantPrefix) || !strings.Contains(managed, "[model_providers.sinuoo]\r\n") ||
		!strings.Contains(managed, "name = 'Local Display'") && !strings.Contains(managed, `name = "Local Display"`) ||
		!strings.Contains(managed, "stream_max_retries = 14\r\n") ||
		strings.Count(managed, "synthetic-unverified-template-token") != 1 {
		t.Fatal("首次配置未保留原内容或未按模板生成")
	}
	if mode, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && mode.Mode().Perm() != 0640 {
		t.Fatal("未保留原文件权限", err)
	}
	jsonResult, err := json.Marshal(enroll.Changes)
	if err != nil || strings.Contains(string(jsonResult), fixtureMainBearer) || strings.Contains(string(jsonResult), fixtureSubscriptionURL) ||
		strings.Contains(fmt.Sprintf("%+v %#v %+v", enroll, enroll, opts), fixtureMainBearer) {
		t.Fatal("可展示结果或私有记录包含凭据")
	}

	opts.Action, opts.Baseline = ConfigResume, enrolled.Baseline
	resume := previewConfig(t, opts)
	expectSingleSelection(t, resume, `"sinuoo"`, `"openai"`)
	resumed := applyConfigFixture(t, resume)
	opts.Action, opts.Baseline = ConfigPause, resumed.Baseline
	pause := previewConfig(t, opts)
	expectSingleSelection(t, pause, `"openai"`, `"sinuoo"`)
	paused := applyConfigFixture(t, pause)
	opts.Action, opts.Baseline = ConfigDetach, paused.Baseline
	detach := previewConfig(t, opts)
	expectSingleSelection(t, detach, `"sinuoo"`, `"local"`)
	detached := applyConfigFixture(t, detach)
	after := configContents(t, path)
	if detached.Baseline.Attached || !strings.HasPrefix(after, base) || !strings.Contains(after, fixtureMainBearer) {
		t.Fatal("解除接入未恢复原选择或未保留原表")
	}
}

func expectSingleSelection(t *testing.T, p *ConfigPlan, before, after string) {
	t.Helper()
	for _, c := range p.Changes {
		if c.Field == "model_provider" && c.Before == before && c.After == after {
			return
		}
	}
	{
		t.Fatalf("选择变更不符合预期：%+v，阻塞：%v", p.Changes, p.Blockers)
	}
}

func TestConfigIndependentProfileInheritsAndLegacyFallback(t *testing.T) {
	opts := testConfigOptions(t)
	opts.Profile = "work"
	mainPath, overlayPath := filepath.Join(opts.Home, "config.toml"), filepath.Join(opts.Home, "work.config.toml")
	base := "openai_base_url = '" + fixtureSubscriptionURL + "'\n[profiles.work]\nmodel_provider = 'local'\n"
	configFixture(t, mainPath, base)
	configFixture(t, overlayPath, "# 仅选择独立配置\nmodel = 'synthetic'\n")
	plan := previewConfig(t, opts)
	if plan.SelectionPath != overlayPath || plan.CurrentProvider != "openai" {
		t.Fatal("未使用独立 profile 的继承规则", plan)
	}
	applied := applyConfigFixture(t, plan)
	if !strings.Contains(configContents(t, overlayPath), "model_provider") || !strings.Contains(configContents(t, mainPath), "[profiles.work]\nmodel_provider = 'local'") {
		t.Fatal("错误地修改了旧式同名 profile")
	}
	opts.Action, opts.Baseline = ConfigResume, applied.Baseline
	resume := previewConfig(t, opts)
	expectSingleSelection(t, resume, `"sinuoo"`, "（缺省）")
	applyConfigFixture(t, resume)
	if actual := configContents(t, overlayPath); actual != "# 仅选择独立配置\nmodel = 'synthetic'\n" {
		t.Fatal("续订未恢复独立文件的缺省表示")
	}

	legacy := testConfigOptions(t)
	legacy.Profile = "work"
	legacyMain := filepath.Join(legacy.Home, "config.toml")
	configFixture(t, legacyMain, base)
	legacyPlan := previewConfig(t, legacy)
	if legacyPlan.SelectionPath != legacyMain || legacyPlan.CurrentProvider != "local" {
		t.Fatal("旧式 profile 回退错误")
	}
	applyConfigFixture(t, legacyPlan)
	if !strings.Contains(configContents(t, legacyMain), "[profiles.work]\nmodel_provider = \"sinuoo\"") {
		t.Fatal("旧式 profile 修改了错误层级")
	}
	legacy.Profile = "../escape"
	if _, err := PlanConfig(legacy); err == nil {
		t.Fatal("接受了越界 profile 名称")
	}
}

func TestConfigAdoptionMaintenanceAndSecrets(t *testing.T) {
	opts := testConfigOptions(t)
	path := filepath.Join(opts.Home, "config.toml")
	lines := []string{
		"model_provider = 'openai'", "[model_providers.sinuoo]", "name = 'Existing Name'",
		"base_url = 'http://127.0.0.1:8088/v1'", "wire_api = 'responses'", "requires_openai_auth = true",
		"supports_websockets = false", "experimental_bearer_token = '" + fixtureMainBearer + "'",
		"model_catalog_url = 'http://127.0.0.1:8088/v1/models'", "",
	}
	original := strings.Join(lines, "\n")
	configFixture(t, path, original)
	first := previewConfig(t, opts)
	if len(first.Blockers) != 0 {
		t.Fatal("已有 sinuo 表应直接整段覆盖", first.Blockers)
	}
	applied := applyConfigFixture(t, first)
	if actual := configContents(t, path); strings.Contains(actual, "Existing Name") || !strings.Contains(actual, "[model_providers.sinuoo]") {
		t.Fatal("已有 sinuo 表未被覆盖为主端口配置", actual)
	}
	opts.Action, opts.MainPort, opts.Baseline = ConfigMaintain, 9090, applied.Baseline
	maintain := previewConfig(t, opts)
	if len(maintain.Changes) != 2 {
		t.Fatal("维护应一起更新两个端口地址", maintain.Changes)
	}
	maintained := applyConfigFixture(t, maintain)
	opts.MainBearerToken, opts.Baseline = "synthetic-new-bearer", maintained.Baseline
	rotation := previewConfig(t, opts)
	if len(rotation.Blockers) != 0 {
		t.Fatal("sinuo 表切回时整段删除，主端口令牌替换不应拦截", rotation.Blockers)
	}

	conflict := testConfigOptions(t)
	conflict.EnrollTarget, conflict.SubscriptionURL = "openai", fixtureSubscriptionURL
	conflictPath := filepath.Join(conflict.Home, "config.toml")
	configFixture(t, conflictPath, "openai_base_url = 'https://api.openai.com/v1'\n")
	p := previewConfig(t, conflict)
	if !p.CanCorrectURL || len(p.Blockers) == 0 {
		t.Fatal("可恢复的旧地址未要求确认")
	}
	conflict.AllowURLReplacement = true
	applyConfigFixture(t, previewConfig(t, conflict))
}

func TestConfigRestoresOriginalSubscriptionLiteral(t *testing.T) {
	for _, tc := range []struct{ name, literal string }{
		{"自建代理", "'https://proxy.example.com/v1'"},
		{"含凭据和查询串", "'https://user:fixture@proxy.example.com/private/path?token=fixture#note'"},
		{"旧本机地址", "'http://127.0.0.1:28088/subscription/synthetic-invalid-key/backend-api/codex'"},
		{"普通文本和转义", `"  任意原文\u0020%zz  "`},
		{"多行原文", "'''\r\nfirst\r\nsecond # 原文'''"},
		{"空字符串", "''"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testConfigOptions(t)
			opts.EnrollTarget, opts.SubscriptionURL = "openai", fixtureSubscriptionURL
			path := filepath.Join(opts.Home, "config.toml")
			raw := "model_provider='local'\r\nopenai_base_url = " + tc.literal + "  # 用户注释\r\n"
			configFixture(t, path, raw)
			p := previewConfig(t, opts)
			if !p.CanCorrectURL || len(p.Blockers) != 1 || configContents(t, path) != raw {
				t.Fatal("已有地址应允许确认替换，预览不改文件", p.Blockers)
			}
			opts.AllowURLReplacement = true
			p = previewConfig(t, opts)
			payload, err := json.Marshal(p)
			if err != nil || strings.Contains(string(payload), "token=fixture") || strings.Contains(string(payload), fixtureSubscriptionURL) {
				t.Fatal("预览包含凭据或无法序列化", err)
			}
			result := applyConfigFixture(t, p)
			records, err := json.Marshal(result.Files)
			if err != nil || strings.Contains(string(records), fixtureSubscriptionURL) {
				t.Fatal("批次记录包含 Sinuo 新写入的订阅地址或无法序列化", err)
			}
			var persisted []ConfigFileRecord
			if err := json.Unmarshal(records, &persisted); err != nil {
				t.Fatal(err)
			}
			if _, err := RecoverConfig(t.Context(), persisted, ConfigApplyOptions{}); err != nil || configContents(t, path) != raw {
				t.Fatal("重新读取批次后未逐字节恢复原配置", err)
			}
		})
	}
}

func TestConfigCrossFileFailureAndRestartRecovery(t *testing.T) {
	opts := testConfigOptions(t)
	opts.Profile = "work"
	main, profile := filepath.Join(opts.Home, "config.toml"), filepath.Join(opts.Home, "work.config.toml")
	rawMain, rawProfile := "# 无关配置\nmodel = 'fixture'\n", "model_provider='local' # overlay\n"
	configFixture(t, main, rawMain)
	configFixture(t, profile, rawProfile)
	p := previewConfig(t, opts)
	var records []ConfigFileRecord
	fault := errors.New("合成故障")
	optsApply := ConfigApplyOptions{BeforeWrite: func(rec ConfigFileRecord) error {
		if rec.LogicalPath == profile && !rec.Undo {
			return fault
		}
		records = append(records, rec)
		return nil
	}}
	r, err := p.Apply(t.Context(), optsApply)
	if !errors.Is(err, fault) || r.Pending || configContents(t, main) != rawMain || configContents(t, profile) != rawProfile {
		t.Fatalf("第二个文件失败后未撤回第一个文件：%+v，%v", r.Conflicts, err)
	}
	inspect, err := InspectConfigRecovery(records)
	if err != nil || inspect.Pending || len(inspect.Files) != 2 {
		t.Fatal("从已撤回记录中无法识别实际文件身份", err, inspect)
	}

	p = previewConfig(t, opts)
	records = nil
	r, err = p.Apply(t.Context(), ConfigApplyOptions{BeforeWrite: func(rec ConfigFileRecord) error {
		records = append(records, rec)
		return nil
	}})
	if err != nil || VerifyConfigWritten(records) != nil {
		t.Fatal("无法从文件记录验证完整提交", err)
	}
	persisted, err := json.Marshal(records)
	if err != nil || strings.Contains(string(persisted), fixtureMainBearer) {
		t.Fatal("文件记录未正确脱敏")
	}
	if err := json.Unmarshal(persisted, &records); err != nil {
		t.Fatal(err)
	}
	original := configContents(t, main)
	configFixture(t, main, original+"# 用户新增说明\n")
	inspect, err = InspectConfigRecovery(records)
	if err != nil || !inspect.Pending || len(inspect.Conflicts) != 0 {
		t.Fatal("无关更改被识别为冲突", err, inspect)
	}
	recovered, err := RecoverConfig(t.Context(), records, optsApply)
	if err != nil || recovered.Pending || configContents(t, profile) != rawProfile ||
		!strings.Contains(configContents(t, main), "# 用户新增说明") ||
		strings.Contains(configContents(t, main), fixtureMainBearer) {
		t.Fatal("重启后未按字段恢复并保留无关改动", err, recovered)
	}
}

func TestConfigRebasesUnrelatedEditsAndIgnoresFileIdentity(t *testing.T) {
	opts := testConfigOptions(t)
	main, target, moved := filepath.Join(opts.Home, "config.toml"), filepath.Join(opts.Home, "real.toml"), filepath.Join(opts.Home, "moved.toml")
	raw := "model_provider = 'local' # 选择\nother.top = 'before'\n"
	configFixture(t, target, raw)
	if err := os.Symlink("real.toml", main); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("当前 Windows 用户无软链接权限")
		}
		t.Fatal(err)
	}
	p := previewConfig(t, opts)
	edited := strings.Replace(raw, "'before'", "'after'", 1)
	configFixture(t, target, edited)
	r := applyConfigFixture(t, p)
	if link, err := os.Readlink(main); err != nil || link != "real.toml" || !strings.Contains(configContents(t, target), "other.top = 'after'") {
		t.Fatal("写入替换了软链接或覆盖了无关更改", err)
	}
	opts.Action, opts.Baseline = ConfigDetach, r.Baseline
	p = previewConfig(t, opts)
	configFixture(t, target, strings.Replace(configContents(t, target), "\"sinuoo\" # 选择", "'other' # 选择", 1))
	if err := p.Validate(); err == nil {
		t.Fatal("同字段在预览后变化仍通过校验")
	}
	p = previewConfig(t, opts)
	if len(p.Conflicts) != 2 || len(p.Changes) != 0 {
		t.Fatal("解除接入未识别用户改动", p.Conflicts, p.Changes)
	}
	r = applyConfigFixture(t, p)
	if !r.Baseline.Attached || !strings.Contains(configContents(t, target), "'other' # 选择") {
		t.Fatal("解除接入覆盖了同字段用户改动")
	}
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	configFixture(t, target, configContents(t, moved))
	if err := p.Validate(); err != nil {
		t.Fatal("内容相同、仅被原样重写的配置文件不应拦截", err)
	}
}

func TestConfigRejectsComplexManagedScopes(t *testing.T) {
	for _, raw := range []string{
		"profile='work'\nprofiles.work.model_provider='local'\n",
		"profile='work'\nprofiles={work={model_provider='local'}}\n",
		"model_providers.sinuoo.name='Existing'\n",
		"model_providers={sinuoo={name='Existing'}}\n",
	} {
		opts := testConfigOptions(t)
		main := filepath.Join(opts.Home, "config.toml")
		configFixture(t, main, raw)
		p := previewConfig(t, opts)
		if len(p.Blockers) == 0 {
			t.Fatal("复杂受管字段能够自动提交", p)
		}
	}
	opts := testConfigOptions(t)
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider = 'local'\nmodel_provider = 'synthetic-duplicate'\n")
	if _, err := PlanConfig(opts); err == nil || strings.Contains(err.Error(), "synthetic-duplicate") {
		t.Fatal("重复字段未被拦截或原值进入错误消息", err)
	}
}

func TestConfigDetachDoesNotRestoreSensitivePriorOperationAfterRestart(t *testing.T) {
	opts := testConfigOptions(t)
	opts.EnrollTarget, opts.SubscriptionURL = "openai", fixtureSubscriptionURL
	main := filepath.Join(opts.Home, "config.toml")
	configFixture(t, main, "model_provider='local'\n")
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	opts.Action, opts.Baseline = ConfigDetach, enrolled.Baseline
	result := applyConfigFixture(t, previewConfig(t, opts))
	raw := configContents(t, main)
	if strings.Contains(raw, fixtureSubscriptionURL) || !strings.Contains(raw, "model_provider='local'") {
		t.Fatal("解除接入未删除接管前缺省的 URL")
	}
	report, err := RecoverConfig(t.Context(), result.Files, ConfigApplyOptions{})
	if err == nil || !report.Pending || len(report.Conflicts) != 2 || configContents(t, main) != raw {
		t.Fatal("重启后解除接入补偿应报告无法恢复的秘密及其关联字段", report, err)
	}
}

func TestConfigThreeStatesByFourOperations(t *testing.T) {
	const untouched = "# 项目设置\n[features]\ncustom = true # 保留\n"
	for _, initial := range []string{"local", "openai", "sinuoo"} {
		for _, action := range []string{ConfigEnroll, ConfigPause, ConfigResume, ConfigDetach} {
			t.Run(initial+"/"+action, func(t *testing.T) {
				opts := testConfigOptions(t)
				path := filepath.Join(opts.Home, "config.toml")
				configFixture(t, path, "model_provider = 'local'\nopenai_base_url = '"+fixtureSubscriptionURL+"'\n"+untouched)
				if initial != "local" {
					opts.EnrollTarget = initial
					opts.Baseline = applyConfigFixture(t, previewConfig(t, opts)).Baseline
				}
				before := configContents(t, path)
				opts.Action = action
				opts.EnrollTarget = "sinuoo"
				plan := previewConfig(t, opts)
				if before != configContents(t, path) {
					t.Fatal("预览修改了配置")
				}
				if action == ConfigDetach && initial == "local" {
					if len(plan.Blockers) == 0 {
						t.Fatal("无基线时不能解除接入")
					}
					return
				}
				want := "sinuoo"
				switch action {
				case ConfigResume:
					want = "openai"
				case ConfigDetach:
					want = "local"
				}
				result := applyConfigFixture(t, plan)
				after := configContents(t, path)
				// 切到主端口时有 sinuo 表；切回订阅入口时整段删除；解除接入保留已有的表。
				wantTable := want == "sinuoo" || action == ConfigDetach && initial == "sinuoo"
				if plan.TargetProvider != want || !strings.Contains(strings.Replace(after, "api_key_model_discovery = true\n", "", 1), untouched) ||
					strings.Contains(after, "[model_providers.sinuoo]") != wantTable || want == "openai" && strings.Contains(after, "api_key_model_discovery") {
					t.Fatal("目标或保留字段不符", plan)
				}
				if want == initial && (len(result.Files) != 0 || before != after) {
					t.Fatal("已处于目标状态时应为零写入")
				}
				if got := previewConfig(t, opts).CurrentProvider; got != want {
					t.Fatalf("回读 provider=%s，预期 %s", got, want)
				}
			})
		}
	}
}

func TestCompletedRestoreReplacesBothEditedConfigs(t *testing.T) {
	opts := testConfigOptions(t)
	opts.Profile = "work"
	main, profile := filepath.Join(opts.Home, "config.toml"), filepath.Join(opts.Home, "work.config.toml")
	mainBefore, profileBefore := "# 原主配置\n", "model_provider='local'\n"
	configFixture(t, main, mainBefore)
	configFixture(t, profile, profileBefore)
	var snap accessSnapshot
	for _, path := range []string{main, profile} {
		snap.Files = append(snap.Files, configImage{Path: path, Raw: []byte(configContents(t, path)), Exists: true})
	}
	applied := applyConfigFixture(t, previewConfig(t, opts))
	configFixture(t, profile, "model_provider='other'\n")
	images, err := snap.restoreFiles(&transaction{Files: applied.Files})
	if err != nil || len(images) != 2 {
		t.Fatal(len(images), err)
	}
	for _, img := range images {
		if err := putConfigImage(t.Context(), img); err != nil {
			t.Fatal(err)
		}
	}
	if configContents(t, main) != mainBefore || configContents(t, profile) != profileBefore {
		t.Fatal("主配置或 profile 未恢复为原文件")
	}
}

func TestDiscoveryFlagOwnership(t *testing.T) {
	const flag = "api_key_model_discovery"
	for _, tc := range []struct {
		name, original, afterDetach string
		change, userEdit            bool
	}{
		{"创建并移除整张表", "", "", true, false},
		{"保留现有空表", "[features]\r\n", "[features]\r\n", true, false},
		{"用户原有 true", "[features]\r\n  " + flag + "  = true # 用户选择\r\n", "[features]\r\n  " + flag + "  = true # 用户选择\r\n", false, false},
		{"恢复 false 原文", "[features]\r\n  " + flag + "  = false # 用户选择\r\n", "[features]\r\n  " + flag + "  = false # 用户选择\r\n", true, false},
		{"保留用户新增功能", "", "[features]\r\nother = true\r\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testConfigOptions(t)
			path := filepath.Join(opts.Home, "config.toml")
			configFixture(t, path, "model_provider = 'local'\r\n"+tc.original)
			p := previewConfig(t, opts)
			changed := false
			for _, c := range p.Changes {
				if c.Field == "features."+flag && c.After == "true" {
					changed = true
				}
			}
			view, err := p.publicTOML()
			if err != nil || changed != tc.change || !strings.Contains(view[path], "[features]\n"+flag+" = true") {
				t.Fatal("预览没有反映功能字段", err, changed)
			}
			result := applyConfigFixture(t, p)
			switched := configContents(t, path)
			if tc.userEdit {
				configFixture(t, path, switched+"other = true\r\n")
			}
			opts.Action, opts.Baseline = ConfigDetach, result.Baseline
			applyConfigFixture(t, previewConfig(t, opts))
			got := configContents(t, path)
			if strings.Contains(got, "[features]") != (tc.afterDetach != "") || !strings.Contains(got, tc.afterDetach) ||
				strings.Contains(got, flag) != strings.Contains(tc.afterDetach, flag) {
				t.Fatal("解除接入没有保留用户原文或新增功能", got)
			}
		})
	}
}

func TestSnapshotRestoreKeepsSymlinkTarget(t *testing.T) {
	opts := testConfigOptions(t)
	path := filepath.Join(opts.Home, "config.toml")
	first, other := filepath.Join(opts.Home, "a.toml"), filepath.Join(opts.Home, "b.toml")
	configFixture(t, first, "openai_base_url='"+fixtureSubscriptionURL+"'\n")
	configFixture(t, other, "# 另一份配置\n")
	if err := os.Symlink(first, path); err != nil {
		t.Fatal(err)
	}
	plan := previewConfig(t, opts)
	img := configImage{Path: path, Target: plan.main.file.Path, Raw: plan.main.doc.raw, Exists: true}
	applied := applyConfigFixture(t, plan)
	link := filepath.Join(opts.Home, "replacement")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link, path); err != nil {
		t.Fatal(err)
	}
	opts.Action, opts.Baseline = ConfigResume, applied.Baseline
	if len(previewConfig(t, opts).Blockers) == 0 {
		t.Fatal("切回时沿用了旧文件的地址")
	}
	if _, err := (accessSnapshot{Files: []configImage{img}}).restoreFiles(&transaction{Files: applied.Files}); err == nil {
		t.Fatal("还原预览接受了新目标")
	}
	if err := putConfigImage(t.Context(), img); err == nil || configContents(t, other) != "# 另一份配置\n" {
		t.Fatal("还原写入了软链接的新目标", err)
	}
}

// Codex App 启动时会把 config.toml 原样重写（临时文件改名替换），还可能追加无关段落。
// 这不应影响切回订阅入口。
func TestConfigSwitchBackAfterExternalRewrite(t *testing.T) {
	opts := testConfigOptions(t)
	path := filepath.Join(opts.Home, "config.toml")
	base := "model = 'synthetic-model'\nopenai_base_url = '" + fixtureSubscriptionURL + "'\n\n[mcp_servers.test]\ncommand = 'synthetic'\n"
	configFixture(t, path, base)
	enrolled := applyConfigFixture(t, previewConfig(t, opts))
	if strings.Contains(configContents(t, path), "openai_base_url") {
		t.Fatal("切到主端口后仍保留 openai_base_url")
	}

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := "\n[projects.\"/synthetic/project\"]\ntrust_level = \"trusted\"\n"
	tmp := path + ".tmp"
	configFixture(t, tmp, configContents(t, path)+unrelated)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(path); err != nil || os.SameFile(before, after) {
		t.Fatal("未能模拟文件替换", err)
	}

	opts.Action, opts.Baseline = ConfigResume, enrolled.Baseline
	resume := previewConfig(t, opts)
	if len(resume.Blockers) != 0 || len(resume.Conflicts) != 0 {
		t.Fatal("外部原样重写后切回被拦截", resume.Blockers, resume.Conflicts)
	}
	// 预览后再被重写一次，确认时也不应要求重新预览。
	configFixture(t, tmp, configContents(t, path))
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	resumed := applyConfigFixture(t, resume)
	got := configContents(t, path)
	if !strings.Contains(got, "openai_base_url = '"+fixtureSubscriptionURL+"'") || !strings.Contains(got, unrelated) ||
		strings.Contains(got, `model_provider = "sinuoo"`) {
		t.Fatal("切回未恢复订阅地址或丢失了无关改动", got)
	}

	// 再切一次主端口，同样不受影响。
	opts.Action, opts.Baseline = ConfigPause, resumed.Baseline
	configFixture(t, tmp, configContents(t, path))
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	pause := previewConfig(t, opts)
	if len(pause.Blockers) != 0 {
		t.Fatal("再次切到主端口被拦截", pause.Blockers)
	}
	applyConfigFixture(t, pause)
	if got := configContents(t, path); strings.Contains(got, "openai_base_url") || !strings.Contains(got, `model_provider = "sinuoo"`) {
		t.Fatal("再次切到主端口结果不对", got)
	}
}
