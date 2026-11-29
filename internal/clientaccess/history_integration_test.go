package clientaccess

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinuo/internal/codexhistory"
)

type historyIntegrationEndpoint struct {
	current Listener
	check   func(Settings)
}

func (e *historyIntegrationEndpoint) Snapshot(context.Context) (Listener, error) {
	return e.current, nil
}

func (e *historyIntegrationEndpoint) Change(_ context.Context, settings Settings, revision int64, _ string) (Listener, error) {
	if revision != e.current.Revision {
		return e.current, errors.New("入口版本已变化")
	}
	e.check(settings)
	e.current.Settings = settings
	e.current.Revision++
	e.current.State = "stopped"
	if settings.Enabled {
		e.current.State = "running"
	}
	return e.current, nil
}

func (e *historyIntegrationEndpoint) Restore(_ context.Context, before Listener, revision int64) error {
	if e.current.Revision != revision {
		return errors.New("入口版本已变化")
	}
	e.current = before
	e.current.Revision = revision + 1
	return nil
}

func (*historyIntegrationEndpoint) Options(context.Context, Settings, string, string, string) (ConfigOptions, error) {
	return ConfigOptions{
		MainPort: 8088, RequireMainAuth: true, MainBearerToken: fixtureMainBearer,
		VerifySubscriptionURL: func(raw string) bool { return raw == fixtureSubscriptionURL },
	}, nil
}

func (*historyIntegrationEndpoint) MainReady(context.Context) error { return nil }

func TestClientAccessHistoryRoundTrip(t *testing.T) {
	ctx := t.Context()
	home, appHome := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_SQLITE_HOME", "")
	history := codexhistory.NewWithProcessChecks(home, filepath.Join(appHome, "history"),
		func(ctx context.Context, _ string, _ []codexhistory.Store) ([]codexhistory.StoreUse, error) {
			return nil, ctx.Err()
		},
		func(ctx context.Context, _ []codexhistory.Store) error { return ctx.Err() },
	)
	config := filepath.Join(home, "config.toml")
	original := "model_provider = 'local' # 选择\nmodel = 'fixture-model'\nopenai_base_url = '" + fixtureSubscriptionURL + "'\n" +
		"[model_providers.local]\nname = 'Fixture'\nstream_max_retries = 7\n"
	configFixture(t, config, original)

	dbPath := filepath.ToSlash(filepath.Join(home, "state_5.sqlite"))
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	dbURL := url.URL{Scheme: "file", Path: dbPath}
	db, err := sql.Open("sqlite", dbURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execSQL := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(`CREATE TABLE threads (
		id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL,
		rollout_path TEXT NOT NULL, archived INTEGER NOT NULL
	)`)
	sessions := filepath.Join(home, "sessions")
	if err := os.Mkdir(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	insertThread := func(id, provider string, archived int) {
		t.Helper()
		path := filepath.Join(sessions, id+".jsonl")
		body := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"model_provider\":%q,\"history_mode\":\"paginated\"}}\n{\"message\":%q}\n", id, provider, "原消息-"+id)
		body = strings.Replace(body, "}}\n", "}}"+strings.Repeat(" ", 6-len(provider))+"\n", 1)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		execSQL("INSERT INTO threads VALUES(?, ?, ?, ?, ?)", id, provider, "/sample-project", path, archived)
	}
	assertThread := func(id, provider string, archived int) {
		t.Helper()
		var gotProvider, cwd, path string
		var gotArchived int
		err := db.QueryRowContext(ctx, "SELECT model_provider, cwd, rollout_path, archived FROM threads WHERE id = ?", id).Scan(&gotProvider, &cwd, &path, &gotArchived)
		if err != nil || gotProvider != provider || cwd != "/sample-project" || gotArchived != archived {
			t.Fatalf("会话 %s 的索引 provider=%q 项目=%q 归档=%d，错误：%v", id, gotProvider, cwd, gotArchived, err)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("{\"type\":\"session_meta\",\"payload\":{\"id\":%q,\"model_provider\":%q,\"history_mode\":\"paginated\"}}\n{\"message\":%q}\n", id, provider, "原消息-"+id)
		want = strings.Replace(want, "}}\n", "}}"+strings.Repeat(" ", 6-len(provider))+"\n", 1)
		if string(body) != want {
			t.Fatalf("会话 %s 的日志与预期不符", id)
		}
	}
	assertProvider := func(want string) {
		t.Helper()
		d, err := history.ResolveLinkedConfig("")
		if err != nil || d.Target != want {
			t.Fatalf("配置目标 %q，预期 %q，错误：%v", d.Target, want, err)
		}
	}

	insertThread("S", "sinuoo", 1)
	var started, stopped int
	endpoint := &historyIntegrationEndpoint{current: Listener{
		Settings:    Settings{Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"},
		Initialized: true, Revision: 4, State: "stopped",
	}}
	endpoint.check = func(next Settings) {
		t.Helper()
		if next.Enabled {
			assertProvider("local")
			assertThread("S", "sinuoo", 1)
			started++
			return
		}
		assertProvider("openai")
		assertThread("S", "openai", 1)
		assertThread("K", "openai", 0)
		stopped++
	}
	manager := NewManager(ctx, filepath.Join(appHome, "private-operation"), endpoint, history, nil)
	defer manager.Close()
	byBatch := map[string]string{}
	manager.persist = func(dir, name string, value any) error {
		txn := value.(*state).Active
		if txn != nil && len(txn.Files) == 1 && !txn.Verified && byBatch[txn.ID] == "" {
			r, err := history.InspectLinked(ctx, txn.ID)
			if err != nil || r.State != "complete" || r.BatchID != txn.ID || r.Discovery.Target != txn.Target {
				t.Fatalf("配置写入前历史后态尚未就绪：%+v，%v", r, err)
			}
			if txn.Operation == "enable" {
				assertProvider("local")
				assertThread("S", "openai", 1)
				if started != 1 || stopped != 0 {
					t.Fatal("续订应先启动监听")
				}
			} else {
				assertProvider("openai")
				assertThread("S", "sinuoo", 1)
				assertThread("K", "sinuoo", 0)
				if started != 1 || stopped != 1 {
					t.Fatal("停订必须先关闭监听")
				}
			}
			byBatch[txn.ID] = txn.Operation
		}
		return codexhistory.WritePrivateRecord(dir, name, value)
	}

	preview := func(operation string, rows int) Result {
		t.Helper()
		r, err := manager.Do(ctx, Input{Action: "preview", Operation: operation})
		if err != nil || r.State != "preview" || r.Token == "" || len(r.Issues) != 0 || r.Running != "" ||
			r.History == nil || len(r.History.Stores) != 1 || r.History.Stores[0].Expected != rows {
			t.Fatalf("联动预览 %s：%+v，%v", operation, r, err)
		}
		return r
	}
	run := func(operation, target string, rows int) {
		t.Helper()
		p := preview(operation, rows)
		input := Input{Action: "execute", Token: p.Token}
		result, err := manager.Do(ctx, input)
		if err != nil || result.State != "complete" || result.CurrentProvider != target || result.BatchID == "" ||
			result.History == nil || result.History.BatchID != result.BatchID || len(result.History.Stores) != 1 ||
			result.History.Stores[0].Updated != rows || result.History.Logs.Update != rows || byBatch[result.BatchID] != operation {
			t.Fatalf("联动结果 %s：%+v，%v", operation, result, err)
		}
		replayed, err := manager.Do(ctx, input)
		if err != nil || replayed.BatchID != result.BatchID {
			t.Fatalf("重复确认未返回同一批次：%+v，%v", replayed, err)
		}
		inspect, err := history.InspectLinked(ctx, result.BatchID)
		if err != nil || inspect.State != "complete" {
			t.Fatalf("完成后找不到历史批次：%+v，%v", inspect, err)
		}
	}

	p := preview("enable", 1)
	if _, err := manager.Do(ctx, Input{Action: "cancel", Token: p.Token}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Do(ctx, Input{Action: "execute", Token: p.Token}); err == nil ||
		started != 0 || stopped != 0 || configContents(t, config) != original {
		t.Fatalf("取消预览后仍能提交或发生写入：%v", err)
	}
	assertThread("S", "sinuoo", 1)
	run("enable", "openai", 1)
	assertProvider("openai")
	assertThread("S", "openai", 1)
	insertThread("K", "openai", 0)
	run("disable", "sinuoo", 2)
	assertProvider("sinuoo")
	assertThread("S", "sinuoo", 1)
	assertThread("K", "sinuoo", 0)
	finalConfig := configContents(t, config)
	if started != 1 || stopped != 1 || len(byBatch) != 2 || !strings.Contains(finalConfig, "model = 'fixture-model'") ||
		!strings.Contains(finalConfig, "[model_providers.local]\nname = 'Fixture'\nstream_max_retries = 7\n") {
		t.Fatal("双向切换的监听次数、批次或非受管字段不符")
	}
}

func TestCompletedSwitchRestoresConfigAndAccessState(t *testing.T) {
	for _, used := range []bool{false, true} {
		t.Run(fmt.Sprint(used), func(t *testing.T) {
			home, root := t.TempDir(), t.TempDir()
			t.Setenv("CODEX_SQLITE_HOME", "")
			h := codexhistory.NewWithProcessChecks(home, filepath.Join(root, "history"), func(context.Context, string, []codexhistory.Store) ([]codexhistory.StoreUse, error) { return nil, nil }, func(context.Context, []codexhistory.Store) error { return nil })
			ep := &historyIntegrationEndpoint{current: Listener{Settings: Settings{Enabled: true, Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"}, State: "running", Initialized: true, Revision: 1}, check: func(Settings) {}}
			m := NewManager(t.Context(), filepath.Join(root, "private"), ep, h, nil)
			defer m.Close()
			path := filepath.Join(home, "config.toml")
			// 与本机配置同形，凭据和地址仅使用测试值。
			urlLine := "  openai_base_url  =  '" + fixtureSubscriptionURL + "' # 订阅原文\n"
			raw := "# model_provider = 'local'\nmodel = 'example'\n" + urlLine + "project_root_markers = ['.git']\n\n# [model_providers.local]\n[model_providers.deepseek]\nname = 'example'\n\n[[skills.config]]\npath = 'example'\n\n"
			if used {
				raw = strings.Replace(raw, "[[skills.config]]", "[model_providers.sinuoo]\nenv_key = 'FIXTURE_ENV_KEY'\n\n[[skills.config]]", 1)
			}
			configFixture(t, path, raw)
			p := accessPreview(t, m, "disable")
			if strings.Contains(fmt.Sprint(p.Diff), "FIXTURE_ENV_KEY") || strings.Contains(fmt.Sprint(p.ConfigTOML), fixtureSubscriptionURL) || strings.Contains(fmt.Sprint(p.ConfigTOML), fixtureMainBearer) {
				t.Fatal("预览泄露凭据")
			}
			r := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
			if r.State != "complete" {
				t.Fatal(r.State, r.Message)
			}
			switched := configContents(t, path)
			if !strings.HasPrefix(switched, "# model_provider = 'local'\nmodel_provider = \"sinuoo\"\n") || strings.Contains(switched, "openai_base_url") || strings.Index(switched, "[model_providers.sinuoo]") > strings.Index(switched, "[[skills.config]]") {
				t.Fatal("配置位置或 URL 删除不符")
			}
			edit := "# 用户追加的注释\n"
			if used {
				configFixture(t, path, switched+edit)
			}
			preview := invokeAccess(t, m, Input{Action: "previewRestore", Token: r.BatchID})
			if preview.History.RestoreCase != "A" || !strings.Contains(preview.Message, "覆盖此后的编辑") {
				t.Fatal(preview.History.RestoreCase)
			}
			restored := invokeAccess(t, m, Input{Action: "restoreCompleted", Token: r.BatchID})
			if restored.State != "rolledBack" || !restored.Listener.Enabled || restored.CurrentProvider != "openai" || restored.Managed {
				t.Fatal(restored.State, restored.Message)
			}
			got := configContents(t, path)
			if got != raw {
				t.Fatal("配置未逐字节恢复到切换前")
			}
			st, err := m.read()
			if err != nil || len(st.Baselines) != 0 || st.SinceKey != "" || !st.Since.IsZero() || !ep.current.Enabled {
				t.Fatal("接入记录或监听未还原", err)
			}
			if used {
				configFixture(t, path, raw+"# 还原后追加\n")
			}
			invokeAccess(t, m, Input{Action: "undoRestore", Token: r.BatchID})
			want := switched
			if used {
				want += edit
			}
			if configContents(t, path) != want || ep.current.Enabled {
				t.Fatal("还原前状态未恢复")
			}
			if used {
				// 再切回订阅会删掉 sinuo 表，最近一次还原必须能从整份备份找回它。
				p = accessPreview(t, m, "enable")
				r = invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
				if r.State != "complete" || strings.Contains(configContents(t, path), "[model_providers.sinuoo]") {
					t.Fatal("切回订阅未完成", r.State)
				}
				configFixture(t, path, "unfinished = [\n")
				invokeAccess(t, m, Input{Action: "restoreCompleted", Token: r.BatchID})
				if configContents(t, path) != want {
					t.Fatal("当前配置解析失败时未还原切换前的完整 provider 表")
				}
			}
			invokeAccess(t, m, Input{Action: "discardBackup", Token: r.BatchID})
			st, err = m.read()
			if err != nil || st.LastSwitch != nil {
				t.Fatal("清理后仍可还原", err)
			}
		})
	}
}

func TestFailedSwitchRestoresWholeConfig(t *testing.T) {
	f := newAccessFixture(t, true, "openai")
	original := configContents(t, f.file) + "[model_providers.sinuoo]\nenv_key='FIXTURE_KEY' # 用户原文\n"
	configFixture(t, f.file, original)
	m := f.manager(t, nil)
	persist := m.persist
	fault := errors.New("模拟落盘完成后提交批次失败")
	injected := false
	m.persist = func(dir, name string, value any) error {
		if active := value.(*state).Active; !injected && active != nil && active.Verified {
			injected = true
			configFixture(t, f.file, "unfinished = [\n")
			return fault
		}
		return persist(dir, name, value)
	}
	p := accessPreview(t, m, "disable")
	r := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
	if !injected || r.State != "failed" || r.Pending != nil || !strings.Contains(r.Message, fault.Error()) || configContents(t, f.file) != original {
		t.Fatal("切换失败后未从整份备份恢复", r.State, r.Message)
	}
}

func TestDiscoveryRestoredByLastAttachedProfile(t *testing.T) {
	home, private := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_SQLITE_HOME", "")
	main := filepath.Join(home, "config.toml")
	configFixture(t, main, "[profiles.a]\nmodel_provider='local'\n[features]\napi_key_model_discovery = false # 原始值\n")
	configFixture(t, filepath.Join(home, "b.config.toml"), "model_provider='local'\n")
	h := codexhistory.NewWithProcessChecks(home, filepath.Join(private, "history"),
		func(ctx context.Context, _ string, _ []codexhistory.Store) ([]codexhistory.StoreUse, error) {
			return nil, ctx.Err()
		},
		func(ctx context.Context, _ []codexhistory.Store) error { return ctx.Err() })
	e := &historyIntegrationEndpoint{current: Listener{Settings: Settings{Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"}, State: "stopped", Initialized: true, Revision: 1}, check: func(Settings) {}}
	m := NewManager(t.Context(), filepath.Join(private, "access"), e, h, nil)
	defer m.Close()
	for _, step := range []struct{ op, profile, literal string }{
		{"attach-main", "a", "true"}, {"attach-main", "b", "true"}, {"detach", "a", "true"}, {"detach", "b", "false"},
	} {
		p := invokeAccess(t, m, Input{Action: "preview", Operation: step.op, Profile: step.profile})
		if len(p.Issues) != 0 {
			t.Fatal(step, p.Issues)
		}
		r := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
		if r.State != "complete" || !strings.Contains(configContents(t, main), "api_key_model_discovery = "+step.literal+" # 原始值\n") {
			t.Fatal("共用功能字段的原值没有随最后一个接入恢复", step, r.State, r.Message)
		}
	}
}

func TestAccessSummaryConfigPathsAndProgressReset(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_SQLITE_HOME", "")
	configPath := filepath.Join(home, "config.toml")
	configFixture(t, configPath, "model_provider = \"openai\"\nopenai_base_url = \""+fixtureSubscriptionURL+"\"\n")
	dbPath := filepath.Join(home, "state_5.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE threads (
		id TEXT PRIMARY KEY, model_provider TEXT NOT NULL, cwd TEXT NOT NULL,
		rollout_path TEXT NOT NULL, archived INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(home, "sessions", "t-summary.jsonl")
	if err := os.MkdirAll(filepath.Dir(rolloutPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rolloutPath, []byte(`{"type":"session_meta","payload":{"id":"t-summary","model_provider":"openai"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO threads (id, model_provider, cwd, rollout_path, archived) VALUES ('t-summary', 'openai', '/sample-project', ?, 0)`, rolloutPath); err != nil {
		t.Fatal(err)
	}

	h := codexhistory.NewWithProcessChecks(home, filepath.Join(root, "history"),
		func(context.Context, string, []codexhistory.Store) ([]codexhistory.StoreUse, error) {
			return []codexhistory.StoreUse{{Path: dbPath, Client: "CLI", Target: "openai", ProviderSource: "config.toml"}}, nil
		},
		func(context.Context, []codexhistory.Store) error { return nil })
	ep := &historyIntegrationEndpoint{current: Listener{Settings: Settings{Enabled: true, Mode: "subscription", ListenHost: "127.0.0.1", ListenPort: 28088, WSCompression: "auto"}, State: "running", Initialized: true, Revision: 1}, check: func(Settings) {}}
	m := NewManager(t.Context(), filepath.Join(root, "access"), ep, h, nil)
	defer m.Close()

	// 1. status 透出生效配置路径 ConfigPaths。
	resolvedConfigPath, err := filepath.EvalSymlinks(configPath)
	if err != nil {
		t.Fatal(err)
	}
	st := invokeAccess(t, m, Input{Action: "status"})
	if len(st.ConfigPaths) != 1 || st.ConfigPaths[0] != resolvedConfigPath {
		t.Fatalf("status 未返回 ConfigPaths：%+v（期望 %q）", st.ConfigPaths, resolvedConfigPath)
	}

	// 2. 执行联动切换，验证 LastSwitchSummary 与进度清零。
	p := accessPreview(t, m, "disable")
	res := invokeAccess(t, m, Input{Action: "execute", Token: p.Token})
	if res.State != "complete" || res.LastSwitchSummary == nil {
		t.Fatalf("execute 未返回 LastSwitchSummary：%+v", res)
	}
	if res.LastSwitchSummary.ID != res.BatchID || res.LastSwitchSummary.FromProvider != "openai" ||
		res.LastSwitchSummary.Target != ManagedProvider || res.LastSwitchSummary.Threads != 1 ||
		res.LastSwitchSummary.BackupBytes <= 0 || res.LastSwitchSummary.CompletedAt.IsZero() {
		t.Fatalf("LastSwitchSummary 字段不完整：%+v", res.LastSwitchSummary)
	}
	if prog := invokeAccess(t, m, Input{Action: "progress"}); prog.Progress != nil && *prog.Progress != (codexhistory.StageProgress{}) {
		t.Fatalf("execute 结束后进度残留：%+v", prog.Progress)
	}

	// 3. status 持续透出 LastSwitchSummary。
	st2 := invokeAccess(t, m, Input{Action: "status"})
	if st2.LastSwitchSummary == nil || st2.LastSwitchSummary.FromProvider != "openai" || st2.LastSwitchSummary.Target != ManagedProvider || st2.LastSwitchSummary.Threads != 1 {
		t.Fatalf("status.LastSwitchSummary 不符：%+v", st2.LastSwitchSummary)
	}

	// 4. previewRestore 透出结构化方向与 RestoreConfigPaths。
	pr := invokeAccess(t, m, Input{Action: "previewRestore", Token: res.BatchID})
	if pr.Operation != "disable" || pr.CurrentProvider != ManagedProvider || pr.Target != "openai" ||
		len(pr.RestoreConfigPaths) != 1 || pr.RestoreConfigPaths[0] != resolvedConfigPath {
		t.Fatalf("previewRestore 结构化字段不符：op=%q cur=%q target=%q paths=%v", pr.Operation, pr.CurrentProvider, pr.Target, pr.RestoreConfigPaths)
	}

	// 5. restoreCompleted 结束后进度清零。
	rr := invokeAccess(t, m, Input{Action: "restoreCompleted", Token: res.BatchID})
	if rr.State != "rolledBack" {
		t.Fatalf("restoreCompleted 失败：%+v", rr)
	}
	if prog := invokeAccess(t, m, Input{Action: "progress"}); prog.Progress != nil && *prog.Progress != (codexhistory.StageProgress{}) {
		t.Fatalf("restoreCompleted 结束后进度残留：%+v", prog.Progress)
	}

	// 6. 旧格式 access.json（无 FromProvider/CompletedAt/Threads/BackupBytes）可正常加载。
	legacyRoot := filepath.Join(root, "legacy-access")
	legacyJSON := `{"LastSwitch":{"id":"00000000-0000-4000-8000-000000000001","operation":"disable","target":"sinuo","state":"complete","originalEnabled":true},"Baselines":{}}`
	if err := os.MkdirAll(legacyRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyRoot, "access.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyMgr := NewManager(t.Context(), legacyRoot, ep, h, nil)
	defer legacyMgr.Close()
	legacySt := invokeAccess(t, legacyMgr, Input{Action: "status"})
	if legacySt.LastSwitch != "00000000-0000-4000-8000-000000000001" || legacySt.LastSwitchSummary == nil || legacySt.LastSwitchSummary.Target != "sinuo" {
		t.Fatalf("旧格式 access.json 反序列化失败：%+v", legacySt)
	}
}
