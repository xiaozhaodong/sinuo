package codexhistory

import (
	"context"
	"errors"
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
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err != nil {
		t.Fatalf("own connection and read-only handles should pass: %v", err)
	}
	files = append(files, openedFile{pid: os.Getpid() + 2, command: "writer", path: wal, access: "w"})
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "writer") {
		t.Fatalf("foreign writer should block: %v", err)
	}
	files = files[:2]
	pid := os.Getpid() + 3
	processes[pid] = codexProcess{pid: pid, executable: "codex", launch: processLaunch{known: true, home: home, appServer: true}}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "app-server") {
		t.Fatalf("Codex startup should block: %v", err)
	}
	processes[pid] = codexProcess{pid: pid, executable: "codex", launch: processLaunch{known: true, home: codexTempDir(t)}}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err != nil {
		t.Fatalf("independent Codex home should pass: %v", err)
	}
	replacement := codexFixture(t, home, "replacement", "new database identity")
	if err := os.Rename(replacement, filepath.Join(home, stateDBName)); err != nil {
		t.Fatal(err)
	}
	if err := checkIdleWithProcesses(t.Context(), stores, inspect, active); err == nil || !strings.Contains(err.Error(), "身份") {
		t.Fatalf("changed store identity should block: %v", err)
	}
}
