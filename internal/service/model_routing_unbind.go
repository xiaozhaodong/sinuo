package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"sinuo/internal/endpoint"
	"sinuo/internal/modelrouting"
	"sinuo/internal/store"
)

const (
	// ModelRouteUnbindActionRemoveMember 表示移出被删上游后仍有其他上游，保留该模型映射。
	ModelRouteUnbindActionRemoveMember = "remove_member"
	// ModelRouteUnbindActionDeleteBinding 表示被删上游是唯一成员，需连同模型映射一并删除。
	ModelRouteUnbindActionDeleteBinding = "delete_binding"
)

// ModelRouteUnbindItem 描述删除某个上游时，单条受影响模型映射的处理方式。
type ModelRouteUnbindItem struct {
	AssignmentID     int64  `json:"assignment_id"`
	Kind             string `json:"kind"`
	DisplayName      string `json:"display_name"`
	Action           string `json:"action"`
	ResetToAuto      bool   `json:"reset_to_auto"`
	Remaining        int    `json:"remaining_member_count"`
	RemainingEnabled int    `json:"remaining_enabled_member_count"`
	Enabled          bool   `json:"enabled"`
}

// ModelRouteUnbindImpact 描述删除上游前后的模型路由受影响摘要。
type ModelRouteUnbindImpact struct {
	RoutingEnabled bool                   `json:"routing_enabled"`
	Items          []ModelRouteUnbindItem `json:"items"`
}

// PreparedModelRouteUnbind 表示已在 SQLite 事务内写入（尚未 commit）的模型路由解绑结果。
// 仅在事务成功提交后调用 Publish 发布内存快照；事务回滚时不得调用，内存运行态保持原状。
type PreparedModelRouteUnbind struct {
	Impact  ModelRouteUnbindImpact
	Changed bool
	Publish func()
}

// ComputeUpstreamDeleteImpactToken 为一次删除预览生成确定性指纹，
// 供提交时在写锁与事务内核验影响清单未发生变化，避免多删并发新增的模型映射。
func ComputeUpstreamDeleteImpactToken(family, target string, impact ModelRouteUnbindImpact, globalOverrideMode string) string {
	items := append([]ModelRouteUnbindItem(nil), impact.Items...)
	sortModelRouteUnbindItems(items)

	var b strings.Builder
	b.WriteString("v1|")
	b.WriteString(strings.TrimSpace(family))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(target))
	b.WriteByte('|')
	b.WriteString(strconv.FormatBool(impact.RoutingEnabled))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(globalOverrideMode))
	for _, item := range items {
		b.WriteByte('\n')
		b.WriteString(strconv.FormatInt(item.AssignmentID, 10))
		b.WriteByte('|')
		b.WriteString(item.Kind)
		b.WriteByte('|')
		b.WriteString(item.DisplayName)
		b.WriteByte('|')
		b.WriteString(item.Action)
		b.WriteByte('|')
		b.WriteString(strconv.FormatBool(item.ResetToAuto))
		b.WriteByte('|')
		b.WriteString(strconv.Itoa(item.Remaining))
		b.WriteByte('|')
		b.WriteString(strconv.Itoa(item.RemainingEnabled))
		b.WriteByte('|')
		b.WriteString(strconv.FormatBool(item.Enabled))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func sortModelRouteUnbindItems(items []ModelRouteUnbindItem) {
	sort.Slice(items, func(i, j int) bool {
		iSpecial := items[i].Kind != "" && items[i].Kind != modelrouting.BindingKindModel
		jSpecial := items[j].Kind != "" && items[j].Kind != modelrouting.BindingKindModel
		if iSpecial != jSpecial {
			return iSpecial
		}
		li := modelrouting.NormalizeModelName(items[i].DisplayName)
		lj := modelrouting.NormalizeModelName(items[j].DisplayName)
		if li != lj {
			return li < lj
		}
		return items[i].AssignmentID < items[j].AssignmentID
	})
}

type claudeUnbindPlan struct {
	impact                   ModelRouteUnbindImpact
	updateGroups             []*store.ModelUpstreamGroupRecord
	deleteGroupIDs           []int64
	deleteAssignmentsByGroup map[int64][]int64
}

func (p *claudeUnbindPlan) hasChanges() bool {
	return len(p.updateGroups) > 0 || len(p.deleteGroupIDs) > 0
}

func buildClaudeUnbindPlan(name string, settings *store.ModelRoutingSettingsRecord,
	groupRecords []*store.ModelUpstreamGroupRecord, assignmentRecords []*store.ModelRoutingAssignmentRecord,
	endpointView endpoint.EndpointMemberViewer) (*claudeUnbindPlan, error) {
	plan := &claudeUnbindPlan{
		impact: ModelRouteUnbindImpact{
			RoutingEnabled: settings != nil && settings.ClaudeEnabled,
			Items:          []ModelRouteUnbindItem{},
		},
		deleteAssignmentsByGroup: make(map[int64][]int64),
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return plan, nil
	}

	assignmentsByGroup := make(map[int64][]*store.ModelRoutingAssignmentRecord)
	for _, assignment := range filterClaudeAssignments(assignmentRecords) {
		assignmentsByGroup[assignment.GroupID] = append(assignmentsByGroup[assignment.GroupID], assignment)
	}

	for _, group := range filterClaudeGroups(groupRecords) {
		members, err := modelrouting.ParseMembers(group.MembersJSON)
		if err != nil {
			return nil, err
		}
		found := false
		remaining := make([]string, 0, len(members))
		for _, member := range members {
			if strings.TrimSpace(member) == name {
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
				plan.impact.Items = append(plan.impact.Items, claudeUnbindItem(assignment, ModelRouteUnbindActionDeleteBinding, false, 0, 0))
			}
			continue
		}

		membersJSON, err := modelrouting.EncodeMembers(remaining)
		if err != nil {
			return nil, err
		}
		updated := *group
		updated.MembersJSON = membersJSON
		resetToAuto := updated.RouteMode != modelrouting.RouteModeAuto && strings.TrimSpace(updated.RouteTarget) == name
		if resetToAuto {
			updated.RouteMode = modelrouting.RouteModeAuto
			updated.RouteTarget = ""
		}
		updated.RouteRevision = group.RouteRevision + 1
		normalizeGroupRecord(&updated)
		plan.updateGroups = append(plan.updateGroups, &updated)

		remainingSchedulable := countClaudeRemainingSchedulable(remaining, updated.RouteMode, updated.RouteTarget, endpointView)
		for _, assignment := range referencing {
			plan.impact.Items = append(plan.impact.Items, claudeUnbindItem(assignment, ModelRouteUnbindActionRemoveMember, resetToAuto, len(remaining), remainingSchedulable))
		}
	}

	sortModelRouteUnbindItems(plan.impact.Items)
	return plan, nil
}

// countClaudeRemainingSchedulable 按删除后的最终组内路由模式计算剩余可调度端点数：
// - manual_fixed：仅检查固定目标是否硬启用（不受自动调度开关限制）；
// - manual_preferred：优选目标只需硬启用，其余成员须同时开启硬启用与自动调度；
// - auto：所有成员均须同时开启硬启用与自动调度。
func countClaudeRemainingSchedulable(remaining []string, finalMode, finalTarget string, endpointView endpoint.EndpointMemberViewer) int {
	target := strings.TrimSpace(finalTarget)
	if finalMode == modelrouting.RouteModeManualFixed {
		if target == "" {
			return 0
		}
		for _, member := range remaining {
			if strings.TrimSpace(member) != target {
				continue
			}
			if endpointView == nil {
				return 1
			}
			view := endpointView(member)
			if view.Exists && view.AvailabilityEnabled {
				return 1
			}
			return 0
		}
		return 0
	}

	count := 0
	for _, member := range remaining {
		trimmed := strings.TrimSpace(member)
		if endpointView == nil {
			count++
			continue
		}
		view := endpointView(member)
		if !view.Exists || !view.AvailabilityEnabled {
			continue
		}
		if finalMode == modelrouting.RouteModeManualPreferred && trimmed == target {
			count++
			continue
		}
		if view.AutoScheduleEnabled {
			count++
		}
	}
	return count
}

func claudeUnbindItem(assignment *store.ModelRoutingAssignmentRecord, action string, resetToAuto bool, remaining, remainingEnabled int) ModelRouteUnbindItem {
	kind := modelrouting.BindingKind(assignment.ModelName)
	displayName := assignment.ModelName
	if kind == modelrouting.BindingKindWebTools {
		displayName = "联网工具"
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

// RunInSQLTx 开启或复用 SQLite 事务，便于把模型路由解绑和端点删除合并为单事务。
func (s *ModelRoutingService) RunInSQLTx(ctx context.Context, fn func(tx *sql.Tx, st store.ModelRoutingStore) error) error {
	if err := s.checkStore(); err != nil {
		return err
	}
	if runner, ok := s.store.(store.ModelRoutingSQLTxRunner); ok {
		return runner.RunInSQLTx(ctx, fn)
	}
	return s.store.RunInTx(ctx, func(st store.ModelRoutingStore) error {
		return fn(nil, st)
	})
}

// PreviewEndpointUnbind 预览删除指定 Claude 端点对模型路由的影响，不写入数据库。
func (s *ModelRoutingService) PreviewEndpointUnbind(ctx context.Context, name string) (ModelRouteUnbindImpact, error) {
	if err := s.checkStore(); err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.PreviewEndpointUnbindLocked(ctx, name)
}

// PreviewEndpointUnbindLocked 供已持有共享写锁的调用方在不重复加锁的前提下预览影响。
func (s *ModelRoutingService) PreviewEndpointUnbindLocked(ctx context.Context, name string) (ModelRouteUnbindImpact, error) {
	if err := s.checkStore(); err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	return s.previewEndpointUnbindFromStore(ctx, s.store, name)
}

func (s *ModelRoutingService) previewEndpointUnbindFromStore(ctx context.Context, st store.ModelRoutingStore, name string) (ModelRouteUnbindImpact, error) {
	settings, err := st.GetSettings(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	groupRecords, err := st.ListGroups(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	assignmentRecords, err := st.ListAssignments(ctx)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	plan, err := buildClaudeUnbindPlan(name, settings, groupRecords, assignmentRecords, s.endpointView)
	if err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	return plan.impact, nil
}

// PrepareUnbindEndpointInTxLocked 在已有写锁与 SQLite 事务内校验预览指纹（若提供 checkImpact）并执行解绑写入，
// 但不发布内存快照；调用方在事务提交成功后必须调用返回的 Publish()。
func (s *ModelRoutingService) PrepareUnbindEndpointInTxLocked(ctx context.Context, st store.ModelRoutingStore, name string,
	checkImpact func(ModelRouteUnbindImpact) error) (PreparedModelRouteUnbind, error) {
	if err := s.checkStore(); err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	if st == nil {
		st = s.store
	}
	name = strings.TrimSpace(name)
	if name == "" {
		impact := ModelRouteUnbindImpact{Items: []ModelRouteUnbindItem{}}
		if checkImpact != nil {
			if err := checkImpact(impact); err != nil {
				return PreparedModelRouteUnbind{}, err
			}
		}
		return PreparedModelRouteUnbind{Impact: impact, Publish: func() {}}, nil
	}

	settings, err := st.GetSettings(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	if settings == nil {
		return PreparedModelRouteUnbind{}, fmt.Errorf("model routing settings row is missing")
	}
	groupRecords, err := st.ListGroups(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	assignmentRecords, err := st.ListAssignments(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	plan, err := buildClaudeUnbindPlan(name, settings, groupRecords, assignmentRecords, s.endpointView)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	if checkImpact != nil {
		if err := checkImpact(plan.impact); err != nil {
			return PreparedModelRouteUnbind{}, err
		}
	}
	if !plan.hasChanges() {
		return PreparedModelRouteUnbind{Impact: plan.impact, Changed: false, Publish: func() {}}, nil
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

	// 提交前基于事务内最新数据编译快照；失败自动回滚，避免留下不可加载的脏配置。
	postGroups, err := st.ListGroups(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	postAssignments, err := st.ListAssignments(ctx)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	groups, err := groupsFromRecords(filterClaudeGroups(postGroups))
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	assignments, err := assignmentsFromRecords(filterClaudeAssignments(postAssignments))
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}
	compiledSnap, err := modelrouting.Compile(modelrouting.Settings{
		Enabled:   settings.ClaudeEnabled,
		UpdatedAt: settings.UpdatedAt,
	}, groups, assignments)
	if err != nil {
		return PreparedModelRouteUnbind{}, err
	}

	return PreparedModelRouteUnbind{
		Impact:  plan.impact,
		Changed: true,
		Publish: func() {
			compiledSnap.Version = s.version.Add(1)
			s.publishSnapshotLocked(compiledSnap, ModelRoutingStatusReady)
		},
	}, nil
}

// UnbindEndpoint 在单事务内解除指定端点在 Claude 模型路由中的所有绑定并发布新快照。
func (s *ModelRoutingService) UnbindEndpoint(ctx context.Context, name string) (ModelRouteUnbindImpact, error) {
	if err := s.checkStore(); err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.UnbindEndpointLocked(ctx, name)
}

// UnbindEndpointLocked 供已持有共享写锁（如 App.routingMu）的删除流程调用，避免重复加锁死锁。
func (s *ModelRoutingService) UnbindEndpointLocked(ctx context.Context, name string) (ModelRouteUnbindImpact, error) {
	if err := s.checkStore(); err != nil {
		return ModelRouteUnbindImpact{}, err
	}
	var prepared PreparedModelRouteUnbind
	err := s.RunInSQLTx(ctx, func(_ *sql.Tx, st store.ModelRoutingStore) error {
		var prepErr error
		prepared, prepErr = s.PrepareUnbindEndpointInTxLocked(ctx, st, name, nil)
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
