package desktop

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	accountapi "sinuo/internal/api/account"
	"sinuo/internal/endpoint"
	"sinuo/internal/modelrouting"
	"sinuo/internal/service"
	"sinuo/internal/store"
	"sinuo/internal/upstream"

	_ "modernc.org/sqlite"
)

func TestApp_DeleteUpstreamWithUnbind_RejectsStalePreviewWhenNewBindingAdded(t *testing.T) {
	ctx := context.Background()

	t.Run("Codex 账号", func(t *testing.T) {
		app, _, poolSvc, codexRouting, acc1ID, _ := setupCodexDeleteTestApp(t)
		oldPreview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(acc1ID)
		if err != nil {
			t.Fatalf("preview failed: %v", err)
		}

		// 预览后并发新增一条唯一上游映射
		if _, err := codexRouting.CreateBinding(ctx, service.CodexModelRouteBindingInput{
			Model:      "gpt-6-new",
			AccountIDs: []int64{acc1ID},
			RouteMode:  modelrouting.RouteModeAuto,
			Enabled:    true,
		}); err != nil {
			t.Fatalf("create concurrent binding failed: %v", err)
		}

		res, err := app.Accounts().DeleteUpstreamAccountWithUnbind(acc1ID, oldPreview.ImpactToken)
		if err != nil {
			t.Fatalf("stale submit should return structured stale result without error, got %v", err)
		}
		if res.Deleted || !res.Stale || res.CurrentImpact == nil {
			t.Fatalf("expected stale result with fresh impact, got %+v", res)
		}
		if res.CurrentImpact.DeleteBindingCount != 2 || res.CurrentImpact.ImpactToken == oldPreview.ImpactToken {
			t.Fatalf("expected updated impact with 2 delete bindings and new token, got %+v", res.CurrentImpact)
		}

		// 账号和三条映射都应完好无损
		if got, err := poolSvc.GetAccount(ctx, acc1ID); err != nil || got == nil {
			t.Fatalf("account must not be deleted on stale preview: got=%+v err=%v", got, err)
		}
		bindings, _ := codexRouting.ListBindings(ctx)
		if len(bindings) != 3 {
			t.Fatalf("all 3 bindings must remain intact on stale preview, got %d", len(bindings))
		}

		// 使用新指纹二次确认后才真正执行删除
		confirmed, err := app.Accounts().DeleteUpstreamAccountWithUnbind(acc1ID, res.CurrentImpact.ImpactToken)
		if err != nil || !confirmed.Deleted || confirmed.Stale || confirmed.DeleteBindingCount != 2 || confirmed.RemoveMemberCount != 1 {
			t.Fatalf("expected confirmed delete to succeed with 2 deleted + 1 unbound, got res=%+v err=%v", confirmed, err)
		}
	})

	t.Run("Claude 端点", func(t *testing.T) {
		app, _, epSvc, manager, modelRoutingSvc := setupClaudeDeleteTestApp(t)
		oldPreview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-primary")
		if err != nil {
			t.Fatalf("preview failed: %v", err)
		}

		if _, err := modelRoutingSvc.CreateBinding(ctx, service.ModelRouteBindingInput{
			Model:     "claude-new-sole",
			Endpoints: []string{"ep-primary"},
			RouteMode: modelrouting.RouteModeAuto,
			Enabled:   true,
		}); err != nil {
			t.Fatalf("create concurrent binding failed: %v", err)
		}

		res, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", oldPreview.ImpactToken)
		if err != nil {
			t.Fatalf("stale submit should return structured stale result without error, got %v", err)
		}
		if res.Deleted || !res.Stale || res.CurrentImpact == nil {
			t.Fatalf("expected stale result with fresh impact, got %+v", res)
		}
		if res.CurrentImpact.DeleteBindingCount != 2 || res.CurrentImpact.ImpactToken == oldPreview.ImpactToken {
			t.Fatalf("expected updated impact with 2 delete bindings and new token, got %+v", res.CurrentImpact)
		}

		if got, err := epSvc.GetEndpoint(ctx, "ep-primary"); err != nil || got == nil {
			t.Fatalf("endpoint must not be deleted on stale preview: got=%+v err=%v", got, err)
		}
		if ov := manager.GetClaudeRoutingOverride(); ov.Mode != "manual_fixed" || ov.EndpointName != "ep-primary" {
			t.Fatalf("global override must remain intact on stale preview, got %+v", ov)
		}
		bindings, _ := modelRoutingSvc.ListBindings(ctx)
		if len(bindings) != 3 {
			t.Fatalf("all 3 bindings must remain intact on stale preview, got %d", len(bindings))
		}

		confirmed, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", res.CurrentImpact.ImpactToken)
		if err != nil || !confirmed.Deleted || confirmed.Stale || confirmed.DeleteBindingCount != 2 || confirmed.RemoveMemberCount != 1 {
			t.Fatalf("expected confirmed delete to succeed with 2 deleted + 1 unbound, got res=%+v err=%v", confirmed, err)
		}
	})
}

// TestApp_DeleteEndpointRecordWithUnbind_MissingFromRuntimeManagerDoesNotRestoreOverride 锁定 P2 修复：
// 端点记录仍在数据库、但运行时管理器中已不存在时，删除提交后不应报错也不得把全局固定恢复到已删除端点。
func TestApp_DeleteEndpointRecordWithUnbind_MissingFromRuntimeManagerDoesNotRestoreOverride(t *testing.T) {
	ctx := context.Background()
	app, _, epSvc, manager, modelRoutingSvc := setupClaudeDeleteTestApp(t)

	preview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-primary")
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}

	// 模拟运行时管理器缺失该端点，但数据库记录与全局固定仍存在
	if err := manager.RemoveEndpoint("ep-primary"); err != nil {
		t.Fatalf("remove endpoint from runtime manager failed: %v", err)
	}

	res, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-primary", preview.ImpactToken)
	if err != nil {
		t.Fatalf("expected delete to succeed when runtime endpoint already absent, got %v", err)
	}
	if !res.Deleted || res.Stale {
		t.Fatalf("unexpected delete result: %+v", res)
	}
	if got, err := epSvc.GetEndpoint(ctx, "ep-primary"); err != nil || got != nil {
		t.Fatalf("expected ep-primary deleted from DB, got %+v err=%v", got, err)
	}
	if ov := manager.GetClaudeRoutingOverride(); ov.Mode != "auto" || ov.EndpointName != "" {
		t.Fatalf("global override must stay auto after DB commit, got %+v", ov)
	}
	bindings, err := modelRoutingSvc.ListBindings(ctx)
	if err != nil || len(bindings) != 1 || bindings[0].Model != "claude-sonnet-4" {
		t.Fatalf("unexpected remaining bindings: %+v err=%v", bindings, err)
	}
}

// TestApp_DeleteUpstreamWithUnbind_DetectsGlobalOverrideChangeWithoutModelBindings 锁定 P2 修复：
// 即使没有任何模型绑定，预览后若该上游被设为全局固定，携带旧预览指纹的确认删除也必须拦截并要求重新确认。
func TestApp_DeleteUpstreamWithUnbind_DetectsGlobalOverrideChangeWithoutModelBindings(t *testing.T) {
	ctx := context.Background()

	t.Run("Codex 无模型绑定账号被并发固定", func(t *testing.T) {
		app, _, poolSvc, _, _, _ := setupCodexDeleteTestApp(t)
		extra, err := poolSvc.CreateAccount(ctx, &store.UpstreamAccountRecord{
			ProviderType:  "api_key",
			AccountName:   "unbound-key",
			CredentialRaw: "sk-unbound",
			Priority:      3,
			Enabled:       true,
			State:         "active",
		})
		if err != nil {
			t.Fatalf("create extra account failed: %v", err)
		}

		oldPreview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(extra.ID)
		if err != nil {
			t.Fatalf("preview failed: %v", err)
		}
		if oldPreview.HasBindings || oldPreview.GlobalOverrideMode != "" || oldPreview.ImpactToken == "" {
			t.Fatalf("expected empty unbound preview with token, got %+v", oldPreview)
		}

		// 预览后并发把该账号设为全局固定
		if _, err := poolSvc.PinAccountSelection(ctx, extra.ID); err != nil {
			t.Fatalf("pin extra account failed: %v", err)
		}

		res, err := app.Accounts().DeleteUpstreamAccountWithUnbind(extra.ID, oldPreview.ImpactToken)
		if err != nil {
			t.Fatalf("expected stale result, got err=%v", err)
		}
		if res.Deleted || !res.Stale || res.CurrentImpact == nil || res.CurrentImpact.GlobalOverrideMode != "pinned" {
			t.Fatalf("expected stale response showing pinned global override, got %+v", res)
		}
		if got, err := poolSvc.GetAccount(ctx, extra.ID); err != nil || got == nil {
			t.Fatalf("account must not be deleted on stale global override: got=%+v err=%v", got, err)
		}

		confirmed, err := app.Accounts().DeleteUpstreamAccountWithUnbind(extra.ID, res.CurrentImpact.ImpactToken)
		if err != nil || !confirmed.Deleted || confirmed.Stale {
			t.Fatalf("expected delete to succeed with refreshed token, got res=%+v err=%v", confirmed, err)
		}
	})

	t.Run("Claude 无模型绑定端点被并发手动固定", func(t *testing.T) {
		app, _, epSvc, manager, _ := setupClaudeDeleteTestApp(t)
		if _, err := epSvc.CreateEndpoint(ctx, &store.EndpointRecord{
			Name:            "ep-unbound",
			URL:             "https://example.com/ep-unbound",
			Token:           "tok-unbound",
			Priority:        3,
			FailoverEnabled: true,
			TimeoutSeconds:  60,
			CostMultiplier:  1.0,
		}); err != nil {
			t.Fatalf("create unbound endpoint failed: %v", err)
		}

		oldPreview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-unbound")
		if err != nil {
			t.Fatalf("preview failed: %v", err)
		}
		if oldPreview.HasBindings || oldPreview.GlobalOverrideMode != "" || oldPreview.ImpactToken == "" {
			t.Fatalf("expected empty unbound preview with token, got %+v", oldPreview)
		}

		manager.SetClaudeRoutingOverride(endpoint.RouteOverrideState{
			Mode:         "manual_fixed",
			EndpointName: "ep-unbound",
		})

		res, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-unbound", oldPreview.ImpactToken)
		if err != nil {
			t.Fatalf("expected stale result, got err=%v", err)
		}
		if res.Deleted || !res.Stale || res.CurrentImpact == nil || res.CurrentImpact.GlobalOverrideMode != "manual_fixed" {
			t.Fatalf("expected stale response showing manual_fixed global override, got %+v", res)
		}
		if got, err := epSvc.GetEndpoint(ctx, "ep-unbound"); err != nil || got == nil {
			t.Fatalf("endpoint must not be deleted on stale global override: got=%+v err=%v", got, err)
		}

		confirmed, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-unbound", res.CurrentImpact.ImpactToken)
		if err != nil || !confirmed.Deleted || confirmed.Stale {
			t.Fatalf("expected delete to succeed with refreshed token, got res=%+v err=%v", confirmed, err)
		}
	})
}

// TestApp_DeleteEndpointRecordWithUnbind_RejectsRecreatedEndpointWithSameName 锁定 P1 修复：
// 预览端点后删除并以同名重建新端点（新 ID），旧预览指纹不得删掉新建的同名端点。
func TestApp_DeleteEndpointRecordWithUnbind_RejectsRecreatedEndpointWithSameName(t *testing.T) {
	ctx := context.Background()
	app, _, epSvc, manager, _ := setupClaudeDeleteTestApp(t)

	original, err := epSvc.CreateEndpoint(ctx, &store.EndpointRecord{
		Name:            "ep-recreate",
		URL:             "https://old.example.com",
		Token:           "tok-old",
		Priority:        3,
		FailoverEnabled: true,
		TimeoutSeconds:  60,
		CostMultiplier:  1.0,
	})
	if err != nil {
		t.Fatalf("create original endpoint failed: %v", err)
	}
	oldPreview, err := app.Endpoints().PreviewEndpointDeleteImpact("ep-recreate")
	if err != nil {
		t.Fatalf("preview original endpoint failed: %v", err)
	}
	if want := fmt.Sprintf("ep-recreate#%d", original.ID); oldPreview.TargetKey != want {
		t.Fatalf("original preview target key = %q, want %q", oldPreview.TargetKey, want)
	}

	// 删除原端点并以同名、不同 URL 重建（生成新记录 ID）
	if err := app.Endpoints().DeleteEndpointRecord("ep-recreate"); err != nil {
		t.Fatalf("delete original endpoint failed: %v", err)
	}
	recreated, err := epSvc.CreateEndpoint(ctx, &store.EndpointRecord{
		Name:            "ep-recreate",
		URL:             "https://new.example.com",
		Token:           "tok-new",
		Priority:        3,
		FailoverEnabled: true,
		TimeoutSeconds:  60,
		CostMultiplier:  1.0,
	})
	if err != nil {
		t.Fatalf("recreate endpoint failed: %v", err)
	}

	// 提交旧指纹必须被拦截，新端点保持完好
	res, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-recreate", oldPreview.ImpactToken)
	if err != nil {
		t.Fatalf("expected stale response without error, got %v", err)
	}
	if res.Deleted || !res.Stale || res.CurrentImpact == nil || res.CurrentImpact.ImpactToken == oldPreview.ImpactToken {
		t.Fatalf("expected stale result with refreshed token for recreated endpoint, got %+v", res)
	}
	if want := fmt.Sprintf("ep-recreate#%d", recreated.ID); res.CurrentImpact.TargetKey != want || res.CurrentImpact.TargetKey == oldPreview.TargetKey {
		t.Fatalf("refreshed preview target key = %q, want %q distinct from %q", res.CurrentImpact.TargetKey, want, oldPreview.TargetKey)
	}
	got, err := epSvc.GetEndpoint(ctx, "ep-recreate")
	if err != nil || got == nil || got.ID != recreated.ID || got.URL != "https://new.example.com" {
		t.Fatalf("recreated endpoint must remain untouched: got=%+v err=%v", got, err)
	}
	if manager.GetEndpointByNameAny("ep-recreate") == nil {
		t.Fatal("recreated endpoint must remain in runtime manager")
	}

	// 使用刷新后的新指纹确认才允许删除
	confirmed, err := app.Endpoints().DeleteEndpointRecordWithUnbind("ep-recreate", res.CurrentImpact.ImpactToken)
	if err != nil || !confirmed.Deleted || confirmed.Stale {
		t.Fatalf("expected delete with refreshed token to succeed, got res=%+v err=%v", confirmed, err)
	}
}

// TestApp_DeleteUpstreamAccountWithUnbind_SerializesWithPinSelection 锁定 P2 修复：
// 删除在等待 SQLite 连接期间，并发调用 PinUpstreamAccountSelection 不得与删除同时返回成功。
func TestApp_DeleteUpstreamAccountWithUnbind_SerializesWithPinSelection(t *testing.T) {
	ctx := context.Background()
	app, db, poolSvc, _, _, _ := setupCodexDeleteTestApp(t)

	target, err := poolSvc.CreateAccount(ctx, &store.UpstreamAccountRecord{
		ProviderType:  "api_key",
		AccountName:   "race-target",
		CredentialRaw: "sk-race",
		Priority:      3,
		Enabled:       true,
		State:         "active",
	})
	if err != nil {
		t.Fatalf("create target account failed: %v", err)
	}
	preview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(target.ID)
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}

	// 占住单连接池，让即将启动的删除流程卡在等待 SQLite 事务连接处
	blockerTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin blocker tx failed: %v", err)
	}

	delDone := make(chan struct {
		res upstream.UpstreamDeleteResult
		err error
	}, 1)
	go func() {
		res, delErr := app.Accounts().DeleteUpstreamAccountWithUnbind(target.ID, preview.ImpactToken)
		delDone <- struct {
			res upstream.UpstreamDeleteResult
			err error
		}{res: res, err: delErr}
	}()

	// 等删除拿到 routingMu 并停在等 DB 连接，然后并发固定同一账号
	time.Sleep(40 * time.Millisecond)
	pinDone := make(chan error, 1)
	go func() {
		_, pinErr := app.Accounts().PinUpstreamAccountSelection(target.ID)
		pinDone <- pinErr
	}()

	// 固定操作必须被 routingMu 挡住，不能在删除进行期间抢先返回成功
	select {
	case pinErr := <-pinDone:
		_ = blockerTx.Rollback()
		t.Fatalf("PinUpstreamAccountSelection should wait for routingMu during delete, finished early with err=%v", pinErr)
	case <-time.After(40 * time.Millisecond):
	}

	// 释放 DB 连接让删除完成
	if err := blockerTx.Rollback(); err != nil {
		t.Fatalf("rollback blocker tx failed: %v", err)
	}

	delOutcome := <-delDone
	pinErr := <-pinDone
	if delOutcome.err != nil || !delOutcome.res.Deleted {
		t.Fatalf("expected delete to finish cleanly, got res=%+v err=%v", delOutcome.res, delOutcome.err)
	}
	if pinErr == nil || !strings.Contains(pinErr.Error(), "不存在") {
		t.Fatalf("expected concurrent pin to fail after account deleted, got err=%v", pinErr)
	}
}

// TestApp_DeleteUpstreamAccountWithUnbind_RejectsStalePreviewWhenRemainingAccountDisabledGlobally 锁定 P2 修复：
// 删除若排在停用更新之后拿到账号状态锁，必须用停用后的状态校验预览指纹。
func TestApp_DeleteUpstreamAccountWithUnbind_RejectsStalePreviewWhenRemainingAccountDisabledGlobally(t *testing.T) {
	ctx := context.Background()
	app, db, poolSvc, codexRouting, acc1ID, acc2ID := setupCodexDeleteTestApp(t)

	// 绑定固定指向 acc2（组内已暂停，但账号池全局启用）
	const model = "gpt-6-a-fixed-acc2"
	if _, err := codexRouting.CreateBinding(ctx, service.CodexModelRouteBindingInput{
		Model:         model,
		AccountIDs:    []int64{acc1ID, acc2ID},
		MemberEnabled: map[int64]bool{acc1ID: true, acc2ID: false},
		RouteMode:     modelrouting.RouteModeManualFixed,
		RouteTargetID: acc2ID,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("create fixed-acc2 binding failed: %v", err)
	}

	oldPreview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(acc1ID)
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	if len(oldPreview.Items) == 0 || oldPreview.Items[0].DisplayName != model || oldPreview.Items[0].RemainingEnabledCount != 1 {
		t.Fatalf("expected one enabled remaining account before update, got %+v", oldPreview.Items)
	}

	// 先让停用操作持有账号状态锁并等待 SQLite，缓存此时仍是停用前的状态。
	wait, release := holdUpstreamDeleteTestConnection(t, db)
	defer release()
	updateDone := make(chan error, 1)
	go func() {
		updateDone <- app.Accounts().UpdateUpstreamAccount(acc2ID, accountapi.CreateUpstreamAccountInput{
			ProviderType: "api_key", AccountName: "backup-key", CredentialRaw: "sk-2", Priority: 2, Enabled: false,
		})
	}()
	wait()
	deleteDone := startUpstreamDeleteTest(app, acc1ID, oldPreview.ImpactToken)
	deadline := time.Now().Add(3 * time.Second)
	for app.upstreams.WriteMutex().TryLock() {
		app.upstreams.WriteMutex().Unlock()
		if time.Now().After(deadline) {
			t.Fatal("delete did not acquire routingMu")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case outcome := <-deleteDone:
		t.Fatalf("delete completed before the account update: %+v", outcome)
	case <-time.After(40 * time.Millisecond):
	}
	release()
	if err := <-updateDone; err != nil {
		t.Fatalf("disable acc2 failed: %v", err)
	}
	outcome := <-deleteDone
	res, err := outcome.result, outcome.err

	if err != nil {
		t.Fatalf("expected stale result without error, got %v", err)
	}
	if res.Deleted || !res.Stale || res.CurrentImpact == nil || res.CurrentImpact.ImpactToken == oldPreview.ImpactToken {
		t.Fatalf("expected stale result after remaining fixed target disabled globally, got %+v", res)
	}
	if items := res.CurrentImpact.Items; len(items) == 0 || items[0].DisplayName != model || items[0].RemainingCount != 1 || items[0].RemainingEnabledCount != 0 {
		t.Fatalf("expected one remaining account and zero enabled after update, got %+v", items)
	}
	if got, err := poolSvc.GetAccount(ctx, acc1ID); err != nil || got == nil {
		t.Fatalf("acc1 must remain intact on stale preview: got=%+v err=%v", got, err)
	}
}

func TestApp_DeleteUpstreamAccountWithUnbind_SerializesWithGroupChanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		swap        bool
		withRouting bool
	}{
		{name: "swap", swap: true, withRouting: true},
		{name: "move", withRouting: true},
		{name: "swap_without_routing", swap: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			app, db, poolSvc, _, _, targetID := setupCodexDeleteTestApp(t)
			if !tc.withRouting {
				app.codexModelRoutingService = nil
			}
			if err := app.Accounts().UpdateUpstreamAccount(targetID, accountapi.CreateUpstreamAccountInput{
				ProviderType: "api_key", AccountName: "backup-key", CredentialRaw: "sk-2", GroupKey: "backup", Priority: 20, Enabled: true,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := poolSvc.EnableAutomaticAccountSelection(ctx); err != nil {
				t.Fatal(err)
			}
			preview, err := app.Accounts().PreviewUpstreamAccountDeleteImpact(targetID)
			if err != nil || preview.GlobalOverrideMode != "" {
				t.Fatalf("expected preview in auto mode, got %+v err=%v", preview, err)
			}

			wait, release := holdUpstreamDeleteTestConnection(t, db)
			defer release()
			changeDone := make(chan error, 1)
			go func() {
				if tc.swap {
					result, err := app.Accounts().SwapUpstreamAccountGroups("backup", "primary")
					if err == nil && !result.Changed {
						err = fmt.Errorf("swap did not change groups")
					}
					changeDone <- err
					return
				}
				result, err := app.Accounts().MoveUpstreamAccountToTier(targetID, "primary")
				if err == nil && !result.Changed {
					err = fmt.Errorf("move did not change group")
				}
				changeDone <- err
			}()
			wait()
			if app.upstreams.WriteMutex().TryLock() {
				app.upstreams.WriteMutex().Unlock()
				t.Fatal("group change must hold routingMu while waiting for SQLite")
			}
			before := db.Stats().WaitCount
			deleteDone := startUpstreamDeleteTest(app, targetID, preview.ImpactToken)
			select {
			case outcome := <-deleteDone:
				t.Fatalf("delete completed before the group change: %+v", outcome)
			case <-time.After(40 * time.Millisecond):
			}
			if db.Stats().WaitCount != before {
				t.Fatal("delete reached SQLite before the group change released routingMu")
			}
			release()
			if err := <-changeDone; err != nil {
				t.Fatal(err)
			}
			outcome := <-deleteDone
			res := outcome.result
			if outcome.err != nil {
				t.Fatalf("delete failed: %v", outcome.err)
			}
			if tc.swap {
				if res.Deleted || !res.Stale || res.CurrentImpact == nil || res.CurrentImpact.GlobalOverrideMode != "pinned" {
					t.Fatalf("swap pinned the target, expected stale impact showing the pin, got %+v", res)
				}
				if got, err := poolSvc.GetAccount(ctx, targetID); err != nil || got == nil {
					t.Fatalf("pinned target must remain intact: got=%+v err=%v", got, err)
				}
			} else if !res.Deleted || res.Stale {
				t.Fatalf("move preserved auto mode, expected deletion with the original token, got %+v", res)
			}
		})
	}
}
