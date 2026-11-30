import { useCallback, useEffect, useRef, useState } from 'react';
import useConfirm from '@hooks/useConfirm.js';
import { resolveErrorMessage } from '@utils/errors.js';
import { formatBytesMiB } from './codexAccessFormat.js';
import { defaultStoreIDs } from './SyncProgress.jsx';

const pendingOutcomes = {
  continue: 'complete',
  reverse: 'reversed',
  restore: 'restored',
  keep: 'kept',
  undoRestore: 'restored'
};

export function useCodexClientAccessSheet({ intent, liveStatus, invoke, onChange, onResultSeen, onClose }) {
  const { confirm, confirmDialog } = useConfirm();
  const fields = useAccessSheetFields(intent, liveStatus);
  const updateReport = useAccessSheetReport(fields, onResultSeen);
  const run = useAccessSheetRequest(fields, { invoke, onChange, updateReport });
  const prepare = useAccessSheetPreview(fields, intent, run);
  useAccessSheetLifecycle(fields, { intent, liveStatus, prepare, run, updateReport });

  return {
    ...fields,
    ...accessSheetPreviewActions(fields, prepare, run),
    ...accessSheetCancelActions(fields, invoke, onClose),
    ...accessSheetResultActions(fields, { invoke, run, confirm }),
    run,
    confirmDialog
  };
}

function useAccessSheetFields(intent, liveStatus) {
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
  const activeRef = useRef(false);
  const performingRef = useRef(false);
  const previewTokenRef = useRef('');
  const seenLiveStatusRef = useRef(liveStatus);
  return {
    operation, setOperation, report, setReport, accessURL, setAccessURL, copiedURL, setCopiedURL,
    profile, setProfile, previewedProfile, setPreviewedProfile, selected, setSelected, adopt,
    setAdopt, correctURL, setCorrectURL, accessSecret, setAccessSecret, mainToken, setMainToken,
    recoveryID, setRecoveryID, generationCheckText, setGenerationCheckText, confirmed,
    setConfirmed, confirmGrowth, setConfirmGrowth, error, setError, busy, setBusy, cancelSent,
    setCancelSent, activeRef, performingRef, previewTokenRef, seenLiveStatusRef
  };
}

function useAccessSheetReport(fields, onResultSeen) {
  const {
    setOperation, setReport, setAccessURL, setCopiedURL, setSelected, setAccessSecret,
    setMainToken, activeRef
  } = fields;
  const updateReport = useCallback((next) => {
    if (!activeRef.current) return;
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
  }, [
    activeRef, onResultSeen, setAccessSecret, setAccessURL, setCopiedURL, setMainToken,
    setOperation, setReport, setSelected
  ]);
  return updateReport;
}

function useAccessSheetRequest(fields, { invoke, onChange, updateReport }) {
  const {
    setGenerationCheckText, setConfirmed, setConfirmGrowth, setError, setBusy, setCancelSent,
    activeRef, performingRef, previewTokenRef
  } = fields;
  const run = useCallback(async (input) => {
    if (performingRef.current) return undefined;
    performingRef.current = true;
    setBusy(input.action);
    if (input.action === 'preview') previewTokenRef.current = input.token || '';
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
      if (activeRef.current) setError(resolveErrorMessage(err, 'Codex 客户端接入操作失败'));
      if (!['status', 'preview'].includes(input.action)) void onChange();
      return undefined;
    } finally {
      performingRef.current = false;
      if (activeRef.current) setBusy('');
    }
  }, [
    activeRef, invoke, onChange, performingRef, previewTokenRef, setBusy, setCancelSent,
    setConfirmGrowth, setConfirmed, setError, setGenerationCheckText, updateReport
  ]);
  return run;
}

function useAccessSheetPreview(fields, intent, run) {
  const { setOperation, setPreviewedProfile } = fields;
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
  }, [intent.revision, intent.settings, intent.standard, run, setOperation, setPreviewedProfile]);
  return prepare;
}

function useAccessSheetLifecycle(fields, { intent, liveStatus, prepare, run, updateReport }) {
  const { report, busy, activeRef, seenLiveStatusRef } = fields;
  useEffect(() => {
    activeRef.current = true;
    queueMicrotask(async () => {
      if (!activeRef.current || intent.result) return;
      if (intent.restoreSwitch) {
        await run({ action: 'previewRestore', token: intent.restoreSwitch, profile: intent.profile || '' });
        return;
      }
      if (intent.undoRestoreSwitch) {
        await run({ action: 'undoRestore', token: intent.undoRestoreSwitch, profile: intent.profile || '' });
        return;
      }
      const latest = await run({ action: 'status', profile: intent.profile || '' });
      if (activeRef.current && latest && !latest.pending && intent.operation) {
        await prepare(intent.operation, { profile: intent.profile || '' });
      }
    });
    return () => { activeRef.current = false; };
  }, [
    activeRef, intent.operation, intent.profile, intent.restoreSwitch, intent.result,
    intent.undoRestoreSwitch, prepare, run
  ]);

  useEffect(() => {
    if (busy || !liveStatus || seenLiveStatusRef.current === liveStatus) return;
    seenLiveStatusRef.current = liveStatus;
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
  }, [busy, liveStatus, report, seenLiveStatusRef, updateReport]);
}

function accessSheetPreviewActions(fields, prepare, run) {
  const {
    profile, setProfile, setPreviewedProfile, selected, setSelected, adopt, setAdopt, correctURL,
    setCorrectURL, accessSecret, setAccessSecret, mainToken, setMainToken, setRecoveryID,
    setConfirmed, setConfirmGrowth, error
  } = fields;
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
  const refreshProfile = () => {
    setPreviewedProfile(profile.trim());
    void run({ action: 'status', profile: profile.trim() });
  };
  return { preview, changeProfile, toggleStore, refreshProfile };
}

function accessSheetCancelActions(fields, invoke, onClose) {
  const { report, setError, busy, setCancelSent, activeRef, previewTokenRef } = fields;
  const close = async () => {
    if (busy && busy !== 'preview') return;
    if (busy === 'preview' || (report?.token && ['preview', 'needsSelection'].includes(report.state))) {
      try {
        await invoke({ action: 'cancel', token: busy === 'preview' ? previewTokenRef.current : report.token });
      } catch (err) {
        if (activeRef.current) setError(resolveErrorMessage(err, '取消预览失败'));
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
      if (!activeRef.current) return;
      setError(resolveErrorMessage(err, '取消执行失败'));
      setCancelSent(false);
    }
  };
  return { close, cancelExecution };
}

function accessSheetResultActions(fields, { invoke, run, confirm }) {
  const {
    report, setReport, accessURL, setCopiedURL, setGenerationCheckText, setError, busy, setBusy,
    activeRef, performingRef
  } = fields;
  const copyURL = async () => {
    try {
      await navigator.clipboard.writeText(accessURL);
      setCopiedURL(true);
      window.setTimeout(() => { if (activeRef.current) setCopiedURL(false); }, 2000);
    } catch (err) {
      setError(resolveErrorMessage(err, '复制失败，请手动选中复制'));
    }
  };

  const verifyGeneration = async () => {
    if (performingRef.current) return;
    performingRef.current = true;
    setBusy('verifyGeneration');
    setGenerationCheckText('');
    try {
      const latest = await invoke({ action: 'status', profile: report.profile || '' });
      if (!activeRef.current) return;
      if (latest.currentProvider !== report.target) {
        setGenerationCheckText(`当前 provider 为 ${latest.currentProvider || '未知'}，请先核对配置。`);
      } else if (latest.generationRequestID) {
        setReport((previous) => ({ ...previous, generationRequestID: latest.generationRequestID }));
      } else {
        setGenerationCheckText('未发现切换后的已完成生成请求。');
      }
    } catch (err) {
      if (activeRef.current) setGenerationCheckText(resolveErrorMessage(err, '生成请求核对失败'));
    } finally {
      performingRef.current = false;
      if (activeRef.current) setBusy('');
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
  return { copyURL, verifyGeneration, handleDiscardBackup, handleUndoRestore };
}
