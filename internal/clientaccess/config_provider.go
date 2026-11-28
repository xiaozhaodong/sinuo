package clientaccess

import (
	"errors"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"sinuo/internal/codexhistory"
	"sinuo/internal/service"
)

type configProviderField struct {
	name  string
	value configValue
}

func (p *ConfigPlan) planProvider() {
	p.provider = managedProviderTable
	if p.opts.Action == ConfigMaintain && IsManagedProvider(p.CurrentProvider) {
		// 旧版接入仍选用旧名时维护原表，下次切换再改用现用名。
		p.provider = []string{"model_providers", p.CurrentProvider}
	}
	exists := p.hasTable(p.main, p.providerTable())
	// 表被删掉时切换照常重建；只有维护动作需要现成的表。
	if p.opts.Action == ConfigMaintain && !exists {
		p.block(p.main, p.providerTable(), errors.New("未找到 "+p.providerTable()[1]+" 表"))
		return
	}
	if p.opts.MainPort < 1 || p.opts.MainPort > 65535 {
		p.block(p.main, p.providerTable(), errors.New("主端口无效"))
		return
	}
	baseURL := "http://127.0.0.1:" + strconv.Itoa(p.opts.MainPort) + "/v1"
	desired := []configProviderField{
		{"name", configScalar("OpenAI")},
		{"base_url", configScalar(baseURL)},
		{"wire_api", configScalar("responses")},
		{"experimental_bearer_token", configValue{}},
		{"requires_openai_auth", configScalar(true)},
		{"supports_websockets", configScalar(false)},
		{"stream_max_retries", configScalar(int64(20))},
		{"model_catalog_url", configScalar(baseURL + "/models")},
	}
	if !exists {
		p.applyLocalTemplate(desired)
	}
	if p.opts.MainBearerToken != "" && !validMainBearer(p.opts.MainBearerToken) ||
		p.opts.RequireMainAuth && p.opts.MainBearerToken == "" {
		p.NeedsMainToken = true
		p.block(p.main, configFieldPath(p.providerTable(), "experimental_bearer_token"), errors.New("主端口访问令牌待用户确认"))
	}
	if validMainBearer(p.opts.MainBearerToken) {
		desired[3].value = configScalar(p.opts.MainBearerToken)
	}
	p.next.register(p.main.file, p.providerTable()[1])
	if exists {
		p.overwriteProvider(desired)
		return
	}
	p.main.createTable = true
	for _, field := range desired {
		p.change(p.main, configFieldPath(p.providerTable(), field.name), configValue{}, field.value, false)
	}
}

func (p *ConfigPlan) applyLocalTemplate(desired []configProviderField) {
	if !p.hasTable(p.main, localProviderTable) {
		return
	}
	for i, dst := range desired {
		switch dst.name {
		case "name":
			path := configFieldPath(localProviderTable, dst.name)
			if name := p.stringField(p.main, path); name.present && name.stringValue() != "" {
				desired[i].value = configScalar(name.stringValue())
			}
		case "stream_max_retries":
			path := configFieldPath(localProviderTable, dst.name)
			current := p.field(p.main, path)
			if n, ok := current.value.(int64); ok && n >= 0 {
				desired[i].value = configScalar(n)
			} else if current.present {
				p.block(p.main, path, errors.New("流重试次数应为非负整数"))
			}
		}
	}
}

func (p *ConfigPlan) planSubscriptionURL() {
	before := p.stringField(p.main, subscriptionAddress)
	if !before.present && p.next.PausedURL.Present {
		saved, err := p.next.PausedURL.restore(subscriptionAddress)
		if err != nil {
			p.block(p.main, subscriptionAddress, err)
			return
		}
		p.change(p.main, subscriptionAddress, before, saved, false)
		p.next.PausedURL = ConfigFieldValue{}
		p.next.PausedAssignment = nil
		return
	}
	if p.verifiesSubscriptionURL(before.stringValue()) {
		return
	}
	if !p.verifiesSubscriptionURL(p.opts.SubscriptionURL) {
		p.NeedsSecret = true
		p.block(p.main, subscriptionAddress, errors.New("需要能通过当前订阅入口校验的接入地址"))
		return
	}
	if before.present {
		p.CanCorrectURL = true
	}
	if before.present && !p.opts.AllowURLReplacement {
		p.block(p.main, subscriptionAddress, errors.New("已配置 openai_base_url，请确认替换为本机订阅地址"))
		p.Changes = append(p.Changes, newConfigChange(p.main.file.LogicalPath, subscriptionAddress, before, configScalar(p.opts.SubscriptionURL)))
		return
	}
	p.change(p.main, subscriptionAddress, before, configScalar(p.opts.SubscriptionURL), false)
}

func (p *ConfigPlan) verifiesSubscriptionURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(raw, "#") || u.RawPath != "" || p.opts.VerifySubscriptionURL == nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() || u.Port() == "" {
		return false
	}
	key, prefix := strings.CutPrefix(u.Path, service.CodexSubscriptionProxyCapabilityPrefix)
	key, suffix := strings.CutSuffix(key, service.CodexSubscriptionProxyCapabilitySuffix)
	return prefix && suffix && key != "" && !strings.Contains(key, "/") && p.opts.VerifySubscriptionURL(raw)
}

// overwriteProvider 把已有 sinuo 表整段改写成主端口配置：受管字段写成期望值，其余键删除。
// 没有提供新令牌时保留表内已有的入口令牌。
func (p *ConfigPlan) overwriteProvider(desired []configProviderField) {
	keys, clean := p.providerKeys()
	want := make(map[string]bool, len(desired))
	for _, field := range desired {
		want[field.name] = true
		path := configFieldPath(p.providerTable(), field.name)
		current := p.field(p.main, path)
		if field.name == "experimental_bearer_token" && !field.value.present && current.present && p.opts.Action != ConfigMaintain {
			continue
		}
		p.change(p.main, path, current, field.value, true)
	}
	for _, key := range keys {
		if !want[key] {
			path := configFieldPath(p.providerTable(), key)
			p.change(p.main, path, p.field(p.main, path), configValue{}, true)
		}
	}
	if !clean {
		p.Notes = append(p.Notes, p.providerTable()[1]+" 表下的子表未改动")
	}
}

// providerKeys 列出 sinuo 表里能按行删除的直接键；clean 为 false 表示还有子表等写法。
func (p *ConfigPlan) providerKeys() (keys []string, clean bool) {
	value, _, _ := p.main.doc.lookup(p.providerTable())
	table, _ := value.(map[string]any)
	clean = true
	for _, key := range slices.Sorted(maps.Keys(table)) {
		if _, ok := p.main.doc.fields[configKey(configFieldPath(p.providerTable(), key))]; ok {
			keys = append(keys, key)
		} else {
			clean = false
		}
	}
	return keys, clean
}

// ownedProvider 返回基线登记、由 Sinuo 写入的 provider 表；没有登记或无法确认时返回 nil。
// 旧记录优先按受管字段确定表名；缺少字段且存在 sinuo1 表时无法确认归属。
// 不能按现用名推断，否则会把用户自己建的同名表当成 Sinuo 的表删掉。
func (p *ConfigPlan) ownedProvider(f *ConfigBaselineFile) []string {
	if f == nil || !f.ProviderRegistered {
		return nil
	}
	name := f.ProviderName
	if name == "" {
		name = legacyTableName(f.Fields)
	}
	if name == "" {
		if p.hasTable(p.main, []string{"model_providers", "sinuo1"}) {
			return nil
		}
		name = codexhistory.LegacyManagedProviders[0]
	}
	if !IsManagedProvider(name) {
		return nil
	}
	return []string{"model_providers", name}
}

// planDropProvider 切回订阅入口时整段删除 Sinuo 登记的 sinuo 表；同一配置根的其他 profile 仍登记时保留。
func (p *ConfigPlan) planDropProvider() {
	f := p.next.find(p.main.file.LogicalPath)
	owned := p.ownedProvider(f)
	if owned == nil {
		return
	}
	p.provider = owned
	if !p.hasTable(p.main, p.providerTable()) {
		f.ProviderTable, f.ProviderRegistered, f.ProviderName = nil, false, ""
		return
	}
	if b := p.opts.SharedBaseline; b != nil && b.Home == p.Home {
		if other := b.find(p.main.file.LogicalPath); other != nil && other.ProviderRegistered && other.Path == p.main.file.Path {
			p.Notes = append(p.Notes, "同一配置根的其他 profile 仍在使用 "+p.providerTable()[1]+" 表，暂不删除")
			// 本 profile 不再使用，清掉登记，由最后一个切回的 profile 删表。
			f.ProviderTable, f.ProviderRegistered, f.ProviderName = nil, false, ""
			return
		}
	}
	// 基线只记得 Sinuo 写入的引用。用户复制的 profile、丢失登记的旧接入也可能选用 sinuo，按实际配置再核对一次。
	// 无法确认时同样保留：多留一张表只是多几行配置，删掉在用的表会让该 profile 无法启动。
	if reason, err := p.otherProviderUser(); err != nil || reason != "" {
		if err != nil {
			reason = err.Error()
		}
		p.Notes = append(p.Notes, reason+"，保留 "+p.providerTable()[1]+" 表，不再使用时请手动删除")
		f.ProviderTable, f.ProviderRegistered, f.ProviderName = nil, false, ""
		return
	}
	keys, clean := p.providerKeys()
	if !clean {
		p.Notes = append(p.Notes, p.providerTable()[1]+" 表下有子表，保留整张表，请手动删除")
		return
	}
	for _, key := range keys {
		path := configFieldPath(p.providerTable(), key)
		p.change(p.main, path, p.field(p.main, path), configValue{}, true)
	}
	space := f.ProviderTable
	if space == nil {
		space = &tableSpacing{Before: 1, After: 1}
	}
	p.main.remove.Provider, p.main.remove.ProviderName = space, owned[1]
	f.ProviderTable, f.ProviderRegistered, f.ProviderName = nil, false, ""
}

// otherProviderUser 核对本次变更后，除当前 profile 外是否仍有配置选用 sinuo。
// 未写 model_provider 的 profile 继承顶层选择。独立文件优先于同名旧式表。
func (p *ConfigPlan) otherProviderUser() (string, error) {
	name := p.providerTable()[1]
	unknown := errors.New("无法确认其他 profile 是否仍选用 " + name)
	root, ok := p.selectedRoot()
	if !ok {
		return "", unknown
	}
	if root == name {
		return "顶层配置仍选用 " + name, nil
	}
	profiles, paths, ok := p.profilePaths()
	if !ok {
		return "", unknown
	}
	for _, profile := range slices.Sorted(maps.Keys(paths)) {
		if profile == p.Profile {
			continue
		}
		settings, ok := profileSettings(profiles, paths, profile)
		if !ok {
			return "", unknown
		}
		provider := root
		if v, exists := settings["model_provider"]; exists {
			if provider, ok = v.(string); !ok {
				return "", unknown
			}
		}
		if provider == name {
			return "profile " + profile + " 仍选用 " + name, nil
		}
	}
	return "", nil
}

// restoreDiscovery 切回订阅入口时把 api_key_model_discovery 恢复成接入前的状态，
// [features] 表是 Sinuo 新建的就整张删除。其他 profile 仍在用主端口，或用户自己改过时保持现状。
func (p *ConfigPlan) restoreDiscovery() {
	logical := p.next.DiscoveryFile
	if logical == "" {
		return
	}
	p.next.DiscoveryFile = ""
	i := slices.IndexFunc(p.inputs, func(in *configInput) bool { return in.file.LogicalPath == logical })
	if i < 0 {
		return
	}
	input := p.inputs[i]
	f := p.next.file(input.file)
	isFlag := func(rec ConfigFieldRecord) bool { return slices.Equal(rec.Path, discoveryFlag) }
	k := slices.IndexFunc(f.Fields, isFlag)
	if k < 0 {
		return
	}
	rec := f.Fields[k]
	current := p.field(input, discoveryFlag)
	if p.opts.discoveryPeer != nil || !current.saved(discoveryFlag, false).equal(rec.After) {
		f.Fields = slices.DeleteFunc(f.Fields, isFlag)
		if p.opts.discoveryPeer != nil {
			p.Notes = append(p.Notes, "其他 profile 仍在使用主端口，保留 api_key_model_discovery")
		}
		return
	}
	original, err := rec.Before.restore(discoveryFlag)
	if err != nil {
		p.block(input, discoveryFlag, err)
		return
	}
	if !rec.Before.Present && f.FeatureTable != nil {
		input.remove.Features = f.FeatureTable
		f.FeatureTable = nil
	}
	p.change(input, discoveryFlag, current, original, true)
	f.Fields = slices.DeleteFunc(f.Fields, isFlag)
}
