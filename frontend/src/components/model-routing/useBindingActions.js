import { useCallback, useRef, useState } from 'react';
import { resolveErrorMessage } from '../../utils/errors.js';

export const runBindingOperation = async ({ operation, load, setBusy, onError, tryAcquire, release }) => {
  if (!tryAcquire()) return false;
  setBusy(true);
  onError('');
  try {
    await operation();
    // 保存已经成功；重新载入失败时仍在页签中显示错误并禁用编辑。
    await load();
    return true;
  } catch (failure) {
    onError(resolveErrorMessage(failure, '保存模型路由失败'));
    return false;
  } finally {
    release();
    setBusy(false);
  }
};

export const useBindingActions = ({ data, createBinding, updateBinding, buildPatch }) => {
  const [busy, setBusy] = useState(false);
  const [editor, setEditorState] = useState(null);
  const [saveError, setSaveError] = useState('');
  const savingRef = useRef(false);

  const setEditor = useCallback((next) => {
    setSaveError('');
    setEditorState(next);
  }, []);
  const clearSaveError = useCallback(() => setSaveError(''), []);

  const execute = (operation, onError) => runBindingOperation({
    operation,
    load: data.load,
    setBusy,
    onError,
    tryAcquire: () => {
      if (savingRef.current) return false;
      savingRef.current = true;
      return true;
    },
    release: () => {
      savingRef.current = false;
    }
  });

  const run = (operation) => execute(operation, data.setError);
  const save = async (id, payload) => {
    if (await execute(() => (id ? updateBinding(id, payload) : createBinding(payload)), setSaveError)) {
      setEditor(null);
    }
  };
  const patch = (binding, change) => run(() => updateBinding(binding.assignment_id, buildPatch(binding, change)));
  return { busy, editor, saveError, setEditor, clearSaveError, run, save, patch };
};
