// ============================================
// 图表色板 —— recharts 的 stroke / fill / contentStyle 是 JS props，
// 读不到 CSS 变量，因此主题色板必须走 JS 而非 index.css 的 token 层。
// 键名按语义定，不按色值定：同一 hex 在不同图表里语义不同，暗色可分别调。
// ============================================

import { useMemo } from 'react';
import { useTheme } from '@contexts/ThemeContext.jsx';

const LIGHT_CHART_THEME = {
  grid: '#f1f5f9',
  axis: '#94a3b8',
  axisStrong: '#64748b',
  cursor: '#f8fafc',
  // activeDot 的描边色，需与图表卡片底色一致
  dotStroke: '#ffffff',
  tooltip: {
    contentStyle: {
      borderRadius: '8px',
      border: '1px solid #e2e8f0',
      backgroundColor: '#ffffff',
      boxShadow: '0 4px 12px rgb(0 0 0 / 0.1)',
      color: '#0f172a'
    },
    labelStyle: { color: '#0f172a' },
    itemStyle: { color: '#334155' }
  },
  series: {
    // 用量活动需与 --app-accent-ring 保持一致。
    activity: '#6366f1',
    // 请求趋势
    total: '#6366f1',
    success: '#10b981',
    fail: '#f43f5e',
    trendOther: '#cbd5e1',
    // Token 成本
    tokens: '#818cf8',
    cost: '#f43f5e',
    // 响应时间
    avg: '#06b6d4',
    min: '#10b981',
    max: '#f43f5e',
    // 连接活动
    connections: '#8b5cf6',
    // Token 分布
    input: '#6366f1',
    output: '#10b981',
    // 缓存按冷暖区分读写：创建是写入、价格高用暖色，读取是读出、价格低用冷色
    cacheCreation: '#f59e0b',
    cacheRead: '#38bdf8',
    // 端点连通性
    healthy: '#10b981',
    unhealthy: '#ef4444'
  }
};

const DARK_CHART_THEME = {
  grid: '#1e293b',
  axis: '#64748b',
  axisStrong: '#94a3b8',
  cursor: '#1e293b',
  dotStroke: '#0f172a',
  tooltip: {
    contentStyle: {
      borderRadius: '8px',
      border: '1px solid #2c3a4f',
      backgroundColor: '#0f172a',
      boxShadow: '0 8px 24px rgb(0 0 0 / 0.5)',
      color: '#e2e8f0'
    },
    labelStyle: { color: '#e2e8f0' },
    itemStyle: { color: '#cbd5e1' }
  },
  series: {
    // 用量活动需与深色 --app-accent-ring 保持一致。
    activity: '#818cf8',
    total: '#818cf8',
    success: '#34d399',
    fail: '#fb7185',
    trendOther: '#475569',
    tokens: '#a5b4fc',
    cost: '#fb7185',
    avg: '#22d3ee',
    min: '#34d399',
    max: '#fb7185',
    connections: '#a78bfa',
    input: '#818cf8',
    output: '#34d399',
    cacheCreation: '#fbbf24',
    cacheRead: '#38bdf8',
    healthy: '#34d399',
    unhealthy: '#f87171'
  }
};

const useChartTheme = () => {
  const { resolved, palette } = useTheme();
  return useMemo(() => {
    const base = resolved === 'dark' ? DARK_CHART_THEME : LIGHT_CHART_THEME;
    if (!palette.preset && !palette.custom) return base;
    const { surface, ink, body, primary, second, third } = palette;
    return {
      ...base,
      ...(palette.preset && {
        grid: palette.line, axis: palette.subtle, axisStrong: palette.muted, cursor: palette.control
      }),
      dotStroke: surface,
      tooltip: {
        contentStyle: {
          ...base.tooltip.contentStyle, backgroundColor: surface, color: ink, border: `1px solid ${palette.line}`
        },
        labelStyle: { color: ink },
        itemStyle: { color: body }
      },
      // 状态、成本与缓存读写保留原语义配色。
      series: {
        ...base.series,
        ...(palette.accentChanged && { activity: primary, total: primary, input: primary }),
        ...(palette.preset && { tokens: second, avg: second, connections: third, trendOther: palette.line })
      }
    };
  }, [resolved, palette]);
};

export default useChartTheme;
