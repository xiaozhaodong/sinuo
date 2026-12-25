// Claude Code 客户端接入工作台：
//   1. 条件置顶待办/错误/重启提示（分来源展示，互不遮蔽）
//   2. 本机 Claude Code 接入总览（状态徽章 + 路径→目标链路 + 主操作）
//   3. 专用入口配置（启停、接入模式、监听端口）
//   4. 折叠手动配置（不修改本机文件，支持复制反馈）
// 所有写文件/启停变更均经 ClaudeCodeAccessSheet 结构化预览确认后提交。

import { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
  AlertCircle,
  AlertTriangle,
  Cable,
  Check,
  CheckCircle2,
  ChevronRight,
  Copy,
  RefreshCw,
  Shield,
  X
} from 'lucide-react';
import { Button, LoadingSpinner } from '@components/ui';
import { FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import { copyTextToClipboard } from '@pages/requests/components/clipboard.js';
import ClientAccessTopology from '../desktop/ClientAccessTopology.jsx';
import ClaudeCodeAccessSheet from './ClaudeCodeAccessSheet.jsx';
import useClaudeCodeEntry from './useClaudeCodeEntry.js';
import {
  buildClaudeCodeSettingsSnippet,
  buildClaudeCodeTrialCommand,
  CLAUDE_CODE_ENTRY_MODE_OPTIONS,
  describeClaudeClientAccessHero,
  describeClaudeClientUrl,
  describeClaudeCodeEntryMode,
  describeClaudeCodeEntryState,
  parseClaudeCodeEntryPort,
  resolveClaudeAccessActionMeta,
  resolveClaudeAccessPrimaryAction,
  shortenClaudePath
} from './claudeCodeEntryViewModel.js';

const HERO_ICON_STYLES = {
  emerald: 'border-success-line bg-success-soft text-success',
  indigo: 'border-accent-line bg-accent-soft text-accent-fg',
  amber: 'border-warn-line bg-warn-soft text-warn',
  rose: 'border-danger-line bg-danger-soft text-danger',
  slate: 'border-line bg-surface-sub text-fg-muted'
};

const CALLOUT_STYLES = {
  danger: { box: 'border-danger-line bg-danger-soft text-danger', Icon: AlertCircle },
  warn: { box: 'border-warn-line bg-warn-soft text-warn', Icon: AlertTriangle },
  success: { box: 'border-success-line bg-success-soft text-success', Icon: CheckCircle2 }
};

const StatusCallout = ({ tone = 'danger', title, children, actions = null, onDismiss = null, role }) => {
  const meta = CALLOUT_STYLES[tone] || CALLOUT_STYLES.danger;
  const Icon = meta.Icon;
  return (
    <div
      role={role || (tone === 'danger' ? 'alert' : tone === 'success' ? 'status' : undefined)}
      className={`selectable mt-4 flex items-start gap-2.5 rounded-[10px] border px-3 py-2.5 text-xs leading-relaxed ${meta.box}`}
    >
      <Icon size={15} className="mt-0.5 shrink-0" />
      <div className="min-w-0 flex-1">
        {title && <div className="mb-0.5 text-[12.5px] font-semibold">{title}</div>}
        <div className="whitespace-pre-line break-words">{children}</div>
        {actions && <div className="mt-2 flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      {onDismiss && (
        <button
          type="button"
          onClick={onDismiss}
          aria-label="关闭提示"
          className="shrink-0 rounded p-0.5 opacity-70 transition-opacity hover:opacity-100"
        >
          <X size={13} />
        </button>
      )}
    </div>
  );
};

const CopySnippetBlock = ({ title, subtitle, text, copied, onCopy }) => (
  <div className="overflow-hidden rounded-lg border border-line bg-pane">
    <div className="flex items-center justify-between gap-2 border-b border-line-soft bg-surface-sub px-2.5 py-1.5 text-[11.5px] text-fg-muted">
      <div className="flex min-w-0 items-center gap-2">
        <span className="shrink-0 font-medium text-fg-body">{title}</span>
        {subtitle && <span className="truncate font-mono text-[11px] text-fg-muted">{subtitle}</span>}
      </div>
      <Button
        variant="secondary"
        size="sm"
        icon={copied ? Check : Copy}
        onClick={onCopy}
      >
        {copied ? '已复制' : '复制'}
      </Button>
    </div>
    <pre className="selectable m-0 overflow-x-auto px-3 py-2.5 font-mono text-[11.5px] leading-relaxed text-fg-body">
      {text}
    </pre>
  </div>
);

const successMessageForAction = (action, result) => {
  if (result?.clientRestart) return 'Claude Code 地址已更新，请重启 Claude Code 使新配置生效。';
  switch (action) {
    case 'detach':
      return '已解除 Sinuo 对 Claude Code 用户设置的管理。';
    case 'undo':
      return '已撤回未完成的接入操作。';
    case 'resume':
      return '已完成待处理的接入操作。';
    case 'disable':
      return '已停用 Claude Code 专用入口。';
    case 'set_port':
      return result?.listenPort ? `监听端口已更新为 127.0.0.1:${result.listenPort}。` : '监听端口已更新。';
    default:
      return 'Claude Code 入口配置已更新。';
  }
};

const ClaudeCodeEntryCard = ({ active = true, headerTarget = null }) => {
  const { available, info, loading, busy, error, clearError, refresh, preview, save, setMode } = useClaudeCodeEntry();
  // 端口草稿只在用户编辑时存在；未编辑时直接显示已保存端口（含其他页面保存的新值）
  const [portDraft, setPortDraft] = useState(null);
  const [notice, setNotice] = useState('');
  const [sheet, setSheet] = useState(null);
  const [manualOpen, setManualOpen] = useState(false);
  const [copiedKey, setCopiedKey] = useState('');
  const copyTimerRef = useRef(null);
  const prevActiveRef = useRef(active);

  // 切回「客户端接入」页签时自动刷新，避免外部手动修改 settings.json 后页面展示陈旧地址
  useEffect(() => {
    if (active && !prevActiveRef.current) {
      void refresh();
    }
    prevActiveRef.current = active;
  }, [active, refresh]);

  useEffect(() => () => {
    if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
  }, []);

  const handleRefresh = useCallback(() => {
    setNotice('');
    clearError();
    void refresh();
  }, [clearError, refresh]);

  const handleCopy = useCallback(async (key, text, label) => {
    const copied = await copyTextToClipboard(text, label);
    if (!copied) return;
    setCopiedKey(key);
    if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    copyTimerRef.current = window.setTimeout(() => setCopiedKey(''), 2000);
  }, []);

  const openPreview = useCallback(async (patch) => {
    setNotice('');
    clearError();
    const actionMeta = resolveClaudeAccessActionMeta(patch.accessAction, info);
    const plan = await preview(patch);
    if (!plan) return null;

    // 无需用户确认也无阻断（例如停用状态下仅修改监听端口）时直接保存
    if (!plan.token && !plan.blocker) {
      const result = await save({ ...patch, previewToken: '' });
      if (result) {
        if (patch.accessAction === 'set_port') setPortDraft(null);
        setNotice(successMessageForAction(patch.accessAction, result));
      }
      return result;
    }

    setSheet({ patch, actionMeta, plan, loading: false, submitting: false });
    return null;
  }, [clearError, info, preview, save]);

  const closeSheet = useCallback(() => {
    if (sheet?.submitting) return;
    clearError();
    setSheet(null);
  }, [clearError, sheet?.submitting]);

  const recheckSheet = useCallback(async () => {
    if (!sheet || sheet.submitting) return;
    clearError();
    setSheet((prev) => (prev ? { ...prev, loading: true } : prev));
    const nextPlan = await preview(sheet.patch);
    setSheet((prev) => {
      if (!prev) return prev;
      if (!nextPlan) return { ...prev, loading: false };
      return { ...prev, plan: nextPlan, loading: false };
    });
  }, [clearError, preview, sheet]);

  const confirmSheet = useCallback(async () => {
    if (!sheet || sheet.submitting || !sheet.plan?.token) return;
    clearError();
    setSheet((prev) => (prev ? { ...prev, submitting: true } : prev));
    const result = await save({ ...sheet.patch, previewToken: sheet.plan.token });
    if (result) {
      if (sheet.patch.accessAction === 'set_port') setPortDraft(null);
      setSheet(null);
      setNotice(successMessageForAction(sheet.patch.accessAction, result));
      return;
    }
    setSheet((prev) => (prev ? { ...prev, submitting: false } : prev));
  }, [clearError, save, sheet]);

  const handleSwitchToEndpointInSheet = useCallback(async () => {
    if (!sheet || sheet.submitting) return;
    clearError();
    setSheet((prev) => (prev ? { ...prev, loading: true } : prev));
    const switched = await setMode('endpoint');
    if (!switched) {
      setSheet((prev) => (prev ? { ...prev, loading: false } : prev));
      return;
    }
    const nextPlan = await preview(sheet.patch);
    setSheet((prev) => {
      if (!prev) return prev;
      if (!nextPlan) return { ...prev, loading: false };
      return { ...prev, plan: nextPlan, loading: false };
    });
  }, [clearError, preview, setMode, sheet]);

  const toolbarPortal = available && headerTarget && active && createPortal(
    <ToolbarButton
      icon={RefreshCw}
      title="刷新 Claude Code 接入状态"
      disabled={busy}
      loading={loading}
      onClick={handleRefresh}
    />,
    headerTarget
  );

  if (!available) {
    return <p className="mt-5 text-center text-xs text-fg-subtle">仅桌面端可用。</p>;
  }

  if (loading && !info) {
    return (
      <>
        {toolbarPortal}
        <div className="mt-10">
          <LoadingSpinner text="加载 Claude Code 客户端接入…" />
        </div>
      </>
    );
  }

  const portInput = portDraft ?? String(info?.listenPort || '');
  const parsedPort = parseClaudeCodeEntryPort(portInput);
  const portDirty = Boolean(info) && portDraft !== null && String(info.listenPort) !== portDraft.trim();
  const state = describeClaudeCodeEntryState(info);
  const hero = describeClaudeClientAccessHero(info);
  const primaryAccessAction = resolveClaudeAccessPrimaryAction(info);
  const clientUrlView = describeClaudeClientUrl(info?.clientUrl, info?.clientError);
  const displayPath = shortenClaudePath(info?.clientPath);
  const controlsDisabled = busy || !info || info.clientPending;
  const heroIconStyle = HERO_ICON_STYLES[hero.tone] || HERO_ICON_STYLES.slate;
  const showRestartOrNotice = Boolean(notice || info?.clientRestart);

  const toggleEnabled = () => openPreview({ accessAction: info.enabled ? 'disable' : 'enable' });
  const savePort = () => {
    if (controlsDisabled || !portDirty || parsedPort === null) return;
    void openPreview({ accessAction: 'set_port', listenPort: parsedPort });
  };
  const handlePortKeyDown = (event) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      savePort();
    } else if (event.key === 'Escape') {
      event.preventDefault();
      setPortDraft(null);
    }
  };
  const handleModeChange = (mode) => {
    if (!info || mode === info.mode) return;
    setNotice('');
    clearError();
    void setMode(mode);
  };

  const enableRowDescription = info?.clientChanged
    ? '检测到用户设置已手动修改，启停前请先在上方解除接入（保留你修改后的地址）。'
    : info?.enabled
      ? '停用时，指向专用入口的 Claude Code 会经预览切回 Sinuo 当前主端口。'
      : '启用后监听专用端口，并引导把 Claude Code 指向该入口以支持订阅直通。';

  const claudeExitStage = info
    ? info.clientRoute === 'main'
      ? {
        key: 'exit',
        title: '第三方端点池',
        value: '按全局 / 模型路由调度',
        subtitle: '主端口转发 · 计入用量追踪',
        tone: 'active'
      }
      : info.clientRoute === 'dedicated'
        ? info.mode === 'endpoint'
          ? {
            key: 'exit',
            title: '第三方 Claude 端点池',
            value: '按全局 / 模型路由调度',
            subtitle: '可随时热切回订阅直通',
            tone: 'active'
          }
          : {
            key: 'exit',
            title: 'Claude 订阅直通',
            value: 'api.anthropic.com',
            subtitle: '透传 claude.ai 订阅凭据',
            tone: 'ok'
          }
        : {
          key: 'exit',
          title: info.clientError ? '出口未知' : info.clientManaged ? '入口不可用' : '未接入 Sinuo',
          value: info.clientError ? '配置读取异常' : '未指向运行中的 Sinuo 入口',
          subtitle: '请检查客户端地址与监听状态',
          tone: info.clientError ? 'danger' : info.clientManaged ? 'warn' : 'neutral'
        }
    : null;

  const entryFailed = info?.error && info.clientRoute !== 'main';
  const claudeTopologyStages = info ? [
    {
      key: 'client',
      title: '本机客户端配置',
      value: displayPath,
      valueTitle: info.clientPath || displayPath,
      subtitle: info.clientError ? '配置读取失败' : info.clientManaged ? 'ANTHROPIC_BASE_URL 已托管' : '未由 Sinuo 托管',
      tone: info.clientError ? 'danger' : info.clientManaged ? 'ok' : hero.targetActive ? 'active' : 'neutral'
    },
    {
      key: 'entry',
      title: info.clientRoute === 'main' ? 'Sinuo 主端口' : 'Sinuo 专用入口',
      value: hero.targetText,
      subtitle: entryFailed ? '入口启动失败' : hero.targetActive ? '客户端已指向此入口' : '等待接入指向',
      tone: entryFailed ? 'danger' : hero.targetActive ? 'active' : 'neutral'
    },
    claudeExitStage
  ] : [];

  return (
    <div>
      {toolbarPortal}

      {/* 1. 条件置顶提醒：待办 / 各类错误 / 成功重启提示（分来源独立展示，互不遮蔽） */}
      {info?.clientPending && (
        <StatusCallout
          tone="warn"
          title="有待完成的 Claude Code 接入操作"
          actions={(
            <>
              <Button size="sm" variant="primary" disabled={busy} onClick={() => openPreview({ accessAction: 'resume' })}>
                继续完成…
              </Button>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => openPreview({ accessAction: 'undo' })}>
                撤回改动…
              </Button>
            </>
          )}
        >
          上次配置写入或入口切换未能完整结束，入口启停、端口和模式切换已暂时锁定。请预览当前现场后选择「继续完成」或「撤回改动」。
        </StatusCallout>
      )}

      {!sheet && error && (
        <StatusCallout tone="danger" onDismiss={clearError}>
          {error}
        </StatusCallout>
      )}

      {info?.error && (
        <StatusCallout tone="danger" title="专用入口未能启动">
          {info.error}
        </StatusCallout>
      )}

      {info?.clientError && (
        <StatusCallout
          tone="danger"
          title="无法读取 Claude Code 用户设置"
          actions={(
            <Button size="sm" variant="secondary" icon={RefreshCw} disabled={busy} onClick={handleRefresh}>
              重新读取
            </Button>
          )}
        >
          {info.clientError}
          {info.clientPath ? `\n配置文件：${displayPath}` : ''}
        </StatusCallout>
      )}

      {showRestartOrNotice && (
        <StatusCallout
          tone="success"
          onDismiss={notice ? () => setNotice('') : null}
        >
          {notice || 'Claude Code 地址已更新，请重启 Claude Code 使新配置生效。'}
        </StatusCallout>
      )}

      {/* 2. 本机 Claude Code 接入总览（可视化当前链路 + 主操作入口 + settings.json 地址） */}
      {info && (
        <FormSection
          title="本机 Claude Code 接入"
          description={info.clientManaged
            ? 'Sinuo 管理用户设置里的 ANTHROPIC_BASE_URL，并保留接入前的原值'
            : '根据用户设置里的 ANTHROPIC_BASE_URL 显示当前接入地址'}
          actions={!headerTarget ? (
            <Button variant="secondary" size="sm" icon={RefreshCw} onClick={handleRefresh} disabled={busy}>
              刷新
            </Button>
          ) : null}
        >
          <div className="px-3.5 py-3.5">
            <div className="flex flex-wrap items-center gap-3.5">
              <div className={`grid h-9 w-9 shrink-0 place-items-center rounded-[9px] border ${heroIconStyle}`}>
                <Cable size={18} />
              </div>
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[14px] font-semibold text-fg">{hero.title}</span>
                  <span className={`tone-${hero.badge.tone} rounded border px-1.5 text-[11px] leading-[18px]`}>
                    {hero.badge.label}
                  </span>
                </div>
                {hero.hint && (
                  <p className="mt-1 text-[11.5px] leading-relaxed text-fg-muted">{hero.hint}</p>
                )}
              </div>

              {!info.clientPending && (
                <div className="flex shrink-0 items-center gap-2">
                  {primaryAccessAction && (
                    <Button
                      variant="primary"
                      size="sm"
                      disabled={busy}
                      onClick={() => openPreview({ accessAction: primaryAccessAction.action })}
                    >
                      {primaryAccessAction.label}
                    </Button>
                  )}
                  {info.clientManaged && (
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={busy || Boolean(info.clientError)}
                      onClick={() => openPreview({ accessAction: 'detach' })}
                    >
                      解除接入…
                    </Button>
                  )}
                </div>
              )}
            </div>

            <ClientAccessTopology stages={claudeTopologyStages} />
          </div>

          <FormRow
            label="当前配置地址"
            description={(
              <span className="break-all" title={info.clientPath}>
                <code className="font-mono">{displayPath}</code> · 鉴权检查基于该文件与 Sinuo 可见的环境变量
              </span>
            )}
          >
            {clientUrlView.isUrl ? (
              <code
                title={info.clientUrl}
                className="selectable max-w-[260px] truncate rounded border border-line bg-pane px-2 py-0.5 font-mono text-[11.5px] text-fg"
              >
                {clientUrlView.text}
              </code>
            ) : clientUrlView.tone === 'danger' ? (
              <span className="tone-rose rounded border px-1.5 text-[11px] leading-[18px]">{clientUrlView.text}</span>
            ) : clientUrlView.tone === 'warn' ? (
              <span className="tone-amber rounded border px-1.5 text-[11px] leading-[18px]">{clientUrlView.text}</span>
            ) : (
              <span className="text-xs text-fg-muted">{clientUrlView.text}</span>
            )}
          </FormRow>
        </FormSection>
      )}

      {/* 3. 专用入口设置 */}
      <FormSection
        title="专用入口"
        description="提供订阅直通与第三方端点热切换；日常切换也可在请求追踪页完成"
        actions={(
          <>
            {info?.running && info.listenPort > 0 && (
              <span className="font-mono text-[11.5px] text-fg-muted">127.0.0.1:{info.listenPort}</span>
            )}
            <span className={`${state.tone} rounded border px-1.5 text-[11px] leading-[18px]`}>{state.label}</span>
          </>
        )}
      >
        <FormRow label="启用专用入口" description={enableRowDescription}>
          <Switch
            checked={info?.enabled === true}
            disabled={controlsDisabled}
            onChange={toggleEnabled}
            label="启用 Claude Code 入口"
          />
        </FormRow>

        <FormRow
          label="接入模式"
          description={`${describeClaudeCodeEntryMode(info?.mode).hint} 切换后从下一条请求生效，无需重启 Claude Code。`}
        >
          <SegmentedControl
            options={CLAUDE_CODE_ENTRY_MODE_OPTIONS}
            value={info?.mode || 'subscription'}
            disabled={controlsDisabled}
            onChange={handleModeChange}
            ariaLabel="Claude Code 接入模式"
          />
        </FormRow>

        <FormRow
          label="监听端口"
          description="固定回环地址；写入 Claude Code 配置后不会自动更换，端口冲突时请手动修改。"
        >
          <span className="font-mono text-xs text-fg-muted">127.0.0.1 :</span>
          <input
            aria-label="Claude Code 入口端口"
            aria-invalid={portDirty && parsedPort === null}
            value={portInput}
            onChange={(event) => setPortDraft(event.target.value)}
            onKeyDown={handlePortKeyDown}
            disabled={controlsDisabled}
            inputMode="numeric"
            className="desk-field w-20 text-right font-mono"
          />
          <Button
            size="sm"
            variant="secondary"
            onClick={savePort}
            disabled={controlsDisabled || !portDirty || parsedPort === null}
          >
            保存
          </Button>
        </FormRow>
      </FormSection>
      {portDirty && parsedPort === null && (
        <p className="mx-1 mt-1.5 text-xs text-danger">端口必须是 1-65535 的整数</p>
      )}

      {/* 4. 逃生舱：手动配置（不修改本机文件，默认折叠） */}
      {info && !info.clientPending && info.baseUrl && (
        <div className="mt-5 overflow-hidden rounded-[10px] border border-line bg-surface">
          <button
            type="button"
            onClick={() => setManualOpen((prev) => !prev)}
            aria-expanded={manualOpen}
            className="flex w-full items-center gap-2 px-3.5 py-2.5 text-left text-[12.5px] transition-colors hover:bg-surface-sub"
          >
            <ChevronRight
              size={14}
              className={`shrink-0 text-fg-muted transition-transform duration-150 ${manualOpen ? 'rotate-90' : ''}`}
            />
            <span className="font-medium text-fg">手动配置（不修改本机文件）</span>
            <span className="ml-auto flex shrink-0 items-center gap-1.5 text-[11.5px] text-fg-muted">
              用户设置片段 · 临时终端试用
            </span>
          </button>

          {manualOpen && (
            <div className="space-y-3 border-t border-line-soft px-3.5 py-3 text-xs text-fg-body">
              {!info.running && (
                <p className="text-[11.5px] leading-relaxed text-warn">
                  专用入口当前未运行；手动配置以下地址前请先启用专用入口。
                </p>
              )}
              <CopySnippetBlock
                title="用户设置片段"
                subtitle={displayPath}
                text={buildClaudeCodeSettingsSnippet(info.baseUrl)}
                copied={copiedKey === 'settings'}
                onCopy={() => handleCopy('settings', buildClaudeCodeSettingsSnippet(info.baseUrl), '用户设置片段')}
              />
              <CopySnippetBlock
                title="另开终端试用"
                subtitle="仅对本次进程生效"
                text={buildClaudeCodeTrialCommand(info.baseUrl)}
                copied={copiedKey === 'trial'}
                onCopy={() => handleCopy('trial', buildClaudeCodeTrialCommand(info.baseUrl), '试用命令')}
              />
            </div>
          )}
        </div>
      )}

      {info && (
        <p className="mt-3 flex items-center gap-1.5 px-1 text-[11.5px] text-fg-muted">
          <Shield size={13} className="shrink-0 text-accent-fg" />
          <span>所有自动写入仅使用本机回环地址并单字段原子更新，解除接入时可自动恢复首次接入前的原地址。</span>
        </p>
      )}

      <ClaudeCodeAccessSheet
        open={Boolean(sheet)}
        title={sheet?.actionMeta?.title}
        confirmText={sheet?.actionMeta?.confirmText}
        danger={Boolean(sheet?.actionMeta?.danger)}
        plan={sheet?.plan || null}
        loading={Boolean(sheet?.loading)}
        submitting={Boolean(sheet?.submitting)}
        error={sheet ? error : ''}
        onConfirm={confirmSheet}
        onRecheck={recheckSheet}
        onSwitchToEndpoint={handleSwitchToEndpointInSheet}
        onClose={closeSheet}
      />
    </div>
  );
};

export default ClaudeCodeEntryCard;
