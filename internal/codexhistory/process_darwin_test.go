package codexhistory

import (
	"bufio"
	"os"
	"os/exec"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCodexHistoryDarwinTargetedHandleProbe(t *testing.T) {
	path := codexFixture(t, codexTempDir(t), "the temporary state.sqlite", "")
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `exec 3<>"$1"; echo ready; read -r wait`, "helper", path)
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
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("temporary test handle wasn't opened: %q %v", line, err)
	}
	files, err := openedStoreFiles(t.Context(), []string{path})
	if err != nil || !slices.ContainsFunc(files, func(file openedFile) bool {
		return file.pid == cmd.Process.Pid && file.path == path && file.access == "u"
	}) {
		t.Fatalf("temporary read/write handle not detected: %+v %v", files, err)
	}
}

func TestCodexHistoryDarwinLaunchDataForTestProcess(t *testing.T) {
	raw, err := unix.SysctlRaw("kern.procargs2", os.Getpid())
	if err != nil || !parseDarwinLaunch(raw).known {
		t.Fatalf("cannot parse synthetic test process launch data: %v", err)
	}
}

func TestCodexHistoryDarwinParseLongProcessPaths(t *testing.T) {
	const (
		cliPath       = "/Users/demo/.local/share/fnm/node-versions/v24.22.1/installation/lib/node_modules/@openai/codex/vendor/aarch64-apple-darwin/codex/codex"
		chatGPTCLI    = "/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
		aperitifPath  = "/Users/demo/Apps/Codex.app/Contents/Frameworks/Codex Framework.framework/Versions/A/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
		otherUserPath = "/opt/homebrew/bin/codex"
		nonCodexPath  = "/usr/bin/env"
	)
	raw := []byte(
		"  501 1001 " + cliPath + "\n" +
			"  501 1002 " + chatGPTCLI + "\n" +
			"  501 1003 " + aperitifPath + "\n" +
			"  501 1004 " + otherUserPath + "\n" +
			"  502 1005 " + otherUserPath + "\n" +
			"  501 1006 " + nonCodexPath + "\n",
	)
	got := parseDarwinCodexProcesses(raw, 501, 1004, func(pid int) processLaunch {
		return processLaunch{known: true, profile: "p"}
	})
	if len(got) != 3 {
		t.Fatalf("expected 3 codex processes, got %+v", got)
	}
	for pid, wantPath := range map[int]string{1001: cliPath, 1002: chatGPTCLI, 1003: aperitifPath} {
		p, ok := got[pid]
		if !ok || p.executable != wantPath || !p.launch.known {
			t.Fatalf("pid %d mismatch: %+v", pid, p)
		}
	}
	if got[1001].client() != "Codex CLI" || got[1002].client() != "Codex App" || got[1003].client() != "Codex App" {
		t.Fatalf("unexpected client classification: %+v", got)
	}
}
