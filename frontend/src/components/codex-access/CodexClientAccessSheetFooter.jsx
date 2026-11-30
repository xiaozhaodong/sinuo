import { Button } from '@components/ui';

export function AccessSheetFooterStart({ sheet, view }) {
  const { report, confirmed, setConfirmed, busy } = sheet;
  const {
    isPreview, isRestorePreview, showOptions, isStandardConflict, hasIssues, isBlockedLogs,
    isFreshEnv, isExecuting, isResultState, asksExit
  } = view;
  if (isExecuting) {
    return <span className="text-fg-muted">安全事务保护中 · 期间请勿打开 Codex</span>;
  }
  if (asksExit) {
    return (
      <label className="flex cursor-pointer items-center gap-2 text-xs text-fg-body">
        <input
          type="checkbox"
          className="app-checkbox"
          checked={confirmed}
          disabled={Boolean(busy)}
          onChange={(e) => setConfirmed(e.target.checked)}
        />
        <span>
          {isRestorePreview
            ? '我已退出 Codex，确认执行还原'
            : '我已退出使用这些库的 Codex CLI、App 和 app-server，并确认本次范围。'}
        </span>
      </label>
    );
  }
  if (showOptions) {
    return <span className="text-fg-muted">所有操作先预览影响范围，确认后才会写入磁盘。</span>;
  }
  if (isPreview && isStandardConflict) {
    return <span className="text-fg-muted">清理第三方接入字段后，点击右侧重新检测。</span>;
  }
  if (isPreview && report?.running) {
    return <span className="text-warn">{report?.canDefer ? '退出 Codex 后点击右侧「重新检测」，或选择延后切换。' : '完全退出 Codex 后点击右侧「重新检测」即可立即写入。'}</span>;
  }
  if (isBlockedLogs) {
    return <span className="text-danger">处理缺失或冲突日志后，点击右侧重新预览。</span>;
  }
  if (isPreview && hasIssues) {
    return <span className="text-fg-muted">完成上述确认后将重新计算安全预览。</span>;
  }
  if (isPreview && isFreshEnv) {
    return <span className="text-fg-muted">随时可在接入后「解除接入」清除受管字段或通过快照整体回退。</span>;
  }
  if (isResultState && report?.lastSwitch) {
    return <span className="text-fg-muted">如发现异常，可点击右侧「预览还原」回退本批改动。</span>;
  }
  return null;
}

export function AccessSheetFooter({ intent, sheet, view }) {
  const {
    operation, report, recoveryID, confirmed, error, busy, cancelSent, run, preview,
    refreshProfile, close, cancelExecution, handleDiscardBackup, handleUndoRestore
  } = sheet;
  const {
    state, pending, isPreview, isRestorePreview, picker, isStandardConflict, hasIssues,
    isBlockedLogs, canExecute, growthSummary, isExecuting, isResultState, asksExit,
    needsGrowthConfirm, canKeep, reverse, canRetryPreview, needsInput, selectionReady,
    profileChanged
  } = view;
  return (
    <>
      {!isExecuting && (
        <Button
          variant={intent.standard && isResultState && state === 'complete' ? 'primary' : 'secondary'}
          size="sm"
          disabled={Boolean(busy && busy !== 'preview')}
          onClick={close}
        >
          {selectionReady || isRestorePreview || busy === 'preview'
            ? '取消'
            : (intent.standard && isResultState && state === 'complete' ? '完成，进入管理页' : '关闭')}
        </Button>
      )}
      {busy === 'execute' && report?.token && (
        <Button size="sm" variant="secondary" disabled={cancelSent} onClick={cancelExecution}>
          {cancelSent ? '已请求取消' : '取消执行'}
        </Button>
      )}
      {!report && error && (
        <Button size="sm" disabled={Boolean(busy)} onClick={refreshProfile}>刷新状态</Button>
      )}
      {state === 'status' && !pending && report?.lastSwitch && report?.restoreIncomplete && (
        <Button
          size="sm"
          variant="secondary"
          disabled={Boolean(busy)}
          onClick={() => void run({ action: 'keepRestoreCurrent', token: report.lastSwitch })}
        >
          保留现状并解除锁定
        </Button>
      )}
      {state === 'status' && !pending && report?.lastSwitch && !report?.restoreIncomplete && (
        <Button size="sm" variant="ghost" className="text-danger hover:bg-danger-soft" disabled={Boolean(busy)} onClick={handleDiscardBackup}>
          清理备份…
        </Button>
      )}
      {!busy && !pending && report?.lastSwitch && !isRestorePreview && (
        <Button
          size="sm"
          variant="secondary"
          onClick={() => (report.canUndoRestore
            ? void handleUndoRestore()
            : void run({ action: 'previewRestore', token: report.lastSwitch }))}
        >
          {report.canUndoRestore ? '撤回上一次还原' : '预览还原'}
        </Button>
      )}
      {isRestorePreview && (
        <Button
          size="sm"
          variant="primary"
          disabled={Boolean(busy) || !confirmed}
          onClick={() => run({ action: 'restoreCompleted', token: report.batchId })}
        >
          确认还原
        </Button>
      )}
      {(canRetryPreview || (selectionReady && profileChanged)) && !isExecuting && (
        <Button
          size="sm"
          variant={canExecute && !report?.running ? 'secondary' : 'primary'}
          disabled={Boolean(busy) || (needsInput && !profileChanged)}
          onClick={() => preview(operation, pending?.id || recoveryID)}
        >
          {picker
            ? '确认所选库并预览'
            : isStandardConflict
              ? '我已恢复默认，重新检测'
              : (isPreview && report?.running && !hasIssues ? '重新检测' : '重新预览')}
        </Button>
      )}
      {pending && !isPreview && !isExecuting && (
        <>
          <Button
            size="sm"
            variant={reverse ? 'primary' : 'secondary'}
            disabled={Boolean(busy) || (pending.state === 'recovery' && !confirmed)}
            onClick={() => run({ action: canKeep ? 'reverse' : 'restore', token: pending.id })}
          >
            {canKeep ? '撤回提前启停' : '撤回本批改动'}
          </Button>
          <Button
            size="sm"
            variant={reverse ? 'secondary' : 'primary'}
            disabled={Boolean(busy) || (asksExit && !confirmed)}
            onClick={() => (pending.state === 'review'
              ? preview(pending.operation, pending.id)
              : run({ action: 'continue', token: pending.id }))}
          >
            {pending.state === 'review' ? '查看新预览' : '重新检查并继续'}
          </Button>
        </>
      )}
      {canExecute && report?.canDefer && report?.running && !isExecuting && (
        <Button
          variant="secondary"
          size="sm"
          disabled={Boolean(busy) || profileChanged || needsGrowthConfirm}
          onClick={() => run({
            action: 'defer',
            token: report.token,
            ...(growthSummary ? { confirmHeadGrowth: true } : {})
          })}
        >
          先启停入口，退出后切换
        </Button>
      )}
      {isBlockedLogs && !isExecuting && (
        <Button size="sm" variant="primary" disabled>确认执行</Button>
      )}
      {canExecute && !report?.running && !isExecuting && (
        <Button
          size="sm"
          variant="primary"
          disabled={Boolean(busy) || profileChanged || (asksExit && !confirmed) || needsGrowthConfirm}
          onClick={() => run({
            action: 'execute',
            token: report.token,
            ...(growthSummary ? { confirmHeadGrowth: true } : {})
          })}
        >
          {intent.standard ? '确认接入' : '确认执行'}
        </Button>
      )}
    </>
  );
}
