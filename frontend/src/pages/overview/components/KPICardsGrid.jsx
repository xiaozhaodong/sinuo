// 今日指标与按小时聚合的迷你趋势，数据仅随概览快照刷新。
// 2026-10-07 桌面化：浮起卡片改为分格摘要条（细边框、无阴影、无装饰色块），数字 22px。
// 2026-12 升级：增加今日花费卡，今日请求 / 今日花费 / 失败请求支持点击下钻请求追踪。
import { LineChart, Line, ResponsiveContainer, YAxis } from 'recharts';
import { useTheme } from '@contexts/ThemeContext.jsx';
import useChartTheme from '@hooks/useChartTheme.js';
import { buildKpiCards, buildKpiTrends, successRateTone } from '../utils/overviewViewModel.js';

const SERIES_KEYS = { requests: 'total', cost: 'cost', 'success-rate': 'success', latency: 'avg', failed: 'fail' };
const DELTA_TONE_CLASSES = { success: 'text-success', danger: 'text-danger', neutral: 'text-fg-muted' };

const DRILL_CONFIG = {
  requests: { label: '明细 →', filters: { includeCompaction: false } },
  cost: { label: '账单 →', filters: {} },
  failed: { label: '排查 →', filters: { status: 'failed', includeCompaction: false } }
};

// 主数值按当前皮肤的三色谐波（primary / third / second）与健康语义着色，
// 浅色下与主前景色 72/28 混深以保证 15 套皮肤均达 WCAG AA 对比度，深色下保留 88% 主题明度。
const resolveKpiValueStyle = (card, { today, palette, resolved }) => {
  if (!card?.value || card.value === '—') return undefined;
  const mixTheme = (hex) => (hex ? `color-mix(in srgb, ${hex} ${resolved === 'dark' ? '88%' : '72%'}, var(--app-fg))` : undefined);
  if (card.key === 'requests') return { color: mixTheme(palette?.primary) };
  if (card.key === 'cost') return { color: mixTheme(palette?.third) };
  if (card.key === 'latency') return { color: mixTheme(palette?.second) };
  if (card.key === 'success-rate') {
    const tone = successRateTone(today?.success_rate, today?.total_requests);
    if (tone === 'danger') return { color: 'var(--app-danger)' };
    if (tone === 'success') return { color: 'var(--app-success)' };
    return { color: 'color-mix(in srgb, var(--app-success) 72%, var(--app-fg))' };
  }
  if (card.key === 'failed' && Number(today?.failed_requests) > 0) {
    return { color: 'var(--app-danger)' };
  }
  return undefined;
};

const KPICardsGrid = ({ today, yesterday, todayUnavailable = false, comparisonUnavailable = false, trend, trendUnavailable = false, onRetry, onOpenRequests }) => {
  const cards = buildKpiCards(today, yesterday, { comparisonUnavailable, todayUnavailable });
  const trends = buildKpiTrends(trend);
  const { palette, resolved } = useTheme();
  const chart = useChartTheme();

  return (
    <section aria-label="今日核心指标" className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line-soft @[720px]:grid-cols-3 @[1020px]:grid-cols-5">
      {cards.map((card) => {
        const { comparison } = card;
        const points = trends[card.key] || [];
        const hasTrend = points.filter((point) => Number.isFinite(point.value)).length >= 2;
        const color = chart.series[SERIES_KEYS[card.key]] || chart.series.total;
        const drill = !todayUnavailable && onOpenRequests ? DRILL_CONFIG[card.key] : null;
        const valueStyle = resolveKpiValueStyle(card, { today, palette, resolved });

        return (
          <article
            key={card.key}
            className={`group relative flex min-w-0 items-end gap-2.5 bg-surface px-3.5 pb-3 pt-2.5 transition-colors ${drill ? 'cursor-pointer hover:bg-surface-sub' : ''}`}
            onClick={drill ? () => onOpenRequests(drill.filters) : undefined}
          >
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                <h3 className="text-xs text-fg-muted">{card.title}</h3>
                {(card.attention || drill) && (
                  <span className="relative ml-auto inline-flex shrink-0 items-center justify-end">
                    {card.attention && (
                      <span className={`whitespace-nowrap text-[11px] transition-opacity ${drill ? 'group-hover:opacity-0 group-focus-within:opacity-0' : ''} ${Number(today?.failed_requests) > 0 ? 'text-danger' : 'text-fg-muted'}`}>
                        {card.attention}
                      </span>
                    )}
                    {drill && (
                      <button
                        type="button"
                        onClick={(event) => {
                          event.stopPropagation();
                          onOpenRequests(drill.filters);
                        }}
                        className={`${card.attention ? 'absolute right-0' : ''} whitespace-nowrap text-[11px] font-medium text-accent opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100`}
                      >
                        {drill.label}
                      </button>
                    )}
                  </span>
                )}
              </div>
              <div
                className="mt-0.5 truncate text-[21px] font-semibold leading-tight tracking-tight tabular-nums text-fg"
                style={valueStyle}
                title={card.value}
              >
                {card.value}
              </div>
              <div className="mt-0.5 flex min-w-0 items-center gap-1.5 truncate text-[11px] text-fg-muted">
                {comparison.deltaText && <span className={DELTA_TONE_CLASSES[comparison.tone]}>{comparison.deltaText}</span>}
                <span className="truncate">{comparison.label}</span>
              </div>
            </div>
            {card.key === 'cost' ? null : trendUnavailable ? (
              <button
                type="button"
                onClick={(event) => {
                  event.stopPropagation();
                  onRetry?.();
                }}
                className="mb-1 shrink-0 text-[11px] text-danger hover:underline"
              >
                趋势重试
              </button>
            ) : hasTrend ? (
              <div className="mb-1 h-7 w-[60px] shrink-0" role="img" aria-label={`${card.title}：今日按小时趋势`} title="今日按小时趋势 · 随快照更新">
                <ResponsiveContainer width="100%" height="100%">
                  <LineChart data={points} margin={{ top: 3, right: 1, bottom: 3, left: 1 }} accessibilityLayer={false}>
                    <YAxis hide domain={card.key === 'success-rate' ? [0, 100] : ['auto', 'auto']} />
                    <Line type="linear" dataKey="value" stroke={color} strokeWidth={1.5} dot={false} connectNulls={false} isAnimationActive={false} />
                  </LineChart>
                </ResponsiveContainer>
              </div>
            ) : (
              <span className="mb-1 shrink-0 text-[11px] text-fg-subtle">暂无趋势</span>
            )}
          </article>
        );
      })}
    </section>
  );
};

export default KPICardsGrid;
