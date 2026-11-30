import { ArrowRight } from 'lucide-react';
import { MANAGED_PROVIDER, isManagedProvider } from './codexAccessFormat.js';
import { BackupDisclosure, Callout, ExclusionsBlock, KpiGrid, StorePickerCard, StoresLogsDisclosure, TomlDiffDisclosure } from './HistoryReport.jsx';
import { subscriptionProxyStateMeta } from './subscriptionProxyViewModel.js';
import { HeadGrowthRiskCard, StandardConflictBlock } from './StandardAccessSheetBlocks.jsx';

export function CodexClientAccessSheetPreview({ intent, sheet, view, resolvedMainConfigPath }) {
  const {
    operation, report, selected, adopt, setAdopt, correctURL, setCorrectURL, accessSecret,
    setAccessSecret, mainToken, setMainToken, confirmGrowth, setConfirmGrowth, busy, toggleStore,
    close
  } = sheet;
  const {
    state, isPreview, picker, listenerOnly, standardConflicts, isStandardConflict, hasIssues,
    askAdopt, askURL, isBlockedLogs, isFreshEnv, growthSummary
  } = view;
  // 构建 3 列 KPI 摘要（预览就绪 / 运行中）
  const buildPreviewKpis = () => {
    const listener = report?.listener;
    const switches = ['enable', 'disable', 'attach-main', 'attach-subscription'].includes(operation);
    const targetEnabled = ['enable', 'attach-subscription'].includes(operation);
    const listenerLabel = listener?.state === 'inconsistent'
      ? '状态不一致'
      : subscriptionProxyStateMeta(listener?.state).label;
    const listenerSub = [
      listener?.listenAddr || '未监听',
      `在途请求 ${listener?.activeRequests ?? 0}`,
      `WS ${listener?.activeWebSockets ?? 0}`,
      ...(listener?.clients?.length ? [listener.clients.join('、')] : [])
    ].join(' · ');

    const diffCount = (report?.diff || []).length;
    const cfgFileCount = [...new Set([
      ...(report?.configPaths || []),
      ...(report?.history?.discovery?.configPaths || []),
      ...(report?.diff || []).map((d) => d.file)
    ].filter(Boolean))].length;

    const history = report?.history;
    const totalPending = (history?.stores || []).reduce((sum, s) => sum + Number(s.expected || 0), 0);
    const totalActive = (history?.stores || []).reduce((sum, s) => sum + Number(s.active || 0), 0);
    const totalArchived = (history?.stores || []).reduce((sum, s) => sum + Number(s.archived || 0), 0);

    const kpis = [
      {
        label: '独立入口监听',
        value: switches ? (
          <>
            <span>{listenerLabel}</span>
            <ArrowRight size={13} className="text-fg-subtle" />
            <span className={targetEnabled ? 'text-success' : 'text-fg-muted'}>{targetEnabled ? '启用' : '停用'}</span>
          </>
        ) : (
          <span>{listenerLabel}（不变）</span>
        ),
        sub: listenerSub
      }
    ];

    if (!listenerOnly) {
      kpis.push({
        label: '客户端配置',
        value: `${cfgFileCount || 1} 份文件 · ${diffCount} 处改动`,
        sub: report?.target ? `目标 provider ${report.target}${report.profile ? ` · Profile ${report.profile}` : ''}` : '仅校准配置'
      });
      if (history && !['detach', 'maintain'].includes(operation)) {
        kpis.push({
          label: '本地会话同步',
          value: `${Number(history.unique || 0).toLocaleString()} 个线程`,
          sub: `活动 ${totalActive} · 归档 ${totalArchived} · 待迁 ${totalPending} · 排除 ${history.excludedIds || 0}`
        });
      }
    }
    return kpis;
  };

  return isStandardConflict ? (
    <StandardConflictBlock
      conflicts={standardConflicts}
      configPath={resolvedMainConfigPath}
      onOpenManual={intent.onOpenManualConfig ? () => {
        const openManual = intent.onOpenManualConfig;
        void close().then(() => openManual());
      } : null}
    />
  ) : (
    <>
      {/* Codex 运行中警告 */}
      {isPreview && report.running && (
        <Callout
          tone="warn"
          title="检测到 Codex 正在占用会话库"
        >
          {report.running}
          {'\n'}为防止写坏 SQLite 与日志，不能在运行中同步会话。
          {report.canDefer && isManagedProvider(report.target) && '\n提示：如先停用，仍指向独立入口的 Codex 可能暂时无法请求。'}
        </Callout>
      )}

      {/* 日志阻断 */}
      {isBlockedLogs && <ExclusionsBlock report={report.history} />}

      {/* 配置冲突或阻断问题 */}
      {report.issues?.length > 0 && !isBlockedLogs && (
        <Callout tone={askAdopt || askURL || report.needsSecret || report.needsMainToken ? 'warn' : 'danger'} title="执行前需先核对以下问题">
          <ul className="list-disc space-y-0.5 pl-4">
            {report.issues.map((issue, idx) => <li key={idx}>{issue}</li>)}
          </ul>
        </Callout>
      )}

      {/* 冲突处理与凭据输入卡 */}
      {(askAdopt || askURL || report.needsSecret || report.needsMainToken) && (
        <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
          <div className="bg-surface-sub px-3.5 py-2 text-xs font-semibold text-fg">核对配置冲突与凭据</div>
          {askAdopt && (
            <label className="flex cursor-pointer items-start gap-2.5 px-3.5 py-2.5 text-xs text-fg-body hover:bg-surface-sub">
              <input
                type="checkbox"
                className="app-checkbox mt-0.5"
                checked={adopt}
                disabled={Boolean(busy)}
                onChange={(e) => setAdopt(e.target.checked)}
              />
              <div>
                <div className="font-medium text-fg">采用现有同名 <code className="font-mono">{MANAGED_PROVIDER}</code> 配置并重新核对</div>
                <div className="mt-0.5 text-[11.5px] text-fg-muted">检测到同名 provider 表缺少 Sinuo 管理基线；勾选后将按主端口校验并纳入受管范围。</div>
              </div>
            </label>
          )}
          {askURL && (
            <label className="flex cursor-pointer items-start gap-2.5 px-3.5 py-2.5 text-xs text-fg-body hover:bg-surface-sub">
              <input
                type="checkbox"
                className="app-checkbox mt-0.5"
                checked={correctURL}
                disabled={Boolean(busy)}
                onChange={(e) => setCorrectURL(e.target.checked)}
              />
              <div>
                <div className="font-medium text-fg">将现有地址替换为本机订阅地址</div>
                <div className="mt-0.5 text-[11.5px] text-fg-muted">原值保存在 Sinuo 私有恢复记录中，解除接入时可按原样恢复。</div>
              </div>
            </label>
          )}
          {report.needsSecret && (
            <div className="flex items-center gap-4 px-3.5 py-2.5">
              <div className="min-w-0 flex-1">
                <label htmlFor="client-access-secret" className="text-[12.5px] font-medium text-fg">订阅入口接入密钥</label>
                <div className="mt-0.5 text-[11.5px] text-fg-muted">仅用于本地校验并写入脱敏配置，不落日志。</div>
              </div>
              <input
                type="password"
                id="client-access-secret"
                className="desk-field w-48 font-mono text-xs"
                autoComplete="off"
                placeholder="粘贴订阅入口密钥或地址"
                value={accessSecret}
                disabled={Boolean(busy)}
                onChange={(e) => setAccessSecret(e.target.value)}
              />
            </div>
          )}
          {report.needsMainToken && (
            <div className="flex items-center gap-4 px-3.5 py-2.5">
              <div className="min-w-0 flex-1">
                <label htmlFor="client-access-main-token" className="text-[12.5px] font-medium text-fg">主端口入口令牌</label>
                <div className="mt-0.5 text-[11.5px] text-fg-muted">用于写入 <code className="font-mono">experimental_bearer_token</code>，仅本地校验并脱敏展示。</div>
              </div>
              <input
                type="password"
                id="client-access-main-token"
                className="desk-field w-48 font-mono text-xs"
                autoComplete="off"
                placeholder="粘贴主端口鉴权令牌"
                value={mainToken}
                disabled={Boolean(busy)}
                onChange={(e) => setMainToken(e.target.value)}
              />
            </div>
          )}
        </div>
      )}

      {/* 选库器 */}
      {picker && (
        <StorePickerCard
          discovery={picker}
          selected={selected || []}
          disabled={Boolean(busy)}
          onToggle={toggleStore}
          title="选择实际使用的库"
        />
      )}

      {/* 3 列 KPI 摘要 */}
      {isPreview && <KpiGrid items={buildPreviewKpis()} />}

      {/* 全新空白环境提示 */}
      {isFreshEnv && (
        <Callout tone="info" title="全新空白环境：将自动创建所需目录与配置文件">
          当前未发现已有配置与历史会话，无需退出进程或同步会话。首次打开 Codex 后登录 ChatGPT 账号即可直接使用；后续「解除接入」会清除受管字段（保留空配置文件与目录），如需整份撤回可使用「还原快照」。
        </Callout>
      )}

      {/* 已初始化入口未接管自动轮换提示 */}
      {isPreview && report.autoRotatedSecret && (
        <Callout tone="info" title="独立入口此前已初始化，本次将自动签发新密钥写入">
          无需手动翻找旧的一次性地址，确认后 Sinuo 会签发新密钥并直接写入 {resolvedMainConfigPath}。
          {'\n'}注意：若其他设备、其他 Profile 或手动配置正在使用旧接入地址，确认后旧地址将立即失效。
        </Callout>
      )}

      {/* 不等长历史首行增长风险二次确认盒 */}
      {growthSummary && (
        <HeadGrowthRiskCard
          summary={growthSummary}
          target={report.target}
          checked={confirmGrowth}
          disabled={Boolean(busy)}
          onChange={setConfirmGrowth}
        />
      )}

      {/* 后端补充提示（如联动已关闭、同步范围说明等） */}
      {report.message && (
        <Callout tone="info">{report.message}</Callout>
      )}

      {/* 渐进展开区：配置 Diff + 会话库日志 + 备份保障 */}
      {!listenerOnly && (
        <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
          <TomlDiffDisclosure
            key={`diff-${state}-${Boolean(hasIssues)}-${Boolean(report.running)}-${Boolean(isBlockedLogs)}`}
            report={report}
            operation={operation}
            defaultOpen={isPreview && !report.running && !isBlockedLogs && !hasIssues}
          />
          {report.history && !picker && (
            <StoresLogsDisclosure
              key={`stores-${state}-${Boolean(report.history?.logs?.grownFiles > 0)}-${Boolean(isBlockedLogs)}`}
              report={report.history}
            />
          )}
          {report.history && <BackupDisclosure report={report.history} />}
        </div>
      )}
    </>
  );
}
