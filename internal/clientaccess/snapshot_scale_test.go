package clientaccess

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"sinuo/internal/codexhistory"
)

// 指向使用 SQLite backup 和 APFS 克隆准备的私有副本。默认测试只使用合成数据。
func TestSwitchScaleCopy(t *testing.T) {
	dir := os.Getenv("SINUO_SYNC_BENCH_COPY")
	if dir == "" {
		t.Skip("未提供性能样本副本")
	}
	home := filepath.Join(dir, "home")
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home || filepath.Dir(dir) != "/private/tmp" || !(strings.HasPrefix(filepath.Base(dir), "sinuo-sync-bench-") || strings.HasPrefix(filepath.Base(dir), "sinuo-sync-round3-")) {
		t.Fatal("需要独立的本机临时副本")
	}
	t.Setenv("CODEX_SQLITE_HOME", home)
	t.Setenv("CODEX_HOME", home)
	root, err := os.MkdirTemp(dir, "app-")
	if err != nil {
		t.Fatal(err)
	}
	history := codexhistory.NewWithProcessChecks(home, filepath.Join(root, "history"), nil, nil)
	ep := &historyIntegrationEndpoint{current: Listener{Settings: Settings{Enabled: true, Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"}, State: "running", Initialized: true, Revision: 1}, check: func(Settings) {}}
	m := NewManager(t.Context(), filepath.Join(root, "access"), ep, history, nil)
	defer m.Close()
	cfg := filepath.Join(home, "config.toml")
	op := "attach-main"
	call := func(action, token string) Result {
		start := time.Now()
		r, err := m.Do(t.Context(), Input{Action: action, Token: token, Operation: op})
		if err != nil || len(r.Issues) > 0 || r.Running != "" || r.State == "failed" || r.State == "interrupted" {
			t.Fatalf("%s %v %v %s %s", action, err, r.Issues, r.Running, r.Message)
		}
		if r.History != nil {
			t.Logf("%s %s %s state=%s case=%s threads=%d logs=%+v timings=%v", op, action, time.Since(start), r.State, r.History.RestoreCase, r.History.Unique, r.History.Logs, r.History.Timings)
		}
		if action != "preview" && time.Since(start) > 3*time.Minute {
			t.Fatalf("%s 超过三分钟", action)
		}
		return r
	}
	p := call("preview", "")
	if p.State != "preview" || p.History.ExcludedIDs != 0 {
		t.Fatal(p.State)
	}
	for _, store := range p.History.Discovery.Stores {
		resolved, err := filepath.EvalSymlinks(store.Path)
		if err != nil || !strings.HasPrefix(resolved, home+string(os.PathSeparator)) {
			t.Fatal("副本数据库指向范围外")
		}
	}
	for _, name := range p.History.Discovery.ConfigPaths {
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil || !strings.HasPrefix(resolved, home+string(os.PathSeparator)) {
			t.Fatal("副本配置指向范围外")
		}
	}
	r := call("execute", p.Token)
	if r.State != "complete" {
		t.Fatal(r.State)
	}
	profile, err := history.ResolveLinkedConfig("")
	if err != nil || profile.Target != "sinuoo" {
		t.Fatal("配置生效值", err)
	}
	if ep.current.Enabled {
		t.Fatal("主端口接入后订阅仍在监听")
	}
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	op = "attach-subscription"
	p = call("preview", "")
	if p.History.ExcludedIDs != 0 {
		t.Fatal("切回存在阻止项", p.History.ExcludedIDs)
	}
	r = call("execute", p.Token)
	if r.State != "complete" || r.CurrentProvider != "openai" || !ep.current.Enabled {
		t.Fatal("切回订阅未生效")
	}
	restored := call("restoreCompleted", r.BatchID)
	if restored.State != "rolledBack" || restored.History.RestoreCase != "A" {
		t.Fatal(restored.State)
	}
	after, err := os.ReadFile(cfg)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("配置字节不一致", err)
	}
	verifyScaleRestore(t, r.History.BackupDir, home)
	// 情况 B 单独计时，先撤回还原，再向一份明文日志追加合成会话事件。
	call("undoRestore", r.BatchID)
	var sample string
	err = filepath.WalkDir(home, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if sample == "" && e.Type().IsRegular() && strings.HasSuffix(path, ".jsonl") {
			sample = path
		}
		return nil
	})
	if err != nil || sample == "" {
		t.Fatal("缺少明文日志", err)
	}
	marker := "\n{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\"}}\n"
	file, err := os.OpenFile(sample, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString(marker); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	merged := call("restoreCompleted", r.BatchID)
	if merged.State != "rolledBack" || merged.History.RestoreCase != "B" {
		t.Fatal(merged.State)
	}
	file, err = os.Open(sample)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	tail := make([]byte, len(marker))
	if _, err = file.ReadAt(tail, st.Size()-int64(len(tail))); err != nil || string(tail) != marker {
		t.Fatal("情况 B 丢失追加事件", err)
	}
	verifyScaleRestoreWidths(t, r.History.BackupDir, home, merged.History.Files)
}

func verifyScaleRestoreWidths(t *testing.T, backup, home string, want int) {
	t.Helper()
	list, err := os.Open(filepath.Join(backup, "changes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer list.Close()
	dec := json.NewDecoder(bufio.NewReader(list))
	count, wider := 0, 0
	for {
		var c struct {
			Path          string
			Before, After []byte
		}
		if err := dec.Decode(&c); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(c.Path, home+string(os.PathSeparator)) {
			t.Fatal("日志不在副本内")
		}
		f, err := os.Open(c.Path)
		if err != nil {
			t.Fatal(err)
		}
		var reader io.Reader = f
		var z *zstd.Decoder
		if strings.HasSuffix(c.Path, ".zst") {
			z, err = zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
			if err != nil {
				f.Close()
				t.Fatal(err)
			}
			reader = z
		}
		head, err := bufio.NewReader(reader).ReadBytes('\n')
		if z != nil {
			z.Close()
		}
		f.Close()
		if err != nil || len(head) != len(c.After) || !bytes.Equal(bytes.TrimSpace(head), bytes.TrimSpace(c.Before)) {
			t.Fatal("情况 B 未恢复原元数据或未保持切换后宽度", count, err)
		}
		count++
		if len(head) > len(c.Before) {
			wider++
		}
	}
	if count != want {
		t.Fatal("还原报告的文件数与实测不符", count, want)
	}
	t.Logf("情况 B 核对通过：%d 个首行均还原原元数据，%d 个保留增长后的宽度，追加事件完整", count, wider)
}

// 独立验收在计时之外进行。逐字节比较克隆与当前日志，并双向比较 SQLite 业务表。
func verifyScaleRestore(t *testing.T, backup, home string) {
	t.Helper()
	files, err := os.Open(filepath.Join(backup, "changes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	dec := json.NewDecoder(bufio.NewReader(files))
	buffers := [2][]byte{make([]byte, 128<<10), make([]byte, 128<<10)}
	count := 0
	for {
		var entry struct {
			Index int
			Path  string
		}
		err := dec.Decode(&entry)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(entry.Path, home+string(os.PathSeparator)) {
			t.Fatal("清单指向副本外")
		}
		a, err := os.Open(entry.Path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.Open(filepath.Join(backup, fmt.Sprintf("rollout-%06d", entry.Index)))
		if err != nil {
			a.Close()
			t.Fatal(err)
		}
		for {
			n, e := io.ReadFull(a, buffers[0])
			m, f := io.ReadFull(b, buffers[1])
			if n != m || e != f || !bytes.Equal(buffers[0][:n], buffers[1][:m]) {
				t.Fatalf("日志 %d 字节不同", entry.Index)
			}
			if e == io.EOF || e == io.ErrUnexpectedEOF {
				break
			}
			if e != nil {
				t.Fatal(e)
			}
		}
		a.Close()
		b.Close()
		count++
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, "state_5.sqlite")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("ATTACH DATABASE ? AS prior", "file:"+filepath.Join(backup, "db-000000.bak")+"?mode=ro"); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for _, name := range names {
		quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		left, right := "main."+quoted, "prior."+quoted
		var different bool
		query := "SELECT (SELECT count(*) FROM " + left + ") != (SELECT count(*) FROM " + right + ") OR EXISTS(SELECT * FROM " + left + " EXCEPT SELECT * FROM " + right + ") OR EXISTS(SELECT * FROM " + right + " EXCEPT SELECT * FROM " + left + ")"
		if err := db.QueryRow(query).Scan(&different); err != nil || different {
			t.Fatal("还原后表内容不一致", name, err)
		}
	}
	t.Logf("情况 A 核对通过：%d 个日志字节一致、%d 张业务表行一致、配置原文一致", count, len(names))
}
