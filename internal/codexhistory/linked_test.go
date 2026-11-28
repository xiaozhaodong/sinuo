package codexhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLinkedHistoryRoundTrip(t *testing.T) {
	f := historySetup(t)
	ctx := t.Context()
	config := filepath.Join(f.home, "cycle.config.toml")
	writeConfig := func(provider string) {
		t.Helper()
		if err := os.WriteFile(config, []byte("model_provider = '"+provider+"'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("openai")
	s := f.log(t, "S", "openai", true)
	execHistorySQL(t, f.db, "INSERT INTO threads (id,model_provider,rollout_path,archived) VALUES ('S','openai',?,1)", s)
	switchTo := func(before, target string, want int) {
		t.Helper()
		current, err := f.ResolveLinkedConfig("cycle")
		if err != nil || current.Target != before {
			t.Fatalf("生效配置: %+v，错误: %v", current, err)
		}
		preview, err := f.PreviewLinked(ctx, "cycle", target, nil)
		if err != nil || preview.Report.Discovery.Target != target || preview.Scope.Target != before ||
			len(preview.Report.Stores) != 1 || preview.Report.Stores[0].Pending != want {
			t.Fatalf("联动预览: %+v，错误: %v", preview, err)
		}
		id := uuid.NewString()
		r, err := f.ExecuteLinked(ctx, id, preview)
		if err != nil || r.State != "complete" || r.BatchID != id ||
			r.Stores[0].Updated != want || r.Logs.Update != want || r.Stores[0].ArchivedByProvider[target] != 1 {
			t.Fatalf("联动执行: %+v，错误: %v", r, err)
		}
		current, err = f.ResolveLinkedConfig("cycle")
		if err != nil || current.Target != before {
			t.Fatalf("历史同步改写了配置: %+v，错误: %v", current, err)
		}
		writeConfig(target)
		if err := f.FinalizeLinked(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	switchTo("openai", "sinuoo", 1)
	k := f.log(t, "K", "sinuoo", false)
	execHistorySQL(t, f.db, "INSERT INTO threads (id,model_provider,rollout_path,archived) VALUES ('K','sinuoo',?,0)", k)
	switchTo("sinuoo", "openai", 2)
	threads, _ := loadHistoryThreads(t, f.path, "openai")
	if len(threads) != 2 || threads[0].ID != "K" || threads[0].Provider != "openai" || threads[0].Archived ||
		threads[1].ID != "S" || threads[1].Provider != "openai" || !threads[1].Archived {
		t.Fatalf("S、K 未按原 ID 和归档状态完成往返: %+v", threads)
	}
	for _, path := range []string{s, k} {
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(raw, []byte(`"model_provider":"openai"`)) ||
			!bytes.HasSuffix(raw, []byte("{\"message\":\"保持原始字节\"}\n")) {
			t.Fatalf("日志正文或 provider 不符 %s，错误: %v", path, err)
		}
	}
}

func TestLinkedBatchOwnershipRecoveryAndPagination(t *testing.T) {
	for _, tc := range []struct {
		state   string
		updated bool
		blocked bool
	}{
		{"complete", true, false},
		{"blocked", true, true},
		{"blocked", false, true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			f := historySetup(t)
			ctx := t.Context()
			var movablePath string
			if tc.updated {
				movablePath = f.log(t, "movable", "openai", true)
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('movable','openai',?)", movablePath)
			}
			if tc.blocked {
				blocked := f.log(t, "other-id", "x", true)
				execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path,archived) VALUES('blocked','openai',?,1)", blocked)
			}
			p, err := f.PreviewLinked(ctx, "", "sinuoo", nil)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(p)
			if err != nil || bytes.Contains(raw, []byte(`"report"`)) {
				t.Fatalf("预览持久化包含报告: %v", err)
			}
			id := uuid.NewString()
			r, err := f.ExecuteLinked(ctx, id, p)
			if tc.blocked {
				if err != nil || r.State != "blocked" || r.BatchID != "" || p.Report.ExcludedIDs != 1 {
					t.Fatal(r.State, r.BatchID, p.Report.ExcludedIDs, err)
				}
				assertHistoryCount(t, f.db, "openai", len(p.Report.Excluded)+btoi(tc.updated))
				return
			}
			if err != nil || r.State != tc.state || r.BatchID != id {
				t.Fatalf("联动批次: %+v，错误: %v", r, err)
			}
			restarted := newManager(f.home, f.root)
			restarted.find, restarted.idle = f.find, f.idle
			if err := json.Unmarshal(raw, &p); err != nil {
				t.Fatal(err)
			}
			restarted.checkpoint = func(point string) error {
				return errors.New("重复执行实际写入阶段 " + point)
			}
			r, err = restarted.ExecuteLinked(ctx, id, p)
			if err != nil || r.State != tc.state || r.BatchID != id {
				t.Fatalf("重启后批次重试: %+v，错误: %v", r, err)
			}
			if _, err := restarted.InspectRecovery(ctx, id); err == nil {
				t.Fatal("手动入口可以核对联动批次")
			}
			if _, err := restarted.Recover(ctx, id); err == nil {
				t.Fatal("手动入口可以撤回联动批次")
			}
			if _, err := restarted.Finish(ctx, id); err == nil {
				t.Fatal("手动入口可以确认联动批次")
			}
			if _, err := restarted.Resume(ctx, id); err == nil {
				t.Fatal("手动入口可以续做联动批次")
			}
			if pending, err := restarted.Pending(); err != nil || len(pending) != 0 {
				t.Fatalf("手动入口列出联动批次: %+v，错误: %v", pending, err)
			}
			manual := prepareHistory(t, restarted, true)
			if _, err := restarted.Execute(ctx, manual.Token); err == nil || !strings.Contains(err.Error(), "客户端接入") {
				t.Fatalf("未确认的联动批次未保护: %v", err)
			}
			b, err := restarted.openOwnedBatch(id, true)
			if err != nil {
				t.Fatal(err)
			}
			b.step.FinishedAt = time.Now().Add(-2 * journalRetention)
			if err := b.save(); err != nil {
				t.Fatal(err)
			}
			if err := restarted.prune(); err != nil {
				t.Fatal(err)
			}
			r, err = restarted.InspectLinked(ctx, id)
			if err != nil || r.State != tc.state {
				t.Fatalf("外层确认前联动批次未保留: %+v，错误: %v", r, err)
			}
			r, err = restarted.RollbackLinked(ctx, id)
			if err != nil || r.State != "rolledBack" {
				t.Fatalf("联动撤回: %+v，错误: %v", r, err)
			}
			_, status := loadHistoryThreads(t, f.path, "openai")
			if status.Pending != 0 {
				t.Fatalf("撤回后库状态: %+v", status)
			}
			if tc.updated {
				raw, err := os.ReadFile(movablePath)
				if err != nil || !bytes.Contains(raw, []byte(`"model_provider":"openai"`)) {
					t.Fatalf("撤回后未恢复日志: %v", err)
				}
			}
			if err := restarted.FinalizeLinked(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err := restarted.ensureNoUnfinished(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLinkedPreviewRecheckAndInterruptedBatch(t *testing.T) {
	f := historySetup(t)
	ctx := t.Context()
	profile := filepath.Join(f.home, "extra.config.toml")
	if err := os.WriteFile(profile, []byte("model_provider = 'local'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := f.PreviewLinked(ctx, "extra", "openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte("model_provider = 'local'\nmodel = 'unrelated'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, err := f.RecheckLinked(ctx, p)
	if err != nil || fresh.Fingerprint != p.Fingerprint || fresh.Report.State != "preview" {
		t.Fatalf("无关编辑影响预览: %+v，错误: %v", fresh, err)
	}
	log := f.log(t, "new", "local", false)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES('new','local',?)", log)
	if _, err := f.RecheckLinked(ctx, p); !errors.Is(err, ErrLinkedPreviewChanged) {
		t.Fatalf("遗漏等待中的新线程: %v", err)
	}
	p, err = f.PreviewLinked(ctx, "extra", "openai", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.checkpoint = func(point string) error {
		if point == "before-complete" {
			return errors.New("模拟完成标志尚未持久化")
		}
		return nil
	}
	id := uuid.NewString()
	r, err := f.ExecuteLinked(ctx, id, p)
	if err != nil || r.State != "interrupted" || r.BatchID != id {
		t.Fatalf("完成标志中断: %+v，错误: %v", r, err)
	}
	restarted := newManager(f.home, f.root)
	restarted.find, restarted.idle = f.find, f.idle
	if r, err = restarted.InspectLinked(ctx, id); err != nil || r.State != "applied" {
		t.Fatalf("重启后找不到同一批次: %+v，错误: %v", r, err)
	}
	appended := []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\"}}\n")
	if err := os.WriteFile(log, append(readTestRollout(t, log), appended...), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err = restarted.RollbackLinked(ctx, id); err != nil || r.State != "rolledBack" {
		t.Fatalf("重启后撤回: %+v，错误: %v", r, err)
	}
	if !bytes.HasSuffix(readTestRollout(t, log), appended) {
		t.Fatal("完成标志丢失后撤回覆盖了后续消息")
	}
}

func TestLinkedRollbackPreservesChangedThread(t *testing.T) {
	f := historySetup(t)
	ctx := t.Context()
	changed := f.log(t, "changed", "openai", true)
	unchanged := f.log(t, "unchanged", "openai", true)
	execHistorySQL(t, f.db, "INSERT INTO threads(id,model_provider,rollout_path) VALUES ('changed','openai',?), ('unchanged','openai',?)", changed, unchanged)
	p, err := f.PreviewLinked(ctx, "", "sinuoo", nil)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	r, err := f.ExecuteLinked(ctx, id, p)
	if err != nil || r.State != "complete" {
		t.Fatalf("同步结果: %+v，错误: %v", r, err)
	}
	execHistorySQL(t, f.db, "UPDATE threads SET cwd='/new-project' WHERE id='changed'")
	r, err = f.RollbackLinked(ctx, id)
	if err != nil || r.State != "rolledBack" || r.RestoreCase != "B" {
		t.Fatalf("撤回未报告冲突: %+v，错误: %v", r, err)
	}
	rows, _ := loadHistoryThreads(t, f.path, "openai")
	if rows[0].Provider != "openai" || rows[0].Project != "/new-project" || rows[1].Provider != "openai" {
		t.Fatalf("条件撤回结果: %+v", rows)
	}
	for path, provider := range map[string]string{changed: "openai", unchanged: "openai"} {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(data, []byte(`"model_provider":"`+provider+`"`)) {
			t.Fatalf("条件撤回错误修改日志 %s: %v", path, err)
		}
	}
}

func TestLinkedRetainsObservedStoreAfterExit(t *testing.T) {
	f := historySetup(t)
	ctx := t.Context()
	other := filepath.Join(f.home, "extra", stateDBName)
	createFixtureDB(t, other)
	other, err := canonicalPath(other)
	if err != nil {
		t.Fatal(err)
	}
	active, both := true, false
	f.find = func(ctx context.Context, home, profile string) (Discovery, error) {
		return discoverWithProcesses(ctx, home, profile, func(context.Context, string, []Store) ([]processStore, error) {
			if !active {
				return nil, nil
			}
			use := StoreUse{Client: "Codex CLI", Target: "sinuo", Profile: "sync", ProviderSource: filepath.Join(home, "sync.config.toml")}
			found := []processStore{{path: other, evidence: use}}
			if both {
				found = append(found, processStore{path: f.path, evidence: use})
			}
			return found, nil
		})
	}
	p, err := f.PreviewLinked(ctx, "", "openai", nil)
	if err != nil || len(p.Scope.Stores) != 2 || len(p.Report.Stores) != 1 || !samePath(p.Report.Stores[0].Path, other) {
		t.Fatalf("未选中客户端实际打开的库: %+v，错误: %v", p, err)
	}
	active = false
	disk, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	p = LinkedPreview{}
	if err := json.Unmarshal(disk, &p); err != nil {
		t.Fatal(err)
	}
	restarted := newManager(f.home, f.root)
	restarted.find, restarted.idle = f.find, f.idle
	fresh, err := restarted.RecheckLinked(ctx, p)
	if err != nil || fresh.Fingerprint != p.Fingerprint || !samePath(fresh.Report.Stores[0].Path, other) {
		t.Fatalf("退出后未保留在用库证据: %+v，错误: %v", fresh, err)
	}
	repeated, err := restarted.PreviewLinked(ctx, "", "openai", p.StoreIDs)
	if err != nil || repeated.Fingerprint != p.Fingerprint {
		t.Fatalf("重新预览丢失已核对的库: %+v，错误: %v", repeated, err)
	}
	active, both = true, true
	requiresSelection, err := restarted.PreviewLinked(ctx, "", "openai", nil)
	if err != nil || requiresSelection.Report.State != "needsSelection" {
		t.Fatalf("多个在用库未要求确认范围: %+v，错误: %v", requiresSelection, err)
	}
}

func TestPrivateClientRecords(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	const name = "operation.json"
	if err := ReadPrivateRecord(dir, name, new(map[string]string)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("读取缺失记录: %v", err)
	}
	initial := map[string]string{"state": "pending"}
	if err := WritePrivateRecord(dir, name, initial); err != nil {
		t.Fatal(err)
	}
	updated := map[string]string{"state": "completed"}
	if err := WritePrivateRecord(dir, name, updated); err != nil {
		t.Fatal(err)
	}
	var saved map[string]string
	if err := ReadPrivateRecord(dir, name, &saved); err != nil || saved["state"] != updated["state"] {
		t.Fatalf("读取更新后的记录: %+v，错误: %v", saved, err)
	}
	if err := WritePrivateRecord(dir, "../unexpected.json", updated); err == nil {
		t.Fatal("私有记录名允许越界")
	}
	if id, err := FileIdentity(filepath.Join(dir, name)); err != nil || id == "" {
		t.Fatalf("文件身份: %q，错误: %v", id, err)
	}
	if _, err := FileIdentity(dir); err == nil {
		t.Fatal("将目录识别为配置文件")
	}
}

func TestLinkedGuardAndConfigOnly(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("CODEX_SQLITE_HOME", "")
	m := newManager(home, filepath.Join(t.TempDir(), "history"))
	m.find = func(ctx context.Context, home, profile string) (Discovery, error) {
		return discoverWithProcesses(ctx, home, profile, func(context.Context, string, []Store) ([]processStore, error) {
			return nil, nil
		})
	}
	daemon := codexProcess{executable: filepath.Join(home, "bin", "codex")}
	daemon.launch = readProcessLaunch([]string{daemon.executable, "app-server", "daemon"}, nil)
	running := true
	m.idle = func(ctx context.Context, stores []Store) error {
		return checkIdleWithProcesses(ctx, stores,
			func(context.Context, []string) ([]openedFile, error) {
				t.Fatal("没有数据库时不应探测打开文件")
				return nil, nil
			},
			func(context.Context) (map[int]codexProcess, error) {
				if running {
					return map[int]codexProcess{os.Getpid() + 100: daemon}, nil
				}
				return nil, nil
			})
	}
	p, err := m.PreviewLinked(ctx, "", "sinuoo", nil)
	if err != nil || p.Report.State != "preview" || len(p.StoreIDs) != 0 {
		t.Fatalf("零库预览: %+v，错误: %v", p, err)
	}
	id := uuid.NewString()
	if _, err := m.ExecuteLinked(ctx, id, p); err != nil {
		t.Fatalf("配置-only 不应被未持有文件的后台进程阻止: %v", err)
	}
	running = false
	r, err := m.ExecuteLinked(ctx, id, p)
	if err != nil || r.State != "complete" || r.BatchID != "" {
		t.Fatalf("零库执行: %+v，错误: %v", r, err)
	}
	if _, err := os.Stat(m.root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("零库同步创建了历史目录: %v", err)
	}
	if _, err := m.InspectLinked(ctx, id); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("未产生批次的对账返回: %v", err)
	}
}

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}
