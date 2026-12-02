import { RoutingTestCandidate, RoutingTestHit, RoutingTestNotice } from '@components/model-routing/RoutingTestPanel.jsx';
import { accountName } from '../../codex/routing/codexRoutingView.js';

const unassignedReasons = {
  model_routing_unassigned: '该模型没有启用中的映射，请求会返回 400（不会回落到全局账号池编排）。',
  model_routing_missing_model: '请求未携带模型名。',
  model_routing_load_failed: '配置加载失败，按模型调度的 Codex 请求会返回 400。'
};

const CodexRouteTestBox = ({ result, accountById }) => {
  if (!result.assigned) {
    if (result.scope_kind === 'global') {
      return <RoutingTestNotice tone="tone-slate">Codex 模型路由未启用，该请求按全局账号池调度。</RoutingTestNotice>;
    }
    return (
      <RoutingTestNotice tone="tone-rose" code={result.unassigned_reason ? `400 ${result.unassigned_reason}` : ''}>
        {unassignedReasons[result.unassigned_reason] || '该请求未分配到模型映射。'}
      </RoutingTestNotice>
    );
  }
  const targetId = Number(result.route_target_account_id);
  const targetAccount = accountById.get(targetId);
  const target = targetAccount ? accountName(targetAccount) : targetId ? `#${targetId}` : '';
  const accounts = result.accounts || [];
  const firstEligible = accounts.find((account) => account.status === 'eligible');
  const firstHit = firstEligible ? (firstEligible.account_name || `账号 ${firstEligible.account_id}`) : '';
  return (
    <>
      <RoutingTestHit model={result.model} mode={result.route_mode} target={target} firstHit={firstHit} blocked={!firstEligible} />
      <ul className="mt-2 divide-y divide-line-soft rounded-lg border border-line bg-surface" aria-label="候选账号">
        {accounts.map((account, index) => (
          <RoutingTestCandidate key={account.account_id} order={index + 1}
            name={account.account_name || `账号 ${account.account_id}`} reference={`#${account.account_id}`}
            label={account.decision === 'selected' ? '首选命中' : account.status === 'eligible' ? '顺位候选' : '已跳过'}
            tone={account.status === 'eligible' ? 'tone-emerald' : 'tone-amber'}
            detail={account.detail || account.reason} />
        ))}
      </ul>
    </>
  );
};

export default CodexRouteTestBox;
