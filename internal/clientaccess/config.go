package clientaccess

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"sinuo/internal/codexhistory"
)

const (
	ConfigEnroll   = "enroll"
	ConfigPause    = "pause"
	ConfigResume   = "resume"
	ConfigDetach   = "detach"
	ConfigMaintain = "maintain"
)

// ConfigOptions 中的明文入口凭据只用于内存预览和执行。
type ConfigOptions struct {
	Home, Profile, Action, EnrollTarget, ExpectedProvider string
	MainPort                                              int
	MainBearerToken                                       string `json:"-"`
	RequireMainAuth                                       bool
	SubscriptionURL                                       string            `json:"-"`
	VerifySubscriptionURL                                 func(string) bool `json:"-"`
	AllowURLReplacement, AdoptExisting                    bool
	Baseline, SharedBaseline                              *ConfigBaseline `json:"-"`
	sharedURLPeer, discoveryPeer                          *ConfigBaselineFile
}

func (o ConfigOptions) String() string {
	return fmt.Sprintf("Codex 配置动作 %s", o.Action)
}

func (o ConfigOptions) GoString() string { return o.String() }

type ConfigChange struct {
	Path   string `json:"path"`
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type ConfigPlan struct {
	Home            string         `json:"home"`
	Profile         string         `json:"profile"`
	CurrentProvider string         `json:"currentProvider"`
	TargetProvider  string         `json:"targetProvider"`
	SelectionPath   string         `json:"selectionPath"`
	Fingerprint     string         `json:"fingerprint"`
	Changes         []ConfigChange `json:"changes"`
	Conflicts       []ConfigChange `json:"conflicts,omitempty"`
	Blockers        []string       `json:"blockers"`
	Notes           []string       `json:"notes"`
	NeedsSecret     bool           `json:"needsSecret"`
	NeedsMainToken  bool           `json:"needsMainToken"`
	CanAdopt        bool           `json:"canAdopt"`
	CanCorrectURL   bool           `json:"canCorrectURL"`

	opts    ConfigOptions
	main    *configInput
	selects *configInput
	inputs  []*configInput
	key     []string
	next    *ConfigBaseline
	// provider 见 providerTable。
	provider []string
}

func (p ConfigPlan) String() string {
	return fmt.Sprintf("Codex 配置预览 %s（%d 项变更，%d 项阻塞）", p.Fingerprint, len(p.Changes), len(p.Blockers))
}

func (p ConfigPlan) GoString() string { return p.String() }

var discoveryFlag = []string{"features", "api_key_model_discovery"}

type configInput struct {
	remove      configTables
	file        configFile
	doc         *configDoc
	guards      map[string]string
	edits       []configEdit
	createTable bool
}

// PlanConfig 只读解析给定配置根，生成可公开的脱敏预览。
func PlanConfig(opts ConfigOptions) (*ConfigPlan, error) {
	if !filepath.IsAbs(opts.Home) {
		return nil, errors.New("Codex 配置根必须为绝对路径")
	}
	switch opts.Action {
	case ConfigEnroll, ConfigPause, ConfigResume, ConfigDetach, ConfigMaintain:
	default:
		return nil, errors.New("无法识别 Codex 配置动作")
	}
	opts.Home = filepath.Clean(opts.Home)
	opts.Baseline, opts.SharedBaseline = opts.Baseline.clone(), opts.SharedBaseline.clone()
	p := &ConfigPlan{Home: opts.Home, opts: opts, Changes: []ConfigChange{}, Blockers: []string{}, Notes: []string{}}
	if err := p.load(); err != nil {
		return nil, err
	}
	if opts.Baseline != nil && (opts.Baseline.Home != p.Home || opts.Baseline.Profile != p.Profile) {
		return nil, errors.New("已有接入基线的配置根或 profile 与本次预览不同")
	}
	p.next = opts.Baseline.clone()
	if p.next == nil {
		p.next = &ConfigBaseline{Home: p.Home, Profile: p.Profile}
	}
	if opts.Action == ConfigDetach {
		p.planDetach()
	} else {
		p.planSwitch()
	}
	for _, input := range p.inputs {
		if len(input.edits) == 0 {
			continue
		}
		patched, err := input.doc.patch(input.edits, input.createTable, input.remove)
		if err != nil {
			p.block(input, nil, err)
		} else {
			if patched.created.Features != nil {
				p.next.file(input.file).FeatureTable = patched.created.Features
			}
			if patched.created.Provider != nil {
				p.next.file(input.file).ProviderTable = patched.created.Provider
			}
		}
	}
	p.Fingerprint = p.fingerprint()
	return p, nil
}

func (p *ConfigPlan) load() error {
	main, err := readConfigInput(filepath.Join(p.Home, "config.toml"))
	if err != nil {
		return err
	}
	p.main, p.selects = main, main
	p.inputs, p.key = []*configInput{main}, mainSelection
	profile := p.opts.Profile
	configuredProfile := p.stringField(main, mainProfile).stringValue()
	if profile == "" {
		profile = configuredProfile
	}
	if profile != "" {
		if !codexhistory.ValidProfileName(profile) {
			return errors.New("Codex profile 名称只允许 ASCII 字母、数字、下划线和连字符")
		}
		p.Profile = profile
		if err := p.loadProfile(); err != nil {
			return err
		}
	}
	p.SelectionPath = p.selects.file.LogicalPath
	p.CurrentProvider = p.effectiveProvider(p.stringField(p.selects, p.key))
	if !safeConfigProvider(p.CurrentProvider) {
		p.CurrentProvider = "（已隐藏）"
		p.Blockers = append(p.Blockers, "当前 provider 名称无法安全写入基线，请手动处理")
	}
	if p.opts.ExpectedProvider != "" && p.opts.ExpectedProvider != p.CurrentProvider {
		p.Blockers = append(p.Blockers, "解析出的 provider 与 Codex 历史目标不一致，请核对启动参数和强制策略")
	}
	return nil
}

func (p *ConfigPlan) loadProfile() error {
	overlay, err := readConfigInput(filepath.Join(p.Home, p.Profile+".config.toml"))
	if err != nil {
		return err
	}
	p.inputs = append(p.inputs, overlay)
	if overlay.file.Identity != "" {
		if overlay.file.Identity == p.main.file.Identity {
			p.block(overlay, nil, errors.New("主配置和独立 profile 指向同一个文件"))
		}
		p.selects = overlay
		p.checkOverrides(overlay, nil)
		return nil
	}
	legacy := []string{"profiles", p.Profile}
	if p.hasTable(p.main, legacy) {
		p.key = configFieldPath(legacy, "model_provider")
		p.checkOverrides(p.main, legacy)
	} else if p.opts.Profile != "" {
		p.block(p.main, legacy, errors.New("未找到指定的 profile"))
	}
	return nil
}

func (p *ConfigPlan) checkOverrides(input *configInput, parent []string) {
	for _, name := range []string{"openai_base_url", "model_providers"} {
		path := configFieldPath(parent, name)
		_, exists, err := input.doc.lookup(path)
		input.guards[configKey(path)+"#override"] = fmt.Sprint(exists)
		if err != nil {
			p.block(input, path, err)
		} else if exists {
			p.block(input, path, errors.New("profile 覆盖了主配置的接入字段，请手动处理"))
		}
	}
}

func (p *ConfigPlan) effectiveProvider(selection configValue) string {
	if !selection.present && (p.selects != p.main || len(p.key) != 1) {
		selection = p.stringField(p.main, mainSelection)
	}
	if strings.TrimSpace(selection.stringValue()) == "" {
		return "openai"
	}
	return selection.stringValue()
}

func (p *ConfigPlan) planSwitch() {
	selection := p.stringField(p.selects, p.key)
	switch p.opts.Action {
	case ConfigEnroll:
		p.TargetProvider = p.opts.EnrollTarget
	case ConfigPause:
		p.TargetProvider = ManagedProvider
	case ConfigResume:
		p.TargetProvider = "openai"
	case ConfigMaintain:
		p.TargetProvider = p.CurrentProvider
	}
	if p.opts.Action != ConfigMaintain && p.TargetProvider != "openai" && p.TargetProvider != ManagedProvider {
		p.TargetProvider = ""
		p.Blockers = append(p.Blockers, "请选择订阅入口或主端口")
		return
	}
	for _, in := range p.inputs {
		if f := p.next.find(in.file.LogicalPath); f == nil || f.matches(in.file) {
			continue
		}
		if p.opts.Action != ConfigEnroll {
			p.block(in, nil, errors.New("配置链接已改指其他文件，请在新配置上重新接入"))
			return
		}
		p.next = &ConfigBaseline{Home: p.Home, Profile: p.Profile}
		p.Notes = append(p.Notes, "配置目标已变化，本次按新配置接入。")
		break
	}
	if IsManagedProvider(p.TargetProvider) || p.opts.Action == ConfigMaintain {
		p.planProvider()
	}
	if IsManagedProvider(p.TargetProvider) {
		input := p.main
		if p.selects != p.main {
			if _, exists, err := p.selects.doc.lookup(discoveryFlag); err != nil || exists {
				input = p.selects
			}
		}
		before := p.field(input, discoveryFlag)
		if _, ok := before.value.(bool); before.present && !ok {
			p.block(input, discoveryFlag, errors.New("字段应为布尔值"))
		} else {
			p.next.DiscoveryFile = input.file.LogicalPath
			p.change(input, discoveryFlag, before, configScalar(true), false)
		}
	}
	if p.opts.Action == ConfigMaintain {
		return
	}
	if !p.next.Attached {
		p.next.ImplicitSubscription = p.CurrentProvider == "openai" && !selection.present
	}
	p.next.Attached = true
	p.next.file(p.main.file) // 记下主配置，供共用地址判断接手者。
	if p.TargetProvider == "openai" {
		p.planSubscriptionURL()
		p.planDropProvider()
		p.restoreDiscovery()
		// 订阅入口就是 Codex 默认的 openai。接入前本来没有选择键时直接删除，不写多余的 model_provider。
		// 用户原本显式写过选择键时写 "openai"，保证解除接入能逐字节还原用户原文；
		// 删除后会继承到别的 provider 时同样写 "openai"，不再拦截。
		if p.next.ImplicitSubscription && p.effectiveProvider(configValue{}) == "openai" {
			p.change(p.selects, p.key, selection, configValue{}, false)
			return
		}
	} else {
		before := p.stringField(p.main, subscriptionAddress)
		if before.present {
			p.next.PausedURL = before.saved(subscriptionAddress, true)
			p.next.PausedAssignment = p.main.doc.subscriptionLine()
			p.change(p.main, subscriptionAddress, before, configValue{}, false)
		}
	}
	p.change(p.selects, p.key, selection, configScalar(p.TargetProvider), false)
}

func (p *ConfigPlan) field(input *configInput, path []string) configValue {
	field, err := input.doc.field(path)
	return p.observe(input, path, field, err)
}

func (p *ConfigPlan) stringField(input *configInput, path []string) configValue {
	field, err := input.doc.stringField(path)
	return p.observe(input, path, field, err)
}

func (p *ConfigPlan) observe(input *configInput, path []string, field configValue, err error) configValue {
	state := field.saved(path, false)
	input.guards[configKey(path)] = fmt.Sprint(state.Present) + state.Digest
	if err != nil {
		p.block(input, path, err)
	}
	return field
}

func (p *ConfigPlan) hasTable(input *configInput, path []string) bool {
	found, err := input.doc.table(path)
	input.guards[configKey(path)+"#table"] = fmt.Sprint(found)
	if err != nil {
		p.block(input, path, err)
	}
	return found
}

func (p *ConfigPlan) block(input *configInput, path []string, err error) {
	text := filepath.Base(input.file.LogicalPath)
	if len(path) != 0 {
		text += " · " + strings.Join(path, ".")
	}
	text += " · " + err.Error()
	if !slices.Contains(p.Blockers, text) {
		p.Blockers = append(p.Blockers, text)
	}
}

func (p *ConfigPlan) change(input *configInput, path []string, before, after configValue, detach bool) {
	beforeSaved, afterSaved := before.saved(path, true), after.saved(path, false)
	if beforeSaved.equal(afterSaved) {
		return
	}
	diff := newConfigChange(input.file.LogicalPath, path, before, after)
	p.Changes = append(p.Changes, diff)
	if beforeSaved.Present && beforeSaved.Literal == "" && !detach {
		p.block(input, path, errors.New("原值可能包含敏感内容，无法安全自动恢复，请手动处理"))
		return
	}
	if !p.next.update(input.file, ConfigFieldRecord{Path: path, Before: beforeSaved, After: afterSaved}, detach) {
		p.block(input, path, errors.New("配置文件的实际路径已变化，请手动核对"))
		return
	}
	edit := configEdit{path: path, after: after}
	if !before.present && after.present && configKey(path) == configKey(subscriptionAddress) && after.literal == p.next.PausedURL.Literal {
		edit.url = p.next.PausedAssignment
	}
	input.edits = append(input.edits, edit)
}

func newConfigChange(path string, key []string, before, after configValue) ConfigChange {
	change := ConfigChange{Path: path, Field: strings.Join(key, "."), Before: displayConfigValue(key, before), After: displayConfigValue(key, after)}
	if isManagedProviderPath(key) && checkRecordedField(key) != nil && before.present {
		change.Before = "（值已隐藏）"
	}
	return change
}

func (p *ConfigPlan) fingerprint() string {
	// 只覆盖路径和受管字段：文件被原样重写或无关段落变化时，预览仍然有效。
	type stamp struct {
		Path   string
		Fields map[string]string
		Edits  []ConfigFieldValue
	}
	files := make([]stamp, 0, len(p.inputs))
	for _, input := range p.inputs {
		x := stamp{Path: input.file.Path, Fields: input.guards}
		for _, edit := range input.edits {
			x.Edits = append(x.Edits, edit.after.saved(edit.path, false))
		}
		files = append(files, x)
	}
	payload, _ := json.Marshal([]any{p.Home, p.Profile, p.opts.Action, p.CurrentProvider, p.TargetProvider, files, p.Blockers, p.Conflicts})
	return configHash(payload)
}

// publicTOML 仅展示受管字段，使用与差异列表相同的脱敏规则。
func (p *ConfigPlan) publicTOML() (map[string]string, error) {
	result := map[string]string{}
	for _, in := range p.inputs {
		if len(in.edits) == 0 {
			continue
		}
		next, err := in.doc.patch(in.edits, in.createTable, in.remove)
		if err != nil {
			return nil, err
		}
		var lines []string
		write := func(path []string) error {
			value, err := next.field(path)
			if err != nil {
				return err
			}
			if !value.present {
				return nil
			}
			shown := displayConfigValue(path, value)
			if strings.HasPrefix(shown, "（") {
				shown = configScalar(shown).literal
			}
			lines = append(lines, path[len(path)-1]+" = "+shown)
			return nil
		}
		if in == p.main {
			if err := write(subscriptionAddress); err != nil {
				return nil, err
			}
		}
		if in == p.selects {
			if len(p.key) > 1 {
				lines = append(lines, "["+strings.Join(p.key[:len(p.key)-1], ".")+"]")
			}
			if err := write(p.key); err != nil {
				return nil, err
			}
		}
		if in == p.main {
			if ok, _ := next.table(p.providerTable()); ok {
				hdr := "[" + strings.Join(p.providerTable(), ".") + "]"
				if in.createTable {
					hdr += " # 新增"
				}
				if len(lines) > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, hdr)
				for _, key := range []string{"name", "base_url", "wire_api", "experimental_bearer_token", "requires_openai_auth", "supports_websockets", "stream_max_retries", "model_catalog_url"} {
					if err := write(configFieldPath(p.providerTable(), key)); err != nil {
						return nil, err
					}
				}
			}
		}
		if (IsManagedProvider(p.TargetProvider) && p.next.DiscoveryFile == in.file.LogicalPath) || slices.ContainsFunc(in.edits, func(e configEdit) bool { return slices.Equal(e.path, discoveryFlag) }) {
			if v, err := next.field(discoveryFlag); err != nil {
				return nil, err
			} else if v.present {
				lines = append(lines, "", "[features]")
				if err := write(discoveryFlag); err != nil {
					return nil, err
				}
			}
		}
		result[in.file.LogicalPath] = strings.Join(lines, "\n")
	}
	return result, nil
}
