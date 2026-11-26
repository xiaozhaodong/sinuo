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
	writers            []writerBinary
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
	observedPID       int
	image             writerBinary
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
	d, err := discoverWithProcesses(ctx, home, profile, inspectCodexProcesses)
	if err != nil {
		return d, err
	}
	cache := map[string]writerBinary{}
	for i := range d.Stores {
		store := &d.Stores[i]
		for _, use := range store.Uses {
			path := use.image.Path
			b, ok := cache[path]
			if !ok {
				b = identifyWriter(ctx, path, writerReleaseHashes)
				cache[path] = b
			}
			if b != use.image {
				b = writerBinary{}
			}
			store.writers = mergeWriterBinaries(store.writers, []writerBinary{b})
		}
	}
	return d, ctx.Err()
}

func discoverWithProcesses(ctx context.Context, home, profile string, inspect func(context.Context, string, []Store) ([]processStore, error)) (Discovery, error) {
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
	result := Discovery{
		Home: home, Target: config.target, ProviderSource: config.providerSource,
		SQLiteSource: config.sqliteSource, SQLitePath: config.sqlitePath, Profile: config.profile,
		ConfigFingerprint: config.fingerprint, ConfigPaths: append([]string{}, config.configPaths...),
		Stores: []Store{},
	}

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
			Home: home, Path: path, Identity: identity, Source: source,
			Target: config.target, Candidate: true,
		})
		return i, nil
	}

	primary, err := addStore(config.sqlitePath, config.sqliteSource)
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
		sort.Slice(store.Uses, func(a, b int) bool { return useOrder(store.Uses[a]) < useOrder(store.Uses[b]) })
		sort.Strings(store.Aliases)
		if len(store.Uses) == 0 {
			if observedCount == 0 && i == primary && (len(result.Stores) == 1 || config.sqliteSource != "CODEX_HOME 默认目录") {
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

func canonicalPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil
	}
	return canonical, err
}

func useOrder(use StoreUse) string {
	return strings.Join([]string{use.Path, use.Client, use.Profile, use.Target, use.ProviderSource, use.Uncertain}, "\x00")
}

// 仅认可已核对锁协议的官方 CLI 和 app-server。摘要针对可执行文件本身，
// 来自 https://github.com/openai/codex/releases/tag/rust-v0.171.0 的各平台发布件。
// Unix .zst 先对照 release asset 的 SHA-256，再解压取摘要；Windows 对照 .exe。
var writerReleaseHashes = map[string]bool{
	"fc8d77cf7585aded2b9bc487dad29c4ee2f066123e4e76dd3b17653a8322ce42": true, // codex darwin/arm64
	"0cc2c99ee61041ecde0c848f85861ea9cb6e45c5c136fd66383a7eb2198e307c": true, // codex darwin/amd64
	"9ba12ec7712e2905b2ea00791f4ebddc9528629cc955d11d25272de445e10643": true, // codex linux-musl/arm64
	"b76a027d6b210f9a8da7aaf321dd235c700f0ef7a794d4a5314b9af6c134f0f0": true, // codex linux-musl/amd64
	"33a3248aa0f0b31b69a987658915517b0faed6498956ad823396353845033730": true, // codex windows/arm64
	"cefea4ffee1fff04983a99c0dda99944d8b380e891e740a28b32f4b815a6e0b7": true, // codex windows/amd64
	"ed05f1f2c1b94b9e3dc63e25699c4d2b76acc379ff071e4544e44477d34dc0d4": true, // codex-app-server darwin/arm64
	"f81d88ee94a8dc546c6eab1a6ad7e210ac5fad86f8b21279869546a71f13e137": true, // codex-app-server darwin/amd64
	"853977850e5b4c0803a3f19d582f4db40d579e8ed4a86917a71e76020266ecf0": true, // codex-app-server linux-musl/arm64
	"bf253b5bfe0c602e58e2cd7c35c679ab652f7eb9ab0d4320fdd9caf220f76244": true, // codex-app-server linux-musl/amd64
	"6ea461e5089e5868fc1a105d54dc312f215a1eb723868c45db15d04777fcc96e": true, // codex-app-server windows/arm64
	"ed5fae3b2cc4aaa2d41762ed5748d5fb28da2c7d00d65db6f75f458593483ea4": true, // codex-app-server windows/amd64
}

var errUnknownWriter = errors.New("未确认在用客户端为已核验的官方 Codex 0.171.0，跳过日志写入。请在客户端打开该库时刷新状态或核对批次，再完全退出客户端")

// 凭证来自实际打开该库的客户端。退出后凭证随预览和私有批次保留。
// 通过身份和系统变更时间识别安装升级或原位修改，锁文件残留不能产生凭证。
type writerBinary struct {
	Path, Identity string
	Change         int64
}

func binaryStamp(path string, f *os.File) (writerBinary, error) {
	id, _, named, err := fileMetadata(path)
	if err != nil {
		return writerBinary{}, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, named) {
		return writerBinary{}, errUnknownWriter
	}
	change, err := publicationChangeTime(f, info)
	return writerBinary{path, id, change}, err
}

func identifyWriter(ctx context.Context, path string, known map[string]bool) writerBinary {
	if !filepath.IsAbs(path) {
		return writerBinary{}
	}
	f, err := openWriterImage(path)
	if err != nil {
		return writerBinary{}
	}
	defer f.Close()
	before, err := binaryStamp(path, f)
	if err != nil {
		return writerBinary{}
	}
	hash, err := rolloutFileDigest(ctx, f)
	if err != nil || !known[hash] {
		return writerBinary{}
	}
	after, err := binaryStamp(path, f)
	if err != nil || after != before {
		return writerBinary{}
	}
	return before
}

func checkWriterBinaries(binaries []writerBinary) error {
	if len(binaries) == 0 {
		return errUnknownWriter
	}
	for _, b := range binaries {
		if b.Path == "" {
			return errUnknownWriter
		}
		f, err := openWriterImage(b.Path)
		if err != nil {
			return errors.Join(errUnknownWriter, err)
		}
		current, err := binaryStamp(b.Path, f)
		err = errors.Join(err, f.Close())
		if err != nil || current != b {
			return errors.Join(errUnknownWriter, err)
		}
	}
	return nil
}

func mergeWriterBinaries(a, b []writerBinary) []writerBinary {
	all := append(slices.Clone(a), b...)
	slices.SortFunc(all, func(a, b writerBinary) int { return strings.Compare(a.Path, b.Path) })
	return slices.Compact(all)
}

func openWriterImage(path string) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errUnknownWriter
	}
	return os.OpenFile(path, os.O_RDONLY|rolloutOpenFlags, 0)
}
