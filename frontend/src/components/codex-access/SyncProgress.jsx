// ============================================
// SyncProgress - 真实多阶段同步进度卡 & 库基础信息辅助组件
// ============================================

import { useEffect, useRef, useState } from 'react';
import { Check, Loader2, Shield } from 'lucide-react';
import { formatDurationMs } from './codexAccessFormat.js';

const LINKED_PHASES = [
  { key: '备份', label: '备份数据库、配置与日志快照' },
  { key: '改数据库', label: '事务更新 SQLite 线程索引' },
  { key: '改日志', label: '同步会话日志首行与元数据' },
  { key: '写配置', label: '原子写入客户端 config.toml' },
  { key: '检查', label: '回读核验文件身份与完整性' }
];

const MANUAL_PHASES = [
  { key: '备份', label: '备份数据库、配置与日志快照' },
  { key: '改数据库', label: '事务更新 SQLite 线程索引' },
  { key: '改日志', label: '同步会话日志首行与元数据' },
  { key: '检查', label: '回读核验文件身份与完整性' }
];

const POLLABLE_ACTIONS = new Set([
  'preview',
  'execute',
  'restoreCompleted',
  'previewRestore',
  'rollback',
  'resume',
  'finish'
]);

const WRITE_ACTIONS = new Set(['execute', 'restoreCompleted', 'rollback', 'resume', 'finish']);

export function SyncProgress({ invoke, action, fallback, linked = false, compact = false }) {
  const [stage, setStage] = useState(null);
  const [completedTimes, setCompletedTimes] = useState({});
  const activePhaseRef = useRef({ phase: '', startedAt: 0 });

  useEffect(() => {
    if (!POLLABLE_ACTIONS.has(action)) return undefined;
    let active = true;
    let timer;

    async function poll() {
      try {
        const result = await invoke({ action: 'progress' });
        if (!active) return;
        const next = result?.progress;
        if (next?.phase) {
          const prev = activePhaseRef.current;
          const now = Date.now();
          if (prev.phase && prev.phase !== next.phase && prev.startedAt > 0) {
            const elapsed = Math.max(1, now - prev.startedAt);
            setCompletedTimes((old) => ({ ...old, [prev.phase]: elapsed }));
          }
          if (prev.phase !== next.phase) {
            activePhaseRef.current = { phase: next.phase, startedAt: now };
          }
          setStage(next);
        } else {
          setStage(null);
        }
      } catch {
        if (active) setStage(null);
      } finally {
        if (active) timer = setTimeout(poll, 350);
      }
    }

    timer = setTimeout(poll, 180);
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [action, invoke]);

  const isWriteFlow = WRITE_ACTIONS.has(action) && !compact;
  const phases = linked ? LINKED_PHASES : MANUAL_PHASES;
  const phaseIndex = stage?.phase ? phases.findIndex((p) => p.key === stage.phase) : -1;
  const done = Number(stage?.done || 0);
  const total = Number(stage?.total || 0);
  const pct = total > 0 ? Math.min(100, Math.round((done / total) * 100)) : 0;

  if (!isWriteFlow) {
    return (
      <div
        role="status"
        className="rounded-[10px] border border-line bg-surface px-3.5 py-3"
      >
        <div className="flex items-center justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2 text-xs font-medium text-fg">
            <Loader2 size={14} className="shrink-0 animate-spin text-accent-fg" />
            <span className="truncate">
              {stage?.phase ? `正在${stage.phase}…` : fallback}
            </span>
          </div>
          {stage?.phase && total > 0 && (
            <span className="shrink-0 font-mono text-[11.5px] tabular-nums text-fg-muted">
              {done.toLocaleString()} / {total.toLocaleString()} ({pct}%)
            </span>
          )}
        </div>
        {stage?.phase && total > 0 && (
          <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-mut">
            <div
              className="h-full rounded-full bg-accent-solid transition-[width] duration-200 ease-out"
              style={{ width: `${pct}%` }}
            />
          </div>
        )}
      </div>
    );
  }

  return (
    <div className="space-y-3" role="status">
      <div className="rounded-[10px] border border-line bg-surface p-3.5">
        <div className="flex items-baseline justify-between gap-3">
          <div className="flex min-w-0 items-center gap-2 text-[13.5px] font-semibold text-fg">
            <Loader2 size={15} className="shrink-0 animate-spin text-accent-fg" />
            <span className="truncate">{stage?.phase ? `正在${stage.phase}…` : fallback}</span>
          </div>
          {stage?.phase && total > 0 && (
            <span className="shrink-0 font-mono text-xs tabular-nums text-fg-muted">
              {done.toLocaleString()} / {total.toLocaleString()} ({pct}%)
            </span>
          )}
        </div>

        <div className="mt-2.5 h-[7px] overflow-hidden rounded-full bg-surface-mut">
          {stage?.phase && total > 0 ? (
            <div
              className="h-full rounded-full bg-accent-solid transition-[width] duration-200 ease-out"
              style={{ width: `${pct}%` }}
            />
          ) : (
            <div className="h-full w-1/3 animate-pulse rounded-full bg-accent-solid/70" />
          )}
        </div>

        <div className="mt-3 space-y-1">
          {phases.map((phase, idx) => {
            const state = phaseIndex < 0
              ? 'wait'
              : idx < phaseIndex
                ? 'done'
                : idx === phaseIndex
                  ? 'active'
                  : 'wait';
            const elapsed = completedTimes[phase.key];
            const meta = state === 'done'
              ? (elapsed ? formatDurationMs(elapsed) : '已完成')
              : state === 'active'
                ? (total > 0 ? `${done.toLocaleString()} / ${total.toLocaleString()}` : '进行中')
                : '等待中';
            return (
              <div
                key={phase.key}
                className={`flex items-center gap-2.5 rounded-[7px] px-2.5 py-1.5 text-[12.5px] ${
                  state === 'active'
                    ? 'bg-accent-soft font-medium text-fg'
                    : state === 'done'
                      ? 'text-fg-body'
                      : 'text-fg-muted'
                }`}
              >
                <span className="grid h-4 w-4 shrink-0 place-items-center">
                  {state === 'done' ? (
                    <Check size={13} strokeWidth={2.2} className="text-success" />
                  ) : state === 'active' ? (
                    <Loader2 size={13} className="animate-spin text-accent-fg" />
                  ) : (
                    <span className="h-1.5 w-1.5 rounded-full bg-line-strong" />
                  )}
                </span>
                <span className="min-w-0 flex-1 truncate">{phase.label}</span>
                <span className="shrink-0 font-mono text-[11.5px] tabular-nums text-fg-muted">{meta}</span>
              </div>
            );
          })}
        </div>
      </div>

      <div className="flex items-start gap-2.5 rounded-[10px] border border-info-line bg-info-soft px-3 py-2.5 text-xs leading-relaxed text-info">
        <Shield size={15} className="mt-0.5 shrink-0" />
        <p className="min-w-0 flex-1">
          同步期间请勿打开 Codex CLI 或桌面应用。若中途取消，Sinuo 会自动核对并回滚已写入的变更。
        </p>
      </div>
    </div>
  );
}

export function StoreFacts({ store }) {
  return (
    <>
      {store.threadCount != null && ` · ${store.threadCount} 个线程`}
      {store.modifiedAt && ` · ${new Date(store.modifiedAt).toLocaleString()}`}
      {store.stale && <strong className="text-warn"> · 疑似旧库</strong>}
    </>
  );
}

// eslint-disable-next-line react-refresh/only-export-components
export function defaultStoreIDs(discovery) {
  const stores = discovery?.stores || [];
  const observed = stores.some((s) => !s.candidate);
  return stores
    .filter((s) => !s.conflictingAliases && (!s.target || s.target === discovery.target)
      && (!s.candidate || (!observed && s.path === discovery.sqlitePath)))
    .map((s) => s.identity);
}
