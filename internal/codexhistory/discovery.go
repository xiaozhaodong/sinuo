package codexhistory

// 目录候选改写自 codex-threadripper v0.3.6 src/stores.rs。
// 许可见 THIRD_PARTY_NOTICES.txt。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

type Discovery struct {
	Home              string   `json:"home"`
	Target            string   `json:"target"`
	ProviderSource    string   `json:"providerSource"`
	SQLiteSource      string   `json:"sqliteSource"`
	SQLitePath        string   `json:"sqlitePath"`
	Profile           string   `json:"profile"`
	ConfigFingerprint string   `json:"configFingerprint"`
	ConfigPaths       []string `json:"configPaths"`
	Stores            []Store  `json:"stores"`
	SelectionReason   string   `json:"selectionReason,omitempty"`
}

type Store struct {
	ModifiedAt         time.Time  `json:"modifiedAt,omitzero"`
	ThreadCount        *int       `json:"threadCount,omitempty"`
	Stale              bool       `json:"stale,omitempty"`
	Path               string     `json:"path"`
	Identity           string     `json:"identity"`
	Source             string     `json:"source"`
	Home               string     `json:"home,omitempty"`
	Target             string     `json:"target,omitempty"`
	Candidate          bool       `json:"candidate"`
	Uses               []StoreUse `json:"uses,omitempty"`
	Aliases            []string   `json:"aliases,omitempty"`
	ConflictingAliases bool       `json:"conflictingAliases,omitempty"`
}

type StoreUse struct {
	Path              string `json:"path"`
	Client            string `json:"client"`
	Target            string `json:"target,omitempty"`
	ProviderSource    string `json:"providerSource,omitempty"`
	Profile           string `json:"profile,omitempty"`
	Uncertain         string `json:"uncertain,omitempty"`
	configFingerprint string
	profileOverride   string
}

func discover(ctx context.Context, home, profile string) (Discovery, error) {
	return discoverWithProcesses(ctx, home, profile, inspectCodexProcesses)
}

func discoverWithProcesses(ctx context.Context, home, profile string, inspect func(context.Context, string, []Store) ([]processStore, error)) (Discovery, error) {
	result, err := discoverConfig(home, profile)
	if err != nil {
		return Discovery{}, err
	}
	home = result.Home

	byIdentity := make(map[string]int)
	addStore := func(path, source string) (int, error) {
		path, err := canonicalPath(path)
		if err != nil {
			return -1, err
		}
		identity, _, info, err := fileMetadata(path)
		if errors.Is(err, os.ErrNotExist) {
			return -1, nil
		}
		if err != nil {
			return -1, fmt.Errorf("检查 Codex 数据库 %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return -1, fmt.Errorf("Codex 数据库 %s 不是普通文件", path)
		}
		if i, ok := byIdentity[identity]; ok {
			store := &result.Stores[i]
			if !samePath(store.Path, path) && !slices.Contains(store.Aliases, path) {
				store.Aliases = append(store.Aliases, path)
			}
			return i, nil
		}
		i := len(result.Stores)
		byIdentity[identity] = i
		result.Stores = append(result.Stores, Store{
			Home: home, Path: path, Identity: identity, Source: source, ModifiedAt: info.ModTime(), Stale: time.Since(info.ModTime()) > 90*24*time.Hour,
			Target: result.Target, Candidate: true,
		})
		return i, nil
	}

	primary, err := addStore(result.SQLitePath, result.SQLiteSource)
	if err != nil {
		return Discovery{}, err
	}
	if _, err := addStore(filepath.Join(home, stateDBName), "CLI 默认路径"); err != nil {
		return Discovery{}, err
	}
	if _, err := addStore(filepath.Join(home, "sqlite", stateDBName), "App 候选路径"); err != nil {
		return Discovery{}, err
	}
	observed, err := inspect(ctx, home, result.Stores)
	if err != nil {
		return Discovery{}, fmt.Errorf("无法核对 Codex 打开的数据库: %w", err)
	}
	sort.SliceStable(observed, func(i, j int) bool { return observed[i].path < observed[j].path })
	observedCount := 0
	for _, process := range observed {
		openedPath, err := canonicalPath(process.path)
		if err != nil {
			return Discovery{}, err
		}
		i, err := addStore(openedPath, "Codex 进程实际打开的路径")
		if err != nil {
			return Discovery{}, err
		}
		if i < 0 {
			continue
		}
		store := &result.Stores[i]
		use := process.evidence
		use.Path = openedPath
		if len(store.Uses) == 0 {
			observedCount++
			if !samePath(store.Path, openedPath) {
				oldPath := store.Path
				store.Path = openedPath
				store.Aliases = slices.DeleteFunc(store.Aliases, func(p string) bool { return samePath(p, openedPath) })
				store.Aliases = append(store.Aliases, oldPath)
				store.Source = "Codex 进程实际打开的路径"
			}
		} else if !samePath(store.Path, openedPath) {
			store.ConflictingAliases = true
		}
		if !slices.Contains(store.Uses, use) {
			store.Uses = append(store.Uses, use)
		}
		store.Candidate = false
	}
	var targets []string
	for i := range result.Stores {
		store := &result.Stores[i]
		// 某些候选可能来自旧版本，无法识别时展示未知数量。
		if conn, err := openHistoryDB(store.Path, "ro"); err == nil {
			var n int
			if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM threads").Scan(&n); err == nil {
				store.ThreadCount = &n
			}
			conn.Close()
		}
		sort.Slice(store.Uses, func(a, b int) bool { return useOrder(store.Uses[a]) < useOrder(store.Uses[b]) })
		sort.Strings(store.Aliases)
		if len(store.Uses) == 0 {
			if observedCount == 0 && i == primary && (len(result.Stores) == 1 || result.SQLiteSource != "CODEX_HOME 默认目录") {
				store.Candidate = false
			}
			continue
		}
		store.Target = store.Uses[0].Target
		for j := range store.Uses {
			use := &store.Uses[j]
			if store.ConflictingAliases {
				use.Uncertain = "同一 SQLite 文件经不同路径打开，可能有独立 WAL"
			}
			if use.Uncertain != "" || use.Target != store.Target {
				store.Target = ""
			}
		}
		targets = append(targets, store.Target)
	}
	switch {
	case len(result.Stores) == 0:
		result.SelectionReason = "未找到 Codex 数据库"
	case slices.Contains(targets, ""):
		result.SelectionReason = "部分在用数据库的目标 provider 或实际路径无法唯一确定，请核对进程依据"
	case slices.ContainsFunc(targets, func(target string) bool { return target != result.Target }):
		result.SelectionReason = "所见客户端的目标 provider 与当前配置选择不同，请分别按实际目标预览"
	case observedCount > 1:
		result.SelectionReason = "发现多个在用数据库，请确认本次同步范围"
	case observedCount == 0 && (primary < 0 || result.Stores[primary].Candidate):
		result.SelectionReason = "未观察到 Codex 打开的数据库，请从候选中确认实际使用的库"
	}
	sort.SliceStable(result.Stores, func(i, j int) bool {
		a, b := result.Stores[i], result.Stores[j]
		if a.Candidate != b.Candidate {
			return !a.Candidate
		}
		return a.Path < b.Path
	})
	return result, nil
}

func discoverConfig(home, profile string) (Discovery, error) {
	if home == "" {
		return Discovery{}, fmt.Errorf("未指定 Codex home")
	}
	home, err := canonicalPath(home)
	if err != nil {
		return Discovery{}, fmt.Errorf("定位 Codex home: %w", err)
	}
	workDir, err := os.Getwd()
	if err != nil {
		return Discovery{}, fmt.Errorf("读取当前工作目录: %w", err)
	}
	config, err := resolveCodexConfig(home, profile, os.Getenv("CODEX_SQLITE_HOME"), workDir)
	if err != nil {
		return Discovery{}, err
	}
	return Discovery{
		Home: home, Target: config.target, ProviderSource: config.providerSource,
		SQLiteSource: config.sqliteSource, SQLitePath: config.sqlitePath, Profile: config.profile,
		ConfigFingerprint: config.fingerprint, ConfigPaths: append([]string{}, config.configPaths...),
		Stores: []Store{},
	}, nil
}

func canonicalPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, os.ErrNotExist) {
		return canonical, err
	}
	// 目标路径本身尚未创建时，向上解析最近存在的祖先目录，确保目录创建前后规范路径一致；
	// 若已存在的祖先是悬空软链或不可访问，原样返回错误，与配置写入端保持一致。
	var tail []string
	cur := path
	for {
		if _, lerr := os.Lstat(cur); lerr == nil {
			resolved, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return "", rerr
			}
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for _, seg := range slices.Backward(tail) {
				parts = append(parts, seg)
			}
			return filepath.Join(parts...), nil
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", lerr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return path, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func useOrder(use StoreUse) string {
	return strings.Join([]string{use.Path, use.Client, use.Profile, use.Target, use.ProviderSource, use.Uncertain}, "\x00")
}
