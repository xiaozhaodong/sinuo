// 工作区共用纯函数；模型显示名由协议配置提供。
export const ROUTING_FILTERS = [
  { value: 'all', label: '全部' },
  { value: 'enabled', label: '已启用' },
  { value: 'disabled', label: '已停用' },
  { value: 'attention', label: '需处理' }
];

export const isRoutingAttention = (health) => health?.level === 'danger';

export const routingFilters = (attention) => ROUTING_FILTERS.map((option) => (
  option.value === 'attention' && attention > 0 ? { ...option, label: `需处理 ${attention}` } : option
));

const OUTCOME_LABELS = {
  success: '成功',
  cancelled: '已取消',
  quality_incomplete: '响应不完整',
  failed_after_commit: '响应阶段失败',
  passthrough_error: '上游失败',
  no_candidates: '无可用候选',
  manual_fixed_blocked: '固定目标不可用',
  all_candidates_failed: '全部候选失败'
};

export const routingOutcomeLabel = (outcome) => OUTCOME_LABELS[outcome] || outcome || '—';

export const splitRoutingMembers = (members, limit = 3) => {
  const items = Array.isArray(members) ? members : [];
  const visible = items.slice(0, limit);
  const hidden = items.slice(limit);
  const overflowTone = hidden.length === 0
    ? ''
    : hidden.some((member) => member.tone === 'tone-rose')
      ? 'tone-rose'
      : hidden.some((member) => member.tone === 'tone-amber')
        ? 'tone-amber'
        : 'tone-slate';
  return { visible, hidden, overflowTone };
};

export const routingOutcomeTone = (outcome) => {
  if (!outcome) return '';
  if (outcome === 'success') return 'success';
  if (outcome === 'pending' || outcome === 'cancelled') return 'neutral';
  return 'danger';
};

const modelDisplayName = (binding) => binding.model || '';

export const filterRoutingBindings = (bindings, { query = '', filter = 'all', displayName = modelDisplayName, rowDetails } = {}) => {
  const needle = query.trim().toLowerCase();
  return bindings.filter((binding) => {
    if (filter === 'enabled' && !binding.enabled) return false;
    if (filter === 'disabled' && binding.enabled) return false;
    const row = rowDetails?.get(binding.assignment_id);
    if (filter === 'attention' && !isRoutingAttention(row?.health)) return false;
    if (!needle) return true;
    const memberTerms = row?.members.flatMap(({ name, reference }) => [name, reference]) ?? [];
    return [displayName(binding), binding.model, binding.target_model, binding.note, ...memberTerms]
      .filter(Boolean).join(' ').toLowerCase().includes(needle);
  });
};

export const routingHealth = (binding, members, targetId, targetName) => {
  if (!binding.enabled) return { level: 'disabled', reason: '映射已停用' };
  const target = members.find((member) => member.id === targetId);
  const fixed = binding.route_mode === 'manual_fixed';
  if (fixed) {
    if (!target?.fixedUsable) {
      return { level: 'danger', fixedBlocked: true, reason: `固定目标「${targetName || '未指定'}」不可用${target ? `（${target.label}）` : ''}` };
    }
    if (target.probeWarning) {
      return { level: 'warn', reason: '固定目标最近一次主动检测不可达，实际请求仍会尝试转发' };
    }
    return { level: 'ok', reason: '成员状态正常' };
  }
  const canRoute = (member) => member.schedulable || (
    member === target && binding.route_mode === 'manual_preferred' && member.preferredUsable
  );
  if (!members.some(canRoute)) return { level: 'danger', reason: '当前所有成员均不可调度' };
  if (binding.route_mode === 'manual_preferred' && !target?.preferredUsable) {
    return { level: 'warn', reason: '优选目标当前不可用，将尝试其余成员' };
  }
  if (members.some((member) => !canRoute(member))) return { level: 'warn', reason: '部分成员当前不可参与调度' };
  if (members.some((member) => member.probeWarning)) {
    return { level: 'warn', reason: '部分成员最近一次主动检测不可达，实际请求仍会尝试转发' };
  }
  return { level: 'ok', reason: '成员状态正常' };
};

export const isRoutingDormant = (enabled, special, specialAlwaysActive = false) => (
  enabled === false && !(special && specialAlwaysActive)
);

const modelKey = (name) => name?.trim().toLowerCase();

export const routingCatalogEntries = (models, modelBindings) => {
  const mapped = new Set(modelBindings.map((binding) => modelKey(binding.model)));
  return models.filter((model) => model.id?.trim()).map((model) => ({
    ...model,
    bound: mapped.has(modelKey(model.id))
  }));
};

export const canCreateFromRoutingTest = (result, models) => (
  result.scope_kind === 'unassigned' && result.unassigned_reason === 'model_routing_unassigned'
  && Boolean(modelKey(result.model))
  && !modelKey(result.model).startsWith('server_tool:')
  && !models.some((model) => modelKey(model) === modelKey(result.model))
);

export const routingCounts = (bindings) => {
  const enabled = bindings.filter((binding) => binding.enabled).length;
  return { total: bindings.length, enabled, disabled: bindings.length - enabled };
};
