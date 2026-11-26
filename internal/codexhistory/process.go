package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type processStore struct {
	path     string
	evidence StoreUse
}

type codexProcess struct {
	writerHome string
	pid        int
	executable string
	workDir    string
	launch     processLaunch
}

type processLaunch struct {
	known      bool
	appServer  bool
	home       string
	userHome   string
	sqliteHome string
	profile    string
	provider   string
	uncertain  string
}

type openedFile struct {
	pid     int
	command string
	path    string
	access  string
}

func inspectCodexProcesses(ctx context.Context, home string, stores []Store) ([]processStore, error) {
	processes, files, err := codexOpenFiles(ctx, stores)
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		observeWriterHome(ctx, home, processes)
	}
	observed := scopedOpenStores(home, stores, processes, files)
	images := map[int]writerBinary{}
	for i := range observed {
		use := &observed[i].evidence
		pid := use.observedPID
		if pid == 0 {
			continue
		}
		image, ok := images[pid]
		if !ok {
			image = observedWriterImage(ctx, processes[pid])
			images[pid] = image
		}
		use.image, use.observedPID = image, 0
	}
	return observed, ctx.Err()
}

func scopedOpenStores(home string, stores []Store, processes map[int]codexProcess, files []openedFile) []processStore {
	var observed []processStore
	type processPath struct {
		pid  int
		path string
	}
	seen := make(map[processPath]bool)
	for _, file := range files {
		process, found := processes[file.pid]
		if !found {
			continue
		}
		path := statePathForHandle(file.path)
		ref := processPath{file.pid, path}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		knownPath := isKnownStorePath(path, stores)
		if !knownPath && !looksLikeStateDB(path) {
			continue
		}
		processHome := process.codexHome()
		if !knownPath && (processHome == "" || !samePath(home, processHome)) {
			continue
		}
		evidence := processUse(process, processHome, home)
		observed = append(observed, processStore{path: path, evidence: evidence})
	}
	return observed
}

func isKnownStorePath(path string, stores []Store) bool {
	return slices.ContainsFunc(stores, func(store Store) bool {
		return samePath(path, store.Path) || slices.ContainsFunc(store.Aliases, func(alias string) bool { return samePath(path, alias) })
	})
}

func processUse(process codexProcess, processHome, home string) StoreUse {
	use := StoreUse{Client: process.client()}
	if samePath(process.writerHome, home) || processHome != "" && samePath(processHome, home) {
		use.observedPID = process.pid
	}
	switch {
	case !process.launch.known || processHome == "":
		use.Uncertain = "无法读取客户端启动配置"
		return use
	case !samePath(processHome, home):
		use.Uncertain = "该进程使用不同的 CODEX_HOME"
		return use
	case process.launch.uncertain != "":
		use.Uncertain = process.launch.uncertain
		return use
	}
	config, err := resolveCodexConfig(home, process.launch.profile, process.launch.sqliteHome, process.workDir)
	if err != nil {
		use.Uncertain = "无法解析客户端所用配置: " + err.Error()
		return use
	}
	use.Target = config.target
	use.ProviderSource = config.providerSource
	use.Profile = config.profile
	use.configFingerprint = config.fileFingerprint
	use.profileOverride = process.launch.profile
	if process.launch.provider != "" {
		use.Target = process.launch.provider
		use.ProviderSource = "进程 --config model_provider"
	}
	return use
}

func verifyStoreUse(home string, use StoreUse) error {
	if use.configFingerprint == "" {
		return nil
	}
	config, err := resolveCodexConfig(home, use.profileOverride, "", home)
	if err != nil {
		return err
	}
	if config.fileFingerprint != use.configFingerprint {
		return fmt.Errorf("客户端 %s 使用的配置已变化，请重新盘点: %s", use.Client, use.Path)
	}
	return nil
}

func (p codexProcess) client() string {
	command := strings.ToLower(p.executable)
	base := strings.ToLower(filepath.Base(command))
	if strings.Contains(command, ".app"+string(filepath.Separator)) || strings.HasPrefix(base, "codex helper") || strings.HasPrefix(base, "codex app") {
		return "Codex App"
	}
	if p.launch.appServer || strings.Contains(base, "app-server") {
		return "Codex app-server"
	}
	return "Codex CLI"
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isCodexExecutable(command string) bool {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(command)), ".exe")
	switch base {
	case "codex", "codex-cli", "codex-app", "codex app", "codex app-server", "codex-app-server", "codex-real":
		return true
	}
	return strings.HasPrefix(base, "codex helper") ||
		strings.HasPrefix(base, "codex-aarch64-") || strings.HasPrefix(base, "codex-arm64-") || strings.HasPrefix(base, "codex-x86_64-")
}

func (p codexProcess) codexHome() string {
	if !p.launch.known {
		return ""
	}
	home := p.launch.home
	if home == "" {
		userHome := p.launch.userHome
		if userHome == "" {
			var err error
			userHome, err = os.UserHomeDir()
			if err != nil {
				return ""
			}
		}
		home = filepath.Join(userHome, ".codex")
	}
	if !filepath.IsAbs(home) && p.workDir == "" {
		return ""
	}
	home, err := canonicalPath(resolveConfigPath(p.workDir, home))
	if err != nil {
		return ""
	}
	return home
}

func readProcessLaunch(args, environment []string) processLaunch {
	launch := processLaunch{known: true}
	for _, variable := range environment {
		key, value, found := strings.Cut(variable, "=")
		if !found {
			continue
		}
		switch key {
		case "CODEX_HOME":
			launch.home = value
		case "CODEX_SQLITE_HOME":
			launch.sqliteHome = value
		case "HOME":
			launch.userHome = value
		}
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		key, value, hasValue := strings.Cut(arg, "=")
		switch key {
		case "app-server":
			launch.appServer = true
		case "--profile", "-p":
			if !hasValue && i+1 < len(args) {
				i++
				value = args[i]
			}
			if !validCodexProfile(value) {
				launch.uncertain = "客户端 profile 参数无法识别"
			}
			launch.profile = value
		case "--config", "-c":
			if !hasValue && i+1 < len(args) {
				i++
				value = args[i]
			}
			launch.applyConfigOverride(value)
		case "--oss", "--local-provider":
			launch.uncertain = "客户端设有本地 provider 启动参数"
		default:
			if strings.HasPrefix(arg, "-c") && !strings.HasPrefix(arg, "--") {
				launch.applyConfigOverride(arg[2:])
			} else if strings.HasPrefix(arg, "-p") && !strings.HasPrefix(arg, "--") {
				launch.profile = arg[2:]
				if !validCodexProfile(launch.profile) {
					launch.uncertain = "客户端 profile 参数无法识别"
				}
			}
		}
	}
	return launch
}

func (p *processLaunch) applyConfigOverride(argument string) {
	key, raw, ok := strings.Cut(argument, "=")
	key = strings.TrimSpace(key)
	if !ok {
		p.uncertain = "客户端含无法识别的配置覆盖"
		return
	}
	switch {
	case key == "model_provider":
		var values map[string]any
		if err := toml.Unmarshal([]byte("v = "+raw), &values); err == nil {
			p.provider, ok = values["v"].(string)
			if !ok || strings.TrimSpace(p.provider) == "" {
				p.uncertain = "客户端 model_provider 覆盖无法识别"
			}
		} else if validCodexProfile(strings.TrimSpace(raw)) {
			p.provider = strings.TrimSpace(raw)
		} else {
			p.uncertain = "客户端 model_provider 覆盖无法识别"
		}
	case key == "profile" || strings.HasPrefix(key, "profiles.") || strings.HasPrefix(key, "model_provider."):
		p.uncertain = "客户端含额外的 profile 或 provider 配置覆盖"
	}
}

func looksLikeStateDB(path string) bool {
	return filepath.Base(statePathForHandle(path)) == stateDBName
}

func statePathForHandle(path string) string {
	// lsof/readlink 可能用后缀标记仍打开但已删除的文件。
	path = strings.TrimSuffix(path, " (deleted)")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if strings.HasSuffix(path, suffix) {
			return strings.TrimSuffix(path, suffix)
		}
	}
	return path
}

func storeResources(stores []Store) ([]string, error) {
	var paths []string
	for _, store := range stores {
		for _, path := range append([]string{store.Path}, store.Aliases...) {
			for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
				resource := path + suffix
				if info, err := os.Stat(resource); err == nil && info.Mode().IsRegular() {
					if !slices.Contains(paths, resource) {
						paths = append(paths, resource)
					}
				} else if errors.Is(err, os.ErrNotExist) && suffix != "" {
					continue
				} else if err != nil {
					return nil, err
				} else {
					return nil, fmt.Errorf("数据库或旁文件不是普通文件: %s", resource)
				}
			}
		}
	}
	return paths, nil
}

func checkIdle(ctx context.Context, stores []Store) error {
	return checkIdleWithProcesses(ctx, stores, openedStoreFiles, activeCodexProcesses)
}

func checkIdleWithProcesses(ctx context.Context, stores []Store, inspectFiles func(context.Context, []string) ([]openedFile, error), inspectActive func(context.Context) (map[int]codexProcess, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(stores) == 0 {
		return nil
	}
	for _, store := range stores {
		for _, path := range append([]string{store.Path}, store.Aliases...) {
			identity, _, _, err := fileMetadata(path)
			if err != nil {
				return fmt.Errorf("复核数据库身份 %s: %w", path, err)
			}
			if identity != store.Identity {
				return fmt.Errorf("数据库身份已变化: %s", path)
			}
		}
	}
	resources, err := storeResources(stores)
	if err != nil {
		return fmt.Errorf("无法核对数据库旁文件: %w", err)
	}
	files, err := inspectFiles(ctx, resources)
	if err != nil && ctx.Err() == nil {
		// 本进程关闭 SQLite 连接时可能恰好移除 WAL/SHM。主库身份依旧必须匹配。
		if latest, statErr := storeResources(stores); statErr == nil && !slices.Equal(latest, resources) {
			files, err = inspectFiles(ctx, latest)
		}
	}
	if err != nil {
		return fmt.Errorf("无法确认数据库已退出使用: %w", err)
	}
	for _, file := range files {
		if file.pid != os.Getpid() && (isCodexExecutable(file.command) || file.access != "r") {
			return fmt.Errorf("进程 %s（PID %d）仍在使用 Codex 数据库: %s", filepath.Base(file.command), file.pid, file.path)
		}
	}

	// 也检查已启动但还没打开数据库、或者暂时关闭数据库句柄的客户端。
	active, err := inspectActive(ctx)
	if err != nil {
		return fmt.Errorf("无法核对 Codex 进程状态: %w", err)
	}
	for _, process := range active {
		if process.pid == os.Getpid() {
			continue
		}
		home := process.codexHome()
		for _, store := range stores {
			if store.Home != "" && (home == "" || samePath(home, store.Home)) {
				return fmt.Errorf("%s（PID %d）仍在运行，请完全退出后重试", process.client(), process.pid)
			}
		}
	}
	return nil
}

func observedWriterImage(ctx context.Context, p codexProcess) writerBinary {
	if !filepath.IsAbs(p.executable) {
		return writerBinary{}
	}
	f, err := openWriterImage(p.executable)
	if err != nil {
		return writerBinary{}
	}
	defer f.Close()
	stamp, err := binaryStamp(p.executable, f)
	if err != nil || !matchesRunningImage(ctx, p.pid, stamp) {
		return writerBinary{}
	}
	return stamp
}
