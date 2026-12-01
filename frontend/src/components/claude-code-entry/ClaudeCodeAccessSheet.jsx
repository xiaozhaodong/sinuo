// Claude Code 客户端接入预览与确认弹窗（复用桌面端 Sheet 体系，结构化展示配置变更与阻断原因）

import { AlertCircle, AlertTriangle, ArrowRight, Cable, Info, RefreshCw } from 'lucide-react';
import { Button, LoadingSpinner } from '@components/ui';
import Sheet from '@components/desktop/Sheet.jsx';
import {
  buildClaudeAccessDiffLines,
  isSubscriptionCredentialConflictBlocker,
  shortenClaudePath
} from './claudeCodeEntryViewModel.js';

const ValuePill = ({ value, tone = 'neutral' }) => {
  const unset = !value || value === '未设置';
  const toneClass = unset
    ? 'border-line-soft bg-surface-sub text-fg-muted'
    : tone === 'after'
      ? 'border-success-line bg-success-soft/70 text-success'
      : tone === 'before'
        ? 'border-danger-line bg-danger-soft/70 text-danger'
        : 'border-line bg-pane text-fg';
  return (
    <span
      title={value || '未设置'}
      className={`selectable inline-flex max-w-full items-center break-all rounded border px-1.5 py-0.5 font-mono text-[11.5px] leading-snug ${toneClass}`}
    >
      {value || '未设置'}
    </span>
  );
};

const SheetStatusBadge = ({ loading, submitting, plan, danger }) => {
  if (submitting) {
    return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">执行中</span>;
  }
  if (loading) {
    return <span className="tone-slate inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">预览中</span>;
  }
  if (plan?.blocker) {
    return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">需先处理</span>;
  }
  if (plan?.changes) {
    return (
      <span className={`${danger ? 'tone-amber' : 'tone-indigo'} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>
        将修改用户设置
      </span>
    );
  }
  return <span className="tone-slate inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">配置不变</span>;
};

const ClaudeCodeAccessSheet = ({
  open = false,
  title = '确认接入变更',
  confirmText = '确认',
  danger = false,
  plan = null,
  loading = false,
  submitting = false,
  error = '',
  onConfirm,
  onRecheck,
  onSwitchToEndpoint,
  onClose
}) => {
  if (!open) return null;

  const blocked = Boolean(plan?.blocker);
  const canSwitchToEndpoint = blocked && isSubscriptionCredentialConflictBlocker(plan?.blocker) && typeof onSwitchToEndpoint === 'function';
  const diffLines = buildClaudeAccessDiffLines(plan);
  const displayPath = shortenClaudePath(plan?.path);

  const footerStart = submitting ? (
    <span className="text-fg-muted">正在应用设置并核验入口状态…</span>
  ) : blocked ? (
    <span className="text-fg-muted">处理完上述问题后可点「重新检查」</span>
  ) : plan?.changes ? (
    <span className="text-fg-muted">只修改 ANTHROPIC_BASE_URL，其他字段原样保留</span>
  ) : null;

  const footer = (
    <>
      <Button type="button" variant="secondary" size="sm" onClick={onClose} disabled={submitting}>
        {blocked ? '关闭' : '取消'}
      </Button>
      {blocked ? (
        <>
          {canSwitchToEndpoint && (
            <Button type="button" variant="secondary" size="sm" onClick={onSwitchToEndpoint} disabled={loading || submitting}>
              改用端点模式并重试
            </Button>
          )}
          {onRecheck && (
            <Button type="button" variant="primary" size="sm" icon={RefreshCw} onClick={onRecheck} loading={loading} disabled={submitting}>
              重新检查
            </Button>
          )}
        </>
      ) : (
        <>
          {error && onRecheck && (
            <Button type="button" variant="secondary" size="sm" icon={RefreshCw} onClick={onRecheck} loading={loading} disabled={submitting}>
              重新检查
            </Button>
          )}
          <Button
            type="button"
            variant={danger ? 'danger' : 'primary'}
            size="sm"
            onClick={onConfirm}
            loading={submitting}
            disabled={loading || !plan?.token}
          >
            {confirmText}
          </Button>
        </>
      )}
    </>
  );

  return (
    <Sheet
      open={open}
      onClose={onClose}
      title={title}
      icon={Cable}
      width={500}
      closeDisabled={submitting}
      headerActions={<SheetStatusBadge loading={loading} submitting={submitting} plan={plan} danger={danger} />}
      footerStart={footerStart}
      footer={footer}
    >
      <div className="space-y-3 pt-3.5">
        {loading && !plan ? (
          <div className="py-6">
            <LoadingSpinner text="正在核对 Claude Code 用户设置与入口状态…" />
          </div>
        ) : (
          <>
            {error && (
              <div role="alert" className="selectable flex items-start gap-2.5 rounded-[10px] border border-danger-line bg-danger-soft px-3 py-2.5 text-xs leading-relaxed text-danger">
                <AlertCircle size={15} className="mt-0.5 shrink-0" />
                <div className="min-w-0 flex-1 break-words">{error}</div>
              </div>
            )}

            {blocked && (
              <div role="alert" className="selectable flex items-start gap-2.5 rounded-[10px] border border-warn-line bg-warn-soft px-3 py-2.5 text-xs leading-relaxed text-warn">
                <AlertTriangle size={15} className="mt-0.5 shrink-0" />
                <div className="min-w-0 flex-1">
                  <div className="mb-0.5 text-[12.5px] font-semibold">执行前需先处理以下阻断项</div>
                  <div className="whitespace-pre-line break-words">{plan.blocker}</div>
                </div>
              </div>
            )}

            {plan?.message && (
              <p className="px-0.5 text-xs leading-relaxed text-fg-body">{plan.message}</p>
            )}

            {plan && (
              <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
                <div className="flex items-center justify-between gap-2 border-b border-line-soft bg-surface-sub px-3 py-2 text-[11.5px] text-fg-muted">
                  <span className="selectable truncate font-mono" title={plan.path}>
                    {displayPath}
                  </span>
                  <span className="tone-indigo shrink-0 rounded border px-1.5 text-[10.5px] leading-[17px]">脱敏预览</span>
                </div>

                <div className="space-y-2 border-b border-line-soft px-3 py-2.5 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="w-16 shrink-0 text-fg-muted">管理字段</span>
                    <code className="font-mono text-[11.5px] font-medium text-fg">env.ANTHROPIC_BASE_URL</code>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="w-16 shrink-0 text-fg-muted">地址变化</span>
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
                      <ValuePill value={plan.before} tone={plan.changes ? 'before' : 'neutral'} />
                      {plan.changes ? (
                        <>
                          <ArrowRight size={12} className="shrink-0 text-fg-subtle" />
                          <ValuePill value={plan.after} tone="after" />
                        </>
                      ) : (
                        <span className="text-[11px] text-fg-muted">（保持不变）</span>
                      )}
                    </div>
                  </div>
                </div>

                {diffLines.length > 0 && (
                  <pre className="selectable m-0 overflow-x-auto py-2 font-mono text-[11.5px] leading-relaxed">
                    {diffLines.map((line, index) => (
                      <span
                        key={index}
                        className={`block whitespace-pre px-3 ${
                          line.kind === 'del'
                            ? 'bg-danger-soft/80 text-danger'
                            : line.kind === 'add'
                              ? 'bg-success-soft/80 text-success'
                              : 'text-fg-muted'
                        }`}
                      >
                        {line.text}
                      </span>
                    ))}
                  </pre>
                )}

                <div className="border-t border-line-soft bg-pane/60 px-3 py-1.5 text-[11px] text-fg-muted">
                  原子更新单个字段，settings.json 内其他配置不会被覆盖；首次接入前的原值会自动保留。
                </div>
              </div>
            )}

            {plan?.changes && !blocked && (
              <div className="flex items-start gap-2.5 rounded-[10px] border border-info-line bg-info-soft px-3 py-2 text-xs leading-relaxed text-info">
                <Info size={14} className="mt-0.5 shrink-0" />
                <span>确认写入完成后，请重启正在运行的 Claude Code 进程以加载新地址。</span>
              </div>
            )}
          </>
        )}
      </div>
    </Sheet>
  );
};

export default ClaudeCodeAccessSheet;
