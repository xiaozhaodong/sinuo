import { useCallback, useEffect, useRef, useState } from 'react';
import { resolveErrorMessage } from '@utils/errors.js';

// 协议配置提供读取 API；加载、事件刷新与过期响应屏障共用一套生命周期。
export const useRoutingData = ({ active, ready, fetchSettings, fetchData, fetchCatalog, subscribe }) => {
  const [data, setData] = useState({ settings: null, bindings: [], members: [] });
  const [catalog, setCatalog] = useState([]);
  const [revision, setRevision] = useState(0);
  const [loading, setLoading] = useState(ready);
  const [readFailed, setReadFailed] = useState(false);
  const [error, setError] = useState('');
  const requestRef = useRef(0);
  const load = useCallback(async () => {
    if (!ready) return;
    const request = ++requestRef.current;
    setLoading(true);
    setError('');
    // 目录仅用于联想，读取慢或失败时不阻塞路由配置。
    void Promise.resolve().then(fetchCatalog).catch(() => []).then((models) => {
      if (request === requestRef.current) setCatalog(models);
    });
    try {
      const [settings, next] = await Promise.allSettled([fetchSettings(), fetchData()]);
      if (request !== requestRef.current) return;
      // 配置读取失败时，仍展示后端报告的总开关和加载状态。
      if (settings.status === 'fulfilled') {
        setData((previous) => ({ ...previous, ...(next.status === 'fulfilled' ? next.value : {}), settings: settings.value }));
      } else {
        throw settings.reason;
      }
      if (next.status === 'rejected') throw next.reason;
      setReadFailed(false);
      setRevision((value) => value + 1);
    } catch (failure) {
      if (request !== requestRef.current) return;
      setReadFailed(true);
      setError(resolveErrorMessage(failure, '加载模型路由失败'));
    } finally {
      if (request === requestRef.current) setLoading(false);
    }
  }, [ready, fetchSettings, fetchData, fetchCatalog]);
  useEffect(() => {
    if (!active) return undefined;
    const requests = requestRef;
    void load();
    const unsubscribe = ready ? subscribe('model-routing:update', load) : undefined;
    return () => { ++requests.current; unsubscribe?.(); };
  }, [active, load, ready, subscribe]);
  return { ...data, catalog, revision, ready, loading, readFailed, error, setError, load };
};
