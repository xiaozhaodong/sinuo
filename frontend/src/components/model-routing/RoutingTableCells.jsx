import { Fragment } from 'react';
import RowMoreButton from '@components/desktop/RowMoreButton.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { useTimezone } from '@contexts/TimezoneContext.jsx';
import { splitRoutingMembers } from './routingView.js';

const MEMBER_CLASS = 'rounded border px-1.5 text-[11px] leading-[18px]';

export const MemberChipsCell = ({ members, emptyText }) => {
  const { visible, hidden, overflowTone } = splitRoutingMembers(members);
  return (
    <td className="max-w-[300px]">
      <div className="-m-0.5 flex flex-nowrap items-center gap-1.5 overflow-hidden p-0.5">
        {visible.map((member) => (
          <span key={member.key} title={member.title} className={`${MEMBER_CLASS} inline-flex min-w-0 max-w-[128px] items-center gap-1 ${member.tone} ${member.className || ''}`}>
            {member.prefix && <span className="shrink-0 font-mono text-[10.5px] opacity-65">{member.prefix}</span>}
            <span className="truncate">{member.label}</span>
          </span>
        ))}
        {hidden.length > 0 && (
          <span
            title={hidden.map((member) => member.title).join('\n')}
            className={`${MEMBER_CLASS} shrink-0 ${overflowTone}`}
          >
            +{hidden.length}
          </span>
        )}
        {members.length === 0 && <span className="text-danger">{emptyText}</span>}
      </div>
    </td>
  );
};

const OUTCOME_DOT_CLASSES = {
  success: 'bg-success-solid',
  neutral: 'bg-fg-subtle',
  danger: 'bg-danger-solid'
};

const HEALTH_DOT = {
  ok: 'bg-success-solid',
  warn: 'bg-warn-solid',
  danger: 'bg-danger-solid',
  disabled: 'border border-line-strong bg-transparent'
};

export const RoutingHealthDot = ({ health }) => (
  <span role="img" aria-label={health.reason} title={health.reason} className={`block h-[7px] w-[7px] shrink-0 rounded-full ${HEALTH_DOT[health.level]}`} />
);

export const RoutingModeTag = ({ mode, blocked = false }) => {
  if (mode === 'manual_preferred') return <span className="tone-indigo shrink-0 rounded border px-1.5 text-[11px] font-medium leading-4">优选</span>;
  if (mode === 'manual_fixed') return <span className={`tone-rose shrink-0 rounded border px-1.5 text-[11px] font-medium leading-4 ${blocked ? 'font-semibold' : ''}`}>固定</span>;
  return <span className="text-fg-muted">自动</span>;
};

const StrategyCell = ({ binding, row }) => (
  <td className="max-w-[180px]" title={row.health.fixedBlocked ? row.health.reason : row.targetName || undefined}>
    <div className="flex min-w-0 items-center gap-1.5 text-[12px]">
      <RoutingModeTag mode={binding.route_mode} blocked={row.health.fixedBlocked} />
      {binding.route_mode !== 'auto' && (
        <>
          <span aria-hidden="true" className="shrink-0 text-fg-subtle">→</span>
          <span className={`min-w-0 truncate ${row.health.fixedBlocked ? 'font-medium text-danger' : 'text-fg-body'}`}>{row.targetName || '未指定'}</span>
        </>
      )}
    </div>
  </td>
);

export const RecentHitCell = ({ name, at, outcomeLabel, outcomeTone }) => {
  const { formatListTimestamp, formatTimestamp } = useTimezone();
  const displayName = name || '';
  const displayTime = at ? formatListTimestamp(at) : '';
  const text = [displayName, displayTime].filter(Boolean).join(' · ') || '—';
  const title = [displayName, at ? formatTimestamp(at) : '', outcomeLabel].filter(Boolean).join(' · ');
  const dotClass = OUTCOME_DOT_CLASSES[outcomeTone];

  return (
    <td className="max-w-[175px] text-[11.5px] text-fg-muted @max-[720px]:hidden" title={title || undefined}>
      <div className="flex min-w-0 items-center gap-1.5">
        {dotClass && (displayName || displayTime) && <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass}`} aria-hidden="true" />}
        <span className="truncate tabular-nums">{text}</span>
      </div>
    </td>
  );
};

const stopRowEvent = (event) => event.stopPropagation();

export const RoutingTable = ({
  bindings, rowDetails, enabled, specialAlwaysActive = false, showOrder = false, selectedId, busy, onSelect, onEdit, onPatch, onRowContextMenu,
  displayName, memberLabel, emptyMembers, renderModel, recentHit
}) => {
  const grouped = bindings.some((binding) => rowDetails.get(binding.assignment_id).special)
    && bindings.some((binding) => !rowDetails.get(binding.assignment_id).special);
  const specialGroupLabel = `特殊工具路由 · ${specialAlwaysActive ? '不受模型路由总开关控制' : '优先于按模型路由'}`;
  const modelGroupLabel = `按模型路由${enabled === false ? ' · 总开关已关闭（休眠中）' : ''}`;
  return (
    <table className="desk-table min-w-[540px]">
      <thead>
        <tr>
          <th className="w-[22px]" aria-label="状态" />
          <th>模型 / 规则</th>
          <th>{memberLabel}</th>
          <th>策略与目标</th>
          <th className="@max-[720px]:hidden">最近命中</th>
          <th className="w-12">启用</th>
          <th className="w-9" aria-label="更多操作" />
        </tr>
      </thead>
      <tbody>
        {bindings.map((binding, index) => {
          const row = rowDetails.get(binding.assignment_id);
          const startsGroup = grouped && (index === 0 || row.special !== rowDetails.get(bindings[index - 1].assignment_id).special);
          const label = displayName(binding);
          return (
            <Fragment key={binding.assignment_id}>
              {startsGroup && <tr className="desk-group"><td colSpan={7}>{row.special ? specialGroupLabel : modelGroupLabel}</td></tr>}
              <tr
                data-row-id={binding.assignment_id}
                aria-selected={selectedId === binding.assignment_id}
                className={`cursor-default ${row.dormant ? 'opacity-60 hover:opacity-100 focus-within:opacity-100 aria-selected:opacity-100' : ''} ${binding.enabled ? '' : 'text-fg-subtle'}`}
                onClick={() => onSelect(binding.assignment_id)}
                onDoubleClick={() => onEdit(binding)}
                onContextMenu={(event) => onRowContextMenu(event, binding)}
              >
                <td className="w-[22px]"><RoutingHealthDot health={row.health} /></td>
                <td className="max-w-[240px]" title={[label, binding.note].filter(Boolean).join('\n')}>
                  <div className="flex min-w-0 items-center gap-1.5">
                    {renderModel(binding)}
                  </div>
                </td>
                <MemberChipsCell members={row.members.map((member, memberIndex) => ({
                  key: member.id,
                  prefix: showOrder ? `${memberIndex + 1}` : '',
                  label: member.name,
                  tone: member.tone,
                  title: [member.name, member.reference, member.label, member.detail].filter(Boolean).join(' · '),
                  className: binding.route_mode !== 'auto' && member.id === row.targetId ? 'font-semibold ring-1 ring-accent-ring' : ''
                }))} emptyText={emptyMembers} />
                <StrategyCell binding={binding} row={row} />
                <RecentHitCell {...recentHit(binding)} />
                <td onClick={stopRowEvent} onDoubleClick={stopRowEvent} onKeyDown={stopRowEvent}>
                  <Switch checked={binding.enabled} disabled={busy} label={`启用映射 ${label}`} onChange={(nextEnabled) => onPatch(binding, { enabled: nextEnabled })} />
                </td>
                <td className="text-right" onClick={stopRowEvent} onDoubleClick={stopRowEvent} onKeyDown={stopRowEvent}>
                  <RowMoreButton label={`${label}更多操作`} onOpenMenu={(event) => onRowContextMenu(event, binding)} />
                </td>
              </tr>
            </Fragment>
          );
        })}
      </tbody>
    </table>
  );
};
