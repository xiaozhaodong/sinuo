package codexhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

const testRolloutID = "a-1"

func rolloutTestHead(provider, fields, padding string) string {
	return `{"type":"session_meta","payload":{"id":"a-1","model_provider":"` + provider + `"` + fields + `}}` + padding
}

func writeTestRollout(t *testing.T, home, rel string, data []byte, age time.Duration) string {
	t.Helper()
	path := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0640); err != nil {
		t.Fatal(err)
	}
	mtime := time.Now().Add(-age)
	if err := os.Chtimes(path, mtime.Add(-2*time.Hour), mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func testInspectRollout(t *testing.T, home, path, target string) Rollout {
	t.Helper()
	r, err := inspectRollout(t.Context(), home, testRolloutID, path, target, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r.Writers = []writerBinary{testWriterBinary(t)}
	return r
}

func compressTestRollout(t *testing.T, data []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(data, nil)
}

func readTestRollout(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testRolloutBackupPath(t *testing.T) string {
	t.Helper()
	private, err := os.MkdirTemp(t.TempDir(), "private-")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(private, "log-000000.bak")
}

func TestRolloutClassifiesIndexedFiles(t *testing.T) {
	paged := `,"history_mode":"paginated"`
	cases := []struct {
		name, head, action, reason string
		age                        time.Duration
	}{
		{"分页首行无空间", rolloutTestHead("local", paged, ""), "block", "分页首行无空间，未迁移", 0},
		{"使用合法空白", rolloutTestHead("local", paged, " "), "update", "", 0},
		{"不使用字符串内空格", rolloutTestHead("local", paged+`,"cwd":"/project with spaces"`, ""), "block", "分页首行无空间，未迁移", time.Hour},
		{"旧值较长", rolloutTestHead("some-provider", paged, ""), "update", "", 0},
		{"传统日志足够旧", rolloutTestHead("local", "", ""), "update", "", time.Hour},
		{"传统日志仍新", rolloutTestHead("local", "", ""), "skip", "文件最近修改或时间不可确认，跳过增长改写", 0},
		{"首行已对齐", rolloutTestHead("sinuo1", "", ""), "aligned", "", time.Hour},
		{"会话身份不符", strings.Replace(rolloutTestHead("local", "", ""), testRolloutID, "different", 1), "skip", errRolloutThreadID.Error(), time.Hour},
		{"重复字段", rolloutTestHead("local", `,"model_provider":"openai"`, ""), "skip", errRolloutMetadata.Error(), time.Hour},
		{"未知存储模式", rolloutTestHead("local", `,"history_mode":"other"`, ""), "skip", "无法确认日志是否使用字节偏移，跳过增长改写", time.Hour},
		{"历史日志没有 provider", `{"type":"session_meta","payload":{"id":"a-1"}}`, "update", "", time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			rel := "sessions/2026/11/26/rollout.jsonl"
			path := writeTestRollout(t, home, rel, []byte(tc.head+"\r\nmessage\n"), tc.age)
			_, atime, fi, err := fileMetadata(path)
			if err != nil {
				t.Fatal(err)
			}
			r := testInspectRollout(t, home, rel, "sinuo1")
			if r.Action != tc.action || r.Reason != tc.reason {
				t.Fatalf("want %s (%s), got %s (%s)", tc.action, tc.reason, r.Action, r.Reason)
			}
			_, _, current, err := fileMetadata(path)
			if err != nil || !current.ModTime().Equal(fi.ModTime()) || !r.Atime.Equal(atime) {
				t.Fatalf("preview did not capture the original times: %v", err)
			}
		})
	}
}

func TestRolloutApplyAndUndo(t *testing.T) {
	for _, tc := range []struct {
		name, provider, fields, padding string
		compressed, rewrite             bool
	}{
		{"in-place", "openai", `,"history_mode":"paginated","instructions":"same openai / escaped \\\" openai"`, "", false, false},
		{"padding", "local", `,"history_mode":"paginated","extra":"keep local"`, "\t ", false, false},
		{"legacy-growth", "local", `,"extra": "keep local keep local"`, "", false, false},
		{"atomic-growth", "local", `,"extra":"keep local keep local"`, "", false, true},
		{"compressed", "openai", `,"history_mode":"paginated"`, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			indexed := filepath.Join(home, "archived_sessions", "rollout-1.jsonl")
			path := indexed
			head := rolloutTestHead(tc.provider, tc.fields, tc.padding) + "\r\n"
			tail := []byte("{\"type\":\"message\",\"text\":\"user body\"}\n" + strings.Repeat("raw tail bytes\x00\n", 5000))
			plain := append([]byte(head), tail...)
			raw := plain
			if tc.compressed {
				path += ".zst"
				raw = compressTestRollout(t, plain)
			}
			writeTestRollout(t, home, filepath.Join("archived_sessions", filepath.Base(path)), raw, time.Hour)
			r := testInspectRollout(t, home, indexed, "sinuo1")
			if r.Action != "update" || r.Rewrite != tc.rewrite {
				t.Fatalf("want update (rewrite %t), got %s (rewrite %t)", tc.rewrite, r.Action, r.Rewrite)
			}
			ctx := t.Context()
			backup := testRolloutBackupPath(t)
			if err := backupRollout(ctx, r, backup); err != nil {
				t.Fatal(err)
			}
			if err := applyRollout(ctx, r, backup); err != nil {
				t.Fatal(err)
			}
			if err := verifyRollout(ctx, r, true); err != nil {
				t.Fatal(err)
			}
			assertTestRolloutTimes(t, path, r.Atime, r.Mtime)
			data := readTestRollout(t, path)
			if tc.compressed {
				var err error
				data, err = decodeRollout(ctx, data)
				if err != nil {
					t.Fatal(err)
				}
			}
			newHeadLen := bytes.IndexByte(data, '\n') + 1
			if newHeadLen == 0 || !bytes.Equal(data[newHeadLen:], tail) || !bytes.HasSuffix(data[:newHeadLen], []byte("\r\n")) {
				t.Fatal("rollout changed the newline or tail")
			}
			if tc.name != "atomic-growth" && newHeadLen != len(head) {
				t.Fatalf("record offset moved from %d to %d", len(head), newHeadLen)
			}
			expect := rolloutTestHead("sinuo1", tc.fields, tc.padding) + "\r\n"
			if tc.name == "in-place" && string(data[:newHeadLen]) != expect {
				t.Fatalf("unexpected metadata changes: %s", data[:newHeadLen])
			}
			line, err := parseRolloutLine(data[:newHeadLen], r.ID, "sinuo1")
			if err != nil || line.provider != "sinuo1" || line.updated != nil {
				t.Fatal("provider did not update")
			}
			// 用磁盘批次记录模拟重启，不依赖原进程持有的句柄或内存身份。
			serialized, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var recovered Rollout
			if err := json.Unmarshal(serialized, &recovered); err != nil {
				t.Fatal(err)
			}
			for _, operation := range []func(context.Context, Rollout, string) error{verifyAppliedRollout, preflightUndoRollout, undoRollout} {
				if err := operation(ctx, recovered, backup); err != nil {
					t.Fatal(err)
				}
			}
			assertTestRolloutTimes(t, path, r.Atime, r.Mtime)
			if err := undoRollout(ctx, recovered, backup); err != nil {
				t.Fatal(err)
			}
			if restored := readTestRollout(t, path); !bytes.Equal(restored, raw) {
				t.Fatal("original bytes were not recovered")
			}
		})
	}
}

func assertTestRolloutTimes(t *testing.T, path string, atime, mtime time.Time) {
	t.Helper()
	_, gotATime, info, err := fileMetadata(path)
	if err != nil {
		t.Fatal(err)
	}
	if !gotATime.Equal(atime) || !info.ModTime().Equal(mtime) {
		t.Fatalf("atime/mtime changed from %v/%v to %v/%v", atime, mtime, gotATime, info.ModTime())
	}
}

func TestRolloutUndoRejectsUserChanges(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		for _, rewrite := range []bool{false, true} {
			ctx := t.Context()
			home := t.TempDir()
			old := "openai"
			if rewrite {
				old = "local"
			}
			path := writeTestRollout(t, home, "sessions/rollout.jsonl", []byte(rolloutTestHead(old, "", "")+"\nmessage\n"), time.Hour)
			r := testInspectRollout(t, home, path, "sinuo1")
			backup := testRolloutBackupPath(t)
			if err := backupRollout(ctx, r, backup); err != nil {
				t.Fatal(err)
			}
			if err := applyRollout(ctx, r, backup); err != nil {
				t.Fatal(err)
			}
			data := readTestRollout(t, path)
			if replaced {
				other := filepath.Join(filepath.Dir(path), "user-replacement")
				if err := os.WriteFile(other, data, r.Mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(other, path); err != nil {
					t.Fatal(err)
				}
			} else {
				data = append(data, []byte("user appended\n")...)
				if err := os.WriteFile(path, data, r.Mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, operation := range []func(context.Context, Rollout, string) error{preflightUndoRollout, undoRollout} {
				if err := operation(ctx, r, backup); !errors.Is(err, errRolloutChanged) {
					t.Fatalf("rewrite %t, replaced %t, want a conflict, got %v", rewrite, replaced, err)
				}
			}
			if got := readTestRollout(t, path); !bytes.Equal(got, data) {
				t.Fatal("undo discarded the user's changes")
			}
		}
	}
}

func TestRolloutReconcilesInterruptedInPlaceWrite(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	before := []byte(rolloutTestHead("openai", `,"history_mode":"paginated"`, "") + "\nuser message\n")
	path := writeTestRollout(t, home, "sessions/rollout.jsonl", before, time.Hour)
	r := testInspectRollout(t, home, path, "sinuo1")
	backup := testRolloutBackupPath(t)
	if err := backupRollout(ctx, r, backup); err != nil {
		t.Fatal(err)
	}
	backupDisk, err := openRolloutBackup(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer backupDisk.root.Close()
	line, err := loadRolloutBackupLine(backupDisk, r)
	if err != nil {
		t.Fatal(err)
	}
	start, end := changedRolloutBytes(line.original, line.updated)
	if err := writeRolloutIntent(backupDisk, ".intent", rolloutIntent{Identity: r.Identity, Hash: r.AfterHash, Start: start, End: end}); err != nil {
		t.Fatal(err)
	}
	// 只写入窗口的一部分，再模拟在原位撤回中间崩溃。
	partialEnd := start + 3
	writeTestWindow(t, path, start, line.updated[start:partialEnd])
	if err := preflightUndoRollout(ctx, r, backup); err != nil {
		t.Fatal(err)
	}
	if err := writeRolloutIntent(backupDisk, ".undo", rolloutIntent{Identity: r.Identity, Hash: r.BeforeHash, Start: start, End: partialEnd}); err != nil {
		t.Fatal(err)
	}
	writeTestWindow(t, path, start, line.original[start:start+1])
	if err := undoRollout(ctx, r, backup); err != nil {
		t.Fatal(err)
	}
	assertTestRolloutTimes(t, path, r.Atime, r.Mtime)
	if got := readTestRollout(t, path); !bytes.Equal(got, before) {
		t.Fatal("interrupted write was not recovered")
	}
}

func writeTestWindow(t *testing.T, path string, start int, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt(data, int64(start))
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestRolloutSkipsUnsafePathsAndCompression(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	data := []byte(rolloutTestHead("openai", "", "") + "\n")
	external := writeTestRollout(t, outside, "rollout.jsonl", data, time.Hour)
	plain := writeTestRollout(t, home, "sessions/rollout.jsonl", data, time.Hour)
	config := writeTestRollout(t, home, "config.toml", data, time.Hour)
	symlink := filepath.Join(home, "sessions", "linked.jsonl")
	if err := os.Symlink(external, symlink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	hardlink := filepath.Join(home, "sessions", "hardlinked.jsonl")
	if err := os.Link(plain, hardlink); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	alias := filepath.Join(home, "sessions", "alias")
	if err := os.Symlink(outside, alias); err != nil {
		t.Fatal(err)
	}
	compressed := compressTestRollout(t, data)
	multiple := writeTestRollout(t, home, "sessions/multiple.jsonl.zst", append(bytes.Clone(compressed), compressed...), time.Hour)
	for _, tc := range []struct{ path, reason string }{
		{"", "索引日志路径为空"},
		{external, errUnsafeRolloutPath.Error()},
		{config, errUnsafeRolloutPath.Error()},
		{symlink, errUnsafeRolloutFile.Error()},
		{hardlink, errUnsafeRolloutFile.Error()},
		{plain, errUnsafeRolloutFile.Error()},
		{filepath.Join(alias, "rollout.jsonl"), errUnsafeRolloutPath.Error()},
		{multiple, errRolloutCompression.Error()},
		{filepath.Join(home, "sessions", "missing.jsonl"), "日志未找到，续聊未验证"},
	} {
		r := testInspectRollout(t, home, tc.path, "sinuo1")
		if r.Action != "skip" || r.Reason != tc.reason {
			t.Fatalf("%s: want skip (%s), got %s (%s)", tc.path, tc.reason, r.Action, r.Reason)
		}
	}
}

func TestRolloutAcceptsCanonicalHomeAndIndexedAlias(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alternate-home")
	if err := os.Symlink(home, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	rel := "sessions/2026/11/rollout.jsonl"
	data := []byte(rolloutTestHead("openai", `,"history_mode":"paginated"`, "") + "\r\nmessage\n")
	actual := writeTestRollout(t, home, rel+".zst", compressTestRollout(t, data), time.Hour)
	resolved := testInspectRollout(t, home, filepath.Join(alias, rel), "sinuo1")
	if resolved.Action != "update" || resolved.Path != actual || resolved.Format != "jsonl.zst" {
		t.Fatalf("home alias with missing plain file: %+v", resolved)
	}
	path, id, size, mtime, reason := resolveRolloutRef(home, filepath.Join(alias, rel))
	if path != resolved.Path || id != resolved.Identity || size != resolved.Size || !mtime.Equal(resolved.Mtime) || reason != "" {
		t.Fatalf("ref differs from preview: %q %q %d %v %q", path, id, size, mtime, reason)
	}
	newPlain := writeTestRollout(t, home, rel, data, time.Hour)
	path, id, _, _, reason = resolveRolloutRef(home, filepath.Join(alias, rel))
	if path != newPlain || id == resolved.Identity || reason != "" {
		t.Fatalf("ref did not detect newly available plain file: %q %q %q", path, id, reason)
	}
	malicious := filepath.Join(home, "sessions", "escape.jsonl")
	if err := os.Symlink(actual, malicious); err != nil {
		t.Fatal(err)
	}
	link := testInspectRollout(t, home, filepath.Join(alias, "sessions", "escape.jsonl"), "sinuo1")
	if link.Action != "skip" || link.Reason != errUnsafeRolloutFile.Error() {
		t.Fatalf("rollout symlink accepted through home alias: %+v", link)
	}
}

func TestRolloutRejectsUnsafeOrChangedBackups(t *testing.T) {
	home := t.TempDir()
	data := []byte(rolloutTestHead("openai", "", "") + "\nuser message\n")
	path := writeTestRollout(t, home, "sessions/rollout.jsonl", data, time.Hour)
	r := testInspectRollout(t, home, path, "sinuo1")
	backup := testRolloutBackupPath(t)
	config := filepath.Join(filepath.Dir(backup), "config.toml")
	if err := os.WriteFile(config, []byte("original config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := backupRollout(t.Context(), r, config); !errors.Is(err, errRolloutJournal) {
		t.Fatalf("wrong backup basename accepted: %v", err)
	}
	if err := os.Link(config, backup); err == nil {
		if err := backupRollout(t.Context(), r, backup); !errors.Is(err, os.ErrExist) {
			t.Fatalf("hard linked backup accepted: %v", err)
		}
		if err := os.Remove(backup); err != nil {
			t.Fatal(err)
		}
	}
	if got := readTestRollout(t, config); string(got) != "original config" {
		t.Fatal("backup modified an unrelated file")
	}
	if err := backupRollout(t.Context(), r, backup); err != nil {
		t.Fatal(err)
	}
	head := readTestRollout(t, backup)
	changed := bytes.Replace(head, []byte(`"openai"`), []byte(`"localx"`), 1)
	if err := os.WriteFile(backup, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := applyRollout(t.Context(), r, backup); !errors.Is(err, errRolloutJournal) {
		t.Fatalf("modified backup accepted: %v", err)
	}
	if got := readTestRollout(t, path); !bytes.Equal(got, data) {
		t.Fatal("an invalid backup caused a rollout write")
	}
}
