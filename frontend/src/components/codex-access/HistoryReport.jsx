import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';

const titles = {
  complete: '同步完成', partial: '部分完成', blocked: '已迁移 0',
  backfill: '本轮已跳过', failed: '同步失败', interrupted: '批次中断',
  conflict: '存在恢复冲突', rolledBack: '已撤回本批改动', verified: '已核验完成'
};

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
            <span key={provider}>{provider || '未指定 provider'} {count}
              {(store.activeByProvider || store.archivedByProvider) && `（活动 ${store.activeByProvider?.[provider] || 0} · 归档 ${store.archivedByProvider?.[provider] || 0}）`}
              {preview && `（预计迁移 ${store.changesByProvider?.[provider] || 0}）`}</span>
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
  if (!logs) return null;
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

export default function HistoryReport({ report, showHeading = false, showMessage = false }) {
  if (!report) return null;
  const state = report.state;
  const showLogs = ['preview', 'complete', 'partial', 'blocked', 'verified'].includes(state);
  const showAccounting = showLogs || state === 'status' || state === 'backfill';
  return <>
    {showHeading && titles[state] && <h2 role="status" className="mb-1 mt-5 font-semibold text-fg">{titles[state]}</h2>}
    {showMessage && report.message && <p className="mt-2 whitespace-pre-line break-words">{report.message}</p>}
    {showAccounting && report.stores?.length > 0 && <FormSection title="SQLite 库行" description={state === 'backfill' ? '' : `共 ${report.unique} 个唯一线程 ID`}>
      <StoreResults report={report} />
    </FormSection>}
    {showLogs && <><LogResults report={report} /><Exclusions report={report} /></>}
  </>;
}
