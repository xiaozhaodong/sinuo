import { AlertTriangle, Copy, LockKeyhole, Pencil, Play, Route, Trash2 } from 'lucide-react';
import { Button } from '@components/ui';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import { InspectorFooter, InspectorHeader, InspectorSection, Property, PropertyList } from '@components/desktop/Inspector.jsx';
import { RoutingModeTag } from './RoutingTableCells.jsx';

export const RoutingInspectorHeading = ({ title, subtitle, binding, row, onTestModel }) => (
  <>
    <InspectorHeader title={title} subtitle={row.dormant ? `${subtitle} · 休眠中` : subtitle}
      badges={!row.special && (
        <Button variant="secondary" size="sm" icon={Play} className="ml-auto shrink-0" onClick={() => onTestModel(binding.model)}>试算</Button>
      )} />
    {row.health.level === 'danger' && (
      <div role="alert" className="tone-rose mx-4 mt-2 flex shrink-0 items-start gap-1.5 rounded-md border px-2.5 py-2 text-xs">
        <AlertTriangle size={14} className="mt-0.5 shrink-0" />{row.health.reason}
      </div>
    )}
  </>
);

export const RoutingOverview = ({ binding, row, busy, onRestoreAuto, children }) => (
  <InspectorSection title="映射概览" action={binding.route_mode !== 'auto' && (
    <button type="button" className="shrink-0 text-[11.5px] text-accent hover:underline disabled:opacity-50" disabled={busy} onClick={() => onRestoreAuto(binding)}>恢复自动</button>
  )}>
    <PropertyList labelWidth={60} align="start">
      {children}
      <Property label="状态">{binding.enabled ? (row.dormant ? '已启用 · 休眠中' : '已启用') : '已停用'}</Property>
      <Property label="策略" truncate={false}>
        <span className="flex flex-wrap items-center gap-1.5">
          <RoutingModeTag mode={binding.route_mode} blocked={row.health.fixedBlocked} />
          {binding.route_mode !== 'auto' && (
            <span className={`selectable break-all ${row.health.fixedBlocked ? 'text-danger' : ''}`}>→ {row.targetName || '未指定'}</span>
          )}
        </span>
      </Property>
      {binding.note && <Property label="备注" truncate={false}><span className="selectable break-words">{binding.note}</span></Property>}
    </PropertyList>
  </InspectorSection>
);

const MEMBER_DOT = {
  'tone-emerald': 'bg-success-solid',
  'tone-amber': 'bg-warn-solid',
  'tone-rose': 'bg-danger-solid'
};

const MEMBER_ACTION_CLASS = 'inline-flex h-[22px] items-center gap-0.5 rounded border px-1.5 text-[11px] transition-colors disabled:opacity-45';

export const RoutingMemberRow = ({ member, order, subtitle, detail, currentMode, busy, onSetMode, onToggleAuto }) => {
  const preferredActive = currentMode === 'manual_preferred';
  const fixedActive = currentMode === 'manual_fixed';
  const preferredDisabled = busy || !member.selectable || member.paused;
  const fixedDisabled = busy || !member.selectable;
  return (
    <li className="group flex min-w-0 items-center gap-2 px-2.5 py-2 hover:bg-surface-sub focus-within:bg-surface-sub">
      {order !== undefined && <span className="w-3.5 shrink-0 self-start pt-[2px] text-center font-mono text-[11px] text-fg-subtle">{order}</span>}
      <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 self-start rounded-full ${MEMBER_DOT[member.tone]} mt-[6px]`} />
      <div className="min-w-0 flex-1 text-[11.5px]">
        <div className="flex min-w-0 items-baseline gap-1.5">
          <span className={`selectable truncate text-xs font-medium ${currentMode ? 'text-accent' : 'text-fg'}`} title={member.name}>{member.name}</span>
          {member.reference && <span className="shrink-0 font-mono text-[10.5px] text-fg-muted">{member.reference}</span>}
        </div>
        {subtitle && <p className="truncate text-fg-muted" title={subtitle}>{subtitle}</p>}
        <div className="mt-1 flex flex-wrap items-center gap-1.5">
          <span className={`rounded border px-1.5 text-[10.5px] leading-4 ${member.tone}`}>{member.label}</span>
          {onToggleAuto && <button type="button" disabled={busy || !member.selectable} onClick={onToggleAuto}
            className="text-[11px] text-accent hover:underline disabled:opacity-45">
            {member.paused ? '恢复参与自动' : '暂停自动'}
          </button>}
        </div>
        {detail && <p className="selectable mt-1 break-words text-fg-muted">{detail}</p>}
      </div>
      <div className="grid shrink-0 justify-items-end">
        {currentMode && (
          <span className="pointer-events-none col-start-1 row-start-1 self-center transition-opacity group-hover:opacity-0 group-focus-within:opacity-0">
            <RoutingModeTag mode={currentMode} />
          </span>
        )}
        <div className="pointer-events-none col-start-1 row-start-1 flex items-center gap-1 opacity-0 transition-opacity group-hover:pointer-events-auto group-hover:opacity-100 group-focus-within:pointer-events-auto group-focus-within:opacity-100">
          <button type="button"
            className={`${MEMBER_ACTION_CLASS} ${preferredActive ? 'tone-indigo font-medium' : 'border-line bg-surface text-fg-muted hover:border-accent-line hover:text-accent'}`}
            disabled={preferredDisabled}
            aria-label={`优选 ${member.name}`} title={member.paused ? '已暂停自动调度，请先恢复' : '优先使用此成员'}
            onClick={() => { if (!preferredActive) onSetMode('manual_preferred'); }}>
            <Route size={10} />优选
          </button>
          <button type="button"
            className={`${MEMBER_ACTION_CLASS} ${fixedActive ? 'tone-rose font-medium' : 'border-line bg-surface text-fg-muted hover:border-danger-line hover:text-danger'}`}
            disabled={fixedDisabled}
            aria-label={`固定 ${member.name}`} title={member.paused ? '暂停自动调度的成员仍可固定' : '仅使用此成员'}
            onClick={() => { if (!fixedActive) onSetMode('manual_fixed'); }}>
            <LockKeyhole size={10} />固定
          </button>
        </div>
      </div>
    </li>
  );
};

export const RoutingInspectorActions = ({ binding, row, busy, onEdit, onCopy, onDelete }) => (
  <InspectorFooter>
    <Button variant="secondary" size="sm" icon={Pencil} disabled={busy} onClick={() => onEdit(binding)}>编辑…</Button>
    {!row.special && <Button variant="secondary" size="sm" icon={Copy} disabled={busy} onClick={() => onCopy(binding)}>复制</Button>}
    <span className="flex-1" />
    <ToolbarButton icon={Trash2} title="删除映射" disabled={busy} onClick={() => onDelete(binding)} />
  </InspectorFooter>
);
