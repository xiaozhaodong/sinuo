import { AlertCircle, Play, Plus } from 'lucide-react';
import { Button } from '@components/ui';
import { InspectorSection } from '@components/desktop/Inspector.jsx';
import { RoutingModeTag } from './RoutingTableCells.jsx';
import { canCreateFromRoutingTest } from './routingView.js';

export const RoutingTestHit = ({ model, mode, target, firstHit = '', hitLabel = '', blocked = false }) => (
  <div className={`space-y-1 rounded-md border px-2.5 py-2 text-xs ${blocked ? 'tone-rose' : 'border-line bg-surface-sub text-fg-body'}`}>
    <div className="flex items-start justify-between gap-2">
      <span className="selectable min-w-0 break-all font-mono font-medium text-fg">{model}</span>
      <span className={`shrink-0 rounded border px-1.5 text-[10.5px] leading-4 ${blocked ? 'tone-rose font-medium' : 'tone-emerald'}`}>
        {blocked ? '无可用候选' : hitLabel || (firstHit ? `命中 ${firstHit}` : '已匹配映射')}
      </span>
    </div>
    <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
      <span className="text-fg-muted">策略</span>
      <RoutingModeTag mode={mode} blocked={blocked && mode === 'manual_fixed'} />
      {target && <span className="selectable min-w-0 break-all">→ {target}</span>}
    </div>
  </div>
);

export const RoutingTestNotice = ({ code = '', tone = 'tone-slate', children }) => (
  <div className={`rounded-md border px-2.5 py-2 text-xs ${tone}`}>
    {code && <div className="mb-1 font-mono font-semibold">{code}</div>}
    <p>{children}</p>
  </div>
);

export const RoutingTestCandidate = ({ order, name, reference, label, tone, detail }) => (
  <li className="px-2.5 py-2 text-xs">
    <div className="flex items-start gap-1.5">
      {order !== undefined && <span className="shrink-0 font-mono text-[11px] text-fg-subtle">{order}.</span>}
      <span className="selectable min-w-0 break-all font-medium text-fg">{name}</span>
      {reference && <span className="shrink-0 font-mono text-[10.5px] text-fg-muted">{reference}</span>}
      <span className={`ml-auto shrink-0 rounded border px-1.5 text-[10.5px] leading-4 ${tone}`}>{label}</span>
    </div>
    {detail && <p className="selectable mt-1 break-words text-[11.5px] text-fg-muted">{detail}</p>}
  </li>
);

const RoutingTestPanel = ({ test, models, onCreate, createDisabled, children }) => (
  <>
    <InspectorSection title="路由试算">
      <p className="mb-2 text-[11.5px] text-fg-muted">使用当前配置试算，无需向上游发请求。</p>
      <form className="flex gap-2" onSubmit={(event) => { event.preventDefault(); if (!test.testing) void test.run(test.model); }}>
        <input className="desk-field min-w-0 flex-1 font-mono" value={test.model} onChange={(event) => test.setModel(event.target.value)}
          aria-label="请求模型名" placeholder="输入请求模型名" />
        <Button type="submit" variant="secondary" size="sm" icon={Play} loading={test.testing} disabled={!test.model.trim()}>试算</Button>
      </form>
      {models.length > 0 && (
        <>
          <p className="mb-1 mt-3 text-[11px] text-fg-muted">已有模型映射</p>
          <div className="flex max-h-24 flex-wrap gap-1 overflow-y-auto pr-1">
            {models.map((model) => (
              <button key={model} type="button" title={model} aria-pressed={test.model === model}
                className="max-w-full truncate rounded border border-line bg-surface px-1.5 py-0.5 font-mono text-[11px] text-fg-body hover:border-accent-line hover:text-accent aria-pressed:border-accent-line aria-pressed:bg-accent-soft aria-pressed:text-accent"
                onClick={() => void test.run(model)}>{model}</button>
            ))}
          </div>
        </>
      )}
    </InspectorSection>
    {test.error && (
      <div role="alert" className="mx-4 mt-3 flex items-start gap-2 rounded-md border border-danger-line bg-danger-soft px-2.5 py-2 text-xs text-danger">
        <AlertCircle size={14} className="shrink-0" />{test.error}
      </div>
    )}
    {test.result && (
      <InspectorSection title="试算结果">
        {children(test.result)}
        {canCreateFromRoutingTest(test.result, models) && (
          <Button variant="secondary" size="sm" icon={Plus} className="mt-2" disabled={createDisabled} onClick={() => onCreate(test.result.model)}>
            为该模型创建映射
          </Button>
        )}
      </InspectorSection>
    )}
  </>
);

export default RoutingTestPanel;
