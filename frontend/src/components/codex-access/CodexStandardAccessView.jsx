// ============================================
// CodexStandardAccessView - 未接入态单屏极简标准接入页
// 方向 3B：标准前提 = 本机已登录 ChatGPT（付费或免费账号均可）
// 选项 1：独立入口 · 订阅直通（openai，零迁移）
// 选项 2：主端口 · 账号池（sinuoo，等长零偏移风险）
// 逃生舱：无 ChatGPT 账号 / 手动配置（不修改本机文件）
// ============================================

import { useState } from 'react';
import { Check, Copy, Shield, Users, Zap } from 'lucide-react';
import { Button } from '@components/ui';
import { FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import { DisclosureRow } from './HistoryReport.jsx';
import { MANAGED_PROVIDER } from './codexAccessFormat.js';
import {
  MANUAL_SNIPPET_VARIANTS,
  buildManualCodexSnippet,
  describeStandardPremiseBadge,
  resolveCodexConfigPaths
} from './standardAccessSnippets.js';

const CodexStandardAccessView = ({
  config,
  status,
  accessStatus,
  form,
  setForm,
  busy = false,
  accessInfo = null,
  copiedKey = '',
  onCopy,
  onStartManualEntry,
  onLaunchStandard,
  onOpenAccountsTab,
  onRetryStatus = null,
  onShowAdvanced,
  manualOpen = false,
  onManualOpenChange,
  manualVariant = 'no-account',
  onManualVariantChange
}) => {
  const [advOpen, setAdvOpen] = useState(false);

  const listenHost = String(form?.listenHost || config?.listenHost || '127.0.0.1').trim() || '127.0.0.1';
  const listenPort = String(form?.listenPort || config?.listenPort || '28088').trim() || '28088';
  const listenAddr = `${listenHost}:${listenPort}`;
  const mainPort = Number(accessStatus?.mainPort || 0);
  const mainAddr = mainPort > 0 ? `127.0.0.1:${mainPort}/v1` : '主端口 /v1';
  const requireMainAuth = Boolean(accessStatus?.requireMainAuth);
  const poolEnabled = Boolean(accessStatus?.poolEnabled);
  const poolStatusError = String(accessStatus?.poolStatusError || '').trim();
  const poolCount = Number(accessStatus?.poolAvailableCount || 0);
  const entryInitialized = Boolean(config?.initialized);
  const entryRunning = status?.state === 'running';
  const entryIsSubscription = config?.mode === 'subscription';
  const accessInfoRevision = Number(accessInfo?.revision || 0);
  const accessInfoPrevRevision = Number(accessInfo?.previousRevision || 0);
  const configRevision = Number(config?.revision || 0);
  const accessRevision = Number(accessStatus?.listener?.revision || 0);
  const statusRevision = Number(status?.revision || 0);
  const matchesOrPreSave = (rev) => !rev
    || rev === accessInfoRevision
    || (accessInfoPrevRevision > 0 && rev === accessInfoPrevRevision);
  const accessInfoMatchesRevision = (!accessInfoRevision || !configRevision || accessInfoRevision === configRevision)
    && (!accessInfoRevision || matchesOrPreSave(accessRevision))
    && (!accessInfoRevision || matchesOrPreSave(statusRevision));
  const hasLiveEntryUrl = entryRunning && entryIsSubscription && Boolean(accessInfo?.url) && accessInfoMatchesRevision;
  const premiseBadge = describeStandardPremiseBadge(accessStatus);
  const profileLegacyFlag = typeof accessStatus?.profileLegacy === 'boolean' ? accessStatus.profileLegacy : undefined;
  const resolvedPaths = resolveCodexConfigPaths({
    configPaths: accessStatus?.configPaths,
    configHome: accessStatus?.configHome || '',
    profile: accessStatus?.profile || '',
    profileLegacy: profileLegacyFlag,
    standardConflicts: accessStatus?.standardConflicts || []
  });

  const manualSnippet = buildManualCodexSnippet({
    variant: manualVariant,
    mainPort,
    requireMainAuth,
    listenHost,
    listenPort,
    profile: accessStatus?.profile || '',
    configHome: accessStatus?.configHome || '',
    configPaths: accessStatus?.configPaths,
    profileLegacy: profileLegacyFlag,
    standardConflicts: accessStatus?.standardConflicts || [],
    accessUrl: hasLiveEntryUrl ? accessInfo.url : ''
  });

  const handleLaunch = (operation) => {
    onLaunchStandard?.({
      operation,
      profile: '',
      manualVariant: operation === 'attach-subscription' ? 'entry-std' : 'main-std'
    });
  };

  return (
    <div className="space-y-4">
      {/* 1. 单屏标准接入主卡 */}
      <FormSection
        title="接入本机 Codex"
        description="选择一种标准接入方式，确认预览后自动写入；接入完成即切换为日常工作台"
        actions={(
          <Button variant="ghost" size="sm" onClick={onShowAdvanced}>
            进入高级管理 →
          </Button>
        )}
      >
        {/* 标准前提说明（方向 3B） */}
        <div className="flex items-center gap-2.5 bg-surface-sub px-3.5 py-2.5 text-xs text-fg-body">
          <Shield size={15} className="shrink-0 text-accent-fg" />
          <div className="min-w-0 flex-1 leading-relaxed">
            <strong className="font-semibold text-fg">标准前提：</strong>
            本机 Codex 已登录 ChatGPT 账号（付费订阅或免费账号均可）。完全不登录账号的用户请展开下方「无账号或手动配置」。
          </div>
          {premiseBadge && (
            <span className={`tone-${premiseBadge.tone} shrink-0 rounded border px-1.5 text-[11px] leading-[18px]`}>
              {premiseBadge.label}
            </span>
          )}
        </div>

        {/* 两张并排标准接入卡片 */}
        <div className="grid grid-cols-1 gap-3 bg-pane p-3.5 sm:grid-cols-2">
          {/* 卡片 A：独立入口 · 订阅直通 */}
          <div className="flex flex-col rounded-[10px] border border-line bg-surface p-3.5 transition-colors hover:border-line-strong">
            <div className="flex items-center gap-2">
              <div className="grid h-7 w-7 shrink-0 place-items-center rounded-lg border border-success-line bg-success-soft text-success">
                <Zap size={14} />
              </div>
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-semibold text-fg">独立入口 · 订阅直通</div>
                <div className="truncate font-mono text-[11px] text-fg-muted">openai · {listenAddr}</div>
              </div>
              <span className="tone-emerald shrink-0 rounded border px-1.5 text-[10.5px] leading-[18px]">
                有订阅推荐
              </span>
            </div>

            <p className="mt-2.5 text-xs leading-relaxed text-fg-body">
              适合有 <strong className="font-semibold text-fg">ChatGPT 付费订阅</strong> 的用户。保持官方登录与默认 <code className="font-mono">openai</code>，请求经 Sinuo 统计与脱敏，额度不够时可随时热切到账号池。
            </p>

            <ul className="mt-2.5 flex-1 space-y-1.5 text-[11.5px] text-fg-muted">
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span>保持 <code className="font-mono">openai</code> 配置，已有 <code className="font-mono">openai</code> 会话无需迁移（其他历史以预览为准）</span>
              </li>
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span>自动启动独立入口并写入 <code className="font-mono">openai_base_url</code></span>
              </li>
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span>支持原生 WebSocket 与官方全部订阅能力</span>
              </li>
            </ul>

            <div className="mt-3.5 flex items-center justify-between gap-2 border-t border-line-soft pt-2.5">
              <span className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-fg-muted">
                <span className="h-[7px] w-[7px] shrink-0 rounded-full bg-success-solid" />
                <span className="truncate">
                  {entryInitialized ? '已初始化，将自动签发新密钥' : '就绪 · 零前置配置'}
                </span>
              </span>
              <Button
                variant="primary"
                size="sm"
                disabled={busy}
                onClick={() => handleLaunch('attach-subscription')}
              >
                一键接入…
              </Button>
            </div>
          </div>

          {/* 卡片 B：主端口 · 账号池 */}
          <div className="flex flex-col rounded-[10px] border border-line bg-surface p-3.5 transition-colors hover:border-line-strong">
            <div className="flex items-center gap-2">
              <div className="grid h-7 w-7 shrink-0 place-items-center rounded-lg border border-accent-line bg-accent-soft text-accent-fg">
                <Users size={14} />
              </div>
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-semibold text-fg">主端口 · 账号池</div>
                <div className="truncate font-mono text-[11px] text-fg-muted">{MANAGED_PROVIDER} · {mainAddr}</div>
              </div>
              <span className="tone-indigo shrink-0 rounded border px-1.5 text-[10.5px] leading-[18px]">
                免费号 / 池
              </span>
            </div>

            <p className="mt-2.5 text-xs leading-relaxed text-fg-body">
              适合使用 <strong className="font-semibold text-fg">ChatGPT 免费账号或停订</strong>、通过 Sinuo 账号池多号轮询与第三方 API Key 调度的用户。沿用免费号登录，保留完整桌面端能力。
            </p>

            <ul className="mt-2.5 flex-1 space-y-1.5 text-[11.5px] text-fg-muted">
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span>写入 <code className="font-mono">[model_providers.{MANAGED_PROVIDER}]</code> 与模型发现开关</span>
              </li>
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span><code className="font-mono">openai</code> ↔ <code className="font-mono">{MANAGED_PROVIDER}</code> 同为 6 字节，<strong className="font-medium text-fg-body">等长零偏移风险</strong></span>
              </li>
              <li className="flex items-start gap-1.5">
                <Check size={13} className="mt-0.5 shrink-0 text-success-solid" />
                <span>完整使用模型目录、联网搜索映射与图像生成</span>
              </li>
            </ul>

            <div className="mt-3.5 flex items-center justify-between gap-2 border-t border-line-soft pt-2.5">
              {!poolEnabled ? (
                <>
                  <div className="min-w-0 space-y-1 text-[11.5px]">
                    <span className="flex items-center gap-1.5 text-warn">
                      <span className="h-[7px] w-[7px] shrink-0 rounded-full bg-warn-solid" />
                      Codex 账号池路由未启用
                    </span>
                    <p className="text-fg-muted">
                      在 <code className="font-mono">config.yaml</code> 中设置 <code className="font-mono">account_pool.enabled: true</code>，保存后刷新状态。
                    </p>
                  </div>
                  {onRetryStatus && (
                    <Button variant="secondary" size="sm" disabled={busy} onClick={onRetryStatus}>
                      刷新状态
                    </Button>
                  )}
                </>
              ) : poolStatusError ? (
                <>
                  <span
                    className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-danger"
                    title={poolStatusError}
                  >
                    <span className="h-[7px] w-[7px] shrink-0 rounded-full bg-danger-solid" />
                    <span className="truncate">账号池状态读取失败</span>
                  </span>
                  {onRetryStatus ? (
                    <Button variant="secondary" size="sm" disabled={busy} onClick={onRetryStatus}>
                      重试
                    </Button>
                  ) : (
                    <Button variant="secondary" size="sm" disabled>
                      状态未知
                    </Button>
                  )}
                </>
              ) : poolCount > 0 ? (
                <>
                  <span className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-success">
                    <span className="h-[7px] w-[7px] shrink-0 rounded-full bg-success-solid" />
                    <span className="truncate">账号池已就绪（{poolCount} 个可用）</span>
                  </span>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={busy}
                    onClick={() => handleLaunch('attach-main')}
                  >
                    一键接入…
                  </Button>
                </>
              ) : (
                <>
                  <span className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-warn">
                    <span className="h-[7px] w-[7px] shrink-0 rounded-full bg-warn-solid" />
                    <span className="truncate">需先添加至少 1 个可用账号</span>
                  </span>
                  {onOpenAccountsTab ? (
                    <Button variant="secondary" size="sm" onClick={onOpenAccountsTab}>
                      去添加账号 →
                    </Button>
                  ) : (
                    <Button variant="secondary" size="sm" disabled>
                      账号池为空
                    </Button>
                  )}
                </>
              )}
            </div>
          </div>
        </div>
      </FormSection>

      {/* 2. 逃生舱：无 ChatGPT 账号或手动配置（默认折叠） */}
      <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
        <DisclosureRow
          title="无 ChatGPT 账号或手动配置（不修改本机文件）"
          controlledOpen={manualOpen}
          onToggle={(next) => onManualOpenChange?.(next)}
          meta={<span>纯 API Key · 自定义第三方配置 · 远程机器</span>}
        >
          <div className="space-y-3 border-t border-line-soft pt-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <SegmentedControl
                options={MANUAL_SNIPPET_VARIANTS}
                value={manualVariant}
                disabled={busy}
                onChange={(next) => onManualVariantChange?.(next)}
                ariaLabel="手动配置方案"
              />
              {manualVariant === 'entry-std' && onStartManualEntry && (
                <div className="flex flex-wrap items-center gap-2">
                  {hasLiveEntryUrl && (
                    <span className="tone-emerald rounded border px-1.5 text-[11px] leading-[18px]">
                      独立入口运行中 · 订阅直通
                    </span>
                  )}
                  <Button variant="secondary" size="sm" disabled={busy} loading={busy} onClick={onStartManualEntry}>
                    {!entryRunning
                      ? '仅启动独立入口获取地址'
                      : !entryIsSubscription
                        ? '切换为订阅直通并获取地址'
                        : hasLiveEntryUrl
                          ? '重新签发地址'
                          : '轮换并获取接入地址'}
                  </Button>
                </div>
              )}
            </div>

            {manualVariant === 'entry-std' && !entryRunning && (
              <p className="text-[11.5px] leading-relaxed text-warn">
                独立入口当前未运行，请先点击上方按钮启动。
              </p>
            )}

            {manualVariant === 'no-account' && (
              <p className="text-[11.5px] leading-relaxed text-fg-muted">
                不登录 ChatGPT 账号时，把 <code className="font-mono">requires_openai_auth = false</code> 写入配置即可通过 Sinuo 主端口使用账号池。
                {requireMainAuth
                  ? ' 当前已开启主端口访问鉴权，请将占位符替换为你的真实访问令牌。'
                  : ' 本机未开启主端口鉴权，保留占位值 "sinuo-local" 即可。'}
              </p>
            )}

            <div className="overflow-hidden rounded-lg border border-line bg-pane">
              <div className="flex items-center justify-between gap-2 border-b border-line-soft bg-surface-sub px-2.5 py-1.5 text-[11.5px] text-fg-muted">
                <span className="selectable truncate font-mono">
                  {resolvedPaths.isLegacyProfile && resolvedPaths.profileName
                    ? `${resolvedPaths.mainPath}（含 [profiles.${resolvedPaths.profileName}]）`
                    : resolvedPaths.hasProfileLayer && resolvedPaths.activePath !== resolvedPaths.mainPath
                      ? `${resolvedPaths.mainPath}（生效层 ${resolvedPaths.activePath}）`
                      : resolvedPaths.mainPath}
                </span>
                <Button
                  variant="secondary"
                  size="sm"
                  icon={Copy}
                  onClick={() => onCopy?.(`manual-${manualVariant}`, manualSnippet)}
                >
                  {copiedKey === `manual-${manualVariant}` ? '已复制' : '复制配置'}
                </Button>
              </div>
              <pre className="selectable m-0 overflow-x-auto px-3 py-2.5 font-mono text-[11.5px] leading-relaxed text-fg-body">
                {manualSnippet}
              </pre>
            </div>
          </div>
        </DisclosureRow>
      </div>

      {/* 3. 高级设置（独立入口监听地址，默认折叠） */}
      <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
        <DisclosureRow
          title="高级设置（独立入口监听地址）"
          controlledOpen={advOpen}
          onToggle={setAdvOpen}
          meta={<span className="font-mono">{listenAddr}</span>}
        >
          <div className="divide-y divide-line-soft border-t border-line-soft -mx-3.5 -mb-3">
            <FormRow label="独立入口监听地址" description="仅允许回环地址；默认 127.0.0.1:28088，端口冲突时可修改。">
              <input
                type="text"
                aria-label="独立入口监听主机"
                value={form.listenHost}
                disabled={busy || status?.state === 'running'}
                onChange={(event) => setForm((prev) => ({ ...prev, listenHost: event.target.value }))}
                className="desk-field w-28 font-mono"
              />
              <span className="text-xs text-fg-muted">:</span>
              <input
                type="number"
                aria-label="独立入口监听端口"
                min={1}
                max={65535}
                value={form.listenPort}
                disabled={busy || status?.state === 'running'}
                onChange={(event) => setForm((prev) => ({ ...prev, listenPort: event.target.value }))}
                className="desk-field w-20 text-right font-mono"
              />
            </FormRow>
          </div>
        </DisclosureRow>
      </div>

      <p className="flex items-center gap-1.5 px-1 text-[11.5px] text-fg-muted">
        <Shield size={13} className="shrink-0 text-accent-fg" />
        <span>所有自动写入仅使用本机回环地址并在写入前留存基线与快照，接入后可随时「解除接入」清除受管字段或通过「还原快照」整体回退。</span>
      </p>
    </div>
  );
};

export default CodexStandardAccessView;
