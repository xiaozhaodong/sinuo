// ============================================
// HistorySyncSheet - 手动会话同步、中断恢复与手动快照还原的统一 Sheet
// 复用与 CodexClientAccess 完全一致的桌面工作流外壳与进度组件
// ============================================

import { useCallback, useEffect, useRef, useState } from 'react';
import { ArrowRight, Database, ExternalLink } from 'lucide-react';
import Sheet from '@components/desktop/Sheet.jsx';
import { Button } from '@components/ui';
import useConfirm from '@hooks/useConfirm.js';
import { resolveErrorMessage } from '@utils/errors.js';
import {
  RESULT_META,
  WORKING_LABELS,
  formatDurationMs,
  totalTimingsMs
} from './codexAccessFormat.js';
import { SyncProgress } from './SyncProgress.jsx';
import {
  BackupDisclosure,
  Callout,
  ExclusionsBlock,
  KpiGrid,
  RestorePreviewBody,
  StoresLogsDisclosure,
  WorkflowStepper
} from './HistoryReport.jsx';

const DAEMON_DOC_URL = 'https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/app-server-daemon/README.md#commands';

export default function HistorySyncSheet({
  intent, // { mode: 'preview' | 'inspect' | 'undoRestore', statusToken?, stores?, batchId?, fromProvider?, targetProvider?, isRestore? }
  invoke,
  onStatusSync,
  onDone,
  onClose
}) {
  const { confirm, confirmDialog } = useConfirm();
  const [report, setReport] = useState(null);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [confirmed, setConfirmed] = useState(false);
  const [cancelSent, setCancelSent] = useState(false);
  const active = useRef(false);
  const seq = useRef(0);
  const activePreviewTokenRef = useRef(intent?.statusToken || '');
  const needsRefreshOnCloseRef = useRef(false);
  const onDoneRef = useRef(onDone);
  const onStatusSyncRef = useRef(onStatusSync);
  useEffect(() => {
    onDoneRef.current = onDone;
  }, [onDone]);
  useEffect(() => {
    onStatusSyncRef.current = onStatusSync;
  }, [onStatusSync]);

  const run = useCallback(async (action, payload) => {
    const id = ++seq.current;
    setBusy(action);
    setError('');
    setConfirmed(false);
    setCancelSent(false);
    try {
      const next = await invoke(payload);
      if (!active.current || seq.current !== id) return undefined;
      setReport(next);
      if (['execute', 'rollback', 'resume', 'finish', 'undoRestore'].includes(action)) {
        needsRefreshOnCloseRef.current = false;
        void onDoneRef.current?.();
      }
      return next;
    } catch (err) {
      if (active.current && seq.current === id) {
        // 后端在 execute 入口已消费旧预览标识；失败后立即清掉旧预览并保留原始错误，
        // 暂不在弹窗内并发触发父级 status，待「重新预览」共享同一份 status 或关闭时再刷新，避免作废新标识。
        if (action === 'execute') {
          setReport(null);
          needsRefreshOnCloseRef.current = true;
        }
        setError(resolveErrorMessage(err, '会话同步操作失败'));
      }
      return undefined;
    } finally {
      if (active.current && seq.current === id) setBusy('');
    }
  }, [invoke]);

  const retryPreview = useCallback(async () => {
    const id = ++seq.current;
    activePreviewTokenRef.current = '';
    setBusy('preview');
    setError('');
    setConfirmed(false);
    setCancelSent(false);
    try {
      const latest = await invoke({ action: 'status', profile: intent.profile || '' });
      if (!active.current || seq.current !== id) return;
      // 只发这一次 status，并直接同步给父页面共用，避免父页面重复拉取把 latest.token 作废。
      onStatusSyncRef.current?.(latest);
      needsRefreshOnCloseRef.current = false;
      if (latest?.unfinished?.length > 0) {
        setError('发现未完成的同步批次，请关闭窗口后先核对并恢复。');
        return;
      }
      if (!latest?.token) {
        setError('未能获取最新状态标识，请关闭后刷新状态重试。');
        return;
      }
      activePreviewTokenRef.current = latest.token;
      const next = await invoke({ action: 'preview', id: latest.token, stores: intent.stores });
      if (!active.current || seq.current !== id) return;
      setReport(next);
    } catch (err) {
      if (active.current && seq.current === id) {
        setError(resolveErrorMessage(err, '重新预览失败'));
      }
    } finally {
      if (active.current && seq.current === id) setBusy('');
    }
  }, [intent.profile, intent.stores, invoke]);

  useEffect(() => {
    active.current = true;
    activePreviewTokenRef.current = intent?.statusToken || '';
    queueMicrotask(() => {
      if (!active.current || !intent) return;
      if (intent.mode === 'preview') {
        void run('preview', { action: 'preview', id: intent.statusToken, stores: intent.stores });
      } else if (intent.mode === 'inspect') {
        void run('inspect', { action: 'inspect', id: intent.batchId });
      } else if (intent.mode === 'undoRestore') {
        void run('undoRestore', { action: 'undoRestore', id: intent.batchId });
      }
    });
    return () => { active.current = false; };
  }, [intent, run]);

  const close = async () => {
    if (busy && busy !== 'preview') return;
    const cancelToken = report?.state === 'preview' && report?.token
      ? report.token
      : (busy === 'preview' ? activePreviewTokenRef.current : '');
    if (cancelToken) {
      try {
        setCancelSent(true);
        await invoke({ action: 'cancel', id: cancelToken });
      } catch (err) {
        const msg = resolveErrorMessage(err, '取消预览失败');
        // 预览已失效或操作已变化时后端已无待取消的预览，直接关闭并刷新，避免将用户困在弹窗中。
        if (/预览已失效|操作已变化/.test(msg)) {
          ++seq.current;
          void onDoneRef.current?.();
          onClose();
          return;
        }
        if (active.current) {
          setError(msg);
          setCancelSent(false);
        }
        return;
      }
    }
    ++seq.current;
    if (needsRefreshOnCloseRef.current) {
      needsRefreshOnCloseRef.current = false;
      void onDoneRef.current?.();
    }
    onClose();
  };

  const handleUndoRestore = async () => {
    if (!report?.batchId || busy) return;
    const ok = await confirm({
      title: '确认撤回上次还原？',
      message: '将把 SQLite 与会话日志恢复到上次还原前的状态。继续前请确认已完全退出 Codex CLI、App 及 app-server。',
      confirmText: '确认撤回还原'
    });
    if (!ok) return;
    await run('undoRestore', { action: 'undoRestore', id: report.batchId });
  };

  const state = report?.state;
  const isExecuting = ['execute', 'rollback', 'resume', 'finish', 'undoRestore'].includes(busy);
  const isPreview = state === 'preview';
  const isRecovery = state === 'recovery';
  const isRestoreRecovery = isRecovery && Boolean(report?.restoreCase);
  const isResultState = ['complete', 'partial', 'blocked', 'failed', 'interrupted', 'conflict', 'rolledBack', 'verified', 'backfill'].includes(state);
  const isBlocked = isPreview && Boolean(report?.excludedIds > 0);
  const needsConfirm = (isPreview && !isBlocked) || isRecovery;
  const showDaemonLink = (error || report?.message || '').includes('codex app-server daemon stop');

  const title = isExecuting
    ? (busy === 'rollback'
        ? (isRestoreRecovery ? '正在还原同步快照' : '正在撤回本批写入')
        : busy === 'undoRestore'
          ? '正在撤回上次还原'
          : '正在同步本地会话')
    : isRestoreRecovery
      ? '预览还原同步快照'
      : isRecovery
        ? '核对并恢复中断批次'
        : isResultState
          ? '同步结果'
          : '预览手动同步会话';

  const routeFrom = isRestoreRecovery
    ? (intent.targetProvider || '')
    : (intent.fromProvider || '');
  const routeTo = isRestoreRecovery
    ? (report?.discovery?.target || intent.fromProvider || '')
    : (report?.discovery?.target || intent.targetProvider || '');

  const statusBadge = (() => {
    if (isExecuting) return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">执行中</span>;
    if (isRestoreRecovery) {
      const c = report.restoreCase;
      return <span className={`${c === 'A' ? 'tone-emerald' : 'tone-amber'} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>情况 {c}</span>;
    }
    if (isPreview) {
      return isBlocked
        ? <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">已阻止</span>
        : <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">待确认</span>;
    }
    if (isRecovery) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">待恢复</span>;
    if (RESULT_META[state]) {
      const rm = RESULT_META[state];
      return <span role="status" className={`tone-${rm.tone} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>{rm.label}</span>;
    }
    return null;
  })();

  const showStepper = !isRecovery && (isPreview || isExecuting || isResultState);
  const currentStep = isExecuting ? 2 : isResultState ? 3 : 1;

  const previewKpis = (() => {
    if (!isPreview || !report) return [];
    const stores = report.stores || [];
    const expectedRows = stores.reduce((sum, s) => sum + Number(s.expected || 0), 0);
    const activeRows = stores.reduce((sum, s) => sum + Number(s.active || 0), 0);
    const archivedRows = stores.reduce((sum, s) => sum + Number(s.archived || 0), 0);
    return [
      {
        label: '目标 Provider',
        value: <span className="font-mono">{report.discovery?.target || '未知'}</span>,
        sub: report.discovery?.profile ? `Profile ${report.discovery.profile}` : '主配置'
      },
      {
        label: 'SQLite 索引',
        value: `${Number(report.unique || 0).toLocaleString()} 个线程`,
        sub: `预计更新 ${isBlocked ? 0 : expectedRows} 行（活动 ${activeRows} · 归档 ${archivedRows}）`
      },
      {
        label: '会话日志文件',
        value: `${Number(report.logs?.update || 0).toLocaleString()} 份待改写`,
        sub: `已对齐 ${Number(report.logs?.aligned || 0)} 份 · 排除 ${Number(report.excludedIds || 0)} 个`
      }
    ];
  })();

  const footerStart = isExecuting ? (
    <span className="text-fg-muted">安全事务保护中 · 期间请勿打开 Codex</span>
  ) : needsConfirm ? (
    <label className="flex cursor-pointer items-center gap-2 text-xs text-fg-body">
      <input
        type="checkbox"
        className="app-checkbox"
        checked={confirmed}
        disabled={Boolean(busy)}
        onChange={(e) => setConfirmed(e.target.checked)}
      />
      <span>我已完全退出使用这些库的 Codex CLI、App 及 app-server，并确认本次范围。</span>
    </label>
  ) : isBlocked ? (
    <span className="text-danger">修复缺失或冲突日志后，关闭并重新预览。</span>
  ) : null;

  const footerRight = (
    <>
      {!isExecuting && (
        <Button variant="secondary" size="sm" disabled={Boolean(busy && busy !== 'preview') || cancelSent} onClick={close}>
          {isPreview || isRecovery || busy === 'preview' ? (cancelSent ? '已请求取消' : '取消') : '关闭'}
        </Button>
      )}
      {!report && error && intent.mode === 'preview' && !isExecuting && (
        <Button size="sm" variant="primary" disabled={Boolean(busy)} onClick={retryPreview}>
          重新预览
        </Button>
      )}
      {isPreview && (
        <Button
          size="sm"
          variant="primary"
          disabled={!confirmed || Boolean(busy) || isBlocked}
          onClick={() => run('execute', { action: 'execute', id: report.token })}
        >
          执行同步
        </Button>
      )}
      {isRecovery && report.canResume && (
        <Button
          size="sm"
          variant="primary"
          disabled={!confirmed || Boolean(busy)}
          onClick={() => run('resume', { action: 'resume', id: report.batchId })}
        >
          继续同步余下的库
        </Button>
      )}
      {isRecovery && report.canFinish && (
        <Button
          size="sm"
          variant="primary"
          disabled={!confirmed || Boolean(busy)}
          onClick={() => run('finish', { action: 'finish', id: report.batchId })}
        >
          核验并完成
        </Button>
      )}
      {isRecovery && (
        <Button
          size="sm"
          variant={report.canResume || report.canFinish ? 'secondary' : 'primary'}
          disabled={!confirmed || Boolean(busy)}
          onClick={() => run('rollback', { action: 'rollback', id: report.batchId })}
        >
          {isRestoreRecovery ? '确认还原' : '撤回本批写入'}
        </Button>
      )}
      {['complete', 'verified'].includes(state) && report?.batchId && !isExecuting && (
        <Button
          size="sm"
          variant="secondary"
          disabled={Boolean(busy)}
          onClick={() => run('inspect', { action: 'inspect', id: report.batchId })}
        >
          预览还原
        </Button>
      )}
      {state === 'rolledBack' && report?.restoreCase && report?.batchId && !isExecuting && (
        <Button
          size="sm"
          variant="secondary"
          disabled={Boolean(busy)}
          onClick={handleUndoRestore}
        >
          撤回上一次还原
        </Button>
      )}
    </>
  );

  return (
    <>
    <Sheet
      open
      onClose={close}
      title={title}
      icon={Database}
      width={650}
      closeDisabled={Boolean(busy && busy !== 'preview')}
      headerBadge={routeTo ? (
        <span className="inline-flex items-center gap-1 rounded bg-surface-mut px-1.5 py-0.5 font-mono text-[11px] text-fg-body">
          {routeFrom && routeFrom !== routeTo && (
            <>
              <span>{routeFrom}</span>
              <ArrowRight size={11} className="text-fg-subtle" />
            </>
          )}
          <span>{routeTo}</span>
        </span>
      ) : null}
      headerActions={statusBadge}
      topBar={showStepper ? <WorkflowStepper step={currentStep} /> : null}
      footerStart={footerStart}
      footer={footerRight}
    >
      <div className="space-y-3.5 pt-3.5">
        {isExecuting ? (
          <SyncProgress
            key={busy}
            action={busy}
            invoke={invoke}
            linked={false}
            fallback={WORKING_LABELS[busy] || '正在同步本地会话…'}
          />
        ) : (
          <>
            {busy && (
              <SyncProgress
                key={busy}
                action={busy}
                invoke={invoke}
                compact
                fallback={WORKING_LABELS[busy] || '正在扫描会话库与日志…'}
              />
            )}

            {error && (
              <Callout tone="danger" title="操作失败">
                {error}
                {showDaemonLink && (
                  <div className="mt-1.5">
                    <a
                      href={DAEMON_DOC_URL}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 font-medium underline"
                    >
                      Codex 官方守护进程停止说明
                      <ExternalLink size={12} />
                    </a>
                  </div>
                )}
              </Callout>
            )}

            {isPreview && report && (
              <>
                {isBlocked && <ExclusionsBlock report={report} />}
                <KpiGrid items={previewKpis} />
                <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                  <StoresLogsDisclosure report={report} defaultOpen={!isBlocked} />
                  <BackupDisclosure report={report} />
                </div>
              </>
            )}

            {isRestoreRecovery && report && (
              <RestorePreviewBody
                historyReport={report}
                message={report.message}
                isLinked={false}
              />
            )}

            {isRecovery && !isRestoreRecovery && report && (
              <Callout tone="warn" title={`待恢复批次 ${report.batchId || ''}`}>
                {report.message || '请确认已完全退出所有 Codex 客户端后，选择核验完成、继续同步或撤回本批写入。'}
              </Callout>
            )}

            {isResultState && report && (
              <>
                {(() => {
                  const totalMs = totalTimingsMs(report.timings);
                  const durationNote = totalMs > 0 ? `（耗时 ${formatDurationMs(totalMs)}）` : '';
                  const tone = ['complete', 'verified'].includes(state)
                    ? 'success'
                    : ['failed', 'blocked', 'conflict'].includes(state)
                      ? 'danger'
                      : ['partial', 'interrupted', 'backfill'].includes(state)
                        ? 'warn'
                        : 'info';
                  const updatedRows = (report.stores || []).reduce((sum, s) => sum + Number(s.updated || 0), 0);
                  const updatedLogs = Number(report.logs?.update || 0);
                  return (
                    <Callout tone={tone} title={`${RESULT_META[state]?.label || state}${durationNote}`}>
                      {report.message || (updatedRows > 0 || updatedLogs > 0
                        ? `已更新 ${updatedRows.toLocaleString()} 行索引与 ${updatedLogs.toLocaleString()} 份日志。`
                        : '本批状态已更新。')}
                    </Callout>
                  );
                })()}
                {report.excludedIds > 0 && <ExclusionsBlock report={report} />}
                {(report.stores?.length > 0 || report.logs || report.backupDir) && (
                  <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
                    <StoresLogsDisclosure report={report} defaultOpen={state === 'partial' || state === 'blocked'} />
                    <BackupDisclosure report={report} />
                  </div>
                )}
              </>
            )}
          </>
        )}
      </div>
    </Sheet>
    {confirmDialog}
    </>
  );
}
