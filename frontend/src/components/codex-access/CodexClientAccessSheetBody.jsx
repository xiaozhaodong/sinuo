import { AlertTriangle, CheckCircle2, Clock } from 'lucide-react';
import { Button } from '@components/ui';
import { ACCESS_TITLES, MANAGED_PROVIDER, RESULT_META, WORKING_LABELS, formatDurationMs, isManagedProvider, totalTimingsMs } from './codexAccessFormat.js';
import { SyncProgress } from './SyncProgress.jsx';
import { BackupDisclosure, Callout, ExclusionsBlock, RestorePreviewBody, StoresLogsDisclosure, TomlDiffDisclosure } from './HistoryReport.jsx';
import { subscriptionProxyStateMeta } from './subscriptionProxyViewModel.js';
import { resolveCodexConfigPaths } from './standardAccessSnippets.js';
import { OnceAccessURLBlock } from './StandardAccessSheetBlocks.jsx';
import { CodexClientAccessSheetPreview } from './CodexClientAccessSheetPreview.jsx';

export function CodexClientAccessSheetBody({ intent, invoke, sheet, view }) {
  const {
    operation, report, accessURL, copiedURL, profile, generationCheckText, error, busy, run,
    copyURL, verifyGeneration
  } = sheet;
  const {
    state, pending, isPreview, isRestorePreview, showOptions, listenerOnly, isExecuting,
    isResultState, canKeep, selectionReady, canVerifyGeneration
  } = view;
  if (isExecuting) {
    return (
      <SyncProgress
        key={busy}
        action={busy}
        invoke={invoke}
        linked={!listenerOnly}
        fallback={WORKING_LABELS[busy] || '正在执行切换与同步…'}
      />
    );
  }

  const resolvedMainConfigPath = resolveCodexConfigPaths({
    configPaths: report?.configPaths,
    configHome: report?.configHome || '',
    profile: report?.profile || profile || '',
    profileLegacy: Boolean(report?.profileLegacy),
    standardConflicts: report?.standardConflicts || []
  }).mainPath;

  return (
    <div className="space-y-3.5">
      {busy && (
        <SyncProgress
          key={busy}
          action={busy}
          invoke={invoke}
          compact
          fallback={WORKING_LABELS[busy] || '正在核对状态…'}
        />
      )}

      {error && (
        <Callout tone="danger" title="操作未完成">
          {error}
          {intent.settings && error.includes('入口版本已变化') && '\n请关闭本窗口，回到接入页刷新设置后重新预览。'}
        </Callout>
      )}

      {/* 一次性接入地址：标准首次接入完成后折叠收为备用，避免本机已写入后重复粘贴；其他场景高对比展开 */}
      {accessURL && (
        <OnceAccessURLBlock
          url={accessURL}
          copied={copiedURL}
          onCopy={copyURL}
          collapsible={Boolean(intent.standard && isResultState && state === 'complete')}
          configPath={resolvedMainConfigPath}
        />
      )}

      {/* 1. 选择目标视图 */}
      {showOptions && report && <AccessSheetOperationOptions sheet={sheet} profileChanged={view.profileChanged} />}

      {/* 2. 还原预览视图 */}
      {isRestorePreview && report && (
        <RestorePreviewBody
          historyReport={report.history}
          message={report.message}
          configPaths={report.restoreConfigPaths || []}
          isLinked
        />
      )}

      {/* 3. 待办 / 待恢复视图 */}
      {pending && !isPreview && report && (
        <>
          <Callout
            tone={pending.state === 'recovery' ? 'danger' : 'warn'}
            icon={pending.state === 'waiting' ? Clock : AlertTriangle}
            title={pending.state === 'waiting'
              ? '独立入口已提前切换，正在等待本机 Codex 退出'
              : pending.state === 'review'
                ? '等待期间配置、会话或入口已变化，请重新查看预览'
                : '本批写入已中断，请核对后继续完成或撤回'}
          >
            {pending.message || report.message || '退出所有 Codex 客户端后，点击下方按钮继续或撤回。'}
          </Callout>

          <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
            <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
              <span className="text-fg-body">待办批次</span>
              <span className="selectable font-mono text-xs text-fg-muted">{pending.id}</span>
            </div>
            <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
              <div>
                <div className="text-fg-body">原入口状态</div>
                <div className="text-[11.5px] text-fg-muted">撤回提前启停后将自动恢复至此状态。</div>
              </div>
              <span className="tone-slate rounded border px-1.5 text-[11px] leading-[18px]">
                {pending.originalEnabled ? '已启用' : '已停用'}
              </span>
            </div>
            {report.listener && (
              <div className="flex min-h-10 items-center justify-between gap-4 px-3.5 py-2 text-[12.5px]">
                <span className="text-fg-body">当前独立入口</span>
                <span className={`${report.listener.state === 'running' ? 'tone-emerald' : 'tone-slate'} rounded border px-1.5 font-mono text-[11px] leading-[18px]`}>
                  {subscriptionProxyStateMeta(report.listener.state).label}
                  {report.listener.listenAddr ? ` · ${report.listener.listenAddr}` : ''}
                </span>
              </div>
            )}
            {(canKeep || pending.canKeepCurrent) && (
              <div className="flex min-h-11 items-center justify-between gap-4 px-3.5 py-2">
                <div className="min-w-0 flex-1">
                  <div className="text-[12.5px] text-fg">{pending.canKeepCurrent ? '结束旧批次' : '放弃切换、保持当前状态'}</div>
                  <div className="text-[11.5px] text-fg-muted">
                    {pending.canKeepCurrent
                      ? '核对配置和会话历史后解除锁定，保留当前独立入口与备份。'
                      : '取消本条待办，保留已经启停的独立入口，不再自动修改 Codex 配置。'}
                  </div>
                </div>
                <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => run({ action: 'keep', token: pending.id })}>
                  {pending.canKeepCurrent ? '保留当前入口' : '保留现状'}
                </Button>
              </div>
            )}
          </div>

          {(report.diff?.length > 0 || report.history) && (
            <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
              {report.diff?.length > 0 && <TomlDiffDisclosure report={report} operation={pending.operation} defaultOpen={false} />}
              {report.history && <StoresLogsDisclosure report={report.history} />}
            </div>
          )}
        </>
      )}

      {/* 4. 变更预览 & 选库视图 */}
      {selectionReady && report && (
        <CodexClientAccessSheetPreview intent={intent} sheet={sheet} view={view} resolvedMainConfigPath={resolvedMainConfigPath} />
      )}

      {/* 5. 执行结果视图 */}
      {isResultState && !pending && report && (
        <>
          {(() => {
            const totalMs = totalTimingsMs(report.history?.timings);
            const durationNote = totalMs > 0 ? `（耗时 ${formatDurationMs(totalMs)}）` : '';
            const tone = state === 'complete'
              ? 'success'
              : ['failed', 'blocked'].includes(state)
                ? 'danger'
                : ['partial', 'interrupted'].includes(state)
                  ? 'warn'
                  : 'info';
            const updatedRows = (report.history?.stores || []).reduce((sum, s) => sum + Number(s.updated || 0), 0);
            const updatedLogs = Number(report.history?.logs?.update || 0);
            const headline = state === 'complete'
              ? `${ACCESS_TITLES[operation] || '客户端切换'}已完成${durationNote}`
              : `${ACCESS_TITLES[operation] || '客户端接入'} · ${RESULT_META[state]?.label || state}`;
            const summaryParts = [];
            if (report.message) summaryParts.push(report.message);
            if (updatedRows > 0 || updatedLogs > 0) {
              summaryParts.push(`更新 ${updatedRows.toLocaleString()} 行索引与 ${updatedLogs.toLocaleString()} 份日志`);
            }
            return (
              <Callout tone={tone} title={headline}>
                {summaryParts.join('\n') || '已完成核验。'}
              </Callout>
            );
          })()}

          {/* 下一步：核对实际生成请求 */}
          {canVerifyGeneration && (
            <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
              <div className="flex items-center justify-between gap-4 px-3.5 py-2.5">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-fg">
                    <span>
                      {report.generationRequestID
                        ? '已验证实际对话链路生效'
                        : (intent.standard ? '最后一步：重启 Codex 并验证首条请求' : '下一步：重新打开 Codex 验证续聊')}
                    </span>
                    {report.generationRequestID && (
                      <span className="tone-emerald rounded border px-1.5 text-[10.5px] leading-[17px]">已通过</span>
                    )}
                  </div>
                  <div className="mt-0.5 text-[11.5px] text-fg-muted">
                    {report.generationRequestID ? (
                      <>已捕获切换后的已完成生成请求：<code className="selectable font-mono text-fg-body">{report.generationRequestID}</code></>
                    ) : (
                      generationCheckText || (intent.standard
                        ? '重启 Codex（桌面端 ⌘Q 退出重开 / CLI 新开终端 / IDE 重载窗口）后，新建对话发一句 “hi”，再点右侧核对。'
                        : '重新打开 Codex 任选一条历史会话发出新消息，然后点击右侧按钮确认已走目标入口。')
                    )}
                  </div>
                </div>
                {report.generationRequestID ? (
                  <span className="inline-flex shrink-0 items-center gap-1 text-xs font-medium text-success">
                    <CheckCircle2 size={14} />验证完成
                  </span>
                ) : (
                  <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={verifyGeneration}>
                    {intent.standard ? '核对首条请求' : '核对生成请求'}
                  </Button>
                )}
              </div>
            </div>
          )}

          {report.requestID && (
            <p className="selectable break-all px-1 font-mono text-[11.5px] text-fg-muted">
              诊断请求 ID · {report.requestID}
            </p>
          )}

          {report.history?.excludedIds > 0 && <ExclusionsBlock report={report.history} />}

          {((report.history?.stores?.length > 0 || report.history?.logs || report.history?.backupDir) || report.diff?.length > 0) && (
            <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
              {report.history && <StoresLogsDisclosure report={report.history} defaultOpen={state === 'partial' || state === 'blocked'} />}
              {report.diff?.length > 0 && <TomlDiffDisclosure report={report} operation={operation} defaultOpen={false} />}
              {report.history && <BackupDisclosure report={report.history} />}
            </div>
          )}
        </>
      )}
    </div>
  );
}

function AccessSheetOperationOptions({ sheet, profileChanged }) {
  const { report, profile, busy, preview, changeProfile, refreshProfile } = sheet;
  const profileInvalid = Boolean(report.issues?.length) && !profileChanged;
  const entryModeIsPool = report.listener?.mode === 'pool';
  const entryModeLabel = entryModeIsPool ? '账号池' : '订阅直通';
  return (
    <>
      <div className="grid grid-cols-2 gap-2.5">
        {[
          {
            op: 'attach-main',
            title: '主端口 · 账号池',
            provider: MANAGED_PROVIDER,
            tone: 'indigo',
            isCurrent: Boolean(report.managed) && isManagedProvider(report.currentProvider),
            desc: `停用独立入口，客户端改走 Sinuo 主端口账号池调度，并将本机历史会话对齐至 ${MANAGED_PROVIDER}。`,
            dot: 'bg-accent-solid',
            addr: '主端口 /v1'
          },
          {
            op: 'attach-subscription',
            title: `独立入口 · ${entryModeLabel}`,
            provider: 'openai',
            tone: entryModeIsPool ? 'indigo' : 'emerald',
            isCurrent: Boolean(report.managed) && report.currentProvider === 'openai' && Boolean(report.listener?.enabled),
            desc: entryModeIsPool
              ? '启用独立入口并按当前「账号池」模式转发，保持官方顶层配置，并将主端口新建会话对齐回 openai。'
              : '启用独立入口直连 ChatGPT 订阅，恢复官方顶层配置，并将主端口新建会话对齐回 openai。',
            dot: entryModeIsPool ? 'bg-accent-solid' : 'bg-success-solid',
            addr: report.listener?.listenAddr || `${report.listener?.listen_host || '127.0.0.1'}:${report.listener?.listen_port || 28088}`
          }
        ].map((card) => (
          <button
            key={card.op}
            type="button"
            disabled={Boolean(busy) || profileInvalid}
            onClick={() => preview(card.op)}
            className={`flex flex-col gap-1.5 rounded-[10px] border p-3.5 text-left transition-all hover:border-accent-ring hover:shadow-sm disabled:cursor-not-allowed disabled:opacity-50 ${
              card.isCurrent ? 'border-line-strong bg-surface-sub' : 'border-line bg-surface'
            }`}
          >
            <div className="flex items-center justify-between gap-2">
              <span className="text-[13px] font-semibold text-fg">{card.title}</span>
              <span className={`tone-${card.tone} rounded border px-1.5 font-mono text-[10.5px] leading-[17px]`}>
                {card.provider}
              </span>
            </div>
            <p className="text-xs leading-relaxed text-fg-muted">{card.desc}</p>
            <div className="mt-1 flex items-center gap-1.5 text-[11.5px] text-fg-body">
              <span className={`h-[7px] w-[7px] shrink-0 rounded-full ${card.dot}`} />
              <span className="truncate font-mono">{card.addr}</span>
              {card.isCurrent ? (
                <span className="tone-slate ml-auto rounded border px-1.5 text-[10.5px] leading-[17px]">当前</span>
              ) : (
                <span className="ml-auto font-medium text-accent-fg">预览切换 →</span>
              )}
            </div>
          </button>
        ))}
      </div>

      <div className="divide-y divide-line-soft overflow-hidden rounded-[10px] border border-line bg-surface">
        <div className="px-3.5 py-2">
          <div className="flex min-h-9 items-center gap-4">
            <div className="min-w-0 flex-1">
              <label htmlFor="client-access-profile" className="text-[13px] text-fg">作用域 Profile</label>
              <div className="mt-0.5 text-[11.5px] text-fg-muted">留空即管理主配置 ~/.codex/config.toml；如使用独立 profile 可在此指定。</div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <input
                id="client-access-profile"
                className="desk-field w-32 font-mono text-xs"
                placeholder="默认（主配置）"
                value={profile}
                disabled={Boolean(busy)}
                onChange={(e) => changeProfile(e.target.value)}
              />
              <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={refreshProfile}>
                核对 profile
              </Button>
            </div>
          </div>
          {report.issues?.length > 0 && (
            <div role="alert" className="mt-2 rounded-lg border border-danger-line bg-danger-soft px-2.5 py-2 text-xs text-danger">
              {report.issues.map((issue, idx) => (
                <p key={idx} className="break-words">{issue}</p>
              ))}
            </div>
          )}
        </div>
        {report.managed && (
          <div className="flex min-h-11 items-center gap-4 px-3.5 py-2">
            <div className="min-w-0 flex-1">
              <div className="text-[13px] text-fg">配置维护与解除</div>
              <div className="mt-0.5 text-[11.5px] text-fg-muted">
                主端口变化后校准 <code className="font-mono">{MANAGED_PROVIDER}</code> 表，或按字段基线恢复接入前原始配置。
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <Button size="sm" variant="secondary" disabled={Boolean(busy) || profileInvalid} onClick={() => preview('maintain')}>
                校准配置…
              </Button>
              <Button size="sm" variant="ghost" className="text-danger hover:bg-danger-soft" disabled={Boolean(busy) || profileInvalid} onClick={() => preview('detach')}>
                解除接入…
              </Button>
            </div>
          </div>
        )}
      </div>
    </>
  );
}
