package clientaccess

import (
	"errors"
	"slices"
)

type ConfigBaseline struct {
	PausedAssignment     *urlAssignment       `json:"pausedAssignment,omitempty"`
	PausedURL            ConfigFieldValue     `json:"pausedUrl,omitzero"`
	Home                 string               `json:"home"`
	Profile              string               `json:"profile"`
	Attached             bool                 `json:"attached"`
	ImplicitSubscription bool                 `json:"implicitSubscription"`
	Files                []ConfigBaselineFile `json:"files"`
}

type ConfigBaselineFile struct {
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

func (f *ConfigBaselineFile) matches(file configFile) bool {
	return f.Path == file.Path && f.Identity == file.Identity
}

func (b *ConfigBaseline) file(file configFile) *ConfigBaselineFile {
	f := b.find(file.LogicalPath)
	if f == nil {
		b.Files = append(b.Files, ConfigBaselineFile{LogicalPath: file.LogicalPath, Path: file.Path, Identity: file.Identity})
		return &b.Files[len(b.Files)-1]
	}
	if !f.matches(file) {
		return nil
	}
	return f
}

func (b *ConfigBaseline) register(file configFile) {
	if f := b.file(file); f != nil {
		f.ProviderRegistered = true
		f.ProviderName = managedProviderTable[1]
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
		return false
	}
	f.Fields[index].After = rec.After
	return true
}

// WithFileRecords 投影原子替换后的文件身份。records 应按写入顺序传入。
func (b *ConfigBaseline) WithFileRecords(records []ConfigFileRecord) *ConfigBaseline {
	next := b.clone()
	if next == nil {
		return nil
	}
	for _, record := range records {
		f := next.find(record.LogicalPath)
		if f != nil && f.Path == record.Path && f.Identity == record.BeforeIdentity {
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
	var addresses []configDetachField
	for _, file := range p.opts.Baseline.Files {
		i := slices.IndexFunc(p.inputs, func(input *configInput) bool { return input.file.LogicalPath == file.LogicalPath })
		for _, rec := range file.Fields {
			if !slices.Equal(rec.Path, subscriptionAddress) && !isConfigSelection(rec.Path) {
				continue
			}
			if i < 0 || !file.matches(p.inputs[i].file) {
				p.Conflicts = append(p.Conflicts, configConflict(file.LogicalPath, rec.Path, "文件身份或作用域已变化"))
				selectionBlocked = selectionBlocked || isConfigSelection(rec.Path)
				continue
			}
			input := p.inputs[i]
			if slices.Equal(rec.Path, subscriptionAddress) {
				addresses = append(addresses, configDetachField{input, rec})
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
	for _, entry := range addresses {
		if selectionBlocked {
			p.Conflicts = append(p.Conflicts, configConflict(entry.input.file.LogicalPath, entry.rec.Path, "provider 选择冲突，保留关联地址"))
			continue
		}
		p.detachField(entry.input, entry.rec)
	}
	p.next.Attached = len(p.Conflicts) != 0
	if _, exists, _ := p.main.doc.lookup(managedProviderTable); exists {
		p.Notes = append(p.Notes, "保留 sinuo 表供已有会话使用，已有入口令牌继续留在该表内")
	}
}

func (p *ConfigPlan) detachField(input *configInput, rec ConfigFieldRecord) bool {
	current, err := input.doc.stringField(rec.Path)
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
	if slices.Equal(path, subscriptionAddress) || isConfigSelection(path) {
		return nil
	}
	if len(path) == 3 && (slices.Equal(path[:2], managedProviderTable) || path[0] == "model_providers" && path[1] == "sinuo1") &&
		slices.Contains([]string{"name", "base_url", "wire_api", "experimental_bearer_token", "requires_openai_auth", "supports_websockets", "stream_max_retries", "model_catalog_url"}, path[2]) {
		return nil
	}
	return errors.New("私有记录包含未知的配置字段")
}
