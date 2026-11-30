import { ACCESS_TITLES, MANAGED_PROVIDER, pendingMetaOf } from './codexAccessFormat.js';
import { isFreshCodexEnvironment, summarizeHeadGrowth } from './standardAccessSnippets.js';

export function describeAccessSheetState(intent, sheet) {
  const {
    operation, report, profile, previewedProfile, selected, adopt, correctURL, accessSecret,
    mainToken, confirmGrowth, error, busy
  } = sheet;
  const state = report?.state;
  const pending = report?.pending;
  const isPreview = state === 'preview';
  const isRestorePreview = state === 'restorePreview';
  const picker = state === 'needsSelection' && report?.history?.discovery;
  const showOptions = state === 'status' && !pending && !operation;
  const listenerOnly = report?.linked === false && (operation === 'enable' || operation === 'disable');
  const standardConflicts = isPreview ? (report?.standardConflicts || []) : [];
  const isStandardConflict = standardConflicts.length > 0;
  const hasIssues = Boolean(report?.issues?.length || report?.needsSecret || report?.needsMainToken);
  const askAdopt = Boolean(!isStandardConflict && report?.canAdopt && hasIssues);
  const askURL = Boolean(!isStandardConflict && report?.canCorrectURL && hasIssues);
  const isBlockedLogs = isPreview && Boolean(report?.history?.excludedIds > 0);
  const canExecute = isPreview && Boolean(report?.token) && !hasIssues && !isBlockedLogs && !error;
  const writesClient = !listenerOnly && Boolean(report?.target || report?.diff?.length);
  const isFreshEnv = isPreview && writesClient && isFreshCodexEnvironment(report, { writesClient });
  const growthSummary = isPreview && !isBlockedLogs && !hasIssues && !isStandardConflict && (!report?.running || report?.canDefer)
    ? summarizeHeadGrowth(report?.history, report?.target)
    : null;
  const isExecuting = ['execute', 'restoreCompleted', 'restore', 'reverse', 'undoRestore'].includes(busy);
  const isResultState = ['complete', 'partial', 'blocked', 'failed', 'interrupted', 'rolledBack', 'reversed', 'restored', 'kept'].includes(state);
  const asksExit = (canExecute && writesClient && !report?.running && !isFreshEnv)
    || isRestorePreview
    || (pending && !isPreview && pending.state !== 'review');
  const needsGrowthConfirm = Boolean(canExecute && growthSummary && !confirmGrowth);
  const canKeep = pending && ['waiting', 'review'].includes(pending.state);
  const reverse = canKeep
    && ((intent.operation === 'enable' && pending.operation === 'disable')
      || (intent.operation === 'disable' && pending.operation === 'enable'));
  const canRetryPreview = (isPreview && (hasIssues || report?.running)) || Boolean(picker) || Boolean(error && operation);
  const needsInput = (report?.needsSecret && !accessSecret.trim())
    || (report?.needsMainToken && !mainToken.trim())
    || (picker && !selected?.length)
    || (askAdopt && !adopt)
    || (askURL && !correctURL);
  const selectionReady = isPreview || Boolean(picker);
  const canVerifyGeneration = ['complete', 'partial', 'blocked'].includes(state)
    && writesClient
    && ['openai', MANAGED_PROVIDER].includes(report?.target)
    && !['detach', 'maintain'].includes(operation);

  const profileChanged = profile.trim() !== previewedProfile;
  return {
    state, pending, isPreview, isRestorePreview, picker, showOptions, listenerOnly,
    standardConflicts, isStandardConflict, hasIssues, askAdopt, askURL, isBlockedLogs,
    canExecute, writesClient, isFreshEnv, growthSummary, isExecuting, isResultState, asksExit,
    needsGrowthConfirm, canKeep, reverse, canRetryPreview, needsInput, selectionReady,
    canVerifyGeneration, profileChanged
  };
}

export function describeAccessSheetHeader({ sheet, view }) {
  const { operation, report, busy } = sheet;
  const {
    state, pending, isPreview, isRestorePreview, picker, showOptions, listenerOnly, isExecuting,
    isResultState
  } = view;
  // 头部标题、方向胶囊与状态徽章
  const title = isRestorePreview
    ? '预览还原上次切换'
    : pending && !isPreview
      ? pendingMetaOf(pending.state).title
      : isExecuting
        ? (busy === 'restoreCompleted' ? '正在还原切换快照' : busy === 'undoRestore' ? '正在撤回上次还原' : '正在切换并同步会话')
        : showOptions
          ? '切换 Codex 客户端接入'
          : ACCESS_TITLES[operation] || (state === 'restored' ? '撤回上次还原' : 'Codex 客户端接入');

  const routeFrom = isRestorePreview
    ? report?.currentProvider
    : report?.currentProvider;
  const routeTo = isRestorePreview
    ? report?.target
    : (!listenerOnly ? (report?.target || pending?.target) : '');

  const showStepper = isPreview || Boolean(picker) || isExecuting || (isResultState && !pending);
  const currentStep = isExecuting ? 2 : isResultState ? 3 : 1;
  return { title, routeFrom, routeTo, showStepper, currentStep };
}
