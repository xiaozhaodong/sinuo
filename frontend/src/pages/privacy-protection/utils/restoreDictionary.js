// 内存回填字典面板的纯辅助函数与轮询控制器：
// 1. 对比轮询快照，避免无变更时重复 setState 导致页面抖动；
// 2. 收到清空/关闭通知时立即收起已展开原值并作废在途旧读取，防止迟到响应把旧数据写回。

export const isSameDictionaryPage = (prev, next) => {
  if (!prev || !next) return false;
  if (Boolean(prev.enabled) !== Boolean(next.enabled) || prev.total !== next.total) {
    return false;
  }
  const prevEntries = Array.isArray(prev.entries) ? prev.entries : [];
  const nextEntries = Array.isArray(next.entries) ? next.entries : [];
  if (prevEntries.length !== nextEntries.length) {
    return false;
  }
  for (let i = 0; i < prevEntries.length; i += 1) {
    const a = prevEntries[i];
    const b = nextEntries[i];
    if (
      a.entry_id !== b.entry_id ||
      a.token !== b.token ||
      a.masked_value !== b.masked_value ||
      a.text_count !== b.text_count ||
      a.tool_count !== b.tool_count ||
      a.last_restored_at !== b.last_restored_at
    ) {
      return false;
    }
  }
  return true;
};

// 判断隐私更新事件是否可能导致当前内存回填字典被清空或停用。
export const shouldClearRevealedOnPrivacyEvent = (payload) => {
  const data = payload?.data && typeof payload.data === 'object' ? payload.data : payload;
  if (!data || typeof data !== 'object') return true;
  if (data.dict_cleared === true) return true;
  if (data.response_restore_enabled === false) return true;
  if (typeof data.mode === 'string' && data.mode !== 'redact') return true;
  return false;
};

export const createDictionaryRefreshController = ({
  fetchPage,
  isHidden,
  onPage,
  onError,
  onClearRevealed,
  intervalMs = 3000,
  scheduleTimer = setTimeout,
  clearTimer = clearTimeout
}) => {
  let active = true;
  let readSeq = 0;
  let inFlightSeq = 0;
  let timer = null;

  const stopTimer = () => {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
  };

  const read = async ({ force = false } = {}) => {
    stopTimer();
    if (!active || isHidden()) return;
    if (!force && inFlightSeq === readSeq && inFlightSeq !== 0) return;
    const seq = ++readSeq;
    inFlightSeq = seq;
    try {
      const result = await fetchPage();
      if (!active || seq !== readSeq) return;
      onPage(result);
    } catch (err) {
      if (!active || seq !== readSeq) return;
      onClearRevealed();
      onError(err);
    } finally {
      if (inFlightSeq === seq) {
        inFlightSeq = 0;
      }
      if (active && !isHidden() && seq === readSeq) {
        timer = scheduleTimer(() => { void read(); }, intervalMs);
      }
    }
  };

  const handlePrivacyEvent = (payload) => {
    if (!active) return;
    if (shouldClearRevealedOnPrivacyEvent(payload)) {
      readSeq += 1;
      onClearRevealed();
    }
    void read({ force: true });
  };

  const handleVisibilityChange = () => {
    if (!active) return;
    if (isHidden()) {
      stopTimer();
      readSeq += 1;
      onClearRevealed();
    } else {
      void read({ force: true });
    }
  };

  const dispose = () => {
    active = false;
    readSeq += 1;
    stopTimer();
  };

  return { read, handlePrivacyEvent, handleVisibilityChange, dispose };
};
