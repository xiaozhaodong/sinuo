package codexhistory

// 回填探测与等待规则参考 Wangnov/codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/state_db.rs
// 及 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/sync.rs
// 许可见同目录 THIRD_PARTY_NOTICES.txt。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

type backfillQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func backfillReady(ctx context.Context, path string) (bool, error) {
	db, err := openHistoryDB(path, "ro")
	if err != nil {
		return false, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	return readBackfillReady(ctx, tx)
}

func readBackfillReady(ctx context.Context, conn backfillQueryer) (bool, error) {
	var exists bool
	err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = 'backfill_state')`).Scan(&exists)
	if err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	var status string
	if err := conn.QueryRowContext(ctx, `SELECT status FROM main.backfill_state WHERE id = 1`).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		return false, err
	}
	return status == "complete", nil
}

func waitBackfill(ctx context.Context, paths []string) (map[string]bool, error) {
	return waitBackfillFor(ctx, paths, 500*time.Millisecond, 10*time.Second)
}

func waitBackfillFor(ctx context.Context, paths []string, interval, timeout time.Duration) (map[string]bool, error) {
	busy := make(map[string]bool)
	var diagnostics []error
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return busy, errors.Join(append(diagnostics, err)...)
		}
		probeCtx, cancel := context.WithTimeout(ctx, timeout)
		err := awaitBackfill(probeCtx, path, interval)
		cancel()
		if err := ctx.Err(); err != nil {
			return busy, errors.Join(append(diagnostics, err)...)
		}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			busy[path] = true
		case err != nil:
			diagnostics = append(diagnostics, fmt.Errorf("读取 Codex SQLite 回填状态 %s: %w", path, err))
		}
	}
	return busy, errors.Join(diagnostics...)
}

func awaitBackfill(ctx context.Context, path string, interval time.Duration) error {
	for {
		ready, err := backfillReady(ctx, path)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if ready || (err != nil && !isSQLiteLocked(err)) {
			return err
		}
		if err := waitSQLiteRetry(ctx, interval); err != nil {
			return err
		}
	}
}

func isSQLiteLocked(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == sqlitelib.SQLITE_BUSY || code == sqlitelib.SQLITE_LOCKED
}

func waitSQLiteRetry(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
