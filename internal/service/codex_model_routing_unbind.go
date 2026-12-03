package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"sinuo/internal/accountauth"
	"sinuo/internal/modelrouting"
	"sinuo/internal/store"
)

type codexUnbindPlan struct {
	impact                   ModelRouteUnbindImpact
	updateGroups             []*store.ModelUpstreamGroupRecord
	deleteGroupIDs           []int64
	deleteAssignmentsByGroup map[int64][]int64
}

func (p *codexUnbindPlan) hasChanges() bool {
	return len(p.updateGroups) > 0 || len(p.deleteGroupIDs) > 0
}

func buildCodexUnbindPlan(accountID int64, settings *store.ModelRoutingSettingsRecord,
	groupRecords []*store.ModelUpstreamGroupRecord, assignmentRecords []*store.ModelRoutingAssignmentRecord,
	accountIndex map[int64]*store.UpstreamAccountRecord) (*codexUnbindPlan, error) {
	plan := &codexUnbindPlan{
		impact: ModelRouteUnbindImpact{
			RoutingEnabled: settings != nil && settings.CodexEnabled,
			Items:          []ModelRouteUnbindItem{},
		},
		deleteAssignmentsByGroup: make(map[int64][]int64),
	}
	if accountID <= 0 {
		return plan, nil
	}

	assignmentsByGroup := make(map[int64][]*store.ModelRoutingAssignmentRecord)
	for _, assignment := range assignmentRecords {
		if assignment != nil && assignment.Family == modelrouting.FamilyCodex {
			assignmentsByGroup[assignment.GroupID] = append(assignmentsByGroup[assignment.GroupID], assignment)
		}
	}

	targetText := formatAccountTarget(accountID)
	for _, group := range groupRecords {
		if group == nil || group.Family != modelrouting.FamilyCodex {
			continue
		}
		states, err := parseCodexMemberStates(group.MembersJSON)
		if err != nil {
			return nil, err
		}
		found := false
		remaining := make([]codexMemberState, 0, len(states))
		for _, member := range states {
			if member.ID == accountID {
				found = true
				continue
			}
			remaining = append(remaining, member)
		}
		if !found {
			continue
		}

		referencing := assignmentsByGroup[group.ID]
		if len(remaining) == 0 {
			plan.deleteGroupIDs = append(plan.deleteGroupIDs, group.ID)
			for _, assignment := range referencing {
				plan.deleteAssignmentsByGroup[group.ID] = append(plan.deleteAssignmentsByGroup[group.ID], assignment.ID)
				plan.impact.Items = append(plan.impact.Items, codexUnbindItem(assignment, ModelRouteUnbindActionDeleteBinding, false, 0, 0))
			}
			continue
		}

		membersJSON, err := json.Marshal(remaining)
		if err != nil {
			return nil, err
		}
		updated := *group
		updated.MembersJSON = string(membersJSON)
		resetToAuto := updated.RouteMode != modelrouting.RouteModeAuto && updated.RouteTarget == targetText
		if resetToAuto {
			updated.RouteMode = modelrouting.RouteModeAuto
			updated.RouteTarget = ""
		}
		updated.RouteRevision = group.RouteRevision + 1
		plan.updateGroups = append(plan.updateGroups, &updated)

		for _, assignment := range referencing {
			kind := codexBindingKind(assignment.ModelName)
			remainingSchedulable := countCodexRemainingSchedulable(remaining, updated.RouteMode, updated.RouteTarget, kind, accountIndex)
			plan.impact.Items = append(plan.impact.Items, codexUnbindItem(assignment, ModelRouteUnbindActionRemoveMember, resetToAuto, len(remaining), remainingSchedulable))
		}
	}

	sortModelRouteUnbindItems(plan.impact.Items)
	return plan, nil
}

func isCodexAccountGloballyAvailable(id int64, bindingKind string, accountIndex map[int64]*store.UpstreamAccountRecord) bool {
	if accountIndex == nil {
		return true
	}
	a := accountIndex[id]
	if a == nil || !a.Enabled || strings.TrimSpace(a.CredentialRaw) == "" || a.State == "disabled_auth" {
		return false
	}
	if bindingKind == modelrouting.BindingKindSearch && !accountauth.IsChatGPTOAuthProvider(a.ProviderType) {
		return false
	}
	return true
}

// countCodexRemainingSchedulable 按删除后的最终组内路由模式与账号池全局可用状态计算剩余可调度账号数：
// - manual_fixed：固定模式允许选中已暂停组内调度的目标账号，但仍受账号池全局启用/凭据/授权约束；
// - auto / manual_preferred：同时要求组内启用（member.Enabled == true）且全局可用。
func countCodexRemainingSchedulable(remaining []codexMemberState, finalMode, finalTarget, bindingKind string, accountIndex map[int64]*store.UpstreamAccountRecord) int {
	if finalMode == modelrouting.RouteModeManualFixed {
		if finalTarget == "" {
			return 0
		}
		for _, member := range remaining {
			if formatAccountTarget(member.ID) == finalTarget {
				if isCodexAccountGloballyAvailable(member.ID, bindingKind, accountIndex) {
					return 1
				}
				return 0
			}
		}
		return 0
	}
	count := 0
	for _, member := range remaining {
		if member.Enabled && isCodexAccountGloballyAvailable(member.ID, bindingKind, accountIndex) {
			count++
		}
	}
	return count
}

// LoadAccountSnapshot 在事务外读取当前账号池只读快照，供预览和单事务解绑核验全局启用状态，
// 避免在已开启 SQLite 事务内再次触发账号缓存建表/读取导致单连接等待。
func (s *CodexModelRoutingService) LoadAccountSnapshot(ctx context.Context) (map[int64]*store.UpstreamAccountRecord, error) {
	if s == nil || s.listAccounts == nil {
		return nil, nil
	}
	accounts, err := s.listAccounts(ctx, true)
	if err != nil {
		return nil, err
	}
	index := make(map[int64]*store.UpstreamAccountRecord, len(accounts))
	for _, a := range accounts {
		if a != nil {
			index[a.ID] = a
		}
	}
	return index, nil
}

func codexUnbindItem(assignment *store.ModelRoutingAssignmentRecord, action string, resetToAuto bool, remaining, remainingEnabled int) ModelRouteUnbindItem {
	kind := codexBindingKind(assignment.ModelName)
	displayName := assignment.ModelName
	if kind == modelrouting.BindingKindSearch {
		displayName = "联网搜索"
	}
	return ModelRouteUnbindItem{
		AssignmentID:     assignment.ID,
		Kind:             kind,
		DisplayName:      displayName,
		Action:           action,
		ResetToAuto:      resetToAuto,
		Remaining:        remaining,
		RemainingEnabled: remainingEnabled,
		Enabled:          assignment.Enabled,
	}
}

// RunInSQLTx 开启或复用 SQLite 事务，便于把 Codex 模型路由解绑和账号删除合并为单事务。
func (s *CodexModelRoutingService) RunInSQLTx(ctx context.Context, fn func(tx *sql.Tx, st store.ModelRoutingStore) error) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("Codex 模型路由服务未初始化")
	}
	if runner, ok := s.store.(store.ModelRoutingSQLTxRunner); ok {
		return runner.RunInSQLTx(ctx, fn)
	}
	return s.store.RunInTx(ctx, func(st store.ModelRoutingStore) error {
		return fn(nil, st)
	})
}

// PreviewAccountUnbind 预览删除指定 Codex 账号对模型路由的影响，不写入数据库。
func (s *CodexModelRoutingService) PreviewAccountUnbind(ctx context.Context, accountID int64) (ModelRouteUnbindImpact, error) {
	if s == nil || s.store == nil || accountID <= 0 {
		return ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.PreviewAccountUnbindLocked(ctx, accountID)
}

// PreviewAccountUnbindLocked 供已持有共享写锁（App.routingMu）的预览流程调用。
func (s *CodexModelRoutingService) PreviewAccountUnbindLocked(ctx context.Context, accountID int64) (ModelRouteUnbindImpact, error) {
	if s == nil || s.store == nil || accountID <= 0 {
		return ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}, nil
	}
	accountIndex, err := s.LoadAccountSnapshot(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	settings, err := s.store.GetSettings(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	groupRecords, err := s.store.ListGroups(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	assignmentRecords, err := s.store.ListAssignments(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	plan, err := buildCodexUnbindPlan(accountID, settings, groupRecords, assignmentRecords, accountIndex)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	return plan.impact, nil
}

// PrepareUnbindAccountInTxLocked 在已有写锁与 SQLite 事务内校验预览指纹（若提供 checkImpact）并执行解绑写入，
// 但不发布内存快照；调用方在事务提交成功后必须调用返回的 Publish()。
// accountIndex 应由调用方在开启事务前通过 LoadAccountSnapshot 读取。
func (s *CodexModelRoutingService) PrepareUnbindAccountInTxLocked(ctx context.Context, st store.ModelRoutingStore, accountID int64,
	accountIndex map[int64]*store.UpstreamAccountRecord,
	checkImpact func(ModelRouteUnbindImpact) error) (PreparedModelRouteUnbind, error) {
	if s == nil || s.store == nil || accountID <= 0 {
		impact := ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}
		if checkImpact != nil {
			if err := checkImpact(impact); err != nil {
				return PreparedModelRouteUnbind{}, err
			}
		}
		return PreparedModelRouteUnbind{Impact: impact, Publish: func() {}}, nil
	}
	if st == nil {
		st = s.store
	}

	settings, err := st.GetSettings(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	if settings == nil {
		return PreparedModelRouteUnbind{}, fmt.Errorf("模型路由设置行不存在")
	}
	groupRecords, err := st.ListGroups(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	assignmentRecords, err := st.ListAssignments(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	plan, err := buildCodexUnbindPlan(accountID, settings, groupRecords, assignmentRecords, accountIndex)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	if checkImpact != nil {
		if err := checkImpact(plan.impact); err != nil {
			return PreparedModelRouteUnbind{}, err
		}
	}
	if !plan.hasChanges() {
		return PreparedModelRouteUnbind{
			Impact:  plan.impact,
			Changed: false,
			Publish: func() { s.ClearNegativeHits(accountID) },
		}, nil
	}

	for _, groupID := range plan.deleteGroupIDs {
		for _, assignmentID := range plan.deleteAssignmentsByGroup[groupID] {
			if err := st.DeleteAssignment(ctx, assignmentID); err != nil {
				return PreparedModelRouteUnbind{}, err
			}
		}
		if err := st.DeleteGroup(ctx, groupID); err != nil {
			return PreparedModelRouteUnbind{}, err
		}
	}
	for _, updated := range plan.updateGroups {
		if err := st.UpdateGroup(ctx, updated); err != nil {
			return PreparedModelRouteUnbind{}, err
		}
	}

	snap, err := loadCodexSnapshotWithSettings(ctx, st, settings)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}

	return PreparedModelRouteUnbind{
		Impact:  plan.impact,
		Changed: true,
		Publish: func() {
			s.publishSnapshot(snap, ModelRoutingStatusReady)
			s.ClearNegativeHits(accountID)
		},
	}, nil
}

// UnbindAccount 在单事务内解除指定账号在 Codex 模型路由中的所有绑定并发布新快照。
func (s *CodexModelRoutingService) UnbindAccount(ctx context.Context, accountID int64) (ModelRouteUnbindImpact, error) {
	if s == nil || s.store == nil || accountID <= 0 {
		return ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.UnbindAccountLocked(ctx, accountID)
}

// UnbindAccountLocked 供已持有共享写锁（如 App.routingMu）的账号删除流程调用，避免重复加锁死锁。
func (s *CodexModelRoutingService) UnbindAccountLocked(ctx context.Context, accountID int64) (ModelRouteUnbindImpact, error) {
	if s == nil || s.store == nil || accountID <= 0 {
		return ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}, nil
	}
	accountIndex, err := s.LoadAccountSnapshot(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	var prepared PreparedModelRouteUnbind
	err = s.RunInSQLTx(ctx, func(_ *sql.Tx, st store.ModelRoutingStore) error {
		var prepErr error
		prepared, prepErr = s.PrepareUnbindAccountInTxLocked(ctx, st, accountID, accountIndex, nil)
		return prepErr
	})
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	if prepared.Publish != nil {
		prepared.Publish()
	}
	return prepared.Impact, nil
}
