import { useEffect, useRef, useState } from 'react';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import { initWails, getWailsMethod } from '@utils/wailsApi.js';

const button = 'rounded-md border border-line bg-surface px-3 py-1.5 text-xs text-fg hover:bg-pane disabled:opacity-50';
const primary = 'rounded-md bg-accent px-3 py-1.5 text-xs text-white disabled:opacity-50';
const titles = {
  complete: '同步完成', partial: '部分完成', blocked: '已迁移 0',
  backfill: '本轮已跳过', failed: '同步失败', interrupted: '批次中断',
  conflict: '存在恢复冲突', rolledBack: '已撤回本批改动', verified: '已核验完成'
};

async function callHistory(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用同步会话');
  return getWailsMethod('CodexHistory')(input);
}

function StoreResults({ report }) {
  const preview = report.state === 'preview';
  const settled = ['complete', 'partial', 'blocked', 'verified'].includes(report.state);
  return (report.stores || []).map(store => (
    <FormBlock key={store.identity}>
      <p className="break-all text-xs font-medium text-fg">{store.path}</p>
      {store.message && <p className="mt-1 text-xs">{store.message}</p>}
      {report.state !== 'backfill' && <>
        <p className="mt-1 text-xs text-fg-muted">
          {store.total} 行 · 活动 {store.active} · 归档 {store.archived}
          {store.backfilling && ' · 正在回填，统计为暂值'}
        </p>
        <p className="mt-2 text-xs text-fg-body">
          {settled ? '剩余待同步' : '待同步'} {store.pending} 行
          {preview && ` · 预计更新 ${store.expected} 行 · 分页排除 ${store.excluded} 行`}
          {settled && ` · 实际更新 ${store.updated} 行 · 分页排除 ${store.excluded} 行`}
        </p>
        <div className="mt-1 flex flex-wrap gap-x-3 text-xs text-fg-muted">
          {Object.entries(store.providers || {}).sort(([a], [b]) => a.localeCompare(b)).map(([provider, count]) => (
            <span key={provider}>{provider} {count}{preview && `（预计迁移 ${store.changesByProvider?.[provider] || 0}）`}</span>
          ))}
        </div>
      </>}
    </FormBlock>
  ));
}

function Exclusions({ report }) {
  if (!report.excludedIds) return null;
  return <FormSection title="分页首行无空间，未迁移" description={`${report.excludedIds} 个唯一 ID`}>
    <FormBlock>
      {[[report.activeExclusions, '活动'], [report.archivedExclusions, '归档']].map(([counts, label]) =>
        <p key={label} className="text-xs text-fg-muted">{label} · {counts.ids} 个 ID · {counts.rows} 行 · {counts.files} 个文件</p>
      )}
      <ul className="mt-3 max-h-72 space-y-2 overflow-auto">
        {(report.excluded || []).map(row => <li key={row.path + row.id} className="break-all text-xs">
          <code>{row.id}</code> · {row.archived ? '归档' : '活动'} · {row.provider} · 分页首行无空间，未迁移
          <p className="text-fg-muted">{row.path}</p>
        </li>)}
      </ul>
    </FormBlock>
  </FormSection>;
}

function LogResults({ report }) {
  const logs = report.logs;
  return <FormSection title="会话日志">
    <FormRow label={report.state === 'preview' ? '预计更新' : '实际更新'}
      description={Object.entries(logs.byProvider || {}).map(([provider, count]) => `${provider || '未指定 provider'} · ${count}`).join(' / ')}>
      {logs.update} 个文件
    </FormRow>
    <FormRow label="首行已对齐">{logs.aligned} 个文件</FormRow>
    {!!logs.blocked && <FormRow label="分页首行无空间">{logs.blocked} 个文件</FormRow>}
    {Object.entries(logs.skipped || {}).map(([reason, count]) => <FormRow key={reason} label={reason}>{count} 项</FormRow>)}
  </FormSection>;
}

export default function HistorySyncPage({ invoke = callHistory }) {
  const [profile, setProfile] = useState('');
  const [report, setReport] = useState(null);
  const [pending, setPending] = useState([]);
  const [selected, setSelected] = useState([]);
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [cancelSent, setCancelSent] = useState(false);
  const sequence = useRef(null);
  const load = useRef(null);

  const run = async (action, fn) => {
    const id = Symbol(action);
    sequence.current = id;
    setBusy(action); setError(''); setConfirmed(false); setCancelSent(false);
    try {
      const next = await fn();
      if (sequence.current !== id || !next) return;
      setReport(next);
      if (['pending', 'status'].includes(next.state)) setPending(next.unfinished || []);
      if (['complete', 'partial', 'blocked', 'verified', 'rolledBack'].includes(next.state)) setPending([]);
      if (next.state === 'status') {
        setSelected((next.discovery.stores || []).filter(s => !s.candidate && s.target === next.discovery.target && !s.conflictingAliases).map(s => s.identity));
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
  const hasAccounting = ['status', 'preview', 'complete', 'partial', 'blocked', 'verified', 'backfill'].includes(state);
  const showLogs = ['preview', 'complete', 'partial', 'blocked', 'verified'].includes(state);
  const toggle = (store) => setSelected(old => old.includes(store.identity) ? old.filter(id => id !== store.identity) :
    [...old.filter(id => (d.stores.find(s => s.identity === id)?.target || d.target) === (store.target || d.target)), store.identity]);

  return <div className="mx-auto max-w-[760px] pb-8 text-[13px] text-fg-body" aria-busy={Boolean(busy)}>
    <FormSection title="同步会话" description="按当前配置对齐已有线程的 provider">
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
    {busy && <p role="status" className="mt-3 text-xs">{({ status: '正在读取状态…', preview: '正在检查库与日志…', execute: '正在备份、同步并核验…', inspect: '正在核对批次…', rollback: '正在撤回本批改动…', finish: '正在核验最终状态…', resume: '正在同步余下的库…' })[busy]}</p>}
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
          <span className="min-w-0 break-all text-xs">{s.path}<br />{s.source} · {s.target || '目标待核实'}{s.candidate && ' · 候选库，请核实用途'}</span>
        </label>
        {(s.uses || []).map((u, i) => <p key={i} className="ml-5 text-xs text-fg-muted">{u.client} · {u.uncertain || u.providerSource}</p>)}
      </FormBlock>)}
      {!(d.stores || []).length && <FormBlock>未找到当前使用的 Codex 状态库。</FormBlock>}
    </FormSection>}
    {titles[state] && <h2 role="status" className="mb-1 mt-5 font-semibold text-fg">{titles[state]}</h2>}
    {report?.message && <p className="mt-2 whitespace-pre-line break-words">{report.message}</p>}
    {(error || report?.message || '').includes('codex app-server daemon stop') &&
      <a className="text-xs text-accent underline" href="https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/app-server-daemon/README.md#commands"
        target="_blank" rel="noreferrer">Codex 官方守护进程停止说明</a>}
    {hasAccounting && report.stores?.length > 0 && <FormSection title="SQLite 库行" description={state === 'backfill' ? '' : `共 ${report.unique} 个唯一线程 ID`}>
      <StoreResults report={report} />
    </FormSection>}
    {showLogs && <><LogResults report={report} /><Exclusions report={report} /></>}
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
          <button className={primary} disabled={!confirmed || Boolean(busy)} onClick={state === 'recovery'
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
