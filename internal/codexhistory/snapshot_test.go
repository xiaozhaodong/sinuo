package codexhistory

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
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
func TestSnapshotCompressedForkAndRestore(t *testing.T) {
	for _, used := range []bool{false, true} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			f := historySetup(t)
			ctx := t.Context()
			id := "S"
			head := `{"type":"session_meta","payload":{"id":"S","model_provider":"openai"}}` + "\n"
			tail := `{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model_provider_id":"openai"}}}` + "\n"
			risky := `{"type":"session_meta","payload":{"id":"S","model_provider":"x"}}` + "\n"
			body := head + tail + risky
			raw := compressTestRollout(t, []byte(body))
			path := writeTestRollout(t, f.home, "sessions/S.jsonl.zst", raw, time.Hour)
			fork := writeTestRollout(t, f.home, "archived_sessions/fork.jsonl", []byte(body), time.Hour)
			writeTestRollout(t, f.home, "sessions/old-fork.jsonl", []byte(strings.Replace(head, `"openai"`, "123", 1)), time.Hour)
			execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, "openai", strings.TrimSuffix(path, ".zst"))
			p, err := f.PreviewLinked(ctx, "", "sinuoo", nil)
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
			if !bytes.Contains(written, []byte(`"model_provider_id":"sinuoo"`)) || len(written) != len(body) {
				t.Fatal("后续记录或长度不符")
			}
			appended := "{\"message\":\"切换后新消息\"}\n"
			if used {
				compressed := compressTestRollout(t, []byte(string(written)+appended))
				if err := os.WriteFile(path, compressed, 0600); err != nil {
					t.Fatal(err)
				}
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('new','sinuoo',?)", f.log(t, "new", "sinuoo", false))
				// 首行被第三方编辑的额外日志应单独列出。
				if err := os.WriteFile(fork, []byte(strings.Replace(string(written), "sinuoo", "others", 1)), 0600); err != nil {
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
			if err = f.db.QueryRow("select model_provider from threads where id='S'").Scan(&current); err != nil || current != "sinuoo" {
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
	if err = rewriteRollout(context.Background(), l, want, l.PlainSize, l.Mtime); err != nil {
		t.Fatal(err)
	}
}

func TestFirstLineWidthAndRestore(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		for _, tc := range []struct {
			name, provider, pad, eol string
			growth                   int
		}{
			{"enough", "x", "      ", "\r\n", 0}, {"partial", "x", "  ", "\n", 3}, {"none", "sinuo", "", "\n", 1},
			{"shorter", "long-name", "", "\r\n", 0}, {"null-mode", "x", "\t", "\n", 5},
		} {
			t.Run(fmt.Sprintf("%t/%s", compressed, tc.name), func(t *testing.T) {
				f := historySetup(t)
				ctx := t.Context()
				suffix := ".jsonl"
				if compressed {
					suffix += ".zst"
				}
				encode := func(b []byte) []byte {
					if compressed {
						return compressTestRollout(t, b)
					}
					return b
				}
				head := fmt.Sprintf(`{"type":"session_meta","payload":{"id":"id","model_provider":%q,"history_mode":null}}`, tc.provider) + tc.pad + tc.eol
				tail := []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\"}}\n")
				raw := encode(append([]byte(head), tail...))
				name := writeTestRollout(t, f.home, "sessions/id"+suffix, raw, time.Hour)
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('id',?,?)", tc.provider, name)
				offsetPath := filepath.Join(f.home, "thread_history_1.sqlite")
				offsets, err := sql.Open("sqlite", offsetPath)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := offsets.Exec("CREATE TABLE positions(rollout_byte_offset INTEGER); INSERT INTO positions VALUES(?)", len(head)); err != nil {
					t.Fatal(err)
				}
				if err := offsets.Close(); err != nil {
					t.Fatal(err)
				}
				offsetBefore := readTestRollout(t, offsetPath)
				read := func() (string, []byte) {
					t.Helper()
					var first, rest []byte
					err := withLogReader(ctx, name, compressed, func(r *bufio.Reader) error {
						var e error
						first, e = rolloutHead(r)
						if e == nil {
							rest, e = io.ReadAll(r)
						}
						return e
					})
					if err != nil {
						t.Fatal(err)
					}
					return string(first), rest
				}
				id := uuid.NewString()
				p, err := f.PreviewLinked(ctx, "", "openai", nil)
				if err != nil || p.Report.ExcludedIDs != 0 || p.Report.Logs.GrowthBytes != int64(tc.growth) || p.Report.Logs.GrownFiles != btoi(tc.growth > 0) {
					t.Fatal(p.Report.Logs, err)
				}
				if r, err := f.ExecuteLinked(ctx, id, p); err != nil || r.State != "complete" {
					t.Fatal(r.State, r.Message, err)
				}
				want := strings.Replace(head, fmt.Sprintf("%q", tc.provider), `"openai"`, 1)
				delta := len("openai") - len(tc.provider)
				if delta > 0 {
					want = strings.TrimSuffix(want, tc.eol)
					want = strings.TrimSuffix(want, strings.Repeat(" ", delta-tc.growth)) + tc.eol
				} else {
					want = strings.TrimSuffix(want, tc.eol) + strings.Repeat(" ", -delta) + tc.eol
				}
				if got, rest := read(); got != want || len(got) != len(head)+tc.growth || !bytes.Equal(rest, tail) {
					t.Fatal("首行、正文或长度不符")
				}
				if r, err := f.RestoreLinkedSnapshot(ctx, id, true, false); err != nil || r.RestoreCase != "A" || !bytes.Equal(raw, readTestRollout(t, name)) {
					t.Fatal("A 未恢复原字节", err)
				}
				if err := f.UndoLinkedRestore(ctx, id); err != nil {
					t.Fatal(err)
				}
				fh, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = fh.Write(encode(tail)); err != nil {
					t.Fatal(err)
				}
				if err = fh.Close(); err != nil {
					t.Fatal(err)
				}
				if r, err := f.RestoreLinkedSnapshot(ctx, id, true, false); err != nil || r.RestoreCase != "B" {
					t.Fatal("情况 B", err)
				}
				want = strings.TrimSuffix(head, tc.eol) + strings.Repeat(" ", tc.growth) + tc.eol
				if got, rest := read(); got != want || !bytes.Equal(rest, bytes.Repeat(tail, 2)) {
					t.Fatal("B 未保持写后宽度或追加正文")
				}
				if !bytes.Equal(offsetBefore, readTestRollout(t, offsetPath)) {
					t.Fatal("偏移库发生更改")
				}
			})
		}
	}
}

func TestGrowingRolloutPreservesExternalReplacement(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		t.Run(fmt.Sprint(compressed), func(t *testing.T) {
			f := historySetup(t)
			contents := []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"id\",\"model_provider\":\"sinuo\"}}\n")
			name := "sessions/id.jsonl"
			external := append(bytes.Clone(contents), []byte("{\"type\":\"event_msg\"}\n")...)
			if compressed {
				name += ".zst"
				contents, external = compressTestRollout(t, contents), compressTestRollout(t, external)
			}
			path := writeTestRollout(t, f.home, name, contents, time.Hour)
			execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('id','sinuo',?)", path)
			f.checkpoint = func(at string) error {
				if at == "after-db" {
					temp := path + ".replacement"
					if err := os.WriteFile(temp, external, 0600); err != nil {
						return err
					}
					return os.Rename(temp, path)
				}
				return nil
			}
			p, err := f.PreviewLinked(t.Context(), "", "openai", nil)
			if err != nil {
				t.Fatal(err)
			}
			r, err := f.ExecuteLinked(t.Context(), uuid.NewString(), p)
			if err != nil || r.State != "failed" || !bytes.Equal(external, readTestRollout(t, path)) {
				t.Fatal("文件身份冲突后覆盖了外部替换", r.State, err)
			}
		})
	}
}

func TestSnapshotSummaryFieldsAndProgressReset(t *testing.T) {
	f := historySetup(t)
	ctx := t.Context()
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('t1','openai',?)", f.log(t, "t1", "openai", true))
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('t2','openai',?)", f.log(t, "t2", "openai", true))

	p := prepareHistory(t, f.Manager, true)
	if got := f.Progress(); got != (StageProgress{}) {
		t.Fatalf("预览结束后进度未清零：%+v", got)
	}
	res := executeHistory(t, f.Manager, p)
	if res.State != "complete" || res.BatchID == "" {
		t.Fatalf("执行失败：%+v", res)
	}
	if got := f.Progress(); got != (StageProgress{}) {
		t.Fatalf("执行结束后进度未清零：%+v", got)
	}

	// 验证 Status.Completed 携带新摘要字段。
	st, err := f.Status(ctx, "")
	if err != nil || len(st.Completed) != 1 {
		t.Fatalf("状态或已完成批次不符：%+v, %v", st.Completed, err)
	}
	item := st.Completed[0]
	if item.ID != res.BatchID || item.FromProvider != p.Discovery.Target || item.TargetProvider != p.Discovery.Target || item.Threads != 2 || item.BackupBytes <= 0 {
		t.Fatalf("批次摘要字段不完整：%+v（期望 id=%q from/target=%q）", item, res.BatchID, p.Discovery.Target)
	}

	// 验证 InspectRecovery 返回还原目标方向。
	rec, err := f.InspectRecovery(ctx, res.BatchID)
	if err != nil || rec.State != "recovery" || rec.Discovery.Target != p.Discovery.Target {
		t.Fatalf("InspectRecovery 缺少还原方向：%+v, %v", rec, err)
	}
	if got := f.Progress(); got != (StageProgress{}) {
		t.Fatalf("核对恢复结束后进度未清零：%+v", got)
	}

	// 验证旧格式 progress.json（无新字段）可正常读取。
	legacyID := uuid.NewString()
	legacyDir := filepath.Join(f.root, legacyID)
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyJSON := fmt.Sprintf(`{"id":%q,"state":"complete","created":"2026-01-01T00:00:00Z","SnapshotVersion":2}`, legacyID)
	if err := os.WriteFile(filepath.Join(legacyDir, "progress.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	st2, err := f.Status(ctx, "")
	if err != nil || len(st2.Completed) != 2 {
		t.Fatalf("旧格式批次兼容失败：%+v, %v", st2.Completed, err)
	}
	// 最新完成的排前面，旧格式零值不报错。
	if st2.Completed[0].ID != res.BatchID || st2.Completed[1].ID != legacyID || st2.Completed[1].Threads != 0 || st2.Completed[1].BackupBytes != 0 {
		t.Fatalf("批次排序或旧格式零值不符：%+v", st2.Completed)
	}
}
