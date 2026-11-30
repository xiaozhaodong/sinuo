// ============================================
// CodexHistorySection - 融合在「客户端接入」页内的会话历史与快照工作区
// 常态紧凑展示态势与占比条，会话库/解析来源与历史快照按需折叠展开
// ============================================

import { useCallback, useEffect, useRef, useState } from 'react';
import { AlertTriangle, CheckCircle2, Info, RefreshCw, Trash2 } from 'lucide-react';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import Sheet from '@components/desktop/Sheet.jsx';
import { Button } from '@components/ui';
import useConfirm from '@hooks/useConfirm.js';
import { resolveErrorMessage } from '@utils/errors.js';
import { getWailsMethod, initWails, isWailsEnvironment } from '@utils/wailsApi.js';
import {
  aggregateStoreMetrics,
  extractStoreClientBadges,
  formatBytesMiB,
  formatFullTime,
  formatShortTime,
  formatSnapshotSummaryLine,
  mergeSnapshots,
  shortenHomePath,
  splitFilePath
} from './codexAccessFormat.js';
import { StoreFacts, defaultStoreIDs } from './SyncProgress.jsx';
import { Callout, DisclosureRow } from './HistoryReport.jsx';
import HistorySyncSheet from './HistorySyncSheet.jsx';
import { useCodexClientAccess } from './CodexClientAccess.jsx';

const OTHER_BAR_COLORS = [
  'bg-warn-solid',
  'bg-danger-solid',
  'bg-info-solid',
  'bg-fg-subtle'
];

// eslint-disable-next-line react-refresh/only-export-components
export async function callCodexHistory(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用同步会话');
  return getWailsMethod('CodexHistory')(input);
}

// 统一管理 CodexHistory 状态：始终在一次 status 调用中同时获取环境、库、未完成与已完成批次，不丢页面上下文。
// eslint-disable-next-line react-refresh/only-export-components
export function useCodexHistoryState({ invoke = callCodexHistory, enabled = true } = {}) {
  const [profile, setProfile] = useState('');
  const [report, setReport] = useState(null);
  const [selected, setSelected] = useState([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [sheetIntent, setSheetIntent] = useState(null);
  const serial = useRef(0);
  const profileRef = useRef('');
  const userTouchedSelectionRef = useRef(false);
  const invalidate = useCallback(() => { ++serial.current; }, []);

  const applyStatusReport = useCallback((next, { preserveSelection = false } = {}) => {
    if (!next) return;
    setReport(next);
    setError('');
    if (next.discovery) {
      const fallback = defaultStoreIDs(next.discovery);
      if (preserveSelection && !(next.stores?.length > 0)) {
        const validIds = new Set((next.discovery.stores || []).map((s) => s.identity));
        setSelected((prev) => {
          // 用户明确操作过勾选且主动清空时，自动刷新须保留空选择，不把默认库重新勾上。
          if (prev.length === 0 && userTouchedSelectionRef.current) return [];
          const kept = prev.filter((id) => validIds.has(id));
          return kept.length > 0 ? kept : fallback;
        });
      } else {
        userTouchedSelectionRef.current = false;
        setSelected(fallback);
      }
    }
  }, []);

  const syncStatusReport = useCallback((next) => {
    ++serial.current;
    applyStatusReport(next, { preserveSelection: true });
  }, [applyStatusReport]);

  const refresh = useCallback(async (arg) => {
    const opts = arg && typeof arg === 'object' ? arg : { profile: arg };
    const targetProfile = opts.profile !== undefined ? opts.profile : profileRef.current;
    const preserveSelection = Boolean(opts.preserveSelection);
    const ticket = ++serial.current;
    setLoading(true);
    setError('');
    try {
      const next = await invoke({ action: 'status', profile: String(targetProfile).trim() });
      if (serial.current !== ticket) return null;
      applyStatusReport(next, { preserveSelection });
      return next;
    } catch (err) {
      if (serial.current === ticket) {
        setError(resolveErrorMessage(err, '会话同步状态读取失败'));
      }
      return null;
    } finally {
      if (serial.current === ticket) setLoading(false);
    }
  }, [applyStatusReport, invoke]);

  useEffect(() => {
    if (!enabled) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) void refresh(); });
    return () => { active = false; invalidate(); };
  }, [enabled, invalidate, refresh]);

  const applyProfile = useCallback(async (nextProfile) => {
    profileRef.current = nextProfile;
    setProfile(nextProfile);
    return refresh(nextProfile);
  }, [refresh]);

  const toggleStore = useCallback((store) => {
    const d = report?.discovery;
    const target = store.target || d?.target;
    userTouchedSelectionRef.current = true;
    setSelected((old) => (old.includes(store.identity)
      ? old.filter((id) => id !== store.identity)
      : [
          ...old.filter((id) => {
            const found = d?.stores?.find((s) => s.identity === id);
            return (found?.target || d?.target) === target;
          }),
          store.identity
        ]));
  }, [report?.discovery]);

  const discardManualBackup = useCallback(async (batchId) => {
    const ticket = ++serial.current;
    setLoading(true);
    setError('');
    try {
      const next = await invoke({ action: 'discardBackup', id: batchId, profile: profileRef.current.trim() });
      if (serial.current !== ticket) return;
      if (next?.state === 'status') {
        applyStatusReport(next);
      } else {
        await refresh();
      }
    } catch (err) {
      if (serial.current === ticket) setError(resolveErrorMessage(err, '清理备份失败'));
    } finally {
      if (serial.current === ticket) setLoading(false);
    }
  }, [applyStatusReport, invoke, refresh]);

  return {
    invoke,
    profile,
    setProfile,
    applyProfile,
    report,
    selected,
    toggleStore,
    loading,
    error,
    refresh,
    syncStatusReport,
    sheetIntent,
    setSheetIntent,
    discardManualBackup
  };
}

// 条件置顶警报卡：仅有未完成同步批次时出现在页面最上方，不遮挡下方状态。
export function UnfinishedBatchesCallout({ unfinished = [], onInspect, busy = false }) {
  if (!unfinished?.length) return null;
  const first = unfinished[0];
  return (
    <Callout
      tone="warn"
      className="mt-5"
      title={`发现 ${unfinished.length} 个未完成的同步批次`}
      actions={(
        <div className="flex flex-wrap gap-2">
          {unfinished.map((batch) => (
            <Button
              key={batch.id}
              size="sm"
              variant="secondary"
              disabled={busy}
              onClick={() => onInspect(batch)}
            >
              {unfinished.length === 1 ? '核对并恢复…' : `核对批次 ${batch.id.slice(0, 8)}…`}
            </Button>
          ))}
        </div>
      )}
    >
      批次 <code className="selectable font-mono">{first.id}</code>
      {first.message ? `：${first.message}` : ' 在同步写入阶段中断，已保留完整备份快照。完成核对前无法发起新的同步。'}
    </Callout>
  );
}

function SnapshotRow({ snap, isLatest, busy, disableDiscard = false, onAction, onDiscard }) {
  const timeText = snap.timestamp ? (isLatest ? formatShortTime(snap.timestamp) : formatFullTime(snap.timestamp)) : '';
  const summaryLine = formatSnapshotSummaryLine(snap);
  return (
    <FormRow
      label={(
        <div className="flex flex-wrap items-center gap-1.5">
          {isLatest && <span className="font-medium text-fg">最近快照</span>}
          {timeText && (
            <span className={isLatest ? 'text-xs tabular-nums text-fg-muted' : 'text-[12.5px] font-medium tabular-nums text-fg'}>
              {timeText}
            </span>
          )}
          <span className={`${snap.canUndoRestore ? 'tone-indigo' : 'tone-emerald'} rounded border px-1.5 text-[10.5px] leading-[17px]`}>
            {snap.canUndoRestore ? '已还原' : '已完成'}
          </span>
          <span className="tone-slate rounded border px-1.5 text-[10.5px] leading-[17px]">
            {snap.kind === 'linked' ? '联动切换' : '手动同步'}
          </span>
        </div>
      )}
      description={<span className="selectable font-mono">{summaryLine}</span>}
    >
      <Button size="sm" variant="secondary" disabled={busy} onClick={() => onAction(snap)}>
        {snap.canUndoRestore ? '撤回上次还原' : '预览还原…'}
      </Button>
      {!disableDiscard && (
        <Button
          size="sm"
          variant="ghost"
          icon={Trash2}
          className="text-danger hover:bg-danger-soft"
          disabled={busy}
          title="永久清理本批备份"
          onClick={() => onDiscard(snap)}
        >
          清理
        </Button>
      )}
    </FormRow>
  );
}

export function CodexHistoryLicenseFooter({ notice = '' }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 px-1 text-[11.5px] text-fg-muted">
        <span>同步或切换客户端配置期间请完全退出 Codex CLI、桌面端及 app-server。</span>
        {notice && (
          <button
            type="button"
            onClick={() => setOpen(true)}
            className="rounded px-1.5 py-0.5 text-[11.5px] text-fg-muted transition-colors hover:bg-surface-mut hover:text-fg"
          >
            第三方许可 · codex-threadripper
          </button>
        )}
      </div>
      {open && (
        <Sheet open onClose={() => setOpen(false)} title="第三方许可 · codex-threadripper" width={580} footer={
          <Button size="sm" variant="primary" onClick={() => setOpen(false)}>关闭</Button>
        }>
          <pre className="selectable whitespace-pre-wrap pt-3 font-mono text-[11.5px] leading-relaxed text-fg-body">{notice}</pre>
        </Sheet>
      )}
    </>
  );
}

export default function CodexHistorySection({ historyState, onAfterMutation, active = true }) {
  const clientAccess = useCodexClientAccess();
  const { confirm, confirmDialog } = useConfirm();
  const [editingProfile, setEditingProfile] = useState(false);
  const [draftProfile, setDraftProfile] = useState('');
  const [discarding, setDiscarding] = useState(false);
  const [discardError, setDiscardError] = useState('');
  const [storesOpenOverride, setStoresOpenOverride] = useState(null);
  const profileInputRef = useRef(null);
  const lastFocusRefreshRef = useRef(0);

  const {
    invoke,
    profile,
    applyProfile,
    report,
    selected,
    toggleStore,
    loading,
    error,
    refresh,
    syncStatusReport,
    sheetIntent,
    setSheetIntent,
    discardManualBackup
  } = historyState;

  useEffect(() => {
    if (editingProfile) profileInputRef.current?.focus();
  }, [editingProfile]);

  const startEditProfile = () => {
    setDraftProfile(profile);
    setEditingProfile(true);
  };

  const commitProfile = () => {
    setEditingProfile(false);
    if (draftProfile.trim() !== profile.trim()) {
      void applyProfile(draftProfile);
    }
  };

  const unfinished = report?.unfinished || [];
  const discovery = report?.discovery;
  const stores = discovery?.stores || [];
  const metrics = aggregateStoreMetrics(report, selected);
  const candidateOnly = metrics.candidateOnly;
  const unresolvedCandidateOnly = candidateOnly && !metrics.usingCandidates;
  const hasDrift = !unresolvedCandidateOnly && metrics.pendingRows > 0;
  const hasUnfinished = unfinished.length > 0;
  const storesExpanded = storesOpenOverride?.forAutoExpand === unresolvedCandidateOnly
    ? storesOpenOverride.open
    : unresolvedCandidateOnly;

  // 仅在「未检测到活跃 Codex（仅候选库）」且无弹窗时，窗口重新聚焦自动静默核验一次，启动 Codex 切回本页即可自动转正。
  useEffect(() => {
    if (!active || !candidateOnly || loading || discarding || hasUnfinished || sheetIntent || clientAccess?.dialogOpen) {
      return undefined;
    }
    const trigger = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 3000) return;
      lastFocusRefreshRef.current = now;
      void refresh({ preserveSelection: true });
    };
    window.addEventListener('focus', trigger);
    document.addEventListener('visibilitychange', trigger);
    return () => {
      window.removeEventListener('focus', trigger);
      document.removeEventListener('visibilitychange', trigger);
    };
  }, [active, candidateOnly, clientAccess?.dialogOpen, discarding, hasUnfinished, loading, refresh, sheetIntent]);
  const snapshots = mergeSnapshots({
    accessStatus: clientAccess?.status,
    completed: report?.completed || []
  });
  const restoreIncomplete = Boolean(clientAccess?.status?.restoreIncomplete);
  const latestSnapshot = snapshots[0] || null;
  const olderSnapshots = snapshots.slice(1);

  const primaryStore = stores.find((s) => !s.candidate)
    || stores.find((s) => s.path === discovery?.sqlitePath)
    || stores[0];
  const primaryStoreBadges = primaryStore ? extractStoreClientBadges(primaryStore) : [];
  const primaryStoreFile = primaryStore ? splitFilePath(primaryStore.path).file : '无在用库';

  const handleOpenManualPreview = () => {
    if (!report?.token || !selected.length || hasUnfinished) return;
    const nonTarget = metrics.distribution.find((item) => !item.aligned);
    setSheetIntent({
      mode: 'preview',
      statusToken: report.token,
      stores: selected,
      profile: profile.trim(),
      fromProvider: nonTarget?.provider || '',
      targetProvider: metrics.target
    });
  };

  const handleSnapshotAction = async (snap) => {
    if (snap.canUndoRestore) {
      const ok = await confirm({
        title: '确认撤回上次还原？',
        message: snap.kind === 'linked'
          ? '将把本地配置文件、独立入口状态以及 SQLite 与会话日志恢复到上次还原前的状态。继续前请确认已完全退出 Codex CLI、App 及 app-server。'
          : '将把 SQLite 与会话日志恢复到上次还原前的状态。继续前请确认已完全退出 Codex CLI、App 及 app-server。',
        confirmText: '确认撤回还原'
      });
      if (!ok) return;
    }
    if (snap.kind === 'linked') {
      clientAccess?.open(snap.canUndoRestore
        ? { undoRestoreSwitch: snap.id, profile: profile.trim() }
        : { restoreSwitch: snap.id, profile: profile.trim() });
      return;
    }
    setSheetIntent({
      mode: snap.canUndoRestore ? 'undoRestore' : 'inspect',
      batchId: snap.id,
      fromProvider: snap.fromProvider,
      targetProvider: snap.targetProvider
    });
  };

  const handleDiscardSnapshot = async (snap) => {
    if (discarding) return;
    const size = formatBytesMiB(snap.backupBytes);
    const ok = await confirm({
      title: '永久清理此批备份快照？',
      message: `将删除批次 ${snap.id} 的 SQLite 与日志备份${size ? `（${size}）` : ''}。清理后无法再从此快照一键还原，但不会影响当前已同步的会话。`,
      confirmText: '确认永久清理',
      danger: true
    });
    if (!ok) return;
    setDiscarding(true);
    setDiscardError('');
    try {
      if (snap.kind === 'linked') {
        await clientAccess?.discardBackup(snap.id);
      } else {
        await discardManualBackup(snap.id);
      }
      onAfterMutation?.();
    } catch (err) {
      setDiscardError(resolveErrorMessage(err, '清理备份失败'));
    } finally {
      setDiscarding(false);
    }
  };

  const busy = loading || discarding;
  const isWails = isWailsEnvironment();
  const showUnavailable = !report && !loading && !error && !isWails;

  const sectionActions = (
    <>
      {editingProfile ? (
        <div className="flex items-center gap-1.5">
          <input
            ref={profileInputRef}
            aria-label="Codex profile"
            className="desk-field w-28 font-mono text-xs"
            placeholder="主配置"
            value={draftProfile}
            disabled={busy}
            onChange={(e) => setDraftProfile(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') commitProfile();
              if (e.key === 'Escape') setEditingProfile(false);
            }}
          />
          <Button size="sm" variant="secondary" disabled={busy} onClick={commitProfile}>应用</Button>
        </div>
      ) : (
        <button
          type="button"
          onClick={startEditProfile}
          disabled={busy}
          title="点击切换 Codex profile"
          className="inline-flex h-6 items-center gap-1.5 rounded-md border border-line bg-surface px-2 text-xs text-fg-body transition-colors hover:bg-surface-sub disabled:opacity-50"
        >
          <span className="text-fg-muted">Profile</span>
          <b className="font-mono font-medium text-fg">{profile.trim() || '主配置'}</b>
        </button>
      )}
      <Button
        size="sm"
        variant={hasDrift && !hasUnfinished ? 'primary' : 'secondary'}
        disabled={busy || !report?.token || !selected.length || hasUnfinished}
        onClick={handleOpenManualPreview}
      >
        {hasDrift ? `对齐 ${metrics.pendingRows.toLocaleString()} 个会话…` : '手动同步…'}
      </Button>
    </>
  );

  return (
    <>
      <FormSection
        title="会话历史与快照"
        description="按生效配置对齐已有线程的 provider，并保留可还原备份"
        actions={sectionActions}
      >
        {/* 2.1 一句话同步态势 + Provider 占比色条 */}
        <FormBlock>
          {error ? (
            <div role="alert" className="flex items-center justify-between gap-3 text-xs text-danger">
              <span className="min-w-0 flex-1 break-words">{error}</span>
              <Button size="sm" variant="secondary" icon={RefreshCw} disabled={busy} onClick={() => refresh()}>重试</Button>
            </div>
          ) : showUnavailable ? (
            <p className="text-xs text-fg-muted">请在 Sinuo 桌面窗口查看和同步本机 Codex 会话。</p>
          ) : loading && !report ? (
            <p className="text-xs text-fg-muted">正在盘点本机 Codex 会话库与同步状态…</p>
          ) : metrics.storeCount === 0 && stores.length === 0 ? (
            <p className="text-xs text-fg-muted">未找到当前使用的 Codex 状态库；可尝试切换 Profile 或启动一次 Codex 后刷新。</p>
          ) : unresolvedCandidateOnly ? (
            <div>
              <div className="flex flex-wrap items-center gap-2">
                <Info size={15} className="shrink-0 text-info" />
                <span className="text-[13px] font-semibold text-fg">待确认在用会话库</span>
                {metrics.target && (
                  <span className="tone-indigo rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                    目标 {metrics.target}
                  </span>
                )}
                <span className="ml-auto text-[11.5px] tabular-nums text-fg-muted">
                  发现 {stores.length} 个候选库 · 暂未统计对齐状态
                </span>
              </div>
              <p className="mt-1.5 text-[11.5px] leading-relaxed text-fg-muted">
                {discovery?.selectionReason
                  ? `${discovery.selectionReason.replace(/[。.]$/, '')}。`
                  : '未观察到运行中的 Codex 进程，暂无法自动确认在用库。'}
                可在下方按最近修改时间勾选候选库查看统计并手动同步，或启动 Codex 后切回本页自动核验。
              </p>
            </div>
          ) : (
            <div>
              <div className="flex flex-wrap items-center gap-2">
                {hasDrift ? (
                  <>
                    <AlertTriangle size={15} className="shrink-0 text-warn" />
                    <span className="text-[13px] font-semibold text-fg">
                      发现 <span className="tabular-nums text-warn">{metrics.pendingRows.toLocaleString()}</span> 个待对齐线程
                    </span>
                    {metrics.target && (
                      <span className="tone-indigo rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                        目标 {metrics.target}
                      </span>
                    )}
                    {metrics.usingCandidates && (
                      <span className="tone-amber rounded border px-1.5 text-[10.5px] leading-[17px]">
                        候选库
                      </span>
                    )}
                    <span className="ml-auto text-[11.5px] tabular-nums text-fg-muted">
                      共 {metrics.unique.toLocaleString()} 个线程 · 活动 {metrics.activePending.toLocaleString()} · 归档 {metrics.archivedPending.toLocaleString()} 待迁
                    </span>
                  </>
                ) : (
                  <>
                    <CheckCircle2 size={15} className="shrink-0 text-success" />
                    <span className="text-[13px] font-semibold text-fg">全部会话已对齐</span>
                    {metrics.target && (
                      <span className="tone-emerald rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                        {metrics.target}
                      </span>
                    )}
                    {metrics.usingCandidates && (
                      <span className="tone-amber rounded border px-1.5 text-[10.5px] leading-[17px]">
                        候选库
                      </span>
                    )}
                    <span className="ml-auto text-[11.5px] tabular-nums text-fg-muted">
                      {metrics.unique > 0
                        ? `${metrics.unique.toLocaleString()} / ${metrics.unique.toLocaleString()} 个线程`
                        : '0 个线程'} · {metrics.usingCandidates
                        ? `已选 ${metrics.selectedCandidateCount}/${stores.length} 候选库`
                        : `${metrics.storeCount} 个在用库`}
                    </span>
                  </>
                )}
              </div>

              {metrics.totalRows > 0 && (
                <>
                  <div className="mt-2 flex h-1.5 gap-[1.5px] overflow-hidden rounded-full bg-surface-mut" title="Provider 分布">
                    {!hasDrift ? (
                      <div className="h-full w-full rounded-[2px] bg-success-solid" />
                    ) : (
                      metrics.distribution.map((seg, idx) => {
                        const color = seg.aligned
                          ? 'bg-accent-solid'
                          : OTHER_BAR_COLORS[(idx - (metrics.distribution[0]?.aligned ? 1 : 0)) % OTHER_BAR_COLORS.length];
                        return (
                          <div
                            key={seg.provider || `empty-${idx}`}
                            className={`h-full rounded-[2px] ${color}`}
                            style={{ width: `${seg.pct}%` }}
                          />
                        );
                      })
                    )}
                  </div>
                  <div className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1 text-[11.5px] tabular-nums text-fg-body">
                    {metrics.distribution.map((seg, idx) => {
                      const dotColor = !hasDrift
                        ? 'bg-success-solid'
                        : seg.aligned
                          ? 'bg-accent-solid'
                          : OTHER_BAR_COLORS[(idx - (metrics.distribution[0]?.aligned ? 1 : 0)) % OTHER_BAR_COLORS.length];
                      return (
                        <span key={seg.provider || `legend-${idx}`} className="inline-flex items-center gap-1.5">
                          <span className={`h-[7px] w-[7px] shrink-0 rounded-[2px] ${dotColor}`} />
                          <b className="font-mono font-medium">{seg.label}</b>
                          <span>
                            {seg.count.toLocaleString()}
                            {seg.aligned
                              ? (hasDrift ? '（已对齐）' : `（活动 ${seg.active.toLocaleString()} · 归档 ${seg.archived.toLocaleString()}）`)
                              : '（待迁移）'}
                          </span>
                        </span>
                      );
                    })}
                  </div>
                </>
              )}

              {metrics.usingCandidates && (
                <p className="mt-1.5 text-[11.5px] text-fg-muted">
                  未检测到运行中的 Codex，当前按已选候选库统计；启动 Codex 切回本页后会自动核验在用库。
                </p>
              )}

              {metrics.backfilling && (
                <p className="mt-1.5 text-[11.5px] text-warn">Codex 正在后台回填索引，当前统计为暂值。</p>
              )}
            </div>
          )}
        </FormBlock>

        {/* 2.2 在用会话库与解析来源（默认折叠，无可展示候选统计时自动展开以便按更新时间确认） */}
        {discovery && (
          <DisclosureRow
            title="在用会话库与解析来源"
            controlledOpen={storesExpanded}
            onToggle={(nextOpen) => setStoresOpenOverride({ forAutoExpand: unresolvedCandidateOnly, open: nextOpen })}
            meta={(
              <>
                <span className="font-mono">{primaryStoreFile}</span>
                {candidateOnly && (
                  <span className="tone-amber rounded border px-1.5 text-[10.5px] leading-[17px]">仅候选库</span>
                )}
                {primaryStoreBadges.slice(0, 2).map((b) => (
                  <span key={b.label} className={`tone-${b.tone} rounded border px-1.5 text-[10.5px] leading-[17px]`}>
                    {b.label}
                  </span>
                ))}
                <span className="tabular-nums">已选 {selected.length}/{stores.length}</span>
              </>
            )}
          >
            <div className="-mx-3.5 -mb-3 divide-y divide-line-soft border-t border-line-soft">
              {!unresolvedCandidateOnly && discovery.selectionReason && (
                <div className="bg-warn-soft/50 px-3.5 py-2 text-[11.5px] text-warn">{discovery.selectionReason}</div>
              )}
              {stores.map((store) => {
                const { file, dir } = splitFilePath(store.path);
                const badges = extractStoreClientBadges(store);
                const activeStat = (report?.stores || []).find((s) => s.identity === store.identity);
                const candidateStat = (report?.candidateStores || []).find((s) => s.identity === store.identity);
                const stat = activeStat || candidateStat;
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
                      disabled={busy || store.conflictingAliases}
                      onChange={() => toggleStore(store)}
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
                        {(store.target || discovery.target) && (
                          <span className="tone-emerald ml-auto rounded border px-1.5 font-mono text-[10.5px] leading-[17px]">
                            目标 → {store.target || discovery.target}
                          </span>
                        )}
                      </div>
                      <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] tabular-nums text-fg-muted">
                        {stat ? (
                          <>
                            {!activeStat && store.source && <span>{store.source}</span>}
                            <span>{stat.total.toLocaleString()} 个线程（活动 {stat.active.toLocaleString()} · 归档 {stat.archived.toLocaleString()}）</span>
                          </>
                        ) : (
                          <span>{store.source}<StoreFacts store={store} /></span>
                        )}
                        {stat && store.modifiedAt && <span>最近修改 {formatFullTime(store.modifiedAt)}</span>}
                        {store.candidate && (
                          <span>
                            {candidateOnly && store.path === discovery.sqlitePath
                              ? '未观测到活跃客户端打开，已按默认路径预选'
                              : '未观测到活跃客户端打开，默认不勾选'}
                          </span>
                        )}
                      </div>
                      {(store.uses || []).map((u, idx) => (
                        <p key={idx} className="mt-0.5 text-[11px] text-fg-muted">
                          {u.client} · {u.uncertain || u.providerSource}
                        </p>
                      ))}
                    </div>
                  </label>
                );
              })}
              {!stores.length && (
                <div className="px-3.5 py-2.5 text-xs text-fg-muted">未找到当前使用的 Codex 状态库。</div>
              )}

              {/* 嵌套二级折叠：配置与库目录解析来源 */}
              <DisclosureRow
                title="查看配置与库目录解析来源"
                muted
                indented
                meta={discovery.configPaths?.[0] ? <span className="font-mono">{shortenHomePath(discovery.configPaths[0])}</span> : null}
              >
                <table className="w-full border-collapse text-xs">
                  <tbody className="divide-y divide-line-soft">
                    <tr>
                      <td className="w-28 py-1.5 text-fg-muted">provider 来源</td>
                      <td className="selectable break-all py-1.5 font-mono text-fg-body">{discovery.providerSource || '—'}</td>
                    </tr>
                    <tr>
                      <td className="py-1.5 text-fg-muted">库目录来源</td>
                      <td className="selectable break-all py-1.5 font-mono text-fg-body">{discovery.sqliteSource || '—'}</td>
                    </tr>
                    {discovery.sqlitePath && (
                      <tr>
                        <td className="py-1.5 text-fg-muted">配置推定的库</td>
                        <td className="selectable break-all py-1.5 font-mono text-fg-body">{discovery.sqlitePath}</td>
                      </tr>
                    )}
                    {(discovery.configPaths || []).length > 0 && (
                      <tr>
                        <td className="py-1.5 align-top text-fg-muted">配置文件列表</td>
                        <td className="selectable break-all py-1.5 font-mono text-fg-body">
                          {discovery.configPaths.map((p) => <div key={p}>{p}</div>)}
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </DisclosureRow>
            </div>
          </DisclosureRow>
        )}

        {/* 2.3 最近快照 + 折叠的历史同步快照（联动切换与手动同步无缝融合） */}
        {discardError && (
          <FormBlock>
            <p role="alert" className="text-xs text-danger">{discardError}</p>
          </FormBlock>
        )}
        {latestSnapshot ? (
          <>
            <SnapshotRow
              snap={latestSnapshot}
              isLatest
              busy={busy}
              disableDiscard={latestSnapshot.kind === 'linked' && restoreIncomplete}
              onAction={handleSnapshotAction}
              onDiscard={handleDiscardSnapshot}
            />
            {olderSnapshots.length > 0 && (
              <DisclosureRow
                title="历史同步快照"
                muted
                meta={<span className="tabular-nums">其余 {olderSnapshots.length} 条</span>}
              >
                <div className="-mx-3.5 -mb-3 divide-y divide-line-soft border-t border-line-soft">
                  {olderSnapshots.map((snap) => (
                    <SnapshotRow
                      key={snap.key}
                      snap={snap}
                      isLatest={false}
                      busy={busy}
                      disableDiscard={snap.kind === 'linked' && restoreIncomplete}
                      onAction={handleSnapshotAction}
                      onDiscard={handleDiscardSnapshot}
                    />
                  ))}
                </div>
              </DisclosureRow>
            )}
          </>
        ) : (
          <FormBlock>
            <p className="text-xs text-fg-muted">尚无同步快照；执行切换接入或手动同步后将自动保留可还原备份。</p>
          </FormBlock>
        )}
      </FormSection>

      {sheetIntent && (
        <HistorySyncSheet
          intent={sheetIntent}
          invoke={invoke}
          onStatusSync={syncStatusReport}
          onDone={() => {
            void refresh();
            void clientAccess?.refresh();
            onAfterMutation?.();
          }}
          onClose={() => setSheetIntent(null)}
        />
      )}
      {confirmDialog}
    </>
  );
}
