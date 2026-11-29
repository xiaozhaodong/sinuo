// ============================================
// CodexSubscriptionProxyCard - 统一的 Codex「客户端接入」单页
// 融合：条件中断警报 -> 本机 Codex 接入总览 -> 会话历史与快照 -> Codex 独立入口 -> 接入凭据与隐私
//
// 交互边界：
//   - 保存成功不等于启动成功：任何保存/启停后都独立读回运行态再下结论；
//   - 读取失败可重试；保存失败保留输入；revision 冲突只提示刷新，不自动覆盖；
//   - 运行中改监听地址必须先停用（输入框在此状态下禁用，不暗中重启）；
//   - 访问密钥明文只在本组件内存中短暂存在，仅初始化/轮换时出现过一次。
// ============================================

import { useCallback, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AlertCircle, ArrowRight, Cable, CheckCircle2, RefreshCw } from 'lucide-react';
import { Button, ErrorMessage, LoadingSpinner } from '@components/ui';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import { resolveErrorMessage } from '@utils/errors.js';
import useConfirm from '@hooks/useConfirm.js';
import {
  getCodexSubscriptionProxyConfig,
  getCodexSubscriptionProxyStatus,
  getPrivacySettings,
  isWailsEnvironment,
  normalizeCodexSubscriptionProxyStatus,
  rotateCodexSubscriptionProxyAccess,
  saveCodexSubscriptionProxyConfig,
  subscribeToEvent
} from '@utils/wailsApi.js';
import {
  SUBSCRIPTION_PROXY_MODE_HINTS,
  SUBSCRIPTION_PROXY_MODE_OPTIONS,
  buildCodexConfigSnippet,
  buildSubscriptionProxyAccessURL,
  buildSubscriptionProxyNotice,
  describePrivacyForSubscription,
  isListenLocked,
  isRevisionConflict,
  resolveSubscriptionProxyDisplayState,
  subscriptionProxyPrivacyWarning,
  subscriptionProxyStateMeta,
  validateSubscriptionProxyForm
} from './subscriptionProxyViewModel.js';
import { subscriptionProxyConfigInput } from './subscriptionProxyOperations.js';
import { describeClientAccessHero, shortenHomePath } from './codexAccessFormat.js';
import CodexAccessInfoSection from './CodexAccessInfoSection.jsx';
import CodexPrivacySection from './CodexPrivacySection.jsx';
import { useCodexClientAccess } from './CodexClientAccess.jsx';
import CodexHistorySection, {
  CodexHistoryLicenseFooter,
  UnfinishedBatchesCallout,
  useCodexHistoryState
} from './CodexHistorySection.jsx';

const TONE_CLASSES = {
  neutral: 'tone-slate',
  success: 'tone-emerald',
  warn: 'tone-amber',
  danger: 'tone-rose'
};

const NOTICE_CLASSES = {
  success: 'bg-success-soft text-success border-success-line',
  error: 'bg-danger-soft text-danger border-danger-line',
  info: 'bg-surface-sub text-fg-body border-line'
};

const DEFAULT_FORM = { mode: 'subscription', listenHost: '127.0.0.1', listenPort: '28088' };

const formFromConfig = (config) => ({
  mode: config?.mode || DEFAULT_FORM.mode,
  listenHost: config?.listenHost || DEFAULT_FORM.listenHost,
  listenPort: String(config?.listenPort ?? DEFAULT_FORM.listenPort)
});

const sameForm = (form, config) => form.mode === config.mode
  && form.listenHost === config.listenHost && Number(form.listenPort) === config.listenPort;

// 判断一次性接入地址是否还对应当前监听地址；只用于比对，不用于拼 URL。
const listenAddressKey = (config) => `${config?.listenHost ?? ''}:${config?.listenPort ?? ''}`;

const StateBadge = ({ config, status }) => {
  const meta = resolveSubscriptionProxyDisplayState({ config, status });
  return (
    <span className={`rounded border px-1.5 text-[11px] leading-[18px] ${TONE_CLASSES[meta.tone]}`}>
      {meta.label}
    </span>
  );
};

const StatusFact = ({ label, value, mono = false }) => (
  <div className="flex items-baseline gap-1.5">
    <span className="text-fg-muted">{label}</span>
    <span className={`font-medium tabular-nums text-fg-body ${mono ? 'font-mono' : ''}`}>{value}</span>
  </div>
);

const CodexSubscriptionProxyCard = ({ active = true, headerTarget = null, historyInvoke }) => {
  const clientAccess = useCodexClientAccess();
  const accessStatus = clientAccess?.status;
  const openAccess = clientAccess?.open;
  const historyState = useCodexHistoryState({
    ...(historyInvoke ? { invoke: historyInvoke } : {}),
    enabled: Boolean(historyInvoke) || isWailsEnvironment()
  });

  const [config, setConfig] = useState(null);
  const [status, setStatus] = useState(null);
  const { confirm, confirmDialog } = useConfirm();
  const [privacy, setPrivacy] = useState(null);
  const [form, setForm] = useState(DEFAULT_FORM);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [statusError, setStatusError] = useState('');
  const [privacyError, setPrivacyError] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState(null);
  // 一次性接入信息（明文密钥）只驻留在这里，不写 localStorage、不进日志。
  // secret 必须留着：普通保存不再回传明文，改监听地址后要用它重建接入地址。
  const [accessInfo, setAccessInfo] = useState(null);
  const [copiedKey, setCopiedKey] = useState('');

  // 运行态独立读取：保存成功不代表启动成功，结论只能来自这里。
  const refreshRuntime = useCallback(async () => {
    try {
      const nextStatus = await getCodexSubscriptionProxyStatus();
      setStatus(nextStatus);
      setStatusError('');
      return nextStatus;
    } catch (err) {
      setStatusError(resolveErrorMessage(err, '运行态读取失败'));
      return null;
    }
  }, []);

  // 隐私是补充信息：单独读取，失败只降级隐私区块，不隐藏代理控制能力。
  const loadPrivacy = useCallback(async () => {
    try {
      setPrivacy(await getPrivacySettings());
      setPrivacyError('');
    } catch (err) {
      setPrivacy(null);
      setPrivacyError(resolveErrorMessage(err, '隐私设置读取失败'));
    }
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    try {
      const nextConfig = await getCodexSubscriptionProxyConfig();
      setConfig(nextConfig);
      setForm(formFromConfig(nextConfig));
    } catch (err) {
      setLoadError(resolveErrorMessage(err, '加载 Codex 订阅代理配置失败'));
      setLoading(false);
      return;
    }
    setLoading(false);
    // 配置是必需项；运行态与隐私任一失败都不阻断其余控制。
    await Promise.all([refreshRuntime(), loadPrivacy()]);
  }, [refreshRuntime, loadPrivacy]);

  useEffect(() => {
    load();
  }, [load]);

  const handleRefreshAll = useCallback(async () => {
    await Promise.all([
      load(),
      clientAccess?.refresh?.(),
      historyState.refresh()
    ]);
  }, [clientAccess, historyState, load]);

  // 从托盘、请求页或统一 Sheet 执行的联动也会更新启用状态与会话归属。保留尚未保存的表单编辑。
  const accessRevision = accessStatus?.listener?.revision;
  const accessProvider = accessStatus?.currentProvider;
  const accessLastSwitch = accessStatus?.lastSwitch;
  const refreshHistory = historyState.refresh;
  const prevSyncMarkerRef = useRef('');
  useEffect(() => {
    const marker = `${accessProvider || ''}|${accessLastSwitch || ''}|${accessStatus?.canUndoRestore ? '1' : '0'}`;
    if (prevSyncMarkerRef.current && prevSyncMarkerRef.current !== marker) {
      void refreshHistory();
    }
    prevSyncMarkerRef.current = marker;
  }, [accessLastSwitch, accessProvider, accessStatus?.canUndoRestore, refreshHistory]);

  useEffect(() => {
    if (!config || !(accessRevision > config.revision) || busy) return undefined;
    let activeEffect = true;
    getCodexSubscriptionProxyConfig().then((next) => {
      if (!activeEffect) return;
      setConfig(next);
      setForm((previous) => (sameForm(previous, config) ? formFromConfig(next) : previous));
      void refreshRuntime();
    }).catch((err) => {
      if (activeEffect) setLoadError(resolveErrorMessage(err, 'Codex 客户端接入配置刷新失败'));
    });
    return () => { activeEffect = false; };
  }, [accessRevision, busy, config, refreshRuntime]);

  // 运行态摘要事件：只在本卡片没有自己的操作在飞时套用，
  // 避免和「保存后独立读回运行态」的结果互相覆盖。
  const busyRef = useRef(false);
  useEffect(() => {
    busyRef.current = busy;
  }, [busy]);

  useEffect(() => {
    if (!isWailsEnvironment()) return undefined;
    const unsubscribe = subscribeToEvent('codex-subscription-proxy:status', (payload) => {
      if (busyRef.current) return;
      setStatus(normalizeCodexSubscriptionProxyStatus(payload || {}));
      setStatusError('');
    });
    return () => {
      if (typeof unsubscribe === 'function') unsubscribe();
    };
  }, []);

  const applySaveResult = useCallback(async (result, intent, flags = {}) => {
    setConfig(result.config);
    setForm(formFromConfig(result.config));
    if (result.accessUrl) {
      // 初始化/轮换：以服务端返回的权威地址为准。
      setAccessInfo({
        secret: result.accessSecret,
        url: result.accessUrl,
        address: listenAddressKey(result.config)
      });
    }
    const nextStatus = await refreshRuntime();
    setNotice(result.runtimeError
      ? { type: 'error', text: `新接入地址已生成，请保存。监听未能应用当前设置。${result.runtimeError}` }
      : buildSubscriptionProxyNotice({ intent, config: result.config, status: nextStatus, ...flags }));
  }, [refreshRuntime]);

  // 普通保存不回传明文，但监听地址可能已变：用内存中的密钥按新地址重建，
  // 否则复制出来的仍是旧端口。只在地址确实变化时重建，不覆盖服务端权威地址。
  useEffect(() => {
    if (!accessInfo?.secret || !config) return;
    const address = listenAddressKey(config);
    if (accessInfo.address === address) return;
    setAccessInfo({
      secret: accessInfo.secret,
      url: buildSubscriptionProxyAccessURL(config, accessInfo.secret),
      address
    });
  }, [accessInfo, config]);

  const runAction = useCallback(async (action, intent, flags) => {
    setBusy(true);
    setNotice(null);
    try {
      const result = await action();
      await applySaveResult(result, intent, flags);
    } catch (err) {
      const message = resolveErrorMessage(err, '操作失败');
      setNotice({
        type: 'error',
        text: isRevisionConflict(message) ? `${message}（请先刷新配置，不会自动覆盖）` : message,
        action: isRevisionConflict(message) ? 'refresh' : ''
      });
    } finally {
      setBusy(false);
    }
  }, [applySaveResult]);

  const formDirty = config !== null && !sameForm(form, config);

  const handleToggleEnabled = useCallback(() => {
    if (!config || busy || !openAccess) return;
    const nextEnabled = !config.enabled;
    if (!config.initialized) {
      const validationError = validateSubscriptionProxyForm(form);
      if (validationError) {
        setNotice({ type: 'error', text: validationError });
        return;
      }
      openAccess({
        operation: 'enable',
        revision: config.revision,
        settings: subscriptionProxyConfigInput({
          ...config,
          ...form,
          listenPort: Number(form.listenPort),
          enabled: true
        })
      });
      return;
    }
    // 启停只切换启用意图，不代提交表单；有未保存改动时先保存，避免编辑被静默丢弃。
    if (formDirty) {
      setNotice({ type: 'error', text: '有未保存的模式或监听地址改动，请先保存配置再启停。' });
      return;
    }
    openAccess({ operation: nextEnabled ? 'enable' : 'disable', revision: config.revision });
  }, [config, busy, form, formDirty, openAccess]);

  const handleSave = useCallback(() => {
    if (!config || busy) return;
    const validationError = validateSubscriptionProxyForm(form);
    if (validationError) {
      setNotice({ type: 'error', text: validationError });
      return;
    }
    const current = config;
    const nextInput = subscriptionProxyConfigInput({
      ...current,
      mode: form.mode,
      listenHost: form.listenHost,
      listenPort: Number(form.listenPort)
    });
    runAction(
      () => saveCodexSubscriptionProxyConfig(nextInput, current.revision),
      'save',
      {
        modeChanged: current.mode !== form.mode,
        listenChanged: current.listenHost !== form.listenHost || current.listenPort !== Number(form.listenPort)
      }
    );
  }, [config, busy, form, runAction]);

  const handleRotate = useCallback(async () => {
    if (!config || busy) return;
    const ok = await confirm({
      title: '轮换接入地址',
      message: '轮换后旧接入地址立即失效，已配置该地址的 Codex 需要重新填写新地址。确定轮换吗？',
      confirmText: '确认轮换',
      danger: true
    });
    if (!ok) return;
    const current = config;
    runAction(() => rotateCodexSubscriptionProxyAccess(current.revision), 'rotate');
  }, [config, busy, confirm, runAction]);

  const handleCopy = useCallback(async (key, text) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey(''), 2000);
    } catch {
      setNotice({ type: 'error', text: '复制失败，请手动选中复制。' });
    }
  }, []);

  const toolbarPortal = headerTarget && active && createPortal(
    <ToolbarButton
      icon={RefreshCw}
      title="刷新接入与同步状态"
      disabled={busy || historyState.loading}
      loading={loading || historyState.loading}
      onClick={handleRefreshAll}
    />,
    headerTarget
  );

  if (loadError) {
    return (
      <>
        {toolbarPortal}
        <div className="mt-5">
          <ErrorMessage
            title="Codex 客户端接入配置读取失败"
            message={loadError}
            onRetry={load}
          />
        </div>
      </>
    );
  }

  if (loading) {
    return (
      <>
        {toolbarPortal}
        <div className="mt-10">
          <LoadingSpinner text="加载 Codex 客户端接入..." />
        </div>
      </>
    );
  }

  const listenLocked = isListenLocked(status);
  const privacyInfo = describePrivacyForSubscription(privacy);
  const privacyWarning = subscriptionProxyPrivacyWarning(privacy);
  const modeHint = SUBSCRIPTION_PROXY_MODE_HINTS[form.mode] || '';
  const statusRunning = status?.state === 'running';
  const configSnippet = accessInfo ? buildCodexConfigSnippet(accessInfo.url) : '';

  // Hero 拓扑状态推导（同时结合客户端 provider 与独立入口实际运行模式）
  const hero = describeClientAccessHero({ accessStatus, status, config });
  const configDisplayPath = shortenHomePath(
    accessStatus?.configPaths?.[0]
    || historyState.report?.discovery?.configPaths?.[0]
    || (accessStatus?.profile ? `~/.codex/${accessStatus.profile}.config.toml` : '~/.codex/config.toml')
  );
  const heroIconStyle = hero.tone === 'emerald'
    ? 'border-success-line bg-success-soft text-success'
    : hero.tone === 'indigo'
      ? 'border-accent-line bg-accent-soft text-accent-fg'
      : 'border-line bg-surface-sub text-fg-muted';

  return (
    <div>
      {toolbarPortal}

      {/* 条件置顶：仅有未完成同步批次时出现，不清空下方任何状态 */}
      <UnfinishedBatchesCallout
        unfinished={historyState.report?.unfinished || []}
        busy={historyState.loading}
        onInspect={(batch) => historyState.setSheetIntent({
          mode: 'inspect',
          batchId: batch.id,
          fromProvider: batch.fromProvider,
          targetProvider: batch.targetProvider
        })}
      />

      {statusError && (
        <div role="alert" className="mt-5 flex items-start gap-2 rounded-lg border border-warn-line bg-warn-soft px-3 py-2 text-xs text-warn">
          <AlertCircle size={14} className="mt-0.5 shrink-0" />
          <span className="min-w-0 flex-1">运行态读取失败：{statusError}</span>
          <Button variant="secondary" size="sm" icon={RefreshCw} onClick={refreshRuntime} disabled={busy}>
            重试
          </Button>
        </div>
      )}

      {status?.lastError && (
        <div role="alert" className="mt-5 flex items-start gap-2 rounded-lg border border-danger-line bg-danger-soft px-3 py-2 text-xs text-danger">
          <AlertCircle size={14} className="mt-0.5 shrink-0" />
          <span>最近一次运行错误：{status.lastError}</span>
        </div>
      )}

      {notice && (
        <div className={`mt-5 flex items-start gap-2 rounded-lg border px-3 py-2 text-xs ${NOTICE_CLASSES[notice.type] || NOTICE_CLASSES.info}`}>
          {notice.type === 'success'
            ? <CheckCircle2 size={14} className="mt-0.5 shrink-0" />
            : <AlertCircle size={14} className="mt-0.5 shrink-0" />}
          <span className="min-w-0 flex-1">{notice.text}</span>
          {notice.action === 'refresh' && (
            <Button variant="secondary" size="sm" icon={RefreshCw} onClick={load} disabled={busy}>
              刷新配置
            </Button>
          )}
        </div>
      )}

      {/* 1. 本机 Codex 接入总览（可视化当前链路 + 主切换入口 + 联动开关） */}
      <FormSection title="本机 Codex 接入" description="统一管理客户端配置、入口联动与路由方向">
        <div className="flex items-center gap-3.5 px-3.5 py-3.5">
          <div className={`grid h-9 w-9 shrink-0 place-items-center rounded-[9px] border ${heroIconStyle}`}>
            <Cable size={18} />
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[14px] font-semibold text-fg">{hero.title}</span>
              {hero.currentProvider && (
                <span className={`tone-${hero.tone} rounded border px-1.5 font-mono text-[11px] leading-[18px]`}>
                  {hero.currentProvider}
                </span>
              )}
              {accessStatus?.pending && (
                <span className="tone-amber rounded border px-1.5 text-[11px] leading-[18px]">有待办切换</span>
              )}
            </div>
            <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-fg-body">
              <span className="inline-flex items-center rounded border border-line bg-pane px-1.5 py-0.5 font-mono text-[11.5px] text-fg">
                {configDisplayPath}
              </span>
              <ArrowRight size={12} className="shrink-0 text-fg-subtle" />
              <span className="inline-flex items-center gap-1.5 rounded border border-line bg-pane px-1.5 py-0.5 text-[11.5px] text-fg">
                <span className={`h-[7px] w-[7px] shrink-0 rounded-full ${hero.targetEndpointActive ? 'bg-success-solid' : 'bg-fg-subtle'}`} />
                <span className="font-mono">{hero.targetEndpointText}</span>
              </span>
            </div>
          </div>
          <div className="shrink-0">
            <Button variant="primary" size="sm" disabled={busy || !openAccess} onClick={() => openAccess()}>
              {accessStatus?.pending ? '处理待办…' : accessStatus?.managed ? '切换接入…' : '首次接入…'}
            </Button>
          </div>
        </div>

        <FormRow
          label="启停独立入口时联动切换 Codex 客户端"
          description="开启后，从本页、请求页或托盘启停独立入口时，自动切换配置并对齐本地会话历史。"
        >
          <Switch
            checked={accessStatus?.linked !== false}
            label="启停独立入口时联动切换 Codex 客户端"
            disabled={!accessStatus || busy || clientAccess.savingPreference}
            onChange={() => clientAccess.setLinked(!accessStatus.linked)}
          />
        </FormRow>

        {clientAccess?.error && (
          <FormRow label={<span role="alert" className="text-danger">{clientAccess.error}</span>}>
            <Button size="sm" variant="secondary" disabled={busy} onClick={clientAccess.refresh}>重试</Button>
          </FormRow>
        )}
      </FormSection>

      {/* 2. 会话历史与快照（融合手动同步、会话库折叠勾选与统一快照还原） */}
      <CodexHistorySection historyState={historyState} active={active} />

      {/* 3. Codex 独立入口配置 */}
      <FormSection
        title="Codex 独立入口"
        description="配置独立端口运行态与监听参数；日常模式切换也可在请求追踪页完成"
        actions={<StateBadge config={config} status={status} />}
      >
        <FormBlock>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
            <StatusFact label="运行态" value={subscriptionProxyStateMeta(status?.state).label} />
            <StatusFact label="监听" value={status?.listenAddr || '未监听'} mono />
            <StatusFact label="在途请求" value={status?.activeRequests ?? 0} />
            <StatusFact label="底层 WS 连接数" value={status?.activeWebSockets ?? 0} />
            <StatusFact label="访问密钥" value={config?.accessConfigured ? '已配置' : '未配置'} />
          </div>
        </FormBlock>
        <FormRow
          label="启用独立入口"
          description={config?.initialized
            ? (accessStatus?.linked !== false
                ? '联动已开启：拨动开关将打开预览，同步切换本机 Codex 配置与会话。'
                : '联动已关闭：仅启停 Sinuo 独立入口，不修改本机 Codex 配置与会话。')
            : '首次启用时会初始化入口并生成一次性接入密钥。'}
        >
          <Switch
            checked={config?.enabled === true}
            label="启用 Codex 独立入口"
            disabled={busy || !openAccess}
            onChange={handleToggleEnabled}
          />
        </FormRow>
        <FormRow label="入口模式" description={`仅控制精确匹配的 Responses 请求。${modeHint}`}>
          <SegmentedControl
            options={SUBSCRIPTION_PROXY_MODE_OPTIONS}
            value={form.mode}
            disabled={busy}
            onChange={(mode) => setForm((prev) => ({ ...prev, mode }))}
            ariaLabel="Codex 客户端接入模式"
          />
        </FormRow>
        <FormRow label="监听地址" description="仅允许回环地址；运行中需先停用再修改，不会暗中重启。">
          <input
            type="text"
            aria-label="监听主机"
            value={form.listenHost}
            disabled={busy || listenLocked}
            onChange={(event) => setForm((prev) => ({ ...prev, listenHost: event.target.value }))}
            className="desk-field w-28 font-mono"
          />
          <span className="text-xs text-fg-muted">:</span>
          <input
            type="number"
            aria-label="监听端口"
            min={1}
            max={65535}
            value={form.listenPort}
            disabled={busy || listenLocked}
            onChange={(event) => setForm((prev) => ({ ...prev, listenPort: event.target.value }))}
            className="desk-field w-20 text-right font-mono"
          />
        </FormRow>
      </FormSection>
      {listenLocked && (
        <p className="mx-1 mt-1.5 text-xs text-warn">入口正在运行：修改监听地址前请先停用，不会自动重启。</p>
      )}

      <div className="mx-1 mt-3 flex items-center gap-3">
        <Button variant="primary" size="sm" onClick={handleSave} disabled={busy} loading={busy}>
          {config?.initialized ? '保存配置' : '初始化并保存'}
        </Button>
        <span className="text-[11.5px] text-fg-muted">
          {formDirty ? '有未保存的模式或监听地址改动。' : ''}
          保存成功不代表已经监听，实际运行态以本页为准。
        </span>
      </div>

      {/* 4. 接入凭据与隐私 */}
      <CodexAccessInfoSection
        accessInfo={accessInfo}
        config={config}
        configSnippet={configSnippet}
        copiedKey={copiedKey}
        busy={busy}
        onRotate={handleRotate}
        onCopy={handleCopy}
        onHide={() => setAccessInfo(null)}
      />
      <CodexPrivacySection
        privacyError={privacyError}
        privacyInfo={privacyInfo}
        privacyWarning={privacyWarning}
        busy={busy}
        onRetry={loadPrivacy}
      />

      {statusRunning && (status?.activeWebSockets ?? 0) > 0 && (
        <p className="mx-1 mt-3 text-[11.5px] text-fg-muted">
          当前底层 WS 连接数为 {status.activeWebSockets}（包含上下游两侧）。已有对话继续沿用连接建立时的模式；Codex 可能跨轮复用 WS，切换后通常需新建对话才会按新模式连接。
        </p>
      )}

      <CodexHistoryLicenseFooter notice={historyState.report?.notice || ''} />
      {confirmDialog}
    </div>
  );
};

export default CodexSubscriptionProxyCard;
