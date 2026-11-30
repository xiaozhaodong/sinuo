package clientaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
)

// VerifyConfigWritten 供中断后确认完成时核验落盘结果；原子替换产生的新 inode 不影响核验。
func VerifyConfigWritten(records []ConfigFileRecord) error {
	for _, record := range records {
		if record.Undo {
			return errors.New("批次含补偿记录，不能认定配置已提交")
		}
		input, err := readConfigInput(record.LogicalPath)
		if err != nil {
			return err
		}
		if input.file.Path != record.Path || input.file.Identity == "" {
			return fmt.Errorf("配置 %s 的实际目标已变化", record.LogicalPath)
		}
		for _, field := range record.Fields {
			value, err := input.doc.field(field.Path)
			if err != nil || !field.After.equal(value.saved(field.Path, false)) {
				return fmt.Errorf("配置 %s 的受管字段未达到本次写入值", record.LogicalPath)
			}
		}
	}
	return nil
}

func InspectConfigRecovery(records []ConfigFileRecord) (ConfigResult, error) {
	return recoverConfig(context.Background(), records, ConfigApplyOptions{}, nil, false)
}

func RecoverConfig(ctx context.Context, records []ConfigFileRecord, opts ConfigApplyOptions) (ConfigResult, error) {
	return recoverConfig(ctx, records, opts, nil, true)
}

func recoverConfig(ctx context.Context, records []ConfigFileRecord, opts ConfigApplyOptions, inMemory map[string]map[string]configValue, write bool) (ConfigResult, error) {
	var result ConfigResult
	var allErrs []error
	selectionConflict := false
	subscriptionConflict := conflictingSubscriptionURL(records, inMemory)
	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if record.Undo {
			continue
		}
		input, err := recoveryInput(record)
		if err != nil {
			result.Conflicts = append(result.Conflicts, configConflict(record.LogicalPath, nil, err.Error()))
			selectionConflict = selectionConflict || hasRecordedSelection(record)
			continue
		}
		if input.file.Identity == record.BeforeIdentity {
			// 只有准备记录，原子替换没有发生。
			continue
		}
		chain := recoveryIdentityChain(input.file.Identity, record, records[i+1:])
		if chain == nil {
			result.Conflicts = append(result.Conflicts, configConflict(record.LogicalPath, nil, "文件已被替换"))
			selectionConflict = selectionConflict || hasRecordedSelection(record)
			continue
		}
		result.Files = append(result.Files, chain...)
		plan := planConfigUndo(input, record, inMemory[record.LogicalPath], selectionConflict, subscriptionConflict)
		selectionConflict = selectionConflict || plan.selectionConflict
		result.Conflicts = append(result.Conflicts, plan.conflicts...)
		tables := record.removableTables(selectionConflict)
		if len(plan.edits) == 0 && tables == (configTables{}) {
			continue
		}
		next, err := input.doc.patch(plan.edits, false, tables)
		if err != nil {
			result.Conflicts = append(result.Conflicts, configConflict(record.LogicalPath, nil, err.Error()))
			selectionConflict = selectionConflict || hasRecordedSelection(record)
			continue
		}
		remove := record.BeforeIdentity == "" && len(bytes.TrimSpace(next.raw)) == 0
		if remove {
			next.raw = nil
		} else if input.file.Digest == record.AfterHash {
			next.raw = matchConfigOriginalTail(next.raw, []byte(next.newline), record.BeforeHash)
		}
		if bytes.Equal(input.doc.raw, next.raw) && !remove {
			continue
		}
		if !write {
			result.Pending = true
			continue
		}
		fields, err := configFieldRecords(input.doc, plan.edits, nil)
		if err != nil {
			allErrs = append(allErrs, err)
			continue
		}
		err = writeConfigUndo(ctx, opts, &result, configUndoWrite{input: input, record: record, raw: next.raw, remove: remove, fields: fields})
		if err != nil {
			allErrs = append(allErrs, err)
			selectionConflict = selectionConflict || hasRecordedSelection(record)
		}
	}
	result.Pending = result.Pending || len(result.Conflicts) != 0 || len(allErrs) != 0
	if write && len(result.Conflicts) != 0 {
		allErrs = append(allErrs, errors.New("部分配置字段有冲突，需手动恢复"))
	}
	return result, errors.Join(allErrs...)
}

type configUndoWrite struct {
	input  *configInput
	record ConfigFileRecord
	raw    []byte
	fields []ConfigFieldRecord
	remove bool
}

func writeConfigUndo(ctx context.Context, opts ConfigApplyOptions, result *ConfigResult, work configUndoWrite) error {
	input, record := work.input, work.record
	undo := ConfigFileRecord{
		LogicalPath: record.LogicalPath, Path: record.Path, Undo: true,
		BeforeIdentity: input.file.Identity, AfterHash: configHash(work.raw), BeforeHash: input.file.Digest, Fields: work.fields,
	}
	_, installed, err := writeConfigFile(ctx, opts, input.file, work.raw, work.remove, &undo, func() error {
		return checkConfigFiles([]configFile{input.file})
	})
	if installed {
		result.Files = append(result.Files, undo)
	}
	return err
}

func recoveryInput(record ConfigFileRecord) (*configInput, error) {
	if !filepath.IsAbs(record.LogicalPath) || !filepath.IsAbs(record.Path) || record.LogicalPath != filepath.Clean(record.LogicalPath) {
		return nil, errors.New("私有记录中的配置路径无效")
	}
	for _, field := range record.Fields {
		if err := checkRecordedField(field.Path); err != nil {
			return nil, err
		}
	}
	input, err := readConfigInput(record.LogicalPath)
	if err != nil {
		return nil, err
	}
	if input.file.Path != record.Path {
		return nil, errors.New("配置链接的实际目标已变化")
	}
	return input, nil
}

func recoveryIdentityChain(current string, forward ConfigFileRecord, following []ConfigFileRecord) []ConfigFileRecord {
	known := map[string][]ConfigFileRecord{forward.AfterIdentity: {forward}}
	for _, rec := range following {
		if chain := known[rec.BeforeIdentity]; rec.Undo && rec.LogicalPath == forward.LogicalPath && rec.Path == forward.Path && chain != nil {
			known[rec.AfterIdentity] = append(slices.Clone(chain), rec)
		}
	}
	return known[current]
}

func hasRecordedSelection(record ConfigFileRecord) bool {
	return slices.ContainsFunc(record.Fields, func(field ConfigFieldRecord) bool { return isConfigSelection(field.Path) })
}

func conflictingSubscriptionURL(records []ConfigFileRecord, inMemory map[string]map[string]configValue) bool {
	for i, record := range records {
		if record.Undo {
			continue
		}
		for _, field := range record.Fields {
			if !slices.Equal(field.Path, subscriptionAddress) {
				continue
			}
			input, err := recoveryInput(record)
			if err != nil {
				return true
			}
			if input.file.Identity == record.BeforeIdentity {
				continue
			}
			if recoveryIdentityChain(input.file.Identity, record, records[i+1:]) == nil {
				return true
			}
			current, err := input.doc.field(field.Path)
			digest := current.saved(field.Path, false)
			if err != nil || !field.Before.equal(digest) && !field.After.equal(digest) {
				return true
			}
			if field.Before.equal(digest) {
				continue
			}
			if _, err := restorableConfigValue(field, inMemory[record.LogicalPath]); err != nil {
				return true
			}
		}
	}
	return false
}

type configUndoPlan struct {
	edits             []configEdit
	conflicts         []ConfigChange
	selectionConflict bool
}

func planConfigUndo(input *configInput, record ConfigFileRecord, inMemory map[string]configValue, selectionConflict, subscriptionConflict bool) configUndoPlan {
	plan := configUndoPlan{selectionConflict: selectionConflict}
	addressConflict := false
	for _, field := range record.Fields {
		current, err := input.doc.field(field.Path)
		digest := current.saved(field.Path, false)
		if err == nil && field.Before.equal(digest) {
			continue
		}
		if err != nil || !field.After.equal(digest) {
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, field.Path, "字段已由用户修改"))
			plan.selectionConflict = plan.selectionConflict || isConfigSelection(field.Path)
			addressConflict = addressConflict || isConfigProviderAddress(field.Path)
			continue
		}
		original, err := restorableConfigValue(field, inMemory)
		if err != nil {
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, field.Path, err.Error()))
			plan.selectionConflict = plan.selectionConflict || isConfigSelection(field.Path)
			addressConflict = addressConflict || isConfigProviderAddress(field.Path)
			continue
		}
		plan.edits = append(plan.edits, configEdit{path: field.Path, after: original})
	}
	if subscriptionConflict && slices.ContainsFunc(plan.edits, func(edit configEdit) bool { return isConfigSelection(edit.path) }) {
		plan.selectionConflict = true
	}
	// URL 与认证相互依赖，同一组冲突时共同留给用户确认。
	plan.edits = slices.DeleteFunc(plan.edits, func(edit configEdit) bool {
		switch {
		case subscriptionConflict && isConfigSelection(edit.path):
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, edit.path, "关联订阅地址无法恢复"))
		case addressConflict && isConfigProviderAddress(edit.path):
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, edit.path, "同组地址或认证冲突"))
		case plan.selectionConflict && (slices.Equal(edit.path, subscriptionAddress) || slices.Equal(edit.path, discoveryFlag)):
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, edit.path, "provider 选择冲突，保留关联字段"))
		case plan.selectionConflict && record.CreatedTable && isManagedProviderPath(edit.path):
			plan.conflicts = append(plan.conflicts, configConflict(record.LogicalPath, edit.path, "provider 选择冲突，保留关联表"))
		default:
			return false
		}
		return true
	})
	return plan
}

func restorableConfigValue(field ConfigFieldRecord, inMemory map[string]configValue) (configValue, error) {
	if original, ok := inMemory[configKey(field.Path)]; ok && field.Before.equal(original.saved(field.Path, false)) {
		return original, nil
	}
	return field.Before.restore(field.Path)
}

func isConfigProviderAddress(path []string) bool {
	if !isManagedProviderPath(path) {
		return false
	}
	return slices.Contains([]string{"base_url", "model_catalog_url", "experimental_bearer_token"}, path[2])
}

func matchConfigOriginalTail(raw, newline []byte, beforeHash string) []byte {
	original := raw
	for i := 0; i < 3 && len(raw) != 0; i++ {
		if configHash(raw) == beforeHash {
			return raw
		}
		if !bytes.HasSuffix(raw, newline) {
			break
		}
		raw = raw[:len(raw)-len(newline)]
	}
	return original
}
