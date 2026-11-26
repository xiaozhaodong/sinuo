package codexhistory

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexHistoryLinuxTargetedResourceIdentity(t *testing.T) {
	home, proc := codexTempDir(t), codexTempDir(t)
	path := codexFixture(t, home, stateDBName, "")
	alias := filepath.Join(home, "alternate-name")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	const pid = "123000000"
	codexFixture(t, proc, filepath.Join(pid, "comm"), "writer\n")
	codexFixture(t, proc, filepath.Join(pid, "fdinfo", "3"), "pos:\t0\nflags:\t0100002\n")
	if err := os.MkdirAll(filepath.Join(proc, pid, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(alias, filepath.Join(proc, pid, "fd", "3")); err != nil {
		t.Fatal(err)
	}
	files, err := linuxOpenResources(t.Context(), proc, []string{path})
	if err != nil || len(files) != 1 || files[0].path != path || files[0].access != "u" || files[0].command != "writer" {
		t.Fatalf("temporary handle with alias not detected: %+v, %v", files, err)
	}
}

// 仅在隔离 PID 命名空间中启用真进程发现，宿主 Codex 的路径和环境完全不可见。
func TestLinuxIsolatedHistoryClient(t *testing.T) {
	if os.Getenv("SINUO_ISOLATED_HISTORY_SMOKE") != "1" {
		t.Skip("需要独立 PID 命名空间")
	}
	if os.Getenv("SINUO_SYNTHETIC_CLIENT") == "1" {
		file, err := os.Open(filepath.Join(os.Getenv("CODEX_HOME"), stateDBName))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err := os.Stdout.WriteString("ready\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	f := historySetup(t)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider) VALUES('S','openai')")
	_ = createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "codex")
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, raw, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestLinuxIsolatedHistoryClient$")
	cmd.Env = append(os.Environ(), "SINUO_SYNTHETIC_CLIENT=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal(line, err)
	}
	manager := newManager(f.home, f.root)
	p := prepareHistory(t, manager, false)
	if len(p.Stores) != 1 || len(p.Stores[0].Uses) == 0 || p.Stores[0].Path != f.path {
		t.Fatal(p.Stores)
	}
	if _, err := manager.Execute(t.Context(), p.Token); err == nil || !strings.Contains(err.Error(), "仍") {
		t.Fatal(err)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	r := executeHistory(t, manager, prepareHistory(t, manager, false))
	if r.State != "complete" || len(r.Stores) != 1 || r.Stores[0].Updated != 1 || r.Stores[0].Pending != 0 {
		t.Fatal(r)
	}
}
