package codexhistory

// 对账样本使用 Wangnov/codex-threadripper v0.3.6 的 status 及分页规则。
// https://github.com/Wangnov/codex-threadripper/tree/v0.3.6，许可见 THIRD_PARTY_NOTICES.txt。

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"os"

	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type historyFixture struct {
	*Manager
	db           *sql.DB
	path, config string
}

func historySetup(t *testing.T) *historyFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CODEX_SQLITE_HOME", "")
	t.Setenv("HOME", t.TempDir())
	raw := "# 原注释\r\nprofile = 'sync'\r\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	profile := []byte("model_provider = 'sinuo' # 独立文件\n")
	if err := os.WriteFile(filepath.Join(home, "sync.config.toml"), profile, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for p, want := range map[string][]byte{"config.toml": []byte(raw), "sync.config.toml": profile} {
			got, err := os.ReadFile(filepath.Join(home, p))
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("配置发生变化 %s: %v", p, err)
			}
		}
	})
	if err := os.Mkdir(filepath.Join(home, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	m := newManager(home, filepath.Join(t.TempDir(), "private-history"))
	m.find = func(ctx context.Context, home, profile string) (Discovery, error) {
		return discoverWithProcesses(ctx, home, profile, func(context.Context, string, []Store) ([]processStore, error) { return nil, nil })
	}
	m.idle = func(context.Context, []Store) error { return nil }
	path := filepath.Join(home, stateDBName)
	db := createFixtureDB(t, path)
	return &historyFixture{m, db, path, raw}
}

func createFixtureDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openHistoryDB(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	execHistorySQL(t, db, historyFixtureThreads)
	return db
}
func (f *historyFixture) log(t *testing.T, id, provider string, paginated bool) string {
	t.Helper()
	path := filepath.Join(f.home, "sessions", id+".jsonl")
	history := ""
	if paginated {
		history = `,"history_mode":"paginated"`
	}
	raw := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"model_provider\":%q%s}}\n{\"message\":\"保持原始字节\"}\n", id, provider, history)
	if !paginated {
		raw = strings.Replace(raw, "}}\n", "}}        \n", 1)
	}
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return path
}

func prepareHistory(t *testing.T, m *Manager, all bool) Report {
	t.Helper()
	status, err := m.Status(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range status.Discovery.Stores {
		if all || !s.Candidate {
			ids = append(ids, s.Identity)
		}
	}
	r, err := m.Preview(t.Context(), status.Token, ids)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func executeHistory(t *testing.T, m *Manager, r Report) Report {
	t.Helper()
	out, err := m.Execute(t.Context(), r.Token)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func seedThreads(t *testing.T, db *sql.DB, n int) {
	execHistorySQL(t, db, `WITH RECURSIVE x(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM x WHERE i<?)
	INSERT INTO threads(id,model_provider,archived) SELECT printf('%05d',i),'openai',i % 2 FROM x`, n)
}
func TestMissingLogsAreExcludedAtScale(t *testing.T) {
	f := historySetup(t)
	seedThreads(t, f.db, 10000)
	p := prepareHistory(t, f.Manager, true)
	r := executeHistory(t, f.Manager, p)
	if p.ExcludedIDs != 10000 || r.Stores[0].Expected != 0 || r.Stores[0].Updated != 0 || r.State != "blocked" {
		t.Fatal(r.State, p.ExcludedIDs)
	}
	assertHistoryCount(t, f.db, "openai", 10000)
}
func assertHistoryCount(t *testing.T, db *sql.DB, provider string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM threads WHERE model_provider=?", provider).Scan(&n); err != nil || n != want {
		t.Fatal(n, err)
	}
}
func TestHistorySharedLogsAndMatrix(t *testing.T) {
	f := historySetup(t)
	second := createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
	for _, db := range []*sql.DB{f.db, second} {
		for _, x := range []struct{ id, provider, path string }{
			{"blocked", "openai", f.log(t, "blocked", "local", true)},
			{"log-only", "sinuo", f.log(t, "log-only", "openai", true)},
			{"db-only", "openai", f.log(t, "db-only", "sinuo", true)},
			{"absent", "third", filepath.Join(f.home, "sessions", "missing.jsonl")},
			{"already-blocked", "sinuo", f.log(t, "already-blocked", "local", true)},
		} {
			execHistorySQL(t, db, "INSERT INTO threads (id,model_provider,rollout_path) VALUES(?,?,?)", x.id, x.provider, x.path)
		}
	}
	p := prepareHistory(t, f.Manager, true)
	if p.Unique != 5 || p.Logs.Update != 3 || p.Logs.Aligned != 1 || len(p.Excluded) != 2 || p.ExcludedIDs != 1 {
		t.Fatal(p.Unique, p.Logs, p.Excluded)
	}
	out := executeHistory(t, f.Manager, p)
	if out.State != "blocked" || out.BatchID != "" {
		t.Fatal(out.State)
	}
	for _, db := range []*sql.DB{f.db, second} {
		assertHistoryCount(t, db, "openai", 2)
		assertHistoryCount(t, db, "third", 1)
	}

}

func TestHistoryGuards(t *testing.T) {
	for _, kind := range []string{"cancel", "running", "write", "replacement", "backfill", "shared-outside"} {
		t.Run(kind, func(t *testing.T) {
			f := historySetup(t)
			log := f.log(t, "S", "openai", true)
			execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('S','openai',?)", log)
			second := createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
			execHistorySQL(t, second, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('S','openai',?)", log)
			find := f.find
			f.find = func(ctx context.Context, home, profile string) (Discovery, error) {
				d, e := find(ctx, home, profile)
				for i := range d.Stores {
					d.Stores[i].Candidate = false
				}
				return d, e
			}
			st, err := f.Status(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			ids := []string{st.Stores[0].Identity, st.Stores[1].Identity}
			if kind == "shared-outside" {
				ids = ids[:1]
			}
			p, err := f.Preview(t.Context(), st.Token, ids)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "cancel":
				err = f.Cancel(p.Token)
				if err != nil {
					t.Fatal(err)
				}
			case "running":
				f.idle = func(context.Context, []Store) error { return errors.New("客户端仍在运行") }
			case "write":
				execHistorySQL(t, f.db, "UPDATE threads SET updated_at=updated_at+1")
			case "replacement":
				if err := os.Rename(log, log+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(log, raw, 0600); err != nil {
					t.Fatal(err)
				}
			case "backfill":
				execHistorySQL(t, second, "CREATE TABLE backfill_state(id INTEGER PRIMARY KEY,status TEXT)")
				execHistorySQL(t, second, "INSERT INTO backfill_state VALUES(1,'running')")
				f.wait = func(ctx context.Context, paths []string) (map[string]bool, error) {
					return waitBackfillFor(ctx, paths, time.Millisecond, 20*time.Millisecond)
				}
			}
			out, err := f.Execute(t.Context(), p.Token)
			switch kind {
			case "backfill":
				if err != nil || out.State != "backfill" || len(out.Stores) != 2 {
					t.Fatalf("%+v %v", out, err)
				}
			case "shared-outside":
				if err != nil || out.State != "blocked" || out.Logs.Update != 0 || out.Stores[0].Updated != 0 {
					t.Fatalf("%+v %v", out, err)
				}
			default:
				if err == nil {
					t.Fatalf("预期拒绝执行 %+v", out)
				}
			}
			if after, e := os.ReadFile(log); e != nil || !bytes.Equal(raw, after) {
				t.Fatal("应保留共享日志", e)
			}
		})
	}
}

func TestHistoryFailureRecovery(t *testing.T) {
	for _, kind := range []string{"after-log", "after-db", "before-complete", "user-appended"} {
		t.Run(kind, func(t *testing.T) {
			f := historySetup(t)
			path := f.log(t, "S", "openai", true)
			execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('S','openai',?)", path)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var reopened atomic.Bool
			f.idle = func(context.Context, []Store) error {
				if reopened.Load() {
					return errors.New("客户端已重开")
				}
				return nil
			}
			f.checkpoint = func(point string) error {
				if point == kind || kind == "user-appended" && point == "before-complete" {
					return fmt.Errorf("模拟中断 %s", point)
				}
				if kind == "client-reopened" && point == "after-db" {
					reopened.Store(true)
				}
				return nil
			}
			out := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
			if kind == "after-log" || kind == "after-db" {
				if out.State != "failed" {
					t.Fatal(out)
				}
			} else {
				if out.State != "interrupted" {
					t.Fatal(out)
				}
				reopened.Store(false)
				m := newManager(f.home, f.root)
				m.idle = f.idle
				if kind == "user-appended" {
					file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = file.WriteString("新消息\n"); err != nil {
						t.Fatal(err)
					}
					file.Close()
				}
				list, err := m.Pending()
				if err != nil || len(list) != 1 {
					t.Fatal(list, err)
				}
				info, err := m.InspectRecovery(t.Context(), list[0].ID)
				if err != nil || info.State != "recovery" {
					t.Fatal(info, err)
				}
				got, err := m.Recover(t.Context(), list[0].ID)
				if err != nil {
					t.Fatal(err)
				}
				if kind == "user-appended" {
					if got.State != "rolledBack" || got.RestoreCase != "B" {
						t.Fatal(got)
					}
					rows, _, err := readThreads(t.Context(), f.path, "sinuo")
					if err != nil || rows[0].Provider != "openai" {
						t.Fatal(rows, err)
					}
					raw, _ := os.ReadFile(path)
					if !bytes.HasSuffix(raw, []byte("新消息\n")) {
						t.Fatal("追加的消息丢失")
					}
					return
				}
				if got.State != "rolledBack" {
					t.Fatal(got)
				}
			}
			rows, _, err := readThreads(t.Context(), f.path, "sinuo")
			if err != nil || rows[0].Provider != "openai" {
				t.Fatal(rows, err)
			}
			raw, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(raw, original) {
				t.Fatal("回滚未还原日志", err)
			}
		})
	}
}

func TestHistoryRoundTripAndIndependentTargets(t *testing.T) {
	f := historySetup(t)
	k := f.log(t, "K", "local", false)
	s := f.log(t, "S", "openai", true)
	execHistorySQL(t, f.db, "INSERT INTO threads (id,model_provider,rollout_path,archived) VALUES ('S','openai',?,1),('K','local',?,0)", s, k)
	out := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	if out.State != "complete" || out.Stores[0].Updated != 2 || out.Logs.Update != 2 {
		t.Fatal(out)
	}
	// 第二个 profile 由测试夹具提供。模拟进程证据还原 CLI 单独指定的 provider。
	reverse := filepath.Join(f.home, "reverse.config.toml")
	raw := []byte("model_provider='openai'\n")
	if err := os.WriteFile(reverse, raw, 0600); err != nil {
		t.Fatal(err)
	}
	status, err := f.Status(t.Context(), "reverse")
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.Preview(t.Context(), status.Token, []string{status.Stores[0].Identity})
	if err != nil {
		t.Fatal(err)
	}
	out = executeHistory(t, f.Manager, p)
	if out.State != "complete" || out.Stores[0].Updated != 2 || out.Stores[0].Archived != 1 || out.Logs.Update != 2 {
		t.Fatal(out)
	}
	if data, err := os.ReadFile(reverse); err != nil || !bytes.Equal(data, raw) {
		t.Fatal("独立配置被改写", err)
	}

	second := createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
	execHistorySQL(t, second, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('third','other',?)", f.log(t, "third", "other", false))
	find := f.find
	f.find = func(ctx context.Context, home, profile string) (Discovery, error) {
		d, e := find(ctx, home, profile)
		for i := range d.Stores {
			s := &d.Stores[i]
			s.Candidate = false
			if strings.Contains(s.Path, string(filepath.Separator)+"sqlite"+string(filepath.Separator)) {
				s.Target = "another"
				s.Uses = []StoreUse{{Client: "CLI", Target: s.Target, ProviderSource: "进程 --config model_provider"}}
			}
		}
		return d, e
	}
	status, err = f.Status(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var selected string
	for _, db := range status.Stores {
		if db.Target == "another" {
			selected = db.Identity
		}
	}
	_, err = f.Preview(t.Context(), status.Token, []string{status.Stores[0].Identity, status.Stores[1].Identity})
	if err == nil {
		t.Fatal("不同目标不应同批执行")
	}
	p, err = f.Preview(t.Context(), status.Token, []string{selected})
	if err != nil {
		t.Fatal(err)
	}
	out = executeHistory(t, f.Manager, p)
	if out.State != "complete" || out.Discovery.Target != "another" || out.Stores[0].Providers["another"] != 1 {
		t.Fatal(out)
	}
}

func TestHistoryPartialCommitAndReopen(t *testing.T) {
	f := historySetup(t)
	second := createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
	log := f.log(t, "S", "openai", true)
	for _, db := range []*sql.DB{f.db, second} {
		execHistorySQL(t, db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('S','openai',?)", log)
	}
	f.checkpoint = func(point string) error {
		if point == "after-db" {
			return errClientReopened
		}
		return nil
	}
	out := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	if out.State != "interrupted" {
		t.Fatal(out)
	}
	m := newManager(f.home, f.root)
	m.idle = f.idle
	r, err := m.InspectRecovery(t.Context(), out.BatchID)
	if err != nil || r.CanFinish {
		t.Fatal(r, err)
	}
	if got, err := m.Finish(t.Context(), out.BatchID); err == nil {
		t.Fatal(got)
	}
	r, err = m.Recover(t.Context(), out.BatchID)
	if err != nil || r.State != "rolledBack" {
		t.Fatal(r, err)
	}
	for _, db := range []*sql.DB{f.db, second} {
		var p string
		if err := db.QueryRow("SELECT model_provider FROM threads").Scan(&p); err != nil || p != "openai" {
			t.Fatal(p, err)
		}
	}
	f.checkpoint = func(point string) error {
		if point == "before-complete" {
			return errors.New("模拟完成标志落盘失败")
		}
		return nil
	}
	out = executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	r, err = m.InspectRecovery(t.Context(), out.BatchID)
	if err != nil || !r.CanFinish {
		t.Fatal(r, err)
	}
	r, err = m.Finish(t.Context(), out.BatchID)
	if err != nil || r.State != "verified" {
		t.Fatal(r, err)
	}
	if list, err := m.Pending(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestHistory2331WithoutExclusions(t *testing.T) {
	f := historySetup(t)
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2331 {
		id := fmt.Sprint(i)
		if _, err := tx.Exec("INSERT INTO threads(id,model_provider,rollout_path) VALUES(?,?,?)", id, "openai", f.log(t, id, "openai", true)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	out := executeHistory(t, f.Manager, prepareHistory(t, f.Manager, true))
	if out.State != "complete" || out.Stores[0].Updated != 2331 || out.Stores[0].Pending != 0 {
		t.Fatal(out)
	}
}

func TestHistoryRejectsNewlyIndexedFileDuringWrite(t *testing.T) {
	f := historySetup(t)
	path := filepath.Join(f.home, "sessions", "late.jsonl")
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('late','openai',?)", path)
	p := prepareHistory(t, f.Manager, true)
	f.log(t, "late", "openai", true)
	if _, err := f.Execute(t.Context(), p.Token); err == nil {
		t.Fatal("新增文件后旧预览仍然有效")
	}
	assertHistoryCount(t, f.db, "openai", 1)
}

func TestHistoryCancelAfterWritingLog(t *testing.T) {
	f := historySetup(t)
	path := f.log(t, "S", "openai", false)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('S','openai',?)", path)
	written, release := make(chan struct{}), make(chan struct{})
	f.checkpoint = func(point string) error {
		if point == "after-log" {
			close(written)
			<-release
		}
		return nil
	}
	p := prepareHistory(t, f.Manager, true)
	result := make(chan error, 1)
	go func() {
		r, err := f.Execute(t.Context(), p.Token)
		if err == nil && (r.State != "failed" || !strings.Contains(r.Message, "本批已撤回")) {
			err = fmt.Errorf("取消结果 %+v", r)
		}
		result <- err
	}()
	select {
	case <-written:
	case err := <-result:
		t.Fatalf("写前意外返回 %v", err)
	}
	err = f.Cancel(p.Token)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("取消后文件变化", err)
	}
	rows, _ := loadHistoryThreads(t, f.path, "sinuo")
	if rows[0].Provider != "openai" {
		t.Fatal(rows)
	}
}

func TestStatusCandidateStoresBestEffort(t *testing.T) {
	f := historySetup(t)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,archived,rollout_path) VALUES('t1','sinuo',0,''),('t2','sinuo',1,''),('t3','openai',0,'')")
	secondPath := filepath.Join(f.home, "sqlite", stateDBName)
	second := createFixtureDB(t, secondPath)
	execHistorySQL(t, second, "INSERT INTO threads(id,model_provider,archived,rollout_path) VALUES('old1','openai',0,'')")

	st, err := f.Status(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Stores) != 0 || st.Unique != 0 {
		t.Fatalf("未观察到进程且存在多个库时不应把候选库计入在用库: stores=%d unique=%d", len(st.Stores), st.Unique)
	}
	if len(st.CandidateStores) != 2 {
		t.Fatalf("expected 2 candidate store stats, got %+v", st.CandidateStores)
	}
	primaryPath, err := canonicalPath(f.path)
	if err != nil {
		t.Fatal(err)
	}
	canonicalSecond, err := canonicalPath(secondPath)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]StoreReport{}
	for _, s := range st.CandidateStores {
		byPath[s.Path] = s
	}
	primary := byPath[primaryPath]
	if primary.Total != 3 || primary.Pending != 1 || primary.Active != 2 || primary.Archived != 1 || primary.Providers["sinuo"] != 2 || primary.Providers["openai"] != 1 {
		t.Fatalf("primary candidate stats mismatch: %+v", primary)
	}
	legacy := byPath[canonicalSecond]
	if legacy.Total != 1 || legacy.Pending != 1 || legacy.Providers["openai"] != 1 {
		t.Fatalf("legacy candidate stats mismatch: %+v", legacy)
	}

	// 即使某个候选库损坏或不兼容旧结构，也不应阻塞 Status 或影响其他有效候选库的统计。
	_ = second.Close()
	if err := os.WriteFile(secondPath, []byte("not-a-sqlite-db"), 0600); err != nil {
		t.Fatal(err)
	}
	st2, err := f.Status(t.Context(), "")
	if err != nil {
		t.Fatalf("损坏的候选库不应导致 Status 报错: %v", err)
	}
	if len(st2.Stores) != 0 || len(st2.CandidateStores) != 1 || st2.CandidateStores[0].Path != primaryPath || st2.CandidateStores[0].Total != 3 {
		t.Fatalf("expected only readable candidate store stats, got %+v", st2.CandidateStores)
	}
}
