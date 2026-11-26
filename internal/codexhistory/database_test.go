package codexhistory

// SQLite 状态、备份及更新测试依据 Wangnov/codex-threadripper v0.3.6 的规则设计。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/state_db.rs
// 许可见同目录 THIRD_PARTY_NOTICES.txt。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const historyFixtureThreads = `CREATE TABLE threads (
	id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL DEFAULT '/project',
	rollout_path TEXT NOT NULL DEFAULT '', archived INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL DEFAULT 0, updated_at_ms INTEGER, title TEXT,
	"extra ""info""" BLOB, last_seen DATETIME
)`

func newHistoryDatabase(t testing.TB) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), `codex state #'%25.sqlite`)
	db, err := openHistoryDB(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	execHistorySQL(t, db, historyFixtureThreads)
	return path, db
}

func execHistorySQL(t testing.TB, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func loadHistoryThreads(t testing.TB, path, target string) ([]Thread, StoreStatus) {
	t.Helper()
	threads, status, err := readThreads(t.Context(), path, target)
	if err != nil {
		t.Fatal(err)
	}
	return threads, status
}

func TestDatabaseStatusAndBlockedRows(t *testing.T) {
	path, db := newHistoryDatabase(t)
	threads, status := loadHistoryThreads(t, path, "openai")
	if len(threads) != 0 || !reflect.DeepEqual(status, StoreStatus{
		Providers: map[string]int{}, ActiveByProvider: map[string]int{}, ArchivedByProvider: map[string]int{},
	}) {
		t.Fatalf("空 threads 的状态意外: %+v %+v", threads, status)
	}
	execHistorySQL(t, db, `WITH RECURSIVE ids(n) AS (
		VALUES(1) UNION ALL SELECT n + 1 FROM ids WHERE n < 2331
	) INSERT INTO threads(id, model_provider, archived) SELECT printf('%04d', n), 'openai', n % 2 FROM ids`)
	before, status := loadHistoryThreads(t, path, "openai")
	want := StoreStatus{
		Total: 2331, Active: 1165, Archived: 1166, Providers: map[string]int{"openai": 2331},
		ActiveByProvider: map[string]int{"openai": 1165}, ArchivedByProvider: map[string]int{"openai": 1166},
	}
	if !reflect.DeepEqual(status, want) || before[0].ID != "0001" || before[2330].ID != "2331" {
		t.Fatalf("初始库状态意外: %+v", status)
	}
	_, switched := loadHistoryThreads(t, path, "sinuo1")
	if switched.Pending != 2331 {
		t.Fatalf("切换目标后应有 2331 行待更新: %+v", switched)
	}
	blocked := map[string]bool{"0001": true, "2330": true}
	n, err := changeRows(t.Context(), fixtureStore(t, path), before, "sinuo1", blocked)
	if err != nil || n != 2329 {
		t.Fatalf("应更新 2329 行, 实际 %d, 错误 %v", n, err)
	}
	after, status := loadHistoryThreads(t, path, "sinuo1")
	want.Pending = 2
	want.Providers = map[string]int{"openai": 2, "sinuo1": 2329}
	want.ActiveByProvider = map[string]int{"openai": 1, "sinuo1": 1164}
	want.ArchivedByProvider = map[string]int{"openai": 1, "sinuo1": 1165}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("同步后状态意外: %+v", status)
	}
	for i, row := range after {
		provider := "sinuo1"
		if blocked[row.ID] {
			provider = "openai"
		}
		if row.Provider != provider || !sameThreadContents(row, before[i]) {
			t.Fatalf("线程 %q 的 provider 或非 provider 字段意外变化", row.ID)
		}
	}
	if n, err := changeRows(t.Context(), fixtureStore(t, path), after, "sinuo1", blocked); n != 0 || err != nil {
		t.Fatalf("重复执行更新 %d 行, 错误 %v", n, err)
	}
	if err := undoRows(t.Context(), fixtureStore(t, path), before, "sinuo1", blocked); err != nil {
		t.Fatal(err)
	}
	undone, _ := loadHistoryThreads(t, path, "openai")
	if !reflect.DeepEqual(undone, before) {
		t.Fatal("撤销后与原始快照不符")
	}
}

func TestDatabaseFingerprintIncludesExactNonProviderValues(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `INSERT INTO threads (id, model_provider, "extra ""info""", last_seen) VALUES ('example', 'local', ?, ?)`, []byte{0, 255}, "2026-11-26 00:00:00")
	before, _ := loadHistoryThreads(t, path, "openai")
	execHistorySQL(t, db, `UPDATE threads SET model_provider = 'openai'`)
	providerChanged, _ := loadHistoryThreads(t, path, "openai")
	if !sameThreadContents(before[0], providerChanged[0]) {
		t.Fatal("仅切换 provider 改变了行指纹")
	}
	execHistorySQL(t, db, `UPDATE threads SET last_seen = ?`, "2026-11-26T00:00:00Z")
	timeChanged, _ := loadHistoryThreads(t, path, "openai")
	if sameThreadContents(providerChanged[0], timeChanged[0]) {
		t.Fatal("SQLite 时间文本的原始表示变化没有进入指纹")
	}
	execHistorySQL(t, db, `UPDATE threads SET "extra ""info""" = CAST("extra ""info""" AS TEXT)`)
	typeChanged, _ := loadHistoryThreads(t, path, "openai")
	if sameThreadContents(timeChanged[0], typeChanged[0]) {
		t.Fatal("SQLite 存储类型变化没有进入指纹")
	}
	execHistorySQL(t, db, `UPDATE threads SET updated_at_ms = 1000, title = '消息'`)
	userChanged, _ := loadHistoryThreads(t, path, "openai")
	if sameThreadContents(typeChanged[0], userChanged[0]) {
		t.Fatal("新增消息对应的列变化没有进入指纹")
	}
}

func TestDatabaseNoThreadsOrNullProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.sqlite")
	db, err := openHistoryDB(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execHistorySQL(t, db, `CREATE TABLE unrelated (id TEXT)`)
	if _, _, err := readThreads(t.Context(), path, "sinuo1"); err == nil || !strings.Contains(err.Error(), "threads") {
		t.Fatalf("应报告缺少 threads 表: %v", err)
	}
	execHistorySQL(t, db, `CREATE TABLE threads (id TEXT, model_provider TEXT, cwd TEXT, rollout_path TEXT, archived INTEGER)`)
	execHistorySQL(t, db, `INSERT INTO threads VALUES ('null-provider', NULL, '', '', 0)`)
	if _, _, err := readThreads(t.Context(), path, "sinuo1"); err == nil || !strings.Contains(err.Error(), "null-provider") {
		t.Fatalf("应报告 schema 不兼容的 NULL provider 行: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing.sqlite")
	if _, _, err := readThreads(t.Context(), missing, "sinuo1"); err == nil {
		t.Fatal("读取不存在的库应报错")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("读取不存在的库后不应创建文件: %v", err)
	}
}

func TestDatabaseRejectsStaleRowsAndCommitsNoPartialWrite(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `INSERT INTO threads(id, model_provider) VALUES ('a', 'local'), ('b', 'custom')`)
	before, _ := loadHistoryThreads(t, path, "sinuo1")
	execHistorySQL(t, db, `UPDATE threads SET updated_at = 1000 WHERE id = 'b'`)
	if n, err := changeRows(t.Context(), fixtureStore(t, path), before, "sinuo1", nil); n != 0 || err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("应报告 b 行已变化, 更新 %d 行, 错误 %v", n, err)
	}
	current, _ := loadHistoryThreads(t, path, "sinuo1")
	if current[0].Provider != "local" || current[1].Provider != "custom" {
		t.Fatalf("并发变更导致事务写入: %+v", current)
	}
	t.Run("第二行语句失败", func(t *testing.T) {
		execHistorySQL(t, db, `CREATE TRIGGER fail_b BEFORE UPDATE OF model_provider ON threads WHEN new.id = 'b' BEGIN SELECT RAISE(ABORT, '故障注入'); END`)
		if n, err := changeRows(t.Context(), fixtureStore(t, path), current, "sinuo1", nil); n != 0 || err == nil || !strings.Contains(err.Error(), "故障注入") {
			t.Fatalf("应回滚首行, 更新 %d 行, 错误 %v", n, err)
		}
		unchanged, _ := loadHistoryThreads(t, path, "sinuo1")
		if !reflect.DeepEqual(current, unchanged) {
			t.Fatalf("故障后发生部分写入: %+v", unchanged)
		}
		execHistorySQL(t, db, `DROP TRIGGER fail_b`)
	})
	t.Run("写入后回读变化", func(t *testing.T) {
		execHistorySQL(t, db, `CREATE TRIGGER touch AFTER UPDATE OF model_provider ON threads BEGIN UPDATE threads SET title = '变化' WHERE id = new.id; END`)
		if n, err := changeRows(t.Context(), fixtureStore(t, path), current, "sinuo1", nil); n != 0 || err == nil || !strings.Contains(err.Error(), "回读") {
			t.Fatalf("应发现回读不符, 更新 %d 行, 错误 %v", n, err)
		}
		unchanged, _ := loadHistoryThreads(t, path, "sinuo1")
		if !reflect.DeepEqual(current, unchanged) {
			t.Fatalf("回读不符后发生部分写入: %+v", unchanged)
		}
		execHistorySQL(t, db, `DROP TRIGGER touch`)
	})
	t.Run("触发器写入其他表", func(t *testing.T) {
		execHistorySQL(t, db, `CREATE TABLE unexpected (id TEXT)`)
		execHistorySQL(t, db, `CREATE TRIGGER side_effect AFTER UPDATE OF model_provider ON threads BEGIN INSERT INTO unexpected VALUES (new.id); END`)
		if n, err := changeRows(t.Context(), fixtureStore(t, path), current, "sinuo1", nil); n != 0 || err == nil || !strings.Contains(err.Error(), "实际改变了") {
			t.Fatalf("应发现触发器的写入, 更新 %d 行, 错误 %v", n, err)
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM unexpected`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("事务应回滚触发器写入, 有 %d 行, 错误 %v", n, err)
		}
	})
}

func TestDatabaseUndoRetainsLaterEditsAndRestoresOtherRows(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `INSERT INTO threads(id, model_provider) VALUES ('a-restore', 'local'), ('b-edited', 'local'),
		('c-already-target', 'sinuo1'), ('d-blocked', 'custom'), ('e-deleted', 'other'), ('f-new-provider', 'local')`)
	before, _ := loadHistoryThreads(t, path, "sinuo1")
	blocked := map[string]bool{"d-blocked": true}
	if n, err := changeRows(t.Context(), fixtureStore(t, path), before, "sinuo1", blocked); n != 4 || err != nil {
		t.Fatalf("更新 %d 行, 错误 %v", n, err)
	}
	execHistorySQL(t, db, `UPDATE threads SET updated_at_ms = 1000 WHERE id = 'b-edited'`)
	execHistorySQL(t, db, `DELETE FROM threads WHERE id = 'e-deleted'`)
	execHistorySQL(t, db, `UPDATE threads SET model_provider = 'later' WHERE id = 'f-new-provider'`)
	execHistorySQL(t, db, `INSERT INTO threads(id, model_provider) VALUES ('g-new', 'sinuo1')`)
	undoErr := undoRows(t.Context(), fixtureStore(t, path), before, "sinuo1", blocked)
	for _, id := range []string{"b-edited", "e-deleted", "f-new-provider"} {
		if undoErr == nil || !strings.Contains(undoErr.Error(), id) {
			t.Fatalf("未报告 %s 冲突: %v", id, undoErr)
		}
	}
	after, _ := loadHistoryThreads(t, path, "sinuo1")
	want := map[string]string{"a-restore": "local", "b-edited": "sinuo1", "c-already-target": "sinuo1", "d-blocked": "custom", "f-new-provider": "later", "g-new": "sinuo1"}
	for _, row := range after {
		if want[row.ID] != row.Provider {
			t.Fatalf("线程 %q 的 provider 不符: %q", row.ID, row.Provider)
		}
	}
	if len(after) != len(want) || sameThreadContents(before[1], after[1]) {
		t.Fatal("撤销影响了用户修改或删除的会话")
	}
}

func TestDatabaseRejectsWriteAndCommitLocks(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `INSERT INTO threads(id, model_provider) VALUES ('example', 'local')`)
	before, _ := loadHistoryThreads(t, path, "sinuo1")
	for _, mode := range []string{"BEGIN IMMEDIATE", "BEGIN"} {
		t.Run(mode, func(t *testing.T) {
			conn, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.ExecContext(t.Context(), mode); err != nil {
				t.Fatal(err)
			}
			defer conn.ExecContext(context.Background(), `ROLLBACK`)
			var provider string
			if err := conn.QueryRowContext(t.Context(), `SELECT model_provider FROM threads`).Scan(&provider); err != nil {
				t.Fatal(err)
			}
			// IMMEDIATE 挡住 BEGIN，普通读锁允许更新随后挡住 COMMIT。
			n, err := changeRows(t.Context(), fixtureStore(t, path), before, "sinuo1", nil)
			if n != 0 || !isSQLiteLocked(err) {
				t.Fatalf("应证实写入未提交, 更新 %d 行, 错误 %v", n, err)
			}
			unchanged, _ := loadHistoryThreads(t, path, "sinuo1")
			if !reflect.DeepEqual(unchanged, before) {
				t.Fatalf("锁定时发生写入: %+v", unchanged)
			}
		})
	}
}

func TestDatabaseBackupIncludesOnlyCommittedWAL(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `PRAGMA journal_mode = WAL`)
	execHistorySQL(t, db, `PRAGMA wal_autocheckpoint = 0`)
	execHistorySQL(t, db, `INSERT INTO threads(id, model_provider) VALUES ('committed-to-wal', 'local')`)
	wal, err := os.Stat(path + "-wal")
	if err != nil || wal.Size() == 0 {
		t.Fatalf("测试库缺少未 checkpoint 的 WAL: %v", err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), `ROLLBACK`)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO threads(id, model_provider) VALUES ('uncommitted', 'sinuo1')`); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "state.sqlite.bak")
	if err := backupDatabase(t.Context(), path, backup); err != nil {
		t.Fatal(err)
	}
	threads, status := loadHistoryThreads(t, backup, "sinuo1")
	if len(threads) != 1 || threads[0].ID != "committed-to-wal" || status.Pending != 1 {
		t.Fatalf("备份未隔离 WAL 中已提交和未提交的事务: %+v %+v", threads, status)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(backup + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("独立备份生成了 SQLite 附属文件 %q: %v", suffix, err)
		}
	}
	if err := backupDatabase(t.Context(), path, backup); !errors.Is(err, os.ErrExist) {
		t.Fatalf("重复备份应拒绝替换现有备份: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	incomplete := filepath.Join(filepath.Dir(backup), "incomplete.sqlite")
	if err := backupDatabase(ctx, path, incomplete); !errors.Is(err, context.Canceled) {
		t.Fatalf("备份应报告取消: %v", err)
	}
	if _, err := os.Stat(incomplete); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("失败的备份不应发布: %v", err)
	}
}

func TestDatabaseBackfillWaitAndLock(t *testing.T) {
	path, db := newHistoryDatabase(t)
	for _, setup := range []string{
		`CREATE TABLE backfill_state (id INTEGER PRIMARY KEY, status TEXT NOT NULL)`,
		`INSERT INTO backfill_state VALUES (2, 'running')`,
		`INSERT INTO backfill_state VALUES (1, 'complete')`,
	} {
		if ready, err := backfillReady(t.Context(), path); !ready || err != nil {
			t.Fatalf("缺表或无 id=1 行时应就绪: %v %v", ready, err)
		}
		execHistorySQL(t, db, setup)
	}
	if ready, err := backfillReady(t.Context(), path); !ready || err != nil {
		t.Fatalf("回填完成时应就绪: %v %v", ready, err)
	}
	execHistorySQL(t, db, `UPDATE backfill_state SET status = 'running' WHERE id = 1`)
	if ready, err := backfillReady(t.Context(), path); ready || err != nil {
		t.Fatalf("正在回填时不应就绪: %v %v", ready, err)
	}
	busy, err := waitBackfillFor(t.Context(), []string{path}, 5*time.Millisecond, 30*time.Millisecond)
	if err != nil || !busy[path] {
		t.Fatalf("持续回填应超时并标为忙: %v %v", busy, err)
	}
	if n, err := changeRows(t.Context(), fixtureStore(t, path), nil, "sinuo1", nil); n != 0 || err == nil || !strings.Contains(err.Error(), "正在回填") {
		t.Fatalf("执行的写事务应拒绝正在回填的库: %v %v", n, err)
	}
	execHistorySQL(t, db, `PRAGMA journal_mode = WAL`)
	done := make(chan error, 1)
	go func() {
		busy, err := waitBackfillFor(t.Context(), []string{path}, 5*time.Millisecond, 2*time.Second)
		if err == nil && busy[path] {
			err = errors.New("回填转为完成后等待仍超时")
		}
		done <- err
	}()
	time.Sleep(25 * time.Millisecond)
	execHistorySQL(t, db, `UPDATE backfill_state SET status = 'complete' WHERE id = 1`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	execHistorySQL(t, db, `PRAGMA journal_mode = DELETE`)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), `BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), `ROLLBACK`)
	if _, err := backfillReady(t.Context(), path); !isSQLiteLocked(err) {
		t.Fatalf("独占锁应阻止读取回填: %v", err)
	}
	busy, err = waitBackfillFor(t.Context(), []string{path}, 5*time.Millisecond, 30*time.Millisecond)
	if err != nil || !busy[path] {
		t.Fatalf("持续读锁应超时并标为忙: %v %v", busy, err)
	}
}

func TestDatabaseWaitBackfillReturnsOtherReadErrors(t *testing.T) {
	path, db := newHistoryDatabase(t)
	execHistorySQL(t, db, `CREATE TABLE backfill_state (id INTEGER PRIMARY KEY)`)
	execHistorySQL(t, db, `INSERT INTO backfill_state VALUES (1)`)
	busy, err := waitBackfill(t.Context(), []string{path})
	if err == nil || busy[path] || !strings.Contains(err.Error(), "status") {
		t.Fatalf("不兼容的回填表应报告具体 SQLite 错误: %v %v", busy, err)
	}
}

func BenchmarkDatabaseBatch(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("%d", size), func(b *testing.B) {
			path, db := newHistoryDatabase(b)
			execHistorySQL(b, db, `PRAGMA journal_mode = WAL`)
			execHistorySQL(b, db, `WITH RECURSIVE ids(n) AS (
				VALUES(1) UNION ALL SELECT n + 1 FROM ids WHERE n < ?
			) INSERT INTO threads(id, model_provider, archived, rollout_path, title)
			SELECT printf('%06d', n), 'openai', n % 2, printf('/project/codex/sessions/rollout-%06d.jsonl', n),
			printf('合成线程 %d，用于测试 SQLite 同步', n) FROM ids`, size)
			backupDir := b.TempDir()
			var backupBytes int64
			for i := 0; b.Loop(); i++ {
				before, status := loadHistoryThreads(b, path, "sinuo1")
				if status.Pending != size {
					b.Fatalf("应有 %d 行待更新, 实际 %d", size, status.Pending)
				}
				backup := filepath.Join(backupDir, fmt.Sprintf("%d.sqlite", i))
				if err := backupDatabase(b.Context(), path, backup); err != nil {
					b.Fatal(err)
				}
				if n, err := changeRows(b.Context(), fixtureStore(b, path), before, "sinuo1", nil); n != size || err != nil {
					b.Fatalf("应更新 %d 行, 实际 %d, 错误 %v", size, n, err)
				}
				if _, status := loadHistoryThreads(b, path, "sinuo1"); status.Pending != 0 {
					b.Fatalf("回读仍有 %d 行待更新", status.Pending)
				}
				b.StopTimer()
				info, err := os.Stat(backup)
				if err != nil {
					b.Fatal(err)
				}
				backupBytes = info.Size()
				if err := undoRows(b.Context(), fixtureStore(b, path), before, "sinuo1", nil); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
			b.ReportMetric(float64(backupBytes), "backup-B")
		})
	}
}

func fixtureStore(t testing.TB, path string) Store {
	t.Helper()
	id, _, _, err := fileMetadata(path)
	if err != nil {
		t.Fatal(err)
	}
	return Store{Path: path, Identity: id}
}

func TestStatusUsesOnlyIndexColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state_5.sqlite")
	db, err := openHistoryDB(path, "rwc")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execHistorySQL(t, db, "CREATE TABLE threads(id TEXT PRIMARY KEY,model_provider TEXT NOT NULL,archived INTEGER NOT NULL)")
	execHistorySQL(t, db, "INSERT INTO threads VALUES('S','openai',1),('K','sinuo1',0)")
	ids, st, err := readStoreStatus(t.Context(), path, "sinuo1")
	if err != nil || len(ids) != 2 || st.Total != 2 || st.Pending != 1 || st.Active != 1 || st.Archived != 1 {
		t.Fatal(ids, st, err)
	}
}
