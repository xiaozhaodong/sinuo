import { useId, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Check, ChevronDown, LockKeyhole, Search, Shuffle, Star } from 'lucide-react';
import useAnchoredPanel from '@hooks/useAnchoredPanel.js';
import { isListNavigationKey, nextListId } from '@components/desktop/listNavigation.js';
import { canSetRoutingTarget, routingMemberState } from './routingView.js';

const MODES = {
  auto: { name: '自动', hint: '自动选路', icon: Shuffle },
  manual_preferred: { name: '优选', hint: '可回退', icon: Star },
  manual_fixed: { name: '固定', hint: '不回退', icon: LockKeyhole }
};

export const MemberSymbol = ({ member, state = routingMemberState(member) }) => (
  <span className={`routing-symbol is-${state}`} aria-hidden="true" />
);

export const RoutingTargetActions = ({ member, busy, currentMode, onSetMode }) => (
  <span className="flex shrink-0 items-center gap-1">
    {['manual_preferred', 'manual_fixed'].map(mode => {
      const { icon: Icon, name, hint } = MODES[mode];
      const selected = currentMode === mode;
      return (
        <button key={mode} type="button" aria-label={`${name} ${member.name}`} aria-pressed={selected}
          className="inline-flex h-[22px] items-center gap-0.5 rounded border border-line bg-surface px-1.5 text-[11px] text-fg-muted hover:border-accent-line hover:text-accent aria-pressed:bg-surface-emph aria-pressed:text-fg disabled:opacity-50"
          disabled={busy || !canSetRoutingTarget(member, mode)}
          title={member.paused && mode === 'manual_preferred' ? '已暂停自动调度，请先恢复' : `${name} · ${hint}`}
          onClick={() => { if (!selected) onSetMode(mode); }}>
          <Icon size={10} />{name}
        </button>
      );
    })}
  </span>
);

const StrategyOptions = ({ binding, row, showOrder, busy, onChoose }) => {
  const [mode, setMode] = useState(binding.route_mode);
  const [query, setQuery] = useState('');
  const needle = query.trim().toLowerCase();
  const candidates = row.members.map((member, index) => ({ member, index })).filter(({ member }) =>
    !needle || [member.name, member.reference, member.label].some(text => text?.toLowerCase().includes(needle))
  );
  return (
    <>
      <div className="grid shrink-0 grid-cols-3 gap-1 border-b border-line bg-inspector p-2">
        {Object.entries(MODES).map(([value, { name, hint }]) => (
          <button type="button" key={value} disabled={busy} aria-pressed={mode === value}
            className="rounded-md border border-transparent py-1 text-xs font-medium text-fg-body hover:bg-surface-mut aria-pressed:border-accent-line aria-pressed:bg-accent-soft aria-pressed:text-accent"
            onClick={() => {
              if (value === 'auto') onChoose(value);
              else setMode(value);
            }}>
            {name}<span className="block text-[10.5px] font-normal opacity-80">{hint}</span>
          </button>
        ))}
      </div>
      {mode === 'auto' ? (
        <p className="p-3 text-xs leading-5 text-fg-muted">
          {showOrder ? '按账号顺序自动调度。' : '根据端点优先级与可用状态自动调度。'}选择「优选」或「固定」后点选目标。
        </p>
      ) : (
        <>
          {row.members.length > 4 && (
            <label className="flex shrink-0 items-center gap-2 border-b border-line px-3 py-2 text-fg-muted">
              <Search size={13} />
              <input type="search" aria-label="筛选候选目标" className="min-w-0 flex-1 bg-transparent text-xs text-fg outline-none"
                placeholder={`筛选 ${row.members.length} 个候选目标…`} value={query} onChange={e => setQuery(e.target.value)} />
            </label>
          )}
          <div className="min-h-0 overflow-y-auto p-1">
            {candidates.length === 0 && <div className="p-3 text-center text-xs text-fg-muted">没有匹配的成员</div>}
            {candidates.map(({ member, index }) => {
              const selected = binding.route_mode === mode && row.targetId === member.id;
              const label = member.paused && mode === 'manual_preferred' ? '已暂停自动调度，需先恢复才能优选' : member.label;
              return (
                <button key={member.id} type="button" disabled={busy || !canSetRoutingTarget(member, mode)}
                  className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-fg-body hover:bg-surface-mut aria-pressed:bg-accent-soft disabled:opacity-50"
                  aria-pressed={selected} title={[member.name, label, member.detail].filter(Boolean).join(' · ')}
                  onClick={() => onChoose(mode, member.id)}>
                  <span className="shrink-0 font-mono text-[11px] text-fg-muted">{showOrder ? index + 1 : `P${member.endpoint.priority}`}</span>
                  <MemberSymbol member={member} />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium">{member.name}</span>
                    <span className="block truncate text-[11px] text-fg-muted">{label}</span>
                  </span>
                  {selected && <Check size={14} className="shrink-0 text-accent" />}
                </button>
              );
            })}
          </div>
        </>
      )}
    </>
  );
};

const navigateOptions = event => {
  if (event.key === 'Escape') return;
  event.stopPropagation();
  if (!isListNavigationKey(event.key) || event.target.tagName === 'INPUT') return;
  event.preventDefault();
  const buttons = [...event.currentTarget.querySelectorAll('button:enabled')];
  const next = nextListId(buttons, event.target, event.key);
  next?.focus({ preventScroll: true });
  next?.scrollIntoView({ block: 'nearest' });
};

export const RoutingStrategyMenu = ({ binding, row, label, busy, showOrder, onSelect, onSetRoute, onRestoreAuto }) => {
  const triggerRef = useRef(null);
  const panelRef = useRef(null);
  const panelId = useId();
  const [open, setOpen] = useState(false);
  const [placement, setPlacement] = useState('bottom');
  const position = useAnchoredPanel({ open, setOpen, triggerRef, panelRef, maxWidth: 326, placement });
  const visible = open && Boolean(position);
  useLayoutEffect(() => {
    if (visible) panelRef.current.querySelector('button[aria-pressed="true"]')?.focus({ preventScroll: true });
  }, [visible]);
  const mode = binding.route_mode;
  const { icon: Icon, name } = MODES[mode] || MODES.auto;
  const target = mode === 'auto' ? '' : row.targetName || '未指定';
  const tone = row.health.fixedBlocked ? 'blocked' : row.health.preferredFallback ? 'degraded' : mode;
  const choose = (next, targetId) => {
    setOpen(false);
    triggerRef.current?.focus();
    if (busy || (next === mode && (next === 'auto' || targetId === row.targetId))) return;
    if (next === 'auto') onRestoreAuto(binding);
    else onSetRoute(binding, next, targetId);
  };
  return (
    <>
      <button type="button" ref={triggerRef} disabled={busy} aria-haspopup="dialog" aria-expanded={open}
        aria-controls={open ? panelId : undefined} aria-label={`${label} 策略与目标 ${name} ${target}`.trim()}
        title={[name, target, '点击更改策略与目标'].filter(Boolean).join(' · ')}
        className={`routing-strategy is-${tone}`}
        onClick={event => {
          onSelect(binding.assignment_id);
          const rect = event.currentTarget.getBoundingClientRect();
          setPlacement(rect.bottom + 380 > window.innerHeight && rect.top > window.innerHeight / 2 ? 'top' : 'bottom');
          setOpen(!open);
        }}>
        <Icon size={12} />
        <span className="shrink-0 font-medium">{name}{showOrder && mode === 'auto' && ' · 顺位'}</span>
        {target && <><span aria-hidden="true" className="opacity-50">·</span><span className="truncate">{target}</span></>}
        <ChevronDown size={12} className="opacity-60" />
      </button>
      {visible && createPortal(
        <div ref={panelRef} id={panelId} role="dialog" aria-label={`${label} 策略与目标`}
          className="fixed z-50 flex flex-col overflow-hidden rounded-xl border border-line bg-surface shadow-xl"
          style={{ ...position, maxHeight: Math.min(380, position.maxHeight) }}
          onBlur={e => { if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget) && e.relatedTarget !== triggerRef.current) setOpen(false); }}
          onContextMenu={event => event.stopPropagation()} onKeyDown={navigateOptions}>
          <StrategyOptions binding={binding} row={row} showOrder={showOrder} busy={busy} onChoose={choose} />
        </div>, document.body
      )}
    </>
  );
};
