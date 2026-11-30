package codexhistory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

type BatchInfo struct {
	ID             string    `json:"id"`
	State          string    `json:"state"`
	Created        time.Time `json:"created"`
	Message        string    `json:"message,omitempty"`
	FromProvider   string    `json:"fromProvider,omitempty"`
	TargetProvider string    `json:"targetProvider,omitempty"`
	Threads        int       `json:"threads,omitempty"`
	BackupBytes    int64     `json:"backupBytes,omitempty"`
}

type progress struct {
	BatchInfo
	// 清单按确定顺序执行。游标只指向已落盘意图，文件还须查其专属写入凭证。
	SnapshotVersion   int  `json:",omitempty"`
	SnapshotLogLimit  *int `json:",omitempty"`
	LastLog           int
	LastDB            int
	CommittedDB       int
	DBResults         map[int]dbResult `json:"dbResults,omitempty"`
	ClientProof       []clientProof    `json:"clientProof,omitempty"`
	FinishedAt        time.Time        `json:"finishedAt,omitzero"`
	LinkedFingerprint string           `json:"linkedFingerprint,omitempty"`
	LinkedFinalized   bool             `json:"linkedFinalized,omitempty"`
}

type dbResult struct {
	Stamp string `json:"stamp"`
	// 已达到目标态，但上一次提交与记号之间中断，无法归于本批写入。
	Unattributed bool `json:"unattributed,omitempty"`
}

type clientProof struct {
	StoreIndex int    `json:"storeIndex"`
	UseIndex   int    `json:"useIndex"`
	ConfigHash string `json:"configHash"`
	Profile    string `json:"profile,omitempty"`
}

func (p progress) ownsDB(index int) bool {
	return index <= p.CommittedDB && !p.DBResults[index].Unattributed
}

func (p *progress) recordDB(index int, result dbResult) {
	if p.DBResults == nil {
		p.DBResults = make(map[int]dbResult)
	}
	p.DBResults[index] = result
	p.LastDB, p.CommittedDB = index, index
}

type batch struct {
	dir  string
	plan *plan
	step progress
}

func privateDir(path string, create bool) (*os.Root, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// macOS 从系统临时路径返回 /var 或 /tmp。先展开系统提供的别名，再禁止目录内的链接。
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/var", "/tmp"} {
			if strings.HasPrefix(path, alias+"/") {
				path = "/private" + path
				break
			}
		}
	}
	info, err := journalDirInfo(path, create)
	if err != nil {
		return nil, err
	}
	if err := checkPrivateJournalDirectory(path, info); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if err := checkOpenJournalDir(root, info); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func journalDirInfo(path string, create bool) (os.FileInfo, error) {
	if parent := filepath.Dir(path); parent != path {
		if _, err := journalDirInfo(parent, create); err != nil {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && create {
		if err := makePrivateJournalDirectory(path); err != nil && !os.IsExist(err) {
			return nil, err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return nil, err
	}
	if !safeJournalDirectory(info) {
		return nil, fmt.Errorf("批次记录路径包含不安全的目录 %s", path)
	}
	return info, nil
}

func safeJournalDirectory(info os.FileInfo) bool {
	return info.IsDir() && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0
}

func checkOpenJournalDir(root *os.Root, expected os.FileInfo) error {
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(actual, expected) {
		return fmt.Errorf("批次目录身份已变化 %s", root.Name())
	}
	return nil
}

func openJournalChild(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !safeJournalDirectory(info) {
		return nil, fmt.Errorf("不安全的批次目录 %s", name)
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if err := checkOpenJournalDir(child, info); err != nil {
		child.Close()
		return nil, err
	}
	return child, nil
}

// 锁直接绑定打开的文件句柄，同一目录的新批次和恢复共用，进程退出时由系统释放。
func (m *Manager) lock(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := privateDir(m.root, true)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const name = "lock.sqlite"
	file, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		file, err = openJournalFile(root, name, os.O_RDWR)
	}
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil {
		err = checkPrivateJournalFile(file, info)
	}
	if err == nil {
		var count uint64
		count, err = fileLinkCount(filepath.Join(root.Name(), name), info)
		if err == nil && count != 1 {
			err = errors.New("批次锁文件存在多个硬链接")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = acquireJournalFileLock(file)
	}
	if err == nil {
		var current os.FileInfo
		current, err = root.Lstat(name)
		if err == nil && !os.SameFile(info, current) {
			err = errors.New("批次锁文件已替换")
		}
	}
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("无法获得同步批次锁: %w", err)
	}
	return func() { _ = file.Close() }, nil
}

func saveJSON(path string, value any) error {
	dir := filepath.Dir(path)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("批次记录文件类型无效 %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".saving-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncHistoryBackupDirectory(dir)
}

func openJournalFile(root *os.Root, name string, mode int) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("批次记录文件类型无效 %s", name)
	}
	file, err := root.OpenFile(name, mode, 0)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err == nil && !os.SameFile(info, actual) {
		err = fmt.Errorf("批次记录文件已替换 %s", name)
	}
	if err == nil {
		err = checkPrivateJournalFile(file, actual)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func readJournalJSON(root *os.Root, name string, value any) error {
	file, err := openJournalFile(root, name, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func (b *batch) save() error {
	if b.step.finished() && b.step.FinishedAt.IsZero() {
		b.step.FinishedAt = time.Now().UTC()
	}
	return saveJSON(filepath.Join(b.dir, "progress.json"), b.step)
}

func (p progress) finished() bool {
	return (!p.linked() || p.LinkedFinalized) && (p.State == "complete" || p.State == "rolledBack")
}

func (p progress) linked() bool {
	return p.LinkedFingerprint != ""
}

func (m *Manager) newBatch(p *plan) (*batch, error) {
	return m.newBatchWithLink(p, uuid.NewString(), "")
}

func (m *Manager) newBatchWithLink(p *plan, id, fingerprint string) (*batch, error) {
	tmp, err := os.MkdirTemp(m.root, ".preparing-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	b := &batch{tmp, p, progress{
		BatchInfo: BatchInfo{
			ID:             id,
			State:          "pending",
			Created:        time.Now().UTC(),
			FromProvider:   p.OriginalProvider,
			TargetProvider: p.Target,
		},
		SnapshotVersion: p.Version, LastLog: -1, LastDB: -1, CommittedDB: -1, LinkedFingerprint: fingerprint,
	}}
	for i, store := range p.Stores {
		for j, use := range store.Store.Uses {
			if use.configFingerprint != "" {
				b.step.ClientProof = append(b.step.ClientProof, clientProof{i, j, use.configFingerprint, use.profileOverride})
			}
		}
	}
	if err = saveJSON(filepath.Join(tmp, "manifest.json"), p); err != nil {
		return nil, err
	}
	if err = b.save(); err != nil {
		return nil, err
	}
	b.dir = filepath.Join(m.root, id)
	if _, err := os.Lstat(b.dir); !os.IsNotExist(err) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, fmt.Errorf("批次目录已存在或无法检查 %s: %w", b.dir, err)
	}
	if err = os.Rename(tmp, b.dir); err != nil {
		return nil, err
	}
	return b, syncHistoryBackupDirectory(m.root)
}

func readJournalEntries(root *os.Root) ([]os.DirEntry, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

func isBatchID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func loadBatchProgress(dir *os.Root, id string) (progress, error) {
	var step progress
	if err := readJournalJSON(dir, "progress.json", &step); err != nil {
		return step, err
	}
	if step.ID != id {
		return step, fmt.Errorf("批次身份不一致 %s", id)
	}
	if step.FinishedAt.IsZero() && step.finished() {
		info, err := dir.Lstat("progress.json")
		if err != nil {
			return step, err
		}
		step.FinishedAt = info.ModTime()
	}
	return step, nil
}

func (m *Manager) batchInfo(fn func(progress) error) error {
	root, err := privateDir(m.root, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := readJournalEntries(root)
	if err != nil {
		return err
	}
	return visitBatchProgress(root, entries, fn)
}

func visitBatchProgress(root *os.Root, entries []os.DirEntry, fn func(progress) error) error {
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !isBatchID(id) {
			continue
		}
		dir, err := openJournalChild(root, id)
		if err != nil {
			return err
		}
		step, err := loadBatchProgress(dir, id)
		dir.Close()
		if err != nil {
			return err
		}
		if err := fn(step); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) unfinished() ([]BatchInfo, error) {
	var batches []BatchInfo
	err := m.batchInfo(func(step progress) error {
		if !step.linked() && !step.finished() {
			batches = append(batches, step.BatchInfo)
		}
		return nil
	})
	return batches, err
}

func (m *Manager) ensureNoUnfinished() error {
	return m.batchInfo(func(step progress) error {
		if step.finished() {
			return nil
		}
		if step.linked() {
			return errors.New("已有客户端接入操作占用会话同步批次，请先在接入页处理")
		}
		return errors.New("已有未完成的同步批次，请先核对并撤回")
	})
}

const journalTombPrefix = ".expired-"
const journalRetention = 30 * 24 * time.Hour

func (m *Manager) prune() error {
	root, err := privateDir(m.root, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := readJournalEntries(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id, tomb := strings.CutPrefix(entry.Name(), journalTombPrefix)
		if tomb && entry.IsDir() && isBatchID(id) {
			if err := pruneJournalTomb(root, entry.Name(), id); err != nil {
				return err
			}
		}
	}
	return visitBatchProgress(root, entries, func(step progress) error {
		if !step.expired() {
			return nil
		}
		tomb := journalTombPrefix + step.ID
		if _, err := root.Lstat(tomb); !os.IsNotExist(err) {
			if err == nil {
				err = os.ErrExist
			}
			return fmt.Errorf("回收目录已存在或无法检查 %s: %w", tomb, err)
		}
		if err := root.Rename(step.ID, tomb); err != nil {
			return err
		}
		if err := syncHistoryBackupDirectory(root.Name()); err != nil {
			return err
		}
		return pruneJournalTomb(root, tomb, step.ID)
	})
}

func (p progress) expired() bool {
	return p.SnapshotVersion < 2 && p.finished() && !p.FinishedAt.IsZero() && time.Since(p.FinishedAt) >= journalRetention
}

func pruneJournalTomb(root *os.Root, name, id string) error {
	dir, err := openJournalChild(root, name)
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := readJournalEntries(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		step, err := loadBatchProgress(dir, id)
		if os.IsNotExist(err) {
			// 遇到旧版删除中断，证据缺失时保留剩余文件。
			return nil
		}
		if err != nil {
			return err
		}
		if !step.expired() {
			return nil
		}
		// 先删除内容并同步目录，最后删除完成记录。中断时保留可验证的回收证据。
		for _, entry := range entries {
			if entry.Name() != "progress.json" {
				if err := dir.RemoveAll(entry.Name()); err != nil {
					return err
				}
			}
		}
		if err := syncHistoryBackupDirectory(dir.Name()); err != nil {
			return err
		}
		if err := dir.Remove("progress.json"); err != nil {
			return err
		}
	}
	if err := dir.Close(); err != nil {
		return err
	}
	if err := root.Remove(name); err != nil {
		return err
	}
	return syncHistoryBackupDirectory(root.Name())
}

func (m *Manager) openBatch(id string) (*batch, error) {
	return m.openOwnedBatch(id, false)
}

func (m *Manager) openOwnedBatch(id string, linked bool) (*batch, error) {
	if !isBatchID(id) {
		return nil, errors.New("无效的批次标识")
	}
	root, err := privateDir(m.root, false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := openJournalChild(root, id)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	b := &batch{dir: filepath.Join(m.root, id), plan: &plan{}}
	b.step, err = loadBatchProgress(dir, id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("历史批次 %s 缺少进度记录 progress.json", id)
		}
		return nil, err
	}
	if b.step.linked() != linked {
		return nil, errors.New("批次不属于该操作入口")
	}
	if !linked && b.step.finished() && b.step.SnapshotVersion < 2 {
		return nil, errors.New("批次已结束或记录不一致")
	}
	if err = readJournalJSON(dir, "manifest.json", b.plan); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("历史批次 %s 缺少清单 manifest.json", id)
		}
		return nil, err
	}
	if b.step.LastDB < -1 || b.step.LastDB >= len(b.plan.Stores) || b.step.LastLog < -1 || b.step.LastLog >= len(b.plan.Logs) ||
		b.step.SnapshotLogLimit != nil && (*b.step.SnapshotLogLimit < 0 || *b.step.SnapshotLogLimit >= len(b.plan.Logs)) ||
		b.step.CommittedDB < -1 || b.step.CommittedDB > b.step.LastDB {
		return nil, errors.New("批次清单游标无效")
	}
	for i, result := range b.step.DBResults {
		if i < 0 || i > b.step.CommittedDB || !b.plan.Stores[i].Selected || result.Stamp == "" {
			return nil, errors.New("批次数据库执行记录无效")
		}
	}
	for _, proof := range b.step.ClientProof {
		if proof.StoreIndex < 0 || proof.StoreIndex >= len(b.plan.Stores) || proof.UseIndex < 0 ||
			proof.UseIndex >= len(b.plan.Stores[proof.StoreIndex].Store.Uses) || proof.ConfigHash == "" {
			return nil, errors.New("批次客户端配置凭证无效")
		}
		use := &b.plan.Stores[proof.StoreIndex].Store.Uses[proof.UseIndex]
		use.configFingerprint, use.profileOverride = proof.ConfigHash, proof.Profile
	}
	for _, l := range b.plan.Logs {
		if l.HeadGrowth < 0 || l.HeadGrowth > maxRolloutHead || l.HeadGrowth > 0 && (l.HeadSize < 0 || l.HeadSize > maxRolloutHead-l.HeadGrowth) {
			return nil, errors.New("批次记录的首行增量无效")
		}
	}
	for _, ref := range b.plan.Refs {
		if ref.Index < 0 || ref.Index >= len(b.plan.Logs) {
			return nil, errors.New("批次日志引用无效")
		}
	}
	return b, nil
}

func (m *Manager) Pending() ([]BatchInfo, error) { return m.unfinished() }

// 重启后先对账，用户明确确认继续或撤回后才会写入。
func (m *Manager) InspectRecovery(ctx context.Context, id string) (Report, error) {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	b, err := m.openBatch(id)
	if err != nil {
		return Report{}, err
	}
	if b.plan.Version == 2 {
		if b.step.State == "complete" {
			r, err := m.restoreCompleted(ctx, b, false, false)
			r.State = "recovery"
			r.Discovery.Target = b.plan.OriginalProvider
			if r.Discovery.Profile == "" {
				r.Discovery.Profile = b.plan.Profile
			}
			r.Message = fmt.Sprintf("情况 %s · %d 个会话文件 · %d 个索引行", r.RestoreCase, r.Files, r.Unique)
			return r, err
		}
		if b.step.State == "rolledBack" {
			return Report{}, errors.New("该批已经还原")
		}
		canFinish := false
		if b.step.State == "writing" || b.step.State == "applied" {
			r := batchReport(b, Discovery{Target: b.plan.Target}, -1)
			canFinish = checkSnapshot(ctx, b, &r, nil) == nil
		}
		return Report{
			State:     "recovery",
			BatchID:   id,
			Discovery: Discovery{Target: b.plan.Target, Profile: b.plan.Profile},
			CanFinish: canFinish,
			Message:   "本批保有完整快照。可在退出相关客户端后核对并还原。",
		}, nil
	}
	_, issues := auditUndo(ctx, b)
	msg := "已核对批次记录。退出相关客户端后可确认撤回本批改动。"
	if err := errors.Join(issues...); err != nil {
		msg = err.Error()
	}
	state, checkErr := inspectBatchDisk(ctx, b)
	canResume := false
	if checkErr == nil && state.pending {
		_, scopeErr := m.verifyResumeScope(ctx, b.plan)
		canResume = scopeErr == nil
	}
	return Report{
		State:     "recovery",
		BatchID:   id,
		Discovery: Discovery{Target: b.plan.Target, Profile: b.plan.Profile},
		Message:   msg,
		CanFinish: checkErr == nil && !state.pending,
		CanResume: canResume,
	}, nil
}
