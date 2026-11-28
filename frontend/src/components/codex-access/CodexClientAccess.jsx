import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { Cable } from 'lucide-react';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import { Button } from '@components/ui';
import { AlertDialog } from '@components/ui/ConfirmDialog.jsx';
import { resolveErrorMessage } from '@utils/errors.js';
import { getWailsMethod, initWails, isWailsEnvironment, subscribeToEvent } from '@utils/wailsApi.js';
import { SyncProgress, StoreFacts, defaultStoreIDs } from './SyncProgress.jsx';
import HistoryReport from './HistoryReport.jsx';
import { subscriptionProxyStateMeta } from './subscriptionProxyViewModel.js';

// Sinuo 主端口在 Codex 里的 provider 名，与后端 codexhistory.ManagedProvider 保持一致。
const MANAGED_PROVIDER = 'sinuoo';

const AccessContext = createContext(null);
const titles = {
  enable: '启用 Codex 独立入口', disable: '停用 Codex 独立入口',
  'attach-main': '接入主端口', 'attach-subscription': '接入订阅入口',
  maintain: '维护 Codex 客户端接入', detach: '解除 Codex 客户端接入'
};
const results = {
  complete: '操作完成', partial: '部分完成', blocked: '已迁移 0',
  pending: '待完成', failed: '操作失败', interrupted: '待恢复',
  review: '待重新确认', restored: '已撤回', kept: '已保留现状',
  rolledBack: '已撤回', reversed: '已恢复入口'
};
const working = {
  status: '正在读取客户端状态…', preview: '正在核对配置、监听和会话库…',
  execute: '正在应用并核验改动…', defer: '正在核验入口并登记待办…',
  continue: '正在核对并继续待办…', reverse: '正在撤回提前启停…',
  restore: '正在撤回本批改动…', keep: '正在保留现状…',
  verifyGeneration: '正在查找切换后的生成请求…'
};
const pendingOutcomes = { continue: 'complete', reverse: 'reversed', restore: 'restored', keep: 'kept' };
const button = 'rounded-md border border-line bg-surface px-3 py-1.5 text-xs text-fg hover:bg-pane disabled:opacity-50';
const errorClass = 'mt-3 whitespace-pre-line break-words rounded-md border border-danger-line bg-danger-soft px-3 py-2 text-xs text-danger';
const noteClass = 'mt-3 whitespace-pre-line break-words rounded-md border border-warn-line bg-warn-soft px-3 py-2 text-xs text-warn';

async function callAccess(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用 Codex 客户端接入');
  return getWailsMethod('CodexClientAccess')(input);
}

// eslint-disable-next-line react-refresh/only-export-components
export function useCodexClientAccess() {
  return useContext(AccessContext);
}

export function CodexClientAccessProvider({
  children, trayIntent, invoke = callAccess, enabled = isWailsEnvironment()
}) {
  const [status, setStatus] = useState(null);
  const [error, setError] = useState('');
  const [savingPreference, setSavingPreference] = useState(false);
  const [dialog, setDialog] = useState(null);
  const serial = useRef(0);
  const dialogKey = useRef(0);
  const invalidate = useCallback(() => { ++serial.current; }, []);

  const refresh = useCallback(async () => {
    const ticket = ++serial.current;
    try {
      const next = await invoke({ action: 'status' });
      if (serial.current === ticket) {
        setStatus(next);
        setError('');
      }
    } catch (err) {
      if (serial.current === ticket) setError(resolveErrorMessage(err, '客户端接入状态读取失败'));
    }
  }, [invoke]);

  useEffect(() => {
    if (!enabled) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) void refresh(); });
    const unsubscribe = isWailsEnvironment() && subscribeToEvent('codex:client-access-changed', refresh);
    return () => { active = false; invalidate(); unsubscribe && unsubscribe(); };
  }, [enabled, invalidate, refresh]);

  const open = useCallback((request = {}) => {
    setDialog(current => current || request);
  }, []);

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

  const close = () => {
    ++dialogKey.current;
    const focus = dialog?.returnFocusRef?.current;
    setDialog(null);
    if (focus) requestAnimationFrame(() => focus.focus());
  };

  return <AccessContext.Provider value={{ status, error, refresh, open, savingPreference, setLinked }}>
    {children}
    {dialog && <ClientAccessDialog key={dialogKey.current} intent={dialog} liveStatus={status}
      invoke={invoke} onChange={refresh} onClose={close} />}
  </AccessContext.Provider>;
}

export function CodexClientAccessNotice() {
  const client = useCodexClientAccess();
  const [dismissed, setDismissed] = useState('');
  const [dismissedResult, setDismissedResult] = useState('');
  const pending = client?.status?.pending;
  const { notice, requestID, suggestMain, lastResult } = client?.status || {};
  const noticeKey = requestID || notice;
  const showNotice = notice && dismissed !== noticeKey;
  const resultKey = lastResult?.batchId || lastResult?.history?.batchId || lastResult?.message || lastResult?.state;
  const showResult = !pending && lastResult && dismissedResult !== resultKey;
  if (!pending && !showNotice && !showResult) return null;

  const tone = pending || showNotice ? 'border-warn-line bg-warn-soft text-warn' : 'border-line bg-surface-sub text-fg-body';
  return <div className={`border-b px-4 py-2 text-xs ${tone}`}>
    {pending && <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span>{pendingTitle(pending.state)} · {titles[pending.operation] || 'Codex 客户端接入'}
        {pending.target && ` · 目标 ${pending.target}`}</span>
      <button className="font-semibold underline" onClick={() => client.open()}>查看待办</button>
    </div>}
    {showNotice && <div role="status" className={`flex flex-wrap items-center gap-x-3 gap-y-1 ${pending ? 'mt-1' : ''}`}>
      <span>{notice}{requestID && ` · 请求 ${requestID}`}</span>
      {suggestMain && <button className="font-semibold underline" onClick={() => client.open({
        operation: client.status.listener?.enabled ? 'disable' : 'attach-main'
      })}>{client.status.linked === false && client.status.listener?.enabled ? '预览停用独立入口' : '预览切到主端口'}</button>}
      <button className="font-semibold underline" onClick={() => setDismissed(noticeKey)}>关闭提示</button>
    </div>}
    {showResult && <div role="status" className={`flex flex-wrap items-center gap-x-3 gap-y-1 ${showNotice ? 'mt-1' : ''}`}>
      <span>{titles[lastResult.operation] || 'Codex 客户端接入'} · {results[lastResult.state] || '已核对'}</span>
      <button className="font-semibold underline" onClick={() => client.open({ result: lastResult })}>查看联动结果</button>
      <button className="font-semibold underline" onClick={() => setDismissedResult(resultKey)}>关闭结果提示</button>
    </div>}
  </div>;
}

function pendingTitle(state) {
  if (state === 'recovery') return '待恢复';
  return state === 'review' ? '待重新确认' : '待完成';
}

function ListenerFacts({ report, operation }) {
  const listener = report.listener;
  if (!listener) return null;
  const switches = ['preview', 'needsSelection'].includes(report.state) && ['enable', 'disable', 'attach-main', 'attach-subscription'].includes(operation);
  const listenerState = listener.state === 'inconsistent' ? '设置与实际监听不一致' : subscriptionProxyStateMeta(listener.state).label;
  const clientUses = (report.history?.discovery?.stores || []).flatMap(store => (store.uses || []).map(use => use.client));
  const clients = [...new Set(clientUses.filter(Boolean))];
  return <FormSection title="共享入口">
    <FormBlock>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
        <span>启用设置 <b>{listener.enabled ? '开' : '关'}</b></span>
        {switches && <span>本次目标 <b>{['disable', 'attach-main'].includes(operation) ? '关' : '开'}</b></span>}
        <span>监听 <b>{listenerState}</b>{listener.listenAddr && ` · ${listener.listenAddr}`}</span>
        <span>模式 <b>{listener.mode === 'pool' ? '账号池' : '订阅直通'}</b></span>
        <span>在途请求 <b>{listener.activeRequests ?? '未知'}</b></span>
        <span>底层 WS 连接 <b>{listener.activeWebSockets ?? '未知'}</b></span>
      </div>
      {listener.clients?.length > 0 && <p className="mt-2 break-words text-xs text-fg-muted">共享入口客户端 · {listener.clients.join('、')}</p>}
      {clients.length > 0 && <p className="mt-2 break-words text-xs text-fg-muted">已识别的会话库使用方 · {clients.join('、')}</p>}
    </FormBlock>
  </FormSection>;
}

function ConfigPreview({ report, operation }) {
  const diff = report.diff || [];
  const discovery = report.history?.discovery;
  const configPaths = [...new Set([...(discovery?.configPaths || []), ...diff.map(row => row.file)].filter(Boolean))];
  const absent = value => !value || value === '（缺省）';
  return <FormSection title="客户端配置" description={report.profile && `Profile ${report.profile}`}>
    {configPaths.map(file => {
      const rows = diff.filter(row => row.file === file);
      const replaced = rows.filter(row => !absent(row.before) && !absent(row.after));
      const removed = rows.filter(row => absent(row.after));
      const groups = new Map();
      for (const row of rows.filter(row => !absent(row.after))) {
        const pieces = row.key.split('.');
        const key = pieces.pop();
        const group = pieces.join('.');
        if (!groups.has(group)) groups.set(group, []);
        groups.get(group).push(`${key} = ${row.after.startsWith('（') ? JSON.stringify(row.after) : row.after}`);
      }
      const toml = report.configTOML?.[file] || [...groups].sort(([a], [b]) => a.localeCompare(b)).map(([group, lines]) =>
        [...(group ? [`[${group}]`] : []), ...lines].join('\n')).join('\n\n');
      return <FormBlock key={file}>
        <p className="break-all text-xs"><strong>{report.currentProvider || '缺省'}{report.target && ` → ${report.target}`}</strong> · {file}</p>
        {toml && <pre className="mt-2 overflow-auto rounded bg-pane p-2 text-xs">{toml}</pre>}
        {replaced.map(row => <p key={row.key} className="mt-1 break-all text-xs">替换 {row.key} · {row.before} → {row.after}</p>)}
        {removed.map(row => <p key={row.key} className="mt-1 text-xs">{row.key} · {row.key === 'openai_base_url' ? '删除（原文已保存）' : '删除'}</p>)}
      </FormBlock>;
    })}
    {!configPaths.length && <FormBlock>{report.currentProvider}{report.target && ` → ${report.target}`}</FormBlock>}
    {operation === 'detach' && <FormBlock>保留主端口 provider 表及其入口令牌。</FormBlock>}
  </FormSection>;
}

function StoreSelection({ discovery, selected, onToggle, disabled }) {
  return <FormSection title="选择实际使用的库" description="只勾选已确认由 Codex CLI 或 App 使用的库">
    {discovery.selectionReason && <FormBlock>{discovery.selectionReason}</FormBlock>}
    {(discovery.stores || []).map(store => <FormBlock key={store.identity}>
      <label className="flex items-start gap-2 text-xs">
        <input type="checkbox" checked={selected.includes(store.identity)} disabled={disabled || store.conflictingAliases}
          onChange={() => onToggle(store.identity)} />
        <span className="min-w-0 break-all">
          {store.path}<br />{store.source}<StoreFacts store={store} />{store.candidate && ' · 候选库'}{store.conflictingAliases && ' · 库用途冲突'}
        </span>
      </label>
      {(store.uses || []).map((use, i) => <p key={i} className="ml-5 text-xs text-fg-muted">
        {use.client} · {use.uncertain || use.providerSource}
      </p>)}
    </FormBlock>)}
  </FormSection>;
}

function ClientAccessDialog({ intent, liveStatus, invoke, onChange, onClose }) {
  const [operation, setOperation] = useState(intent.operation || intent.result?.operation);
  const [report, setReport] = useState(intent.result || null);
  const [accessURL, setAccessURL] = useState('');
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
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(intent.result ? '' : 'status');
  const [cancelSent, setCancelSent] = useState(false);
  const [cleaning, setCleaning] = useState(false);
  const active = useRef(false);
  const performing = useRef(false);
  const previewToken = useRef('');
  const seenLiveStatus = useRef(liveStatus);

  const updateReport = useCallback((next) => {
    if (!active.current) return;
    const { accessURL: once, ...report } = next;
    const last = report.lastResult;
    const matchingPending = report.state === 'status' && report.pending?.state === 'recovery' && last?.batchId === report.pending.id;
    setReport(matchingPending ? { ...last, listener: report.listener, pending: report.pending } : report);
    if (report.operation || report.pending?.operation) setOperation(report.operation || report.pending.operation);
    if (once) setAccessURL(once);
    if (!['status', 'preview', 'needsSelection'].includes(next.state)) {
      setAccessSecret('');
      setMainToken('');
    }
    if (next.state === 'needsSelection') {
      const discovery = next.history?.discovery;
      setSelected(defaultStoreIDs(discovery));
    }
  }, []);

  const run = useCallback(async (input) => {
    if (performing.current) return;
    performing.current = true;
    setBusy(input.action);
    if (input.action === 'preview') previewToken.current = input.token || '';
    setError('');
    setConfirmed(false);
    setCancelSent(false);
    setGenerationCheckText('');
    try {
      const next = await invoke(input);
      const outcome = pendingOutcomes[input.action];
      updateReport(outcome && next.state === 'status' && !next.pending ? { ...next, state: outcome } : next);
      if (!['status', 'preview'].includes(input.action)) void onChange();
      return next;
    } catch (err) {
      if (active.current) setError(resolveErrorMessage(err, 'Codex 客户端接入操作失败'));
      if (!['status', 'preview'].includes(input.action)) void onChange();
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
        action: 'preview', operation: nextOperation, profile: options.profile,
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
  }, [intent.revision, intent.settings, run]);

  useEffect(() => {
    active.current = true;
    queueMicrotask(async () => {
      if (!active.current || intent.result) return;
      const latest = await run({ action: 'status', profile: intent.profile || '' });
      if (active.current && latest && !latest.pending && intent.operation) {
        await prepare(intent.operation, { profile: intent.profile || '' });
      }
    });
    return () => { active.current = false; };
  }, [intent.operation, intent.profile, intent.result, prepare, run]);

  useEffect(() => {
    if (busy || !liveStatus || seenLiveStatus.current === liveStatus) return;
    seenLiveStatus.current = liveStatus;
    if (!report?.pending || ['preview', 'needsSelection'].includes(report.state)) return;
    const latest = liveStatus.lastResult;
    if (latest?.batchId === report.pending.id && !['preview', 'needsSelection'].includes(latest.state)) {
      queueMicrotask(() => updateReport({ ...latest, pending: liveStatus.pending }));
    } else if (liveStatus.pending?.id === report.pending.id &&
      (liveStatus.pending.state !== report.pending.state || liveStatus.pending.message !== report.pending.message)) {
      queueMicrotask(() => updateReport(liveStatus));
    }
  }, [busy, liveStatus, report, updateReport]);

  const preview = (nextOperation, token) => {
    if (token) setRecoveryID(token);
    void prepare(nextOperation, {
      profile: profile.trim(), stores: selected, adopt, correctURL, accessSecret, mainToken, token,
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
        setReport(previous => ({ ...previous, generationRequestID: latest.generationRequestID }));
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

  const state = report?.state;
  const pending = report?.pending;
  const isPreview = state === 'preview';
  const picker = state === 'needsSelection' && report.history?.discovery;
  const showOptions = state === 'status' && !pending && !operation;
  const listenerOnly = report?.linked === false && (operation === 'enable' || operation === 'disable');
  const hasIssues = Boolean(report?.issues?.length || report?.needsSecret || report?.needsMainToken);
  const askAdopt = Boolean(report?.canAdopt && hasIssues);
  const askURL = Boolean(report?.canCorrectURL && hasIssues);
  const canExecute = isPreview && Boolean(report.token) && !hasIssues && !report.history?.excludedIds && !error;
  const writesClient = !listenerOnly && Boolean(report?.target || report?.diff?.length);
  const asksExit = (canExecute && writesClient && !report.running) ||
    (pending && !isPreview && pending.state !== 'review');
  const canKeep = pending && ['waiting', 'review'].includes(pending.state);
  const reverse = canKeep &&
    ((intent.operation === 'enable' && pending.operation === 'disable') ||
     (intent.operation === 'disable' && pending.operation === 'enable'));
  const canRetryPreview = (isPreview && (hasIssues || report.running)) || picker || (error && operation);
  const needsInput = (report?.needsSecret && !accessSecret.trim()) || (report?.needsMainToken && !mainToken.trim()) ||
    (picker && !selected?.length) || (askAdopt && !adopt) || (askURL && !correctURL);
  const selectionReady = isPreview || picker;
  const canVerifyGeneration = ['complete', 'partial', 'blocked'].includes(state) && writesClient &&
    ['openai', MANAGED_PROVIDER].includes(report.target) && !['detach', 'maintain'].includes(operation);

  const changeProfile = (value) => {
    setProfile(value);
    setSelected(null);
    setConfirmed(false);
    setAdopt(false);
    setCorrectURL(false);
    setAccessSecret('');
    setMainToken('');
  };
  const changeSelection = (id) => setSelected(old => old.includes(id) ? old.filter(value => value !== id) : [...old, id]);
  const profileChanged = profile.trim() !== previewedProfile;
  const refreshProfile = () => {
    setPreviewedProfile(profile.trim());
    void run({ action: 'status', profile: profile.trim() });
  };

  const title = titles[operation] || 'Codex 客户端接入';
  return <AlertDialog title={title} width={720} role="dialog" busy={Boolean(busy && busy !== 'preview')} onClose={close}>
    <div className="flex items-center gap-2">
      <Cable size={19} className="text-accent-fg" />
      <h2 className="text-sm font-semibold text-fg">{title}</h2>
      {results[state] && <span role="status" className="ml-auto rounded border border-line px-2 py-0.5 text-xs text-fg-body">{results[state]}</span>}
    </div>
    {busy && <SyncProgress key={busy} action={busy} invoke={invoke} fallback={working[busy] || '正在核对还原状态…'} />}
    {error && <p role="alert" className={errorClass}>{error}
      {intent.settings && error.includes('入口版本已变化') && ' 请关闭本窗口，回到接入卡刷新设置后重新预览。'}
    </p>}
    {report?.message && <p className="mt-3 whitespace-pre-line break-words text-xs text-fg-body">{report.message}</p>}

    {(showOptions || selectionReady) && <FormSection title="范围">
      <FormRow label={<label htmlFor="client-access-profile">Codex profile</label>} description="留空时采用主配置选定的 profile">
        <input id="client-access-profile" className="desk-field w-32 font-mono" value={profile} disabled={Boolean(busy) || Boolean(recoveryID)}
          onChange={e => changeProfile(e.target.value)} />
        {showOptions && <button className={button} disabled={Boolean(busy)} onClick={refreshProfile}>核对 profile</button>}
      </FormRow>
      {showOptions && <FormBlock>
        <div className="flex flex-wrap gap-2">
          {['attach-main', 'attach-subscription', ...(report.managed ? ['maintain', 'detach'] : [])].map(action =>
            <Button key={action} size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => preview(action)}>
              {titles[action]}…
            </Button>
          )}
        </div>
      </FormBlock>}
    </FormSection>}

    {report && <ListenerFacts report={report} operation={operation} />}
    {report && (report.currentProvider || writesClient) && <ConfigPreview
      report={listenerOnly ? { ...report, target: undefined } : report} operation={operation} />}
    {isPreview && ['enable', 'disable', 'attach-subscription', 'attach-main'].includes(operation) &&
      <p className="mt-3 text-xs text-fg-muted">启停会影响使用同一独立入口的客户端。</p>}
    {picker && <StoreSelection discovery={picker} selected={selected || []} disabled={Boolean(busy)} onToggle={changeSelection} />}

    {isPreview && report.target === MANAGED_PROVIDER && report.history?.state === 'preview' &&
      <p className={noteClass}>同步范围包含官方 Codex 原有历史及其他 provider 的本地会话。遇到无法同步的索引日志时，整批停止。</p>}
    <HistoryReport report={report?.history} showMessage={report?.message !== report?.history?.message} />
    {report?.issues?.length > 0 && <ul role="alert" className={errorClass}>
      {report.issues.map((issue, index) => <li key={index}>{issue}</li>)}
    </ul>}

    {selectionReady && (askAdopt || askURL || report.needsSecret || report.needsMainToken) &&
      <FormSection title="核对配置冲突与凭据">
        {askAdopt && <FormBlock>
          <label className="flex items-start gap-2 text-xs">
            <input type="checkbox" checked={adopt} disabled={Boolean(busy)} onChange={e => setAdopt(e.target.checked)} />
            采用现有同名 {MANAGED_PROVIDER} 配置并重新核对
          </label>
        </FormBlock>}
        {askURL && <FormBlock>
          <label className="flex items-start gap-2 text-xs">
            <input type="checkbox" checked={correctURL} disabled={Boolean(busy)} onChange={e => setCorrectURL(e.target.checked)} />
            将现有地址替换为本机订阅地址，原值保存在私有恢复记录中
          </label>
        </FormBlock>}
        {report.needsSecret && <FormRow label={<label htmlFor="client-access-secret">订阅入口接入密钥</label>}>
          <input type="password" id="client-access-secret" className="desk-field w-48" autoComplete="off"
            value={accessSecret} disabled={Boolean(busy)} onChange={e => setAccessSecret(e.target.value)} />
        </FormRow>}
        {report.needsMainToken && <FormRow label={<label htmlFor="client-access-main-token">主端口入口令牌</label>}>
          <input type="password" id="client-access-main-token" className="desk-field w-48" autoComplete="off"
            value={mainToken} disabled={Boolean(busy)} onChange={e => setMainToken(e.target.value)} />
        </FormRow>}
      </FormSection>}

    {pending && !isPreview && <FormSection title={pendingTitle(pending.state)} description={pending.id}>
      <FormBlock>
        <p className="text-xs">{titles[pending.operation]}{pending.target && ` · 目标 ${pending.target}`}</p>
        {pending.message && pending.message !== report.message && <p className="mt-2 text-xs text-fg-muted">{pending.message}</p>}
        <p className="mt-2 text-xs text-fg-muted">原入口状态 · {pending.originalEnabled ? '已启用' : '已停用'}</p>
      </FormBlock>
    </FormSection>}

    {isPreview && report.running && <p className={noteClass}>{report.running}<br />
      请退出使用这些库的 Codex CLI、App 和 app-server，再重新预览。
      {report.canDefer && report.target === MANAGED_PROVIDER && ' 如先停用，仍指向独立入口的 Codex 可能暂时无法请求。'}
    </p>}
    {asksExit && <label className="mt-4 flex items-start gap-2 text-xs text-fg-body">
      <input type="checkbox" checked={confirmed} disabled={Boolean(busy)} onChange={e => setConfirmed(e.target.checked)} />
      我已退出使用这些库的 Codex CLI、App 和 app-server，并确认本次范围。
    </label>}

    {accessURL && <FormSection title="一次性接入地址" description="请在关闭前复制">
      <FormBlock>
        <code className="selectable break-all text-xs text-fg">{accessURL}</code>
        <button className={`${button} ml-2`} onClick={copyURL}>复制地址</button>
      </FormBlock>
    </FormSection>}
    {report?.requestID && <p className="mt-3 break-all text-xs text-fg-muted">诊断请求 ID · {report.requestID}</p>}
    {canVerifyGeneration && <FormSection title="实际生成">
      <FormRow label={report.generationRequestID ? '已找到生成请求' : '请重新打开 Codex 发起生成'}
        description={report.generationRequestID ? `请求 ID · ${report.generationRequestID}` : generationCheckText}>
        {!report.generationRequestID && <button className={button} disabled={Boolean(busy)} onClick={verifyGeneration}>核对生成请求</button>}
      </FormRow>
    </FormSection>}

    <div className="sticky bottom-0 -mx-5 -mb-5 mt-5 flex flex-wrap justify-end gap-2 border-t border-line bg-surface px-5 py-3">
      <Button variant="secondary" size="sm" disabled={Boolean(busy && busy !== 'preview')} onClick={close}>{selectionReady || busy === 'preview' ? '取消' : '关闭'}</Button>
      {state === 'status' && !pending && report?.lastSwitch && <Button size="sm" variant="secondary" disabled={Boolean(busy)}
        onClick={() => cleaning ? run({ action: 'discardBackup', token: report.lastSwitch }) : setCleaning(true)}>
        {cleaning ? '确认永久清理本批备份' : '清理本批备份…'}</Button>}
      {!busy && !pending && report?.lastSwitch && state !== 'restorePreview' && <Button size="sm" variant="secondary"
        onClick={() => run({ action: report.canUndoRestore ? 'undoRestore' : 'previewRestore', token: report.lastSwitch })}>
        {report.canUndoRestore ? '撤回上一次还原' : '预览还原'}</Button>}
      {state === 'restorePreview' && <Button size="sm" disabled={Boolean(busy)}
        onClick={() => run({ action: 'restoreCompleted', token: report.batchId })}>确认还原</Button>}
      {busy === 'execute' && report?.token && <Button size="sm" variant="secondary" disabled={cancelSent}
        onClick={cancelExecution}>{cancelSent ? '已请求取消' : '取消执行'}</Button>}
      {!report && error && <Button size="sm" disabled={Boolean(busy)} onClick={refreshProfile}>刷新状态</Button>}
      {(canRetryPreview || (selectionReady && profileChanged)) &&
        <Button size="sm" variant="secondary" disabled={Boolean(busy) || (needsInput && !profileChanged)}
          onClick={() => preview(operation, pending?.id || recoveryID)}>{picker ? '确认所选库并预览' : '重新预览'}</Button>}
      {pending && !isPreview && <>
        {canKeep && <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => run({ action: 'keep', token: pending.id })}>保留现状</Button>}
        <Button size="sm" variant={reverse ? 'primary' : 'secondary'} disabled={Boolean(busy) || (pending.state === 'recovery' && !confirmed)}
          onClick={() => run({ action: canKeep ? 'reverse' : 'restore', token: pending.id })}>
          {canKeep ? '撤回提前启停' : '撤回本批改动'}
        </Button>
        <Button size="sm" disabled={Boolean(busy) || (asksExit && !confirmed)} onClick={() => pending.state === 'review'
          ? preview(pending.operation, pending.id)
          : run({ action: 'continue', token: pending.id })}>{pending.state === 'review' ? '查看新预览' : '重新检查并继续'}</Button>
      </>}
      {canExecute && report.canDefer && report.running && <Button variant="secondary" size="sm" disabled={Boolean(busy) || profileChanged}
        onClick={() => run({ action: 'defer', token: report.token })}>先启停入口，退出后切换</Button>}
      {isPreview && report.history?.excludedIds > 0 && <Button size="sm" disabled>确认执行</Button>}
      {canExecute && !report.running && <Button size="sm" disabled={Boolean(busy) || profileChanged || (asksExit && !confirmed)}
        onClick={() => run({ action: 'execute', token: report.token })}>确认执行</Button>}
    </div>
  </AlertDialog>;
}
