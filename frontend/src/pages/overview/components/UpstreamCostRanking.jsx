// ============================================
// 上游成本排行（概览页次级网格左侧）
// 2025-11-28
// 2026-09-09 概览改版：从柱线图改为排行条列表，按上游名称汇总今日 Token 与成本；
// 数据由概览快照统一加载，组件内不再有定时器与 chartUpdate 监听
// 2026-10-07 桌面化：面板样式，排行条改为纯色细条
// 2026-10-24 时段统计分区：不再固定为今日，跟随时间范围，与模型调用同一窗口
// ============================================

import Panel from '@components/desktop/Panel.jsx';
import SectionError from './SectionError.jsx';
import { buildCostRanking } from '../utils/overviewViewModel.js';

const SYNTHETIC_NAMES = new Set(['未知上游', '无可用上游', '订阅直通', 'all']);
const VALID_SOURCE_VIEWS = new Set(['endpoint', 'account', 'subscription']);

const buildUpstreamDrillFilter = (row) => {
  if (!VALID_SOURCE_VIEWS.has(row.upstreamType) || !row.name || SYNTHETIC_NAMES.has(row.name)) return null;
  return { sourceView: row.upstreamType, upstreamName: row.name };
};

const UpstreamCostRanking = ({ data = [], periodCaption = '', loading, error, onRetry, onOpenRequests }) => {
  const rows = buildCostRanking(data);

  return (
    <Panel title="上游成本排行" subtitle={periodCaption} bodyClassName="px-3 py-3">
      <div className="flex-1 min-h-[180px]">
        {loading ? (
          <div className="space-y-3">
            {[0, 1, 2, 3].map((index) => (
              <div key={index} className="h-6 animate-pulse rounded bg-surface-mut" />
            ))}
          </div>
        ) : error ? (
          <SectionError error={error} onRetry={onRetry} compact />
        ) : rows.length === 0 ? (
          <div className="flex h-full min-h-[180px] items-center justify-center text-sm text-fg-subtle">
            {periodCaption || '当前时段'}暂无上游成本数据
          </div>
        ) : (
          <div className="space-y-1">
            {rows.map((row) => {
              const drillFilter = onOpenRequests ? buildUpstreamDrillFilter(row) : null;
              const content = (
                <>
                  <span className="flex min-w-0 truncate text-[12.5px] text-fg-body" title={row.typeLabel ? `${row.name} · ${row.typeLabel}` : row.name}>
                    <span className="truncate">{row.name}</span>
                    {row.typeLabel ? <span className="ml-1.5 shrink-0 text-[11px] text-fg-subtle">{row.typeLabel}</span> : null}
                  </span>
                  <span className="h-1.5 overflow-hidden rounded-full bg-surface-mut">
                    <span
                      className="block h-full rounded-full bg-accent-ring/80"
                      style={{ width: `${row.percent}%` }}
                    />
                  </span>
                  <span className="text-right font-mono text-[11px] tabular-nums text-fg-body" title={`Token ${row.tokensText}`}>
                    {row.costText}
                  </span>
                </>
              );

              return drillFilter ? (
                <button
                  key={row.key}
                  type="button"
                  onClick={() => onOpenRequests(drillFilter)}
                  title={`查看「${row.name}」的请求明细`}
                  className="grid w-full grid-cols-[160px_1fr_64px] items-center gap-3 rounded-md px-1.5 py-1 text-left transition-colors hover:bg-surface-sub"
                >
                  {content}
                </button>
              ) : (
                <div key={row.key} className="grid grid-cols-[160px_1fr_64px] items-center gap-3 px-1.5 py-1">
                  {content}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </Panel>
  );
};

export default UpstreamCostRanking;
