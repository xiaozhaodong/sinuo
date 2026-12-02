import { RoutingInspectorActions, RoutingInspectorHeading, RoutingMemberRow, RoutingOverview } from '@components/model-routing/RoutingInspectorParts.jsx';
import { InspectorBody, InspectorSection, Property, PropertyList } from '@components/desktop/Inspector.jsx';
import { useTimezone } from '@contexts/TimezoneContext.jsx';
import { routingOutcomeLabel } from '@components/model-routing/routingView.js';

const EndpointDetails = ({ binding, row, busy, onSetRoute, formatTimestamp }) => (
  <InspectorSection title={`成员端点 · ${row.members.length}`} action={<span className="text-[11px] text-fg-subtle">悬停点选 优选/固定</span>}>
    {row.members.length ? (
      <ul className="divide-y divide-line-soft rounded-lg border border-line bg-surface">
        {row.members.map((member) => {
          const { endpoint, record } = member;
          const subtitle = [`优先级 ${endpoint.priority}`, record?.url].filter(Boolean).join(' · ');
          const cooldown = member.cooldownUntil ? `冷却至 ${formatTimestamp(member.cooldownUntil)}` : '';
          const detail = [member.detail, cooldown].filter(Boolean).join(' · ');
          return <RoutingMemberRow key={member.id} member={member} subtitle={subtitle} detail={detail}
            currentMode={binding.route_mode !== 'auto' && member.id === row.targetId ? binding.route_mode : ''}
            busy={busy} onSetMode={(mode) => onSetRoute(binding, mode, member.id)} />;
        })}
      </ul>
    ) : <p className="text-xs text-danger">未选择任何端点</p>}
  </InspectorSection>
);

const ClaudeRoutingInspector = ({ binding, row, busy, onEdit, onCopy, onDelete, onTestModel, onRestoreAuto, onSetRoute }) => {
  const { formatTimestamp } = useTimezone();
  return (
    <>
      <RoutingInspectorHeading title={row.special ? '联网工具' : binding.model}
        subtitle={row.special ? '优先于按模型路由' : '模型名精确匹配'} binding={binding} row={row} onTestModel={onTestModel} />
      <InspectorBody>
        <RoutingOverview binding={binding} row={row} busy={busy} onRestoreAuto={onRestoreAuto}>
          {row.special && (
            <>
              <Property label="匹配" title="请求 tools 含 web_search / web_fetch 时优先命中">
                <span className="font-mono text-[12px]">web_search / web_fetch</span>
              </Property>
              <Property label="覆盖模型" truncate={false}>
                <span className={binding.target_model ? 'selectable break-all font-mono' : 'text-fg-muted'}>
                  {binding.target_model || '保持原模型'}
                </span>
              </Property>
            </>
          )}
        </RoutingOverview>
        <EndpointDetails binding={binding} row={row} busy={busy} onSetRoute={onSetRoute} formatTimestamp={formatTimestamp} />
        <InspectorSection title="最近命中">
          <PropertyList labelWidth={60}>
            <Property label="端点" title={binding.last_effective_endpoint}>{binding.last_effective_endpoint || '—'}</Property>
            <Property label="时间">{binding.last_decision_at ? formatTimestamp(binding.last_decision_at) : '—'}</Property>
            <Property label="结果" truncate={false}>{routingOutcomeLabel(binding.last_outcome)}</Property>
          </PropertyList>
        </InspectorSection>
        {binding.shared_models.length > 0 && (
          <InspectorSection title="映射提示">
            <p className="selectable break-words text-[11.5px] text-warn">与 {binding.shared_models.join('、')} 共用旧端点组，编辑后自动拆开</p>
          </InspectorSection>
        )}
      </InspectorBody>
      <RoutingInspectorActions binding={binding} row={row} busy={busy} onEdit={onEdit} onCopy={onCopy} onDelete={onDelete} />
    </>
  );
};

export default ClaudeRoutingInspector;
