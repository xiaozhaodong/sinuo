// ============================================
// HistoryReport & 统一工作流共享 UI 原语
// 供 CodexClientAccess Sheet、HistorySyncSheet 与客户端接入页共用
// ============================================

import { useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronRight,
  History,
  Info
} from 'lucide-react';
import {
  buildConfigDiffLines,
  extractStoreClientBadges,
  formatBytesMiB,
  shortenHomePath,
  splitFilePath
} from './codexAccessFormat.js';
import { StoreFacts } from './SyncProgress.jsx';

const CALLOUT_STYLES = {
  warn: {
    box: 'border-warn-line bg-warn-soft text-warn',
    Icon: AlertTriangle
  },
  danger: {
    box: 'border-danger-line bg-danger-soft text-danger',
    Icon: AlertCircle
  },
  success: {
    box: 'border-success-line bg-success-soft text-success',
    Icon: CheckCircle2
  },
  info: {
    box: 'border-info-line bg-info-soft text-info',
    Icon: Info
  }
};

export function Callout({ tone = 'info', icon, title, children, actions = null, role, className = '' }) {
  const meta = CALLOUT_STYLES[tone] || CALLOUT_STYLES.info;
  const Icon = icon || meta.Icon;
  return (
    <div
      role={role || (tone === 'danger' ? 'alert' : undefined)}
      className={`flex items-start gap-2.5 rounded-[10px] border px-3 py-2.5 text-xs leading-relaxed ${meta.box} ${className}`}
    >
      <Icon size={15} className="mt-0.5 shrink-0" />
      <div className="min-w-0 flex-1">
        {title && <div className="mb-0.5 text-[12.5px] font-semibold">{title}</div>}
        <div className="whitespace-pre-line break-words">{children}</div>
        {actions && <div className="mt-2 flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
    </div>
  );
}

export function WorkflowStepper({ step = 1 }) {
  const items = [
    { n: 1, label: '核对影响' },
    { n: 2, label: '执行同步' },
    { n: 3, label: '完成核验' }
  ];
  return (
    <div className="flex shrink-0 items-center gap-2 border-b border-line bg-surface-sub px-4 py-2 text-[11.5px]">
      {items.map((item, idx) => {
        const done = item.n < step;
        const active = item.n === step;
        return (
          <div key={item.n} className="contents">
            <div className={`inline-flex items-center gap-1.5 ${
              done ? 'font-medium text-success' : active ? 'font-semibold text-fg' : 'text-fg-subtle'
            }`}>
              <span className={`grid h-[18px] w-[18px] place-items-center rounded-full text-[10.5px] font-semibold ${
                done
                  ? 'bg-success-solid text-white'
                  : active
                    ? 'bg-accent-solid text-white'
                    : 'border border-line-strong bg-surface text-fg-muted'
              }`}>
                {done ? <Check size={11} strokeWidth={2.5} /> : item.n}
              </span>
              <span>{item.label}</span>
            </div>
            {idx < items.length - 1 && (
              <span className={`h-px max-w-14 flex-1 ${step > item.n ? 'bg-success-solid' : 'bg-line'}`} />
            )}
          </div>
        );
      })}
    </div>
  );
}

export function KpiGrid({ items = [] }) {
  if (!items.length) return null;
  const cols = items.length === 2 ? 'grid-cols-2' : 'grid-cols-3';
  return (
    <div className={`grid divide-x divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface ${cols}`}>
      {items.map((item, index) => (
        <div key={item.label || index} className="min-w-0 px-3.5 py-3">
          <div className="text-[11.5px] text-fg-muted">{item.label}</div>
          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[13.5px] font-semibold tabular-nums text-fg">
            {item.value}
          </div>
          {item.sub && (
            <div className="mt-0.5 break-words text-[11.5px] leading-snug text-fg-muted">{item.sub}</div>
          )}
        </div>
      ))}
    </div>
  );
}

export function DisclosureRow({
  title,
  meta = null,
  defaultOpen = false,
  controlledOpen,
  onToggle,
  muted = false,
  indented = false,
  children
}) {
  const [localOpen, setLocalOpen] = useState(defaultOpen);
  const open = controlledOpen !== undefined ? controlledOpen : localOpen;
  const toggle = () => {
    if (onToggle) onToggle(!open);
    else setLocalOpen((prev) => !prev);
  };
  return (
    <div>
      <button
        type="button"
        onClick={toggle}
        aria-expanded={open}
        className={`flex w-full items-center gap-2 py-2.5 text-left transition-colors hover:bg-surface-sub ${
          indented ? 'pl-7 pr-3.5 text-xs' : 'px-3.5 text-[12.5px]'
        }`}
      >
        <ChevronRight
          size={14}
          className={`shrink-0 text-fg-muted transition-transform duration-150 ${open ? 'rotate-90' : ''}`}
        />
        <span className={muted ? 'text-fg-muted' : 'font-medium text-fg'}>{title}</span>
        {meta && (
          <span className="ml-auto flex shrink-0 items-center gap-1.5 text-[11.5px] text-fg-muted">
            {meta}
          </span>
        )}
      </button>
      {open && (
        <div className={`pb-3 text-xs text-fg-body ${indented ? 'pl-7 pr-3.5' : 'px-3.5'}`}>
          {children}
        </div>
      )}
    </div>
  );
}

export function TomlDiffDisclosure({ report, operation, defaultOpen = true }) {
  const diff = report?.diff || [];
  const discovery = report?.history?.discovery;
  const configPaths = [
    ...new Set([
      ...(report?.configPaths || []),
      ...(discovery?.configPaths || []),
      ...diff.map((row) => row.file)
    ].filter(Boolean))
  ];
  const fileCount = configPaths.length;
  const changeCount = diff.length;
  const primaryName = fileCount === 1 ? splitFilePath(configPaths[0]).file : fileCount > 1 ? `${fileCount} 份配置` : 'config.toml';

  return (
    <DisclosureRow
      title="客户端配置差异"
      defaultOpen={defaultOpen}
      meta={(
        <>
          <span className="font-mono">{primaryName}</span>
          <span>· {changeCount > 0 ? `${changeCount} 处改动` : '无字段变更'}</span>
        </>
      )}
    >
      <div className="space-y-2.5">
        {configPaths.map((file) => {
          const rows = diff.filter((row) => row.file === file);
          const diffLines = buildConfigDiffLines(rows);
          const toml = report?.configTOML?.[file];
          const replaced = rows.filter((row) => row.before && row.before !== '（缺省）' && row.after && row.after !== '（缺省）');
          return (
            <div key={file} className="overflow-hidden rounded-lg border border-line bg-surface">
              <div className="flex items-center justify-between gap-2 border-b border-line-soft bg-surface-sub px-2.5 py-1.5 text-[11.5px] text-fg-muted">
                <span className="selectable truncate font-mono" title={file}>{shortenHomePath(file)}</span>
                <span className="tone-indigo shrink-0 rounded border px-1.5 text-[10.5px] leading-[17px]">脱敏预览</span>
              </div>
              {diffLines.length > 0 && (
                <pre className="selectable m-0 overflow-x-auto py-1.5 font-mono text-[11.5px] leading-relaxed">
                  {diffLines.map((line, i) => (
                    <span
                      key={i}
                      className={`block whitespace-pre px-2.5 ${
                        line.kind === 'del'
                          ? 'bg-danger-soft/80 text-danger'
                          : line.kind === 'add'
                            ? 'bg-success-soft/80 text-success'
                            : 'text-fg-muted'
                      }`}
                    >
                      {line.text}
                    </span>
                  ))}
                </pre>
              )}
              {replaced.length > 0 && (
                <div className="border-t border-line-soft bg-pane/50 px-2.5 py-1.5 text-[11px] text-fg-muted">
                  {replaced.map((row) => (
                    <div key={row.key} className="break-all">
                      替换 <code className="font-mono text-fg-body">{row.key}</code> · {row.before} → {row.after}
                    </div>
                  ))}
                </div>
              )}
              {toml && (
                <details className="border-t border-line-soft px-2.5 py-1.5 text-[11.5px] text-fg-muted">
                  <summary className="cursor-pointer select-none hover:text-fg">查看完整脱敏配置段</summary>
                  <pre className="selectable mt-1.5 max-h-48 overflow-auto rounded bg-pane p-2 font-mono text-[11px] leading-relaxed text-fg-body">
                    {toml}
                  </pre>
                </details>
              )}
            </div>
          );
        })}
        {!configPaths.length && (
          <p className="text-xs text-fg-muted">
            {report?.currentProvider || '缺省'}{report?.target ? ` → ${report.target}` : ''}
          </p>
        )}
        {operation === 'detach' && (
          <p className="text-[11.5px] text-fg-muted">解除接入时会保留主端口 provider 表及其入口令牌，避免影响其他配置文件引用。</p>
        )}
      </div>
    </DisclosureRow>
  );
}

export function StoresLogsDisclosure({ report, defaultOpen = false }) {
  if (!report) return null;
  const stores = report.stores || [];
  const logs = report.logs;
  const isPreview = report.state === 'preview';
  const settled = ['complete', 'partial', 'blocked', 'verified'].includes(report.state);
  const autoOpen = defaultOpen || Boolean(logs?.grownFiles > 0) || Boolean(logs?.riskyRecords > 0);

  const metaParts = [];
  if (stores.length > 0) metaParts.push(`${stores.length} 个库`);
  if (logs) metaParts.push(`${(logs.update || 0).toLocaleString()} 份日志`);
  if (logs?.extra > 0) metaParts.push(`${logs.extra} 个 fork`);

  return (
    <DisclosureRow
      title="会话库与日志明细"
      defaultOpen={autoOpen}
      meta={<span className="tabular-nums">{metaParts.join(' · ') || '无变更'}</span>}
    >
      <div className="space-y-3">
        {stores.length > 0 && (
          <div className="space-y-2">
            {stores.map((store) => (
              <div key={store.identity} className="rounded-lg border border-line-soft bg-pane/70 px-3 py-2">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="selectable break-all font-mono text-[11.5px] font-medium text-fg" title={store.path}>
                    {shortenHomePath(store.path)}
                  </span>
                  <span className="text-[11px] tabular-nums text-fg-muted">
                    {store.total} 行 · 活动 {store.active} · 归档 {store.archived}
                    {store.backfilling && ' · 正在回填'}
                  </span>
                </div>
                {store.message && <p className="mt-1 text-[11.5px] text-warn">{store.message}</p>}
                {report.state !== 'backfill' && (
                  <>
                    <p className="mt-1 text-[11.5px] tabular-nums text-fg-body">
                      {settled ? '剩余待同步' : '待同步'} {store.pending} 行
                      {isPreview && ` · 预计更新 ${report.excludedIds ? 0 : store.expected} 行 · 排除 ${store.excluded} 行`}
                      {settled && ` · 实际更新 ${store.updated} 行 · 排除 ${store.excluded} 行`}
                    </p>
                    <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11px] text-fg-muted">
                      {Object.entries(store.providers || {}).sort(([a], [b]) => a.localeCompare(b)).map(([provider, count]) => (
                        <span key={provider}>
                          <code className="font-mono text-fg-body">{provider || '未指定'}</code> {count}
                          {(store.activeByProvider || store.archivedByProvider)
                            && `（活动 ${store.activeByProvider?.[provider] || 0} · 归档 ${store.archivedByProvider?.[provider] || 0}）`}
                          {isPreview && ` · 预计迁移 ${report.excludedIds ? 0 : store.changesByProvider?.[provider] || 0}`}
                        </span>
                      ))}
                    </div>
                  </>
                )}
              </div>
            ))}
          </div>
        )}

        {logs && (
          <table className="w-full border-collapse text-xs">
            <thead>
              <tr className="border-b border-line text-[11.5px] text-fg-muted">
                <th className="py-1.5 text-left font-medium">日志项</th>
                <th className="py-1.5 text-right font-medium">数量</th>
                <th className="py-1.5 pl-3 text-left font-medium">说明</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line-soft tabular-nums text-fg-body">
              <tr>
                <td className="py-1.5">{isPreview ? '预计改写日志' : '实际改写日志'}</td>
                <td className="py-1.5 text-right font-semibold">{logs.update} 份</td>
                <td className="py-1.5 pl-3 text-[11.5px] text-fg-muted">
                  已对齐 {logs.aligned} 份
                  {logs.extra > 0 && ` · 含 ${logs.extra} 份额外日志（跳过 ${logs.extraSkipped || 0}）`}
                </td>
              </tr>
              {logs.grownFiles != null && (
                <tr>
                  <td className="py-1.5">首行变长 {logs.grownFiles} 个文件</td>
                  <td className="py-1.5 text-right font-medium">共增加 {logs.growthBytes || 0} 字节</td>
                  <td className="py-1.5 pl-3 text-[11.5px] text-fg-muted">
                    {logs.grownFiles > 0
                      ? '变长的会话在 Codex 里分页 fork 或回退时，截断位置可能偏 1 个字节；每个文件实际偏移量等于其首行增加的字节数。'
                      : '全部等长原位改写，不改变字节偏移'}
                  </td>
                </tr>
              )}
              {logs.tailUpdates > 0 && (
                <tr>
                  <td className="py-1.5">后续 provider 记录</td>
                  <td className="py-1.5 text-right">{logs.tailUpdates} 条</td>
                  <td className="py-1.5 pl-3 text-[11.5px] text-fg-muted">等长原位改写</td>
                </tr>
              )}
              {logs.riskyRecords > 0 && (
                <tr>
                  <td className="py-1.5 text-warn">预留空间不足记录</td>
                  <td className="py-1.5 text-right text-warn">{logs.riskyRecords} 条</td>
                  <td className="py-1.5 pl-3 text-[11.5px] text-fg-muted">保留原样，重新回填可能影响归属</td>
                </tr>
              )}
              {Object.entries(logs.skipped || {}).map(([reason, count]) => (
                <tr key={reason}>
                  <td className="py-1.5 text-fg-muted">{reason}</td>
                  <td className="py-1.5 text-right">{count} 项</td>
                  <td className="py-1.5 pl-3 text-[11.5px] text-fg-muted">跳过处理</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </DisclosureRow>
  );
}

export function BackupDisclosure({ report, defaultOpen = false }) {
  if (!report?.backupDir) return null;
  const sizeLabel = formatBytesMiB(report.backupBytes);
  const isPreview = report.state === 'preview';
  return (
    <DisclosureRow
      title="备份与可恢复保障"
      defaultOpen={defaultOpen}
      meta={(
        <span className="tabular-nums">
          {sizeLabel ? (isPreview ? `预计备份大小 ${sizeLabel}` : `备份大小 ${sizeLabel}`) : '写入前自动备份'}
        </span>
      )}
    >
      <div className="space-y-1.5 leading-relaxed">
        <p>
          写入前自动备份 SQLite（在线 backup API）、受影响配置文件与会话日志；文件系统同卷支持写时复制（如 macOS APFS）时优先克隆以节省空间，否则完整复制，请确保目标磁盘留有余量。最近一次切换的快照保留到下一次切换成功，可随时预览还原或手动清理。
        </p>
        <p className="selectable break-all font-mono text-[11px] text-fg-muted">{report.backupDir}</p>
      </div>
    </DisclosureRow>
  );
}

export function ExclusionsBlock({ report }) {
  if (!report?.excludedIds) return null;
  const active = report.activeExclusions;
  const archived = report.archivedExclusions;
  return (
    <Callout
      tone="danger"
      title={`发现 ${report.excludedIds} 个无法验证的索引日志，整批已停止（预计迁移 0）`}
    >
      <p>
        任一索引引用的日志缺失、损坏或与范围外在用库共享时，Sinuo 会拦截整批写入以保护会话一致性。
        活动 {active?.ids || 0} 个（{active?.rows || 0} 行 / {active?.files || 0} 文件） · 归档 {archived?.ids || 0} 个（{archived?.rows || 0} 行 / {archived?.files || 0} 文件）。
      </p>
      {(report.excluded || []).length > 0 && (
        <div className="mt-2 max-h-44 space-y-1.5 overflow-y-auto pr-0.5">
          {report.excluded.map((row) => (
            <div
              key={`${row.path}-${row.id}`}
              className="rounded-lg border border-danger-line bg-surface px-2.5 py-2 text-[11.5px] text-fg-body"
            >
              <div className="flex flex-wrap items-center gap-1.5">
                <code className="selectable font-mono font-semibold text-fg">{row.id}</code>
                <span className="tone-slate rounded border px-1.5 text-[10.5px] leading-[17px]">
                  {row.archived ? '归档' : '活动'}
                </span>
                {row.provider && (
                  <span className="tone-amber rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                    {row.provider}
                  </span>
                )}
                {row.reason && <span className="ml-auto text-danger">{row.reason}</span>}
              </div>
              <div className="selectable mt-1 break-all font-mono text-[11px] text-fg-muted">
                {shortenHomePath(row.path)}
              </div>
            </div>
          ))}
        </div>
      )}
    </Callout>
  );
}

export function RestorePreviewBody({
  historyReport,
  message = '',
  configPaths = [],
  isLinked = false
}) {
  const isCaseA = (historyReport?.restoreCase || 'A') === 'A';
  const filesCount = Number(historyReport?.files || 0);
  const uniqueCount = Number(historyReport?.unique || 0);
  const newThreads = Number(historyReport?.newThreads || 0);
  const scopeEntries = historyReport?.restoreScope || [];
  const conflicts = historyReport?.conflicts || [];
  const sizeLabel = formatBytesMiB(historyReport?.backupBytes);

  const kpis = [
    {
      label: '受影响会话文件',
      value: `${filesCount.toLocaleString()} 份`,
      sub: isCaseA ? '按备份快照整份恢复' : '等长安全回写'
    },
    {
      label: '线程索引',
      value: `${uniqueCount.toLocaleString()} 个`,
      sub: newThreads > 0 ? `含 ${newThreads} 个新线程（已保护）` : '含 0 个新线程'
    },
    isLinked
      ? {
          label: '配置文件与监听',
          value: `${configPaths.length} 份配置`,
          sub: '同时恢复独立入口状态'
        }
      : {
          label: '快照备份',
          value: sizeLabel || '本地快照',
          sub: '还原前自动保留撤回快照'
        }
  ];

  return (
    <div className="space-y-3">
      <Callout
        tone={isCaseA ? 'info' : 'warn'}
        icon={isCaseA ? History : AlertCircle}
        title={isCaseA
          ? '情况 A · 切换后文件均未变动，将使用备份快照完整恢复'
          : '情况 B · 检测到切换后有新对话或追加内容，将增量还原并保留新内容'}
      >
        {message || (isCaseA
          ? '所有会话日志、SQLite 与配置文件均与切换后状态一致，将直接原样还原备份快照、线程 provider 与配置状态。'
          : '保留切换后新建的会话和追加记录；仅对首行未变动的旧会话恢复原 provider，并支持撤回本次还原。')}
      </Callout>

      <KpiGrid items={kpis} />

      {(scopeEntries.length > 0 || conflicts.length > 0) && (
        <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
          {scopeEntries.length > 0 && (
            <DisclosureRow
              title="查看受影响的线程 ID 与文件路径"
              meta={<span className="tabular-nums">{scopeEntries.length.toLocaleString()} 项</span>}
            >
              <pre className="selectable m-0 max-h-44 overflow-auto rounded-md bg-pane p-2.5 font-mono text-[11px] leading-relaxed text-fg-body">
                {scopeEntries.join('\n')}
              </pre>
            </DisclosureRow>
          )}
          {conflicts.length > 0 && (
            <DisclosureRow
              title="已跳过的文件或字段"
              defaultOpen
              meta={<span className="tabular-nums text-warn">{conflicts.length} 项</span>}
            >
              <div className="space-y-1">
                {conflicts.map((item) => (
                  <p key={item} className="selectable break-all font-mono text-[11.5px] text-warn">{item}</p>
                ))}
              </div>
            </DisclosureRow>
          )}
        </div>
      )}
    </div>
  );
}

export function StorePickerCard({
  discovery,
  selected = [],
  onToggle,
  disabled = false,
  title = '确认作用会话库'
}) {
  const stores = discovery?.stores || [];
  return (
    <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
      <div className="flex items-center justify-between bg-surface-sub px-3.5 py-2">
        <span className="text-xs font-semibold text-fg">{title}</span>
        <span className="text-[11.5px] tabular-nums text-fg-muted">已选 {selected.length}/{stores.length}</span>
      </div>
      {discovery?.selectionReason && (
        <div className="bg-warn-soft/50 px-3.5 py-2 text-[11.5px] text-warn">{discovery.selectionReason}</div>
      )}
      {stores.map((store) => {
        const { file, dir } = splitFilePath(store.path);
        const badges = extractStoreClientBadges(store);
        const checked = selected.includes(store.identity);
        return (
          <label
            key={store.identity}
            className={`flex cursor-pointer items-start gap-2.5 px-3.5 py-2.5 transition-colors hover:bg-surface-sub ${
              store.candidate ? 'opacity-85' : ''
            }`}
          >
            <input
              type="checkbox"
              className="app-checkbox mt-0.5"
              aria-label={store.path}
              checked={checked}
              disabled={disabled || store.conflictingAliases}
              onChange={() => onToggle(store)}
            />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-mono text-[12.5px] font-semibold text-fg">{file}</span>
                {dir && <span className="break-all font-mono text-[11.5px] text-fg-muted">{dir}</span>}
                {badges.map((badge) => (
                  <span key={badge.label} className={`tone-${badge.tone} rounded border px-1.5 text-[10.5px] leading-[17px]`}>
                    {badge.label}
                  </span>
                ))}
                {store.candidate && (
                  <span className="tone-amber rounded border px-1.5 text-[10.5px] leading-[17px]">候选库</span>
                )}
                {store.stale && (
                  <span className="tone-rose rounded border px-1.5 text-[10.5px] leading-[17px]">疑似旧库</span>
                )}
                {store.conflictingAliases && (
                  <span className="tone-rose rounded border px-1.5 text-[10.5px] leading-[17px]">库用途冲突</span>
                )}
                {store.target && (
                  <span className="tone-emerald ml-auto rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                    目标 → {store.target}
                  </span>
                )}
              </div>
              <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] tabular-nums text-fg-muted">
                <span>{store.source}<StoreFacts store={store} /></span>
              </div>
              {(store.uses || []).map((use, i) => (
                <p key={i} className="mt-0.5 text-[11px] text-fg-muted">
                  {use.client} · {use.uncertain || use.providerSource}
                </p>
              ))}
            </div>
          </label>
        );
      })}
      {!stores.length && (
        <div className="px-3.5 py-3 text-xs text-fg-muted">未找到当前使用的 Codex 状态库。</div>
      )}
    </div>
  );
}

export default function HistoryReport({ report, showMessage = false }) {
  if (!report) return null;
  const state = report.state;
  const showLogs = ['preview', 'complete', 'partial', 'blocked', 'verified'].includes(state);
  const showAccounting = showLogs || state === 'status' || state === 'backfill';
  const hasDetails = (showAccounting && (report.stores?.length > 0 || showLogs)) || Boolean(report.backupDir) || report.conflicts?.length > 0;

  return (
    <div className="space-y-3">
      {showMessage && report.message && (
        <p className="whitespace-pre-line break-words text-xs text-fg-body">{report.message}</p>
      )}
      {showLogs && <ExclusionsBlock report={report} />}
      {hasDetails && (
        <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
          {(showAccounting && (report.stores?.length > 0 || showLogs)) && (
            <StoresLogsDisclosure report={report} />
          )}
          <BackupDisclosure report={report} />
          {report.conflicts?.length > 0 && (
            <DisclosureRow title="已跳过的文件或字段" defaultOpen meta={`${report.conflicts.length} 项`}>
              <div className="space-y-1">
                {report.conflicts.map((c) => (
                  <p key={c} className="selectable break-all font-mono text-[11.5px] text-warn">{c}</p>
                ))}
              </div>
            </DisclosureRow>
          )}
        </div>
      )}
    </div>
  );
}
