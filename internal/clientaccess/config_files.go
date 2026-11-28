package clientaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"sinuo/internal/codexhistory"
)

type configFile struct {
	LogicalPath, Path, Identity, Digest string
	Mode                                os.FileMode
}

// ConfigFileRecord 描述一份待原子替换的配置文件，记录先于实际写入。
type ConfigFileRecord struct {
	LogicalPath    string              `json:"logicalPath"`
	Path           string              `json:"path"`
	BeforeIdentity string              `json:"beforeIdentity"`
	AfterIdentity  string              `json:"afterIdentity"`
	BeforeHash     string              `json:"beforeHash"`
	AfterHash      string              `json:"afterHash"`
	Fields         []ConfigFieldRecord `json:"fields"`
	Tables         configTables        `json:"tables,omitzero"`
	CreatedTable   bool                `json:"createdTable,omitempty"`
	Undo           bool                `json:"undo,omitempty"`
}

func (r ConfigFileRecord) removableTables(selectionConflict bool) configTables {
	t := r.Tables
	if selectionConflict {
		t.Provider = nil
	} else if t.Provider == nil && r.CreatedTable {
		t.Provider = &tableSpacing{}
	}
	if t.Provider != nil && t.ProviderName == "" {
		t.ProviderName = legacyTableName(r.Fields)
		if t.ProviderName == "" {
			// 无法确定旧批次创建了哪张表，保留表头。
			t.Provider = nil
		}
	}
	return t
}

type ConfigApplyOptions struct {
	// 接入事务已持久保存整份配置，由外层统一补偿部分写入。
	snapshotBacked bool
	Guard          func() error
	BeforeWrite    func(ConfigFileRecord) error
}

type ConfigResult struct {
	Baseline  *ConfigBaseline    `json:"baseline,omitempty"`
	Files     []ConfigFileRecord `json:"files,omitempty"`
	Conflicts []ConfigChange     `json:"conflicts,omitempty"`
	Pending   bool               `json:"pending"`
}

func readConfigInput(logical string) (*configInput, error) {
	file, raw, err := readConfigFile(logical)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", logical, err)
	}
	doc, err := parseConfigDoc(raw)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", logical, err)
	}
	return &configInput{file: file, doc: doc, guards: make(map[string]string)}, nil
}

func readConfigFile(logical string) (configFile, []byte, error) {
	out := configFile{LogicalPath: logical, Mode: configDefaultMode, Digest: configHash(nil)}
	_, err := os.Lstat(logical)
	if errors.Is(err, os.ErrNotExist) {
		dir, dirErr := filepath.EvalSymlinks(filepath.Dir(logical))
		if dirErr != nil {
			return out, nil, dirErr
		}
		out.Path = filepath.Join(dir, filepath.Base(logical))
		return out, nil, nil
	}
	if err != nil {
		return out, nil, err
	}
	out.Path, err = filepath.EvalSymlinks(logical)
	if err != nil {
		return out, nil, err
	}
	expected, err := os.Stat(out.Path)
	if err != nil {
		return out, nil, err
	}
	if !expected.Mode().IsRegular() {
		return out, nil, errors.New("目标不是普通文件")
	}
	f, err := os.OpenFile(out.Path, os.O_RDONLY|configOpenFlags, 0)
	if err != nil {
		return out, nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return out, nil, err
	}
	if !os.SameFile(expected, opened) {
		return out, nil, errors.New("目标文件在打开时已变化")
	}
	identity, err := codexhistory.FileIdentity(out.Path)
	if err != nil {
		return out, nil, err
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return out, nil, err
	}
	current, err := os.Stat(logical)
	if err != nil {
		return out, nil, err
	}
	resolved, err := filepath.EvalSymlinks(logical)
	if err != nil {
		return out, nil, err
	}
	if resolved != out.Path || !os.SameFile(current, opened) ||
		current.Size() != opened.Size() || current.ModTime() != opened.ModTime() {
		return out, nil, errors.New("目标文件在读取时已变化")
	}
	out.Identity, out.Digest, out.Mode = identity, configHash(raw), opened.Mode().Perm()
	return out, raw, nil
}

func (p *ConfigPlan) refreshed() (*ConfigPlan, error) {
	current, err := PlanConfig(p.opts)
	if err != nil {
		return nil, err
	}
	if current.Fingerprint != p.Fingerprint {
		return nil, errors.New("配置身份或受管字段已变化，请重新预览")
	}
	if len(current.Blockers) != 0 {
		return nil, errors.New(current.Blockers[0])
	}
	return current, nil
}

func (p *ConfigPlan) Validate() error {
	_, err := p.refreshed()
	return err
}

func (p *ConfigPlan) Apply(ctx context.Context, opts ConfigApplyOptions) (ConfigResult, error) {
	p, err := p.refreshed()
	if err != nil {
		return ConfigResult{}, err
	}
	if err := checkConfigApply(ctx, opts); err != nil {
		return ConfigResult{}, err
	}
	result := ConfigResult{Conflicts: p.Conflicts}
	var forward []ConfigFileRecord
	forwardOpts := opts
	forwardOpts.BeforeWrite = func(record ConfigFileRecord) error {
		if opts.BeforeWrite != nil {
			if err := opts.BeforeWrite(record); err != nil {
				return err
			}
		}
		forward = append(forward, record)
		return nil
	}
	expected := make([]configFile, 0, len(p.inputs))
	for _, input := range p.inputs {
		expected = append(expected, input.file)
	}
	for i, input := range p.inputs {
		if len(input.edits) == 0 {
			continue
		}
		err = p.applyInput(ctx, forwardOpts, input, expected, i, &result)
		if err != nil {
			if opts.snapshotBacked || len(result.Files) == 0 {
				return result, err
			}
			recovery, undoErr := recoverConfig(context.WithoutCancel(ctx), forward, opts, p.originalFields(), true)
			result.Files = append(result.Files, recovery.Files...)
			result.Conflicts = append(result.Conflicts, recovery.Conflicts...)
			result.Pending = recovery.Pending
			return result, errors.Join(err, undoErr)
		}
	}
	result.Baseline = p.NextBaseline(result.Files)
	return result, nil
}

// 同一进程内也可撤回仅在内存中保留的值，例如 Sinuo 新发的入口密钥。
func (p *ConfigPlan) originalFields() map[string]map[string]configValue {
	if p == nil {
		return nil
	}
	originals := make(map[string]map[string]configValue)
	for _, in := range p.inputs {
		fields := make(map[string]configValue)
		for _, edit := range in.edits {
			before, err := in.doc.field(edit.path)
			if err == nil {
				fields[configKey(edit.path)] = before
			}
		}
		originals[in.file.LogicalPath] = fields
	}
	return originals
}

func (p *ConfigPlan) applyInput(ctx context.Context, opts ConfigApplyOptions, input *configInput, expected []configFile, i int, result *ConfigResult) error {
	next, err := input.doc.patch(input.edits, input.createTable, input.remove)
	if err != nil {
		return err
	}
	fields, err := configFieldRecords(input.doc, input.edits, p.next.find(input.file.LogicalPath))
	if err != nil {
		return err
	}
	record := ConfigFileRecord{
		LogicalPath: input.file.LogicalPath, Path: input.file.Path, BeforeIdentity: input.file.Identity,
		BeforeHash: input.file.Digest, AfterHash: configHash(next.raw), Fields: fields, CreatedTable: input.createTable, Tables: next.created,
	}
	current, installed, err := writeConfigFile(ctx, opts, input.file, next.raw, false, &record, func() error {
		if p.opts.Action == ConfigDetach && input == p.main && slices.ContainsFunc(fields, isSubscriptionAddress) {
			reason, err := p.otherSubscriptionUser()
			if err != nil {
				return err
			}
			if reason != "" {
				return fmt.Errorf("%s，请重新预览 openai_base_url", reason)
			}
		}
		if input == p.main && input.remove.Provider != nil {
			// 预览后新出现的 sinuo 使用者也要拦下，避免删掉在用的表。
			reason, err := p.otherProviderUser()
			if err != nil {
				return fmt.Errorf("%w，请重新预览", err)
			}
			if reason != "" {
				return fmt.Errorf("%s，请重新预览", reason)
			}
		}
		return checkConfigFiles(expected)
	})
	if installed {
		result.Files = append(result.Files, record)
		expected[i] = current
	}
	return err
}

func configFieldRecords(doc *configDoc, edits []configEdit, baseline *ConfigBaselineFile) ([]ConfigFieldRecord, error) {
	result := make([]ConfigFieldRecord, 0, len(edits))
	for _, edit := range edits {
		before, err := doc.field(edit.path)
		if err != nil {
			return nil, err
		}
		keepLiteral := true
		if slices.Equal(edit.path, subscriptionAddress) {
			// 批次可备份用户被替换的原文。解除或补偿时，Sinuo 写入的入口地址只记摘要。
			keepLiteral = baseline != nil && slices.ContainsFunc(baseline.Fields, func(rec ConfigFieldRecord) bool {
				return isSubscriptionAddress(rec) && rec.Before.Literal == before.literal
			})
		}
		result = append(result, ConfigFieldRecord{
			Path: slices.Clone(edit.path), Before: before.saved(edit.path, keepLiteral), After: edit.after.saved(edit.path, false),
		})
	}
	return result, nil
}

func checkConfigApply(ctx context.Context, opts ConfigApplyOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.Guard != nil {
		return opts.Guard()
	}
	return nil
}

func checkConfigFiles(expected []configFile) error {
	for _, prior := range expected {
		current, _, err := readConfigFile(prior.LogicalPath)
		if err != nil {
			return err
		}
		if current.Path != prior.Path || current.Digest != prior.Digest || (current.Identity == "") != (prior.Identity == "") {
			return fmt.Errorf("配置 %s 在写入前已变化，请重新预览", prior.LogicalPath)
		}
	}
	return nil
}

func writeConfigFile(ctx context.Context, opts ConfigApplyOptions, before configFile, raw []byte, remove bool, record *ConfigFileRecord, verify func() error) (configFile, bool, error) {
	if err := checkConfigApply(ctx, opts); err != nil {
		return configFile{}, false, err
	}
	var stage string
	if !remove {
		var err error
		stage, record.AfterIdentity, err = stageConfigFile(before, raw)
		if err != nil {
			return configFile{}, false, err
		}
		defer os.Remove(stage)
	}
	if opts.BeforeWrite != nil {
		if err := opts.BeforeWrite(*record); err != nil {
			return configFile{}, false, err
		}
	}
	if err := checkConfigApply(ctx, opts); err != nil {
		return configFile{}, false, err
	}
	if err := verify(); err != nil {
		return configFile{}, false, err
	}
	if stage != "" {
		if err := finalizeConfigStageMode(stage, before); err != nil {
			return configFile{}, false, err
		}
	}
	var err error
	if remove {
		err = os.Remove(before.Path)
	} else {
		err = replaceConfigFile(stage, before.Path, before.Identity != "")
	}
	if err != nil {
		return configFile{}, false, fmt.Errorf("提交配置文件 %s: %w", before.LogicalPath, err)
	}
	syncErr := codexhistory.SyncDirectory(filepath.Dir(before.Path))
	current, actual, err := readConfigFile(before.LogicalPath)
	// 只核对内容：Codex 随后立刻重写配置时，文件身份变化不算失败。
	if err != nil || current.Path != before.Path || (current.Identity == "") != remove ||
		current.Digest != record.AfterHash || !bytes.Equal(actual, raw) {
		return current, true, errors.Join(fmt.Errorf("配置 %s 原子替换后回读不一致", before.LogicalPath), err, syncErr)
	}
	return current, true, syncErr
}

func stageConfigFile(before configFile, raw []byte) (string, string, error) {
	f, err := createPrivateConfigStage(filepath.Dir(before.Path))
	if err != nil {
		return "", "", err
	}
	name := f.Name()
	complete := false
	defer func() {
		f.Close()
		if !complete {
			os.Remove(name)
		}
	}()
	if _, err := f.Write(raw); err != nil {
		return "", "", err
	}
	if err := f.Sync(); err != nil {
		return "", "", err
	}
	if err := f.Close(); err != nil {
		return "", "", err
	}
	identity, err := codexhistory.FileIdentity(name)
	if err != nil {
		return "", "", err
	}
	complete = true
	return name, identity, nil
}

func finalizeConfigStageMode(path string, source configFile) error {
	stage, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer stage.Close()
	if err := preserveConfigStageMode(stage, source); err != nil {
		return err
	}
	return stage.Sync()
}
