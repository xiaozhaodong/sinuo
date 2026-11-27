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
          {preview && ` · 预计更新 ${report.excludedIds ? 0 : store.expected} 行 · 排除 ${store.excluded} 行`}
          {settled && ` · 实际更新 ${store.updated} 行 · 排除 ${store.excluded} 行`}
        </p>
        <div className="mt-1 flex flex-wrap gap-x-3 text-xs text-fg-muted">
          {Object.entries(store.providers || {}).sort(([a], [b]) => a.localeCompare(b)).map(([provider, count]) => (
            <span key={provider}>{provider || '未指定 provider'} {count}
              {(store.activeByProvider || store.archivedByProvider) && `（活动 ${store.activeByProvider?.[provider] || 0} · 归档 ${store.archivedByProvider?.[provider] || 0}）`}
              {preview && `（预计迁移 ${report.excludedIds ? 0 : store.changesByProvider?.[provider] || 0}）`}</span>
          ))}
        </div>
      </>}
    </FormBlock>
  ));
}

function Exclusions({ report }) {
  if (!report.excludedIds) return null;
  return <FormSection title="无法执行同步" description={`${report.excludedIds} 个唯一 ID`}>
    <FormBlock>
      <p role="alert" className="text-danger">整批迁移 0 个。请核对下方线程及其索引日志。</p>
      {[[report.activeExclusions, '活动'], [report.archivedExclusions, '归档']].map(([counts, label]) =>
        <p key={label} className="text-xs text-fg-muted">{label} · {counts?.ids || 0} 个 ID · {counts?.rows || 0} 行 · {counts?.files || 0} 个文件</p>
      )}
      <ul className="mt-3 max-h-72 space-y-2 overflow-auto">
        {(report.excluded || []).map(row => <li key={row.path + row.id} className="break-all text-xs">
          <code>{row.id}</code> · {row.archived ? '归档' : '活动'} · {row.provider} · {row.reason}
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
    {!!logs.extra && <FormRow label="同一会话的额外日志">{logs.extra} 个 · 无法改写 {logs.extraSkipped || 0} 个</FormRow>}
    {!!logs.tailUpdates && <FormRow label="后续 provider 记录">{logs.tailUpdates} 条等长改写</FormRow>}
    {!!logs.riskyRecords && <FormRow label="行尾空间不足的后续记录">{logs.riskyRecords} 条保留，重新回填可能影响归属</FormRow>}
    {logs.grownFiles != null && <FormRow label={`首行变长 ${logs.grownFiles} 个文件`}
      description={logs.grownFiles > 0 ? '变长的会话，以后在 Codex 里分页 fork 或回退时，截断位置可能偏 1 个字节；每个文件实际偏移量等于其首行增加的字节数。' : ''}>
      共增加 {logs.growthBytes || 0} 字节
    </FormRow>}
    {Object.entries(logs.skipped || {}).map(([reason, count]) => <FormRow key={reason} label={reason}>{count} 项</FormRow>)}
  </FormSection>;
}

function RestoreScope({ entries }) {
  if (!entries?.length) return null;
  return <details className="my-2 text-xs text-fg-body">
    <summary>查看受影响的线程 ID 和文件路径</summary>
    <pre className="mt-2 max-h-72 overflow-auto">{entries.join('\n')}</pre>
  </details>;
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
    {report.backupDir && <FormSection title="批次备份"><FormBlock>
      <p className="break-all text-xs">{report.backupDir}</p>
      <p className="mt-1 text-xs">预计逻辑大小 {(report.backupBytes / 1048576).toFixed(1)} MiB · APFS 克隆共享数据块。最近一次切换的快照保留到下一次切换成功，可手动清理。</p>
    </FormBlock></FormSection>}
    <RestoreScope entries={report.restoreScope} />
    {report.conflicts?.length > 0 && <FormSection title="已跳过的文件或字段"><FormBlock>{report.conflicts.map(c => <p key={c} className="break-all text-xs">{c}</p>)}</FormBlock></FormSection>}
    {showLogs && <><LogResults report={report} /><Exclusions report={report} /></>}
  </>;
}
