package codexhistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCodexHistoryRunningProcessProfileAndOverrides(t *testing.T) {
	home := codexTempDir(t)
	codexFixture(t, home, "config.toml", "model_provider = \"main\"\n")
	profilePath := codexFixture(t, home, "work.config.toml", "model_provider = \"work\"\n")
	other := codexTempDir(t)
	process := codexProcess{
		executable: "codex", workDir: other,
		launch: readProcessLaunch(
			[]string{"codex", "app-server", "--profile", "work", "--config", "model_provider='alternate'"},
			[]string{"CODEX_HOME=" + home, "CODEX_SQLITE_HOME=relative", "SECRET=fixture-secret"},
		),
	}
	if process.codexHome() != home {
		t.Fatalf("process home: %q", process.codexHome())
	}
	use := processUse(process, home, home)
	if use.Client != "Codex app-server" || use.Target != "alternate" || use.Profile != "work" ||
		use.ProviderSource != "进程 --config model_provider" || use.Uncertain != "" {
		t.Fatalf("process evidence: %+v", use)
	}
	if err := verifyStoreUse(home, use); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, []byte("model_provider = \"changed\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyStoreUse(home, use); err == nil {
		t.Fatal("reused process evidence after an independent profile changed")
	}
	use = processUse(process, home, other)
	if use.Target != "" || use.Uncertain == "" {
		t.Fatalf("other CODEX_HOME provided target: %+v", use)
	}
}

func TestCodexHistoryIdleRetriesWhenOwnConnectionCloses(t *testing.T) {
	home := codexTempDir(t)
	path := codexFixture(t, home, stateDBName, "")
	wal := codexFixture(t, home, stateDBName+"-wal", "")
	id, _, _, err := fileMetadata(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	inspect := func(_ context.Context, paths []string) ([]openedFile, error) {
		calls++
		if slices.Contains(paths, wal) {
			if err := os.Remove(wal); err != nil {
				t.Fatal(err)
			}
			return nil, errors.New("旁文件已消失")
		}
		return nil, nil
	}
	active := func(context.Context) (map[int]codexProcess, error) { return nil, nil }
	err = checkIdleWithProcesses(t.Context(), []Store{{Home: home, Path: path, Identity: id}}, inspect, active)
	if err != nil || calls != 2 {
		t.Fatalf("own WAL close confused exit check: %d, %v", calls, err)
	}
}

func TestCodexHistoryProcessScopeUsesKnownPathsAndMatchingHome(t *testing.T) {
	home := codexTempDir(t)
	other := filepath.Join(home, "other-profile-home")
	external := codexTempDir(t)
	defaultPath := codexFixture(t, home, stateDBName, "")
	unrelatedPath := codexFixture(t, other, stateDBName, "")
	processPath := codexFixture(t, external, stateDBName, "")
	processes := map[int]codexProcess{
		100: {pid: 100, executable: "codex", launch: processLaunch{known: true, home: home}},
		200: {pid: 200, executable: "codex", launch: processLaunch{known: true, home: other}},
		300: {pid: 300, executable: "codex"},
	}
	observed := scopedOpenStores(home, []Store{{Path: defaultPath}}, processes, []openedFile{
		{pid: 100, path: processPath + "-wal"},
		{pid: 200, path: unrelatedPath},
		{pid: 200, path: defaultPath},
		{pid: 300, path: unrelatedPath},
	})
	if len(observed) != 2 || observed[0].path != processPath || observed[0].evidence.Target != defaultProvider ||
		observed[1].path != defaultPath || observed[1].evidence.Target != "" || observed[1].evidence.Uncertain == "" {
		t.Fatalf("scope included an unrelated home or missed a real shared store: %+v", observed)
	}
}

func TestCodexHistoryIdleIgnoresSelfAndRefusesWriters(t *testing.T) {
	home := codexTempDir(t)
	path := codexFixture(t, home, stateDBName, "")
	wal := codexFixture(t, home, stateDBName+"-wal", "")
	id, _, _, err := fileMetadata(path)
	if err != nil {
		t.Fatal(err)
	}
	stores := []Store{{Path: path, Identity: id, Home: home}}
	processes := map[int]codexProcess{}
	active := func(context.Context) (map[int]codexProcess, error) { return processes, nil }
	files := []openedFile{
		{pid: os.Getpid(), command: "Sinuo", path: path, access: "u"},
		{pid: os.Getpid() + 1, command: "sqlite3", path: path, access: "r"},
	}
	inspect := func(_ context.Context, resources []string) ([]openedFile, error) {
		if !slices.Contains(resources, path) || !slices.Contains(resources, wal) || len(resources) != 2 {
			t.Fatalf("unexpected protected paths: %v", resources)
		}
		return files, nil
	}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "sqlite3") {
		t.Fatalf("外部只读句柄也应阻止同步: %v", err)
	}
	files = append(files, openedFile{pid: os.Getpid() + 2, command: "writer", path: wal, access: "w"})
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "writer") {
		t.Fatalf("foreign writer should block: %v", err)
	}
	files = files[:1]
	pid := os.Getpid() + 3
	processes[pid] = codexProcess{pid: pid, executable: "codex", launch: processLaunch{known: true, home: home, appServer: true}}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err != nil {
		t.Fatalf("空闲后台进程应通过: %v", err)
	}
	processes[pid] = codexProcess{pid: pid, executable: "codex", launch: processLaunch{known: true, home: codexTempDir(t)}}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err != nil {
		t.Fatal("其他 home 空闲进程不应阻止")
	}
	replacement := codexFixture(t, home, "replacement", "new database identity")
	if err := os.Rename(replacement, filepath.Join(home, stateDBName)); err != nil {
		t.Fatal(err)
	}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "身份") {
		t.Fatalf("changed store identity should block: %v", err)
	}
}

func TestCodexHistoryExitInstructions(t *testing.T) {
	home := codexTempDir(t)
	db := codexFixture(t, home, stateDBName, "")
	id, _, _, err := fileMetadata(db)
	if err != nil {
		t.Fatal(err)
	}
	host := "/Applications/ChatGPT.app/Contents/MacOS/ChatGPT"
	helper := "/Applications/ChatGPT.app/Contents/Frameworks/Codex Framework.framework/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
	win := `C:\Program Files\WindowsApps\OpenAI.Codex_26.1021.3705.0_x64__2p2nqsd0c76g0\app\`
	daemon := filepath.Join(home, "packages", "app-server-daemon", "releases", "0.171.0", "bin", "codex")
	type sample struct {
		exe, family string
		args        []string
	}
	for _, tt := range []struct {
		name         string
		procs        []sample
		want, absent []string
	}{
		{"宿主单独存活", []sample{{exe: host}}, []string{"桌面 App", "完全退出", host}, []string{"终端 / IDE", "daemon stop"}},
		{"Helper 单独存活", []sample{{exe: helper}}, []string{"桌面 App", helper}, nil},
		{"独立框架路径", []sample{{exe: "/tmp/Codex Framework.framework/Versions/A/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"}}, []string{"桌面 App"}, nil},
		{"Windows 宿主", []sample{{exe: win + "ChatGPT.exe"}}, []string{"桌面 App", win + "ChatGPT.exe"}, nil},
		{"Windows 包内 Helper", []sample{{exe: `D:\Store\app\chrome_proxy.exe`, family: "OpenAI.Codex_2p2nqsd0c76g0"}}, []string{"桌面 App", "chrome_proxy.exe"}, nil},
		{"无法确认包", []sample{{exe: "ChatGPT.exe"}}, []string{"无法确认已退出", "完整路径无法取得"}, []string{"桌面 App"}},
		{"不同安装包和同名程序", []sample{{exe: "/Applications/Other.app/Contents/MacOS/ChatGPT"}, {exe: "/opt/other/Codex Helper"}, {exe: `D:\Other\ChatGPT.exe`, family: "Other_2p2nqsd0c76g0"}}, nil, nil},
		{"三类同时存在", []sample{{exe: "/tmp/bin/codex", args: []string{"app-server", "--stdio"}}, {exe: helper}, {exe: daemon, args: []string{"app-server", "daemon"}}}, []string{"终端 / IDE", "/quit", "退出 IDE", "桌面 App", "后台 app-server 守护进程", "相同 CODEX_HOME", "codex app-server daemon stop"}, nil},
		{"托管启动参数", []sample{{exe: "/tmp/bin/codex", args: []string{"app-server", "--listen", "unix://", "--managed-daemon"}}}, []string{"后台 app-server 守护进程"}, []string{"终端 / IDE"}},
		{"停止命令本身", []sample{{exe: daemon, args: []string{"app-server", "daemon", "stop"}}}, []string{"终端 / IDE"}, []string{"后台 app-server 守护进程"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			active := map[int]codexProcess{}
			for i, proc := range tt.procs {
				desktop := codexDesktopFamily(proc.family)
				if isCodexExecutable(proc.exe) || desktop {
					pid := os.Getpid() + 100 + i
					active[pid] = codexProcess{pid: pid, executable: proc.exe, desktop: desktop, launch: readProcessLaunch(append([]string{proc.exe}, proc.args...), nil)}
				}
			}
			files := []openedFile{}
			for pid, p := range active {
				files = append(files, openedFile{pid: pid, command: p.executable, path: db})
			}
			err := checkIdleWithProcesses(t.Context(), []Store{{Path: db, Identity: id}}, func(context.Context, []string) ([]openedFile, error) { return files, nil }, func(context.Context) (map[int]codexProcess, error) { return active, nil })
			if len(tt.want) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("遗漏仍在运行的进程")
			}
			for pid, p := range active {
				if !strings.Contains(err.Error(), fmt.Sprintf("PID %d · %s", pid, p.executable)) {
					t.Fatalf("遗漏进程: %v", err)
				}
			}
			for _, s := range tt.want {
				if !strings.Contains(err.Error(), s) {
					t.Fatalf("缺少 %q: %v", s, err)
				}
			}
			for _, s := range tt.absent {
				if strings.Contains(err.Error(), s) {
					t.Fatalf("误报 %q: %v", s, err)
				}
			}
		})
	}
}
