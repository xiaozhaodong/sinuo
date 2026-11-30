import { useCallback, useEffect, useRef } from 'react';
import { ACCESS_TITLES, RESULT_META, pendingMetaOf } from './codexAccessFormat.js';

const resultKeyOf = (res) => (
  res ? (res.batchId || res.history?.batchId || res.message || res.state || '') : ''
);

export function useCodexClientAccessNotifications({ status, showToast, open, isDialogOpen }) {
  const toastedPendingRef = useRef('');
  const toastedNoticeRef = useRef('');
  const toastedResultRef = useRef('');
  const markResultSeen = useCallback((result) => {
    const key = resultKeyOf(result);
    if (key) toastedResultRef.current = key;
  }, []);
  useEffect(() => {
    if (!status || !showToast) return;
    notifyPendingAccess(status.pending, { isDialogOpen, open, showToast, toastedPendingRef });
    notifySubscriptionAccess(status, { open, showToast, toastedNoticeRef });
    notifyAccessResult(status, { isDialogOpen, open, showToast, toastedResultRef });
  }, [isDialogOpen, open, showToast, status]);
  return markResultSeen;
}

function notifyPendingAccess(pending, { isDialogOpen, open, showToast, toastedPendingRef }) {
  if (pending) {
    const pendingKey = `${pending.id}:${pending.state}`;
    if (!isDialogOpen && toastedPendingRef.current !== pendingKey) {
      toastedPendingRef.current = pendingKey;
      const meta = pendingMetaOf(pending.state);
      const opTitle = ACCESS_TITLES[pending.operation] || 'Codex 客户端切换';
      showToast({
        id: `codex-access-pending:${pendingKey}`,
        level: pending.state === 'recovery' ? 'error' : 'warning',
        title: `有${meta.badge === '待恢复' ? '待恢复' : '待完成'}的 Codex 客户端切换`,
        message: `${opTitle}${pending.target ? `（目标 ${pending.target}）` : ''}。${pending.message || '等待 Codex 退出后继续处理。'}`,
        duration: 8500,
        actions: [{ label: '查看待办', onClick: () => open() }]
      });
    }
  } else {
    toastedPendingRef.current = '';
  }
}

function notifySubscriptionAccess({ notice, requestID, suggestMain, linked, listener }, { open, showToast, toastedNoticeRef }) {
  if (notice) {
    const noticeKey = requestID || notice;
    if (toastedNoticeRef.current !== noticeKey) {
      toastedNoticeRef.current = noticeKey;
      const switchLabel = linked === false && listener?.enabled ? '预览停用独立入口…' : '预览切至主端口…';
      showToast({
        id: `codex-access-notice:${noticeKey}`,
        level: suggestMain ? 'error' : 'warning',
        title: suggestMain ? 'Codex 订阅直通可能已失效' : 'Codex 订阅直通诊断提示',
        message: `${notice}${requestID ? `（${requestID}）` : ''}`,
        duration: 10000,
        ...(suggestMain ? {
          actions: [{
            label: switchLabel,
            onClick: () => open({ operation: listener?.enabled ? 'disable' : 'attach-main' })
          }]
        } : {})
      });
    }
  } else {
    toastedNoticeRef.current = '';
  }
}

function notifyAccessResult({ pending, lastResult }, { isDialogOpen, open, showToast, toastedResultRef }) {
  if (!pending && lastResult) {
    const key = resultKeyOf(lastResult);
    if (!isDialogOpen && key && toastedResultRef.current !== key) {
      toastedResultRef.current = key;
      const opTitle = ACCESS_TITLES[lastResult.operation] || 'Codex 客户端接入';
      const stateMeta = RESULT_META[lastResult.state] || { label: '已核对', tone: 'slate' };
      showToast({
        id: `codex-access-result:${key}`,
        level: lastResult.state === 'complete' ? 'success' : 'warning',
        title: `${opTitle} · ${stateMeta.label}`,
        message: lastResult.message || '后台客户端切换已核验完成，快照已保留。',
        duration: 8500,
        actions: [{ label: '查看详情', onClick: () => open({ result: lastResult }) }]
      });
    }
  }
}
