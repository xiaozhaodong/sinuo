package upstream

import (
	"sinuo/internal/service"
)

type ModelRouteUnbindItemInfo struct {
	AssignmentID          int64  `json:"assignment_id"`
	Kind                  string `json:"kind"`
	DisplayName           string `json:"display_name"`
	Action                string `json:"action"`
	ResetToAuto           bool   `json:"reset_to_auto"`
	RemainingCount        int    `json:"remaining_member_count"`
	RemainingEnabledCount int    `json:"remaining_enabled_member_count"`
	Enabled               bool   `json:"enabled"`
}

type UpstreamDeleteImpactInfo struct {
	ImpactToken        string                     `json:"impact_token"`
	TargetKey          string                     `json:"target_key,omitempty"`
	RoutingEnabled     bool                       `json:"routing_enabled"`
	HasBindings        bool                       `json:"has_bindings"`
	RemoveMemberCount  int                        `json:"remove_member_count"`
	DeleteBindingCount int                        `json:"delete_binding_count"`
	ResetToAutoCount   int                        `json:"reset_to_auto_count"`
	GlobalOverrideMode string                     `json:"global_override_mode,omitempty"`
	Items              []ModelRouteUnbindItemInfo `json:"items"`
}

type UpstreamDeleteResult struct {
	Deleted            bool                       `json:"deleted"`
	Stale              bool                       `json:"stale,omitempty"`
	CurrentImpact      *UpstreamDeleteImpactInfo  `json:"current_impact,omitempty"`
	RemoveMemberCount  int                        `json:"remove_member_count"`
	DeleteBindingCount int                        `json:"delete_binding_count"`
	ResetToAutoCount   int                        `json:"reset_to_auto_count"`
	Items              []ModelRouteUnbindItemInfo `json:"items"`
}

type upstreamDeleteImpactStaleError struct {
	current UpstreamDeleteImpactInfo
}

func (e *upstreamDeleteImpactStaleError) Error() string {
	return "模型路由绑定已发生变化，请重新确认最新影响清单后再删除"
}

func buildModelRouteUnbindItemInfos(items []service.ModelRouteUnbindItem) ([]ModelRouteUnbindItemInfo, int, int, int) {
	out := make([]ModelRouteUnbindItemInfo, 0, len(items))
	removeCount, deleteCount, resetCount := 0, 0, 0
	for _, item := range items {
		out = append(out, ModelRouteUnbindItemInfo{
			AssignmentID:          item.AssignmentID,
			Kind:                  item.Kind,
			DisplayName:           item.DisplayName,
			Action:                item.Action,
			ResetToAuto:           item.ResetToAuto,
			RemainingCount:        item.Remaining,
			RemainingEnabledCount: item.RemainingEnabled,
			Enabled:               item.Enabled,
		})
		if item.Action == service.ModelRouteUnbindActionDeleteBinding {
			deleteCount++
		} else {
			removeCount++
		}
		if item.ResetToAuto {
			resetCount++
		}
	}
	return out, removeCount, deleteCount, resetCount
}

func buildUpstreamDeleteImpactInfo(family, target string, impact service.ModelRouteUnbindImpact, globalOverrideMode string) UpstreamDeleteImpactInfo {
	items, removeCount, deleteCount, resetCount := buildModelRouteUnbindItemInfos(impact.Items)
	return UpstreamDeleteImpactInfo{
		ImpactToken:        service.ComputeUpstreamDeleteImpactToken(family, target, impact, globalOverrideMode),
		TargetKey:          target,
		RoutingEnabled:     impact.RoutingEnabled,
		HasBindings:        len(items) > 0,
		RemoveMemberCount:  removeCount,
		DeleteBindingCount: deleteCount,
		ResetToAutoCount:   resetCount,
		GlobalOverrideMode: globalOverrideMode,
		Items:              items,
	}
}

func buildUpstreamDeleteResult(impact service.ModelRouteUnbindImpact) UpstreamDeleteResult {
	items, removeCount, deleteCount, resetCount := buildModelRouteUnbindItemInfos(impact.Items)
	return UpstreamDeleteResult{
		Deleted:            true,
		RemoveMemberCount:  removeCount,
		DeleteBindingCount: deleteCount,
		ResetToAutoCount:   resetCount,
		Items:              items,
	}
}
