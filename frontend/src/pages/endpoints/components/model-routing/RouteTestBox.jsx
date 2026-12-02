// ============================================
// 模型路由：试算面板
// 2026-09-03
// ============================================

import { RoutingTestCandidate, RoutingTestHit, RoutingTestNotice } from '@components/model-routing/RoutingTestPanel.jsx';
import { claudeRoutingMember } from '../../../claude/routing/routingView.js';

const unassignedReasons = {
  model_routing_unassigned: '该模型没有启用中的映射，请求会返回 422（不会回落到全局端点调度）。',
  model_routing_missing_model: '请求未携带模型名。',
  model_routing_load_failed: '配置加载失败，Claude 请求会返回 422。'
};

const hasRoutableClaudeCandidate = (result, members) => {
  if (result.route_mode === 'manual_fixed') {
    const target = members.find((member) => member.id === result.route_target);
    return Boolean(target?.fixedUsable);
  }
  if (result.route_mode === 'manual_preferred') {
    const target = members.find((member) => member.id === result.route_target);
    if (target?.preferredUsable) return true;
  }
  return members.some((member) => member.schedulable);
};

const RouteTestBox = ({ result }) => {
  if (!result.assigned) {
    if (result.scope_kind === 'global') {
      return <RoutingTestNotice tone="tone-slate">模型路由未启用，该请求按全局端点策略调度。</RoutingTestNotice>;
    }
    return (
      <RoutingTestNotice tone="tone-rose" code={result.unassigned_reason ? `422 ${result.unassigned_reason}` : ''}>
        {unassignedReasons[result.unassigned_reason] || '该请求未分配到模型映射。'}
      </RoutingTestNotice>
    );
  }
  const members = (result.members || []).map((endpoint) => claudeRoutingMember(endpoint));
  const routable = hasRoutableClaudeCandidate(result, members);
  const hitLabel = result.route_mode === 'manual_fixed' ? '固定目标可用' : '已匹配映射';
  return (
    <>
      <RoutingTestHit model={result.model} mode={result.route_mode} target={result.route_target} hitLabel={hitLabel} blocked={!routable} />
      <ul className="mt-2 divide-y divide-line-soft rounded-lg border border-line bg-surface" aria-label="映射成员端点">
        {members.map((member) => (
          <RoutingTestCandidate key={member.id} name={member.name}
            reference={member.endpoint?.priority ? `P${member.endpoint.priority}` : ''}
            label={member.label} tone={member.tone} detail={member.detail} />
        ))}
      </ul>
    </>
  );
};

export default RouteTestBox;
