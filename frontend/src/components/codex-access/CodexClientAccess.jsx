// ============================================
// CodexClientAccess - 全局客户端接入状态、桌面 Toast 通知与统一 Sheet 工作流
// ============================================

import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { useShowToast } from '@contexts/ToastContext.jsx';
import { resolveErrorMessage } from '@utils/errors.js';
import { getWailsMethod, initWails, isWailsEnvironment, subscribeToEvent } from '@utils/wailsApi.js';
import { CodexClientAccessSheet } from './CodexClientAccessSheet.jsx';
import { useCodexClientAccessNotifications } from './useCodexClientAccessNotifications.js';

const AccessContext = createContext(null);

async function callAccess(input) {
  if (!await initWails()) throw new Error('请在 Sinuo 桌面窗口使用 Codex 客户端接入');
  return getWailsMethod('CodexClientAccess')(input);
}

// eslint-disable-next-line react-refresh/only-export-components
export function useCodexClientAccess() {
  return useContext(AccessContext);
}

export function CodexClientAccessProvider({
  children, trayIntent, invoke = callAccess, enabled = isWailsEnvironment()
}) {
  const showToast = useShowToast();
  const [status, setStatus] = useState(null);
  const [error, setError] = useState('');
  const [savingPreference, setSavingPreference] = useState(false);
  const [dialog, setDialog] = useState(null);
  const serial = useRef(0);
  const dialogKey = useRef(0);
  const invalidate = useCallback(() => { ++serial.current; }, []);

  const open = useCallback((request = {}) => {
    setDialog((current) => current || request);
  }, []);

  const refresh = useCallback(async () => {
    const ticket = ++serial.current;
    try {
      const next = await invoke({ action: 'status' });
      if (serial.current === ticket) {
        setStatus(next);
        setError('');
      }
      return next;
    } catch (err) {
      if (serial.current === ticket) setError(resolveErrorMessage(err, '客户端接入状态读取失败'));
      return null;
    }
  }, [invoke]);

  useEffect(() => {
    if (!enabled) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) void refresh(); });
    const unsubscribe = isWailsEnvironment() && subscribeToEvent('codex:client-access-changed', refresh);
    return () => { active = false; invalidate(); unsubscribe && unsubscribe(); };
  }, [enabled, invalidate, refresh]);

  // 将全局待办、订阅疑似失效与后台联动完成统一收敛到 Sinuo 原生 ToastHost（不再用顶部横幅压低页面）。
  const isDialogOpen = Boolean(dialog);
  const markResultSeen = useCodexClientAccessNotifications({ status, showToast, open, isDialogOpen });

  useEffect(() => {
    if (!trayIntent) return undefined;
    let active = true;
    queueMicrotask(() => { if (active) open(trayIntent); });
    return () => { active = false; };
  }, [open, trayIntent]);

  const setLinked = async (linked) => {
    setSavingPreference(true);
    setError('');
    try {
      await invoke({ action: 'preference', linked });
      await refresh();
    } catch (err) {
      setError(resolveErrorMessage(err, '联动偏好保存失败'));
    } finally {
      setSavingPreference(false);
    }
  };

  const discardBackup = useCallback(async (token) => {
    await invoke({ action: 'discardBackup', token });
    await refresh();
  }, [invoke, refresh]);

  const close = () => {
    ++dialogKey.current;
    const focus = dialog?.returnFocusRef?.current;
    setDialog(null);
    if (focus) requestAnimationFrame(() => focus.focus());
  };

  return (
    <AccessContext.Provider value={{ status, error, refresh, open, savingPreference, setLinked, discardBackup, invoke, dialogOpen: isDialogOpen }}>
      {children}
      {dialog && (
        <CodexClientAccessSheet
          key={dialogKey.current}
          intent={dialog}
          liveStatus={status}
          invoke={invoke}
          onChange={refresh}
          onResultSeen={markResultSeen}
          onClose={close}
        />
      )}
    </AccessContext.Provider>
  );
}
