package codexhistory

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHistoryReopensBetweenRollouts(t *testing.T) {
	for _, provider := range []string{"openai", "x"} { // 等长原位写入、增长改名替换。
		for _, action := range []string{"execute", "rollback"} {
			t.Run(action+"/"+provider, func(t *testing.T) {
				f := historySetup(t)
				var logs []string
				var before [][]byte
				for _, id := range []string{"a", "b"} {
					log := f.log(t, id, provider, false)
					logs = append(logs, log)
					raw, err := os.ReadFile(log)
					if err != nil {
						t.Fatal(err)
					}
					before = append(before, raw)
					execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, provider, log)
				}

				index, intent := 1, ".intent"
				if action == "rollback" {
					index, intent = 0, ".undo" // 撤回按相反顺序。
					f.checkpoint = func(at string) error {
						if at == "before-complete" {
							return errors.New("模拟完成标志写入中断")
						}
						return nil
					}
				}
				// 意图只在当前日志的备份或阶段文件准备好后出现。
				// 此时重新打开，能区分紧邻实际写入的检查和原有的循环入口检查。
				pattern := backupPath(filepath.Join(f.root, "*"), "log", index) + intent
				f.idle = func(context.Context, []Store) error {
					matches, err := filepath.Glob(pattern)
					if err != nil {
						return err
					}
					if len(matches) > 0 {
						return errors.New("测试客户端重新打开")
					}
					return nil
				}
				out := interruptedLegacyBatch(t, f.Manager, prepareHistory(t, f.Manager, false))
				if out.State != "interrupted" {
					t.Fatal(out.State, out.Message)
				}
				if action == "rollback" {
					var err error
					out, err = f.Recover(t.Context(), out.BatchID)
					if err != nil || out.State != "conflict" {
						t.Fatal(out, err)
					}
				}
				if !strings.Contains(out.Message, errClientReopened.Error()) || !strings.Contains(out.Message, "测试客户端重新打开") {
					t.Fatal(out.Message)
				}
				for i, log := range logs {
					raw, err := os.ReadFile(log)
					// 两种中断都停在 a 已同步、b 尚未同步的状态。
					want := before[i]
					if i == 0 {
						l, err := parseRolloutLine(before[i][:bytes.IndexByte(before[i], '\n')+1], []string{"a", "b"}[i], "sinuo")
						if err != nil {
							t.Fatal(err)
						}
						want = append(bytes.Clone(l.updated), before[i][len(l.original):]...)
					}
					if err != nil || !bytes.Equal(raw, want) {
						t.Fatalf("中断后的日志 %s: %s, %v", log, raw, err)
					}
				}
				f.idle = func(context.Context, []Store) error { return nil }
				result, err := f.Recover(t.Context(), out.BatchID)
				if err != nil || result.State != "rolledBack" {
					t.Fatal(result, err)
				}
				for i, log := range logs {
					if raw, err := os.ReadFile(log); err != nil || !bytes.Equal(raw, before[i]) {
						t.Fatalf("退出后撤回日志 %s: %s, %v", log, raw, err)
					}
				}
				var count int
				if err := f.db.QueryRow("SELECT count(*) FROM threads WHERE model_provider=?", provider).Scan(&count); err != nil || count != 2 {
					t.Fatal(count, err)
				}
			})
		}
	}
}

func TestHistoryResumeGuardsTimestampRestore(t *testing.T) {
	f := interruptedHistory(t, "after-db")
	m := f.restart()
	var committed atomic.Bool
	m.checkpoint = func(at string) error {
		if at == "after-db" {
			committed.Store(true)
		}
		return nil
	}
	m.idle = func(context.Context, []Store) error {
		if committed.Load() {
			return errors.New("续做期间重新打开")
		}
		return nil
	}
	r, err := m.Resume(t.Context(), f.batchID)
	if err != nil || r.State != "interrupted" || !strings.Contains(r.Message, "核验日志") || !strings.Contains(r.Message, "续做期间重新打开") {
		t.Fatal(r, err)
	}
}
