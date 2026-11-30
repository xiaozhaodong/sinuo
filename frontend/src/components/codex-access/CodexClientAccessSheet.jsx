import { ArrowRight, Cable } from 'lucide-react';
import Sheet from '@components/desktop/Sheet.jsx';
import { RESULT_META, pendingMetaOf } from './codexAccessFormat.js';
import { WorkflowStepper } from './HistoryReport.jsx';
import { CodexClientAccessSheetBody } from './CodexClientAccessSheetBody.jsx';
import { AccessSheetFooter, AccessSheetFooterStart } from './CodexClientAccessSheetFooter.jsx';
import { describeAccessSheetHeader, describeAccessSheetState } from './codexClientAccessSheetModel.js';
import { useCodexClientAccessSheet } from './useCodexClientAccessSheet.js';

function RoutePill({ from, to }) {
  if (!from && !to) return null;
  if (from && to && from !== to) {
    return (
      <span className="inline-flex items-center gap-1 rounded bg-surface-mut px-1.5 py-0.5 font-mono text-[11px] text-fg-body">
        <span>{from}</span>
        <ArrowRight size={11} className="text-fg-subtle" />
        <span>{to}</span>
      </span>
    );
  }
  return (
    <span className="inline-flex items-center rounded bg-surface-mut px-1.5 py-0.5 font-mono text-[11px] text-fg-body">
      {to || from}
    </span>
  );
}

function AccessSheetStatusBadge({ sheet, view }) {
  const { report } = sheet;
  const {
    state, pending, isPreview, isRestorePreview, picker, showOptions, isStandardConflict,
    hasIssues, isBlockedLogs, growthSummary, isExecuting
  } = view;
  if (isExecuting) {
    return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">执行中</span>;
  }
  if (isRestorePreview) {
    const c = report?.history?.restoreCase || 'A';
    return (
      <span className={`${c === 'A' ? 'tone-emerald' : 'tone-amber'} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>
        情况 {c}
      </span>
    );
  }
  if (isPreview) {
    if (isStandardConflict) return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">非标准配置</span>;
    if (isBlockedLogs) return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">已阻止</span>;
    if (report?.running) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">Codex 运行中</span>;
    if (hasIssues) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">需先核对</span>;
    if (growthSummary) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">需确认偏移风险</span>;
    return <span className="tone-indigo inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">待确认</span>;
  }
  if (picker) return <span className="tone-amber inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">选择会话库</span>;
  if (pending && !isPreview) {
    const pm = pendingMetaOf(pending.state);
    return <span className={`tone-${pm.tone} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>{pm.badge}</span>;
  }
  if (RESULT_META[state]) {
    const rm = RESULT_META[state];
    return <span role="status" className={`tone-${rm.tone} inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium`}>{rm.label}</span>;
  }
  if (showOptions && report?.issues?.length > 0) {
    return <span className="tone-rose inline-flex h-5 items-center rounded border px-1.5 text-[11px] font-medium">配置异常</span>;
  }
  if (showOptions && report?.currentProvider) {
    return <span className="tone-emerald inline-flex h-5 items-center rounded border px-1.5 font-mono text-[11px] font-medium">当前 · {report.currentProvider}</span>;
  }
  return null;
}

export function CodexClientAccessSheet({ intent, liveStatus, invoke, onChange, onResultSeen, onClose }) {
  const sheet = useCodexClientAccessSheet({ intent, liveStatus, invoke, onChange, onResultSeen, onClose });
  const view = describeAccessSheetState(intent, sheet);
  const { title, routeFrom, routeTo, showStepper, currentStep } = describeAccessSheetHeader({ sheet, view });
  const { busy, close, confirmDialog } = sheet;

  return (
    <>
      <Sheet
        open
        onClose={close}
        title={title}
        icon={Cable}
        width={650}
        closeDisabled={Boolean(busy && busy !== 'preview')}
        headerBadge={<RoutePill from={routeFrom} to={routeTo} />}
        headerActions={<AccessSheetStatusBadge sheet={sheet} view={view} />}
        topBar={showStepper ? <WorkflowStepper step={currentStep} /> : null}
        footerStart={<AccessSheetFooterStart sheet={sheet} view={view} />}
        footer={<AccessSheetFooter intent={intent} sheet={sheet} view={view} />}
      >
        <div className="pt-3.5"><CodexClientAccessSheetBody intent={intent} invoke={invoke} sheet={sheet} view={view} /></div>
      </Sheet>
      {confirmDialog}
    </>
  );
}
