package upstream

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"sinuo/internal/endpoint"
	"sinuo/internal/service"
	"sinuo/internal/store"
)

// Endpoints 在应用读锁内取得，删除与预览只使用本次操作的依赖。
type Endpoints struct {
	Coordinator           *Coordinator
	Service               *service.EndpointService
	Manager               *endpoint.Manager
	Routing               *service.ModelRoutingService
	Logger                *slog.Logger
	ClearOverrideLocked   func() error
	RestoreOverrideLocked func(endpoint.RouteOverrideState) error
	RemoveCooldown        func(string)
	SyncMultipliers       func(context.Context) error
	RoutingChanged        func()
}

func claudeDeleteTargetKey(name string, id int64) string {
	return fmt.Sprintf("%s#%d", strings.TrimSpace(name), id)
}

// PreviewEndpointDeleteImpact 预览删除端点对 Claude 模型路由及全局手动路由的影响。
func (a Endpoints) PreviewEndpointDeleteImpact(name string) (UpstreamDeleteImpactInfo, error) {
	endpointService := a.Service
	manager := a.Manager
	modelRoutingSvc := a.Routing

	if endpointService == nil {
		return UpstreamDeleteImpactInfo{}, fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a.Coordinator.writeMu.Lock()
	defer a.Coordinator.writeMu.Unlock()

	existing, err := endpointService.GetEndpoint(ctx, name)
	if err != nil {
		return UpstreamDeleteImpactInfo{}, fmt.Errorf("查询端点失败: %w", err)
	}
	if existing == nil {
		return UpstreamDeleteImpactInfo{}, fmt.Errorf("端点 '%s' 不存在", name)
	}

	var impact service.ModelRouteUnbindImpact
	if modelRoutingSvc != nil {
		impact, err = modelRoutingSvc.PreviewEndpointUnbindLocked(ctx, name)
		if err != nil {
			return UpstreamDeleteImpactInfo{}, fmt.Errorf("检查模型路由端点引用失败: %w", err)
		}
	}

	globalOverrideMode := ""
	if manager != nil {
		override := manager.GetClaudeRoutingOverride()
		if override.EndpointName == name && override.Mode != "auto" {
			globalOverrideMode = override.Mode
		}
	}
	return buildUpstreamDeleteImpactInfo("claude", claudeDeleteTargetKey(name, existing.ID), impact, globalOverrideMode), nil
}

// DeleteEndpointRecord 删除端点（存在模型路由引用时拒绝，保持向后兼容）
func (a Endpoints) DeleteEndpointRecord(name string) error {
	_, err := a.deleteEndpointRecord(name, false, "")
	return err
}

// DeleteEndpointRecordWithUnbind 校验预览指纹后，在同一 SQLite 事务内解除 Claude 模型路由绑定并删除端点。
// 若预览后影响清单已变化，不执行任何写入，返回 Stale=true 及最新影响清单供用户再次确认。
func (a Endpoints) DeleteEndpointRecordWithUnbind(name string, expectedImpactToken string) (UpstreamDeleteResult, error) {
	return a.deleteEndpointRecord(name, true, expectedImpactToken)
}

func (a Endpoints) deleteEndpointRecord(name string, unbindRoutes bool, expectedImpactToken string) (UpstreamDeleteResult, error) {
	endpointService := a.Service
	manager := a.Manager
	modelRoutingSvc := a.Routing

	if endpointService == nil {
		return UpstreamDeleteResult{}, fmt.Errorf("端点存储服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		impact         service.ModelRouteUnbindImpact
		routingMutated bool
		staleResult    *UpstreamDeleteImpactInfo
	)

	// v8 §11.2 规则 6：与 SetClaudeRoutingOverride 共用 routingMu 串行化，
	// 消除「检查存在 → 删除 → 写入 fixed」竞态。序列：
	// 1) 若开启 unbindRoutes，先校验端点存在与预览指纹，避免在影响已变化时误动全局 override；
	// 2) override 指向该端点时先持久化清回 Auto（失败即中止删除，无任何丢失）；
	// 3) 在同一个 SQLite 事务内完成模型路由解绑（并再次校验指纹）+ 端点与运行态删除；
	//    任一步失败则整体回滚且不发布路由快照，并补偿性恢复原 override。
	deleteErr := func() error {
		a.Coordinator.writeMu.Lock()
		defer a.Coordinator.writeMu.Unlock()

		globalOverrideMode := ""
		if manager != nil {
			override := manager.GetClaudeRoutingOverride()
			if override.EndpointName == name && override.Mode != "auto" {
				globalOverrideMode = override.Mode
			}
		}

		expectedToken := strings.TrimSpace(expectedImpactToken)
		if unbindRoutes {
			existing, err := endpointService.GetEndpoint(ctx, name)
			if err != nil {
				return fmt.Errorf("查询端点失败: %w", err)
			}
			if existing == nil {
				return fmt.Errorf("端点 '%s' 不存在", name)
			}

			// 快速预检指纹：影响已变化时直接返回最新清单，无需触发全局 override 变更或 pending gate。
			var preImpact service.ModelRouteUnbindImpact
			if modelRoutingSvc != nil {
				preImpact, err = modelRoutingSvc.PreviewEndpointUnbindLocked(ctx, name)
				if err != nil {
					return fmt.Errorf("检查模型路由端点引用失败: %w", err)
				}
			}
			preInfo := buildUpstreamDeleteImpactInfo("claude", claudeDeleteTargetKey(name, existing.ID), preImpact, globalOverrideMode)
			if expectedToken == "" || preInfo.ImpactToken != expectedToken {
				staleResult = &preInfo
				return nil
			}
		} else if modelRoutingSvc != nil {
			models, refErr := modelRoutingSvc.ModelsUsingEndpoint(ctx, name)
			if refErr != nil {
				return fmt.Errorf("检查模型路由端点引用失败: %w", refErr)
			}
			if len(models) > 0 {
				return fmt.Errorf("端点 '%s' 仍被模型 %s 使用，请先在模型路由中取消选择", name, strings.Join(models, "、"))
			}
		}

		var clearedOverride *endpoint.RouteOverrideState
		if manager != nil {
			override := manager.GetClaudeRoutingOverride()
			if override.EndpointName == name && override.Mode != "auto" {
				if err := a.ClearOverrideLocked(); err != nil {
					return fmt.Errorf("清除手动路由目标失败，已中止删除: %w", err)
				}
				clearedOverride = &override
				if a.Logger != nil {
					a.Logger.Info("🔀 已清除手动路由目标端点，恢复自动路由", "name", name, "mode", override.Mode)
				}
			}
		}

		restoreOverride := func() {
			if clearedOverride != nil && manager != nil {
				if restoreErr := a.RestoreOverrideLocked(*clearedOverride); restoreErr != nil {
					if a.Logger != nil {
						a.Logger.Warn("⚠️ 删除失败后恢复手动路由失败，当前保持自动路由",
							"name", name, "error", restoreErr)
					}
				}
			}
		}

		if unbindRoutes && modelRoutingSvc != nil {
			var (
				txRoutingStore store.ModelRoutingStore
				prepared       service.PreparedModelRouteUnbind
				dbCommitted    bool
			)
			runInTx := func(txCtx context.Context, fn func(tx *sql.Tx) error) error {
				return modelRoutingSvc.RunInSQLTx(txCtx, func(tx *sql.Tx, st store.ModelRoutingStore) error {
					txRoutingStore = st
					return fn(tx)
				})
			}
			beforeDeleteInTx := func(tx *sql.Tx) error {
				txExisting, getErr := endpointService.GetEndpointWithTx(ctx, tx, name)
				if getErr != nil {
					return fmt.Errorf("查询端点失败: %w", getErr)
				}
				if txExisting == nil {
					return fmt.Errorf("端点 '%s' 不存在", name)
				}
				txTargetKey := claudeDeleteTargetKey(name, txExisting.ID)

				var prepErr error
				prepared, prepErr = modelRoutingSvc.PrepareUnbindEndpointInTxLocked(ctx, txRoutingStore, name, func(current service.ModelRouteUnbindImpact) error {
					freshInfo := buildUpstreamDeleteImpactInfo("claude", txTargetKey, current, globalOverrideMode)
					if expectedToken == "" || freshInfo.ImpactToken != expectedToken {
						return &upstreamDeleteImpactStaleError{current: freshInfo}
					}
					return nil
				})
				if prepErr != nil {
					var staleErr *upstreamDeleteImpactStaleError
					if errors.As(prepErr, &staleErr) {
						return prepErr
					}
					return fmt.Errorf("解除模型路由绑定失败: %w", prepErr)
				}
				return nil
			}
			afterCommit := func() {
				dbCommitted = true
				if prepared.Publish != nil {
					prepared.Publish()
				}
				impact = prepared.Impact
				routingMutated = prepared.Changed
			}

			if err := endpointService.DeleteEndpointWithTx(ctx, name, runInTx, beforeDeleteInTx, afterCommit); err != nil {
				// 仅在数据库事务未提交时恢复原全局覆盖；已提交则不得把全局固定恢复到已删除端点。
				if !dbCommitted {
					restoreOverride()
				}
				var staleErr *upstreamDeleteImpactStaleError
				if errors.As(err, &staleErr) {
					fresh := staleErr.current
					staleResult = &fresh
					return nil
				}
				return fmt.Errorf("删除端点失败: %w", err)
			}
		} else {
			dbCommitted := false
			if err := endpointService.DeleteEndpointWithTx(ctx, name, nil, nil, func() { dbCommitted = true }); err != nil {
				if !dbCommitted {
					restoreOverride()
				}
				return fmt.Errorf("删除端点失败: %w", err)
			}
		}

		if a.Logger != nil {
			a.Logger.Info("✅ 端点已删除", "name", name)
		}

		// 删除成功：按名清理孤儿 pending 标记（同名重建端点不继承旧标记）
		a.RemoveCooldown(name)
		return nil
	}()

	if routingMutated {
		a.RoutingChanged()
	}
	if deleteErr != nil {
		return UpstreamDeleteResult{}, deleteErr
	}
	if staleResult != nil {
		return UpstreamDeleteResult{
			Deleted:       false,
			Stale:         true,
			CurrentImpact: staleResult,
		}, nil
	}
	if err := a.SyncMultipliers(ctx); err != nil {
		return UpstreamDeleteResult{}, err
	}
	return buildUpstreamDeleteResult(impact), nil
}
