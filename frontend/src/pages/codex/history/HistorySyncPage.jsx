// ============================================
// HistorySyncPage - 手动同步会话独立容器（已融入「客户端接入」页，此包装保留用于组件级独立挂载与测试）
// ============================================

import { RefreshCw } from 'lucide-react';
import { Button } from '@components/ui';
import CodexHistorySection, {
  CodexHistoryLicenseFooter,
  UnfinishedBatchesCallout,
  callCodexHistory,
  useCodexHistoryState
} from '@components/codex-access/CodexHistorySection.jsx';

export default function HistorySyncPage({ invoke = callCodexHistory }) {
  const historyState = useCodexHistoryState({ invoke, enabled: true });

  return (
    <div className="mx-auto max-w-[680px] pb-8 text-[13px] text-fg-body" aria-busy={historyState.loading}>
      <div className="mt-3 flex justify-end">
        <Button size="sm" variant="secondary" icon={RefreshCw} disabled={historyState.loading} onClick={() => historyState.refresh()}>
          刷新状态
        </Button>
      </div>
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
      <CodexHistorySection historyState={historyState} />
      <CodexHistoryLicenseFooter notice={historyState.report?.notice || ''} />
    </div>
  );
}
