import { Globe } from 'lucide-react';
import { RoutingTable } from '@components/model-routing/RoutingTableCells.jsx';
import { routingOutcomeTone } from '@components/model-routing/routingView.js';
import { accountName, codexBindingDisplayName, codexOutcomeLabel, isCodexSearchBinding } from './codexRoutingView.js';

const recentAccountName = (id, accountById) => {
  if (!id) return '';
  const account = accountById.get(id);
  return account ? accountName(account) : `#${id}`;
};

const renderModel = (binding) => isCodexSearchBinding(binding) ? (
  <>
    <Globe size={13} className="shrink-0 text-accent" />
    <span className="shrink-0 font-medium">联网搜索</span>
    <span
      className={`shrink-0 rounded border px-1 text-[10.5px] leading-4 ${binding.enabled ? 'tone-emerald' : 'tone-slate'}`}
      title={binding.enabled ? '不受模型路由总开关控制，当前已启用' : '该映射已停用，联网搜索按全局账号池 OAuth 编排'}
    >
      {binding.enabled ? '已启用' : '已停用'}
    </span>
  </>
) : <span className={`min-w-0 truncate font-mono text-[12.5px] font-medium ${binding.enabled ? '' : 'line-through text-fg-subtle'}`}>{binding.model}</span>;

const CodexRoutingTable = ({ accountById, ...props }) => (
  <RoutingTable {...props}
    showOrder
    displayName={codexBindingDisplayName}
    memberLabel="成员账号（按顺序）"
    emptyMembers="未选择任何账号"
    renderModel={renderModel}
    renderSpecialDetail={() => <span className="truncate font-mono font-normal leading-none">/v1/alpha/search</span>}
    recentHit={(binding) => ({
      name: recentAccountName(binding.last_account_id, accountById),
      at: binding.last_decision_at,
      outcomeLabel: codexOutcomeLabel(binding.last_outcome),
      outcomeTone: routingOutcomeTone(binding.last_outcome)
    })}
  />
);

export default CodexRoutingTable;
