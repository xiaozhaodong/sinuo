package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// 同时观察主库与 WAL。新提交可能只改变 WAL，而主库文件维持原样。
func dbStamp(s Store) (string, error) {
	var parts []any
	for i, path := range []string{s.Path, s.Path + "-wal", s.Path + "-shm", s.Path + "-journal"} {
		link, err := os.Lstat(path)
		if i > 0 && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !link.Mode().IsRegular() {
			return "", fmt.Errorf("库或旁文件路径不安全 %s", path)
		}
		if i > 0 {
			count, err := fileLinkCount(path, link)
			if err != nil {
				return "", err
			}
			if count != 1 {
				return "", fmt.Errorf("库旁文件有额外的硬链接 %s", path)
			}
		}
		if i == 2 {
			continue
		} // SHM 的读锁区由 SQLite 自己维护。
		id, _, info, err := fileMetadata(path)
		if err != nil {
			return "", err
		}
		if i == 1 && info.Size() == 0 {
			continue
		} // 只读 WAL 连接可创建空占位。
		if i == 0 && id != s.Identity {
			return "", fmt.Errorf("库文件身份已变化 %s", s.Path)
		}
		parts = append(parts, []any{id, info.Size(), info.ModTime().UnixNano()})
	}
	return digest(parts), nil
}

func buildPlan(ctx context.Context, d Discovery, profile string, selection []string) (*plan, Report, error) {
	return buildPlanForTarget(ctx, d, profile, selection, "")
}

func buildPlanForTarget(ctx context.Context, d Discovery, profile string, selection []string, explicitTarget string) (*plan, Report, error) {
	original := d.Target
	selectedTarget := ""
	var source string
	if explicitTarget == "" {
		for _, s := range d.Stores {
			if !slices.Contains(selection, s.Identity) {
				continue
			}
			target := storeTarget(d, s)
			if selectedTarget != "" && selectedTarget != target {
				return nil, Report{}, errors.New("所选库的客户端目标不同，请分别预览")
			}
			selectedTarget = target
			if len(s.Uses) > 0 {
				source = s.Uses[0].ProviderSource
			}
		}
	}
	if explicitTarget != "" {
		d.Target, d.ProviderSource = explicitTarget, "本次客户端接入"
	} else if selectedTarget != "" && selectedTarget != d.Target {
		d.Target, d.ProviderSource = selectedTarget, source
	}
	r := Report{State: "preview", Discovery: d, Logs: LogSummary{Skipped: map[string]int{}}}
	p := &plan{Version: 2, OriginalProvider: original, ConfigPaths: d.ConfigPaths, Profile: profile, Target: d.Target, ConfigHash: d.ConfigFingerprint, Blocked: map[string]bool{}}
	want := map[string]bool{}
	for _, id := range selection {
		want[id] = true
	}
	if len(want) == 0 && (explicitTarget == "" || len(d.Stores) > 0) {
		return nil, r, errors.New("请确认至少一份当前在用库")
	}
	for _, s := range d.Stores {
		selected := want[s.Identity]
		if !selected && s.Candidate {
			continue
		}
		if selected {
			if s.ConflictingAliases {
				return nil, r, fmt.Errorf("同一库存在冲突的 WAL 路径 %s", s.Path)
			}
			if explicitTarget == "" && s.Target != "" && s.Target != d.Target {
				return nil, r, fmt.Errorf("库 %s 的目标与当前选择不一致或无法确定，请核对 profile", s.Path)
			}
			for _, u := range s.Uses {
				if explicitTarget == "" && u.Target != "" && u.Target != d.Target {
					return nil, r, fmt.Errorf("库 %s 的客户端目标冲突", s.Path)
				}
			}
			delete(want, s.Identity)
		}
		stamp, err := dbStamp(s)
		if err != nil {
			return nil, r, err
		}
		rows, st, err := readThreads(ctx, s.Path, d.Target)
		if err != nil {
			return nil, r, err
		}
		ready, err := backfillReady(ctx, s.Path)
		if err != nil {
			return nil, r, err
		}
		end, err := dbStamp(s)
		if err != nil {
			return nil, r, err
		}
		if stamp != end {
			return nil, r, fmt.Errorf("读取期间库发生写入，请刷新 %s", s.Path)
		}
		p.Stores = append(p.Stores, storePlan{s, rows, stamp, selected})
		if selected {
			r.Stores = append(r.Stores, StoreReport{Store: s, StoreStatus: st, Backfilling: !ready})
		}
	}
	if len(want) > 0 {
		return nil, r, errors.New("所选库已不在当前盘点范围，请刷新状态")
	}
	sort.Slice(p.Stores, func(i, j int) bool { return p.Stores[i].Store.Path < p.Stores[j].Store.Path })
	if err := collectLogs(ctx, d, p); err != nil {
		return nil, r, err
	}
	summarize(p, &r)
	for _, db := range p.Stores {
		if db.Selected {
			if st, err := os.Stat(db.Store.Path); err == nil {
				r.BackupBytes += st.Size()
			}
		}
	}
	for _, path := range p.ConfigPaths {
		if st, err := os.Stat(path); err == nil {
			r.BackupBytes += st.Size()
		}
	}
	if len(p.Blocked) > 0 {
		for i := range r.Stores {
			r.Stores[i].Expected = 0
			r.Stores[i].ChangesByProvider = nil
		}
	}
	return p, r, nil
}

func logKey(l Rollout) string {
	if l.Identity != "" {
		return "file:" + l.Identity
	}
	if l.Path != "" {
		return "path:" + l.Path
	}
	return "id:" + l.ID
}

func collectLogs(ctx context.Context, d Discovery, p *plan) error {
	type reference struct{ home, path, id string }
	seen := map[reference]bool{}
	files := map[string]int{}
	total, done := 0, 0
	for _, db := range p.Stores {
		if db.Selected {
			total += len(db.Rows)
		}
	}
	scans := scanFrom(ctx)
	homes := map[string]map[string]bool{}
	for _, db := range p.Stores {
		if !db.Selected {
			continue
		}
		home := db.Store.Home
		if home == "" {
			home = d.Home
		}
		for _, row := range db.Rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			done++
			if scans != nil {
				scans.progress("扫描会话日志", done, total)
			}
			if homes[home] == nil {
				homes[home] = map[string]bool{}
			}
			homes[home][row.ID] = true
			ref := reference{home, row.RolloutPath, row.ID}
			if seen[ref] {
				continue
			}
			seen[ref] = true
			l, err := inspectFixed(ctx, home, row.ID, row.RolloutPath, d.Target)
			if err != nil {
				return err
			}
			key := logKey(l)

			index, exists := files[key]
			if !exists {
				index = len(p.Logs)
			}
			locationReason := l.Reason
			if l.Identity != "" && l.Reason != errUnsafeRolloutFile.Error() {
				locationReason = ""
			}
			p.Refs = append(p.Refs, logReference{home, row.RolloutPath, row.ID, l.Path, locationReason, index})
			if i, ok := files[key]; ok {
				if p.Logs[i].ID != row.ID {
					p.Logs[i].Action = "block"
					p.Logs[i].Reason = "同一文件被不同线程 ID 引用"
				}
				continue
			}
			files[key] = len(p.Logs)
			p.Logs = append(p.Logs, l)
		}
	}
	for _, home := range slices.Sorted(maps.Keys(homes)) {
		ids := homes[home]
		for _, name := range []string{"sessions", "archived_sessions"} {
			root := filepath.Join(home, name)
			err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
				if errors.Is(err, os.ErrNotExist) && path == root {
					return nil
				}
				if err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if !entry.Type().IsRegular() || !(strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst")) {
					return nil
				}
				identity, _, _, err := fileMetadata(path)
				if err != nil {
					return err
				}
				if _, known := files["file:"+identity]; known {
					return nil
				}
				l, err := inspectFixed(ctx, home, "", path, d.Target)
				if err != nil {
					return err
				}
				if l.ID == "" && l.Action != "aligned" && l.Action != "update" {
					base := strings.TrimSuffix(strings.TrimSuffix(entry.Name(), ".zst"), ".jsonl")
					if len(base) >= 36 {
						suffix := base[len(base)-36:]
						if ids[suffix] {
							l.ID = suffix
						}
					}
				}
				if !ids[l.ID] {
					return nil
				}
				l.Extra = true
				files[logKey(l)] = len(p.Logs)
				p.Logs = append(p.Logs, l)
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	// 范围外仅核对索引的文件身份。只将确有共享文件的库带入执行和回填检查。
	outside := map[string][]string{}
	related := p.Stores[:0]
	for _, db := range p.Stores {
		involved := db.Selected
		if !db.Selected {
			for _, row := range db.Rows {
				if err := ctx.Err(); err != nil {
					return err
				}
				if row.RolloutPath == "" {
					continue
				}
				home := db.Store.Home
				if home == "" {
					home = d.Home
				}
				path, id, _, _, _ := resolveRolloutRef(home, row.RolloutPath)
				key := logKey(Rollout{Path: path, Identity: id, ID: row.ID})
				if _, shared := files[key]; !shared {
					continue
				}
				involved = true
				if !slices.Contains(outside[key], db.Store.Path) {
					outside[key] = append(outside[key], db.Store.Path)
				}
			}
		}
		if involved {
			related = append(related, db)
		}
	}
	p.Stores = related
	for i := range p.Logs {
		l := &p.Logs[i]
		if paths := outside[logKey(*l)]; len(paths) > 0 && l.Action == "update" {
			l.Action, l.Reason = "skip", "与范围外在用库共享日志："+strings.Join(paths, "、")
		}
	}
	for _, ref := range p.Refs {
		l := p.Logs[ref.Index]
		if l.Action != "aligned" && l.Action != "update" {
			p.Blocked[ref.ID] = true
		}
	}
	for i := range p.Logs {
		l := &p.Logs[i]
		if p.Blocked[l.ID] && l.Action == "update" {
			l.Action, l.Reason = "block", "同一会话的索引日志无法同步"
		}
	}
	return nil
}

func checkReferences(p *plan, applied bool) error {
	for _, ref := range p.Refs {
		if err := checkReference(p, ref, applied); err != nil {
			return err
		}
	}
	return nil
}

func checkReference(p *plan, ref logReference, applied bool) error {
	l := p.Logs[ref.Index]
	path, id, size, mtime, reason := resolveRolloutRef(ref.Home, ref.Path)
	expected := l.Identity
	if applied && l.Action == "update" && l.Rewrite && l.run != nil {
		expected = l.run.afterIdentity
	}
	if id != expected || path != ref.Resolved || reason != ref.Reason {
		return fmt.Errorf("索引引用的日志已变化 %s · %s", ref.ID, ref.Path)
	}
	expectedSize := l.Size
	if applied && l.Action == "update" {
		expectedSize = l.AfterSize
	}
	if id != "" && (size != expectedSize || !mtime.Equal(l.Mtime)) {
		return fmt.Errorf("日志出现新的写入 %s · %s", ref.ID, ref.Path)
	}
	return nil
}

func summarize(p *plan, r *Report) {
	reasons := map[string]string{}
	for _, ref := range p.Refs {
		if reason := p.Logs[ref.Index].Reason; reason != "" {
			reasons[ref.ID] = reason
		}
	}
	unique := map[string]bool{}
	active, archived := map[string]bool{}, map[string]bool{}
	for _, db := range p.Stores {
		if !db.Selected {
			continue
		}
		for i := range r.Stores {
			s := &r.Stores[i]
			if s.Identity != db.Store.Identity {
				continue
			}
			s.ChangesByProvider = map[string]int{}
			for _, row := range db.Rows {
				unique[row.ID] = true
				if !p.Blocked[row.ID] && row.Provider != p.Target {
					s.ChangesByProvider[row.Provider]++
				}
				if !p.Blocked[row.ID] {
					continue
				}
				r.Excluded = append(r.Excluded, ExcludedRow{reasons[row.ID], row.ID, s.Path, row.Provider, row.Archived})
				if row.Provider != p.Target {
					s.Excluded++
				}
				if row.Archived {
					archived[row.ID] = true
					r.ArchivedExclusions.Rows++
				} else {
					active[row.ID] = true
					r.ActiveExclusions.Rows++
				}
			}
			s.Expected = s.Pending - s.Excluded
		}
	}
	for _, l := range p.Logs {
		r.Logs.TailUpdates += l.TailUpdates
		r.Logs.RiskyRecords += l.RiskyRecords
		if l.Extra {
			r.Logs.Extra++
			if l.Action != "aligned" && l.Action != "update" {
				r.Logs.ExtraSkipped++
			}
		}
		if l.Action == "update" {
			r.BackupBytes += l.Size
			if l.HeadGrowth > 0 {
				r.Logs.GrownFiles++
				r.Logs.GrowthBytes += int64(l.HeadGrowth)
			}
		}
		switch l.Action {
		case "update":
			if r.Logs.ByProvider == nil {
				r.Logs.ByProvider = map[string]int{}
			}
			r.Logs.ByProvider[l.OldProvider]++
			r.Logs.Update++
		case "aligned":
			r.Logs.Aligned++
		case "block":
			r.Logs.Blocked++
			if active[l.ID] {
				r.ActiveExclusions.Files++
			}
			if archived[l.ID] {
				r.ArchivedExclusions.Files++
			}
		case "skip":
			r.Logs.Skipped[l.Reason]++
		}
	}
	r.Unique = len(unique)
	r.ExcludedIDs = len(p.Blocked)
	r.ActiveExclusions.IDs = len(active)
	r.ArchivedExclusions.IDs = len(archived)
}

func backupPath(dir string, kind string, i int) string {
	return filepath.Join(dir, fmt.Sprintf("%s-%06d.bak", kind, i))
}
