package clientaccess

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func isSubscriptionAddress(rec ConfigFieldRecord) bool {
	return slices.Equal(rec.Path, subscriptionAddress)
}

// 停订时仍保留地址供续订。仍接入同一主配置的 profile 能接手该字段。
func (s *state) sharedURLPeer(owner *ConfigBaseline) *ConfigBaselineFile {
	if owner == nil {
		return nil
	}
	source := owner.find(filepath.Join(owner.Home, "config.toml"))
	if source == nil || !slices.ContainsFunc(source.Fields, isSubscriptionAddress) {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(s.Baselines)) {
		b := s.Baselines[key]
		if b == nil || !b.Attached || b.Home != owner.Home || b.Profile == owner.Profile {
			continue
		}
		f := b.find(source.LogicalPath)
		if f != nil && f.Path == source.Path {
			return f
		}
	}
	return nil
}

func (s *state) transferSharedURL(owner *ConfigBaseline) {
	peer := s.sharedURLPeer(owner)
	if peer == nil {
		return
	}
	source := owner.find(filepath.Join(owner.Home, "config.toml"))
	i := slices.IndexFunc(source.Fields, isSubscriptionAddress)
	if !slices.ContainsFunc(peer.Fields, isSubscriptionAddress) {
		peer.Fields = append(peer.Fields, source.Fields[i])
	}
	source.Fields = slices.Delete(source.Fields, i, i+1)
}

func (p *ConfigPlan) sharedURLReason(rec ConfigFieldRecord) (string, error) {
	peer := p.opts.sharedURLPeer
	if peer == nil {
		return p.otherSubscriptionUser()
	}
	for _, other := range peer.Fields {
		if isSubscriptionAddress(other) && (!other.Before.equal(rec.Before) || !other.After.equal(rec.After)) {
			return "", errors.New("其他 profile 的地址恢复记录不同，请核对原值")
		}
	}
	return "还有已接入的 profile", nil
}

// 在解除后的 provider 选择下核对未登记的使用者。独立文件优先于同名旧式表。
func (p *ConfigPlan) otherSubscriptionUser() (string, error) {
	unknown := errors.New("无法确认其他 profile 是否依赖顶层订阅地址，请核对配置后重新预览")
	root, ok := p.selectedRoot()
	if !ok {
		return "", unknown
	}
	defaultProfile, _ := p.main.doc.values["profile"].(string)
	if p.Profile != "" && defaultProfile == "" && selectsOpenAI(root) {
		return "默认配置仍使用顶层订阅地址", nil
	}

	profiles, paths, ok := p.profilePaths()
	if !ok {
		return "", unknown
	}
	if _, found := paths[defaultProfile]; defaultProfile != "" && defaultProfile != p.Profile && !found && selectsOpenAI(root) {
		// 默认选中的 profile 缺失时，Codex 回退到主配置。
		return "默认配置仍使用顶层订阅地址", nil
	}
	for _, name := range slices.Sorted(maps.Keys(paths)) {
		if name == p.Profile {
			continue
		}
		settings, ok := profileSettings(profiles, paths, name)
		if !ok {
			return "", unknown
		}
		if _, ownURL := settings["openai_base_url"]; ownURL {
			continue
		}
		provider := root
		if v, exists := settings["model_provider"]; exists {
			if provider, ok = v.(string); !ok {
				return "", unknown
			}
		}
		if selectsOpenAI(provider) {
			return "其他 profile 仍使用顶层订阅地址", nil
		}
	}
	return "", nil
}

// selectedRoot 返回本次变更后顶层的 provider 选择，未写时为空串。字段类型不对时 ok 为 false。
func (p *ConfigPlan) selectedRoot() (root string, ok bool) {
	main := p.main.doc.values
	root, ok = main["model_provider"].(string)
	if _, exists := main["model_provider"]; exists && !ok {
		return "", false
	}
	if p.selects == p.main && slices.Equal(p.key, mainSelection) {
		root = p.TargetProvider
	}
	return root, true
}

// profilePaths 列出全部 profile 名：目录中实际存在独立文件时映射到其路径，否则为空串表示旧式表。
func (p *ConfigPlan) profilePaths() (profiles map[string]any, paths map[string]string, ok bool) {
	main := p.main.doc.values
	profiles, ok = main["profiles"].(map[string]any)
	if _, exists := main["profiles"]; exists && !ok {
		return nil, nil, false
	}
	// 仅在目录中实际发现文件时使用其路径，旧式表名只作 TOML 键。
	entries, err := os.ReadDir(p.Home)
	if err != nil {
		return nil, nil, false
	}
	paths = make(map[string]string, len(profiles))
	for name := range profiles {
		paths[name] = ""
	}
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".config.toml"); ok && name != "" {
			paths[name] = filepath.Join(p.Home, entry.Name())
		}
	}
	return profiles, paths, true
}

// profileSettings 读取某个 profile 的生效设置，独立文件优先于同名旧式表。读不到或结构不对时 ok 为 false。
func profileSettings(profiles map[string]any, paths map[string]string, name string) (map[string]any, bool) {
	if path := paths[name]; path != "" {
		overlay, err := readConfigInput(path)
		if err != nil || overlay.file.Identity == "" {
			return nil, false
		}
		return overlay.doc.values, true
	}
	settings, ok := profiles[name].(map[string]any)
	return settings, ok
}

func selectsOpenAI(provider string) bool {
	return strings.TrimSpace(provider) == "" || provider == "openai"
}
