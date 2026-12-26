package account

import (
	"context"
	"fmt"
	"strings"
	"time"

	timezonepolicy "sinuo/internal/timezone"
)

// GetLatestAccountScheduleSnapshot 获取最近一次账号池调度快照
func (api API) GetLatestAccountScheduleSnapshot() (LatestAccountScheduleSnapshotInfo, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return LatestAccountScheduleSnapshotInfo{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	snapshot, err := d.Service.GetLatestAccountScheduleSnapshot(ctx)
	if err != nil {
		return LatestAccountScheduleSnapshotInfo{}, fmt.Errorf("获取最近一次调度快照失败: %w", err)
	}
	if snapshot == nil {
		return LatestAccountScheduleSnapshotInfo{HasSnapshot: false}, nil
	}

	out := LatestAccountScheduleSnapshotInfo{
		HasSnapshot:             true,
		RequestID:               snapshot.RequestID,
		CapturedAt:              timezonepolicy.FormatAPI(snapshot.CapturedAt),
		UpdatedAt:               timezonepolicy.FormatAPI(snapshot.UpdatedAt),
		RequestPath:             snapshot.RequestPath,
		SelectedPriority:        snapshot.SelectedPriority,
		SelectedTierIndex:       snapshot.SelectedTierIndex,
		SelectedTierLabel:       snapshot.SelectedTierLabel,
		DegradedToLowerPriority: snapshot.DegradedToLowerPriority,
		SelectedAccountID:       snapshot.SelectedAccountID,
		SelectedAccountName:     snapshot.SelectedAccountName,
		FinalOutcome:            snapshot.FinalOutcome,
		FinalError:              snapshot.FinalError,
		Summary:                 snapshot.Summary,
		RequestModel:            snapshot.RequestModel,
		ModelRoutingFamily:      snapshot.ModelRoutingFamily,
		ModelRoutingVersion:     snapshot.ModelRoutingVersion,
		RouteScopeKind:          snapshot.RouteScopeKind,
		RouteScopeGroupID:       snapshot.RouteScopeGroupID,
		RouteScopeGroupName:     snapshot.RouteScopeGroupName,
		RouteMode:               snapshot.RouteMode,
		RouteTargetAccountID:    snapshot.RouteTargetAccountID,
		Candidates:              make([]AccountScheduleCandidateDecisionInfo, 0, len(snapshot.Candidates)),
	}
	for _, candidate := range snapshot.Candidates {
		out.Candidates = append(out.Candidates, AccountScheduleCandidateDecisionInfo{
			AccountID:               candidate.AccountID,
			AccountName:             candidate.AccountName,
			ProviderType:            candidate.ProviderType,
			Priority:                candidate.Priority,
			TierIndex:               candidate.TierIndex,
			TierLabel:               candidate.TierLabel,
			QuotaStatus:             candidate.QuotaStatus,
			EffectiveQuotaRemaining: candidate.EffectiveQuotaRemaining,
			FailCount:               candidate.FailCount,
			LastSuccessAt:           timezonepolicy.FormatOptionalAPI(candidate.LastSuccessAt),
			Decision:                candidate.Decision,
			Reason:                  candidate.Reason,
			ReasonDetail:            candidate.ReasonDetail,
			RuntimeOutcome:          candidate.RuntimeOutcome,
			RuntimeError:            candidate.RuntimeError,
		})
	}
	return out, nil
}

// MoveUpstreamAccountToTier 将账号切到主组/备组。
func (api API) MoveUpstreamAccountToTier(id int64, targetTier string) (MoveUpstreamAccountToTierResult, error) {
	d := api.snapshot()

	if d.Service == nil {
		return MoveUpstreamAccountToTierResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	targetTierIndex := 0
	switch strings.TrimSpace(strings.ToLower(targetTier)) {
	case "backup":
		targetTierIndex = 1
	case "cold":
		targetTierIndex = 2
	case "", "primary":
		targetTierIndex = 0
	default:
		return MoveUpstreamAccountToTierResult{}, fmt.Errorf("不支持的目标层级: %s", targetTier)
	}

	mu := d.Coordinator.WriteMutex()
	mu.Lock()
	defer mu.Unlock()

	changed, err := d.Service.MoveAccountToTier(ctx, id, targetTierIndex)
	if err != nil {
		return MoveUpstreamAccountToTierResult{}, fmt.Errorf("切换账号层级失败: %w", err)
	}

	message := "账号层级未发生变化"
	if changed {
		if targetTierIndex == 0 {
			message = "账号已设为主组目标账号，系统将按当前可调度状态优先使用；若暂时不可调度，恢复后会自动回切"
		} else if targetTierIndex == 2 {
			message = "账号已设为冷备目标账号，系统会在主组和备组都不可用时再使用该层"
		} else {
			message = "账号已设为备组目标账号，系统将按当前可调度状态优先使用；若暂时不可调度，恢复后会自动回切"
		}
	}
	return MoveUpstreamAccountToTierResult{
		Success: true,
		Changed: changed,
		Message: message,
	}, nil
}

func accountGroupLabelForDisplay(groupKey string) string {
	switch strings.TrimSpace(strings.ToLower(groupKey)) {
	case "primary":
		return "主组"
	case "backup":
		return "备组"
	case "cold":
		return "冷备"
	default:
		return "未知组"
	}
}

// SwapUpstreamAccountGroups 调度编排中的整组交换。
func (api API) SwapUpstreamAccountGroups(sourceGroup, targetGroup string) (SwapUpstreamAccountGroupsResult, error) {
	d := api.snapshot()

	if d.Service == nil {
		return SwapUpstreamAccountGroupsResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mu := d.Coordinator.WriteMutex()
	mu.Lock()
	defer mu.Unlock()

	changed, err := d.Service.SwapAccountGroups(ctx, sourceGroup, targetGroup)
	if err != nil {
		return SwapUpstreamAccountGroupsResult{}, fmt.Errorf("整组交换失败: %w", err)
	}

	message := "分组未发生变化"
	if changed {
		message = fmt.Sprintf("已完成%s与%s的整组交换", accountGroupLabelForDisplay(sourceGroup), accountGroupLabelForDisplay(targetGroup))
	}

	return SwapUpstreamAccountGroupsResult{
		Success: true,
		Changed: changed,
		Message: message,
	}, nil
}

// SetGroupActiveAccount 设置某个组的首选活跃账号，仅在该组被命中时优先生效。
func (api API) SetGroupActiveAccount(groupKey string, id int64) (SetGroupActiveAccountResult, error) {
	d, release := api.read()
	defer release()

	if d.Service == nil {
		return SetGroupActiveAccountResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	changed, err := d.Service.SetGroupActiveAccount(ctx, groupKey, id)
	if err != nil {
		return SetGroupActiveAccountResult{}, fmt.Errorf("设置组内首选账号失败: %w", err)
	}

	message := "当前组首选账号未发生变化"
	if changed {
		message = fmt.Sprintf("已将%s的首选账号设置为指定账号，仅在该组被命中时优先生效", accountGroupLabelForDisplay(groupKey))
	}

	return SetGroupActiveAccountResult{
		Success: true,
		Changed: changed,
		Message: message,
	}, nil
}

// PinUpstreamAccountSelection 固定具体账号，直到其严格不可用。
func (api API) PinUpstreamAccountSelection(id int64) (PinUpstreamAccountSelectionResult, error) {
	d := api.snapshot()

	if d.Service == nil {
		return PinUpstreamAccountSelectionResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 与账号删除及模型路由共用协调器的写锁，消除「并发固定 ↔ 删除」窗口。
	mu := d.Coordinator.WriteMutex()
	mu.Lock()
	defer mu.Unlock()

	changed, err := d.Service.PinAccountSelection(ctx, id)
	if err != nil {
		return PinUpstreamAccountSelectionResult{}, fmt.Errorf("固定账号失败: %w", err)
	}

	message := "账号固定目标未发生变化"
	if changed {
		message = "账号已固定为当前请求目标；仅在该账号严格不可用时才会自动切走"
	}

	return PinUpstreamAccountSelectionResult{
		Success: true,
		Changed: changed,
		Message: message,
	}, nil
}

// EnableAutomaticAccountSelection 清除全局固定账号，恢复按编排自动调度。
func (api API) EnableAutomaticAccountSelection() (EnableAutomaticAccountSelectionResult, error) {
	d := api.snapshot()

	if d.Service == nil {
		return EnableAutomaticAccountSelectionResult{}, fmt.Errorf("账号池服务未启用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mu := d.Coordinator.WriteMutex()
	mu.Lock()
	defer mu.Unlock()

	changed, err := d.Service.EnableAutomaticAccountSelection(ctx)
	if err != nil {
		return EnableAutomaticAccountSelectionResult{}, fmt.Errorf("启用编排失败: %w", err)
	}

	message := "当前已处于按编排自动调度"
	if changed {
		message = "已启用编排自动调度，后续请求将按当前编排规则选择账号"
	}

	return EnableAutomaticAccountSelectionResult{
		Success: true,
		Changed: changed,
		Message: message,
	}, nil
}
