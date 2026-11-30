package clientaccess

import (
	"errors"
	"maps"
	"slices"
)

type ConfigBaseline struct {
	DiscoveryFile        string               `json:"discoveryFile,omitempty"`
	PausedAssignment     *urlAssignment       `json:"pausedAssignment,omitempty"`
	PausedURL            ConfigFieldValue     `json:"pausedUrl,omitzero"`
	Home                 string               `json:"home"`
	Profile              string               `json:"profile"`
	Attached             bool                 `json:"attached"`
	ImplicitSubscription bool                 `json:"implicitSubscription"`
	Files                []ConfigBaselineFile `json:"files"`
}

type ConfigBaselineFile struct {
	FeatureTable       *tableSpacing       `json:"featureTable,omitempty"`
	ProviderTable      *tableSpacing       `json:"providerTable,omitempty"`
	LogicalPath        string              `json:"logicalPath"`
	Path               string              `json:"path"`
	Identity           string              `json:"identity"`
	ProviderName       string              `json:"providerName,omitempty"`
	ProviderRegistered bool                `json:"providerRegistered,omitempty"`
	Fields             []ConfigFieldRecord `json:"fields"`
}

func (b *ConfigBaseline) clone() *ConfigBaseline {
	if b == nil {
		return nil
	}
	next := *b
	next.Files = slices.Clone(b.Files)
	for i := range next.Files {
		next.Files[i].Fields = slices.Clone(b.Files[i].Fields)
		for j := range next.Files[i].Fields {
			next.Files[i].Fields[j].Path = slices.Clone(b.Files[i].Fields[j].Path)
		}
	}
	return &next
}

func (b *ConfigBaseline) find(logicalPath string) *ConfigBaselineFile {
	for i := range b.Files {
		if b.Files[i].LogicalPath == logicalPath {
			return &b.Files[i]
		}
	}
	return nil
}

// 只按实际路径认定同一个配置文件。Codex 或用户原样重写、改动无关段落都很常见，不影响接入记录。
// Identity 仅作记录保留，兼容旧版私有数据。
func (f *ConfigBaselineFile) matches(file configFile) bool {
	return f.Path == file.Path
}

func (b *ConfigBaseline) file(file configFile) *ConfigBaselineFile {
	f := b.find(file.LogicalPath)
	if f == nil {
		b.Files = append(b.Files, ConfigBaselineFile{LogicalPath: file.LogicalPath, Path: file.Path, Identity: file.Identity})
		return &b.Files[len(b.Files)-1]
	}
	// 配置文件换了实际位置时跟随新路径，不再拦截。
	f.Path, f.Identity = file.Path, file.Identity
	return f
}

func (b *ConfigBaseline) register(file configFile, name string) {
	if f := b.file(file); f != nil {
		f.ProviderRegistered = true
		f.ProviderName = name
	}
}

func (b *ConfigBaseline) update(file configFile, rec ConfigFieldRecord, detach bool) bool {
	f := b.file(file)
	if f == nil {
		return false
	}
	index := slices.IndexFunc(f.Fields, func(existing ConfigFieldRecord) bool { return slices.Equal(rec.Path, existing.Path) })
	if index < 0 {
		f.Fields = append(f.Fields, rec)
		return true
	}
	if detach {
		f.Fields = slices.Delete(f.Fields, index, index+1)
		return true
	}
	if !f.Fields[index].After.equal(rec.Before) {
		// 受管值在两次切换之间被外部改过：以当前值作为新的原值，照常切换。
		f.Fields[index] = rec
		return true
	}
	f.Fields[index].After = rec.After
	return true
}

// recordManagedField 确保受管 provider 表的当前字段状态（包括预期缺失字段）被基线记录，
// 不删除也不覆盖已有原值。
func (b *ConfigBaseline) recordManagedField(file configFile, path []string, val configValue) {
	f := b.file(file)
	if f == nil {
		return
	}
	after := val.saved(path, false)
	index := slices.IndexFunc(f.Fields, func(existing ConfigFieldRecord) bool { return slices.Equal(path, existing.Path) })
	if index >= 0 {
		f.Fields[index].After = after
		return
	}
	f.Fields = append(f.Fields, ConfigFieldRecord{
		Path:   slices.Clone(path),
		Before: val.saved(path, true),
		After:  after,
	})
}

// WithFileRecords 投影原子替换后的文件身份。records 应按写入顺序传入。
func (b *ConfigBaseline) WithFileRecords(records []ConfigFileRecord) *ConfigBaseline {
	next := b.clone()
	if next == nil {
		return nil
	}
	for _, record := range records {
		f := next.find(record.LogicalPath)
		if f != nil && f.Path == record.Path {
			f.Identity = record.AfterIdentity
		}
	}
	return next
}

// NextBaseline 可在写文件前保存，接收准备替换时已取得新身份的记录。
func (p *ConfigPlan) NextBaseline(records []ConfigFileRecord) *ConfigBaseline {
	return p.next.WithFileRecords(records)
}

type configDetachField struct {
	input *configInput
	rec   ConfigFieldRecord
}

func (p *ConfigPlan) planDetach() {
	p.TargetProvider = p.CurrentProvider
	if p.opts.Baseline == nil {
		p.Blockers = append(p.Blockers, "该 Codex 配置没有接入基线")
		return
	}
	var selectionBlocked bool
	var related []configDetachField
	for _, file := range p.opts.Baseline.Files {
		i := slices.IndexFunc(p.inputs, func(input *configInput) bool { return input.file.LogicalPath == file.LogicalPath })
		for _, rec := range file.Fields {
			if !slices.Equal(rec.Path, subscriptionAddress) && !slices.Equal(rec.Path, discoveryFlag) && !isConfigSelection(rec.Path) {
				continue
			}
			if i < 0 || !file.matches(p.inputs[i].file) {
				p.Conflicts = append(p.Conflicts, configConflict(file.LogicalPath, rec.Path, "配置文件路径或作用域已变化"))
				selectionBlocked = selectionBlocked || isConfigSelection(rec.Path)
				continue
			}
			input := p.inputs[i]
			if slices.Equal(rec.Path, discoveryFlag) || slices.Equal(rec.Path, subscriptionAddress) {
				related = append(related, configDetachField{input, rec})
				continue
			}
			if input != p.selects || !slices.Equal(rec.Path, p.key) {
				p.Conflicts = append(p.Conflicts, configConflict(input.file.LogicalPath, rec.Path, "当前生效配置层已变化"))
				selectionBlocked = true
			} else if !p.detachField(input, rec) {
				selectionBlocked = true
			}
		}
	}
	for _, entry := range related {
		if selectionBlocked {
			p.Conflicts = append(p.Conflicts, configConflict(entry.input.file.LogicalPath, entry.rec.Path, "provider 选择冲突，保留关联字段"))
			continue
		}
		if slices.Equal(entry.rec.Path, discoveryFlag) {
			if p.opts.discoveryPeer == nil && p.detachField(entry.input, entry.rec) && !entry.rec.Before.Present {
				f := p.next.find(entry.input.file.LogicalPath)
				entry.input.remove.Features = f.FeatureTable
				f.FeatureTable = nil
			}
		} else {
			p.detachField(entry.input, entry.rec)
		}
	}
	p.next.Attached = len(p.Conflicts) != 0
	if name := p.existingManagedTable(); name != "" {
		p.provider = []string{"model_providers", name}
		p.Notes = append(p.Notes, "保留 "+name+" 表供已有会话使用，已有入口令牌继续留在该表内")
	}
}

func (p *ConfigPlan) detachField(input *configInput, rec ConfigFieldRecord) bool {
	current, err := input.doc.field(rec.Path)
	p.observe(input, rec.Path, current, nil)
	value := current.saved(rec.Path, false)
	switch {
	case err != nil:
		p.Conflicts = append(p.Conflicts, configConflict(input.file.LogicalPath, rec.Path, err.Error()))
	case rec.Before.equal(value):
		p.next.update(input.file, rec, true)
		return true
	case rec.After.equal(value):
		if isSubscriptionAddress(rec) {
			reason, err := p.sharedURLReason(rec)
			if err != nil {
				p.Conflicts = append(p.Conflicts, configConflict(input.file.LogicalPath, rec.Path, err.Error()))
				return false
			}
			if reason != "" {
				p.Notes = append(p.Notes, reason+"，保留共用的 openai_base_url")
				if p.opts.sharedURLPeer == nil {
					p.next.update(input.file, rec, true)
				} else {
					// 批次提交时交接字段基线。确认前也要核对是否仍有接手者。
					input.guards["openai_base_url#shared"] = "managed"
				}
				return true
			}
		}
		original, err := rec.Before.restore(rec.Path)
		if err != nil {
			p.Conflicts = append(p.Conflicts, configConflict(input.file.LogicalPath, rec.Path, err.Error()))
			return false
		}
		if isConfigSelection(rec.Path) {
			p.TargetProvider = p.effectiveProvider(original)
		}
		p.change(input, rec.Path, current, original, true)
		return true
	default:
		p.Conflicts = append(p.Conflicts, configConflict(input.file.LogicalPath, rec.Path, "字段已由用户修改"))
	}
	return false
}

func configConflict(path string, field []string, reason string) ConfigChange {
	report := newConfigChange(path, field, configValue{}, configValue{})
	report.Before = reason
	report.After = "保留当前字段"
	return report
}

func isConfigSelection(path []string) bool {
	return slices.Equal(path, mainSelection) || len(path) == 3 && path[0] == "profiles" && path[2] == "model_provider"
}

func checkRecordedField(path []string) error {
	if slices.Equal(path, subscriptionAddress) || slices.Equal(path, discoveryFlag) || isConfigSelection(path) {
		return nil
	}
	if isManagedProviderPath(path) &&
		slices.Contains([]string{"name", "base_url", "wire_api", "experimental_bearer_token", "requires_openai_auth", "supports_websockets", "stream_max_retries", "model_catalog_url"}, path[2]) {
		return nil
	}
	return errors.New("私有记录包含未知的配置字段")
}

// 顶层功能键由最后一个使用同一配置文件的主端口接入负责恢复。
func (s *state) discoveryPeer(owner *ConfigBaseline) *ConfigBaselineFile {
	if owner == nil || owner.DiscoveryFile == "" {
		return nil
	}
	source := owner.find(owner.DiscoveryFile)
	if source == nil {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(s.Baselines)) {
		b := s.Baselines[key]
		if b == nil || !b.Attached || b.Profile == owner.Profile || b.Home != owner.Home || b.DiscoveryFile != owner.DiscoveryFile {
			continue
		}
		if f := b.find(owner.DiscoveryFile); f != nil && f.Path == source.Path {
			return f
		}
	}
	return nil
}
func (s *state) transferDiscovery(owner *ConfigBaseline) {
	peer := s.discoveryPeer(owner)
	if peer == nil {
		return
	}
	source := owner.find(owner.DiscoveryFile)
	isFlag := func(f ConfigFieldRecord) bool { return slices.Equal(f.Path, discoveryFlag) }
	if i := slices.IndexFunc(source.Fields, isFlag); i >= 0 && !slices.ContainsFunc(peer.Fields, isFlag) {
		peer.Fields = append(peer.Fields, source.Fields[i])
		peer.FeatureTable = source.FeatureTable
		source.Fields = slices.Delete(source.Fields, i, i+1)
		source.FeatureTable = nil
	}
}
