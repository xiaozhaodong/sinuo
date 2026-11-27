package codexhistory

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type resumeFixture struct {
	*historyFixture
	firstDB             *sql.DB
	firstLog, secondLog string
	batchID             string
}

func interruptedHistory(t *testing.T, point string) resumeFixture {
	t.Helper()
	f := historySetup(t)
	first := createFixtureDB(t, filepath.Join(f.home, "sqlite", stateDBName))
	firstLog := f.log(t, "first", "openai", true)
	secondLog := f.log(t, "second", "openai", true)
	execHistorySQL(t, first, `INSERT INTO threads(id,model_provider,rollout_path) VALUES('first','openai',?)`, firstLog)
	execHistorySQL(t, f.db, `INSERT INTO threads(id,model_provider,rollout_path) VALUES('second','openai',?)`, secondLog)
	f.checkpoint = func(at string) error {
		if at == point {
			return errClientReopened
		}
		return nil
	}
	out := interruptedLegacyBatch(t, f.Manager, prepareHistory(t, f.Manager, true))
	if out.State != "interrupted" || out.BatchID == "" {
		t.Fatal(out)
	}
	assertResumeProvider(t, first, "sinuo")
	assertResumeProvider(t, f.db, "openai")
	return resumeFixture{f, first, firstLog, secondLog, out.BatchID}
}

func (f resumeFixture) restart() *Manager {
	m := newManager(f.home, f.root)
	m.find, m.idle = f.find, f.idle
	return m
}

func assertResumeProvider(t *testing.T, db *sql.DB, expected string) {
	t.Helper()
	var provider string
	if err := db.QueryRow(`SELECT model_provider FROM threads`).Scan(&provider); err != nil || provider != expected {
		t.Fatalf("provider = %q，预期 %q: %v", provider, expected, err)
	}
}

func TestHistoryResumePartialBatch(t *testing.T) {
	for _, point := range []string{"after-db", "after-db-commit"} {
		t.Run(point, func(t *testing.T) {
			f := interruptedHistory(t, point)
			m := f.restart()
			shown, err := m.InspectRecovery(t.Context(), f.batchID)
			if err != nil || !shown.CanResume || shown.CanFinish {
				t.Fatal(shown, err)
			}
			r, err := m.Resume(t.Context(), f.batchID)
			if err != nil || r.State != "complete" || len(r.Stores) != 2 {
				t.Fatal(r, err)
			}
			first := r.Stores[0]
			if first.Expected != 1 || first.Pending != 0 || r.Stores[1].Updated != 1 || r.Stores[1].Pending != 0 {
				t.Fatal(r.Stores)
			}
			if point == "after-db-commit" && (first.Updated != 0 || !strings.Contains(first.Message, "提交来源")) || point == "after-db" && first.Updated != 1 {
				t.Fatal("来源不明的行不能计入已写入", first)
			}
			assertResumeProvider(t, f.firstDB, "sinuo")
			assertResumeProvider(t, f.db, "sinuo")
			if pending, err := m.Pending(); err != nil || len(pending) != 0 {
				t.Fatal(pending, err)
			}
		})
	}
}

func TestHistoryResumeWithLaterEdits(t *testing.T) {
	f := interruptedHistory(t, "after-db-commit")
	execHistorySQL(t, f.firstDB, `UPDATE threads SET updated_at_ms = 1234 WHERE id = 'first'`)
	m := f.restart()
	r, err := m.InspectRecovery(t.Context(), f.batchID)
	if err != nil || r.CanResume || r.CanFinish {
		t.Fatal(r, err)
	}
	if r, err = m.Resume(t.Context(), f.batchID); err == nil || !strings.Contains(err.Error(), "first") {
		t.Fatal(r, err)
	}
	assertResumeProvider(t, f.firstDB, "sinuo")
	assertResumeProvider(t, f.db, "openai")
	r, err = m.Recover(t.Context(), f.batchID)
	if err != nil || r.State != "conflict" || !strings.Contains(r.Message, "first") {
		t.Fatal(r, err)
	}
	var edited int64
	if err := f.firstDB.QueryRow(`SELECT updated_at_ms FROM threads`).Scan(&edited); err != nil || edited != 1234 {
		t.Fatal("撤回影响了后续用户编辑", edited, err)
	}
}

func TestHistoryResumePreservesUnattributedCommitOnLaterRollback(t *testing.T) {
	f := interruptedHistory(t, "after-db-commit")
	m := f.restart()
	m.checkpoint = func(point string) error {
		if point == "after-db" {
			return errors.New("模拟续做中断")
		}
		return nil
	}
	r, err := m.Resume(t.Context(), f.batchID)
	if err != nil || r.State != "interrupted" {
		t.Fatal(r, err)
	}
	assertResumeProvider(t, f.firstDB, "sinuo")
	assertResumeProvider(t, f.db, "sinuo")
	m = f.restart()
	r, err = m.Recover(t.Context(), f.batchID)
	if err != nil || r.State != "conflict" || !strings.Contains(r.Message, "first") {
		t.Fatal(r, err)
	}
	assertResumeProvider(t, f.firstDB, "sinuo")
	assertResumeProvider(t, f.db, "openai")
	for path, expected := range map[string]string{f.firstLog: "sinuo", f.secondLog: "openai"} {
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), `"model_provider":"`+expected+`"`) {
			t.Fatalf("日志 %s 未保留已核对的 provider %s: %v", path, expected, err)
		}
	}
}

func TestHistoryFinishWithPaginationExclusions(t *testing.T) {
	for _, hasUpdate := range []bool{false, true} {
		f := historySetup(t)
		blocked := f.log(t, "blocked", "x", true)
		execHistorySQL(t, f.db, `INSERT INTO threads(id,model_provider,rollout_path,archived) VALUES('blocked','openai',?,1)`, blocked)
		if hasUpdate {
			writable := f.log(t, "writable", "openai", true)
			execHistorySQL(t, f.db, `INSERT INTO threads(id,model_provider,rollout_path) VALUES('writable','openai',?)`, writable)
		}
		f.checkpoint = func(point string) error {
			if point == "before-complete" {
				return errors.New("模拟完成标志未落盘")
			}
			return nil
		}
		out := interruptedLegacyBatch(t, f.Manager, prepareHistory(t, f.Manager, true))
		if out.State != "interrupted" {
			t.Fatal(out)
		}
		m := newManager(f.home, f.root)
		m.idle = f.idle
		r, err := m.Finish(t.Context(), out.BatchID)
		want := "blocked"
		if hasUpdate {
			want = "partial"
		}
		if err != nil || r.State != want || len(r.Excluded) != 1 || r.Excluded[0].ID != "blocked" ||
			!r.Excluded[0].Archived || r.Stores[0].Pending != 1 || r.Logs.Blocked != 1 {
			t.Fatal(r, err)
		}
	}
}
