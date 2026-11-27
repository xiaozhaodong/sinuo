package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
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
	pid        int
	executable string
	workDir    string
	launch     processLaunch
	desktop    bool // Windows 进程属于桌面端 MSIX 包。
	unverified string
}

type processLaunch struct {
	known      bool
	argsKnown  bool
	appServer  bool
	daemon     bool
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
	return scopedOpenStores(home, stores, processes, files), nil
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
	switch {
	case process.unverified != "":
		use.Uncertain = process.unverified
		return use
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
	if p.managedDaemon() {
		return "Codex app-server"
	}
	if p.isDesktop() {
		return "Codex App"
	}
	if p.launch.appServer || strings.Contains(processBase(p.executable), "app-server") {
		return "Codex app-server"
	}
	return "Codex CLI"
}

func (p codexProcess) isDesktop() bool { return p.desktop || desktopBundle(p.executable) }

func processBase(command string) string {
	return strings.TrimSuffix(path.Base(strings.ToLower(strings.ReplaceAll(command, `\`, "/"))), ".exe")
}

// 识别 .app 内的宿主及 Helper，也接受 WindowsApps 中属于官方包的映像。
func desktopBundle(command string) bool {
	p := strings.ToLower(path.Clean(strings.ReplaceAll(command, `\`, "/")))
	if strings.HasPrefix(p, "/") {
		if strings.Contains(p, "/chatgpt.app/contents/") || strings.Contains(p, "/codex.app/contents/") {
			return true
		}
		_, helper, framework := strings.Cut(p, "/codex framework.framework/")
		return framework && strings.Contains(helper, "/codex (aperitif).app/contents/macos/")
	}
	if len(p) < 3 || p[1:3] != ":/" {
		return false
	}
	_, rest, found := strings.Cut(p, "/windowsapps/")
	pkg, _, nested := strings.Cut(rest, "/")
	return found && nested && strings.HasPrefix(pkg, "openai.codex_") && strings.HasSuffix(pkg, "__2p2nqsd0c76g0")
}

func desktopCandidate(name string) bool {
	base := processBase(name)
	return base == "chatgpt" || base == "codex (aperitif)" || strings.HasPrefix(base, "codex helper") ||
		strings.HasPrefix(base, "chatgpt helper") || strings.HasPrefix(base, "application.com.openai.codex.")
}

func codexDesktopFamily(name string) bool {
	return strings.EqualFold(name, "OpenAI.Codex_2p2nqsd0c76g0")
}

func (p codexProcess) managedDaemon() bool {
	if p.launch.daemon {
		return true
	}
	exe := strings.ToLower(strings.ReplaceAll(p.executable, `\`, "/"))
	return p.launch.appServer && strings.Contains(exe, "/packages/app-server-daemon/")
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isCodexExecutable(command string) bool {
	base := processBase(command)
	if desktopBundle(command) || (!strings.ContainsAny(command, `/\`) && desktopCandidate(command)) {
		return true
	}
	switch base {
	case "codex", "codex-cli", "codex-app", "codex app", "codex app-server", "codex-app-server", "codex-real":
		return true
	}
	return strings.HasPrefix(base, "codex-aarch64-") || strings.HasPrefix(base, "codex-arm64-") || strings.HasPrefix(base, "codex-x86_64-")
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
	launch := processLaunch{known: true, argsKnown: true}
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
			if i+1 < len(args) && args[i+1] == "daemon" {
				// stop / version 等生命周期命令本身是前台 CLI。
				launch.daemon = i+2 == len(args) || args[i+2] == "pid-update-loop"
				launch.appServer = launch.daemon
			}
		case "--managed-daemon":
			launch.daemon = launch.appServer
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
		if store.Path == "" {
			continue
		}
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

// 既检查 SQLite 及旁文件，也检查选定 home 中的会话日志和维护锁。
func protectedResources(stores []Store) ([]string, error) {
	paths, err := storeResources(stores)
	if err != nil {
		return nil, err
	}
	homes := map[string]bool{}
	for _, s := range stores {
		if s.Home == "" || homes[s.Home] {
			continue
		}
		homes[s.Home] = true
		for _, name := range []string{"sessions", "archived_sessions"} {
			root := filepath.Join(s.Home, name)
			err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
				if path == root && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				if err != nil {
					return err
				}
				if entry.Type().IsRegular() && (strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst")) {
					paths = append(paths, path)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		lock := filepath.Join(s.Home, ".sqlite-maintenance.lock")
		if _, err := os.Stat(lock); err == nil {
			paths = append(paths, lock)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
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
	for _, store := range stores {
		if store.Path == "" {
			continue
		}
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
	resources, err := protectedResources(stores)
	if err != nil {
		return fmt.Errorf("无法核对数据库旁文件: %w", err)
	}
	var files []openedFile
	if len(resources) > 0 {
		files, err = inspectFiles(ctx, resources)
		if err != nil && ctx.Err() == nil {
			// 本进程关闭 SQLite 连接时可能恰好移除 WAL/SHM。主库身份依旧必须匹配。
			if latest, statErr := protectedResources(stores); statErr == nil && !slices.Equal(latest, resources) {
				files, err = inspectFiles(ctx, latest)
			}
		}
	}
	var probeErr error
	if err != nil {
		probeErr = fmt.Errorf("无法确认数据库已退出使用: %w", err)
	}
	active, err := inspectActive(ctx)
	if err != nil {
		probeErr = errors.Join(probeErr, fmt.Errorf("无法核对 Codex 进程状态: %w", err))
	}
	blockers := make(map[int]codexProcess)
	for _, f := range files {
		if f.pid == os.Getpid() {
			continue
		}
		if p, ok := active[f.pid]; ok {
			blockers[f.pid] = p
		} else {
			blockers[f.pid] = codexProcess{pid: f.pid, executable: f.command, unverified: "持有会话资源 " + f.path}
		}
	}
	return errors.Join(exitInstructions(blockers), probeErr)
}

func exitInstructions(blockers map[int]codexProcess) error {
	if len(blockers) == 0 {
		return nil
	}
	const (
		cli = iota
		app
		daemon
		unknown
	)
	var groups [4][]string
	for _, pid := range slices.Sorted(maps.Keys(blockers)) {
		p := blockers[pid]
		group := cli
		switch {
		case p.unverified != "":
			group = unknown
		case p.managedDaemon():
			group = daemon
		case p.isDesktop():
			group = app
		case desktopCandidate(p.executable) || !(p.launch.known || p.launch.argsKnown):
			group = unknown
		}
		exe := p.executable
		if !strings.ContainsAny(exe, `/\`) {
			exe += "（完整路径无法取得）"
		}
		line := fmt.Sprintf("  PID %d · %s", pid, exe)
		if p.unverified != "" {
			line += " · " + p.unverified
		}
		groups[group] = append(groups[group], line)
	}
	appHint := "请在应用菜单中完全退出 ChatGPT / Codex"
	switch runtime.GOOS {
	case "darwin":
		appHint += "（⌘Q）"
	case "windows":
		appHint += "；如仍驻留，在系统托盘菜单选择退出"
	}
	hints := [...]string{
		"终端 / IDE 里的 CLI：在交互会话输入 /quit；前台命令可按 Ctrl+C。IDE 中请停用启动 Codex 或 app-server 的扩展，或退出 IDE。",
		"桌面 App：" + appHint + "，仅关闭窗口可能保留后台进程。",
		"后台 app-server 守护进程：退出连接它的客户端后，在相同 CODEX_HOME 的终端运行 codex app-server daemon stop。若 pid-update-loop 仍持有文件，停止启动它的终端或服务，并结束所列 PID 后重新检查。",
		"无法确认已退出：请核对下列 PID，退出对应程序或关闭文件后重试。codex-cleaner 请停止清理任务，Chrome 扩展宿主请关闭相关扩展及其后台进程。",
	}
	var lines []string
	for i, members := range groups {
		if len(members) > 0 {
			lines = append(lines, hints[i])
			lines = append(lines, members...)
		}
	}
	return errors.New("无法确认 Codex 已完全退出。\n" + strings.Join(lines, "\n"))
}
