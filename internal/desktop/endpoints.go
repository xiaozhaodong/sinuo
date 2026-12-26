package desktop

import (
	"context"
	"database/sql"
	"time"

	"sinuo/internal/endpoint"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

// setupModelRoutingService 初始化模型路由服务并把其接入端点调度器。
// 开关读取失败时使用全局路由，用户可在恢复后重新开启；
// 已明确开启但绑定数据加载失败时按既有契约返回 422。
func (a *Runtime) setupModelRoutingService(ctx context.Context) {
	db := a.coreDB()
	if db == nil || a.endpointManager == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接或端点管理器 (模型路由)")
		return
	}

	a.modelRoutingStore = store.NewSQLiteModelRoutingStore(db)
	a.modelRoutingService = service.NewModelRoutingService(a.modelRoutingStore)
	a.modelRoutingService.SetEndpointMemberViewer(a.endpointManager.EndpointMemberView)
	a.modelRoutingService.SetScopePruner(a.endpointManager.PruneAutoRetentionScopes)
	a.endpointManager.SetRouteScopePolicy(a.modelRoutingService)
	if a.accountPoolService != nil {
		a.codexModelRoutingService = service.NewCodexModelRoutingService(a.modelRoutingStore, a.accountPoolService.ListAccounts)
	}

	a.upstreams.Bind(a.modelRoutingService, a.codexModelRoutingService)

	claudeInitCtx, claudeCancel := context.WithTimeout(ctx, 30*time.Second)
	claudeErr := a.modelRoutingService.Initialize(claudeInitCtx)
	claudeCancel()
	if claudeErr != nil {
		a.logger.Load().Error("❌ Claude 模型路由初始化失败", "error", claudeErr,
			"model_routing_enabled", a.modelRoutingService.CurrentSnapshot().Enabled())
	}
	if a.codexModelRoutingService != nil {
		codexInitCtx, codexCancel := context.WithTimeout(ctx, 30*time.Second)
		codexErr := a.codexModelRoutingService.Initialize(codexInitCtx)
		codexCancel()
		if codexErr != nil {
			a.logger.Load().Error("❌ Codex 模型路由初始化失败", "error", codexErr,
				"model_routing_enabled", a.codexModelRoutingService.Enabled())
		}
	}
	a.logger.Load().Info("✅ 模型路由服务已加载 (SQLite)",
		"claude_status", a.modelRoutingService.Status(),
		"codex_status", func() string {
			if a.codexModelRoutingService == nil {
				return "unavailable"
			}
			return a.codexModelRoutingService.Status()
		}())
}

// setupEndpointStore 设置端点存储 (v5.0+ SQLite)
func (a *Runtime) setupEndpointStore() {
	db := a.coreDB()
	if db == nil {
		a.logger.Load().Error("❌ 无法获取数据库连接")
		return
	}

	// 创建 EndpointStore
	a.endpointStore = store.NewSQLiteEndpointStore(db)

	// 创建 EndpointService
	a.endpointService = service.NewEndpointService(a.endpointStore, a.endpointManager)

	// 从数据库同步端点到内存
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := a.endpointService.SyncFromDatabase(ctx); err != nil {
		a.logger.Load().Error("❌ 从数据库同步 Claude 端点失败", "error", err)
	} else {
		a.logger.Load().Info("✅ 端点存储已启用 (SQLite)")
	}

	// v8 §14.4：cooldown 持久化（global auth/quota 与 messages）与启动恢复
	a.setupEndpointRuntimeStates(ctx, db)
}

// setupEndpointRuntimeStates 桥接 endpoint_runtime_states：注入持久化钩子并恢复未过期 cooldown。
// scope 判定：auth/quota 型 reason → global（阻断两个 path）；其余软失败 → messages。
// count_tokens 普通 cooldown 保持进程内态（D17），不经过本桥接。
func (a *Runtime) setupEndpointRuntimeStates(ctx context.Context, db *sql.DB) {
	runtimeStateStore := store.NewSQLiteEndpointRuntimeStateStore(db)
	a.endpointRuntimeStateStore = runtimeStateStore

	// 用库内最大 revision 播种发号器：兜底时钟回拨/数据库迁移场景，
	// 保证本进程新发号严格大于全部历史记录，Upsert 不被静默丢弃
	if maxRevision, err := runtimeStateStore.MaxRevision(ctx); err != nil {
		a.logger.Load().Warn("⚠️ 读取端点运行态最大 revision 失败，跳过播种", "error", err)
	} else if maxRevision > 0 {
		endpoint.SeedCooldownRevision(maxRevision)
	}

	// 清理已删除端点留下的运行态（旧版本依赖从未生效的外键级联）；放在播种之后，发号器仍覆盖被清理的 revision
	if pruned, err := runtimeStateStore.PruneOrphans(ctx); err != nil {
		a.logger.Load().Warn("⚠️ 清理残留端点运行态失败", "error", err)
	} else if pruned > 0 {
		a.logger.Load().Info("🧹 已清理已删除端点的残留运行态", "rows", pruned)
	}

	endpointIDByName := func(name string) (int64, bool) {
		record, err := a.endpointStore.Get(context.Background(), name)
		if err != nil || record == nil {
			return 0, false
		}
		return record.ID, true
	}

	a.endpointManager.SetCooldownPersistHook(func(name string, until time.Time, reason string, revision int64) {
		id, ok := endpointIDByName(name)
		if !ok {
			return
		}
		scope := endpoint.CooldownScopeForReason(reason)
		persistCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		untilCopy := until
		if err := runtimeStateStore.Upsert(persistCtx, &store.EndpointRuntimeStateRecord{
			EndpointID:     id,
			Scope:          scope,
			State:          "cooldown",
			CooldownUntil:  &untilCopy,
			CooldownReason: reason,
			Revision:       revision, // Set 侧锁内生成：落库顺序与内存写入顺序一致，旧任务被 Upsert 丢弃
		}); err != nil {
			a.logger.Load().Warn("⚠️ 端点 cooldown 持久化失败", "endpoint", name, "error", err)
		}
	})

	// 启动恢复：仅内存 restore，不回写
	records, err := runtimeStateStore.ListActiveCooldowns(ctx, time.Now())
	if err != nil {
		a.logger.Load().Warn("⚠️ 读取端点运行态失败，跳过 cooldown 恢复", "error", err)
		return
	}
	if len(records) == 0 {
		return
	}
	endpointRecords, err := a.endpointStore.List(ctx)
	if err != nil {
		return
	}
	nameByID := make(map[int64]string, len(endpointRecords))
	for _, record := range endpointRecords {
		nameByID[record.ID] = record.Name
	}
	restored := 0
	for _, record := range records {
		name, ok := nameByID[record.EndpointID]
		if !ok || record.CooldownUntil == nil {
			continue
		}
		a.endpointManager.RestoreEndpointCooldown(name, record.Scope, *record.CooldownUntil, record.CooldownReason)
		restored++
	}
	if restored > 0 {
		a.logger.Load().Info("✅ 已恢复端点持久化 cooldown", "count", restored)
	}
}
