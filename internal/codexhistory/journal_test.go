package codexhistory

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func journalTestManager(t *testing.T) *Manager {
	t.Helper()
	return &Manager{root: filepath.Join(t.TempDir(), "private", "codex-history")}
}

func TestJournalLockSameProcessAndPrivateArtifacts(t *testing.T) {
	m := journalTestManager(t)
	root, err := privateDir(m.root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lockPath := filepath.Join(m.root, "lock.sqlite")
	const content = "已有锁文件的内容"
	if err := os.WriteFile(lockPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	other := &Manager{root: m.root}
	if unlock, err := other.lock(t.Context()); err == nil {
		unlock()
		t.Fatal("同进程内两个实例同时获得同目录锁")
	}
	batch, err := m.newBatch(&plan{Target: "example"})
	if err != nil {
		t.Fatal(err)
	}
	path, _ := newHistoryDatabase(t)
	if err := backupDatabase(t.Context(), path, backupPath(batch.dir, "db", 0)); err != nil {
		t.Fatal(err)
	}
	dir, err := openJournalChild(root, batch.step.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	for _, name := range []string{"manifest.json", "progress.json", filepath.Base(backupPath(batch.dir, "db", 0))} {
		file, err := openJournalFile(dir, name, os.O_RDONLY)
		if err != nil {
			t.Fatalf("批次文件 %s 应在创建时获得私有权限: %v", name, err)
		}
		file.Close()
	}
	unlock()
	data, err := os.ReadFile(lockPath)
	if err != nil || string(data) != content {
		t.Fatalf("批次锁修改了已有文件: %q %v", data, err)
	}
	unlock, err = other.lock(t.Context())
	if err != nil {
		t.Fatalf("释放后另一实例应能获取锁: %v", err)
	}
	unlock()
}

func TestJournalLockAcrossProcesses(t *testing.T) {
	m := journalTestManager(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestJournalLockChild$")
	cmd.Env = append(os.Environ(), "SINUO_TEST_JOURNAL_LOCK_ROOT="+m.root)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("子进程未获得锁: %q %v", line, err)
	}
	if unlock, err := m.lock(t.Context()); err == nil {
		unlock()
		t.Fatal("跨进程重复取得批次锁")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("子进程应该被中止")
	}
	waited = true
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatalf("持锁进程中断后应能重新取得锁: %v", err)
	}
	unlock()
}

func TestJournalLockChild(t *testing.T) {
	root := os.Getenv("SINUO_TEST_JOURNAL_LOCK_ROOT")
	if root == "" {
		return
	}
	m := &Manager{root: root}
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestJournalRejectsSymlinkDirectoriesAndLock(t *testing.T) {
	outside := t.TempDir()
	marker := filepath.Join(outside, "keep")
	if err := os.WriteFile(marker, []byte("内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := journalTestManager(t)
	link := filepath.Dir(m.root)
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("当前环境不支持创建 symlink: %v", err)
	}
	if unlock, err := m.lock(t.Context()); err == nil {
		unlock()
		t.Fatal("批次目录沿父级 symlink 写入")
	}
	if _, err := os.Stat(filepath.Join(outside, filepath.Base(m.root))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink 外部路径被改动: %v", err)
	}
	m = journalTestManager(t)
	root, err := privateDir(m.root, true)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if err := os.Symlink(marker, filepath.Join(m.root, "lock.sqlite")); err != nil {
		t.Fatal(err)
	}
	if unlock, err := m.lock(t.Context()); err == nil {
		unlock()
		t.Fatal("批次锁跟随了 symlink")
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "内容" {
		t.Fatalf("外部文件发生变化: %q %v", got, err)
	}
}

func TestJournalPruneResumesVerifiedTombsAndPreservesUnknownData(t *testing.T) {
	m := journalTestManager(t)
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	now := time.Now()
	old := now.Add(-31 * 24 * time.Hour)
	recent := now.Add(-15 * 24 * time.Hour)
	for _, c := range []struct {
		state      string
		finished   time.Time
		tomb       bool
		writeState bool
		backup     bool
		removed    bool
	}{
		{"complete", old, false, true, true, true},
		{"rolledBack", old, false, true, true, true},
		{"interrupted", old, false, true, true, false},
		{"complete", recent, false, true, true, false},
		{"complete", old, true, true, true, true},
		{"rolledBack", old, true, true, false, true},
		{"", time.Time{}, true, false, false, true},
		{"", time.Time{}, true, false, true, false},
		{"interrupted", old, true, true, true, false},
	} {
		id := uuid.NewString()
		name := id
		if c.tomb {
			name = journalTombPrefix + id
		}
		dir := filepath.Join(m.root, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if c.writeState {
			step := progress{BatchInfo: BatchInfo{ID: id, State: c.state, Created: old}, FinishedAt: c.finished}
			if err := saveJSON(filepath.Join(dir, "progress.json"), step); err != nil {
				t.Fatal(err)
			}
		}
		if c.backup {
			if err := os.WriteFile(filepath.Join(dir, "db-000000.bak"), []byte("样例备份"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.prune(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); c.removed && !errors.Is(err, os.ErrNotExist) || !c.removed && err != nil {
			t.Fatalf("回收结果与完成状态不一致 %+v: %v", c, err)
		}
		if c.removed {
			otherName := filepath.Join(m.root, journalTombPrefix+id)
			if _, err := os.Stat(otherName); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("已完成回收后仍留下 tomb: %v", err)
			}
		}
	}
}

func TestJournalPruneDoesNotReplaceExistingTomb(t *testing.T) {
	m := journalTestManager(t)
	unlock, err := m.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	b, err := m.newBatch(&plan{Target: "example"})
	if err != nil {
		t.Fatal(err)
	}
	b.step.State = "complete"
	b.step.FinishedAt = time.Now().Add(-31 * 24 * time.Hour)
	if err := b.save(); err != nil {
		t.Fatal(err)
	}
	tomb := filepath.Join(m.root, journalTombPrefix+b.step.ID)
	if err := os.WriteFile(tomb, []byte("保留"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.prune(); !errors.Is(err, os.ErrExist) {
		t.Fatalf("回收目标存在时应报冲突: %v", err)
	}
	if got, err := os.ReadFile(tomb); err != nil || string(got) != "保留" {
		t.Fatalf("同名文件被覆盖: %q %v", got, err)
	}
	if _, err := os.Stat(b.dir); err != nil {
		t.Fatalf("回收冲突后批次应保留: %v", err)
	}
}
