import { useCallback, useEffect, useRef, useState } from 'react';
import { BookOpen, ChevronLeft, ChevronRight, RefreshCw, Trash2 } from 'lucide-react';
import ListEmpty from '@components/desktop/ListEmpty.jsx';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import { useTimezone } from '@contexts/TimezoneContext.jsx';
import useConfirm from '@hooks/useConfirm.js';
import { resolveErrorMessage } from '@utils/errors.js';
import {
  clearPrivacyRestoreDictionary,
  listPrivacyRestoreDictionary,
  revealPrivacyRestoreValue,
  subscribeToEvent
} from '@utils/wailsApi.js';
import {
  createDictionaryRefreshController,
  isSameDictionaryPage
} from '../utils/restoreDictionary.js';

const PAGE_SIZE = 50;
const REFRESH_MS = 3000;
// 本地内存读取通常在数毫秒内完成，延迟显示「读取中…」避免点击时出现一帧占位闪烁。
const REVEAL_LOADING_DELAY_MS = 120;

const DictionaryPage = ({ offset, setOffset, onClear, clearing, restoreUnavailableInMode }) => {
  const { formatTimestamp } = useTimezone();
  const [page, setPage] = useState(null);
  const [error, setError] = useState('');
  // 原值只驻留在当前唯一展开项；翻页、收起、条目消失、隐藏窗口或离开页签立即清除并丢弃迟到结果。
  const [revealed, setRevealed] = useState(null);
  const [revealingID, setRevealingID] = useState(null);
  const activeRef = useRef(true);
  const revealSeqRef = useRef(0);
  const revealLoadingTimerRef = useRef(null);
  const refreshRef = useRef(null);

  const clearRevealed = useCallback(() => {
    revealSeqRef.current += 1;
    clearTimeout(revealLoadingTimerRef.current);
    revealLoadingTimerRef.current = null;
    setRevealingID(null);
    setRevealed(null);
  }, []);

  useEffect(() => {
    activeRef.current = true;
    return () => {
      activeRef.current = false;
      revealSeqRef.current += 1;
      clearTimeout(revealLoadingTimerRef.current);
      revealLoadingTimerRef.current = null;
    };
  }, []);

  useEffect(() => {
    const controller = createDictionaryRefreshController({
      fetchPage: () => listPrivacyRestoreDictionary(offset, PAGE_SIZE),
      isHidden: () => document.hidden,
      intervalMs: REFRESH_MS,
      onClearRevealed: clearRevealed,
      onPage: (result) => {
        if (offset > 0 && offset >= result.total) {
          clearRevealed();
          setOffset(Math.floor(Math.max(0, result.total - 1) / PAGE_SIZE) * PAGE_SIZE);
          return;
        }
        const entries = result.entries ?? [];
        const nextPage = { ...result, entries };
        setPage((prev) => (isSameDictionaryPage(prev, nextPage) ? prev : nextPage));
        setRevealed((current) => {
          if (!current) return null;
          if (entries.some((entry) => entry.entry_id === current.entryID)) return current;
          revealSeqRef.current += 1;
          return null;
        });
        setError('');
      },
      onError: (err) => {
        setPage(null);
        setError(resolveErrorMessage(err, '字典读取失败'));
      }
    });
    const unsubscribe = subscribeToEvent('privacy:settings-update', (payload) => {
      controller.handlePrivacyEvent(payload);
    });
    refreshRef.current = () => controller.read({ force: true });
    void controller.read();
    document.addEventListener('visibilitychange', controller.handleVisibilityChange);
    return () => {
      controller.dispose();
      refreshRef.current = null;
      document.removeEventListener('visibilitychange', controller.handleVisibilityChange);
      unsubscribe?.();
    };
  }, [offset, setOffset, clearRevealed]);

  const handleToggleReveal = async (entry) => {
    if (revealed?.entryID === entry.entry_id) {
      clearRevealed();
      return;
    }
    const seq = revealSeqRef.current + 1;
    revealSeqRef.current = seq;
    clearTimeout(revealLoadingTimerRef.current);
    setRevealingID(null);
    revealLoadingTimerRef.current = setTimeout(() => {
      if (activeRef.current && revealSeqRef.current === seq) {
        setRevealingID(entry.entry_id);
      }
    }, REVEAL_LOADING_DELAY_MS);
    try {
      const raw = await revealPrivacyRestoreValue(entry.token, entry.entry_id);
      if (!activeRef.current || revealSeqRef.current !== seq) return;
      clearTimeout(revealLoadingTimerRef.current);
      revealLoadingTimerRef.current = null;
      setRevealingID(null);
      setRevealed({ entryID: entry.entry_id, value: raw, error: '' });
    } catch (err) {
      if (!activeRef.current || revealSeqRef.current !== seq) return;
      clearTimeout(revealLoadingTimerRef.current);
      revealLoadingTimerRef.current = null;
      setRevealingID(null);
      setRevealed({ entryID: entry.entry_id, value: null, error: resolveErrorMessage(err, '原值读取失败') });
    }
  };

  const changeOffset = (nextOffset) => {
    clearRevealed();
    setOffset(nextOffset);
  };

  const inactiveDescription = restoreUnavailableInMode ? '当前模式不支持回填。切换到「脱敏转发」后生效。' : '响应回填未开启。';
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-0.5 border-b border-line-soft px-4 py-1.5">
        {page && <span className="text-[13px] font-medium text-fg">当前 <span className="tabular-nums">{page.total}</span> 条映射</span>}
        <span className="text-xs text-fg-muted">仅保留在本次运行中，关闭回填或重启 Sinuo 后清空。</span>
        <ToolbarButton className="ml-auto" icon={RefreshCw} title="刷新内存回填字典" onClick={() => refreshRef.current?.()} />
        <ToolbarButton icon={Trash2} label="清空字典" disabled={!page?.total} loading={clearing} onClick={onClear} />
      </div>
      <details className="shrink-0 border-b border-line-soft px-4 py-1.5 text-xs text-fg-muted">
        <summary className="w-fit cursor-pointer">清空后会怎样</summary>
        <div className="mt-2 max-w-4xl space-y-1.5 leading-relaxed">
          <p>此前只靠字典遮蔽的值会明文发出，例如从 password=… 中识别、之后单独出现的密码。</p>
          <p>响应里的旧占位符原样保留，直到后续请求中规则再次识别出对应的值；未还原次数见请求详情。</p>
        </div>
      </details>
      <div className="min-h-0 flex-1 overflow-auto [scrollbar-gutter:stable]">
        {error ? <div role="alert" className="px-4 py-3 text-sm text-danger">{error}</div>
          : !page ? <ListEmpty title="正在读取内存回填字典…" />
          : !page.total ? <ListEmpty icon={BookOpen} title="当前内存中暂无映射" description={page.enabled ? '下一次请求生成的占位符会显示在这里。' : inactiveDescription} />
          : (
            <table className="desk-table min-w-[820px] table-fixed">
              <colgroup>
                <col className="w-[34%]" />
                <col className="w-[36%]" />
                <col className="w-[16%]" />
                <col className="w-[14%]" />
              </colgroup>
              <thead><tr><th>占位符</th><th>对应隐私值</th><th>实际回填</th><th>最近回填</th></tr></thead>
              <tbody>
                {page.entries.map((entry) => {
                  const isExpanded = revealed?.entryID === entry.entry_id;
                  const isRevealing = revealingID === entry.entry_id;
                  return (
                    <tr key={entry.entry_id}>
                      <td className="align-top py-1.5">
                        <span className="selectable block whitespace-normal break-all font-mono text-xs leading-5">{entry.token}</span>
                      </td>
                      <td className="align-top py-1.5 whitespace-normal">
                        <div className="flex items-center justify-between gap-2 leading-5">
                          <span className="min-w-0 truncate font-mono text-xs text-fg-muted" title={entry.masked_value}>{entry.masked_value}</span>
                          <button
                            type="button"
                            className="shrink-0 text-xs text-accent hover:underline"
                            aria-expanded={isExpanded}
                            onClick={() => void handleToggleReveal(entry)}
                          >
                            {isExpanded ? '收起原值' : isRevealing ? '读取中…' : '查看原值'}
                          </button>
                        </div>
                        {isExpanded && (
                          revealed.error ? (
                            <div role="alert" className="mt-1.5 whitespace-normal break-words text-xs text-danger">{revealed.error}</div>
                          ) : (
                            <div className="selectable mt-1.5 max-h-32 overflow-auto rounded border border-line-soft bg-surface-sub/80 px-2 py-1.5 font-mono text-xs leading-5 whitespace-pre-wrap break-all text-fg">
                              {revealed.value}
                            </div>
                          )
                        )}
                      </td>
                      <td className="align-top py-1.5 text-xs leading-5 text-fg-body">
                        {entry.text_count || entry.tool_count
                          ? `正文 ${entry.text_count} 次 · 工具参数 ${entry.tool_count} 次` : '尚未回填'}
                      </td>
                      <td className="align-top py-1.5 text-xs leading-5 tabular-nums text-fg-muted">
                        {entry.last_restored_at ? formatTimestamp(entry.last_restored_at) : '—'}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
      </div>
      {page?.total > PAGE_SIZE && (
        <nav aria-label="字典分页" className="flex shrink-0 items-center justify-end gap-2 border-t border-line-soft px-4 py-1 text-xs text-fg-muted">
          <span className="tabular-nums">{offset + 1}–{Math.min(offset + PAGE_SIZE, page.total)} / {page.total}</span>
          <ToolbarButton title="上一页" icon={ChevronLeft} disabled={!offset} onClick={() => changeOffset(offset - PAGE_SIZE)} />
          <ToolbarButton title="下一页" icon={ChevronRight} disabled={offset + PAGE_SIZE >= page.total} onClick={() => changeOffset(offset + PAGE_SIZE)} />
        </nav>
      )}
    </>
  );
};

export default function PrivacyRestoreDictionaryPanel({ restoreUnavailableInMode }) {
  const [offset, setOffset] = useState(0);
  const [generation, setGeneration] = useState(0);
  const [clearing, setClearing] = useState(false);
  const [clearError, setClearError] = useState('');
  const { confirm, confirmDialog } = useConfirm();
  const clear = async () => {
    if (!(await confirm({
      title: '清空内存回填字典',
      message: '已发出的请求不受影响。清空后，此前只靠字典遮蔽的值会明文发出，旧占位符要等规则再次识别出原值才会换回。',
      confirmText: '清空字典',
      danger: true
    }))) return;
    setClearing(true);
    setClearError('');
    try {
      await clearPrivacyRestoreDictionary();
      setOffset(0);
      // 卸载旧页的轮询和已展开的原值，迟到的读取不能恢复旧映射。
      setGeneration((value) => value + 1);
    } catch (err) {
      setClearError(resolveErrorMessage(err, '清空字典失败'));
    } finally {
      setClearing(false);
    }
  };
  return (
    <>
      {clearError && <div role="alert" className="px-4 py-2 text-xs text-danger">{clearError}</div>}
      <DictionaryPage key={generation} offset={offset} setOffset={setOffset} onClear={clear} clearing={clearing} restoreUnavailableInMode={restoreUnavailableInMode} />
      {confirmDialog}
    </>
  );
}
