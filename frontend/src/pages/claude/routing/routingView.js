import { ENDPOINT_STATUS_LABELS, endpointStatusTone, isWebToolsBinding } from '../../endpoints/utils/modelRouting.js';

export const sortClaudeBindings = (bindings) => [...bindings].sort((a, b) => Number(isWebToolsBinding(b)) - Number(isWebToolsBinding(a)));

export const claudeRoutingMember = (endpoint, record) => {
  // 主动探测失败（unhealthy）只作为成员提示，不阻断实际调度；真实阻断看存在性、硬启用与冷却。
  const cooling = endpoint.status === 'cooldown' || Date.parse(endpoint.cooldown_until) > Date.now();
  const exists = endpoint.status !== 'missing' && endpoint.exists !== false;
  const hardEnabled = endpoint.status !== 'availability_disabled' && endpoint.availability_enabled !== false;
  const autoEnabled = endpoint.status !== 'auto_schedule_disabled' && endpoint.auto_schedule_enabled !== false;
  const status = endpoint.status === 'auto_schedule_disabled' && cooling ? 'cooldown' : endpoint.status;
  const routable = exists && hardEnabled && !cooling;
  const probeWarning = routable && (status === 'unhealthy' || endpoint.healthy === false);
  return {
    id: endpoint.name,
    name: endpoint.name,
    reference: record?.id ? `#${record.id}` : '',
    label: ENDPOINT_STATUS_LABELS[status] || status,
    tone: endpointStatusTone(status),
    schedulable: routable && autoEnabled,
    fixedUsable: routable,
    preferredUsable: routable,
    probeWarning,
    selectable: exists,
    cooldownUntil: cooling ? endpoint.cooldown_until : '',
    detail: status === endpoint.status ? endpoint.detail : endpoint.cooldown_reason || '',
    endpoint,
    record
  };
};
