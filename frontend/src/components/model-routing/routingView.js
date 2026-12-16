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

// 可配置与现在能否调度是两个概念。暂停自动的 Codex 账号仍可手动固定。
export const canSetRoutingTarget = (member, mode) => Boolean(
  member.selectable && (mode === 'manual_fixed' || (mode === 'manual_preferred' && !member.paused))
);

export const routingMemberState = (member) => {
  if (member.probeWarning) return 'probe';
  if (member.schedulable) return 'ok';
  if (member.fixedUsable) return 'manual';
  return member.tone === 'tone-amber' ? 'limited' : 'blocked';
};

// 灰点只表示本条固定路由不会尝试它，展开后仍显示成员自身的状态。
export const routingMemberMarker = (member, mode, targetId) => {
  const target = mode !== 'auto' && member.id === targetId;
  const state = mode === 'manual_fixed' && !target ? 'inactive' : routingMemberState(member);
  return { target, state };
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
  if (binding.route_mode === 'manual_fixed') {
    if (!target?.fixedUsable) {
      return { level: 'danger', available: 0, fixedBlocked: true, reason: `固定目标「${targetName || '未指定'}」不可用${target ? `（${target.label}）` : ''}，固定策略不回退` };
    }
    if (target.probeWarning) {
      return { level: 'warn', available: 1, reason: '固定目标最近一次主动检测不可达，实际请求仍会尝试转发' };
    }
    return { level: 'ok', available: 1, reason: '固定目标可用' };
  }

  // 统计使用与告警相同的候选资格。主动探测失败仍可尝试，手动成员只在被优选时计入。
  const preferred = binding.route_mode === 'manual_preferred';
  const counts = { ok: 0, manual: 0, limited: 0, probe: 0, blocked: 0 };
  let available = 0;
  for (const member of members) {
    counts[routingMemberState(member)]++;
    if (member.schedulable || (preferred && member === target && member.preferredUsable)) available++;
  }
  if (!available) return { level: 'danger', available, counts, reason: '当前所有成员均不可调度' };
  if (preferred && !target?.preferredUsable) {
    return { level: 'warn', available, counts, preferredFallback: true, reason: '优选目标当前不可用，将尝试其余成员' };
  }
  if (counts.blocked || counts.limited) return { level: 'warn', available, counts, reason: '部分成员当前不可参与调度' };
  if (counts.probe) {
    return { level: 'warn', available, counts, reason: '部分成员最近一次主动检测不可达，实际请求仍会尝试转发' };
  }
  return { level: 'ok', available, counts, reason: '成员状态正常' };
};

export const isRoutingDormant = (enabled, special, specialAlwaysActive = false) => (
  enabled === false && !(special && specialAlwaysActive)
);

export const routingPoolSummary = ({ health, members, dormant }, mode) => {
  if (health.level === 'disabled') return { label: '已停用', tone: 'text-fg-muted' };
  if (dormant) return { label: '休眠中', tone: 'text-fg-muted' };
  if (health.level === 'danger') {
    return { label: health.fixedBlocked ? '不回退' : '无可用成员', tone: 'text-danger' };
  }
  if (health.preferredFallback) return { label: `可回退 ${health.available}`, tone: 'text-warn' };
  const fixed = mode === 'manual_fixed';
  const probeWarning = fixed ? health.level === 'warn' : health.counts.probe && !health.counts.ok;
  if (probeWarning) return { label: '探测异常，仍会尝试', tone: 'text-warn' };
  return { label: fixed ? '固定就绪' : `${health.available}/${members.length} 可用`, tone: 'text-fg-body' };
};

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
