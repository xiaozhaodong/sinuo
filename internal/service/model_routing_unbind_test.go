package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"sinuo/internal/endpoint"
	"sinuo/internal/modelrouting"
	"sinuo/internal/store"

	_ "modernc.org/sqlite"
)

func TestModelRoutingService_PreviewAndUnbindEndpoint(t *testing.T) {
	ctx := context.Background()
	known := map[string]bool{"ep-a": true, "ep-b": true, "ep-c": true}
	svc, _ := newModelRoutingServiceForTest(t, func(name string) bool { return known[name] })
	if err := svc.Initialize(ctx); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, store.ModelRoutingSettingsPatch{ClaudeEnabled: boolPtr(true)}); err != nil {
		t.Fatalf("enable claude routing failed: %v", err)
	}

	// 1. 多成员且固定指向 ep-a：移出 ep-a 后应保留映射并自动切回 auto
	fixedID, err := svc.CreateBinding(ctx, ModelRouteBindingInput{
		Model:       "claude-sonnet-4",
		Endpoints:   []string{"ep-a", "ep-b"},
		RouteMode:   modelrouting.RouteModeManualFixed,
		RouteTarget: "ep-a",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("create fixed binding failed: %v", err)
	}

	// 2. 多成员但优选指向 ep-b：移出 ep-a 后应保留 manual_preferred 及 ep-b
	prefID, err := svc.CreateBinding(ctx, ModelRouteBindingInput{
		Model:       "claude-opus-4",
		Endpoints:   []string{"ep-a", "ep-b"},
		RouteMode:   modelrouting.RouteModeManualPreferred,
		RouteTarget: "ep-b",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("create preferred binding failed: %v", err)
	}

	// 3. 唯一上游为 ep-a 的联网工具映射：应一并删除
	if _, err := svc.CreateBinding(ctx, ModelRouteBindingInput{
		Kind:      modelrouting.BindingKindWebTools,
		Endpoints: []string{"ep-a"},
		RouteMode: modelrouting.RouteModeAuto,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("create web_tools binding failed: %v", err)
	}

	// 4. 历史共享组（两条映射共用一个仅含 ep-a 的组）：应同时删除两条映射与组
	sharedGroup, err := svc.CreateGroup(ctx, &store.ModelUpstreamGroupRecord{
		Name:        "legacy-shared",
		MembersJSON: `["ep-a"]`,
		RouteMode:   modelrouting.RouteModeAuto,
	})
	if err != nil {
		t.Fatalf("create shared group failed: %v", err)
	}
	for _, model := range []string{"claude-legacy-1", "claude-legacy-2"} {
		if _, err := svc.CreateAssignment(ctx, &store.ModelRoutingAssignmentRecord{
			ModelName: model,
			GroupID:   sharedGroup.ID,
			Enabled:   true,
		}); err != nil {
			t.Fatalf("create shared assignment %s failed: %v", model, err)
		}
	}

	// 5. 未引用 ep-a 的映射：应完全不受影响
	keepID, err := svc.CreateBinding(ctx, ModelRouteBindingInput{
		Model:     "claude-haiku-4",
		Endpoints: []string{"ep-b", "ep-c"},
		RouteMode: modelrouting.RouteModeAuto,
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("create unrelated binding failed: %v", err)
	}

	preview, err := svc.PreviewEndpointUnbind(ctx, "ep-a")
	if err != nil {
		t.Fatalf("preview unbind failed: %v", err)
	}
	if !preview.RoutingEnabled {
		t.Fatal("expected routing_enabled=true")
	}
	if len(preview.Items) != 5 {
		t.Fatalf("expected 5 affected items, got %d: %+v", len(preview.Items), preview.Items)
	}
	if preview.Items[0].Kind != modelrouting.BindingKindWebTools || preview.Items[0].DisplayName != "联网工具" || preview.Items[0].Action != ModelRouteUnbindActionDeleteBinding {
		t.Fatalf("expected web_tools delete_binding first, got %+v", preview.Items[0])
	}

	byName := map[string]ModelRouteUnbindItem{}
	for _, item := range preview.Items {
		byName[item.DisplayName] = item
	}
	if got := byName["claude-sonnet-4"]; got.Action != ModelRouteUnbindActionRemoveMember || !got.ResetToAuto || got.Remaining != 1 || got.RemainingEnabled != 1 {
		t.Fatalf("unexpected sonnet preview: %+v", got)
	}
	if got := byName["claude-opus-4"]; got.Action != ModelRouteUnbindActionRemoveMember || got.ResetToAuto || got.Remaining != 1 || got.RemainingEnabled != 1 {
		t.Fatalf("unexpected opus preview: %+v", got)
	}

	// 验证：ep-b 开启硬启用但关闭「参与自动调度」时，
	// - claude-sonnet-4 删 ep-a 后切回 auto：ep-b 不可自动调度 -> remaining=1, remaining_enabled=0；
	// - claude-opus-4 保持 manual_preferred 指向 ep-b：优选目标不受自动调度开关限制 -> remaining=1, remaining_enabled=1。
	svc.SetEndpointMemberViewer(func(name string) endpoint.EndpointMemberView {
		return endpoint.EndpointMemberView{
			Name:                name,
			Exists:              known[name],
			AvailabilityEnabled: true,
			AutoScheduleEnabled: name != "ep-b",
		}
	})
	autoDisabledPreview, err := svc.PreviewEndpointUnbind(ctx, "ep-a")
	if err != nil {
		t.Fatalf("preview with auto-schedule disabled remaining endpoint failed: %v", err)
	}
	for _, item := range autoDisabledPreview.Items {
		if item.DisplayName == "claude-sonnet-4" && (item.Remaining != 1 || item.RemainingEnabled != 0) {
			t.Fatalf("expected sonnet (reset to auto) remaining=1 remaining_enabled=0 when ep-b auto-schedule disabled, got %+v", item)
		}
		if item.DisplayName == "claude-opus-4" && (item.Remaining != 1 || item.RemainingEnabled != 1) {
			t.Fatalf("expected opus (kept manual_preferred on ep-b) remaining=1 remaining_enabled=1, got %+v", item)
		}
	}

	// 验证剩余端点全部硬关闭时，两种模式均显示 remaining_enabled=0
	svc.SetEndpointMemberViewer(func(name string) endpoint.EndpointMemberView {
		return endpoint.EndpointMemberView{
			Name:                name,
			Exists:              known[name],
			AvailabilityEnabled: name != "ep-b",
			AutoScheduleEnabled: true,
		}
	})
	disabledPreview, err := svc.PreviewEndpointUnbind(ctx, "ep-a")
	if err != nil {
		t.Fatalf("preview with disabled remaining endpoint failed: %v", err)
	}
	for _, item := range disabledPreview.Items {
		if (item.DisplayName == "claude-sonnet-4" || item.DisplayName == "claude-opus-4") && (item.Remaining != 1 || item.RemainingEnabled != 0) {
			t.Fatalf("expected remaining=1 remaining_enabled=0 when ep-b hard-disabled, got %+v", item)
		}
	}
	svc.SetEndpointMemberViewer(func(name string) endpoint.EndpointMemberView {
		return endpoint.EndpointMemberView{Name: name, Exists: known[name], AvailabilityEnabled: true, AutoScheduleEnabled: true}
	})
	for _, legacy := range []string{"claude-legacy-1", "claude-legacy-2"} {
		if got := byName[legacy]; got.Action != ModelRouteUnbindActionDeleteBinding || got.Remaining != 0 {
			t.Fatalf("unexpected %s preview: %+v", legacy, got)
		}
	}

	// 执行解绑
	impact, err := svc.UnbindEndpoint(ctx, "ep-a")
	if err != nil {
		t.Fatalf("unbind endpoint failed: %v", err)
	}
	if len(impact.Items) != 5 {
		t.Fatalf("expected 5 unbound items, got %d", len(impact.Items))
	}

	// 校验剩余绑定与运行态快照
	bindings, err := svc.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list bindings failed: %v", err)
	}
	if len(bindings) != 3 {
		t.Fatalf("expected 3 remaining bindings, got %d: %+v", len(bindings), bindings)
	}
	bindingByID := map[int64]ModelRouteBinding{}
	for _, b := range bindings {
		bindingByID[b.AssignmentID] = b
	}
	sonnet := bindingByID[fixedID]
	if len(sonnet.Endpoints) != 1 || sonnet.Endpoints[0] != "ep-b" || sonnet.RouteMode != modelrouting.RouteModeAuto || sonnet.RouteTarget != "" {
		t.Fatalf("sonnet binding should reset to auto with ep-b only, got %+v", sonnet)
	}
	opus := bindingByID[prefID]
	if len(opus.Endpoints) != 1 || opus.Endpoints[0] != "ep-b" || opus.RouteMode != modelrouting.RouteModeManualPreferred || opus.RouteTarget != "ep-b" {
		t.Fatalf("opus binding should keep manual_preferred ep-b, got %+v", opus)
	}
	haiku := bindingByID[keepID]
	if len(haiku.Endpoints) != 2 {
		t.Fatalf("unrelated binding should remain unchanged, got %+v", haiku)
	}

	// 验证快照可正常从 DB 重建且 ep-a 已无引用
	if err := svc.Initialize(ctx); err != nil {
		t.Fatalf("re-initialize after unbind failed: %v", err)
	}
	if svc.Status() != ModelRoutingStatusReady {
		t.Fatalf("expected ready status after reload, got %s", svc.Status())
	}
	modelsLeft, err := svc.ModelsUsingEndpoint(ctx, "ep-a")
	if err != nil || len(modelsLeft) != 0 {
		t.Fatalf("expected no remaining references to ep-a, got %v err=%v", modelsLeft, err)
	}

	// 对未引用端点执行解绑不应无效推进快照版本
	verBefore := svc.SnapshotVersion()
	noop, err := svc.UnbindEndpoint(ctx, "ep-unused")
	if err != nil {
		t.Fatalf("noop unbind failed: %v", err)
	}
	if len(noop.Items) != 0 || svc.SnapshotVersion() != verBefore {
		t.Fatalf("noop unbind should not change snapshot version: items=%v before=%d after=%d", noop.Items, verBefore, svc.SnapshotVersion())
	}
}

func TestCodexModelRoutingService_PreviewAndUnbindAccount(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "codex-unbind.db")+"?_foreign_keys=1")
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })

	accounts := []*store.UpstreamAccountRecord{
		{ID: 1, ProviderType: "chatgpt_refresh_token", AccountName: "oauth-1", Enabled: true, CredentialRaw: "cred-1"},
		{ID: 2, ProviderType: "api_key", AccountName: "key-2", Enabled: true, CredentialRaw: "cred-2"},
		{ID: 3, ProviderType: "api_key", AccountName: "key-3", Enabled: true, CredentialRaw: "cred-3"},
	}
	svc := NewCodexModelRoutingService(store.NewSQLiteModelRoutingStore(db), func(context.Context, bool) ([]*store.UpstreamAccountRecord, error) {
		return accounts, nil
	})
	if err := svc.Initialize(ctx); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if err := svc.UpdateEnabled(ctx, true); err != nil {
		t.Fatalf("enable codex routing failed: %v", err)
	}

	// 1. 多成员且保留成员 2 的 enabled=false，且固定指向账号 1
	multiID, err := svc.CreateBinding(ctx, CodexModelRouteBindingInput{
		Model:         "gpt-6-astra",
		AccountIDs:    []int64{1, 2},
		MemberEnabled: map[int64]bool{1: true, 2: false},
		RouteMode:     modelrouting.RouteModeManualFixed,
		RouteTargetID: 1,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("create multi binding failed: %v", err)
	}

	// 1b. 多成员且固定指向已暂停的账号 2：删账号 1 后仍保留 manual_fixed 指向 2，固定模式仍可转发（remaining_enabled=1）
	fixedPausedID, err := svc.CreateBinding(ctx, CodexModelRouteBindingInput{
		Model:         "gpt-6-fixed-paused",
		AccountIDs:    []int64{1, 2},
		MemberEnabled: map[int64]bool{1: true, 2: false},
		RouteMode:     modelrouting.RouteModeManualFixed,
		RouteTargetID: 2,
		Enabled:       true,
	})
	if err != nil {
		t.Fatalf("create fixed-paused binding failed: %v", err)
	}

	// 2. 唯一上游为账号 1 的普通模型映射
	if _, err := svc.CreateBinding(ctx, CodexModelRouteBindingInput{
		Model:      "gpt-6-sol",
		AccountIDs: []int64{1},
		RouteMode:  modelrouting.RouteModeAuto,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("create sole model binding failed: %v", err)
	}

	// 3. 唯一上游为账号 1 的联网搜索映射
	if _, err := svc.CreateBinding(ctx, CodexModelRouteBindingInput{
		Kind:       modelrouting.BindingKindSearch,
		AccountIDs: []int64{1},
		RouteMode:  modelrouting.RouteModeAuto,
		Enabled:    true,
	}); err != nil {
		t.Fatalf("create search binding failed: %v", err)
	}

	// 4. 不受影响的映射
	keepID, err := svc.CreateBinding(ctx, CodexModelRouteBindingInput{
		Model:      "gpt-6-keep",
		AccountIDs: []int64{2, 3},
		RouteMode:  modelrouting.RouteModeAuto,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("create keep binding failed: %v", err)
	}

	preview, err := svc.PreviewAccountUnbind(ctx, 1)
	if err != nil {
		t.Fatalf("preview account unbind failed: %v", err)
	}
	if !preview.RoutingEnabled {
		t.Fatal("expected routing_enabled=true")
	}
	if len(preview.Items) != 4 {
		t.Fatalf("expected 4 affected items, got %d: %+v", len(preview.Items), preview.Items)
	}
	if preview.Items[0].Kind != modelrouting.BindingKindSearch || preview.Items[0].DisplayName != "联网搜索" || preview.Items[0].Action != ModelRouteUnbindActionDeleteBinding {
		t.Fatalf("expected search delete_binding first, got %+v", preview.Items[0])
	}
	byName := map[string]ModelRouteUnbindItem{}
	for _, item := range preview.Items {
		byName[item.DisplayName] = item
	}
	if got := byName["gpt-6-astra"]; got.Action != ModelRouteUnbindActionRemoveMember || !got.ResetToAuto || got.Remaining != 1 || got.RemainingEnabled != 0 {
		t.Fatalf("unexpected gpt-6-astra preview (remaining account 2 is paused, remaining_enabled should be 0): %+v", got)
	}
	if got := byName["gpt-6-fixed-paused"]; got.Action != ModelRouteUnbindActionRemoveMember || got.ResetToAuto || got.Remaining != 1 || got.RemainingEnabled != 1 {
		t.Fatalf("unexpected gpt-6-fixed-paused preview (kept manual_fixed on paused account 2 remains routable): %+v", got)
	}
	if got := byName["gpt-6-sol"]; got.Action != ModelRouteUnbindActionDeleteBinding || got.Remaining != 0 {
		t.Fatalf("unexpected gpt-6-sol preview: %+v", got)
	}

	// 验证账号 2 在账号池被全局停用时，即便是 manual_fixed 固定目标，remaining_enabled 也必须降为 0
	accounts[1].Enabled = false
	disabledGlobalPreview, err := svc.PreviewAccountUnbind(ctx, 1)
	if err != nil {
		t.Fatalf("preview with globally disabled fixed target failed: %v", err)
	}
	for _, item := range disabledGlobalPreview.Items {
		if item.DisplayName == "gpt-6-fixed-paused" && (item.Remaining != 1 || item.RemainingEnabled != 0) {
			t.Fatalf("expected remaining_enabled=0 when fixed target account 2 is globally disabled, got %+v", item)
		}
	}
	accounts[1].Enabled = true

	impact, err := svc.UnbindAccount(ctx, 1)
	if err != nil {
		t.Fatalf("unbind account failed: %v", err)
	}
	if len(impact.Items) != 4 {
		t.Fatalf("expected 4 unbound items, got %d", len(impact.Items))
	}

	bindings, err := svc.ListBindings(ctx)
	if err != nil {
		t.Fatalf("list bindings failed: %v", err)
	}
	if len(bindings) != 3 {
		t.Fatalf("expected 3 remaining bindings, got %d: %+v", len(bindings), bindings)
	}
	bindingByID := map[int64]CodexModelRouteBinding{}
	for _, b := range bindings {
		bindingByID[b.AssignmentID] = b
	}
	multi := bindingByID[multiID]
	if len(multi.AccountIDs) != 1 || multi.AccountIDs[0] != 2 || multi.RouteMode != modelrouting.RouteModeAuto || multi.RouteTargetID != 0 {
		t.Fatalf("multi binding should keep account 2 and reset to auto, got %+v", multi)
	}
	if enabled, ok := multi.MemberEnabled[2]; !ok || enabled {
		t.Fatalf("remaining member enabled=false should be preserved, got %+v", multi.MemberEnabled)
	}
	fixedPaused := bindingByID[fixedPausedID]
	if len(fixedPaused.AccountIDs) != 1 || fixedPaused.AccountIDs[0] != 2 || fixedPaused.RouteMode != modelrouting.RouteModeManualFixed || fixedPaused.RouteTargetID != 2 {
		t.Fatalf("fixed-paused binding should keep manual_fixed on account 2, got %+v", fixedPaused)
	}
	if _, ok := bindingByID[keepID]; !ok {
		t.Fatal("unrelated binding should remain")
	}

	// 重新加载确认持久化配置健康
	if err := svc.Initialize(ctx); err != nil {
		t.Fatalf("re-initialize codex routing failed: %v", err)
	}
	if svc.Status() != ModelRoutingStatusReady {
		t.Fatalf("expected ready status, got %s", svc.Status())
	}
	modelsLeft, err := svc.ModelsUsingAccount(ctx, 1)
	if err != nil || len(modelsLeft) != 0 {
		t.Fatalf("expected no remaining references to account 1, got %v err=%v", modelsLeft, err)
	}
}
