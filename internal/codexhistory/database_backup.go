package codexhistory

// SQLite 联机备份流程参考 Wangnov/codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/state_db.rs
// 许可见同目录 THIRD_PARTY_NOTICES.txt。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"modernc.org/sqlite"
)

func backupDatabase(ctx context.Context, path, backupPath string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir := filepath.Dir(backupPath)
	temp, err := os.CreateTemp(dir, ".codex-history-db-*")
	if err != nil {
		return fmt.Errorf("创建 Codex SQLite 备份临时文件: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Close(); err != nil {
		return err
	}
	if err := copySQLiteSnapshot(ctx, path, tempPath); err != nil {
		return fmt.Errorf("备份 Codex SQLite %s: %w", path, err)
	}
	if err := verifySQLiteBackup(ctx, tempPath); err != nil {
		return fmt.Errorf("校验 Codex SQLite 备份 %s: %w", backupPath, err)
	}
	file, err := os.OpenFile(tempPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return fmt.Errorf("同步 Codex SQLite 备份文件: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// 链接已验证的同目录文件，确保崩溃或同名文件均不会覆盖现有备份。
	if err := os.Link(tempPath, backupPath); err != nil {
		return fmt.Errorf("发布 Codex SQLite 备份 %s: %w", backupPath, err)
	}
	return syncHistoryBackupDirectory(dir)
}

func copySQLiteSnapshot(ctx context.Context, path, destination string) error {
	db, err := openHistoryDB(path, "ro")
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`)
	// 先实际读主库，固定包含已提交 WAL 的读快照。
	var schemaVersion int
	if err := conn.QueryRowContext(ctx, `PRAGMA main.schema_version`).Scan(&schemaVersion); err != nil {
		return err
	}
	destinationURI, err := historyDBURI(destination, "rw")
	if err != nil {
		return err
	}
	return conn.Raw(func(driverConn any) (retErr error) {
		provider, ok := driverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return fmt.Errorf("SQLite 驱动 %T 不支持联机备份", driverConn)
		}
		backup, err := provider.NewBackup(destinationURI)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, backup.Finish()) }()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := backup.Step(100)
			if isSQLiteLocked(err) {
				if err := waitSQLiteRetry(ctx, 50*time.Millisecond); err != nil {
					return err
				}
				continue
			}
			if err != nil || !more {
				return err
			}
		}
	})
}

func verifySQLiteBackup(ctx context.Context, path string) error {
	db, err := openHistoryDB(path, "rw")
	if err != nil {
		return err
	}
	defer db.Close()
	var journalMode string
	if err := db.QueryRowContext(ctx, `PRAGMA main.journal_mode = DELETE`).Scan(&journalMode); err != nil {
		return err
	}
	if journalMode != "delete" {
		return fmt.Errorf("备份还依赖 SQLite 日志模式 %q", journalMode)
	}
	var check string
	if err := db.QueryRowContext(ctx, `PRAGMA main.integrity_check(1)`).Scan(&check); err != nil {
		return err
	}
	if check != "ok" {
		return fmt.Errorf("SQLite integrity_check 返回 %q", check)
	}
	rows, err := db.QueryContext(ctx, `SELECT id, model_provider, cwd, rollout_path, archived FROM main.threads LIMIT 0`)
	if err != nil {
		return err
	}
	return rows.Close()
}

func syncHistoryBackupDirectory(path string) error {
	// Windows 的普通文件句柄不能刷目录。备份文件已单独同步。
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
