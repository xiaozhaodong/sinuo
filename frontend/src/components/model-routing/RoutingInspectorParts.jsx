import { AlertTriangle, Copy, Pencil, Play, Trash2 } from 'lucide-react';
import { MemberSymbol, RoutingTargetActions } from './RoutingStrategyMenu.jsx';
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

export const RoutingMemberRow = ({ member, order, subtitle, detail, currentMode, busy, onSetMode, onToggleAuto }) => (
  <li className="group flex min-w-0 items-start gap-1.5 px-2 py-2 hover:bg-surface-sub focus-within:bg-surface-sub">
    {order !== undefined && <span className="mt-px shrink-0 font-mono text-[10.5px] text-fg-muted">{order}</span>}
    <div className="min-w-0 flex-1 text-[11px] text-fg-muted">
      <div className="flex min-w-0 items-center gap-1.5">
        <MemberSymbol member={member} />
        <span className={`selectable min-w-0 flex-1 truncate text-xs ${currentMode ? 'font-semibold text-fg' : 'font-medium text-fg-body'}`}
          title={[member.name, member.reference].filter(Boolean).join(' · ')}>{member.name}</span>
        <span className="routing-member-actions">
          <span className="flex items-center gap-1">
            {currentMode && <RoutingModeTag mode={currentMode} />}
            {member.reference && <span className="font-mono text-[10.5px]">{member.reference}</span>}
          </span>
          <RoutingTargetActions {...{ member, busy, currentMode, onSetMode }} />
        </span>
      </div>
      <div className="mt-0.5 flex min-w-0 items-center gap-1">
        {subtitle && <span className="min-w-0 flex-1 truncate" title={subtitle}>{subtitle}</span>}
        <span className={`shrink-0 rounded border px-1 text-[10.5px] ${member.probeWarning ? 'tone-amber' : member.tone}`}>{member.label}</span>
      </div>
      {onToggleAuto && (
        <button type="button" disabled={busy || !member.selectable} onClick={onToggleAuto}
          className="mt-0.5 text-accent hover:underline disabled:opacity-45">
          {member.paused ? '恢复参与自动' : '暂停自动'}
        </button>
      )}
      {detail && <p className="selectable mt-0.5 break-words">{detail}</p>}
    </div>
  </li>
);

export const RoutingInspectorActions = ({ binding, row, busy, onEdit, onCopy, onDelete }) => (
  <InspectorFooter>
    <Button variant="secondary" size="sm" icon={Pencil} disabled={busy} onClick={() => onEdit(binding)}>编辑…</Button>
    {!row.special && <Button variant="secondary" size="sm" icon={Copy} disabled={busy} onClick={() => onCopy(binding)}>复制</Button>}
    <span className="flex-1" />
    <ToolbarButton icon={Trash2} title="删除映射" disabled={busy} onClick={() => onDelete(binding)} />
  </InspectorFooter>
);
