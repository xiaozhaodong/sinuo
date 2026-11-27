package codexhistory

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var ErrNoRestoreSnapshot = errors.New("没有待撤回的还原")

type restoreFile struct {
	Log   Rollout
	Index int
	New   bool
}
type restoreWork struct {
	Report Report
	Files  []restoreFile
	Rows   map[int]map[string]string
}

// 情况 B 保留切换后的首行宽度，避免再次移动其后新建的分页位置。
func paddedRestoreHead(before []byte, growth int) []byte {
	if growth == 0 {
		return before
	}
	body := bytes.TrimSuffix(before, []byte("\r\n"))
	if len(body) == len(before) {
		body = bytes.TrimSuffix(before, []byte("\n"))
	}
	out := make([]byte, 0, len(before)+growth)
	out = append(out, body...)
	out = append(out, bytes.Repeat([]byte(" "), growth)...)
	return append(out, before[len(body):]...)
}

func currentLog(l Rollout) (Rollout, error) {
	path := strings.TrimSuffix(l.Path, ".zst")
	disk, meta, err := locateRolloutRef(l.Home, path)
	if disk != nil {
		defer disk.root.Close()
	}
	if err != nil {
		return l, err
	}
	l.Path = disk.path()
	l.Format = "jsonl"
	if strings.HasSuffix(l.Path, ".zst") {
		l.Format = "jsonl.zst"
	}
	l.Size = meta.info.Size()
	l.Mtime = meta.info.ModTime()
	l.Mode = meta.info.Mode().Perm()
	l.Atime = meta.atime
	l.Identity = meta.identity
	return l, nil
}
func restorePreview(ctx context.Context, b *batch) (restoreWork, error) {
	w := restoreWork{Report: Report{BatchID: b.step.ID, State: "restorePreview", RestoreCase: "A", BackupDir: b.dir}, Rows: map[int]map[string]string{}}
	seen := map[string]bool{}
	unavailable := map[string]bool{}
	rowIDs, newIDs := map[string]bool{}, map[string]bool{}
	err := visitChanges(b, func(c logChange, old Rollout) error {
		l, err := currentLog(old)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var head []byte
		if err == nil {
			head, err = readHead(ctx, l.Path, l.Format == "jsonl.zst")
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err != nil || !bytes.Equal(head, c.After) {
			w.Report.RestoreCase = "B"
			if !old.Extra {
				unavailable[old.ID] = true
			}
			w.Report.Conflicts = append(w.Report.Conflicts, c.Path+" · 文件缺失或当前首行已改变")
			return nil
		}
		if l.Path != c.Path || l.Size != c.Size || !l.Mtime.Equal(c.NewTime) {
			w.Report.RestoreCase = "B"
		}
		w.Files = append(w.Files, restoreFile{l, c.Index, false})
		seen[l.Path] = true
		w.Report.BackupBytes += l.Size
		return nil
	})
	if err != nil {
		return w, err
	}
	for i, db := range b.plan.Stores {
		if !db.Selected {
			continue
		}
		st, err := os.Stat(db.Store.Path)
		if err != nil {
			return w, err
		}
		w.Report.BackupBytes += st.Size()
		now, _, err := readThreads(ctx, db.Store.Path, b.plan.Target)
		if err != nil {
			return w, err
		}
		if len(now) != len(db.Rows) {
			w.Report.RestoreCase = "B"
		}
		old := map[string]Thread{}
		for _, r := range db.Rows {
			old[r.ID] = r
		}
		targets := map[string]string{}
		for _, r := range now {
			prior, ok := old[r.ID]
			if ok && (!sameThreadContents(prior, r) || r.Provider != b.plan.Target) {
				w.Report.RestoreCase = "B"
			}
			if !ok {
				w.Report.RestoreCase = "B"
			}
			if r.Provider != b.plan.Target || unavailable[r.ID] {
				continue
			}
			if ok {
				if prior.Provider != r.Provider && !b.plan.Blocked[r.ID] {
					targets[r.ID] = prior.Provider
				}
				continue
			}
			newIDs[r.ID] = true
			target := b.plan.OriginalProvider
			if target == "" {
				return w, errors.New("批次缺少切换前 provider，无法恢复新会话")
			}
			l, err := inspectFixed(ctx, db.Store.Home, r.ID, r.RolloutPath, target)
			if err != nil {
				return w, err
			}
			if l.Action != "update" && l.Action != "aligned" {
				w.Report.Conflicts = append(w.Report.Conflicts, r.ID+" · 新会话："+l.Reason)
				continue
			}
			if target == r.Provider && l.Action == "aligned" {
				continue
			}
			targets[r.ID] = target
			if l.Action == "update" && !seen[l.Path] {
				w.Files = append(w.Files, restoreFile{l, -1, true})
				seen[l.Path] = true
				w.Report.BackupBytes += l.Size
			}
		}
		w.Rows[i] = targets
		for id := range targets {
			rowIDs[id] = true
		}
	}
	w.Report.NewThreads = len(newIDs)
	w.Report.Unique = len(rowIDs)
	w.Report.Files = len(w.Files)
	return w, nil
}

type restoreSnapshot struct {
	Files      []Rollout
	LogLimit   *int `json:",omitempty"`
	Stores     []Store
	PostFiles  []string
	PostStores map[int]string
	Done       bool
}

func (m *Manager) saveRestoreSnapshot(ctx context.Context, dir string, work restoreWork, p *plan) (restoreSnapshot, error) {
	snapshot := restoreSnapshot{PostStores: map[int]string{}}
	if err := os.Mkdir(dir, 0700); err != nil {
		return snapshot, err
	}
	for i, db := range p.Stores {
		if db.Selected {
			snapshot.PostStores[i] = ""
			if err := backupDatabase(ctx, db.Store.Path, backupPath(dir, "db", i)); err != nil {
				return snapshot, err
			}
		}
		snapshot.Stores = append(snapshot.Stores, db.Store)
	}
	for i, x := range work.Files {
		if err := ctx.Err(); err != nil {
			return snapshot, err
		}
		if err := copySnapshot(ctx, x.Log.Path, snapshotPath(dir, i)); err != nil {
			return snapshot, err
		}
		snapshot.Files = append(snapshot.Files, x.Log)
		m.setProgress("备份", i+1, len(work.Files))
	}
	return snapshot, saveJSON(filepath.Join(dir, "restore.json"), snapshot)
}

// 已完成的还原可以撤回；先检查其后有无新的写入，再动任何一个文件。
func restoreStamps(s restoreSnapshot) ([]string, map[int]string, error) {
	files := make([]string, 0, len(s.Files))
	for _, l := range s.Files {
		id, _, st, err := fileMetadata(l.Path)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, digest([]any{id, st.Mode(), st.Size(), st.ModTime().UnixNano()}))
	}
	stores := map[int]string{}
	for i := range s.PostStores {
		stamp, err := dbStamp(s.Stores[i])
		if err != nil {
			return nil, nil, err
		}
		stores[i] = stamp
	}
	return files, stores, nil
}
func rollbackRestore(ctx context.Context, dir string, s restoreSnapshot) error {
	if s.LogLimit != nil && (*s.LogLimit < 0 || *s.LogLimit >= len(s.Files)) {
		return errors.New("还原快照的日志游标无效")
	}
	for i, db := range s.Stores {
		if _, selected := s.PostStores[i]; !selected {
			continue
		}
		path := backupPath(dir, "db", i)
		if err := copySQLiteSnapshot(ctx, path, db.Path); err != nil {
			return err
		}
	}
	for i, l := range s.Files {
		if s.LogLimit != nil && i >= *s.LogLimit {
			break
		}
		path, err := safeLog(l)
		if err != nil {
			return err
		}
		if err := installSnapshot(ctx, snapshotPath(dir, i), path, l); err != nil {
			return err
		}
	}
	return nil
}
func (m *Manager) restoreCompleted(ctx context.Context, b *batch, execute bool, configChanged bool) (Report, error) {
	if err := m.idle(ctx, b.plan.allStores()); err != nil {
		return Report{}, err
	}
	w, err := restorePreview(ctx, b)
	if err != nil {
		return w.Report, err
	}
	if configChanged {
		w.Report.RestoreCase = "B"
	}
	r := w.Report
	if !execute {
		for _, f := range w.Files {
			r.RestoreScope = append(r.RestoreScope, f.Log.ID+" · "+f.Log.Path)
		}
		for i, ids := range w.Rows {
			for id := range ids {
				r.RestoreScope = append(r.RestoreScope, id+" · "+b.plan.Stores[i].Store.Path)
			}
		}
		slices.Sort(r.RestoreScope)
		return r, nil
	}
	logs := make([]Rollout, 0, len(w.Files))
	for _, x := range w.Files {
		logs = append(logs, x.Log)
	}
	defer m.invalidateLogs(logs)
	dir := filepath.Join(b.dir, "before-restore")
	if b.step.State == "restoring" {
		return r, errors.New("请先撤回中断的还原操作")
	}
	end := m.stage("备份", len(w.Files), &r)
	temp, err := os.MkdirTemp(b.dir, ".restore-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(temp)
	// complete 状态下遗留的目录只能来自备份提交前或撤回完成标志后的中断。
	if _, e := os.Lstat(dir); e == nil {
		if err := os.Rename(dir, filepath.Join(temp, "previous")); err != nil {
			return r, err
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return r, e
	}
	next := filepath.Join(temp, "snapshot")
	snapshot, err := m.saveRestoreSnapshot(ctx, next, w, b.plan)
	if err == nil {
		err = flushSnapshotVolume(next)
	}
	if err == nil {
		err = os.Rename(next, dir)
	}
	end()
	if err != nil {
		return r, err
	}
	b.step.State = "restoring"
	if err = b.save(); err != nil {
		return r, err
	}
	fail := func(cause error) (Report, error) {
		ctx := context.WithoutCancel(ctx)
		if e := rollbackRestore(ctx, dir, snapshot); e != nil {
			return r, errors.Join(cause, e)
		}
		b.step.State = "complete"
		if e := b.save(); e != nil {
			return r, errors.Join(cause, e)
		}
		return r, errors.Join(cause, os.RemoveAll(dir))
	}
	end = m.stage("改数据库", len(w.Rows), &r)
	for i, targets := range w.Rows {
		db := b.plan.Stores[i]
		_, err = writeHistoryDB(ctx, db.Store, func(conn *sql.Conn) (int, error) {
			stmt, err := conn.PrepareContext(ctx, "UPDATE threads SET model_provider=? WHERE id=? AND model_provider=?")
			if err != nil {
				return 0, err
			}
			defer stmt.Close()
			for id, target := range targets {
				res, err := stmt.ExecContext(ctx, target, id, b.plan.Target)
				if err != nil {
					return 0, err
				}
				n, err := res.RowsAffected()
				if err != nil || n != 1 {
					return 0, fmt.Errorf("会话 %s 已变化", id)
				}
			}
			return len(targets), nil
		})
		if err != nil {
			break
		}
	}
	end()
	if err != nil {
		return fail(err)
	}
	end = m.stage("改日志", len(w.Files), &r)
	for i, x := range w.Files {
		if err = ctx.Err(); err != nil {
			break
		}
		l := x.Log
		if !x.New && r.RestoreCase == "A" {
			err = installSnapshot(ctx, snapshotPath(b.dir, x.Index), l.Path, b.plan.Logs[x.Index])
		} else {
			var want []byte
			var length int64 = -1
			if x.New {
				var original []byte
				original, err = readHead(ctx, l.Path, l.Format == "jsonl.zst")
				if err == nil {
					want, err = patchedHead(original, l)
				}
				length = l.PlainSize + int64(l.HeadGrowth)
			} else {
				old := b.plan.Logs[x.Index]
				var before, after []byte
				before, err = readHead(ctx, snapshotPath(b.dir, x.Index), old.Format == "jsonl.zst")
				if err == nil {
					after, err = patchedHead(before, old)
					want = paddedRestoreHead(before, old.HeadGrowth)
					l.Patches = []bytePatch{{0, after, want}}
					l.HeadGrowth = 0
				}
			}
			if err == nil {
				err = rewriteRollout(ctx, l, want, length, l.Mtime)
			}
		}
		if err != nil {
			if errors.Is(err, errRolloutChanged) {
				snapshot.LogLimit = &i
				err = errors.Join(err, saveJSON(filepath.Join(dir, "restore.json"), snapshot))
			}
			break
		}
		m.setProgress("改日志", i+1, len(w.Files))
	}
	end()
	if err != nil {
		return fail(err)
	}
	end = m.stage("检查", len(w.Files), &r)
	for j, x := range w.Files {
		l := x.Log
		var expected []byte
		if x.New {
			expected, err = readHead(ctx, snapshotPath(dir, j), l.Format == "jsonl.zst")
			if err == nil {
				expected, err = patchedHead(expected, l)
			}
		} else {
			old := b.plan.Logs[x.Index]
			expected, err = readHead(ctx, snapshotPath(b.dir, x.Index), old.Format == "jsonl.zst")
			if err == nil && r.RestoreCase == "B" {
				expected = paddedRestoreHead(expected, old.HeadGrowth)
			}
		}
		if err != nil {
			break
		}
		var actual []byte
		actual, err = readHead(ctx, l.Path, l.Format == "jsonl.zst")
		if err != nil {
			break
		}
		m.setProgress("检查", j+1, len(w.Files))
		if !bytes.Equal(expected, actual) {
			err = errRolloutChanged
			break
		}
	}
	end()
	if err != nil {
		return fail(err)
	}
	snapshot.PostFiles, snapshot.PostStores, err = restoreStamps(snapshot)
	if err != nil {
		return fail(err)
	}
	snapshot.Done = true
	if err = saveJSON(filepath.Join(dir, "restore.json"), snapshot); err != nil {
		return fail(err)
	}
	b.step.State = "rolledBack"
	r.State = "rolledBack"
	if err = b.save(); err != nil {
		return fail(err)
	}
	return r, nil
}

// RestoreLinkedPreview 和显式确认共用相同的快照判断，恢复前再次盘点。
func (m *Manager) RestoreLinkedSnapshot(ctx context.Context, id string, execute, configChanged bool) (Report, error) {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return Report{}, err
	}
	defer done()
	unlock, err := m.lock(ctx)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	b, err := m.openOwnedBatch(id, true)
	if err != nil {
		return Report{}, err
	}
	if b.plan.Version != 2 {
		return Report{}, errors.New("旧批次缺少整份配置快照，请使用原批次恢复记录")
	}
	if b.step.State != "complete" {
		return Report{}, errors.New("该批次未处于可还原的完成状态")
	}
	return m.restoreCompleted(ctx, b, execute, configChanged)
}
func (m *Manager) UndoLinkedRestore(ctx context.Context, id string) error {
	return m.undoRestore(ctx, id, true)
}
func (m *Manager) UndoManualRestore(ctx context.Context, id string) error {
	return m.undoRestore(ctx, id, false)
}
func (m *Manager) undoRestore(ctx context.Context, id string, linked bool) error {
	ctx, done, err := m.start(ctx, id)
	if err != nil {
		return err
	}
	defer done()
	unlock, err := m.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	b, err := m.openOwnedBatch(id, linked)
	if err != nil {
		return err
	}
	return m.undoRestoreBatch(ctx, b)
}

func (m *Manager) undoRestoreBatch(ctx context.Context, b *batch) error {
	var err error
	if b.step.State != "rolledBack" && b.step.State != "restoring" {
		return ErrNoRestoreSnapshot
	}
	if err = m.idle(ctx, b.plan.allStores()); err != nil {
		return err
	}
	dir := filepath.Join(b.dir, "before-restore")
	var snapshot restoreSnapshot
	if err = ReadPrivateRecord(dir, "restore.json", &snapshot); err != nil {
		return err
	}
	defer m.invalidateLogs(snapshot.Files)
	if snapshot.Done {
		files, stores, e := restoreStamps(snapshot)
		if e != nil {
			return e
		}
		if !slices.Equal(files, snapshot.PostFiles) || !maps.Equal(stores, snapshot.PostStores) {
			return errors.New("还原后日志或数据库已有新写入，已保留当前状态")
		}
	}
	if err = rollbackRestore(ctx, dir, snapshot); err != nil {
		return err
	}
	b.step.State = "complete"
	if err = b.save(); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}
