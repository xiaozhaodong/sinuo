package codexhistory

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 测试直接注入已识别的合成客户端凭证，生产版本白名单保持封闭。
func testWriterBinary(t *testing.T) writerBinary {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture-codex")
	data := []byte("合成 Codex 可执行文件")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if unknown := identifyWriter(t.Context(), path, writerReleaseHashes); unknown.Path != "" {
		t.Fatal("未经核实的发布件被接受")
	}
	b := identifyWriter(t.Context(), path, map[string]bool{rolloutBytesHash(data): true})
	if b.Path != path {
		t.Fatal("测试版本凭证未生成")
	}
	return b
}

// 子进程模拟上游写者：取得共享协调锁，独占线程锁，释放协调锁后持有
// 线程锁直至所有日志 IO 完成。创建线程锁是这个写者的职责。
func TestProtocolWriterChild(t *testing.T) {
	if os.Getenv("SINUO_TEST_PROTOCOL_WRITER") != "1" {
		t.Skip("仅由跨进程协议测试调用")
	}
	home := os.Getenv("CODEX_HOME")
	dir := filepath.Join(home, "thread-writer-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock := func(name string, shared bool) *os.File {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ok, err := tryPublicationLock(f, shared)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				return f
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("合成写者等待超时")
		return nil
	}
	c := lock(".coordination.lock", true)
	thread := lock(os.Getenv("SINUO_TEST_THREAD_ID")+".lock", false)
	defer thread.Close()
	if err := errors.Join(unlockPublication(c), c.Close()); err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("SINUO_TEST_APPEND"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("message after publication\n")
		if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println("WRITER_READY")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

func startProtocolWriter(t *testing.T, r Rollout, id, appendPath string) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 15*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProtocolWriterChild$")
	cmd.Dir = r.Home
	cmd.Env = append(os.Environ(), "SINUO_TEST_PROTOCOL_WRITER=1", "CODEX_HOME="+r.Home, "SINUO_TEST_THREAD_ID="+id, "SINUO_TEST_APPEND="+appendPath)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := false
	release := func() {
		if done {
			return
		}
		done = true
		in.Close()
		err := cmd.Wait()
		cancel()
		if err != nil {
			t.Errorf("合成写者退出：%v %s", err, stderr.String())
		}
	}
	t.Cleanup(release)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "WRITER_READY" {
		release()
		t.Fatalf("写者未就绪：%q %v", line, err)
	}
	if appendPath != "" {
		image, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		proof := observedWriterImage(t.Context(), codexProcess{pid: cmd.Process.Pid, executable: image})
		if proof.Path == "" {
			t.Fatal("无法将合成写者映射到其实际运行的程序")
		}
	}
	return release
}

func publicationFixture(t *testing.T, format string) (Rollout, string, []byte) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join("sessions", "rollout-2026-11-26T09-00-00-8871670a-af7b-4b21-a9a2-8422b39cfa81_62153a78-64da-4d22-a222-20ea76d24b64.jsonl")
	provider := "openai"
	if format == "growth" {
		provider = "local"
	}
	const threadID = "8871670a-af7b-4b21-a9a2-8422b39cfa81"
	raw := []byte(strings.Replace(rolloutTestHead(provider, "", ""), testRolloutID, threadID, 1) + "\n" + strings.Repeat("remaining content\n", 800))
	if format == "zstd" {
		raw = compressTestRollout(t, raw)
		path += ".zst"
	}
	file := writeTestRollout(t, home, path, raw, time.Hour)
	r, err := inspectRollout(t.Context(), home, threadID, file, "sinuo1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.Writers = []writerBinary{testWriterBinary(t)}
	if r.Action != "update" {
		t.Fatal(r.Reason)
	}
	backup := testRolloutBackupPath(t)
	if err := backupRollout(t.Context(), r, backup); err != nil {
		t.Fatal(err)
	}
	return r, backup, raw
}

func TestPublicationCompetesWithProtocolWriter(t *testing.T) {
	for _, format := range []string{"growth", "zstd", "in-place"} {
		for _, undo := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/undo=%t", format, undo), func(t *testing.T) {
				r, backup, original := publicationFixture(t, format)
				write := applyRollout
				expected := original
				if undo {
					if err := applyRollout(t.Context(), r, backup); err != nil {
						t.Fatal(err)
					}
					expected = readTestRollout(t, r.Path)
					write = undoRollout
				}
				ids, err := publicationIDs(r)
				if err != nil || len(ids) != 2 {
					t.Fatal(ids, err)
				}
				var release func()
				r.run.guard = func(context.Context) error {
					if r.Rewrite {
						matches, err := filepath.Glob(filepath.Join(filepath.Dir(r.Path), ".sinuo-rollout-*.tmp"))
						if err != nil || len(matches) != 1 {
							t.Fatalf("写者进入时阶段文件尚未准备好 %v %v", matches, err)
						}
					}
					id := ids[0]
					if undo {
						id = ids[1]
					}
					release = startProtocolWriter(t, r, id, "")
					return nil
				}
				if err := write(t.Context(), r, backup); !errors.Is(err, errWriterBusy) || errors.Is(err, errClientReopened) {
					t.Fatalf("锁冲突分流错误 %v", err)
				}
				if got := readTestRollout(t, r.Path); !bytes.Equal(got, expected) {
					t.Fatal("有写者时原文件被修改")
				}
				release()
				r.run.guard = nil
				if !undo {
					// 执行被拒绝后正常路径会撤回并重新预览、创建新批次。
					backup = testRolloutBackupPath(t)
					if err := backupRollout(t.Context(), r, backup); err != nil {
						t.Fatal(err)
					}
				}
				if err := write(t.Context(), r, backup); err != nil {
					t.Fatal(err)
				}
				if undo && !bytes.Equal(readTestRollout(t, r.Path), original) {
					t.Fatal("撤回重试没有恢复原字节")
				}
				if format == "growth" && !undo {
					now := readTestRollout(t, r.Path)
					release := startProtocolWriter(t, r, r.ID, r.Path)
					release()
					if !bytes.Equal(readTestRollout(t, r.Path), append(now, []byte("message after publication\n")...)) {
						t.Fatal("追加消息未出现在正式路径")
					}
				}
			})
		}
	}
}

func TestPublicationLocksAndCancellation(t *testing.T) {
	r, _, _ := publicationFixture(t, "growth")
	nop := func() error { return nil }
	if err := withPublicationLocks(t.Context(), r, true, 0, nop); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".tmp", "thread-writer-locks"} {
		if _, err := os.Stat(filepath.Join(r.Home, name)); !os.IsNotExist(err) {
			t.Fatal("预览创建了锁目录", name, err)
		}
	}
	if err := withPublicationLocks(t.Context(), r, false, 0, nop); err != nil {
		t.Fatal(err)
	}
	ids, _ := publicationIDs(r)
	for _, id := range ids {
		if _, err := os.Stat(filepath.Join(r.Home, "thread-writer-locks", id+".lock")); !os.IsNotExist(err) {
			t.Fatal("发布方创建了线程锁", err)
		}
	}
	for _, tt := range []struct {
		path   string
		shared bool
		want   error
	}{
		{".tmp/rollout-maintenance.lock", false, errMaintenanceBusy},
		{"thread-writer-locks/.coordination.lock", true, errCoordinationTimeout},
	} {
		f, err := os.OpenFile(filepath.Join(r.Home, tt.path), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := tryPublicationLock(f, tt.shared)
		if err != nil || !ok {
			t.Fatal(err)
		}
		publish := func() error { t.Fatal("锁冲突期间进入发布"); return nil }
		if err := withPublicationLocks(t.Context(), r, false, 80*time.Millisecond, publish); !errors.Is(err, tt.want) {
			t.Fatal(err)
		}
		if tt.shared {
			ctx, cancel := context.WithCancel(t.Context())
			timer := time.AfterFunc(50*time.Millisecond, cancel)
			err := withPublicationLocks(ctx, r, false, publicationWait, publish)
			timer.Stop()
			cancel()
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("等待未响应取消 %v", err)
			}
		}
		f.Close()
	}
}

func TestPublicationRechecksRepresentationAndDigest(t *testing.T) {
	for _, change := range []string{"materialize", "compress", "same-size"} {
		t.Run(change, func(t *testing.T) {
			format := "growth"
			if change == "materialize" {
				format = "zstd"
			}
			r, backup, raw := publicationFixture(t, format)
			r.run.guard = func(context.Context) error {
				switch change {
				case "materialize":
					return os.WriteFile(strings.TrimSuffix(r.Path, ".zst"), []byte("物化结果"), 0600)
				case "compress":
					return os.WriteFile(r.Path+".zst", []byte("压缩结果"), 0600)
				default:
					raw[70] ^= 1
					if err := os.WriteFile(r.Path, raw, r.Mode); err != nil {
						return err
					}
					return os.Chtimes(r.Path, r.Atime, r.Mtime)
				}
			}
			err := applyRollout(t.Context(), r, backup)
			want := errRolloutForm
			if change == "same-size" {
				want = errRolloutChanged
			}
			if !errors.Is(err, want) {
				t.Fatal(err)
			}
			if !bytes.Equal(readTestRollout(t, r.Path), raw) {
				t.Fatal("状态变化后覆盖了原文件")
			}
		})
	}
}

func TestPublicationUnknownClientSkipsLogsOnly(t *testing.T) {
	f := historySetup(t)
	for _, sample := range []struct {
		id, provider string
		paged        bool
	}{{"growth", "local", false}, {"in-place", "openai", false}, {"blocked", "local", true}} {
		path := f.log(t, sample.id, sample.provider, sample.paged)
		execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", sample.id, sample.provider, path)
	}
	find := f.find
	f.find = func(ctx context.Context, h, p string) (Discovery, error) {
		d, err := find(ctx, h, p)
		for i := range d.Stores {
			d.Stores[i].writers = nil
		}
		return d, err
	}
	p := prepareHistory(t, f.Manager, true)
	if p.Logs.Skipped[errUnknownWriter.Error()] != 2 || p.ExcludedIDs != 1 || p.Stores[0].Expected != 2 {
		t.Fatal(p)
	}
	r := executeHistory(t, f.Manager, p)
	if r.Logs.Update != 0 || r.Stores[0].Updated != 2 || r.State != "partial" {
		t.Fatal(r)
	}
}

func TestPublicationBusyAbortsAndRestoresBatch(t *testing.T) {
	f := historySetup(t)
	var paths []string
	for _, id := range []string{"first", "second"} {
		p := f.log(t, id, "local", false)
		paths = append(paths, p)
		execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, "local", p)
	}
	orig := readTestRollout(t, paths[0])
	f.checkpoint = func(point string) error {
		if point == "after-log" {
			f.checkpoint = nil
			startProtocolWriter(t, Rollout{Home: f.home}, "second", "")
		}
		return nil
	}
	r := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	if r.State != "failed" || !strings.Contains(r.Message, errWriterBusy.Error()) || !strings.Contains(r.Message, "本批已撤回") {
		t.Fatal(r.State, r.Message)
	}
	if !bytes.Equal(readTestRollout(t, paths[0]), orig) {
		t.Fatal("未撤回此前发布的日志")
	}
	for _, id := range []string{"first", "second"} {
		var provider string
		if err := f.db.QueryRow("SELECT model_provider FROM threads WHERE id=?", id).Scan(&provider); err != nil || provider != "local" {
			t.Fatal(id, provider, err)
		}
	}
}

func TestPublicationOldBatchVerificationAndReobservation(t *testing.T) {
	f := historySetup(t)
	path := f.log(t, "thread", "local", false)
	original := readTestRollout(t, path)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('thread','local',?)", path)
	f.checkpoint = func(point string) error {
		if point == "before-complete" {
			return errors.New("模拟停止")
		}
		return nil
	}
	r := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	if r.State != "interrupted" {
		t.Fatal(r)
	}
	b, err := f.openBatch(r.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	// 生成升级前的批次清单，完全不含发布方版本凭证。
	for i := range b.plan.Logs {
		b.plan.Logs[i].Writers = nil
	}
	if err := saveJSON(filepath.Join(b.dir, "manifest.json"), b.plan); err != nil {
		t.Fatal(err)
	}
	observe := false
	find := f.find
	f.find = func(ctx context.Context, h, profile string) (Discovery, error) {
		d, err := find(ctx, h, profile)
		if err != nil {
			return d, err
		}
		for i := range d.Stores {
			if observe {
				d.Stores[i].Uses = []StoreUse{{Client: "Codex CLI", Target: d.Target}}
			} else {
				d.Stores[i].writers = nil
			}
		}
		return d, nil
	}
	view, err := f.InspectRecovery(t.Context(), r.BatchID)
	if err != nil || !view.CanFinish {
		t.Fatalf("只读核验要求了发布凭证：%+v %v", view, err)
	}
	noProof, err := f.Recover(t.Context(), r.BatchID)
	if err != nil || noProof.State != "conflict" || !strings.Contains(noProof.Message, errUnknownWriter.Error()) {
		t.Fatal(noProof, err)
	}
	observe = true
	if _, err = f.InspectRecovery(t.Context(), r.BatchID); err != nil {
		t.Fatal(err)
	}
	observe = false
	restored, err := f.Recover(t.Context(), r.BatchID)
	if err != nil || restored.State != "rolledBack" || !bytes.Equal(readTestRollout(t, path), original) {
		t.Fatal(restored, err)
	}
}

func TestPublicationClientChangesInvalidateProof(t *testing.T) {
	r, backup, raw := publicationFixture(t, "growth")
	proof := r.Writers[0]
	if err := os.WriteFile(proof.Path, []byte("不同版本"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := applyRollout(t.Context(), r, backup); !errors.Is(err, errUnknownWriter) {
		t.Fatal(err)
	}
	if !bytes.Equal(readTestRollout(t, r.Path), raw) {
		t.Fatal("升级后继续写入")
	}
}

func TestPublicationSkipsExplicitACLOrNamedStream(t *testing.T) {
	r, _, _ := publicationFixture(t, "growth")
	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.Command("/bin/chmod", "+a", "everyone allow read", r.Path).CombinedOutput(); err != nil {
			t.Fatalf("创建临时 ACL：%s %v", out, err)
		}
	case "windows":
		if err := os.WriteFile(r.Path+":sinuo-metadata", []byte("需要保留"), 0600); err != nil {
			t.Fatal(err)
		}
	default:
		t.Skip("此样本验证 macOS ACL 和 NTFS 命名流")
	}
	preview, err := inspectRollout(t.Context(), r.Home, r.ID, r.Path, r.Target, time.Now())
	if err != nil || preview.Action != "skip" || preview.Reason == "" {
		t.Fatal(preview.Reason, err)
	}
}

func TestPublicationDetectsUncoordinatedMaterializationAfterRename(t *testing.T) {
	r, backup, oldFrame := publicationFixture(t, "zstd")
	calls := 0
	r.run.guard = func(ctx context.Context) error {
		calls++
		if calls == 1 {
			return nil
		}
		// 模拟已读旧帧的引用方，直到改名后才用旧内容发布 .jsonl。
		data, err := decodeRollout(ctx, oldFrame)
		if err != nil {
			return err
		}
		return os.WriteFile(strings.TrimSuffix(r.Path, ".zst"), data, 0600)
	}
	if err := applyRollout(t.Context(), r, backup); !errors.Is(err, errRolloutForm) {
		t.Fatal(err)
	}
	if err := undoRollout(t.Context(), r, backup); !errors.Is(err, errRolloutForm) {
		t.Fatal("不应覆盖物化方的文件", err)
	}
}

func TestPreviewReportsMaintenanceWithoutChangingPlan(t *testing.T) {
	f := historySetup(t)
	path := f.log(t, "thread", "local", false)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('thread','local',?)", path)
	root := filepath.Join(f.home, ".tmp")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(root, "rollout-maintenance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ok, err := tryPublicationLock(lock, false)
	if err != nil || !ok {
		t.Fatal(err)
	}
	r := prepareHistory(t, f.Manager, true)
	if !strings.Contains(r.Message, errMaintenanceBusy.Error()) || r.Logs.Update != 1 {
		t.Fatal(r)
	}
	out := executeHistory(t, f.Manager, r)
	if out.State != "failed" || !strings.Contains(out.Message, errMaintenanceBusy.Error()) {
		t.Fatal(out.State, out.Message)
	}
}
