import { Fragment, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { ChevronRight, Info } from 'lucide-react';
import RowMoreButton from '@components/desktop/RowMoreButton.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { useTimezone } from '@contexts/TimezoneContext.jsx';
import useAnchoredPanel from '@hooks/useAnchoredPanel.js';
import { MemberSymbol, RoutingStrategyMenu, RoutingTargetActions } from './RoutingStrategyMenu.jsx';
import { routingMemberMarker, routingPoolSummary } from './routingView.js';

const STATE_LABEL = {
  ok: '可调度', manual: '仅手动', limited: '冷却或受限', probe: '探测异常，仍可尝试', blocked: '不可用',
  inactive: '固定策略下不参与'
};

export const RoutingLegend = () => {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef(null);
  const panelRef = useRef(null);
  const position = useAnchoredPanel({ open, setOpen, triggerRef, panelRef, maxWidth: 212, placement: 'top' });
  return (
    <>
      <button type="button" ref={triggerRef} onClick={() => setOpen(!open)} aria-expanded={open}
        className="inline-flex shrink-0 items-center gap-1 hover:text-fg @max-[560px]:hidden">
        <Info size={12} />状态说明
      </button>
      {open && position && createPortal(
        <div ref={panelRef} style={position} className="fixed z-50 grid gap-2 rounded-lg border border-line bg-surface p-3 text-xs text-fg-body shadow-xl">
          {Object.entries(STATE_LABEL).map(([state, label]) => (
            <div key={state} className="flex items-center gap-2"><MemberSymbol state={state} />{label}</div>
          ))}
          <div className="flex items-center gap-2">
            <span className="routing-marker is-target"><MemberSymbol state="ok" /></span>外圈表示优选或固定目标
          </div>
        </div>, document.body
      )}
    </>
  );
};

const memberTitle = (member) => [
  member.name, member.reference, member.label, member.probeWarning && STATE_LABEL.probe, member.detail
].filter(Boolean).join(' · ');

const PoolSummary = ({ row, mode, showOrder }) => {
  const { health, members, targetId, dormant } = row;
  const { label, tone } = routingPoolSummary(row, mode);
  return (
    <span className="routing-summary">
      <span className="routing-dots" style={{ '--dot-count': members.length, '--dot-columns': Math.ceil(members.length / 2) }} aria-hidden="true">
        {members.map((member, index) => {
          const { target, state } = routingMemberMarker(member, mode, targetId);
          const order = showOrder ? `第 ${index + 1} 位` : `P${member.endpoint.priority}`;
          const role = target ? (mode === 'manual_fixed' ? '固定目标' : '优选目标') : '';
          const title = [order, memberTitle(member), role, state === 'inactive' && STATE_LABEL.inactive].filter(Boolean).join(' · ');
          return (
            <span key={member.id} title={title}
              className={`routing-marker${target ? ` is-target is-${mode}` : ''}`}>
              <MemberSymbol state={state} />
            </span>
          );
        })}
      </span>
      <span className={`ml-auto shrink-0 tabular-nums ${tone}`} title={dormant ? label : health.reason}>{label}</span>
    </span>
  );
};

const MemberRoster = ({ binding, row, showOrder, busy, onSetRoute }) => (
  <div className="routing-roster">
    <div className="mb-1 text-[11px] text-fg-muted">
      {showOrder ? '按账号尝试顺序' : '端点及优先级'} · 共 {row.members.length} 个
    </div>
    <ul>
      {row.members.map((member, index) => {
        const mode = binding.route_mode !== 'auto' && member.id === row.targetId ? binding.route_mode : '';
        return (
          <li key={member.id} className="group flex min-w-0 items-center gap-2 rounded px-1.5 py-1 hover:bg-surface focus-within:bg-surface">
            <span className="min-w-5 shrink-0 font-mono text-[11px] text-fg-muted">{showOrder ? index + 1 : `P${member.endpoint.priority}`}</span>
            <MemberSymbol member={member} />
            <span className={`min-w-0 flex-1 truncate text-xs ${mode ? 'font-semibold text-fg' : 'text-fg-body'}`} title={memberTitle(member)}>{member.name}</span>
            <span className="routing-member-actions">
              <span className="truncate text-[11px] text-fg-muted">{member.label}</span>
              <RoutingTargetActions member={member} busy={busy} currentMode={mode} onSetMode={next => onSetRoute(binding, next, member.id)} />
            </span>
          </li>
        );
      })}
    </ul>
  </div>
);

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
  if (mode === 'manual_preferred') return <span className="shrink-0 rounded border border-accent-line bg-accent-soft px-1.5 text-[11px] font-medium leading-4 text-accent">优选</span>;
  if (mode === 'manual_fixed') return <span className={`shrink-0 rounded border px-1.5 text-[11px] font-medium leading-4 ${blocked ? 'tone-rose' : 'tone-slate'}`}>固定</span>;
  return <span className="text-fg-muted">自动</span>;
};

const RecentHit = ({ name, at, outcomeLabel, outcomeTone }) => {
  const { formatListTimestamp, formatTimestamp } = useTimezone();
  const displayName = name || '';
  const displayTime = at ? formatListTimestamp(at) : '';
  const title = [displayName, at ? formatTimestamp(at) : '', outcomeLabel].filter(Boolean).join(' · ');
  const dotClass = OUTCOME_DOT_CLASSES[outcomeTone];
  if (!displayName && !displayTime && !dotClass) return null;
  return (
    <span className="routing-hit" title={title}>
      {dotClass && <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${dotClass}`} aria-hidden="true" />}
      <span className="truncate">{displayName || outcomeLabel}</span>
      {displayTime && <span className="shrink-0 tabular-nums">{displayTime}</span>}
    </span>
  );
};

const stopRowEvent = (event) => event.stopPropagation();
const controlEvents = { onClick: stopRowEvent, onDoubleClick: stopRowEvent, onKeyDown: event => {
  if (event.key !== 'Escape') event.stopPropagation();
} };

const RoutingRow = ({
  binding, row, label, selected, busy, active, showOrder, onSelect, onEdit, onPatch, onRowContextMenu,
  onSetRoute, onRestoreAuto, renderModel, hit, emptyMembers
}) => {
  const [expanded, setExpanded] = useState(false);
  const { enabled } = binding;
  const { members, health } = row;
  const expandable = members.length > 0;
  const open = expandable && expanded;
  const toggle = event => {
    event.stopPropagation();
    onSelect(binding.assignment_id);
    setExpanded(!expanded);
  };
  const toggleProps = { type: 'button', onClick: toggle, 'aria-expanded': open };
  return (
    <>
      <tr
        data-row-id={binding.assignment_id}
        data-health={health.level}
        aria-selected={selected}
        className={`routing-row ${row.dormant ? 'is-dormant' : ''} ${enabled ? '' : 'is-disabled'}`}
        onClick={() => onSelect(binding.assignment_id)}
        onDoubleClick={() => onEdit(binding)}
        onContextMenu={(event) => onRowContextMenu(event, binding)}
      >
        <td className="routing-model">
          <span className="routing-toggle-slot" {...controlEvents}>
            {expandable && <button {...toggleProps} aria-label={`${open ? '收起' : '展开'} ${label} 成员`}>
              <ChevronRight size={13} className={open ? 'rotate-90' : ''} />
            </button>}
          </span>
          <RoutingHealthDot health={health} />
          <div className={`routing-label flex-1 ${row.special ? 'is-special' : ''}`} title={[label, binding.note].filter(Boolean).join('\n')}>
            {renderModel(binding)}
          </div>
        </td>
        <td {...controlEvents} className="routing-choice">
          <RoutingStrategyMenu key={String(active)} {...{ binding, row, label, busy, showOrder, onSelect, onSetRoute, onRestoreAuto }} />
        </td>
        <td className="routing-pool">
          {expandable ? (
            <button {...toggleProps} aria-label={`${open ? '收起' : '查看'} ${label} 全部成员，${members.length} 个，${row.dormant && enabled ? '休眠中' : health.reason}`}
              onDoubleClick={stopRowEvent}
              className="block w-full min-w-0 rounded text-left hover:bg-surface-mut">
              <PoolSummary row={row} mode={binding.route_mode} showOrder={showOrder} />
            </button>
          ) : <span className="text-danger">{emptyMembers}</span>}
        </td>
        <td className="routing-last"><RecentHit {...hit} /></td>
        <td className="routing-controls" {...controlEvents}>
          <Switch checked={enabled} disabled={busy} label={`启用映射 ${label}`} onChange={next => onPatch(binding, { enabled: next })} />
          <RowMoreButton label={`${label}更多操作`} onOpenMenu={event => onRowContextMenu(event, binding)} />
        </td>
      </tr>
      {open && <tr><td colSpan={5}><MemberRoster {...{ binding, row, showOrder, busy, onSetRoute }} /></td></tr>}
    </>
  );
};

export const RoutingTable = ({
  bindings, rowDetails, enabled, specialAlwaysActive = false, selectedId, displayName, memberLabel, renderSpecialDetail, recentHit, ...rowProps
}) => {
  const grouped = bindings.some((binding) => rowDetails.get(binding.assignment_id).special);
  const specialGroupLabel = `特殊工具路由 · ${specialAlwaysActive ? '不受模型路由总开关控制' : '优先于按模型路由'}`;
  const modelGroupLabel = `按模型路由${enabled === false ? ' · 总开关已关闭（休眠中）' : ''}`;
  return (
    <table className="routing-table">
      <thead>
        <tr>
          <th>模型 / 规则</th>
          <th>策略与目标</th>
          <th>{memberLabel}</th>
          <th className="routing-last">最近命中</th>
          <th>启用</th>
        </tr>
      </thead>
      <tbody>
        {bindings.map((binding, index) => {
          const row = rowDetails.get(binding.assignment_id);
          const startsGroup = grouped && (index === 0 || row.special !== rowDetails.get(bindings[index - 1].assignment_id).special);
          return (
            <Fragment key={binding.assignment_id}>
              {startsGroup && (
                <tr className="routing-group">
                  <td colSpan={5}>
                    <span className="shrink-0">{row.special ? specialGroupLabel : modelGroupLabel}</span>
                    {row.special && renderSpecialDetail(binding)}
                  </td>
                </tr>
              )}
              <RoutingRow {...rowProps} binding={binding} row={row} label={displayName(binding)}
                selected={selectedId === binding.assignment_id} hit={recentHit(binding)} />
            </Fragment>
          );
        })}
      </tbody>
    </table>
  );
};
