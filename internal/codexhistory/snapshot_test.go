package codexhistory

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"
)

func TestSnapshotExcludesEveryUnsafeIndex(t *testing.T) {
	f := historySetup(t)
	add := func(id, path string) {
		execHistorySQL(t, f.db, "INSERT INTO threads(id,rollout_path,model_provider) VALUES(?,?,'openai')", id, path)
	}
	path := f.log(t, "shared", "openai", true)
	add("shared", path)
	add("other", path)
	add("missing", filepath.Join(f.home, "sessions", "missing.jsonl"))
	// 解压首行超出识别边界，数据库须与不可处理的日志一同排除。
	tooLarge := filepath.Join(f.home, "sessions", "limit.jsonl.zst")
	if err := os.WriteFile(tooLarge, compressTestRollout(t, bytes.Repeat([]byte(" "), maxRolloutHead+1)), 0600); err != nil {
		t.Fatal(err)
	}
	add("limit", tooLarge)
	add("ok", f.log(t, "ok", "openai", true))
	p := prepareHistory(t, f.Manager, true)
	if p.ExcludedIDs != 4 || p.Stores[0].Expected != 0 || len(p.Excluded) != 4 {
		t.Fatalf("排除 %d，预计 %d", p.ExcludedIDs, p.Stores[0].Expected)
	}
	reasons := map[string]string{}
	for _, r := range p.Excluded {
		reasons[r.ID] = r.Reason
	}
	if reasons["other"] != reasons["shared"] || !strings.Contains(reasons["other"], "不同线程") || reasons["missing"] == "" || reasons["limit"] == "" {
		t.Fatal(reasons)
	}
	r := executeHistory(t, f.Manager, p)
	if r.State != "blocked" || r.BatchID != "" {
		t.Fatal(r.State)
	}
	assertHistoryCount(t, f.db, "openai", 5)
}
func TestFixedWidthMetadata(t *testing.T) {
	for _, tc := range []struct{ provider, padding, mode, want, action string }{
		{"openai", "", "", " ", "update"}, {"x", "     ", `,"history_mode":null`, " ", "update"}, {"x", "", "", "", "block"}, {"x", "", " ,\"history_mode\":null", "", "block"}, {"x", "\t\t\t\t", `,"history_mode":"paginated"`, "", "block"},
	} {
		t.Run(tc.provider+tc.mode+tc.padding, func(t *testing.T) {
			home := t.TempDir()
			head := fmt.Sprintf(`{"type":"session_meta","payload":{"id":"a","model_provider":%q%s}}`, tc.provider, tc.mode) + tc.padding + "\r\n"
			path := writeTestRollout(t, home, "sessions/a.jsonl", []byte(head+"opaque payload\n"), time.Hour)
			l, err := inspectFixed(t.Context(), home, "a", path, "sinuo")
			if err != nil || l.Action != tc.action {
				t.Fatal(l.Action, l.Reason, err)
			}
			if tc.action == "block" {
				return
			}
			next, err := patchedHead([]byte(head), l)
			if err != nil || len(next) != len(head) || !bytes.HasSuffix(next, []byte("}}"+tc.want+"\r\n")) {
				t.Fatal(string(next), err)
			}
		})
	}
}
func TestSnapshotCompressedForkAndRestore(t *testing.T) {
	for _, used := range []bool{false, true} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			f := historySetup(t)
			ctx := t.Context()
			id := "S"
			head := `{"type":"session_meta","payload":{"id":"S","model_provider":"openai"}}` + "\n"
			tail := `{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model_provider_id":"local"}}}` + "\n"
			risky := `{"type":"session_meta","payload":{"id":"S","model_provider":"x"}}` + "\n"
			body := head + tail + risky
			raw := compressTestRollout(t, []byte(body))
			path := writeTestRollout(t, f.home, "sessions/S.jsonl.zst", raw, time.Hour)
			fork := writeTestRollout(t, f.home, "archived_sessions/fork.jsonl", []byte(body), time.Hour)
			writeTestRollout(t, f.home, "sessions/old-fork.jsonl", []byte(strings.Replace(head, "openai", "x", 1)), time.Hour)
			execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, "openai", strings.TrimSuffix(path, ".zst"))
			p, err := f.PreviewLinked(ctx, "", "sinuo", nil)
			if err != nil || p.Report.ExcludedIDs != 0 || p.Report.Logs.Extra != 2 || p.Report.Logs.ExtraSkipped != 1 || p.Report.Logs.TailUpdates != 2 || p.Report.Logs.RiskyRecords != 2 {
				t.Fatal(err, p.Report.Logs)
			}
			key := uuid.NewString()
			r, err := f.ExecuteLinked(ctx, key, p)
			if err != nil || r.State != "complete" {
				t.Fatal(err, r.State, r.Message)
			}
			if err := f.FinalizeLinked(ctx, key); err != nil {
				t.Fatal(err)
			}
			written := readTestRollout(t, fork)
			if !bytes.Contains(written, []byte(`"model_provider_id":"sinuo"`)) || len(written) != len(body) {
				t.Fatal("后续记录或长度不符")
			}
			appended := "{\"message\":\"切换后新消息\"}\n"
			if used {
				compressed := compressTestRollout(t, []byte(string(written)+appended))
				if err := os.WriteFile(path, compressed, 0600); err != nil {
					t.Fatal(err)
				}
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('new','sinuo',?)", f.log(t, "new", "sinuo", false))
				// 首行被第三方编辑的额外日志应单独列出。
				if err := os.WriteFile(fork, []byte(strings.Replace(string(written), "sinuo", "other", 1)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r, err = f.RestoreLinkedSnapshot(ctx, key, true, false)
			if err != nil {
				t.Fatal(err)
			}
			if used {
				if r.RestoreCase != "B" || len(r.Conflicts) != 1 || r.NewThreads != 1 {
					t.Fatal(r.RestoreCase, r.Conflicts, r.NewThreads)
				}
				var plain []byte
				err = withLogReader(ctx, path, true, func(br *bufio.Reader) error { var e error; plain, e = io.ReadAll(br); return e })
				if err != nil || !bytes.HasPrefix(plain, []byte(head)) || !bytes.HasSuffix(plain, []byte(appended)) {
					t.Fatal("还原丢失正文", err)
				}
			} else if r.RestoreCase != "A" || !bytes.Equal(readTestRollout(t, path), raw) || string(readTestRollout(t, fork)) != body {
				t.Fatal("情况 A 未逐字节还原")
			}
			if err := f.UndoLinkedRestore(ctx, key); err != nil {
				t.Fatal(err)
			}
			var current string
			if err = f.db.QueryRow("select model_provider from threads where id='S'").Scan(&current); err != nil || current != "sinuo" {
				t.Fatal(current, err)
			}
			if _, err = f.RestoreLinkedSnapshot(ctx, key, true, false); err != nil {
				t.Fatal(err)
			}
			execHistorySQL(t, f.db, "UPDATE threads SET cwd='/edited' WHERE id='S'")
			if err = f.UndoLinkedRestore(ctx, key); err == nil {
				t.Fatal("覆盖了还原后新写入的数据库")
			}
		})
	}
}
func TestZstdStreamsPastOldLimit(t *testing.T) {
	home := t.TempDir()
	head := `{"type":"session_meta","payload":{"id":"large","model_provider":"local"}}` + "\n"
	path := writeTestRollout(t, home, "sessions/large.jsonl.zst", nil, time.Hour)
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(enc, head); err != nil {
		t.Fatal(err)
	}
	chunk := []byte(`{"type":"response_item","payload":"` + strings.Repeat("a", 1<<20) + `"}` + "\n")
	for range 66 {
		if _, err = enc.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err = enc.Close(); err != nil {
		t.Fatal(err)
	}
	if err = out.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := inspectFixed(t.Context(), home, "large", path, "sinuo")
	if err != nil || l.Action != "update" || l.PlainSize <= 64<<20 {
		t.Fatal(l.Action, l.PlainSize, err)
	}
	want := []byte(strings.Replace(head, "local", "sinuo", 1))
	if err = rewriteFixed(context.Background(), l, false, want, l.PlainSize, l.Mtime); err != nil {
		t.Fatal(err)
	}
}
