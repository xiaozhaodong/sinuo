import { useEffect, useState } from 'react';

export function SyncProgress({ invoke, action, fallback }) {
  const [stage, setStage] = useState(null);
  useEffect(() => {
    if (!['preview', 'execute', 'restoreCompleted', 'previewRestore', 'rollback'].includes(action)) return;
    let active = true;
    let timer;
    async function poll() {
      try {
        const result = await invoke({ action: 'progress' });
        if (active) setStage(result?.progress);
      } catch {
        if (active) setStage(null);
      } finally {
        if (active) timer = setTimeout(poll, 500);
      }
    }
    timer = setTimeout(poll, 250);
    return () => { active = false; clearTimeout(timer); };
  }, [action, invoke]);
  return <p role="status" className="mt-3 text-xs text-fg-muted">
    {stage?.phase ? `正在${stage.phase} ${stage.done} / ${stage.total}` : fallback}
  </p>;
}

export function StoreFacts({ store }) {
  return <>{store.threadCount != null && ` · ${store.threadCount} 个线程`}
    {store.modifiedAt && ` · ${new Date(store.modifiedAt).toLocaleString()}`}
    {store.stale && <strong className="text-warn"> · 疑似旧库</strong>}</>;
}

export function defaultStoreIDs(discovery) {
  const stores = discovery?.stores || [];
  const observed = stores.some(s => !s.candidate);
  return stores.filter(s => !s.conflictingAliases && (!s.target || s.target === discovery.target) &&
    (!s.candidate || (!observed && s.path === discovery.sqlitePath))).map(s => s.identity);
}
