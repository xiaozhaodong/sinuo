package clientaccess

import (
	"errors"
	"fmt"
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
	if p.opts.Action == ConfigMaintain && IsManagedProvider(p.CurrentProvider) {
		p.provider = []string{"model_providers", p.CurrentProvider}
	} else if p.TargetProvider == "openai" || p.opts.Action == ConfigMaintain {
		// 切回订阅或维护时继续使用登记过的表，避免认领用户的同名新表。
		p.provider = p.ownedProvider(p.next.find(p.main.file.LogicalPath))
	}
	exists := p.hasTable(p.main, p.providerTable())
	registered, stale := p.managedTableRegistration()
	if stale {
		p.block(p.main, p.providerTable(), errors.New("已注册 provider 的文件身份变化，请手动核对"))
		return
	}
	if registered && !exists || !registered && p.opts.Action == ConfigMaintain {
		p.block(p.main, p.providerTable(), errors.New("未找到已注册的 "+p.providerTable()[1]+" 表"))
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
	switch {
	case !exists:
		p.main.createTable = true
		p.next.register(p.main.file, p.providerTable()[1])
		for _, field := range desired {
			p.change(p.main, configFieldPath(p.providerTable(), field.name), configValue{}, field.value, false)
		}
	case !registered:
		p.planAdoption(desired)
	default:
		p.next.register(p.main.file, p.providerTable()[1])
		p.checkManagedProvider(desired)
	}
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

func (p *ConfigPlan) managedTableRegistration() (registered, stale bool) {
	for _, baseline := range []*ConfigBaseline{p.opts.Baseline, p.opts.SharedBaseline} {
		if baseline == nil || baseline.Home != p.Home {
			continue
		}
		if f := baseline.find(p.main.file.LogicalPath); f != nil && f.ProviderRegistered {
			if !slices.Equal(p.ownedProvider(f), p.providerTable()) {
				continue
			}
			if !f.matches(p.main.file) {
				return false, true
			}
			return true, false
		}
	}
	return false, false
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

func (p *ConfigPlan) providerCompatibility(desired []configProviderField, compareTemplate bool) bool {
	compatible := true
	for _, field := range desired {
		path := configFieldPath(p.providerTable(), field.name)
		current := p.field(p.main, path)
		switch field.name {
		case "name":
			if _, ok := current.value.(string); current.present && !ok {
				p.block(p.main, path, errors.New("provider 名称应为字符串"))
				compatible = false
			}
		case "stream_max_retries":
			if n, ok := current.value.(int64); current.present && (!ok || n < 0) {
				p.block(p.main, path, errors.New("流重试次数应为非负整数"))
				compatible = false
			}
		default:
			if !current.saved(path, false).equal(field.value.saved(path, false)) {
				compatible = false
			}
		}
		if compareTemplate && !current.saved(path, false).equal(field.value.saved(path, false)) {
			p.Changes = append(p.Changes, newConfigChange(p.main.file.LogicalPath, path, current, field.value))
		}
	}
	for _, name := range []string{"env_key", "http_headers", "env_http_headers", "query_params", "auth"} {
		path := configFieldPath(p.providerTable(), name)
		_, exists, err := p.main.doc.lookup(path)
		p.main.guards[configKey(path)+"#override"] = fmt.Sprint(exists)
		if exists || err != nil {
			p.block(p.main, path, errors.New("现有 provider 带有额外的地址或认证覆盖，请手动核对"))
			compatible = false
		}
	}
	return compatible
}

func (p *ConfigPlan) planAdoption(desired []configProviderField) {
	compatible := p.providerCompatibility(desired, !p.opts.AdoptExisting)
	p.CanAdopt = compatible && !p.NeedsMainToken && len(p.Blockers) == 0
	if p.CanAdopt && p.opts.AdoptExisting {
		p.next.register(p.main.file, p.providerTable()[1])
		p.Notes = append(p.Notes, "采用已有 "+p.providerTable()[1]+" 表并保留原字段")
		return
	}
	p.block(p.main, p.providerTable(), errors.New("已有同名 "+p.providerTable()[1]+" 表，须确认采用兼容配置或手动处理"))
}

func (p *ConfigPlan) checkManagedProvider(desired []configProviderField) {
	compatible := p.providerCompatibility(desired, false)
	if p.opts.Action != ConfigMaintain {
		if !compatible {
			if IsManagedProvider(p.TargetProvider) {
				p.block(p.main, p.providerTable(), errors.New("受管 provider 与主端口设置存在差异，请单独预览维护"))
			} else {
				p.Notes = append(p.Notes, p.providerTable()[1]+" 的主端口地址或认证存在差异，下次使用前请预览维护")
			}
		}
		return
	}
	for _, field := range desired {
		path := configFieldPath(p.providerTable(), field.name)
		current := p.field(p.main, path)
		switch field.name {
		case "base_url", "model_catalog_url", "experimental_bearer_token":
			p.change(p.main, path, current, field.value, false)
		case "wire_api", "requires_openai_auth", "supports_websockets":
			if !current.saved(path, false).equal(field.value.saved(path, false)) {
				p.block(p.main, path, errors.New("provider 协议或能力字段已变化，请手动核对"))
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
