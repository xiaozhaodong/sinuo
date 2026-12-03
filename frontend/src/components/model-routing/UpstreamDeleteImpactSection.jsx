// ============================================
// UpstreamDeleteImpactSection - 删除上游时的模型路由影响清单
// 供 Codex 账号删除弹窗与 Claude 端点删除弹窗共用
// ============================================

import { Loader2, RefreshCw } from 'lucide-react';
import { Button } from '@components/ui';
import {
  buildDeleteBindingConsequenceLines,
  describeGlobalOverride,
  formatRemainingMemberSummary,
  splitDeleteImpactItems
} from './upstreamDeleteImpact.js';

const deleteFallbackHint = (kind) => {
  if (kind === 'search') return '退回全局 OAuth';
  if (kind === 'web_tools') return '改按模型匹配';
  return '';
};

const BindingItemChip = ({ item, family = 'codex', tone = 'warn' }) => {
  const isSpecial = item.kind && item.kind !== 'model';
  const badgeTone = tone === 'danger'
    ? 'border-danger-line bg-surface/80 text-danger'
    : 'border-warn-line bg-surface/80 text-warn';
  const remainingSummary = tone === 'warn' ? formatRemainingMemberSummary(item, family) : null;
  const specialFallback = tone === 'danger' ? deleteFallbackHint(item.kind) : '';

  return (
    <li className={`flex items-center justify-between gap-2 rounded-md border px-2 py-1 text-[11px] ${badgeTone}`}>
      <span className={`selectable truncate ${isSpecial ? 'font-medium' : 'font-mono'}`}>
        {item.display_name || '-'}
      </span>
      <span className="flex shrink-0 items-center gap-1.5 text-[10.5px] opacity-95">
        {!item.enabled && (
          <span className="rounded bg-surface px-1 py-0.5 text-[10px] text-fg-muted">已停用</span>
        )}
        {specialFallback && (
          <span className="rounded bg-surface px-1 py-0.5 text-[10px] font-medium text-fg-body">{specialFallback}</span>
        )}
        {tone === 'warn' && item.reset_to_auto && (
          <span className="rounded bg-surface px-1 py-0.5 text-[10px] font-medium text-warn">切回自动</span>
        )}
        {tone === 'warn' && remainingSummary?.unavailable && (
          <span className="rounded bg-danger-soft px-1 py-0.5 text-[10px] font-medium text-danger">无可用成员</span>
        )}
        {tone === 'warn' && remainingSummary && (
          <span>{remainingSummary.text}</span>
        )}
      </span>
    </li>
  );
};

const UpstreamDeleteImpactSection = ({
  family = 'codex',
  impact = null,
  loading = false,
  error = '',
  onRetry
}) => {
  const unit = family === 'claude' ? '端点' : '账号';

  if (loading) {
    return (
      <div className="mt-3 flex items-center gap-2 rounded-lg border border-line bg-surface-sub px-3 py-2 text-xs text-fg-muted">
        <Loader2 size={13} className="shrink-0 animate-spin" />
        <span>正在检查模型路由绑定关系…</span>
      </div>
    );
  }

  if (error) {
    return (
      <div role="alert" className="mt-3 rounded-lg border border-danger-line bg-danger-soft px-3 py-2 text-xs text-danger">
        <p className="selectable leading-relaxed">检查模型路由引用失败：{error}</p>
        {onRetry && (
          <div className="mt-2 flex justify-end">
            <Button type="button" size="sm" variant="secondary" icon={RefreshCw} onClick={onRetry}>
              重试检查
            </Button>
          </div>
        )}
      </div>
    );
  }

  const {
    removeMemberItems,
    deleteBindingItems,
    hasResetToAuto,
    hasZeroRemainingEnabled,
    routingEnabled,
    globalOverrideMode,
    unsupported,
    unsupportedMessage
  } = splitDeleteImpactItems(impact);

  if (unsupported) {
    return (
      <div role="status" className="mt-3 rounded-lg border border-warn-line bg-warn-soft px-3 py-2 text-xs leading-relaxed text-warn">
        {unsupportedMessage || '当前非桌面环境，暂不支持检查模型路由绑定关系与一键解绑。'}
        点击「确认删除」将直接尝试普通删除；若存在绑定，仍需在模型路由中手工解绑。
      </div>
    );
  }

  const globalOverrideText = describeGlobalOverride(globalOverrideMode, family);
  const deleteConsequenceLines = buildDeleteBindingConsequenceLines({
    deleteBindingItems,
    family,
    routingEnabled
  });

  if (deleteBindingItems.length === 0 && removeMemberItems.length === 0 && !globalOverrideText) {
    return null;
  }

  return (
    <div className="mt-3 space-y-2.5">
      {deleteBindingItems.length > 0 && (
        <div role="alert" className="rounded-lg border border-danger-line bg-danger-soft px-3 py-2.5 text-xs text-danger">
          <p className="font-medium leading-snug">
            将一并删除 {deleteBindingItems.length} 条模型映射（仅绑定了此{unit}）
          </p>
          <ul className="mt-2 max-h-32 space-y-1 overflow-y-auto pr-0.5">
            {deleteBindingItems.map((item) => (
              <BindingItemChip key={`${item.assignment_id}-${item.display_name}`} item={item} family={family} tone="danger" />
            ))}
          </ul>
          {deleteConsequenceLines.length > 0 && (
            <div className="mt-2 space-y-1 text-[11px] leading-relaxed opacity-90">
              {deleteConsequenceLines.map((line) => (
                <p key={line}>{line}</p>
              ))}
            </div>
          )}
        </div>
      )}

      {removeMemberItems.length > 0 && (
        <div className="rounded-lg border border-warn-line bg-warn-soft px-3 py-2.5 text-xs text-warn">
          <p className="font-medium leading-snug">
            将从 {removeMemberItems.length} 条模型映射中自动移出此{unit}（映射保留）
          </p>
          <ul className="mt-2 max-h-32 space-y-1 overflow-y-auto pr-0.5">
            {removeMemberItems.map((item) => (
              <BindingItemChip key={`${item.assignment_id}-${item.display_name}`} item={item} family={family} tone="warn" />
            ))}
          </ul>
          {(hasZeroRemainingEnabled || hasResetToAuto) && (
            <div className="mt-2 space-y-1 text-[11px] leading-relaxed">
              {hasZeroRemainingEnabled && (
                <p className="font-medium text-danger">
                  {family === 'claude'
                    ? '标有「无可用成员」的映射剩余端点均已关闭或未参与自动调度，移出后映射虽保留，但将无法转发请求。'
                    : '标有「无可用成员」的映射剩余账号均已暂停、全局停用或授权失效，移出后映射虽保留，但将无法转发请求。'}
                </p>
              )}
              {hasResetToAuto && (
                <p className="opacity-90">
                  标有「切回自动」的映射原固定/优选指向此{unit}，移出后将自动恢复组内自动调度。
                </p>
              )}
            </div>
          )}
        </div>
      )}

      {globalOverrideText && (
        <div className="rounded-lg border border-warn-line bg-warn-soft px-3 py-2 text-[11.5px] leading-relaxed text-warn">
          {globalOverrideText}
        </div>
      )}
    </div>
  );
};

export default UpstreamDeleteImpactSection;
