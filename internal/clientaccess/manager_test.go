package clientaccess

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/internal/codexhistory"
)

type accessFixture struct {
	mu                      sync.Mutex
	home, file, private     string
	l                       Listener
	running                 bool
	generation              int
	events                  []string
	previews                int
	historyTarget, original string
	batches                 map[string]string
	changeErr, executeErr   error
	mainPort                int
	mainBearer              string
}

func newAccessFixture(t *testing.T, enabled bool, provider string) *accessFixture {
	t.Helper()
	home := t.TempDir()
	f := &accessFixture{
		home: home, file: filepath.Join(home, "config.toml"), private: filepath.Join(t.TempDir(), "records"),
		l: Listener{Settings: Settings{
			Enabled: enabled, Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto",
		}, Initialized: true, Revision: 7, State: "stopped"},
		generation: 1, historyTarget: provider, original: provider, batches: make(map[string]string),
		mainPort: 8088, mainBearer: fixtureMainBearer,
	}
	if enabled {
		f.l.State = "running"
		f.l.ListenAddr = "127.0.0.1:28088"
	}
	configFixture(t, f.file, "model_provider='"+provider+"' # 合成选择\nopenai_base_url='"+fixtureSubscriptionURL+"'\n")
	return f
}

func (f *accessFixture) manager(t *testing.T, notify func()) *Manager {
	t.Helper()
	m := NewManager(t.Context(), f.private, f, f, notify)
	t.Cleanup(m.Close)
	return m
}

func (f *accessFixture) currentProvider() string {
	raw, err := os.ReadFile(f.file)
	if err != nil {
		return "<读取失败>"
	}
	d, err := parseConfigDoc(raw)
	if err != nil {
		return "<解析失败>"
	}
	v, err := d.stringField(mainSelection)
	if err != nil {
		return "<选择无效>"
	}
	if v.stringValue() == "" {
		return "openai"
	}
	return v.stringValue()
}

func (f *accessFixture) event(name string) {
	f.events = append(f.events, name+":"+f.currentProvider())
}

func (f *accessFixture) observations() ([]string, string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events), f.historyTarget, f.previews
}

func (f *accessFixture) setProcess(running bool, generation int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = running
	f.generation = generation
}

func (f *accessFixture) Snapshot(context.Context) (Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.l, nil
}

func (f *accessFixture) Change(_ context.Context, desired Settings, revision int64, _ string) (Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.l.Revision != revision {
		return f.l, errors.New("入口版本发生合成冲突")
	}
	if desired.Enabled {
		f.event("start")
		f.l.State, f.l.ListenAddr = "running", "127.0.0.1:28088"
	} else {
		f.event("stop")
		f.l.State, f.l.ListenAddr = "stopped", ""
	}
	f.l.Settings, f.l.Initialized, f.l.Revision = desired, true, revision+1
	if f.changeErr != nil {
		f.l.State = "fault"
		return f.l, f.changeErr
	}
	return f.l, nil
}

func (f *accessFixture) Restore(_ context.Context, prior Listener, revision int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.l.Revision != revision {
		return errors.New("入口版本发生合成冲突")
	}
	f.event("restore-listener")
	f.l = prior
	f.l.Revision = revision + 1
	return nil
}

func (f *accessFixture) Options(_ context.Context, _ Settings, _, _, _ string) (ConfigOptions, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return ConfigOptions{
		MainPort: f.mainPort, RequireMainAuth: true, MainBearerToken: f.mainBearer,
		VerifySubscriptionURL: func(raw string) bool { return raw == fixtureSubscriptionURL },
	}, nil
}

func (f *accessFixture) MainReady(context.Context) error { return nil }

func (f *accessFixture) ResolveLinkedConfig(profile string) (codexhistory.Discovery, error) {
	path := filepath.Join(f.home, "state_5.sqlite")
	return codexhistory.Discovery{
		Home: f.home, Target: f.currentProvider(), Profile: profile, SQLitePath: path, ConfigPaths: []string{f.file},
		Stores: []codexhistory.Store{{Home: f.home, Path: path, Identity: "synthetic-store", Candidate: true}},
	}, nil
}

func (f *accessFixture) Status(_ context.Context, profile string) (codexhistory.Report, error) {
	scope, err := f.ResolveLinkedConfig(profile)
	return codexhistory.Report{State: "status", Discovery: scope}, err
}

func (f *accessFixture) Guard(_ context.Context, _ []codexhistory.Store) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running {
		return errors.New("合成 Codex 仍在运行")
	}
	return nil
}

func (f *accessFixture) PreviewLinked(_ context.Context, profile, target string, _ []string) (codexhistory.LinkedPreview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previews++
	scope, err := f.ResolveLinkedConfig(profile)
	return codexhistory.LinkedPreview{
		Profile: profile, Target: target, StoreIDs: []string{"synthetic-store"}, Scope: scope,
		Fingerprint: fmt.Sprintf("synthetic-%s-%d", target, f.generation),
		Report:      codexhistory.Report{State: "preview", Discovery: scope, Unique: f.generation},
	}, err
}

func (f *accessFixture) RecheckLinked(ctx context.Context, prior codexhistory.LinkedPreview) (codexhistory.LinkedPreview, error) {
	p, err := f.PreviewLinked(ctx, prior.Profile, prior.Target, prior.StoreIDs)
	if err == nil && p.Fingerprint != prior.Fingerprint {
		err = codexhistory.ErrLinkedPreviewChanged
	}
	return p, err
}

func (f *accessFixture) ExecuteLinked(_ context.Context, batch string, p codexhistory.LinkedPreview) (codexhistory.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.event("migrate")
	f.batches[batch] = "complete"
	f.historyTarget = p.Target
	return codexhistory.Report{State: "complete", BatchID: batch, CanFinish: true}, f.executeErr
}

func (f *accessFixture) RollbackLinked(_ context.Context, batch string) (codexhistory.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batches[batch] == "" {
		return codexhistory.Report{}, os.ErrNotExist
	}
	f.event("restore-history")
	f.batches[batch] = "rolledBack"
	f.historyTarget = f.original
	return codexhistory.Report{State: "rolledBack", BatchID: batch}, nil
}

func (f *accessFixture) FinalizeLinked(_ context.Context, batch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batches[batch] == "" {
		return os.ErrNotExist
	}
	f.event("finalize")
	delete(f.batches, batch)
	return nil
}

func (f *accessFixture) InspectLinked(_ context.Context, batch string) (codexhistory.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.batches[batch] == "" {
		return codexhistory.Report{}, os.ErrNotExist
	}
	return codexhistory.Report{State: f.batches[batch], BatchID: batch, CanFinish: true}, nil
}

func invokeAccess(t *testing.T, m *Manager, in Input) Result {
	t.Helper()
	r, err := m.Do(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func accessPreview(t *testing.T, m *Manager, operation string) Result {
	t.Helper()
	p := invokeAccess(t, m, Input{Action: "preview", Operation: operation})
	if p.State != "preview" || len(p.Issues) != 0 {
		t.Fatalf("无法得到可确认预览：%+v", p)
	}
	return p
}

func assertAccessEvents(t *testing.T, f *accessFixture, want ...string) {
	t.Helper()
	got, _, _ := f.observations()
	if !slices.Equal(got, want) {
		t.Fatalf("动作顺序 = %v，预期 %v", got, want)
	}
}

func TestManagerCompensatesStartStopAndHistoryFailures(t *testing.T) {
	failure := errors.New("合成写入失败")
	tests := []struct {
		name, operation, provider string
		enabled, failListener     bool
		failConfig                bool
		want                      []string
	}{
		{"启动失败时历史和文件零写入", "enable", "local", false, true, false,
			[]string{"start:local", "restore-listener:local"}},
		{"迁移失败后只撤回本批历史和新监听", "enable", "local", false, false, false,
			[]string{"start:local", "migrate:local", "restore-history:local", "restore-listener:local", "finalize:local"}},
		{"配置提交失败时撤回历史并保留原监听", "disable", "openai", true, false, true,
			[]string{"migrate:openai", "restore-history:openai", "finalize:openai"}},
		{"停止失败先恢复监听再恢复配置和历史", "disable", "openai", true, true, false,
			[]string{"migrate:openai", "stop:sinuo", "restore-listener:sinuo", "restore-history:openai", "finalize:openai"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixture(t, tc.enabled, tc.provider)
			original := configContents(t, f.file)
			if tc.failListener {
				f.changeErr = failure
			} else if !tc.failConfig {
				f.executeErr = failure
			}
			m := f.manager(t, nil)
			if tc.failConfig {
				basePersist := m.persist
				failed := false
				m.persist = func(dir, name string, value any) error {
					s := value.(*state)
					if !failed && s.Active != nil && len(s.Active.Files) > 0 {
						failed = true
						return failure
					}
					return basePersist(dir, name, value)
				}
			}
			p := accessPreview(t, m, tc.operation)
			in := Input{Action: "execute", Token: p.Token}
			r := invokeAccess(t, m, in)
			if r.State != "failed" || r.Pending != nil || r.Listener.Enabled != tc.enabled || !strings.Contains(r.Message, failure.Error()) {
				t.Fatalf("失败未完整补偿：%+v", r)
			}
			if raw := configContents(t, f.file); raw != original {
				t.Fatal("补偿后配置未恢复")
			}
			_, historyTarget, _ := f.observations()
			if historyTarget != tc.provider {
				t.Fatalf("补偿后历史指向 %q", historyTarget)
			}
			assertAccessEvents(t, f, tc.want...)
			again := invokeAccess(t, m, in)
			if again.BatchID != r.BatchID || again.State != r.State || again.AccessURL != "" {
				t.Fatalf("重复请求未复用原批次：%+v", again)
			}
			assertAccessEvents(t, f, tc.want...)
		})
	}
}

func TestManagerDefersAndCancelsWithoutWritingClientData(t *testing.T) {
	tests := []struct {
		name                    string
		input                   Input
		wantEnabled, wantLinked bool
		wantEvents              []string
	}{
		{"反拨恢复原监听", Input{Action: "reverse"}, true, true, []string{"stop:openai", "restore-listener:openai"}},
		{"关闭联动保留提前选定的监听", Input{Action: "preference", Linked: false}, false, false, []string{"stop:openai"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixture(t, true, "openai")
			original := configContents(t, f.file)
			f.setProcess(true, 1)
			m := f.manager(t, nil)
			p := accessPreview(t, m, "disable")
			if p.Running == "" || !p.CanDefer {
				t.Fatalf("运行中缺少延后选项：%+v", p)
			}
			if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil {
				t.Fatal("Codex 运行中允许立即写入")
			}
			assertAccessEvents(t, f)

			in := Input{Action: "defer", Token: p.Token}
			deferred := invokeAccess(t, m, in)
			if deferred.State != "pending" || deferred.Pending == nil || deferred.Listener.Enabled {
				t.Fatalf("提前停用未进入待完成：%+v", deferred)
			}
			again := invokeAccess(t, m, in)
			if again.Pending == nil || again.Pending.ID != deferred.Pending.ID {
				t.Fatalf("重复延后创建了另一笔待办：%+v", again)
			}
			assertAccessEvents(t, f, "stop:openai")
			request := tc.input
			request.Token = deferred.Pending.ID
			status := invokeAccess(t, m, request)
			f.setProcess(false, 1)
			if status.Pending != nil || status.Listener.Enabled != tc.wantEnabled || status.Linked != tc.wantLinked {
				t.Fatalf("取消待办没有遵循用户选择：%+v", status)
			}
			if raw := configContents(t, f.file); raw != original {
				t.Fatal("等待或取消期间改动配置")
			}
			assertAccessEvents(t, f, tc.wantEvents...)
			if retry, err := m.Do(t.Context(), in); err == nil && retry.Pending != nil {
				t.Fatalf("取消成功后仍返回原待办：%+v", retry)
			}
			assertAccessEvents(t, f, tc.wantEvents...)
		})
	}
}

func TestManagerWaitsForNewConfirmationWhenHistoryExpands(t *testing.T) {
	f := newAccessFixture(t, true, "openai")
	original := configContents(t, f.file)
	f.setProcess(true, 1)
	completed := make(chan struct{}, 1)
	m := f.manager(t, func() { completed <- struct{}{} })
	p := accessPreview(t, m, "disable")
	deferred := invokeAccess(t, m, Input{Action: "defer", Token: p.Token})
	if deferred.Pending == nil {
		t.Fatal("没有可等待的待办")
	}
	f.setProcess(false, 2)
	select {
	case <-completed:
	case <-time.After(5 * time.Second):
		t.Fatal("未收到退出重检结果")
	}
	status := invokeAccess(t, m, Input{Action: "status"})
	if status.Pending == nil || status.Pending.State != "review" || status.CurrentProvider != "openai" || status.Listener.Enabled {
		t.Fatalf("历史范围变化后误执行或漏提示：%+v", status)
	}
	if configContents(t, f.file) != original {
		t.Fatal("待重新确认期间改动了配置")
	}
	assertAccessEvents(t, f, "stop:openai")
	updated := invokeAccess(t, m, Input{Action: "preview", Token: deferred.Pending.ID})
	if updated.History == nil || updated.History.Unique != 2 {
		t.Fatalf("预览未显示新增历史：%+v", updated)
	}
	applied := invokeAccess(t, m, Input{Action: "execute", Token: updated.Token})
	if applied.State != "complete" || applied.BatchID != deferred.Pending.ID || applied.CurrentProvider != "sinuo" {
		t.Fatalf("新确认未完成原待办：%+v", applied)
	}
	assertAccessEvents(t, f, "stop:openai", "migrate:openai", "finalize:sinuo")
}

func TestManagerRestartReconcilesAndFinishesVerifiedInterruptedBatch(t *testing.T) {
	f := newAccessFixture(t, true, "openai")
	m := f.manager(t, nil)
	basePersist := m.persist
	injected := false
	m.persist = func(dir, name string, value any) error {
		s := value.(*state)
		if !injected && s.Active == nil && s.Finalize != "" {
			injected = true
			return errors.New("合成最终完成标志写入失败")
		}
		return basePersist(dir, name, value)
	}
	p := accessPreview(t, m, "disable")
	result := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
	if !injected || result.State != "interrupted" || result.Pending == nil || f.currentProvider() != "sinuo" {
		t.Fatalf("没有构造配置已写、完成标志未写的批次：%+v", result)
	}
	assertAccessEvents(t, f, "migrate:openai", "stop:sinuo")
	journalPath := filepath.Join(f.private, "access.json")
	rawJournal := configContents(t, journalPath)
	if strings.Contains(rawJournal, fixtureMainBearer) || !strings.Contains(rawJournal, fixtureSubscriptionURL) {
		t.Fatal("私有批次记录包含明文凭据")
	}

	m.Close()
	restarted := f.manager(t, nil)
	config := configContents(t, f.file)
	status := invokeAccess(t, restarted, Input{Action: "status"})
	if status.CurrentProvider != "sinuo" || status.Listener.Enabled || status.Pending == nil || status.Pending.ID != result.Pending.ID || status.Managed {
		t.Fatalf("重启未展示实际配置、入口和待恢复批次：%+v", status)
	}
	if configContents(t, f.file) != config || configContents(t, journalPath) != rawJournal {
		t.Fatal("重启对账产生写入")
	}
	assertAccessEvents(t, f, "migrate:openai", "stop:sinuo")

	configFixture(t, f.file, strings.Replace(config, `"sinuo" # 合成选择`, `"another" # 合成选择`, 1))
	in := Input{Action: "continue", Token: status.Pending.ID}
	if _, err := restarted.Do(t.Context(), in); err == nil {
		t.Fatal("受管选择变化后仍确认完成")
	}
	configFixture(t, f.file, config+"\n# 用户追加注释\n")
	confirmed := invokeAccess(t, restarted, in)
	if confirmed.Pending != nil || !confirmed.Managed || confirmed.CurrentProvider != "sinuo" {
		t.Fatalf("用户继续后未确认批次及基线：%+v", confirmed)
	}
	if !strings.Contains(configContents(t, f.file), "# 用户追加注释") {
		t.Fatal("确认完成覆盖了无关配置")
	}
	assertAccessEvents(t, f, "migrate:openai", "stop:sinuo", "finalize:sinuo")
}

func TestManagerRestartDoesNotRunDeferredBatch(t *testing.T) {
	f := newAccessFixture(t, false, "local")
	original := configContents(t, f.file)
	f.setProcess(true, 1)
	m := f.manager(t, nil)
	p := accessPreview(t, m, "enable")
	deferred := invokeAccess(t, m, Input{Action: "defer", Token: p.Token})
	if deferred.Pending == nil || !deferred.Listener.Enabled {
		t.Fatal("未进入提前启用待办", deferred)
	}
	m.Close()
	f.setProcess(false, 1)
	restarted := f.manager(t, nil)
	status := invokeAccess(t, restarted, Input{Action: "status"})
	if status.Pending == nil || status.Pending.ID != deferred.Pending.ID || !status.Listener.Enabled ||
		status.CurrentProvider != "local" || configContents(t, f.file) != original {
		t.Fatalf("重启时误执行待办：%+v", status)
	}
	assertAccessEvents(t, f, "start:local")
	continued := invokeAccess(t, restarted, Input{Action: "continue", Token: status.Pending.ID})
	if continued.State != "complete" || continued.CurrentProvider != "openai" || !continued.Listener.Enabled {
		t.Fatalf("用户明确继续后未完成待办：%+v", continued)
	}
	assertAccessEvents(t, f, "start:local", "migrate:local", "finalize:openai")
}

func TestManagerUnlinkedToggleSkipsHistoryAndConfigWrites(t *testing.T) {
	f := newAccessFixture(t, true, "openai")
	original := configContents(t, f.file)
	f.setProcess(true, 1)
	m := f.manager(t, nil)
	before := invokeAccess(t, m, Input{Action: "preference", Linked: false})
	if before.Linked || !before.Listener.Enabled {
		t.Fatal("修改联动选项触发了入口启停", before)
	}
	preview := accessPreview(t, m, "disable")
	if len(preview.Diff) != 0 || preview.History != nil || preview.CanDefer || preview.Target != "" {
		t.Fatalf("关闭联动后仍安排了客户端切换：%+v", preview)
	}
	after := invokeAccess(t, m, Input{Action: "execute", Token: preview.Token})
	if after.State != "complete" || after.Listener.Enabled || after.Pending != nil {
		t.Fatalf("仅启停入口的结果不符：%+v", after)
	}
	events, history, previews := f.observations()
	if !slices.Equal(events, []string{"stop:openai"}) || history != "openai" || previews != 0 || configContents(t, f.file) != original {
		t.Fatal("关闭联动时触及配置或历史", events, history, previews)
	}
}

func TestManagerRejectsChangesToMainEndpointAfterPreview(t *testing.T) {
	tests := []struct {
		name   string
		change func(*accessFixture)
	}{
		{"主端口变化", func(f *accessFixture) { f.mainPort = 9090 }},
		{"主端口令牌变化", func(f *accessFixture) { f.mainBearer = "different-synthetic-bearer" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixture(t, true, "openai")
			original := configContents(t, f.file)
			m := f.manager(t, nil)
			p := accessPreview(t, m, "disable")
			tc.change(f)
			if _, err := m.Do(t.Context(), Input{Action: "execute", Token: p.Token}); err == nil ||
				!strings.Contains(err.Error(), "重新预览") {
				t.Fatal("入口参数改变后仍允许提交原预览", err)
			}
			assertAccessEvents(t, f)
			status := invokeAccess(t, m, Input{Action: "status"})
			if !status.Listener.Enabled || status.Pending != nil || configContents(t, f.file) != original {
				t.Fatal("过期预览改动入口、批次或配置", status)
			}
		})
	}
}

func TestManagerRestoresConfigAndSQLiteInSameFailedBatch(t *testing.T) {
	f := newAccessFixture(t, true, "openai")
	f.changeErr = errors.New("合成监听停用失败")
	history := codexhistory.NewWithProcessChecks(f.home, filepath.Join(t.TempDir(), "history"),
		func(ctx context.Context, _ string, _ []codexhistory.Store) ([]codexhistory.StoreUse, error) {
			return nil, ctx.Err()
		},
		func(ctx context.Context, _ []codexhistory.Store) error { return ctx.Err() },
	)
	t.Setenv("CODEX_SQLITE_HOME", "")
	path := filepath.ToSlash(filepath.Join(f.home, "state_5.sqlite"))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dbURL := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE threads (
		id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL,
		rollout_path TEXT NOT NULL, archived INTEGER NOT NULL, title TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(f.home, "sessions", "synthetic-undo.jsonl")
	if err := os.Mkdir(filepath.Dir(rollout), 0700); err != nil {
		t.Fatal(err)
	}
	const originalLog = `{"type":"session_meta","payload":{"id":"undo","model_provider":"openai","history_mode":"paginated"}}` + "\n" +
		`{"message":"synthetic prior turn"}` + "\n"
	configFixture(t, rollout, originalLog)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO threads VALUES(?,?,?,?,?,?)",
		"undo", "openai", "/synthetic", rollout, 1, "原标题"); err != nil {
		t.Fatal(err)
	}
	assertRow := func(want string) {
		t.Helper()
		var provider, title string
		var archived int
		if err := db.QueryRowContext(t.Context(), "SELECT model_provider, title, archived FROM threads WHERE id=?", "undo").Scan(&provider, &title, &archived); err != nil ||
			provider != want || title != "原标题" || archived != 1 {
			t.Fatalf("SQLite 会话字段结果为 %q, %q, %d，错误 %v", provider, title, archived, err)
		}
	}

	m := NewManager(t.Context(), f.private, f, history, nil)
	t.Cleanup(m.Close)
	original := configContents(t, f.file)
	basePersist := m.persist
	seenBothWrites := false
	m.persist = func(dir, name string, value any) error {
		s := value.(*state)
		if !seenBothWrites && s.Active != nil && s.Active.ListenerAttempt && len(s.Active.Files) > 0 {
			assertRow("sinuo")
			if f.currentProvider() != "sinuo" || configContents(t, rollout) != strings.Replace(strings.Replace(originalLog, "openai", "sinuo", 1), "}}\n", "}} \n", 1) {
				t.Fatal("停止监听前 SQLite、rollout 或配置未写入后态")
			}
			seenBothWrites = true
		}
		return basePersist(dir, name, value)
	}
	p := accessPreview(t, m, "disable")
	result := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
	if !seenBothWrites || result.State != "failed" || result.Pending != nil || !result.Listener.Enabled {
		t.Fatalf("停用失败未补偿本批写入：%+v", result)
	}
	if configContents(t, f.file) != original || configContents(t, rollout) != originalLog {
		t.Fatal("补偿后配置或日志未恢复")
	}
	assertRow("openai")
	assertAccessEvents(t, f, "stop:sinuo", "restore-listener:sinuo")
}
