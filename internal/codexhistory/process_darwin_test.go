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
