package upstream

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"sinuo/internal/service"
	"sinuo/internal/store"
)

// Accounts 在应用读锁内取得，删除与预览只使用本次操作的依赖。
type Accounts struct {
	Coordinator     *Coordinator
	Service         *service.AccountPoolService
	Routing         *service.CodexModelRoutingService
	SyncMultipliers func(context.Context) error
	RoutingChanged  func()
}

// PreviewUpstreamAccountDeleteImpact 预览删除账号对 Codex 模型路由及全局固定状态的影响。
func (a Accounts) PreviewUpstreamAccountDeleteImpact(id int64) (UpstreamDeleteImpactInfo, error) {
	accountPoolSvc := a.Service
	codexRoutingSvc := a.Routing

	if accountPoolSvc == nil {
		return UpstreamDeleteImpactInfo{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a.Coordinator.writeMu.Lock()
	defer a.Coordinator.writeMu.Unlock()

	var impact service.ModelRouteUnbindImpact
	if codexRoutingSvc != nil {
		var err error
		impact, err = codexRoutingSvc.PreviewAccountUnbindLocked(ctx, id)
		if err != nil {
			return UpstreamDeleteImpactInfo{}, fmt.Errorf("检查 Codex 模型路由账号引用失败: %w", err)
		}
	}

	globalOverrideMode := ""
	if activeID, pinned, err := accountPoolSvc.GetActiveSelectionAccountID(ctx); err == nil && pinned && activeID == id {
		globalOverrideMode = "pinned"
	}
	return buildUpstreamDeleteImpactInfo("codex", strconv.FormatInt(id, 10), impact, globalOverrideMode), nil
}

// DeleteUpstreamAccount 删除账号（存在模型路由引用时拒绝，保持向后兼容）
func (a Accounts) DeleteUpstreamAccount(id int64) error {
	_, err := a.deleteUpstreamAccount(id, false, "")
	return err
}

// DeleteUpstreamAccountWithUnbind 校验预览指纹后，在同一 SQLite 事务内解除 Codex 模型路由绑定并删除账号。
// 若预览后影响清单已变化，不执行任何写入，返回 Stale=true 及最新影响清单供用户再次确认。
func (a Accounts) DeleteUpstreamAccountWithUnbind(id int64, expectedImpactToken string) (UpstreamDeleteResult, error) {
	return a.deleteUpstreamAccount(id, true, expectedImpactToken)
}

func (a Accounts) deleteUpstreamAccount(id int64, unbindRoutes bool, expectedImpactToken string) (UpstreamDeleteResult, error) {
	accountPoolSvc := a.Service
	codexRoutingSvc := a.Routing

	if accountPoolSvc == nil {
		return UpstreamDeleteResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		impact         service.ModelRouteUnbindImpact
		routingMutated bool
	)
	deleteErr := func() error {
		a.Coordinator.writeMu.Lock()
		defer a.Coordinator.writeMu.Unlock()

		if unbindRoutes {
			globalOverrideMode := ""
			targetKey := strconv.FormatInt(id, 10)
			expectedToken := strings.TrimSpace(expectedImpactToken)
			checkImpact := func(current service.ModelRouteUnbindImpact) error {
				freshInfo := buildUpstreamDeleteImpactInfo("codex", targetKey, current, globalOverrideMode)
				if expectedToken == "" || freshInfo.ImpactToken != expectedToken {
					return &upstreamDeleteImpactStaleError{current: freshInfo}
				}
				return nil
			}
			var accountIndex map[int64]*store.UpstreamAccountRecord
			beforeTxLocked := func() error {
				activeID, pinned, err := accountPoolSvc.GetActiveSelectionAccountID(ctx)
				if err != nil {
					return fmt.Errorf("读取全局固定账号失败: %w", err)
				}
				if pinned && activeID == id {
					globalOverrideMode = "pinned"
				}
				if codexRoutingSvc == nil {
					return checkImpact(service.ModelRouteUnbindImpact{})
				}
				accountIndex, err = codexRoutingSvc.LoadAccountSnapshot(ctx)
				if err != nil {
					return fmt.Errorf("读取账号池状态失败: %w", err)
				}
				return nil
			}
			var (
				runInTx          func(context.Context, func(*sql.Tx) error) error
				beforeDeleteInTx func(*sql.Tx) error
				prepared         service.PreparedModelRouteUnbind
			)
			if codexRoutingSvc != nil {
				var txRoutingStore store.ModelRoutingStore
				runInTx = func(txCtx context.Context, fn func(tx *sql.Tx) error) error {
					return codexRoutingSvc.RunInSQLTx(txCtx, func(tx *sql.Tx, st store.ModelRoutingStore) error {
						txRoutingStore = st
						return fn(tx)
					})
				}
				beforeDeleteInTx = func(_ *sql.Tx) error {
					var prepErr error
					prepared, prepErr = codexRoutingSvc.PrepareUnbindAccountInTxLocked(ctx, txRoutingStore, id, accountIndex, checkImpact)
					if prepErr != nil {
						return fmt.Errorf("解除 Codex 模型路由绑定失败: %w", prepErr)
					}
					return nil
				}
			}
			if err := accountPoolSvc.DeleteAccountWithTx(ctx, id, beforeTxLocked, runInTx, beforeDeleteInTx, nil); err != nil {
				return err
			}
			// 仅在单事务提交且账号移除成功后发布内存路由快照。
			if prepared.Publish != nil {
				prepared.Publish()
			}
			impact = prepared.Impact
			routingMutated = prepared.Changed
		} else {
			var modelsUsing func(context.Context, int64) ([]string, error)
			if codexRoutingSvc != nil {
				modelsUsing = codexRoutingSvc.ModelsUsingAccount
			}
			if err := accountPoolSvc.DeleteAccountWithModelGuard(ctx, id, modelsUsing); err != nil {
				return err
			}
			if codexRoutingSvc != nil {
				codexRoutingSvc.ClearNegativeHits(id)
			}
		}
		return nil
	}()

	// 必须在释放 a.Coordinator.writeMu 后广播：RoutingChanged 会重新读取绑定并获取同一把锁。
	if routingMutated {
		a.RoutingChanged()
	}
	var staleErr *upstreamDeleteImpactStaleError
	if errors.As(deleteErr, &staleErr) {
		return UpstreamDeleteResult{
			Deleted:       false,
			Stale:         true,
			CurrentImpact: &staleErr.current,
		}, nil
	}
	if deleteErr != nil {
		return UpstreamDeleteResult{}, deleteErr
	}
	if err := a.SyncMultipliers(ctx); err != nil {
		return UpstreamDeleteResult{}, err
	}
	return buildUpstreamDeleteResult(impact), nil
}
