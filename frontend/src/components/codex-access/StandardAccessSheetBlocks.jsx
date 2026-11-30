// ============================================
// StandardAccessSheetBlocks - 标准接入预览与结果中的共用小块
// 1. 非标准自定义配置止步面板
// 2. 首行增长（不等长历史）风险二次确认盒
// 3. 一次性接入地址展示块（支持展开 / 折叠备用两种呈现）
// ============================================

import { AlertTriangle, Copy } from 'lucide-react';
import { Button } from '@components/ui';
import { Callout, DisclosureRow } from './HistoryReport.jsx';
import { shortenHomePath } from './codexAccessFormat.js';

export function StandardConflictBlock({
  conflicts = [],
  configPath = '~/.codex/config.toml',
  onOpenManual = null
}) {
  return (
    <div className="space-y-3">
      <Callout tone="danger" title="检测到第三方自定义配置，标准接入已止步">
        <p>标准自动接入仅接管「空白」「官方默认」与「Sinuo 已接管」环境，不会自动覆盖现有的第三方配置：</p>
        <ul className="mt-2 space-y-1">
          {conflicts.map((item, idx) => (
            <li
              key={`${item.file || ''}:${item.key}:${idx}`}
              className="flex flex-wrap items-center gap-1.5 rounded-md border border-line-soft bg-surface px-2.5 py-1.5 text-[11.5px] text-fg-body"
            >
              <span className="tone-rose rounded border px-1.5 text-[10.5px] leading-[17px]">冲突字段</span>
              <code className="selectable font-mono text-fg">
                {item.key}{item.before ? ` = ${item.before}` : ''}
              </code>
              {item.file && (
                <span className="ml-auto font-mono text-[11px] text-fg-muted">
                  {shortenHomePath(item.file)}
                </span>
              )}
            </li>
          ))}
        </ul>
      </Callout>

      <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
        <div className="px-3.5 py-2.5">
          <div className="text-[12.5px] font-medium text-fg">方式一：先恢复官方默认再一键接入</div>
          <div className="mt-0.5 text-[11.5px] text-fg-muted">
            手动移除 <code className="font-mono">{shortenHomePath(configPath)}</code> 中的上述第三方接入字段，点击下方「我已恢复默认，重新检测」即可继续。
          </div>
        </div>
        <div className="flex items-center gap-4 px-3.5 py-2.5">
          <div className="min-w-0 flex-1">
            <div className="text-[12.5px] font-medium text-fg">方式二：保持现状，改用手动配置片段</div>
            <div className="mt-0.5 text-[11.5px] text-fg-muted">
              Sinuo 不改动你的配置文件，你可以复制标准片段按需合并到现有配置中。
            </div>
          </div>
          {onOpenManual && (
            <Button size="sm" variant="secondary" onClick={onOpenManual}>
              去看手动配置 →
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}

export function HeadGrowthRiskCard({
  summary,
  target = '',
  checked = false,
  disabled = false,
  onChange
}) {
  if (!summary) return null;
  const providerHint = summary.shortProviders?.length > 0
    ? summary.shortProviders.map((item) => `${item.provider}（${item.count} 条）`).join('、')
    : '非等长旧 provider';

  return (
    <div className="overflow-hidden rounded-[10px] border border-warn-line bg-surface">
      <div className="flex items-start gap-2.5 bg-warn-soft px-3 py-2.5 text-xs leading-relaxed text-warn">
        <AlertTriangle size={15} className="mt-0.5 shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="mb-0.5 text-[12.5px] font-semibold">
            发现 {summary.grownFiles} 个非等长历史会话（首行共增长 {summary.growthBytes} 字节）
          </div>
          <div>
            标准 <code className="font-mono">openai</code> ↔ <code className="font-mono">{target || 'sinuoo'}</code> 同为 6 字节不改变偏移；
            但本机检测到 {providerHint} 等更短的历史归属，同步后首行会变长，可能影响少量分页历史的字节偏移。写入前会自动保留完整快照，遇异常可一键还原或运行纠偏脚本。
          </div>
        </div>
      </div>
      <label className="flex cursor-pointer items-start gap-2.5 border-t border-warn-line bg-surface px-3 py-2.5 text-xs text-fg hover:bg-surface-sub">
        <input
          type="checkbox"
          className="app-checkbox mt-0.5"
          checked={checked}
          disabled={disabled}
          onChange={(event) => onChange?.(event.target.checked)}
        />
        <span>
          <strong className="font-medium">我已了解首行增长可能带来的偏移风险</strong>，确认继续同步这 {summary.grownFiles} 个历史会话文件。
        </span>
      </label>
    </div>
  );
}

export function OnceAccessURLBlock({
  url,
  copied = false,
  onCopy,
  collapsible = false,
  configPath = '~/.codex/config.toml'
}) {
  if (!url) return null;

  if (collapsible) {
    return (
      <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
        <DisclosureRow
          title="备用：查看本次一次性接入地址"
          defaultOpen={false}
          meta={<span>本机已自动写入，仅配置其他设备时需要</span>}
        >
          <div className="space-y-2">
            <p className="text-[11.5px] text-warn">
              本机 <code className="font-mono">{shortenHomePath(configPath)}</code> 已自动写入，<strong>不需要再手动粘贴</strong>。关闭窗口后无法再查看明文密钥。
            </p>
            <div className="flex items-center gap-2">
              <code className="selectable min-w-0 flex-1 break-all rounded-md border border-line-soft bg-pane px-2.5 py-1.5 font-mono text-[11px] text-fg">
                {url}
              </code>
              <Button size="sm" variant="secondary" icon={Copy} onClick={onCopy}>
                {copied ? '已复制' : '复制'}
              </Button>
            </div>
          </div>
        </DisclosureRow>
      </div>
    );
  }

  return (
    <div className="overflow-hidden rounded-[10px] border border-warn-line bg-surface">
      <div className="flex items-center justify-between gap-3 border-b border-warn-line bg-warn-soft px-3.5 py-2.5">
        <div className="min-w-0 flex-1">
          <div className="text-[12.5px] font-semibold text-warn">一次性接入地址（仅展示这一次）</div>
          <div className="mt-0.5 text-[11.5px] text-warn/90">关闭窗口后无法再查看明文密钥；如需配置其他设备请先复制保存。</div>
        </div>
        <Button size="sm" variant="secondary" icon={Copy} onClick={onCopy}>
          {copied ? '已复制' : '复制地址'}
        </Button>
      </div>
      <div className="p-3">
        <code className="selectable block break-all rounded-md border border-line-soft bg-pane px-2.5 py-2 font-mono text-[11.5px] text-fg">
          {url}
        </code>
      </div>
    </div>
  );
}
