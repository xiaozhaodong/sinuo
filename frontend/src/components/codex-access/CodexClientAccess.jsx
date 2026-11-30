// ============================================
// CodexClientAccess - 全局客户端接入状态、桌面 Toast 通知与统一 Sheet 工作流
// ============================================

import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowRight,
  Cable,
  CheckCircle2,
  Clock
} from 'lucide-react';
import Sheet from '@components/desktop/Sheet.jsx';
import { Button } from '@components/ui';
import { useShowToast } from '@contexts/ToastContext.jsx';
import useConfirm from '@hooks/useConfirm.js';
import { resolveErrorMessage } from '@utils/errors.js';
import { getWailsMethod, initWails, isWailsEnvironment, subscribeToEvent } from '@utils/wailsApi.js';
import {
  ACCESS_TITLES,
  MANAGED_PROVIDER,
  RESULT_META,
  WORKING_LABELS,
  formatBytesMiB,
  formatDurationMs,
  isManagedProvider,
  pendingMetaOf,
  totalTimingsMs
} from './codexAccessFormat.js';
import { SyncProgress, defaultStoreIDs } from './SyncProgress.jsx';
import {
  BackupDisclosure,
  Callout,
  ExclusionsBlock,
  KpiGrid,
  RestorePreviewBody,
  StorePickerCard,
  StoresLogsDisclosure,
  TomlDiffDisclosure,
  WorkflowStepper
} from './HistoryReport.jsx';
import { subscriptionProxyStateMeta } from './subscriptionProxyViewModel.js';
import {
  isFreshCodexEnvironment,
  resolveCodexConfigPaths,
  summarizeHeadGrowth
} from './standardAccessSnippets.js';
import {
  HeadGrowthRiskCard,
  OnceAccessURLBlock,
  StandardConflictBlock
} from './StandardAccessSheetBlocks.jsx';

const AccessContext = createContext(null);
const pendingOutcomes = {
  continue: 'complete',
  reverse: 'reversed',
  restore: 'restored',
  keep: 'kept',
  undoRestore: 'restored'
};

async function callAccess(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用 Codex 客户端接入');
  return getWailsMethod('CodexClientAccess')(input);
}

// eslint-disable-next-line react-refresh/only-export-components
export function useCodexClientAccess() {
  return useContext(AccessContext);
}

const resultKeyOf = (res) => (
  res ? (res.batchId || res.history?.batchId || res.message || res.state || '') : ''
);

export function CodexClientAccessProvider({
  children, trayIntent, invoke = callAccess, enabled = isWailsEnvironment()
}) {
  const showToast = useShowToast();
  const [status, setStatus] = useState(null);
  const [error, setError] = useState('');
  const [savingPreference, setSavingPreference] = useState(false);
  const [dialog, setDialog] = useState(null);
  const serial = useRef(0);
  const dialogKey = useRef(0);
  const toastedPendingRef = useRef('');
  const toastedNoticeRef = useRef('');
  const toastedResultRef = useRef('');
  const invalidate = useCallback(() => { ++serial.current; }, []);

  const open = useCallback((request = {}) => {
    setDialog((current) => current || request);
  }, []);

  const markResultSeen = useCallback((result) => {
    const key = resultKeyOf(result);
    if (key) toastedResultRef.current = key;
  }, []);

  const refresh = useCallback(async () => {
    const ticket = ++serial.current;
    try {
      const next = await invoke({ action: 'status' });
      if (serial.current === ticket) {
        setStatus(next);
        setError('');
      }
      return next;
    } catch (err) {
      if (serial.current === ticket) setError(resolveErrorMessage(err, '客户端接入状态读取失败'));
      return null;
    }
  }, [invoke]);

  useEffect(() => {
    if (!enabled) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) void refresh(); });
    const unsubscribe = isWailsEnvironment() && subscribeToEvent('codex:client-access-changed', refresh);
    return () => { active = false; invalidate(); unsubscribe && unsubscribe(); };
  }, [enabled, invalidate, refresh]);

  // 将全局待办、订阅疑似失效与后台联动完成统一收敛到 Sinuo 原生 ToastHost（不再用顶部横幅压低页面）。
  const isDialogOpen = Boolean(dialog);
  useEffect(() => {
    if (!status || !showToast) return;
    const { pending, notice, requestID, suggestMain, lastResult, linked, listener } = status;

    if (pending) {
      const pendingKey = `${pending.id}:${pending.state}`;
      if (!isDialogOpen && toastedPendingRef.current !== pendingKey) {
        toastedPendingRef.current = pendingKey;
        const meta = pendingMetaOf(pending.state);
        const opTitle = ACCESS_TITLES[pending.operation] || 'Codex 客户端切换';
        showToast({
          id: `codex-access-pending:${pendingKey}`,
          level: pending.state === 'recovery' ? 'error' : 'warning',
          title: `有${meta.badge === '待恢复' ? '待恢复' : '待完成'}的 Codex 客户端切换`,
          message: `${opTitle}${pending.target ? `（目标 ${pending.target}）` : ''}。${pending.message || '等待 Codex 退出后继续处理。'}`,
          duration: 8500,
          actions: [{ label: '查看待办', onClick: () => open() }]
        });
      }
    } else {
      toastedPendingRef.current = '';
    }

    if (notice) {
      const noticeKey = requestID || notice;
      if (toastedNoticeRef.current !== noticeKey) {
        toastedNoticeRef.current = noticeKey;
        const switchLabel = linked === false && listener?.enabled ? '预览停用独立入口…' : '预览切至主端口…';
        showToast({
          id: `codex-access-notice:${noticeKey}`,
          level: suggestMain ? 'error' : 'warning',
          title: suggestMain ? 'Codex 订阅直通可能已失效' : 'Codex 订阅直通诊断提示',
          message: `${notice}${requestID ? `（${requestID}）` : ''}`,
          duration: 10000,
          ...(suggestMain ? {
            actions: [{
              label: switchLabel,
              onClick: () => open({ operation: listener?.enabled ? 'disable' : 'attach-main' })
            }]
          } : {})
        });
      }
    } else {
      toastedNoticeRef.current = '';
    }

    if (!pending && lastResult) {
      const key = resultKeyOf(lastResult);
      if (!isDialogOpen && key && toastedResultRef.current !== key) {
        toastedResultRef.current = key;
        const opTitle = ACCESS_TITLES[lastResult.operation] || 'Codex 客户端接入';
        const stateMeta = RESULT_META[lastResult.state] || { label: '已核对', tone: 'slate' };
        showToast({
          id: `codex-access-result:${key}`,
          level: lastResult.state === 'complete' ? 'success' : 'warning',
          title: `${opTitle} · ${stateMeta.label}`,
          message: lastResult.message || '后台客户端切换已核验完成，快照已保留。',
          duration: 8500,
          actions: [{ label: '查看详情', onClick: () => open({ result: lastResult }) }]
        });
      }
    }
  }, [isDialogOpen, open, showToast, status]);

  useEffect(() => {
    if (!trayIntent) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) open(trayIntent); });
    return () => { active = false; };
  }, [open, trayIntent]);

  const setLinked = async (linked) => {
    setSavingPreference(true);
    setError('');
    try {
      await invoke({ action: 'preference', linked });
      await refresh();
    } catch (err) {
      setError(resolveErrorMessage(err, '联动偏好保存失败'));
    } finally {
      setSavingPreference(false);
    }
  };

  const discardBackup = useCallback(async (token) => {
    await invoke({ action: 'discardBackup', token });
    await refresh();
  }, [invoke, refresh]);

  const close = () => {
    ++dialogKey.current;
    const focus = dialog?.returnFocusRef?.current;
    setDialog(null);
    if (focus) requestAnimationFrame(() => focus.focus());
  };

  return (
    <AccessContext.Provider value={{ status, error, refresh, open, savingPreference, setLinked, discardBackup, invoke, dialogOpen: isDialogOpen }}>
      {children}
      {dialog && (
        <ClientAccessSheet
          key={dialogKey.current}
          intent={dialog}
          liveStatus={status}
          invoke={invoke}
          onChange={refresh}
          onResultSeen={markResultSeen}
          onClose={close}
        />
      )}
    </AccessContext.Provider>
  );
}

function RoutePill({ from, to }) {
  if (!from && !to) return null;
  if (from && to && from !== to) {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-surface-mut px-1.5 py-0.5 font-mono text-[11px] text-fg-body">
        <span>{from}</span>
        <ArrowRight size={11} className="text-fg-subtle" />
        <span>{to}</span>
      </span>
    );
  }
  return (
    <span className="inline-flex items-center rounded bg-surface-mut px-1.5 py-0.5 font-mono text-[11px] text-fg-body">
      {to || from}
    </span>
  );
}

function ClientAccessSheet({ intent, liveStatus, invoke, onChange, onResultSeen, onClose }) {
  const { confirm, confirmDialog } = useConfirm();
  const [operation, setOperation] = useState(intent.operation || intent.result?.operation);
  const [report, setReport] = useState(intent.result || null);
  const [accessURL, setAccessURL] = useState('');
  const [copiedURL, setCopiedURL] = useState(false);
  const [profile, setProfile] = useState(intent.profile || '');
  const [previewedProfile, setPreviewedProfile] = useState(intent.profile || '');
  const [selected, setSelected] = useState(null);
  const [adopt, setAdopt] = useState(false);
  const [correctURL, setCorrectURL] = useState(false);
  const [accessSecret, setAccessSecret] = useState('');
  const [mainToken, setMainToken] = useState('');
  const [recoveryID, setRecoveryID] = useState('');
  const [generationCheckText, setGenerationCheckText] = useState('');
  const [confirmed, setConfirmed] = useState(false);
  const [confirmGrowth, setConfirmGrowth] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(intent.result ? '' : 'status');
  const [cancelSent, setCancelSent] = useState(false);
  const active = useRef(false);
  const performing = useRef(false);
  const previewToken = useRef('');
  const seenLiveStatus = useRef(liveStatus);

  const updateReport = useCallback((next) => {
    if (!active.current) return;
    const { accessURL: once, ...nextReport } = next;
    const last = nextReport.lastResult;
    const matchingPending = nextReport.state === 'status' && nextReport.pending?.state === 'recovery' && last?.batchId === nextReport.pending.id;
    const settled = matchingPending ? { ...last, listener: nextReport.listener, pending: nextReport.pending } : nextReport;
    setReport(settled);
    if (['complete', 'partial', 'blocked', 'failed', 'rolledBack', 'reversed', 'restored', 'kept'].includes(settled.state)) {
      onResultSeen?.(settled);
    }
    if (nextReport.operation || nextReport.pending?.operation) {
      setOperation(nextReport.operation || nextReport.pending.operation);
    }
    if (once) {
      setAccessURL(once);
      setCopiedURL(false);
    }
    if (!['status', 'preview', 'needsSelection'].includes(next.state)) {
      setAccessSecret('');
      setMainToken('');
    }
    if (next.state === 'needsSelection') {
      setSelected(defaultStoreIDs(next.history?.discovery));
    }
  }, [onResultSeen]);

  const run = useCallback(async (input) => {
    if (performing.current) return undefined;
    performing.current = true;
    setBusy(input.action);
    if (input.action === 'preview') previewToken.current = input.token || '';
    setError('');
    setConfirmed(false);
    setConfirmGrowth(false);
    setCancelSent(false);
    setGenerationCheckText('');
    try {
      const next = await invoke(input);
      const outcome = pendingOutcomes[input.action];
      if (outcome && next.state === 'status' && !next.pending) {
        updateReport({
          ...next,
          state: outcome,
          ...(input.action === 'undoRestore' && !next.message
            ? { message: '已撤回上次还原，配置与会话已恢复至还原前状态。' }
            : {})
        });
      } else {
        updateReport(next);
      }
      if (!['status', 'preview'].includes(input.action)) void onChange();
      return next;
    } catch (err) {
      if (active.current) setError(resolveErrorMessage(err, 'Codex 客户端接入操作失败'));
      if (!['status', 'preview'].includes(input.action)) void onChange();
      return undefined;
    } finally {
      performing.current = false;
      if (active.current) setBusy('');
    }
  }, [invoke, onChange, updateReport]);

  const prepare = useCallback((nextOperation, options) => {
    setOperation(nextOperation);
    setPreviewedProfile(options.profile);
    if (nextOperation) {
      return run({
        action: 'preview',
        operation: nextOperation,
        profile: options.profile,
        ...(intent.standard ? { standard: true } : {}),
        ...(!options.token && (intent.settings || !options.useCurrentRevision) && intent.revision !== undefined ? { revision: intent.revision } : {}),
        ...(!options.token && intent.settings ? { settings: intent.settings } : {}),
        ...(options.stores !== null && options.stores !== undefined ? { stores: options.stores } : {}),
        ...(options.adopt ? { adopt: true } : {}),
        ...(options.correctURL ? { correctURL: true } : {}),
        ...(options.accessSecret ? { accessSecret: options.accessSecret } : {}),
        ...(options.mainToken ? { mainToken: options.mainToken } : {}),
        ...(options.token ? { token: options.token } : {})
      });
    }
    return undefined;
  }, [intent.revision, intent.settings, intent.standard, run]);

  useEffect(() => {
    active.current = true;
    queueMicrotask(async () => {
      if (!active.current || intent.result) return;
      if (intent.restoreSwitch) {
        await run({ action: 'previewRestore', token: intent.restoreSwitch, profile: intent.profile || '' });
        return;
      }
      if (intent.undoRestoreSwitch) {
        await run({ action: 'undoRestore', token: intent.undoRestoreSwitch, profile: intent.profile || '' });
        return;
      }
      const latest = await run({ action: 'status', profile: intent.profile || '' });
      if (active.current && latest && !latest.pending && intent.operation) {
        await prepare(intent.operation, { profile: intent.profile || '' });
      }
    });
    return () => { active.current = false; };
  }, [intent.operation, intent.profile, intent.restoreSwitch, intent.result, intent.undoRestoreSwitch, prepare, run]);

  useEffect(() => {
    if (busy || !liveStatus || seenLiveStatus.current === liveStatus) return;
    seenLiveStatus.current = liveStatus;
    if (!report?.pending || ['preview', 'needsSelection'].includes(report.state)) return;
    const latest = liveStatus.lastResult;
    if (latest?.batchId === report.pending.id && !['preview', 'needsSelection'].includes(latest.state)) {
      queueMicrotask(() => updateReport({ ...latest, pending: liveStatus.pending }));
    } else if (liveStatus.pending?.id === report.pending.id
      && (liveStatus.pending.state !== report.pending.state
        || liveStatus.pending.message !== report.pending.message
        || liveStatus.pending.canKeepCurrent !== report.pending.canKeepCurrent)) {
      queueMicrotask(() => updateReport(liveStatus));
    }
  }, [busy, liveStatus, report, updateReport]);

  const preview = (nextOperation, token) => {
    if (token) setRecoveryID(token);
    void prepare(nextOperation, {
      profile: profile.trim(),
      stores: selected,
      adopt,
      correctURL,
      accessSecret,
      mainToken,
      token,
      useCurrentRevision: Boolean(error)
    });
  };

  const close = async () => {
    if (busy && busy !== 'preview') return;
    if (busy === 'preview' || (report?.token && ['preview', 'needsSelection'].includes(report.state))) {
      try {
        await invoke({ action: 'cancel', token: busy === 'preview' ? previewToken.current : report.token });
      } catch (err) {
        if (active.current) setError(resolveErrorMessage(err, '取消预览失败'));
        return;
      }
    }
    onClose();
  };

  const cancelExecution = async () => {
    setCancelSent(true);
    try {
      await invoke({ action: 'cancel', token: report.token });
    } catch (err) {
      if (!active.current) return;
      setError(resolveErrorMessage(err, '取消执行失败'));
      setCancelSent(false);
    }
  };

  const copyURL = async () => {
    try {
      await navigator.clipboard.writeText(accessURL);
      setCopiedURL(true);
      window.setTimeout(() => { if (active.current) setCopiedURL(false); }, 2000);
    } catch (err) {
      setError(resolveErrorMessage(err, '复制失败，请手动选中复制'));
    }
  };

  const verifyGeneration = async () => {
    if (performing.current) return;
    performing.current = true;
    setBusy('verifyGeneration');
    setGenerationCheckText('');
    try {
      const latest = await invoke({ action: 'status', profile: report.profile || '' });
      if (!active.current) return;
      if (latest.currentProvider !== report.target) {
        setGenerationCheckText(`当前 provider 为 ${latest.currentProvider || '未知'}，请先核对配置。`);
      } else if (latest.generationRequestID) {
        setReport((previous) => ({ ...previous, generationRequestID: latest.generationRequestID }));
      } else {
        setGenerationCheckText('未发现切换后的已完成生成请求。');
      }
    } catch (err) {
      if (active.current) setGenerationCheckText(resolveErrorMessage(err, '生成请求核对失败'));
    } finally {
      performing.current = false;
      if (active.current) setBusy('');
    }
  };

  const handleDiscardBackup = async () => {
    if (!report?.lastSwitch || busy) return;
    const size = formatBytesMiB(report.lastSwitchSummary?.backupBytes);
    const ok = await confirm({
      title: '永久清理此批备份快照？',
      message: `将删除批次 ${report.lastSwitch} 的配置、SQLite 与日志备份${size ? `（${size}）` : ''}。清理后无法再从此快照一键还原，但不会影响当前已同步的会话。`,
      confirmText: '确认永久清理',
      danger: true
    });
    if (!ok) return;
    await run({ action: 'discardBackup', token: report.lastSwitch });
  };

  const handleUndoRestore = async () => {
    if (!report?.lastSwitch || busy) return;
    const ok = await confirm({
      title: '确认撤回上次还原？',
      message: '将把本地配置文件、独立入口状态以及 SQLite 与会话日志恢复到上次还原前的状态。继续前请确认已完全退出 Codex CLI、App 及 app-server。',
      confirmText: '确认撤回还原'
    });
    if (!ok) return;
    await run({ action: 'undoRestore', token: report.lastSwitch });
  };

  const state = report?.state;
  const pending = report?.pending;
  const isPreview = state === 'preview';
  const isRestorePreview = state === 'restorePreview';
  const picker = state === 'needsSelection' && report?.history?.discovery;
  const showOptions = state === 'status' && !pending && !operation;
  const listenerOnly = report?.linked === false && (operation === 'enable' || operation === 'disable');
  const standardConflicts = isPreview ? (report?.standardConflicts || []) : [];
  const isStandardConflict = standardConflicts.length > 0;
  const hasIssues = Boolean(report?.issues?.length || report?.needsSecret || report?.needsMainToken);
  const askAdopt = Boolean(!isStandardConflict && report?.canAdopt && hasIssues);
  const askURL = Boolean(!isStandardConflict && report?.canCorrectURL && hasIssues);
  const isBlockedLogs = isPreview && Boolean(report?.history?.excludedIds > 0);
  const canExecute = isPreview && Boolean(report?.token) && !hasIssues && !isBlockedLogs && !error;
  const writesClient = !listenerOnly && Boolean(report?.target || report?.diff?.length);
  const isFreshEnv = isPreview && writesClient && isFreshCodexEnvironment(report, { writesClient });
  const growthSummary = isPreview && !isBlockedLogs && !hasIssues && !isStandardConflict && (!report?.running || report?.canDefer)
    ? summarizeHeadGrowth(report?.history, report?.target)
    : null;
  const isExecuting = ['execute', 'restoreCompleted', 'restore', 'reverse', 'undoRestore'].includes(busy);
  const isResultState = ['complete', 'partial', 'blocked', 'failed', 'interrupted', 'rolledBack', 'reversed', 'restored', 'kept'].includes(state);
  const asksExit = (canExecute && writesClient && !report?.running && !isFreshEnv)
    || isRestorePreview
    || (pending && !isPreview && pending.state !== 'review');
  const needsGrowthConfirm = Boolean(canExecute && growthSummary && !confirmGrowth);
  const canKeep = pending && ['waiting', 'review'].includes(pending.state);
  const reverse = canKeep
    && ((intent.operation === 'enable' && pending.operation === 'disable')
      || (intent.operation === 'disable' && pending.operation === 'enable'));
  const canRetryPreview = (isPreview && (hasIssues || report?.running)) || Boolean(picker) || Boolean(error && operation);
  const needsInput = (report?.needsSecret && !accessSecret.trim())
    || (report?.needsMainToken && !mainToken.trim())
    || (picker && !selected?.length)
    || (askAdopt && !adopt)
    || (askURL && !correctURL);
  const selectionReady = isPreview || Boolean(picker);
  const canVerifyGeneration = ['complete', 'partial', 'blocked'].includes(state)
    && writesClient
    && ['openai', MANAGED_PROVIDER].includes(report?.target)
    && !['detach', 'maintain'].includes(operation);

  const changeProfile = (value) => {
    setProfile(value);
    setSelected(null);
    setConfirmed(false);
    setConfirmGrowth(false);
    setAdopt(false);
    setCorrectURL(false);
    setAccessSecret('');
    setMainToken('');
  };
  const toggleStore = (store) => {
    const id = typeof store === 'string' ? store : store.identity;
    setSelected((old) => (old?.includes(id) ? old.filter((v) => v !== id) : [...(old || []), id]));
  };
  const profileChanged = profile.trim() !== previewedProfile;
  const refreshProfile = () => {
    setPreviewedProfile(profile.trim());
    void run({ action: 'status', profile: profile.trim() });
  };

  // 头部标题、方向胶囊与状态徽章
  const title = isRestorePreview
    ? '预览还原上次切换'
    : pending && !isPreview
      ? pendingMetaOf(pending.state).title
      : isExecuting
        ? (busy === 'restoreCompleted' ? '正在还原切换快照' : busy === 'undoRestore' ? '正在撤回上次还原' : '正在切换并同步会话')
        : showOptions
          ? '切换 Codex 客户端接入'
          : ACCESS_TITLES[operation] || (state === 'restored' ? '撤回上次还原' : 'Codex 客户端接入');

  const routeFrom = isRestorePreview
    ? report?.currentProvider
    : report?.currentProvider;
  const routeTo = isRestorePreview
    ? report?.target
    : (!listenerOnly ? (report?.target || pending?.target) : '');

  const statusBadge = (() => {
    if (isExecuting) {
      return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">执行中</span>;
    }
    if (isRestorePreview) {
      const c = report?.history?.restoreCase || 'A';
      return (
        <span className={`${c === 'A' ? 'tone-emerald' : 'tone-amber'} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>
          情况 {c}
        </span>
      );
    }
    if (isPreview) {
      if (isStandardConflict) return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">非标准配置</span>;
      if (isBlockedLogs) return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">已阻止</span>;
      if (report?.running) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">Codex 运行中</span>;
      if (hasIssues) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">需先核对</span>;
      if (growthSummary) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">需确认偏移风险</span>;
      return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">待确认</span>;
    }
    if (picker) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">选择会话库</span>;
    if (pending && !isPreview) {
      const pm = pendingMetaOf(pending.state);
      return <span className={`tone-${pm.tone} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>{pm.badge}</span>;
    }
    if (RESULT_META[state]) {
      const rm = RESULT_META[state];
      return <span role="status" className={`tone-${rm.tone} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>{rm.label}</span>;
    }
    if (showOptions && report?.issues?.length > 0) {
      return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">配置异常</span>;
    }
    if (showOptions && report?.currentProvider) {
      return <span className="tone-emerald inline-flex h-5 items-center rounded border px-1.5 font-mono text-[11px] font-medium">当前 · {report.currentProvider}</span>;
    }
    return null;
  })();

  const showStepper = isPreview || Boolean(picker) || isExecuting || (isResultState && !pending);
  const currentStep = isExecuting ? 2 : isResultState ? 3 : 1;

  // 构建 3 列 KPI 摘要（预览就绪 / 运行中）
  const buildPreviewKpis = () => {
    const listener = report?.listener;
    const switches = ['enable', 'disable', 'attach-main', 'attach-subscription'].includes(operation);
    const targetEnabled = ['enable', 'attach-subscription'].includes(operation);
    const listenerLabel = listener?.state === 'inconsistent'
      ? '状态不一致'
      : subscriptionProxyStateMeta(listener?.state).label;
    const listenerSub = [
      listener?.listenAddr || '未监听',
      `在途请求 ${listener?.activeRequests ?? 0}`,
      `WS ${listener?.activeWebSockets ?? 0}`,
      ...(listener?.clients?.length ? [listener.clients.join('、')] : [])
    ].join(' · ');

    const diffCount = (report?.diff || []).length;
    const cfgFileCount = [...new Set([
      ...(report?.configPaths || []),
      ...(report?.history?.discovery?.configPaths || []),
      ...(report?.diff || []).map((d) => d.file)
    ].filter(Boolean))].length;

    const history = report?.history;
    const totalPending = (history?.stores || []).reduce((sum, s) => sum + Number(s.expected || 0), 0);
    const totalActive = (history?.stores || []).reduce((sum, s) => sum + Number(s.active || 0), 0);
    const totalArchived = (history?.stores || []).reduce((sum, s) => sum + Number(s.archived || 0), 0);

    const kpis = [
      {
        label: '独立入口监听',
        value: switches ? (
          <>
            <span>{listenerLabel}</span>
            <ArrowRight size={13} className="text-fg-subtle" />
            <span className={targetEnabled ? 'text-success' : 'text-fg-muted'}>{targetEnabled ? '启用' : '停用'}</span>
          </>
        ) : (
          <span>{listenerLabel}（不变）</span>
        ),
        sub: listenerSub
      }
    ];

    if (!listenerOnly) {
      kpis.push({
        label: '客户端配置',
        value: `${cfgFileCount || 1} 份文件 · ${diffCount} 处改动`,
        sub: report?.target ? `目标 provider ${report.target}${report.profile ? ` · Profile ${report.profile}` : ''}` : '仅校准配置'
      });
      if (history && !['detach', 'maintain'].includes(operation)) {
        kpis.push({
          label: '本地会话同步',
          value: `${Number(history.unique || 0).toLocaleString()} 个线程`,
          sub: `活动 ${totalActive} · 归档 ${totalArchived} · 待迁 ${totalPending} · 排除 ${history.excludedIds || 0}`
        });
      }
    }
    return kpis;
  };

  // 构建底栏左侧
  const footerStart = (() => {
    if (isExecuting) {
      return <span className="text-fg-muted">安全事务保护中 · 期间请勿打开 Codex</span>;
    }
    if (asksExit) {
      return (
        <label className="flex cursor-pointer items-center gap-2 text-xs text-fg-body">
          <input
            type="checkbox"
            className="app-checkbox"
            checked={confirmed}
            disabled={Boolean(busy)}
            onChange={(e) => setConfirmed(e.target.checked)}
          />
          <span>
            {isRestorePreview
              ? '我已退出 Codex，确认执行还原'
              : '我已退出使用这些库的 Codex CLI、App 和 app-server，并确认本次范围。'}
          </span>
        </label>
      );
    }
    if (showOptions) {
      return <span className="text-fg-muted">所有操作先预览影响范围，确认后才会写入磁盘。</span>;
    }
    if (isPreview && isStandardConflict) {
      return <span className="text-fg-muted">清理第三方接入字段后，点击右侧重新检测。</span>;
    }
    if (isPreview && report?.running) {
      return <span className="text-warn">{report?.canDefer ? '退出 Codex 后点击右侧「重新检测」，或选择延后切换。' : '完全退出 Codex 后点击右侧「重新检测」即可立即写入。'}</span>;
    }
    if (isBlockedLogs) {
      return <span className="text-danger">处理缺失或冲突日志后，点击右侧重新预览。</span>;
    }
    if (isPreview && hasIssues) {
      return <span className="text-fg-muted">完成上述确认后将重新计算安全预览。</span>;
    }
    if (isPreview && isFreshEnv) {
      return <span className="text-fg-muted">随时可在接入后「解除接入」清除受管字段或通过快照整体回退。</span>;
    }
    if (isResultState && report?.lastSwitch) {
      return <span className="text-fg-muted">如发现异常，可点击右侧「预览还原」回退本批改动。</span>;
    }
    return null;
  })();

  // 构建底栏右侧按钮
  const footerRight = (
    <>
      {!isExecuting && (
        <Button
          variant={intent.standard && isResultState && state === 'complete' ? 'primary' : 'secondary'}
          size="sm"
          disabled={Boolean(busy && busy !== 'preview')}
          onClick={close}
        >
          {selectionReady || isRestorePreview || busy === 'preview'
            ? '取消'
            : (intent.standard && isResultState && state === 'complete' ? '完成，进入管理页' : '关闭')}
        </Button>
      )}
      {busy === 'execute' && report?.token && (
        <Button size="sm" variant="secondary" disabled={cancelSent} onClick={cancelExecution}>
          {cancelSent ? '已请求取消' : '取消执行'}
        </Button>
      )}
      {!report && error && (
        <Button size="sm" disabled={Boolean(busy)} onClick={refreshProfile}>刷新状态</Button>
      )}
      {state === 'status' && !pending && report?.lastSwitch && report?.restoreIncomplete && (
        <Button
          size="sm"
          variant="secondary"
          disabled={Boolean(busy)}
          onClick={() => void run({ action: 'keepRestoreCurrent', token: report.lastSwitch })}
        >
          保留现状并解除锁定
        </Button>
      )}
      {state === 'status' && !pending && report?.lastSwitch && !report?.restoreIncomplete && (
        <Button size="sm" variant="ghost" className="text-danger hover:bg-danger-soft" disabled={Boolean(busy)} onClick={handleDiscardBackup}>
          清理备份…
        </Button>
      )}
      {!busy && !pending && report?.lastSwitch && !isRestorePreview && (
        <Button
          size="sm"
          variant="secondary"
          onClick={() => (report.canUndoRestore
            ? void handleUndoRestore()
            : void run({ action: 'previewRestore', token: report.lastSwitch }))}
        >
          {report.canUndoRestore ? '撤回上一次还原' : '预览还原'}
        </Button>
      )}
      {isRestorePreview && (
        <Button
          size="sm"
          variant="primary"
          disabled={Boolean(busy) || !confirmed}
          onClick={() => run({ action: 'restoreCompleted', token: report.batchId })}
        >
          确认还原
        </Button>
      )}
      {(canRetryPreview || (selectionReady && profileChanged)) && !isExecuting && (
        <Button
          size="sm"
          variant={canExecute && !report?.running ? 'secondary' : 'primary'}
          disabled={Boolean(busy) || (needsInput && !profileChanged)}
          onClick={() => preview(operation, pending?.id || recoveryID)}
        >
          {picker
            ? '确认所选库并预览'
            : isStandardConflict
              ? '我已恢复默认，重新检测'
              : (isPreview && report?.running && !hasIssues ? '重新检测' : '重新预览')}
        </Button>
      )}
      {pending && !isPreview && !isExecuting && (
        <>
          <Button
            size="sm"
            variant={reverse ? 'primary' : 'secondary'}
            disabled={Boolean(busy) || (pending.state === 'recovery' && !confirmed)}
            onClick={() => run({ action: canKeep ? 'reverse' : 'restore', token: pending.id })}
          >
            {canKeep ? '撤回提前启停' : '撤回本批改动'}
          </Button>
          <Button
            size="sm"
            variant={reverse ? 'secondary' : 'primary'}
            disabled={Boolean(busy) || (asksExit && !confirmed)}
            onClick={() => (pending.state === 'review'
              ? preview(pending.operation, pending.id)
              : run({ action: 'continue', token: pending.id }))}
          >
            {pending.state === 'review' ? '查看新预览' : '重新检查并继续'}
          </Button>
        </>
      )}
      {canExecute && report?.canDefer && report?.running && !isExecuting && (
        <Button
          variant="secondary"
          size="sm"
          disabled={Boolean(busy) || profileChanged || needsGrowthConfirm}
          onClick={() => run({
            action: 'defer',
            token: report.token,
            ...(growthSummary ? { confirmHeadGrowth: true } : {})
          })}
        >
          先启停入口，退出后切换
        </Button>
      )}
      {isBlockedLogs && !isExecuting && (
        <Button size="sm" variant="primary" disabled>确认执行</Button>
      )}
      {canExecute && !report?.running && !isExecuting && (
        <Button
          size="sm"
          variant="primary"
          disabled={Boolean(busy) || profileChanged || (asksExit && !confirmed) || needsGrowthConfirm}
          onClick={() => run({
            action: 'execute',
            token: report.token,
            ...(growthSummary ? { confirmHeadGrowth: true } : {})
          })}
        >
          {intent.standard ? '确认接入' : '确认执行'}
        </Button>
      )}
    </>
  );

  // 渲染主体内容
  const renderBody = () => {
    if (isExecuting) {
      return (
        <SyncProgress
          key={busy}
          action={busy}
          invoke={invoke}
          linked={!listenerOnly}
          fallback={WORKING_LABELS[busy] || '正在执行切换与同步…'}
        />
      );
    }

    const resolvedMainConfigPath = resolveCodexConfigPaths({
      configPaths: report?.configPaths,
      configHome: report?.configHome || '',
      profile: report?.profile || profile || '',
      profileLegacy: Boolean(report?.profileLegacy),
      standardConflicts: report?.standardConflicts || []
    }).mainPath;

    return (
      <div className="space-y-3.5">
        {busy && (
          <SyncProgress
            key={busy}
            action={busy}
            invoke={invoke}
            compact
            fallback={WORKING_LABELS[busy] || '正在核对状态…'}
          />
        )}

        {error && (
          <Callout tone="danger" title="操作未完成">
            {error}
            {intent.settings && error.includes('入口版本已变化') && '\n请关闭本窗口，回到接入页刷新设置后重新预览。'}
          </Callout>
        )}

        {/* 一次性接入地址：标准首次接入完成后折叠收为备用，避免本机已写入后重复粘贴；其他场景高对比展开 */}
        {accessURL && (
          <OnceAccessURLBlock
            url={accessURL}
            copied={copiedURL}
            onCopy={copyURL}
            collapsible={Boolean(intent.standard && isResultState && state === 'complete')}
            configPath={resolvedMainConfigPath}
          />
        )}

        {/* 1. 选择目标视图 */}
        {showOptions && report && (() => {
          const profileInvalid = Boolean(report.issues?.length) && !profileChanged;
          const entryModeIsPool = report.listener?.mode === 'pool';
          const entryModeLabel = entryModeIsPool ? '账号池' : '订阅直通';
          return (
          <>
            <div className="grid grid-cols-2 gap-2.5">
              {[
                {
                  op: 'attach-main',
                  title: '主端口 · 账号池',
                  provider: MANAGED_PROVIDER,
                  tone: 'indigo',
                  isCurrent: Boolean(report.managed) && isManagedProvider(report.currentProvider),
                  desc: `停用独立入口，客户端改走 Sinuo 主端口账号池调度，并将本机历史会话对齐至 ${MANAGED_PROVIDER}。`,
                  dot: 'bg-accent-solid',
                  addr: '主端口 /v1'
                },
                {
                  op: 'attach-subscription',
                  title: `独立入口 · ${entryModeLabel}`,
                  provider: 'openai',
                  tone: entryModeIsPool ? 'indigo' : 'emerald',
                  isCurrent: Boolean(report.managed) && report.currentProvider === 'openai' && Boolean(report.listener?.enabled),
                  desc: entryModeIsPool
                    ? '启用独立入口并按当前「账号池」模式转发，保持官方顶层配置，并将主端口新建会话对齐回 openai。'
                    : '启用独立入口直连 ChatGPT 订阅，恢复官方顶层配置，并将主端口新建会话对齐回 openai。',
                  dot: entryModeIsPool ? 'bg-accent-solid' : 'bg-success-solid',
                  addr: report.listener?.listenAddr || `${report.listener?.listen_host || '127.0.0.1'}:${report.listener?.listen_port || 28088}`
                }
              ].map((card) => (
                <button
                  key={card.op}
                  type="button"
                  disabled={Boolean(busy) || profileInvalid}
                  onClick={() => preview(card.op)}
                  className={`flex flex-col gap-1.5 rounded-[10px] border p-3.5 text-left transition-all hover:border-accent-ring hover:shadow-sm disabled:cursor-not-allowed disabled:opacity-50 ${
                    card.isCurrent ? 'border-line-strong bg-surface-sub' : 'border-line bg-surface'
                  }`}
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[13px] font-semibold text-fg">{card.title}</span>
                    <span className={`tone-${card.tone} rounded border px-1.5 font-mono text-[10.5px] leading-[17px]`}>
                      {card.provider}
                    </span>
                  </div>
                  <p className="text-xs leading-relaxed text-fg-muted">{card.desc}</p>
                  <div className="mt-1 flex items-center gap-1.5 text-[11.5px] text-fg-body">
                    <span className={`h-[7px] w-[7px] shrink-0 rounded-full ${card.dot}`} />
                    <span className="truncate font-mono">{card.addr}</span>
                    {card.isCurrent ? (
                      <span className="tone-slate ml-auto rounded border px-1.5 text-[10.5px] leading-[17px]">当前</span>
                    ) : (
                      <span className="ml-auto font-medium text-accent-fg">预览切换 →</span>
                    )}
                  </div>
                </button>
              ))}
            </div>

            <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
              <div className="px-3.5 py-2">
                <div className="flex min-h-9 items-center gap-4">
                  <div className="min-w-0 flex-1">
                    <label htmlFor="client-access-profile" className="text-[13px] text-fg">作用域 Profile</label>
                    <div className="mt-0.5 text-[11.5px] text-fg-muted">留空即管理主配置 ~/.codex/config.toml；如使用独立 profile 可在此指定。</div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <input
                      id="client-access-profile"
                      className="desk-field w-32 font-mono text-xs"
                      placeholder="默认（主配置）"
                      value={profile}
                      disabled={Boolean(busy)}
                      onChange={(e) => changeProfile(e.target.value)}
                    />
                    <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={refreshProfile}>
                      核对 profile
                    </Button>
                  </div>
                </div>
                {report.issues?.length > 0 && (
                  <div role="alert" className="mt-2 rounded-lg border border-danger-line bg-danger-soft px-2.5 py-2 text-xs text-danger">
                    {report.issues.map((issue, idx) => (
                      <p key={idx} className="break-words">{issue}</p>
                    ))}
                  </div>
                )}
              </div>
              {report.managed && (
                <div className="flex min-h-11 items-center gap-4 px-3.5 py-2">
                  <div className="min-w-0 flex-1">
                    <div className="text-[13px] text-fg">配置维护与解除</div>
                    <div className="mt-0.5 text-[11.5px] text-fg-muted">
                      主端口变化后校准 <code className="font-mono">{MANAGED_PROVIDER}</code> 表，或按字段基线恢复接入前原始配置。
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <Button size="sm" variant="secondary" disabled={Boolean(busy) || profileInvalid} onClick={() => preview('maintain')}>
                      校准配置…
                    </Button>
                    <Button size="sm" variant="ghost" className="text-danger hover:bg-danger-soft" disabled={Boolean(busy) || profileInvalid} onClick={() => preview('detach')}>
                      解除接入…
                    </Button>
                  </div>
                </div>
              )}
            </div>
          </>
          );
        })()}

        {/* 2. 还原预览视图 */}
        {isRestorePreview && report && (
          <RestorePreviewBody
            historyReport={report.history}
            message={report.message}
            configPaths={report.restoreConfigPaths || []}
            isLinked
          />
        )}

        {/* 3. 待办 / 待恢复视图 */}
        {pending && !isPreview && report && (
          <>
            <Callout
              tone={pending.state === 'recovery' ? 'danger' : 'warn'}
              icon={pending.state === 'waiting' ? Clock : AlertTriangle}
              title={pending.state === 'waiting'
                ? '独立入口已提前切换，正在等待本机 Codex 退出'
                : pending.state === 'review'
                  ? '等待期间配置、会话或入口已变化，请重新查看预览'
                  : '本批写入已中断，请核对后继续完成或撤回'}
            >
              {pending.message || report.message || '退出所有 Codex 客户端后，点击下方按钮继续或撤回。'}
            </Callout>

            <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
              <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
                <span className="text-fg-body">待办批次</span>
                <span className="selectable font-mono text-xs text-fg-muted">{pending.id}</span>
              </div>
              <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
                <div>
                  <div className="text-fg-body">原入口状态</div>
                  <div className="text-[11.5px] text-fg-muted">撤回提前启停后将自动恢复至此状态。</div>
                </div>
                <span className="tone-slate rounded border px-1.5 text-[11px] leading-[18px]">
                  {pending.originalEnabled ? '已启用' : '已停用'}
                </span>
              </div>
              {report.listener && (
                <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
                  <span className="text-fg-body">当前独立入口</span>
                  <span className={`${report.listener.state === 'running' ? 'tone-emerald' : 'tone-slate'} rounded border px-1.5 font-mono text-[11px] leading-[18px]`}>
                    {subscriptionProxyStateMeta(report.listener.state).label}
                    {report.listener.listenAddr ? ` · ${report.listener.listenAddr}` : ''}
                  </span>
                </div>
              )}
              {(canKeep || pending.canKeepCurrent) && (
                <div className="flex min-h-11 items-center justify-between gap-4 px-3.5 py-2">
                  <div className="min-w-0 flex-1">
                    <div className="text-[12.5px] text-fg">{pending.canKeepCurrent ? '结束旧批次' : '放弃切换、保持当前状态'}</div>
                    <div className="text-[11.5px] text-fg-muted">
                      {pending.canKeepCurrent
                        ? '核对配置和会话历史后解除锁定，保留当前独立入口与备份。'
                        : '取消本条待办，保留已经启停的独立入口，不再自动修改 Codex 配置。'}
                    </div>
                  </div>
                  <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => run({ action: 'keep', token: pending.id })}>
                    {pending.canKeepCurrent ? '保留当前入口' : '保留现状'}
                  </Button>
                </div>
              )}
            </div>

            {(report.diff?.length > 0 || report.history) && (
              <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                {report.diff?.length > 0 && <TomlDiffDisclosure report={report} operation={pending.operation} defaultOpen={false} />}
                {report.history && <StoresLogsDisclosure report={report.history} />}
              </div>
            )}
          </>
        )}

        {/* 4. 变更预览 & 选库视图 */}
        {selectionReady && report && (isStandardConflict ? (
          <StandardConflictBlock
            conflicts={standardConflicts}
            configPath={resolvedMainConfigPath}
            onOpenManual={intent.onOpenManualConfig ? () => {
              const openManual = intent.onOpenManualConfig;
              void close().then(() => openManual());
            } : null}
          />
        ) : (
          <>
            {/* Codex 运行中警告 */}
            {isPreview && report.running && (
              <Callout
                tone="warn"
                title="检测到 Codex 正在占用会话库"
              >
                {report.running}
                {'\n'}为防止写坏 SQLite 与日志，不能在运行中同步会话。
                {report.canDefer && isManagedProvider(report.target) && '\n提示：如先停用，仍指向独立入口的 Codex 可能暂时无法请求。'}
              </Callout>
            )}

            {/* 日志阻断 */}
            {isBlockedLogs && <ExclusionsBlock report={report.history} />}

            {/* 配置冲突或阻断问题 */}
            {report.issues?.length > 0 && !isBlockedLogs && (
              <Callout tone={askAdopt || askURL || report.needsSecret || report.needsMainToken ? 'warn' : 'danger'} title="执行前需先核对以下问题">
                <ul className="list-disc space-y-0.5 pl-4">
                  {report.issues.map((issue, idx) => <li key={idx}>{issue}</li>)}
                </ul>
              </Callout>
            )}

            {/* 冲突处理与凭据输入卡 */}
            {(askAdopt || askURL || report.needsSecret || report.needsMainToken) && (
              <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                <div className="bg-surface-sub px-3.5 py-2 text-xs font-semibold text-fg">核对配置冲突与凭据</div>
                {askAdopt && (
                  <label className="flex cursor-pointer items-start gap-2.5 px-3.5 py-2.5 text-xs text-fg-body hover:bg-surface-sub">
                    <input
                      type="checkbox"
                      className="app-checkbox mt-0.5"
                      checked={adopt}
                      disabled={Boolean(busy)}
                      onChange={(e) => setAdopt(e.target.checked)}
                    />
                    <div>
                      <div className="font-medium text-fg">采用现有同名 <code className="font-mono">{MANAGED_PROVIDER}</code> 配置并重新核对</div>
                      <div className="mt-0.5 text-[11.5px] text-fg-muted">检测到同名 provider 表缺少 Sinuo 管理基线；勾选后将按主端口校验并纳入受管范围。</div>
                    </div>
                  </label>
                )}
                {askURL && (
                  <label className="flex cursor-pointer items-start gap-2.5 px-3.5 py-2.5 text-xs text-fg-body hover:bg-surface-sub">
                    <input
                      type="checkbox"
                      className="app-checkbox mt-0.5"
                      checked={correctURL}
                      disabled={Boolean(busy)}
                      onChange={(e) => setCorrectURL(e.target.checked)}
                    />
                    <div>
                      <div className="font-medium text-fg">将现有地址替换为本机订阅地址</div>
                      <div className="mt-0.5 text-[11.5px] text-fg-muted">原值保存在 Sinuo 私有恢复记录中，解除接入时可按原样恢复。</div>
                    </div>
                  </label>
                )}
                {report.needsSecret && (
                  <div className="flex items-center gap-4 px-3.5 py-2.5">
                    <div className="min-w-0 flex-1">
                      <label htmlFor="client-access-secret" className="text-[12.5px] font-medium text-fg">订阅入口接入密钥</label>
                      <div className="mt-0.5 text-[11.5px] text-fg-muted">仅用于本地校验并写入脱敏配置，不落日志。</div>
                    </div>
                    <input
                      type="password"
                      id="client-access-secret"
                      className="desk-field w-48 font-mono text-xs"
                      autoComplete="off"
                      placeholder="粘贴订阅入口密钥或地址"
                      value={accessSecret}
                      disabled={Boolean(busy)}
                      onChange={(e) => setAccessSecret(e.target.value)}
                    />
                  </div>
                )}
                {report.needsMainToken && (
                  <div className="flex items-center gap-4 px-3.5 py-2.5">
                    <div className="min-w-0 flex-1">
                      <label htmlFor="client-access-main-token" className="text-[12.5px] font-medium text-fg">主端口入口令牌</label>
                      <div className="mt-0.5 text-[11.5px] text-fg-muted">用于写入 <code className="font-mono">experimental_bearer_token</code>，仅本地校验并脱敏展示。</div>
                    </div>
                    <input
                      type="password"
                      id="client-access-main-token"
                      className="desk-field w-48 font-mono text-xs"
                      autoComplete="off"
                      placeholder="粘贴主端口鉴权令牌"
                      value={mainToken}
                      disabled={Boolean(busy)}
                      onChange={(e) => setMainToken(e.target.value)}
                    />
                  </div>
                )}
              </div>
            )}

            {/* 选库器 */}
            {picker && (
              <StorePickerCard
                discovery={picker}
                selected={selected || []}
                disabled={Boolean(busy)}
                onToggle={toggleStore}
                title="选择实际使用的库"
              />
            )}

            {/* 3 列 KPI 摘要 */}
            {isPreview && <KpiGrid items={buildPreviewKpis()} />}

            {/* 全新空白环境提示 */}
            {isFreshEnv && (
              <Callout tone="info" title="全新空白环境：将自动创建所需目录与配置文件">
                当前未发现已有配置与历史会话，无需退出进程或同步会话。首次打开 Codex 后登录 ChatGPT 账号即可直接使用；后续「解除接入」会清除受管字段（保留空配置文件与目录），如需整份撤回可使用「还原快照」。
              </Callout>
            )}

            {/* 已初始化入口未接管自动轮换提示 */}
            {isPreview && report.autoRotatedSecret && (
              <Callout tone="info" title="独立入口此前已初始化，本次将自动签发新密钥写入">
                无需手动翻找旧的一次性地址，确认后 Sinuo 会签发新密钥并直接写入 {resolvedMainConfigPath}。
                {'\n'}注意：若其他设备、其他 Profile 或手动配置正在使用旧接入地址，确认后旧地址将立即失效。
              </Callout>
            )}

            {/* 不等长历史首行增长风险二次确认盒 */}
            {growthSummary && (
              <HeadGrowthRiskCard
                summary={growthSummary}
                target={report.target}
                checked={confirmGrowth}
                disabled={Boolean(busy)}
                onChange={setConfirmGrowth}
              />
            )}

            {/* 后端补充提示（如联动已关闭、同步范围说明等） */}
            {report.message && (
              <Callout tone="info">{report.message}</Callout>
            )}

            {/* 渐进展开区：配置 Diff + 会话库日志 + 备份保障 */}
            {!listenerOnly && (
              <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                <TomlDiffDisclosure
                  key={`diff-${state}-${Boolean(hasIssues)}-${Boolean(report.running)}-${Boolean(isBlockedLogs)}`}
                  report={report}
                  operation={operation}
                  defaultOpen={isPreview && !report.running && !isBlockedLogs && !hasIssues}
                />
                {report.history && !picker && (
                  <StoresLogsDisclosure
                    key={`stores-${state}-${Boolean(report.history?.logs?.grownFiles > 0)}-${Boolean(isBlockedLogs)}`}
                    report={report.history}
                  />
                )}
                {report.history && <BackupDisclosure report={report.history} />}
              </div>
            )}
          </>
        ))}

        {/* 5. 执行结果视图 */}
        {isResultState && !pending && report && (
          <>
            {(() => {
              const totalMs = totalTimingsMs(report.history?.timings);
              const durationNote = totalMs > 0 ? `（耗时 ${formatDurationMs(totalMs)}）` : '';
              const tone = state === 'complete'
                ? 'success'
                : ['failed', 'blocked'].includes(state)
                  ? 'danger'
                  : ['partial', 'interrupted'].includes(state)
                    ? 'warn'
                    : 'info';
              const updatedRows = (report.history?.stores || []).reduce((sum, s) => sum + Number(s.updated || 0), 0);
              const updatedLogs = Number(report.history?.logs?.update || 0);
              const headline = state === 'complete'
                ? `${ACCESS_TITLES[operation] || '客户端切换'}已完成${durationNote}`
                : `${ACCESS_TITLES[operation] || '客户端接入'} · ${RESULT_META[state]?.label || state}`;
              const summaryParts = [];
              if (report.message) summaryParts.push(report.message);
              if (updatedRows > 0 || updatedLogs > 0) {
                summaryParts.push(`更新 ${updatedRows.toLocaleString()} 行索引与 ${updatedLogs.toLocaleString()} 份日志`);
              }
              return (
                <Callout tone={tone} title={headline}>
                  {summaryParts.join('\n') || '已完成核验。'}
                </Callout>
              );
            })()}

            {/* 下一步：核对实际生成请求 */}
            {canVerifyGeneration && (
              <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
                <div className="flex items-center justify-between gap-4 px-3.5 py-2.5">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-fg">
                      <span>
                        {report.generationRequestID
                          ? '已验证实际对话链路生效'
                          : (intent.standard ? '最后一步：重启 Codex 并验证首条请求' : '下一步：重新打开 Codex 验证续聊')}
                      </span>
                      {report.generationRequestID && (
                        <span className="tone-emerald rounded border px-1.5 text-[10.5px] leading-[17px]">已通过</span>
                      )}
                    </div>
                    <div className="mt-0.5 text-[11.5px] text-fg-muted">
                      {report.generationRequestID ? (
                        <>已捕获切换后的已完成生成请求：<code className="selectable font-mono text-fg-body">{report.generationRequestID}</code></>
                      ) : (
                        generationCheckText || (intent.standard
                          ? '重启 Codex（桌面端 ⌘Q 退出重开 / CLI 新开终端 / IDE 重载窗口）后，新建对话发一句 “hi”，再点右侧核对。'
                          : '重新打开 Codex 任选一条历史会话发出新消息，然后点击右侧按钮确认已走目标入口。')
                      )}
                    </div>
                  </div>
                  {report.generationRequestID ? (
                    <span className="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-success">
                      <CheckCircle2 size={14} />验证完成
                    </span>
                  ) : (
                    <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={verifyGeneration}>
                      {intent.standard ? '核对首条请求' : '核对生成请求'}
                    </Button>
                  )}
                </div>
              </div>
            )}

            {report.requestID && (
              <p className="selectable break-all px-1 font-mono text-[11.5px] text-fg-muted">
                诊断请求 ID · {report.requestID}
              </p>
            )}

            {report.history?.excludedIds > 0 && <ExclusionsBlock report={report.history} />}

            {((report.history?.stores?.length > 0 || report.history?.logs || report.history?.backupDir) || report.diff?.length > 0) && (
              <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                {report.history && <StoresLogsDisclosure report={report.history} defaultOpen={state === 'partial' || state === 'blocked'} />}
                {report.diff?.length > 0 && <TomlDiffDisclosure report={report} operation={operation} defaultOpen={false} />}
                {report.history && <BackupDisclosure report={report.history} />}
              </div>
            )}
          </>
        )}
      </div>
    );
  };

  return (
    <>
      <Sheet
        open
        onClose={close}
        title={title}
        icon={Cable}
        width={650}
        closeDisabled={Boolean(busy && busy !== 'preview')}
        headerBadge={<RoutePill from={routeFrom} to={routeTo} />}
        headerActions={statusBadge}
        topBar={showStepper ? <WorkflowStepper step={currentStep} /> : null}
        footerStart={footerStart}
        footer={footerRight}
      >
        <div className="pt-3.5">{renderBody()}</div>
      </Sheet>
      {confirmDialog}
    </>
  );
}
