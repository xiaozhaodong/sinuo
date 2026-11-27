import { useEffect, useRef, useState } from 'react';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import { initWails, getWailsMethod } from '@utils/wailsApi.js';
import { useCodexClientAccess } from '@components/codex-access/CodexClientAccess.jsx';
import { SyncProgress, StoreFacts, defaultStoreIDs } from '@components/codex-access/SyncProgress.jsx';
import HistoryReport from '@components/codex-access/HistoryReport.jsx';

const button = 'rounded-md border border-line bg-surface px-3 py-1.5 text-xs text-fg hover:bg-pane disabled:opacity-50';
const primary = 'rounded-md bg-accent px-3 py-1.5 text-xs text-white disabled:opacity-50';
async function callHistory(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用同步会话');
  return getWailsMethod('CodexHistory')(input);
}

export default function HistorySyncPage({ invoke = callHistory }) {
  const clientAccess = useCodexClientAccess();
  const [profile, setProfile] = useState('');
  const [report, setReport] = useState(null);
  const [pending, setPending] = useState([]);
  const [selected, setSelected] = useState([]);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState('');
  const [discardID, setDiscardID] = useState('');
  const [error, setError] = useState('');
  const [cancelSent, setCancelSent] = useState(false);
  const sequence = useRef(null);
  const load = useRef(null);

  const run = async (action, fn) => {
    const id = Symbol(action);
    sequence.current = id;
    setDiscardID('');
    setBusy(action); setError(''); setConfirmed(false); setCancelSent(false);
    try {
      const next = await fn();
      if (sequence.current !== id || !next) return;
      setReport(next);
      if (['pending', 'status'].includes(next.state)) setPending(next.unfinished || []);
      if (['complete', 'partial', 'blocked', 'verified', 'rolledBack'].includes(next.state)) setPending([]);
      if (next.state === 'status') {
        setSelected(defaultStoreIDs(next.discovery));
      }
    } catch (err) {
      if (sequence.current === id) {
        setError(err.message || String(err));
        setReport(null);
      }
    } finally {
      if (sequence.current === id) setBusy('');
    }
  };
  const refresh = () => run('status', async () => {
    const batches = await invoke({ action: 'pending' });
    if (batches.unfinished?.length) return batches;
    return invoke({ action: 'status', profile: profile.trim() });
  });
  load.current = refresh;
  useEffect(() => {
    let active = true;
    queueMicrotask(() => { if (active) void load.current(); });
    return () => { active = false; sequence.current = null; };
  }, []);
  const preview = () => run('preview', () => invoke({ action: 'preview', id: report.token, stores: selected }));
  const execute = () => run('execute', () => invoke({ action: 'execute', id: report.token }));
  const cancel = async () => {
    try {
      setCancelSent(true);
      await invoke({ action: 'cancel', id: report.token });
      if (!busy) await refresh();
    } catch (err) { setError(err.message || String(err)); setCancelSent(false); }
  };
  const state = report?.state;
  const d = report?.discovery;
  const toggle = (store) => setSelected(old => old.includes(store.identity) ? old.filter(id => id !== store.identity) :
    [...old.filter(id => (d.stores.find(s => s.identity === id)?.target || d.target) === (store.target || d.target)), store.identity]);

  return <div className="mx-auto max-w-[760px] pb-8 text-[13px] text-fg-body" aria-busy={Boolean(busy)}>
    <FormSection title="同步会话" description="按当前配置对齐已有线程的 provider" actions={clientAccess &&
      <button className={button} onClick={() => clientAccess.open({ profile: profile.trim() })}>客户端接入…</button>}>
      <FormRow label={<label htmlFor="history-profile">Codex profile</label>} description="留空时采用主配置选定的 profile">
        <input id="history-profile" className="w-32 rounded border border-line bg-surface px-2 py-1 text-xs"
          value={profile} disabled={Boolean(busy)} onChange={e => { setProfile(e.target.value); setReport(null); setConfirmed(false); }} />
        <button className={button} disabled={Boolean(busy)} onClick={refresh}>刷新状态</button>
      </FormRow>
      {d?.target && <FormBlock>
        <p>目标 provider <strong>{d.target}</strong></p>
        <p className="mt-1 break-all text-xs text-fg-muted">provider 来源 · {d.providerSource}</p>
        <p className="break-all text-xs text-fg-muted">库目录来源 · {d.sqliteSource}</p>
        {d.sqlitePath && <p className="break-all text-xs text-fg-muted">配置推定的库 · {d.sqlitePath}</p>}
        {(d.configPaths || []).map(path => <p key={path} className="break-all text-xs text-fg-muted">{path}</p>)}
      </FormBlock>}
    </FormSection>
    {busy && <SyncProgress key={busy} action={busy} invoke={invoke} fallback="正在核对会话同步状态…" />}
    {clientAccess?.status?.lastSwitch && <FormSection title="上次客户端切换"><FormRow label={clientAccess.status.lastSwitch}>
      <button className={button} onClick={() => clientAccess.open({ result: clientAccess.status })}>查看还原选项</button>
    </FormRow></FormSection>}
    {error && <p role="alert" className="mt-3 whitespace-pre-line break-words text-danger">{error}</p>}
    {pending.length > 0 && !['rolledBack','verified'].includes(state) && <FormSection title="未完成的批次">
      {pending.map(batch => <FormRow key={batch.id} label={batch.id} description={batch.message || batch.created}>
        <button className={button} disabled={Boolean(busy)} onClick={() => run('inspect', () => invoke({ action: 'inspect', id: batch.id }))}>核对批次</button>
      </FormRow>)}
    </FormSection>}
    {state === 'status' && <FormSection title="当前使用的库" description="勾选已确认由 CLI 或 App 使用的库">
      {d.selectionReason && <FormBlock>{d.selectionReason}</FormBlock>}
      {(d.stores || []).map(s => <FormBlock key={s.identity}>
        <label className="flex items-start gap-2">
          <input type="checkbox" aria-label={s.path} checked={selected.includes(s.identity)}
            disabled={Boolean(busy) || s.conflictingAliases}
            onChange={() => toggle(s)} />
          <span className="min-w-0 break-all text-xs">{s.path}<br />{s.source}<StoreFacts store={s} /> · {s.target || '目标待核实'}{s.candidate && ' · 候选库，请核实用途'}</span>
        </label>
        {(s.uses || []).map((u, i) => <p key={i} className="ml-5 text-xs text-fg-muted">{u.client} · {u.uncertain || u.providerSource}</p>)}
      </FormBlock>)}
      {!(d.stores || []).length && <FormBlock>未找到当前使用的 Codex 状态库。</FormBlock>}
    </FormSection>}
    <HistoryReport report={report} showHeading showMessage />
    {(error || report?.message || '').includes('codex app-server daemon stop') &&
      <a className="text-xs text-accent underline" href="https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/app-server-daemon/README.md#commands"
        target="_blank" rel="noreferrer">Codex 官方守护进程停止说明</a>}
    {state === 'status' && report.completed?.length > 0 && <FormSection title="已完成的同步批次">
      {report.completed.map(batch => <FormRow key={batch.id} label={new Date(batch.created).toLocaleString()} description={batch.id}>
        <button className={button} disabled={Boolean(busy)} onClick={() => {
          const action = batch.state === 'rolledBack' ? 'undoRestore' : 'inspect';
          run(action, () => invoke({ action, id: batch.id }));
        }}>{batch.state === 'rolledBack' ? '撤回上一次还原' : '预览还原'}</button>
        <button className={button} disabled={Boolean(busy)} onClick={() => discardID === batch.id
          ? run('discardBackup', () => invoke({ action: 'discardBackup', id: batch.id, profile: profile.trim() }))
          : setDiscardID(batch.id)}>{discardID === batch.id ? '确认永久清理本批备份' : '清理备份…'}</button>
      </FormRow>)}
    </FormSection>}
    {['complete','verified'].includes(state) && report.batchId && <button className={button} disabled={Boolean(busy)}
      onClick={() => run('inspect', () => invoke({ action: 'inspect', id: report.batchId }))}>预览还原</button>}
    {state === 'rolledBack' && report.restoreCase && <button className={button} disabled={Boolean(busy)}
      onClick={() => run('undoRestore', () => invoke({ action: 'undoRestore', id: report.batchId }))}>撤回上一次还原</button>}
    {state === 'status' && <p className="mt-4 text-xs text-fg-muted">同步期间请勿打开 Codex</p>}
    {state === 'status' && <button className={primary + ' mt-2'} onClick={preview} disabled={!selected.length || Boolean(busy) || pending.length > 0}>预览同步</button>}
    {busy === 'preview' && <button className={button + ' ml-2'} onClick={cancel} disabled={cancelSent}>取消预览</button>}
    {(state === 'preview' || state === 'recovery') && <FormSection title={state === 'recovery' ? '确认恢复操作' : '确认同步'} description="同步期间请勿打开 Codex">
      <FormBlock>
        <label className="flex items-center gap-2 text-xs">
          <input type="checkbox" checked={confirmed} disabled={Boolean(busy)} onChange={e => setConfirmed(e.target.checked)} />
          我已完全退出使用这些库的 Codex CLI、App 及 app-server，并确认本次范围。
        </label>
        <div className="mt-3 flex gap-2">
          {state === 'recovery' && report.canResume && <button className={primary} disabled={!confirmed || Boolean(busy)}
            onClick={() => run('resume', () => invoke({ action: 'resume', id: report.batchId }))}>继续同步余下的库</button>}
          {state === 'recovery' && report.canFinish && <button className={primary} disabled={!confirmed || Boolean(busy)}
            onClick={() => run('finish', () => invoke({ action: 'finish', id: report.batchId }))}>核验并完成</button>}
          <button className={primary} disabled={!confirmed || Boolean(busy) || (state === 'preview' && report.excludedIds > 0)} onClick={state === 'recovery'
            ? () => run('rollback', () => invoke({ action: 'rollback', id: report.batchId }))
            : execute}>{state === 'recovery' ? '撤回本批写入' : '执行同步'}</button>
          {state === 'preview' && <button className={button} disabled={cancelSent} onClick={cancel}>{cancelSent ? '已请求取消' : '取消'}</button>}
        </div>
      </FormBlock>
    </FormSection>}
    {state === 'status' && report.notice && <details className="mt-5 text-xs text-fg-muted">
      <summary>第三方许可 · codex-threadripper</summary><pre className="mt-2 whitespace-pre-wrap">{report.notice}</pre>
    </details>}
  </div>;
}
