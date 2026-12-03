// ============================================
// 上游删除影响视图辅助（Codex 账号 / Claude 端点共用）
// ============================================

export const UNBIND_ACTION_REMOVE_MEMBER = 'remove_member';
export const UNBIND_ACTION_DELETE_BINDING = 'delete_binding';

export const getRemainingEnabledCount = (item) => {
  const total = Number(item?.remaining_member_count ?? 0) || 0;
  const rawEnabled = item?.remaining_enabled_member_count;
  if (rawEnabled === undefined || rawEnabled === null) {
    return total;
  }
  return Number(rawEnabled) || 0;
};

export const splitDeleteImpactItems = (impact) => {
  const items = Array.isArray(impact?.items) ? impact.items : [];
  const removeMemberItems = [];
  const deleteBindingItems = [];

  for (const item of items) {
    if (item?.action === UNBIND_ACTION_DELETE_BINDING) {
      deleteBindingItems.push(item);
    } else {
      removeMemberItems.push(item);
    }
  }

  const hasZeroRemainingEnabled = removeMemberItems.some((item) => (
    (Number(item?.remaining_member_count ?? 0) || 0) > 0 && getRemainingEnabledCount(item) <= 0
  ));

  return {
    items,
    removeMemberItems,
    deleteBindingItems,
    hasBindings: items.length > 0,
    hasResetToAuto: removeMemberItems.some((item) => item?.reset_to_auto === true),
    hasZeroRemainingEnabled,
    routingEnabled: impact?.routing_enabled === true,
    globalOverrideMode: String(impact?.global_override_mode || ''),
    impactToken: String(impact?.impact_token || ''),
    unsupported: impact?.unsupported === true,
    unsupportedMessage: String(impact?.message || '')
  };
};

export const formatRemainingMemberSummary = (item, family = 'codex') => {
  const total = Number(item?.remaining_member_count ?? 0) || 0;
  const enabled = getRemainingEnabledCount(item);

  if (total > 0 && enabled <= 0) {
    return {
      text: `剩余 ${total} 个（均不可调度）`,
      unavailable: true
    };
  }
  if (enabled < total) {
    return {
      text: `剩余 ${total} 个（${enabled} 个可调度）`,
      unavailable: false
    };
  }
  return {
    text: `剩余 ${total} 个`,
    unavailable: false
  };
};

export const buildDeleteBindingConsequenceLines = ({
  deleteBindingItems = [],
  family = 'codex',
  routingEnabled = false
} = {}) => {
  if (!Array.isArray(deleteBindingItems) || deleteBindingItems.length === 0) {
    return [];
  }
  const unit = family === 'claude' ? '端点' : '账号';
  let hasModel = false;
  let hasSearch = false;
  let hasWebTools = false;

  for (const item of deleteBindingItems) {
    const kind = String(item?.kind || 'model');
    if (kind === 'search') {
      hasSearch = true;
    } else if (kind === 'web_tools') {
      hasWebTools = true;
    } else {
      hasModel = true;
    }
  }

  const lines = [];
  if (hasModel) {
    lines.push(
      routingEnabled
        ? '模型路由当前已开启，普通模型映射删除后，对应模型请求将变为未分配状态。'
        : `普通模型映射仅绑定了此${unit}，移除后无法保留空上游组，将连同映射一并删除。`
    );
  }
  if (hasSearch) {
    lines.push('「联网搜索」映射删除后，联网搜索请求将退回全局 OAuth 账号编排。');
  }
  if (hasWebTools) {
    lines.push(
      routingEnabled
        ? '「联网工具」映射删除后，携带联网工具的请求将继续按模型名匹配已有模型映射。'
        : '「联网工具」映射删除后，携带联网工具的请求将改按模型名或全局端点调度处理。'
    );
  }
  return lines;
};

export const describeGlobalOverride = (mode, family = 'codex') => {
  switch (String(mode || '')) {
    case 'manual_fixed':
      return '当前全局手动固定指向此端点，删除后将自动恢复自动调度。';
    case 'manual_preferred':
      return '当前全局手动优选指向此端点，删除后将自动恢复自动调度。';
    case 'pinned':
      return family === 'codex'
        ? '当前全局已固定此账号，删除后将自动恢复编排自动调度。'
        : '当前全局路由指向此上游，删除后将自动恢复自动调度。';
    default:
      return '';
  }
};

export const buildDeleteConfirmLabel = ({ hasBindings = false } = {}) => (
  hasBindings ? '解绑并删除' : '确认删除'
);

export const buildDeleteSuccessMessage = (targetLabel, result) => {
  const removeCount = Number(result?.remove_member_count ?? 0) || 0;
  const deleteCount = Number(result?.delete_binding_count ?? 0) || 0;
  const parts = [];
  if (removeCount > 0) {
    parts.push(`从 ${removeCount} 条映射中移出`);
  }
  if (deleteCount > 0) {
    parts.push(`同步删除 ${deleteCount} 条唯一上游映射`);
  }
  if (parts.length === 0) {
    return `已删除${targetLabel}`;
  }
  return `已删除${targetLabel}（已${parts.join('，并')}）`;
};
