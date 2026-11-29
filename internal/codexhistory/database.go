package codexhistory

// 状态统计与 SQLite 更新规则参考 Wangnov/codex-threadripper v0.3.6。
// 来源 https://github.com/Wangnov/codex-threadripper/blob/v0.3.6/src/state_db.rs
// 许可见同目录 THIRD_PARTY_NOTICES.txt。

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type Thread struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Project     string `json:"project"`
	RolloutPath string `json:"rolloutPath"`
	Fingerprint string `json:"fingerprint"`
	Archived    bool   `json:"archived"`
}

type StoreStatus struct {
	Total              int            `json:"total"`
	Pending            int            `json:"pending"`
	Active             int            `json:"active"`
	Archived           int            `json:"archived"`
	Providers          map[string]int `json:"providers"`
	ActiveByProvider   map[string]int `json:"activeByProvider"`
	ArchivedByProvider map[string]int `json:"archivedByProvider"`
}

type threadQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func openHistoryDB(path, mode string) (*sql.DB, error) {
	dsn, err := historyDBURI(path, mode)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func historyDBURI(path, mode string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	absolute = filepath.ToSlash(absolute)
	if !strings.HasPrefix(absolute, "/") {
		absolute = "/" + absolute
	}
	dsn := url.URL{Scheme: "file", Path: absolute}
	dsn.RawQuery = url.Values{"mode": {mode}}.Encode()
	return dsn.String(), nil
}

func readThreads(ctx context.Context, path, target string) ([]Thread, StoreStatus, error) {
	db, err := openHistoryDB(path, "ro")
	if err != nil {
		return nil, StoreStatus{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, StoreStatus{}, fmt.Errorf("读取 Codex SQLite %s: %w", path, err)
	}
	defer tx.Rollback()
	threads, err := readThreadSnapshot(ctx, tx)
	if err != nil {
		return nil, StoreStatus{}, fmt.Errorf("读取 Codex SQLite %s: %w", path, err)
	}
	status, err := countThreads(ctx, tx, target)
	return threads, status, err
}

func readStoreStatus(ctx context.Context, path, target string) ([]string, StoreStatus, error) {
	db, err := openHistoryDB(path, "ro")
	if err != nil {
		return nil, StoreStatus{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, StoreStatus{}, err
	}
	defer tx.Rollback()
	status, err := countThreads(ctx, tx, target)
	if err != nil {
		return nil, StoreStatus{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id FROM main.threads")
	if err != nil {
		return nil, status, err
	}
	defer rows.Close()
	ids := make([]string, 0, status.Total)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, status, err
		}
		ids = append(ids, id)
	}
	return ids, status, rows.Err()
}

// readCandidateStoreStatus 对候选库做容错只读统计；结构不兼容或无法读取时静默跳过。
func readCandidateStoreStatus(ctx context.Context, path, target string) (StoreStatus, bool, bool) {
	db, err := openHistoryDB(path, "ro")
	if err != nil {
		return StoreStatus{}, true, false
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoreStatus{}, true, false
	}
	defer tx.Rollback()
	status, err := countThreads(ctx, tx, target)
	if err != nil {
		return StoreStatus{}, true, false
	}
	ready, err := readBackfillReady(ctx, tx)
	if err != nil {
		ready = true
	}
	return status, ready, true
}

func countThreads(ctx context.Context, conn threadQueryer, target string) (StoreStatus, error) {
	status := StoreStatus{
		Providers: map[string]int{}, ActiveByProvider: map[string]int{}, ArchivedByProvider: map[string]int{},
	}
	rows, err := conn.QueryContext(ctx, `SELECT model_provider, COUNT(*),
		 COUNT(*) FILTER (WHERE model_provider <> ?),
		 COUNT(*) FILTER (WHERE archived <> 0)
		 FROM main.threads GROUP BY model_provider`, target)
	if err != nil {
		return status, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var n, pending, archived int
		if err := rows.Scan(&name, &n, &pending, &archived); err != nil {
			return status, err
		}
		status.Providers[name] = n
		status.ActiveByProvider[name] = n - archived
		status.ArchivedByProvider[name] = archived
		status.Total += n
		status.Pending += pending
		status.Archived += archived
		status.Active += n - archived
	}
	return status, rows.Err()
}

func readThreadSnapshot(ctx context.Context, conn threadQueryer) ([]Thread, error) {
	columns, err := readThreadColumns(ctx, conn)
	if err != nil {
		return nil, err
	}
	positions := make(map[string]int, len(columns))
	projection := make([]string, len(columns))
	var fingerprintHeader []byte
	for i, col := range columns {
		positions[col] = i
		// 一元 + 保留 SQLite 存储值和类型，同时移除声明类型，避免驱动自动解析时间文本。
		projection[i] = `+"` + strings.ReplaceAll(col, `"`, `""`) + `"`
		if col != "model_provider" {
			fingerprintHeader = appendFingerprintString(fingerprintHeader, col)
		}
	}
	for _, col := range []string{"id", "model_provider", "cwd", "rollout_path", "archived"} {
		if _, ok := positions[col]; !ok {
			return nil, fmt.Errorf("Codex threads 缺少 %s 列", col)
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT `+strings.Join(projection, ", ")+` FROM main.threads ORDER BY id COLLATE BINARY`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	threads := make([]Thread, 0)
	fingerprintData := append(binary.AppendUvarint(nil, uint64(len(fingerprintHeader))), fingerprintHeader...)
	headerSize := len(fingerprintData)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		id, idOK := values[positions["id"]].(string)
		provider, providerOK := values[positions["model_provider"]].(string)
		project, projectOK := values[positions["cwd"]].(string)
		rolloutPath, rolloutOK := values[positions["rollout_path"]].(string)
		archived, archivedOK := values[positions["archived"]].(int64)
		if !idOK || id == "" || !providerOK || !projectOK || !rolloutOK || !archivedOK ||
			!utf8.ValidString(id) || !utf8.ValidString(provider) || !utf8.ValidString(project) || !utf8.ValidString(rolloutPath) {
			return nil, fmt.Errorf("Codex threads 行 %q 的索引字段类型或编码不兼容", id)
		}
		if len(threads) > 0 && threads[len(threads)-1].ID == id {
			return nil, fmt.Errorf("Codex threads 包含重复 ID %q", id)
		}
		fingerprintData = fingerprintData[:headerSize]
		for i, value := range values {
			if i == positions["model_provider"] {
				continue
			}
			fingerprintData, err = appendFingerprintValue(fingerprintData, value)
			if err != nil {
				return nil, fmt.Errorf("Codex 线程 %q 的列 %q: %w", id, columns[i], err)
			}
		}
		fingerprint := sha256.Sum256(fingerprintData)
		threads = append(threads, Thread{
			ID: id, Provider: provider, Project: project, RolloutPath: rolloutPath,
			Fingerprint: hex.EncodeToString(fingerprint[:]), Archived: archived != 0,
		})
	}
	return threads, rows.Err()
}

func readThreadColumns(ctx context.Context, conn threadQueryer) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_xinfo('threads', 'main')
		WHERE EXISTS (SELECT 1 FROM main.sqlite_schema WHERE type = 'table' AND name = 'threads') ORDER BY cid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, err
		}
		columns = append(columns, col)
	}
	return columns, rows.Err()
}

func appendFingerprintString(dst []byte, value string) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendFingerprintValue(dst []byte, value any) ([]byte, error) {
	switch v := value.(type) {
	case nil:
		return append(dst, 'n'), nil
	case string:
		return appendFingerprintString(append(dst, 't'), v), nil
	case []byte:
		dst = binary.AppendUvarint(append(dst, 'b'), uint64(len(v)))
		return append(dst, v...), nil
	case int64:
		return binary.LittleEndian.AppendUint64(append(dst, 'i'), uint64(v)), nil
	case float64:
		return binary.LittleEndian.AppendUint64(append(dst, 'f'), math.Float64bits(v)), nil
	default:
		return nil, fmt.Errorf("不支持的 SQLite 值类型 %T", value)
	}
}

// changeRows 在获得写锁后重新检查全库清单。返回 -1 表示提交结果无法确定。
func changeRows(ctx context.Context, store Store, before []Thread, target string, blocked map[string]bool) (int, error) {
	return writeHistoryDB(ctx, store, func(conn *sql.Conn) (int, error) {
		current, err := readThreadSnapshot(ctx, conn)
		if err != nil {
			return 0, err
		}
		if err := compareThreadSnapshots(before, current); err != nil {
			return 0, fmt.Errorf("执行前会话清单变化: %w", err)
		}
		return applyProviderChanges(ctx, conn, current, func(thread Thread) (string, bool) {
			return target, thread.Provider != target && !blocked[thread.ID]
		})
	})
}

func undoRows(ctx context.Context, store Store, before []Thread, target string, blocked map[string]bool) error {
	var conflicts []error
	_, err := writeHistoryDB(ctx, store, func(conn *sql.Conn) (int, error) {
		current, err := readThreadSnapshot(ctx, conn)
		if err != nil {
			return 0, err
		}
		pending := make(map[string]Thread, len(before))
		for _, original := range before {
			if original.Provider != target && !blocked[original.ID] {
				pending[original.ID] = original
			}
		}
		count, err := applyProviderChanges(ctx, conn, current, func(thread Thread) (string, bool) {
			original, hadChange := pending[thread.ID]
			if !hadChange {
				return "", false
			}
			delete(pending, thread.ID)
			if !sameThreadContents(thread, original) || (thread.Provider != target && thread.Provider != original.Provider) {
				conflicts = append(conflicts, fmt.Errorf("无法撤销线程 %q，会话或 provider 已变化", thread.ID))
				return "", false
			}
			return original.Provider, thread.Provider == target
		})
		if err != nil {
			return 0, err
		}
		for _, original := range before {
			if _, missing := pending[original.ID]; missing {
				conflicts = append(conflicts, fmt.Errorf("无法撤销线程 %q，会话已不存在", original.ID))
			}
		}
		return count, nil
	})
	return errors.Join(err, errors.Join(conflicts...))
}

func sameThreadContents(a, b Thread) bool {
	a.Provider = b.Provider
	return a == b
}

// applyProviderChanges 在单一写事务内更改指定行并回读整份快照。
func applyProviderChanges(ctx context.Context, conn *sql.Conn, expected []Thread, newProvider func(Thread) (string, bool)) (int, error) {
	stmt, err := conn.PrepareContext(ctx, `UPDATE main.threads SET model_provider = ? WHERE id COLLATE BINARY = ? AND model_provider COLLATE BINARY = ?`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	changed := 0
	for i, thread := range expected {
		provider, update := newProvider(thread)
		if !update {
			continue
		}
		result, err := stmt.ExecContext(ctx, provider, thread.ID, thread.Provider)
		if err != nil {
			return 0, fmt.Errorf("更新线程 %q: %w", thread.ID, err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("核对线程 %q 的更新行数: %w", thread.ID, err)
		}
		if n != 1 {
			return 0, fmt.Errorf("线程 %q 的条件更新影响了 %d 行", thread.ID, n)
		}
		expected[i].Provider = provider
		changed++
	}
	if changed == 0 {
		return 0, nil
	}
	verified, err := readThreadSnapshot(ctx, conn)
	if err != nil {
		return 0, fmt.Errorf("回读会话清单: %w", err)
	}
	if err := compareThreadSnapshots(expected, verified); err != nil {
		return 0, fmt.Errorf("回读会话清单不一致: %w", err)
	}
	// 专用连接之前没有写入，SQLite 的总变更数还能发现触发器对其他表的写入。
	var totalChanges int
	if err := conn.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&totalChanges); err != nil {
		return 0, err
	}
	if totalChanges != changed {
		return 0, fmt.Errorf("更新 %d 个 provider 实际改变了 %d 行", changed, totalChanges)
	}
	return changed, nil
}

func compareThreadSnapshots(expected, actual []Thread) error {
	for i := range min(len(expected), len(actual)) {
		if expected[i] != actual[i] {
			if expected[i].ID != actual[i].ID {
				return fmt.Errorf("线程 ID 从 %q 变为 %q", expected[i].ID, actual[i].ID)
			}
			return fmt.Errorf("线程 %q 已变化", expected[i].ID)
		}
	}
	if len(expected) != len(actual) {
		return fmt.Errorf("线程总数从 %d 变为 %d", len(expected), len(actual))
	}
	return nil
}

func writeHistoryDB(ctx context.Context, store Store, write func(*sql.Conn) (int, error)) (int, error) {
	path := store.Path
	id, _, identity, err := fileMetadata(path)
	if err != nil {
		return 0, err
	}
	if id != store.Identity {
		return 0, fmt.Errorf("数据库已被替换 %s", path)
	}
	db, err := openHistoryDB(path, "rw")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("打开 Codex SQLite %s: %w", path, err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return 0, fmt.Errorf("取得 Codex SQLite 写锁 %s: %w", path, err)
	}
	// 使用原连接显式回滚。database/sql 的 Tx.Commit 出错后无法再用同一 Tx 回滚。
	rollback := func() error {
		_, err := conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`)
		return err
	}
	finished := false
	defer func() {
		if !finished {
			_ = rollback()
		}
	}()
	if err := checkSQLiteFileIdentity(path, identity); err != nil {
		return 0, err
	}
	ready, err := readBackfillReady(ctx, conn)
	if err != nil {
		return 0, fmt.Errorf("在写事务中检查 Codex 回填状态 %s: %w", path, err)
	}
	if !ready {
		return 0, fmt.Errorf("Codex 正在回填 SQLite %s", path)
	}
	count, err := write(conn)
	if err != nil {
		return 0, err
	}
	if err := checkSQLiteFileIdentity(path, identity); err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		if rollbackErr := rollback(); rollbackErr != nil {
			return -1, fmt.Errorf("Codex SQLite %s 提交结果无法确定: %w", path, errors.Join(err, rollbackErr))
		}
		finished = true
		return 0, fmt.Errorf("提交 Codex SQLite %s: %w", path, err)
	}
	finished = true
	return count, nil
}

func checkSQLiteFileIdentity(path string, expected os.FileInfo) error {
	current, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) {
		return fmt.Errorf("Codex SQLite 文件已替换 %s", path)
	}
	return nil
}
