import { Globe } from 'lucide-react';
import { bindingDisplayName, isWebToolsBinding } from '../../endpoints/utils/modelRouting.js';
import { routingOutcomeLabel, routingOutcomeTone } from '@components/model-routing/routingView.js';
import { RoutingTable } from '@components/model-routing/RoutingTableCells.jsx';

const renderModel = (binding) => isWebToolsBinding(binding) ? (
  <>
    <Globe size={13} className="shrink-0 text-accent" />
    <span className="shrink-0 font-medium">联网工具</span>
    <span className={`min-w-0 truncate font-mono text-[11.5px] ${binding.target_model ? 'text-accent' : 'text-fg-muted'}`} title={binding.target_model || 'web_search / web_fetch'}>
      {binding.target_model ? `→ ${binding.target_model}` : 'web_search / web_fetch'}
    </span>
    <span className="tone-indigo shrink-0 rounded border px-1 text-[10.5px] leading-4" title="携带 web_search / web_fetch 时优先于按模型映射">优先</span>
  </>
) : <span className={`min-w-0 truncate font-mono text-[12.5px] font-medium ${binding.enabled ? '' : 'line-through text-fg-subtle'}`}>{binding.model}</span>;

const ClaudeRoutingTable = (props) => (
  <RoutingTable {...props}
    displayName={bindingDisplayName}
    memberLabel="上游端点"
    emptyMembers="未选择任何端点"
    renderModel={renderModel}
    recentHit={(binding) => ({
      name: binding.last_effective_endpoint,
      at: binding.last_decision_at,
      outcomeLabel: routingOutcomeLabel(binding.last_outcome),
      outcomeTone: routingOutcomeTone(binding.last_outcome)
    })}
  />
);

export default ClaudeRoutingTable;
