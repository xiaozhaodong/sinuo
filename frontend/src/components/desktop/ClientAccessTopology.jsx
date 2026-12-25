// ============================================
// 客户端接入三段式实时流量拓扑（Claude / Codex 共用）
// 清晰呈现：本机配置 → Sinuo 入口 → 实际出口方向
// ============================================

import { ArrowRight } from 'lucide-react';

const NODE_TONES = {
  ok: 'border-success-line bg-success-soft/45',
  active: 'border-accent-line bg-accent-soft/50',
  warn: 'border-warn-line bg-warn-soft/50',
  danger: 'border-danger-line bg-danger-soft/50',
  neutral: 'border-line bg-pane'
};

const DOT_TONES = {
  ok: 'bg-success-solid',
  active: 'bg-accent',
  warn: 'bg-warn-solid',
  danger: 'bg-danger-solid',
  neutral: 'bg-fg-subtle'
};

const TopologyNode = ({ title, value, valueTitle, subtitle, tone = 'neutral' }) => (
  <div className={`min-w-0 rounded-lg border px-2.5 py-2 transition-colors ${NODE_TONES[tone] || NODE_TONES.neutral}`}>
    <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-fg">
      <span className={`h-[7px] w-[7px] shrink-0 rounded-full ${DOT_TONES[tone] || DOT_TONES.neutral}`} />
      <span className="truncate">{title}</span>
    </div>
    <div
      title={valueTitle || value}
      className="selectable mt-1 truncate font-mono text-[11px] text-fg-body"
    >
      {value}
    </div>
    {subtitle && (
      <div className="mt-0.5 truncate text-[10.5px] text-fg-muted" title={subtitle}>
        {subtitle}
      </div>
    )}
  </div>
);

const ClientAccessTopology = ({ stages = [] }) => {
  if (!Array.isArray(stages) || stages.length === 0) return null;

  return (
    <div className="mt-2.5 grid grid-cols-1 items-center gap-1.5 sm:grid-cols-[minmax(0,1fr)_16px_minmax(0,1.08fr)_16px_minmax(0,1fr)]">
      {stages.map((stage, index) => (
        <div key={stage.key || stage.title} className="contents">
          {index > 0 && (
            <div className="flex items-center justify-center text-fg-subtle" aria-hidden="true">
              <ArrowRight size={13} className="rotate-90 sm:rotate-0" />
            </div>
          )}
          <TopologyNode {...stage} />
        </div>
      ))}
    </div>
  );
};

export default ClientAccessTopology;
