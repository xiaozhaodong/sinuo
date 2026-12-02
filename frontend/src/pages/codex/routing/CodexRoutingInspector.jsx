import { RoutingInspectorActions, RoutingInspectorHeading, RoutingMemberRow, RoutingOverview } from '@components/model-routing/RoutingInspectorParts.jsx';
import { InspectorBody, InspectorSection, Property, PropertyList } from '@components/desktop/Inspector.jsx';
import { useTimezone } from '@contexts/TimezoneContext.jsx';
import { toAccountAuthLabel, toQuotaStatusLabel } from '../../account-pool/utils/accountPool.js';
import { accountName, codexBindingDisplayName, codexOutcomeLabel } from './codexRoutingView.js';

const AccountDetails = ({ binding, row, busy, onSetRoute, onPatch, formatTimestamp }) => (
  <InspectorSection title={`成员账号（尝试顺序）· ${row.members.length}`} action={<span className="text-[11px] text-fg-subtle">悬停点选 优选/固定</span>}>
    {row.members.length ? (
      <ul className="divide-y divide-line-soft rounded-lg border border-line bg-surface">
        {row.members.map((member, index) => {
          const { account } = member;
          const subtitle = account && `${toAccountAuthLabel(account.provider_type ?? account.providerType)} · 额度 ${toQuotaStatusLabel(account.quota_status ?? account.quotaStatus)}`;
          const cooldown = member.cooldownUntil ? `冷却至 ${formatTimestamp(member.cooldownUntil)}` : '';
          const pauseHint = member.paused ? member.detail || '已暂停自动和优选调度，账号可用时仍可固定。' : '';
          return <RoutingMemberRow key={member.id} member={member} order={index + 1} subtitle={subtitle} detail={[pauseHint, cooldown].filter(Boolean).join(' · ')}
            currentMode={binding.route_mode !== 'auto' && member.id === row.targetId ? binding.route_mode : ''}
            busy={busy} onSetMode={(mode) => onSetRoute(binding, mode, member.id)}
            onToggleAuto={() => onPatch(binding, { member_enabled: { ...binding.member_enabled, [member.id]: member.paused } })} />;
        })}
      </ul>
    ) : <p className="text-xs text-danger">未选择任何账号</p>}
  </InspectorSection>
);

const CodexRoutingInspector = ({ binding, row, accountById, busy, onEdit, onCopy, onDelete, onTestModel, onRestoreAuto, onSetRoute, onPatch }) => {
  const { formatTimestamp } = useTimezone();
  const lastAccount = accountById.get(Number(binding.last_account_id));
  const lastName = binding.last_account_id ? (lastAccount ? accountName(lastAccount) : `账号 ${binding.last_account_id}`) : '—';
  return (
    <>
      <RoutingInspectorHeading title={codexBindingDisplayName(binding)}
        subtitle={row.special ? '独立于模型路由总开关' : '模型名精确匹配'} binding={binding} row={row} onTestModel={onTestModel} />
      <InspectorBody>
        <RoutingOverview binding={binding} row={row} busy={busy} onRestoreAuto={onRestoreAuto}>
          {row.special && <Property label="匹配" title="/v1/alpha/search · 仅支持 ChatGPT OAuth 账号">
            <span className="font-mono text-[12px]">/v1/alpha/search</span>
            <span className="text-fg-muted"> · 仅 OAuth</span>
          </Property>}
        </RoutingOverview>
        <AccountDetails binding={binding} row={row} busy={busy} onSetRoute={onSetRoute} onPatch={onPatch} formatTimestamp={formatTimestamp} />
        <InspectorSection title="最近命中">
          <PropertyList labelWidth={60}>
            <Property label="账号" truncate={false}>{lastName}</Property>
            <Property label="时间">{binding.last_decision_at ? formatTimestamp(binding.last_decision_at) : '—'}</Property>
            <Property label="结果" truncate={false}>{codexOutcomeLabel(binding.last_outcome)}</Property>
          </PropertyList>
        </InspectorSection>
      </InspectorBody>
      <RoutingInspectorActions binding={binding} row={row} busy={busy} onEdit={onEdit} onCopy={onCopy} onDelete={onDelete} />
    </>
  );
};

export default CodexRoutingInspector;
