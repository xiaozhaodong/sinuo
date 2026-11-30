package clientaccess

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"sinuo/internal/codexhistory"
)

var (
	testHookAfterOpenConfigDir func(dir, targetPath string)
	testHookBeforeConfigCommit func(dir, targetPath string)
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
		resolved, dirErr := resolveMissingConfigPath(logical)
		if dirErr != nil {
			return out, nil, dirErr
		}
		out.Path = resolved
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

func checkExactConfigFile(prior configFile) error {
	current, _, err := readConfigFile(prior.LogicalPath)
	if err != nil {
		return err
	}
	if current.Path != prior.Path || current.Identity != prior.Identity || current.Digest != prior.Digest {
		return fmt.Errorf("配置 %s 在写入前已由其他程序修改，已保留现场文件", prior.LogicalPath)
	}
	return nil
}

func writeConfigFile(ctx context.Context, opts ConfigApplyOptions, before configFile, raw []byte, remove bool, record *ConfigFileRecord, verify func() error) (configFile, bool, error) {
	if err := checkConfigApply(ctx, opts); err != nil {
		return configFile{}, false, err
	}
	dir := filepath.Dir(before.Path)
	base := filepath.Base(before.Path)
	dirRoot, dirInfo, err := openVerifiedConfigDir(before, !remove)
	if err != nil {
		return configFile{}, false, err
	}
	defer dirRoot.Close()
	if testHookAfterOpenConfigDir != nil {
		testHookAfterOpenConfigDir(dir, before.Path)
	}
	var stageFile *os.File
	var stageName string
	if !remove {
		stageFile, stageName, record.AfterIdentity, err = stageConfigFile(dirRoot, raw)
		if err != nil {
			return configFile{}, false, err
		}
		defer func() {
			if stageFile != nil {
				_ = stageFile.Close()
			}
			if stageName != "" {
				_ = dirRoot.Remove(stageName)
			}
		}()
	}
	if opts.BeforeWrite != nil {
		if err := opts.BeforeWrite(*record); err != nil {
			return configFile{}, false, err
		}
	}
	if stageName != "" {
		if err := finalizeConfigStageMode(dirRoot, stageFile, before); err != nil {
			return configFile{}, false, err
		}
		// 保持暂存句柄直到设权完成再关闭，避免关闭后按名重开设权产生替换窗口，同时满足 Windows 链接/改名前关闭句柄要求。
		closeErr := stageFile.Close()
		stageFile = nil
		if closeErr != nil {
			return configFile{}, false, fmt.Errorf("关闭暂存配置文件 %s: %w", stageName, closeErr)
		}
	}
	if err := checkConfigApply(ctx, opts); err != nil {
		return configFile{}, false, err
	}
	if err := verify(); err != nil {
		return configFile{}, false, err
	}
	if err := verifyConfigDirIdentity(dir, dirInfo); err != nil {
		return configFile{}, false, err
	}
	if stageName != "" {
		if testHookBeforeConfigCommit != nil {
			testHookBeforeConfigCommit(dir, before.Path)
		}
		var stageRemoved bool
		stageRemoved, err = replaceConfigFile(dirRoot, stageName, base, before.Identity != "")
		if err == nil {
			if stageRemoved {
				stageName = ""
			} else {
				rmErr := dirRoot.Remove(stageName)
				if rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
					stageName = ""
				} else {
					stageName = ""
					return configFile{}, true, fmt.Errorf("清理临时配置文件 %s 失败: %w", before.LogicalPath, rmErr)
				}
			}
		}
	} else {
		info, lerr := dirRoot.Lstat(base)
		if lerr != nil {
			err = lerr
		} else if !info.Mode().IsRegular() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			err = errors.New("目标不是普通文件")
		} else {
			var opened *os.File
			opened, err = dirRoot.Open(base)
			if err == nil {
				var actualID string
				actualID, err = codexhistory.FileIdentityFromFile(opened)
				_ = opened.Close()
				if err == nil && before.Identity != "" && actualID != before.Identity {
					err = fmt.Errorf("配置 %s 身份在删除前已变化，已保留现场文件", before.LogicalPath)
				}
			}
			if err == nil {
				if testHookBeforeConfigCommit != nil {
					testHookBeforeConfigCommit(dir, before.Path)
				}
				err = dirRoot.Remove(base)
			}
		}
	}
	if err != nil {
		return configFile{}, false, fmt.Errorf("提交配置文件 %s: %w", before.LogicalPath, err)
	}
	syncErr := codexhistory.SyncDirectory(dir)
	current, actual, err := readConfigFile(before.LogicalPath)
	// 只核对内容：Codex 随后立刻重写配置时，文件身份变化不算失败。
	if err != nil || current.Path != before.Path || (current.Identity == "") != remove ||
		current.Digest != record.AfterHash || !bytes.Equal(actual, raw) {
		return current, true, errors.Join(fmt.Errorf("配置 %s 原子替换后回读不一致", before.LogicalPath), err, syncErr)
	}
	return current, true, syncErr
}

func openPrivateStageInRoot(dirRoot *os.Root) (*os.File, string, error) {
	var raw [8]byte
	for range 16 {
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, "", err
		}
		name := ".sinuo-config-" + hex.EncodeToString(raw[:])
		f, err := dirRoot.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, name, nil
	}
	return nil, "", errors.New("无法在目标目录生成唯一临时配置名")
}

func stageConfigFile(dirRoot *os.Root, raw []byte) (*os.File, string, string, error) {
	f, name, err := createPrivateConfigStage(dirRoot)
	if err != nil {
		return nil, "", "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = f.Close()
			_ = dirRoot.Remove(name)
		}
	}()
	if _, err := f.Write(raw); err != nil {
		return nil, "", "", err
	}
	if err := f.Sync(); err != nil {
		return nil, "", "", err
	}
	identity, err := codexhistory.FileIdentityFromFile(f)
	if err != nil {
		return nil, "", "", err
	}
	complete = true
	return f, name, identity, nil
}

// resolveMissingConfigPath 在配置文件及其末级目录（如全新机器的 ~/.codex）尚未创建时，
// 向上解析最近已存在的祖先目录并验证其为有效目录，同时拒绝悬空软链接。
func resolveMissingConfigPath(logical string) (string, error) {
	dir := filepath.Dir(logical)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(resolved, filepath.Base(logical)), nil
	} else if _, lerr := os.Lstat(dir); !errors.Is(lerr, os.ErrNotExist) {
		return "", err
	}

	var missing []string
	cur := dir
	for {
		_, lerr := os.Lstat(cur)
		if lerr == nil {
			break
		}
		if !errors.Is(lerr, os.ErrNotExist) {
			return "", lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", lerr
		}
		seg := filepath.Base(cur)
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("配置目录路径无效")
		}
		missing = append(missing, seg)
		cur = parent
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("配置上级路径不是目录")
	}
	parts := make([]string, 0, len(missing)+2)
	parts = append(parts, resolved)
	for _, seg := range slices.Backward(missing) {
		parts = append(parts, seg)
	}
	parts = append(parts, filepath.Base(logical))
	return filepath.Join(parts...), nil
}

// openVerifiedConfigDir 从已核验的祖先目录打开或逐级创建安全目标目录的 *os.Root 句柄，
// 并将该句柄持续固定到暂存、设权、链接/替换或删除完成（原生防 macOS/Linux 软链与 Windows junction 穿越）。
func openVerifiedConfigDir(before configFile, createMissing bool) (*os.Root, os.FileInfo, error) {
	if createMissing && before.Identity == "" {
		// 创建任何目录前先复核逻辑路径解析结果未改变，避免祖先软链改指后在错误目录建目录。
		resolved, err := resolveMissingConfigPath(before.LogicalPath)
		if err != nil {
			return nil, nil, err
		}
		if resolved != before.Path {
			return nil, nil, fmt.Errorf("配置 %s 的目标路径在写入前已变化，请重新预览", before.LogicalPath)
		}
	}
	dir := filepath.Clean(filepath.Dir(before.Path))
	var missing []string
	cur := dir
	for {
		_, lerr := os.Lstat(cur)
		if lerr == nil {
			break
		}
		if !errors.Is(lerr, os.ErrNotExist) {
			return nil, nil, lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil, nil, lerr
		}
		seg := filepath.Base(cur)
		if seg == "" || seg == "." || seg == ".." {
			return nil, nil, errors.New("配置目录路径无效")
		}
		missing = append(missing, seg)
		cur = parent
	}

	resolvedAncestor, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return nil, nil, err
	}
	if resolvedAncestor != cur {
		return nil, nil, fmt.Errorf("配置祖先目录 %s 在创建或写入前已变化", cur)
	}
	ancestorInfo, err := os.Stat(resolvedAncestor)
	if err != nil {
		return nil, nil, err
	}
	if !ancestorInfo.IsDir() {
		return nil, nil, fmt.Errorf("配置路径 %s 不是目录", cur)
	}

	root, err := os.OpenRoot(resolvedAncestor)
	if err != nil {
		return nil, nil, fmt.Errorf("打开配置祖先目录 %s: %w", resolvedAncestor, err)
	}
	if len(missing) > 0 {
		if !createMissing {
			_ = root.Close()
			return nil, nil, os.ErrNotExist
		}
		for _, seg := range slices.Backward(missing) {
			if mkErr := root.Mkdir(seg, 0o700); mkErr != nil {
				if !errors.Is(mkErr, os.ErrExist) {
					_ = root.Close()
					return nil, nil, fmt.Errorf("创建配置目录 %s: %w", filepath.Join(resolvedAncestor, seg), mkErr)
				}
				info, stErr := root.Lstat(seg)
				if stErr != nil {
					_ = root.Close()
					return nil, nil, stErr
				}
				if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
					_ = root.Close()
					return nil, nil, fmt.Errorf("配置路径 %s 不是安全目录", seg)
				}
			}
			nextRoot, openErr := root.OpenRoot(seg)
			_ = root.Close()
			if openErr != nil {
				return nil, nil, fmt.Errorf("打开配置子目录 %s: %w", seg, openErr)
			}
			root = nextRoot
		}
	}

	dirInfo, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	if !dirInfo.IsDir() {
		_ = root.Close()
		return nil, nil, fmt.Errorf("配置路径 %s 不是目录", dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	if resolved != dir {
		_ = root.Close()
		return nil, nil, fmt.Errorf("配置目录 %s 在创建或写入前已变化", dir)
	}
	pathInfo, err := os.Stat(resolved)
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	if !pathInfo.IsDir() || !os.SameFile(dirInfo, pathInfo) {
		_ = root.Close()
		return nil, nil, fmt.Errorf("配置目录 %s 身份在创建或写入前已变化", dir)
	}
	return root, dirInfo, nil
}

func verifyConfigDirIdentity(dir string, expected os.FileInfo) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if resolved != dir {
		return fmt.Errorf("配置目录 %s 在提交前已变化", dir)
	}
	actual, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !actual.IsDir() || !os.SameFile(expected, actual) {
		return fmt.Errorf("配置目录 %s 身份在提交前已变化，请重新预览", dir)
	}
	return nil
}

func finalizeConfigStageMode(dirRoot *os.Root, stage *os.File, source configFile) error {
	if err := preserveConfigStageMode(dirRoot, stage, source); err != nil {
		return err
	}
	return stage.Sync()
}
