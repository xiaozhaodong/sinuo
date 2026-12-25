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
import { AlertCircle, Cable, CheckCircle2, RefreshCw } from 'lucide-react';
import { Button, ErrorMessage, LoadingSpinner } from '@components/ui';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import ClientAccessTopology from '../desktop/ClientAccessTopology.jsx';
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
import { describeClientAccessExit, describeClientAccessHero, shortenHomePath } from './codexAccessFormat.js';
import CodexAccessInfoSection from './CodexAccessInfoSection.jsx';
import CodexPrivacySection from './CodexPrivacySection.jsx';
import CodexStandardAccessView from './CodexStandardAccessView.jsx';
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

const extractAccessSecret = (accessUrl = '') => {
  const match = String(accessUrl).match(/\/subscription\/([^/]+)\/backend-api\/codex$/);
  return match ? match[1] : '';
};

const CodexSubscriptionProxyCard = ({
  active = true,
  headerTarget = null,
  historyInvoke,
  onOpenAccountsTab = null,
  onStandardViewChange = null
}) => {
  const clientAccess = useCodexClientAccess();
  const accessStatus = clientAccess?.status;
  const openAccess = clientAccess?.open;
  const historyEnabled = Boolean(historyInvoke) || isWailsEnvironment();
  const historyState = useCodexHistoryState({
    ...(historyInvoke ? { invoke: historyInvoke } : {}),
    enabled: historyEnabled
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
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [manualVariant, setManualVariant] = useState('no-account');
  const prevActiveRef = useRef(active);
  const [awaitingActiveHistory, setAwaitingActiveHistory] = useState(false);
  const activeRefreshSeqRef = useRef(0);
  const latestStatusEventRef = useRef(null);
  const operationRef = useRef(null);

  // 运行态独立读取：保存成功不代表启动成功，结论只能来自这里。
  const refreshRuntime = useCallback(async () => {
    const eventAtStart = latestStatusEventRef.current;
    try {
      const nextStatus = await getCodexSubscriptionProxyStatus();
      const event = latestStatusEventRef.current;
      if (event === eventAtStart || event.revision <= nextStatus.revision) {
        setStatus(nextStatus);
        setStatusError('');
      }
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

  const refreshHistory = historyState.refresh;

  // 从「账号池」等页签切回「客户端接入」时主动刷新状态与历史盘点；历史刷新在途期间暂不放行旧标准单屏，避免旧报告误导操作。
  useEffect(() => {
    if (active && !prevActiveRef.current) {
      void clientAccess?.refresh?.();
      if (historyEnabled) {
        const seq = ++activeRefreshSeqRef.current;
        setAwaitingActiveHistory(true);
        Promise.resolve(refreshHistory()).finally(() => {
          if (activeRefreshSeqRef.current === seq) {
            setAwaitingActiveHistory(false);
          }
        });
      }
    }
    prevActiveRef.current = active;
  }, [active, clientAccess, historyEnabled, refreshHistory]);

  // 接入完成后重置高级视图开关，确保日后解除接入时能自然回到标准接入单屏。
  useEffect(() => {
    if (accessStatus?.managed && showAdvanced) {
      setShowAdvanced(false);
    }
  }, [accessStatus?.managed, showAdvanced]);

  const historyPendingInitial = historyEnabled && (awaitingActiveHistory || (!historyState.report && !historyState.error));
  const historyReady = !historyEnabled || (!awaitingActiveHistory && Boolean(historyState.report) && !historyState.error);
  const hasUnfinished = (historyState.report?.unfinished?.length || 0) > 0;
  const canShowStandardView = Boolean(
    clientAccess
    && accessStatus
    && !accessStatus.managed
    && !accessStatus.pending
    && !accessStatus.canUndoRestore
    && historyReady
    && !hasUnfinished
  );
  const showingStandard = !loadError
    && !loading
    && !historyPendingInitial
    && canShowStandardView
    && !showAdvanced;

  useEffect(() => {
    onStandardViewChange?.(showingStandard);
  }, [onStandardViewChange, showingStandard]);

  // 从托盘、请求页或统一 Sheet 执行的联动也会更新启用状态与会话归属。保留尚未保存的表单编辑。
  const accessRevision = accessStatus?.listener?.revision;
  const statusRevision = Number(status?.revision || 0);
  const accessUninitialized = Boolean(accessStatus?.listener && accessStatus.listener.initialized === false);
  const statusUninitialized = Boolean(status && (status.state === 'uninitialized' || status.initialized === false));
  const accessProvider = accessStatus?.currentProvider;
  const accessLastSwitch = accessStatus?.lastSwitch;
  const prevSyncMarkerRef = useRef('');
  const lastReloadSignalRef = useRef('');
  useEffect(() => {
    const marker = `${accessProvider || ''}|${accessLastSwitch || ''}|${accessStatus?.canUndoRestore ? '1' : '0'}`;
    if (prevSyncMarkerRef.current && prevSyncMarkerRef.current !== marker) {
      void refreshHistory();
    }
    prevSyncMarkerRef.current = marker;
  }, [accessLastSwitch, accessProvider, accessStatus?.canUndoRestore, refreshHistory]);

  useEffect(() => {
    if (!config || busy) return undefined;
    const configRev = Number(config.revision || 0);
    const liveRev = Number(accessRevision || 0);
    const eventRev = statusRevision;
    const preSaveRev = Number(accessInfo?.previousRevision || 0);
    const matchesConfigOrPreSave = (rev) => !rev || rev === configRev || (preSaveRev > 0 && rev === preSaveRev);
    const stoppedWithoutRev = status?.state === 'stopped' && eventRev === 0 && Boolean(config.initialized);
    const needsReload = !matchesConfigOrPreSave(eventRev)
      || !matchesConfigOrPreSave(liveRev)
      || (config.initialized && (accessUninitialized || statusUninitialized))
      || (!config.initialized && (eventRev > 0 || liveRev > 0))
      || stoppedWithoutRev;
    if (!needsReload) {
      lastReloadSignalRef.current = '';
      return undefined;
    }
    const signal = `${eventRev}|${liveRev}|${accessUninitialized ? 1 : 0}|${statusUninitialized ? 1 : 0}|${stoppedWithoutRev ? 1 : 0}|${status?.state || ''}`;
    if (lastReloadSignalRef.current === signal) return undefined;
    lastReloadSignalRef.current = signal;
    let activeEffect = true;
    getCodexSubscriptionProxyConfig().then((next) => {
      if (!activeEffect) return;
      setConfig(next);
      setForm((previous) => (sameForm(previous, config) ? formFromConfig(next) : previous));
      void refreshRuntime();
      void clientAccess?.refresh?.();
    }).catch((err) => {
      if (activeEffect) setLoadError(resolveErrorMessage(err, 'Codex 客户端接入配置刷新失败'));
    });
    return () => { activeEffect = false; };
  }, [
    accessInfo?.previousRevision,
    accessRevision,
    accessUninitialized,
    busy,
    clientAccess,
    config,
    refreshRuntime,
    status?.state,
    statusRevision,
    statusUninitialized
  ]);

  // 操作期间暂存运行态事件，等一次性签发与两次回读都有结果后再核对版本。
  useEffect(() => {
    if (!isWailsEnvironment()) return undefined;
    const unsubscribe = subscribeToEvent('codex-subscription-proxy:status', (payload) => {
      const next = normalizeCodexSubscriptionProxyStatus(payload || {});
      latestStatusEventRef.current = next;
      const operation = operationRef.current;
      if (operation) {
        if (!operation.event || next.revision >= operation.event.revision) operation.event = next;
        return;
      }
      setStatus(next);
      setStatusError('');
    });
    return () => {
      if (typeof unsubscribe === 'function') unsubscribe();
    };
  }, []);

  const beginOperation = useCallback(() => {
    if (operationRef.current) return false;
    operationRef.current = { event: null };
    setBusy(true);
    setNotice(null);
    return true;
  }, []);

  const finishOperation = useCallback((...revisions) => {
    const event = operationRef.current?.event;
    operationRef.current = null;
    const latestReadback = Math.max(0, ...revisions.map((revision) => Number(revision || 0)));
    if (event && event.revision >= latestReadback) {
      setStatus(event);
      setStatusError('');
      setAccessInfo((current) => (current?.revision && event.revision > current.revision ? null : current));
    }
    setBusy(false);
  }, []);

  const applySaveResult = useCallback(async (result, intent, flags = {}) => {
    setConfig(result.config);
    setForm(formFromConfig(result.config));
    const nextRevision = Number(result.config?.revision || 0);
    if (result.accessUrl) {
      // 初始化/轮换：以服务端返回的权威地址与版本为准；记录操作前版本 previousRevision，
      // 防止随后并行刷新运行态与全局接入状态返回前的短暂旧版本号把刚签发的一次性地址误清掉。
      const prevRev = Number(flags.expectedRevision || 0);
      setAccessInfo({
        secret: result.accessSecret,
        url: result.accessUrl,
        address: listenAddressKey(result.config),
        revision: nextRevision,
        previousRevision: nextRevision > 0 && prevRev > 0 && nextRevision !== prevRev ? prevRev : 0
      });
    } else {
      setAccessInfo((prev) => {
        if (!prev?.secret) return prev;
        const prevRev = Number(prev.revision || 0);
        if (flags.expectedRevision && prevRev > 0 && prevRev !== Number(flags.expectedRevision)) {
          return null;
        }
        const address = listenAddressKey(result.config);
        return {
          secret: prev.secret,
          url: prev.address === address ? prev.url : buildSubscriptionProxyAccessURL(result.config, prev.secret),
          address,
          revision: nextRevision > 0 ? nextRevision : prevRev,
          previousRevision: nextRevision > 0 && prevRev > 0 && nextRevision !== prevRev ? prevRev : 0
        };
      });
    }
    const [nextStatus, nextAccess] = await Promise.all([
      refreshRuntime(),
      clientAccess?.refresh?.()
    ]);
    setNotice(result.runtimeError
      ? { type: 'error', text: `新接入地址已生成，请保存。监听未能应用当前设置。${result.runtimeError}` }
      : buildSubscriptionProxyNotice({ intent, config: result.config, status: nextStatus, ...flags }));
    return [nextRevision, nextStatus?.revision, nextAccess?.listener?.revision];
  }, [clientAccess, refreshRuntime]);

  // 若独立入口密钥已在卡片外被轮换、删除或重置重建，立即使内存中缓存的旧接入地址失效，防止继续展示或复制；
  // 同一凭据在普通保存递增版本后，允许尚未刷新完毕的全局 accessStatus 短暂停留在保存前版本 previousRevision，
  // 一旦全局状态同步到新版本即收紧回精确匹配。
  useEffect(() => {
    if (!accessInfo || busy) return;
    const knownRev = Number(accessInfo.revision || 0);
    const preSaveRev = Number(accessInfo.previousRevision || 0);
    const configRev = Number(config?.revision || 0);
    const liveRev = Number(accessRevision || 0);
    const eventRev = statusRevision;
    const matchesKnownOrPreSave = (rev) => !rev || rev === knownRev || (preSaveRev > 0 && rev === preSaveRev);
    if (
      (config && !config.initialized)
      || statusUninitialized
      || accessUninitialized
      || (knownRev > 0 && (
        (configRev > 0 && configRev !== knownRev)
        || !matchesKnownOrPreSave(liveRev)
        || !matchesKnownOrPreSave(eventRev)
      ))
    ) {
      setAccessInfo(null);
      return;
    }
    if (
      preSaveRev > 0
      && knownRev > 0
      && configRev === knownRev
      && (!liveRev || liveRev === knownRev)
      && (!eventRev || eventRev === knownRev)
    ) {
      setAccessInfo((prev) => (prev && prev.previousRevision ? { ...prev, previousRevision: 0 } : prev));
      return;
    }
    if (!accessInfo.secret || !config) return;
    const address = listenAddressKey(config);
    if (accessInfo.address === address) return;
    setAccessInfo({
      secret: accessInfo.secret,
      url: buildSubscriptionProxyAccessURL(config, accessInfo.secret),
      address,
      revision: knownRev || configRev,
      previousRevision: preSaveRev
    });
  }, [accessInfo, accessRevision, accessUninitialized, busy, config, statusRevision, statusUninitialized]);

  const runAction = useCallback(async (action, intent, flags) => {
    if (!beginOperation()) return;
    let revisions = [flags?.expectedRevision];
    try {
      const result = await action();
      revisions = await applySaveResult(result, intent, flags);
    } catch (err) {
      const message = resolveErrorMessage(err, '操作失败');
      setNotice({
        type: 'error',
        text: isRevisionConflict(message) ? `${message}（请先刷新配置，不会自动覆盖）` : message,
        action: isRevisionConflict(message) ? 'refresh' : ''
      });
    } finally {
      finishOperation(...revisions);
    }
  }, [applySaveResult, beginOperation, finishOperation]);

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
        expectedRevision: current.revision,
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
    runAction(() => rotateCodexSubscriptionProxyAccess(current.revision), 'rotate', {
      expectedRevision: current.revision
    });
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

  const handleLaunchStandard = useCallback(({ operation, profile = '', manualVariant: targetManual = 'no-account' }) => {
    if (!config || busy || !openAccess) return;
    const isEntry = operation === 'attach-subscription';
    const listenChanged = config.listenHost !== form.listenHost || config.listenPort !== Number(form.listenPort);
    const request = {
      operation,
      profile,
      standard: true,
      onOpenManualConfig: () => {
        setManualVariant(targetManual);
        setManualOpen(true);
      }
    };
    if (isEntry && (!config.initialized || listenChanged || config.mode !== 'subscription')) {
      const validationError = validateSubscriptionProxyForm(form);
      if (validationError) {
        setNotice({ type: 'error', text: validationError });
        return;
      }
      request.revision = config.revision;
      request.settings = subscriptionProxyConfigInput({
        ...config,
        mode: 'subscription',
        listenHost: form.listenHost,
        listenPort: Number(form.listenPort),
        enabled: true
      });
    }
    setNotice(null);
    openAccess(request);
  }, [busy, config, form, openAccess]);

  const handleStartManualEntry = useCallback(async () => {
    if (!config || busy || !clientAccess?.invoke) return;
    const validationError = validateSubscriptionProxyForm(form);
    if (validationError) {
      setNotice({ type: 'error', text: validationError });
      return;
    }
    if (config.initialized && status?.state === 'running') {
      const ok = await confirm({
        title: '重新签发手动接入地址',
        message: '将按「订阅直通」模式重新签发独立入口地址，旧接入地址将立即失效。确定继续吗？',
        confirmText: '确认重新签发',
        danger: true
      });
      if (!ok) return;
    }
    if (!beginOperation()) return;
    let revisions = [config.revision];
    try {
      const nextInput = subscriptionProxyConfigInput({
        ...config,
        mode: 'subscription',
        listenHost: form.listenHost,
        listenPort: Number(form.listenPort),
        enabled: true
      });
      const res = await clientAccess.invoke({
        action: 'startManualEntry',
        revision: config.revision,
        settings: nextInput
      });
      const [nextConfig, nextStatus, nextAccess] = await Promise.all([
        getCodexSubscriptionProxyConfig().catch(() => null),
        refreshRuntime(),
        clientAccess.refresh?.()
      ]);
      if (nextConfig) {
        setConfig(nextConfig);
        setForm(formFromConfig(nextConfig));
      }
      const issuedRevision = Number(res?.listener?.revision || 0);
      const observedRevision = Number(nextConfig?.revision || 0);
      revisions = [issuedRevision, observedRevision, nextStatus?.revision, nextAccess?.listener?.revision];
      if (res?.accessURL && (!issuedRevision || !observedRevision || observedRevision === issuedRevision)) {
        setAccessInfo({
          secret: extractAccessSecret(res.accessURL),
          url: res.accessURL,
          address: listenAddressKey({
            listenHost: res.listener?.listen_host || nextInput.listen_host,
            listenPort: res.listener?.listen_port || nextInput.listen_port
          }),
          revision: issuedRevision || observedRevision,
          previousRevision: 0
        });
      } else if (issuedRevision && observedRevision && observedRevision !== issuedRevision) {
        setAccessInfo(null);
      }
      setNotice({
        type: 'success',
        text: res?.message || '独立入口已按订阅直通模式启动并生成新接入地址。'
      });
    } catch (err) {
      const message = resolveErrorMessage(err, '启动独立入口失败');
      setNotice({
        type: 'error',
        text: isRevisionConflict(message) ? `${message}（请先刷新配置，不会自动覆盖）` : message,
        action: isRevisionConflict(message) ? 'refresh' : ''
      });
    } finally {
      finishOperation(...revisions);
    }
  }, [beginOperation, busy, clientAccess, config, confirm, finishOperation, form, refreshRuntime, status?.state]);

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

  if (loading || (historyPendingInitial && !showAdvanced && !accessStatus?.managed && !accessStatus?.pending && !accessStatus?.canUndoRestore)) {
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

  if (showingStandard) {
    return (
      <div>
        {toolbarPortal}
        {notice && (
          <div className={`mt-5 flex items-start gap-2 rounded-lg border px-3 py-2 text-xs ${NOTICE_CLASSES[notice.type] || NOTICE_CLASSES.info}`}>
            {notice.type === 'success'
              ? <CheckCircle2 size={14} className="mt-0.5 shrink-0" />
              : <AlertCircle size={14} className="mt-0.5 shrink-0" />}
            <span className="min-w-0 flex-1">{notice.text}</span>
            {notice.action === 'refresh' && (
              <Button variant="secondary" size="sm" icon={RefreshCw} onClick={handleRefreshAll} disabled={busy}>
                刷新配置
              </Button>
            )}
          </div>
        )}
        <CodexStandardAccessView
          config={config}
          status={status}
          accessStatus={accessStatus}
          form={form}
          setForm={setForm}
          busy={busy}
          accessInfo={accessInfo}
          copiedKey={copiedKey}
          onCopy={handleCopy}
          onStartManualEntry={handleStartManualEntry}
          onLaunchStandard={handleLaunchStandard}
          onOpenAccountsTab={onOpenAccountsTab}
          onRetryStatus={clientAccess?.refresh}
          onShowAdvanced={() => setShowAdvanced(true)}
          manualOpen={manualOpen}
          onManualOpenChange={setManualOpen}
          manualVariant={manualVariant}
          onManualVariantChange={setManualVariant}
        />
        {confirmDialog}
      </div>
    );
  }

  const entryFailed = hero.entry === 'dedicated' && status?.lastError && !statusRunning;
  const codexTopologyStages = [
    {
      key: 'client',
      title: '本机 Codex 配置',
      value: configDisplayPath,
      subtitle: accessStatus?.managed
        ? accessStatus.linked === false ? '配置已托管，启停联动已关闭' : '配置已托管，启停联动已开启'
        : '尚未由 Sinuo 接管',
      tone: accessStatus?.pending ? 'warn' : accessStatus?.managed ? 'ok' : 'neutral'
    },
    {
      key: 'entry',
      title: hero.entry === 'main' ? 'Sinuo 主端口' : hero.entry === 'dedicated' ? 'Sinuo 独立入口' : 'Sinuo 转发入口',
      value: hero.targetEndpointText,
      subtitle: entryFailed
        ? '独立入口启动异常'
        : hero.targetEndpointActive
          ? `隐私：${privacyInfo.label}`
          : hero.entry ? '请检查独立入口' : '等待接入指向',
      tone: entryFailed ? 'danger' : hero.targetEndpointActive ? 'active' : 'neutral'
    },
    { key: 'exit', ...describeClientAccessExit(hero) }
  ];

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
      <FormSection
        title="本机 Codex 接入"
        description="统一管理客户端配置、入口联动与路由方向"
        actions={canShowStandardView ? (
          <Button variant="ghost" size="sm" onClick={() => setShowAdvanced(false)}>
            ← 返回标准接入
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
                {hero.currentProvider && (
                  <span className={`tone-${hero.tone} rounded border px-1.5 font-mono text-[11px] leading-[18px]`}>
                    {hero.currentProvider}
                  </span>
                )}
                {accessStatus?.pending && (
                  <span className="tone-amber rounded border px-1.5 text-[11px] leading-[18px]">有待办切换</span>
                )}
              </div>
            </div>
            <div className="shrink-0">
              <Button variant="primary" size="sm" disabled={busy || !openAccess} onClick={() => openAccess()}>
                {accessStatus?.pending ? '处理待办…' : accessStatus?.managed ? '切换接入…' : '首次接入…'}
              </Button>
            </div>
          </div>

          <ClientAccessTopology stages={codexTopologyStages} />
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
