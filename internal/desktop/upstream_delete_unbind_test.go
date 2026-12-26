package desktop

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sinuo/config"
	"sinuo/internal/endpoint"
	"sinuo/internal/modelrouting"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/upstream"

	_ "modernc.org/sqlite"
)

func newDesktopTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "upstream-delete-unbind.db"))
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })

	schemaSQL, err := os.ReadFile(filepath.Join("..", "tracking", "schema.sql"))
	if err != nil {
		t.Fatalf("read schema.sql failed: %v", err)
	}
	if _, err := db.Exec(string(schemaSQL)); err != nil {
		t.Fatalf("exec schema.sql failed: %v", err)
	}
	return db
}

func holdUpstreamDeleteTestConnection(t *testing.T, db *sql.DB) (wait, release func()) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin blocker tx failed: %v", err)
	}
	before := db.Stats().WaitCount
	release = sync.OnceFunc(func() { _ = tx.Rollback() })
	t.Cleanup(release)
	return func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for db.Stats().WaitCount == before {
			if time.Now().After(deadline) {
				t.Fatal("operation did not wait for the SQLite connection")
			}
			time.Sleep(time.Millisecond)
		}
	}, release
}

type upstreamDeleteTestOutcome struct {
	result upstream.UpstreamDeleteResult
	err    error
}

func startUpstreamDeleteTest(app *Runtime, id int64, token string) <-chan upstreamDeleteTestOutcome {
	done := make(chan upstreamDeleteTestOutcome, 1)
	go func() {
		result, err := app.Accounts().DeleteUpstreamAccountWithUnbind(id, token)
		done <- upstreamDeleteTestOutcome{result: result, err: err}
	}()
	return done
}

func setupCodexDeleteTestApp(t *testing.T) (*Runtime, *sql.DB, *service.AccountPoolService, *service.CodexModelRoutingService, int64, int64) {
	t.Helper()
	ctx := context.Background()
	db := newDesktopTestDB(t)

	accountStore := store.NewSQLiteAccountPoolStore(db)
	settingsStore := store.NewSQLiteSettingsStore(db)
	settingsSvc := service.NewSettingsService(settingsStore)
	poolSvc := service.NewAccountPoolService(accountStore, &config.Config{})
	poolSvc.SetSettingsService(settingsSvc)

	routingStore := store.NewSQLiteModelRoutingStore(db)
	codexRouting := service.NewCodexModelRoutingService(routingStore, poolSvc.ListAccounts)

	app := newTestRuntime()
	app.accountPoolStore = accountStore
	app.accountPoolService = poolSvc
	app.modelRoutingStore = routingStore
	app.codexModelRoutingService = codexRouting
	app.codexModelRoutingService.SetWriteMutex(app.upstreams.WriteMutex())

	if err := codexRouting.Initialize(ctx); err != nil {
		t.Fatalf("init codex routing failed: %v", err)
	}
	if err := codexRouting.UpdateEnabled(ctx, true); err != nil {
		t.Fatalf("enable codex routing failed: %v", err)
	}

	acc1, err := poolSvc.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "chatgpt_refresh_token",
		AccountName:   "duckcoding-az",
		CredentialRaw: "rt-1",
		Priority:      1,
		Enabled:       true,
		State:         "active",
	})
	if err != nil {
		t.Fatalf("create acc1 failed: %v", err)
	}
	acc2, err := poolSvc.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "backup-key",
		CredentialRaw: "sk-2",
		Priority:      2,
		Enabled:       true,
		State:         "active",
	})
	if err != nil {
		t.Fatalf("create acc2 failed: %v", err)
	}

	if _, err := poolSvc.PinAccountSelection(ctx, acc1.ID); err != nil {
		t.Fatalf("pin acc1 failed: %v", err)
	}

	// 多成员且固定指向 acc1，剩余成员 acc2 已暂停
	if _, err := codexRouting.CreateBinding(ctx, service.CodexModelRouteBindingInput{
		Model:         "gpt-6-astra",
		AccountIDs:    []int64{acc1.ID, acc2.ID},
		MemberEnabled: map[int64]bool{acc1.ID: true, acc2.ID: false},
		RouteMode:     modelrouting.RouteModeManualFixed,
		RouteTargetID: acc1.ID,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("create multi binding failed: %v", err)
	}
	// 唯一上游映射
	if _, err := codexRouting.CreateBinding(ctx, service.CodexModelRouteBindingInput{
		Model:      "gpt-6-sol",
		AccountIDs: []int64{acc1.ID},
		RouteMode:  modelrouting.RouteModeAuto,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("create sole binding failed: %v", err)
	}

	return app, db, poolSvc, codexRouting, acc1.ID, acc2.ID
}

func setupClaudeDeleteTestApp(t *testing.T) (*Runtime, *sql.DB, *service.EndpointService, *endpoint.Manager, *service.ModelRoutingService) {
	t.Helper()
	ctx := context.Background()
	db := newDesktopTestDB(t)

	epStore := store.NewSQLiteEndpointStore(db)
	cfg := &config.Config{}
	manager := endpoint.NewManager(cfg)
	t.Cleanup(manager.Stop)
	epSvc := service.NewEndpointService(epStore, manager)

	routingStore := store.NewSQLiteModelRoutingStore(db)
	modelRoutingSvc := service.NewModelRoutingService(routingStore)

	app := newTestRuntime()
	app.endpointStore = epStore
	app.endpointService = epSvc
	app.endpointManager = manager
	app.modelRoutingStore = routingStore
	app.modelRoutingService = modelRoutingSvc
	app.modelRoutingService.SetWriteMutex(app.upstreams.WriteMutex())
	app.modelRoutingService.SetEndpointMemberViewer(manager.EndpointMemberView)
	app.modelRoutingService.SetScopePruner(manager.PruneAutoRetentionScopes)
	manager.SetRouteScopePolicy(modelRoutingSvc)

	if err := modelRoutingSvc.Initialize(ctx); err != nil {
		t.Fatalf("init model routing failed: %v", err)
	}
	on := true
	if _, err := modelRoutingSvc.UpdateSettings(ctx, store.ModelRoutingSettingsPatch{ClaudeEnabled: &on}); err != nil {
		t.Fatalf("enable claude model routing failed: %v", err)
	}

	for idx, name := range []string{"ep-primary", "ep-backup"} {
		if _, err := epSvc.CreateEndpoint(ctx, &store.EndpointRecord{
			Name:            name,
			URL:             "https://example.com/" + name,
			Token:           "tok-" + name,
			Priority:        idx + 1,
			FailoverEnabled: true,
			TimeoutSeconds:  60,
			CostMultiplier:  1.0,
		}); err != nil {
			t.Fatalf("create endpoint %s failed: %v", name, err)
		}
	}

	manager.SetClaudeRoutingOverride(endpoint.RouteOverrideState{
		Mode:         "manual_fixed",
		EndpointName: "ep-primary",
	})

	if _, err := modelRoutingSvc.CreateBinding(ctx, service.ModelRouteBindingInput{
		Model:       "claude-sonnet-4",
		Endpoints:   []string{"ep-primary", "ep-backup"},
		RouteMode:   modelrouting.RouteModeManualFixed,
		RouteTarget: "ep-primary",
		Enabled:     true,
	}); err != nil {
		t.Fatalf("create multi binding failed: %v", err)
	}
	if _, err := modelRoutingSvc.CreateBinding(ctx, service.ModelRouteBindingInput{
		Kind:      modelrouting.BindingKindWebTools,
		Endpoints: []string{"ep-primary"},
		RouteMode: modelrouting.RouteModeAuto,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("create web_tools binding failed: %v", err)
	}

	return app, db, epSvc, manager, modelRoutingSvc
}

func TestApp_DeleteUpstreamAccountWithUnbind_CodexFlow(t *testing.T) {
	ctx := context.Background()
	app, _, poolSvc, codexRouting, acc1ID, acc2ID := setupCodexDeleteTestApp(t)

	// 1. 预览影响（包含指纹和剩余启用数=0）
	preview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(acc1ID)
	if err != nil {
		t.Fatalf("PreviewUpstreamAccountDeleteImpact failed: %v", err)
	}
	if preview.ImpactToken == "" || !preview.HasBindings || !preview.RoutingEnabled || preview.RemoveMemberCount != 1 || preview.DeleteBindingCount != 1 || preview.ResetToAutoCount != 1 || preview.GlobalOverrideMode != "pinned" {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	for _, item := range preview.Items {
		if item.DisplayName == "gpt-6-astra" && (item.RemainingCount != 1 || item.RemainingEnabledCount != 0) {
			t.Fatalf("expected remaining=1 remaining_enabled=0 for paused backup account, got %+v", item)
		}
	}

	// 2. 严格删除仍应被守卫拦截
	if err := app.Accounts().DeleteUpstreamAccount(acc1ID); err == nil || !strings.Contains(err.Error(), "取消绑定") {
		t.Fatalf("expected guarded delete to block, got %v", err)
	}

	// 3. 携预览指纹一键解绑并删除
	res, err := app.Accounts().DeleteUpstreamAccountWithUnbind(acc1ID, preview.ImpactToken)
	if err != nil {
		t.Fatalf("DeleteUpstreamAccountWithUnbind failed: %v", err)
	}
	if !res.Deleted || res.Stale || res.RemoveMemberCount != 1 || res.DeleteBindingCount != 1 || res.ResetToAutoCount != 1 {
		t.Fatalf("unexpected delete result: %+v", res)
	}

	if got, err := poolSvc.GetAccount(ctx, acc1ID); err != nil || got != nil {
		t.Fatalf("expected acc1 deleted, got %+v err=%v", got, err)
	}
	if _, pinned, err := poolSvc.GetActiveSelectionAccountID(ctx); err != nil || pinned {
		t.Fatalf("expected pinned selection cleared, pinned=%v err=%v", pinned, err)
	}

	bindings, err := codexRouting.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list codex bindings failed: %v", err)
	}
	if len(bindings) != 1 || bindings[0].Model != "gpt-6-astra" || len(bindings[0].AccountIDs) != 1 || bindings[0].AccountIDs[0] != acc2ID || bindings[0].RouteMode != modelrouting.RouteModeAuto {
		t.Fatalf("unexpected remaining codex bindings: %+v", bindings)
	}

	// 4. 删除不存在账号应报错
	if _, err := app.Accounts().DeleteUpstreamAccountWithUnbind(acc1ID, preview.ImpactToken); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("expected missing account error, got %v", err)
	}
}

func TestApp_DeleteEndpointRecordWithUnbind_ClaudeFlow(t *testing.T) {
	ctx := context.Background()
	app, _, epSvc, manager, modelRoutingSvc := setupClaudeDeleteTestApp(t)

	preview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-primary")
	if err != nil {
		t.Fatalf("PreviewEndpointDeleteImpact failed: %v", err)
	}
	if preview.ImpactToken == "" || !preview.HasBindings || !preview.RoutingEnabled || preview.RemoveMemberCount != 1 || preview.DeleteBindingCount != 1 || preview.ResetToAutoCount != 1 || preview.GlobalOverrideMode != "manual_fixed" {
		t.Fatalf("unexpected endpoint preview: %+v", preview)
	}

	if err := app.Endpoints().DeleteEndpointRecord("ep-primary"); err == nil || !strings.Contains(err.Error(), "模型路由中取消选择") {
		t.Fatalf("expected guarded endpoint delete to block, got %v", err)
	}

	res, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", preview.ImpactToken)
	if err != nil {
		t.Fatalf("DeleteEndpointRecordWithUnbind failed: %v", err)
	}
	if !res.Deleted || res.Stale || res.RemoveMemberCount != 1 || res.DeleteBindingCount != 1 || res.ResetToAutoCount != 1 {
		t.Fatalf("unexpected endpoint delete result: %+v", res)
	}

	if got, err := epSvc.GetEndpoint(ctx, "ep-primary"); err != nil || got != nil {
		t.Fatalf("expected ep-primary deleted from DB, got %+v err=%v", got, err)
	}
	if manager.GetEndpointByNameAny("ep-primary") != nil {
		t.Fatal("expected ep-primary removed from runtime manager")
	}
	if ov := manager.GetClaudeRoutingOverride(); ov.Mode != "auto" || ov.EndpointName != "" {
		t.Fatalf("expected global override cleared to auto, got %+v", ov)
	}

	bindings, err := modelRoutingSvc.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list claude bindings failed: %v", err)
	}
	if len(bindings) != 1 || bindings[0].Model != "claude-sonnet-4" || len(bindings[0].Endpoints) != 1 || bindings[0].Endpoints[0] != "ep-backup" || bindings[0].RouteMode != modelrouting.RouteModeAuto {
		t.Fatalf("unexpected remaining claude bindings: %+v", bindings)
	}

	if _, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", preview.ImpactToken); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("expected missing endpoint error, got %v", err)
	}
}

// TestApp_DeleteUpstreamAccountWithUnbind_RollsBackOnDeleteFailure 锁定 P1 修复：
// SQLite 拒绝最后一步删除账号时，同一事务内的模型路由解绑与删除必须完整回滚，且不发布内存快照。
func TestApp_DeleteUpstreamAccountWithUnbind_RollsBackOnDeleteFailure(t *testing.T) {
	ctx := context.Background()
	app, db, poolSvc, codexRouting, acc1ID, _ := setupCodexDeleteTestApp(t)

	preview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(acc1ID)
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	snapVersionBefore := codexRouting.SnapshotVersion()

	if _, err := db.Exec(`CREATE TRIGGER fail_delete_account BEFORE DELETE ON upstream_accounts BEGIN SELECT RAISE(ABORT, 'simulated delete failure'); END;`); err != nil {
		t.Fatalf("create trigger failed: %v", err)
	}

	_, err = app.Accounts().DeleteUpstreamAccountWithUnbind(acc1ID, preview.ImpactToken)
	if err == nil || !strings.Contains(err.Error(), "simulated delete failure") {
		t.Fatalf("expected simulated delete failure, got %v", err)
	}

	// 账号与固定状态均未丢失
	if got, err := poolSvc.GetAccount(ctx, acc1ID); err != nil || got == nil {
		t.Fatalf("account should still exist after failed delete: got=%+v err=%v", got, err)
	}
	if pinnedID, pinned, err := poolSvc.GetActiveSelectionAccountID(ctx); err != nil || !pinned || pinnedID != acc1ID {
		t.Fatalf("pinned selection should remain acc1: id=%d pinned=%v err=%v", pinnedID, pinned, err)
	}

	// 数据库中的两条模型映射与固定模式必须完整回滚
	bindings, err := codexRouting.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list bindings failed: %v", err)
	}
	if len(bindings) != 2 {
		t.Fatalf("expected both codex bindings preserved after rollback, got %d: %+v", len(bindings), bindings)
	}
	for _, b := range bindings {
		if b.Model == "gpt-6-astra" && (b.RouteMode != modelrouting.RouteModeManualFixed || b.RouteTargetID != acc1ID || len(b.AccountIDs) != 2) {
			t.Fatalf("multi binding should remain manual_fixed on acc1 after rollback, got %+v", b)
		}
	}

	// 内存快照版本与解析结果同样未被污染
	if codexRouting.SnapshotVersion() != snapVersionBefore {
		t.Fatalf("snapshot version should not advance on rollback: before=%d after=%d", snapVersionBefore, codexRouting.SnapshotVersion())
	}
	scope, ok := codexRouting.ResolveScope("gpt-6-sol")
	if !ok || scope.Kind != "upstream_group" {
		t.Fatalf("sole binding should still resolve in memory snapshot after rollback: ok=%v scope=%+v", ok, scope)
	}
}

// TestApp_DeleteEndpointRecordWithUnbind_RollsBackOnDeleteFailure 锁定 P1 修复：
// SQLite 拒绝最后一步删除端点时，同一事务内的 Claude 模型路由解绑必须完整回滚，且不发布快照、恢复全局 override。
func TestApp_DeleteEndpointRecordWithUnbind_RollsBackOnDeleteFailure(t *testing.T) {
	ctx := context.Background()
	app, db, epSvc, manager, modelRoutingSvc := setupClaudeDeleteTestApp(t)

	preview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-primary")
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	snapVersionBefore := modelRoutingSvc.SnapshotVersion()

	if _, err := db.Exec(`CREATE TRIGGER fail_delete_endpoint BEFORE DELETE ON endpoints BEGIN SELECT RAISE(ABORT, 'simulated endpoint delete failure'); END;`); err != nil {
		t.Fatalf("create trigger failed: %v", err)
	}

	_, err = app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", preview.ImpactToken)
	if err == nil || !strings.Contains(err.Error(), "simulated endpoint delete failure") {
		t.Fatalf("expected simulated endpoint delete failure, got %v", err)
	}

	if got, err := epSvc.GetEndpoint(ctx, "ep-primary"); err != nil || got == nil {
		t.Fatalf("endpoint should still exist in DB after failed delete: got=%+v err=%v", got, err)
	}
	if manager.GetEndpointByNameAny("ep-primary") == nil {
		t.Fatal("endpoint should still exist in runtime manager after failed delete")
	}
	if ov := manager.GetClaudeRoutingOverride(); ov.Mode != "manual_fixed" || ov.EndpointName != "ep-primary" {
		t.Fatalf("global override should be restored after failed delete, got %+v", ov)
	}

	bindings, err := modelRoutingSvc.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list bindings failed: %v", err)
	}
	if len(bindings) != 2 {
		t.Fatalf("expected both claude bindings preserved after rollback, got %d: %+v", len(bindings), bindings)
	}
	for _, b := range bindings {
		if b.Model == "claude-sonnet-4" && (b.RouteMode != modelrouting.RouteModeManualFixed || b.RouteTarget != "ep-primary" || len(b.Endpoints) != 2) {
			t.Fatalf("multi binding should remain manual_fixed on ep-primary after rollback, got %+v", b)
		}
	}

	if modelRoutingSvc.SnapshotVersion() != snapVersionBefore {
		t.Fatalf("snapshot version should not advance on rollback: before=%d after=%d", snapVersionBefore, modelRoutingSvc.SnapshotVersion())
	}
	scope, ok := modelRoutingSvc.ResolveScope("claude-sonnet-4", true)
	if !ok || scope.Kind != endpoint.RouteScopeUpstreamGroup || len(scope.Members) != 1 || scope.Members[0] != "ep-primary" {
		t.Fatalf("web_tools binding should still resolve in memory snapshot after rollback: ok=%v scope=%+v", ok, scope)
	}
}

// TestApp_DeleteUpstreamWithUnbind_RejectsStalePreviewWhenNewBindingAdded 锁定 P1 修复：
// 预览之后若给同一上游新增了模型绑定，旧预览指纹必须被拒绝并返回最新清单，绝不多删未确认的映射。
