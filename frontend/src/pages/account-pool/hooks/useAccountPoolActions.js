// ============================================
// Account Pool 行级操作 Hook
// 2026-03-07
// ============================================

import { useCallback, useRef, useState } from 'react';
import {
  deleteUpstreamAccount,
  deleteUpstreamAccountWithUnbind,
  previewUpstreamAccountDeleteImpact,
  clearUpstreamAccountCooldown,
  moveUpstreamAccountToTier,
  refreshUpstreamAccountProfile,
  testUpstreamAccount,
  toggleUpstreamAccount
} from '@utils/api.js';
import { buildDeleteSuccessMessage } from '@components/model-routing/upstreamDeleteImpact.js';
import { resolveErrorMessage } from '@utils/errors.js';
import { buildManualSwitchSuccessMessage, isValidAccountId, resolveAccountId } from '../utils.js';

const useAccountPoolActions = ({ loadData, loadLatestScheduleSnapshot, showNotice }) => {
  const [busyKey, setBusyKey] = useState('');
  const [deleteTarget, setDeleteTarget] = useState(null);
  const [deleteImpact, setDeleteImpact] = useState(null);
  const [deleteImpactLoading, setDeleteImpactLoading] = useState(false);
  const [deleteImpactError, setDeleteImpactError] = useState('');
  const [deleteSubmitError, setDeleteSubmitError] = useState('');
  const deletePreviewSeqRef = useRef(0);

  const runRowAction = useCallback(async (key, action, successText, { skipRefresh = false } = {}) => {
    setBusyKey(key);
    try {
      const result = await action();

      if (result?.unsupported) {
        showNotice('info', result.message || '当前后端版本暂不支持该操作');
      } else if (result?.stale) {
        // 预览指纹过期由调用方原地刷新影响清单并提示二次确认，不弹成功通知。
      } else if (result?.success === false) {
        showNotice('error', result.message || '操作失败');
      } else if (successText) {
        const text = typeof successText === 'function' ? successText(result) : successText;
        if (text) {
          showNotice('success', text);
        }
      }

      if (!skipRefresh) {
        await loadData({ silent: true });
      }
      return result;
    } catch (err) {
      showNotice('error', resolveErrorMessage(err, '操作失败'));
      return null;
    } finally {
      setBusyKey('');
    }
  }, [loadData, showNotice]);

  const loadDeleteImpact = useCallback(async (accountId, { preserveSubmitError = false } = {}) => {
    const seq = deletePreviewSeqRef.current + 1;
    deletePreviewSeqRef.current = seq;
    setDeleteImpact(null);
    setDeleteImpactError('');
    if (!preserveSubmitError) {
      setDeleteSubmitError('');
    }
    setDeleteImpactLoading(true);
    try {
      const impact = await previewUpstreamAccountDeleteImpact(accountId);
      if (deletePreviewSeqRef.current !== seq) return;
      setDeleteImpact(impact);
    } catch (err) {
      if (deletePreviewSeqRef.current !== seq) return;
      setDeleteImpactError(resolveErrorMessage(err, '检查模型路由引用失败'));
    } finally {
      if (deletePreviewSeqRef.current === seq) {
        setDeleteImpactLoading(false);
      }
    }
  }, []);

  const handleDeleteAccount = useCallback((account) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法删除');
      return;
    }
    setDeleteTarget(account);
    void loadDeleteImpact(accountId);
  }, [loadDeleteImpact, showNotice]);

  const retryDeleteImpact = useCallback(() => {
    if (!deleteTarget) return;
    const accountId = resolveAccountId(deleteTarget);
    if (!isValidAccountId(accountId)) return;
    void loadDeleteImpact(accountId);
  }, [deleteTarget, loadDeleteImpact]);

  const closeDeleteDialog = useCallback(() => {
    if (deleteTarget) {
      const deleteId = resolveAccountId(deleteTarget);
      if (busyKey === `account-delete-${deleteId}`) return;
    }
    deletePreviewSeqRef.current += 1;
    setDeleteTarget(null);
    setDeleteImpact(null);
    setDeleteImpactLoading(false);
    setDeleteImpactError('');
    setDeleteSubmitError('');
  }, [busyKey, deleteTarget]);

  const handleConfirmDeleteAccount = useCallback(async (event) => {
    event.preventDefault();
    if (!deleteTarget || deleteImpactLoading || deleteImpactError) return;

    const accountId = resolveAccountId(deleteTarget);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法删除');
      setDeleteTarget(null);
      return;
    }

    const accountName = deleteTarget.account_name || deleteTarget.accountName || `账号 ${accountId}`;
    const expectedImpactToken = deleteImpact?.impact_token || '';
    const useVerifiedDelete = deleteImpact?.unsupported !== true && Boolean(expectedImpactToken);
    setDeleteSubmitError('');
    const result = await runRowAction(
      `account-delete-${accountId}`,
      () => (useVerifiedDelete
        ? deleteUpstreamAccountWithUnbind(accountId, expectedImpactToken)
        : deleteUpstreamAccount(accountId)),
      (res) => buildDeleteSuccessMessage(`账号「${accountName}」`, res)
    );

    if (result?.stale) {
      if (result.current_impact) {
        setDeleteImpact(result.current_impact);
        setDeleteImpactError('');
      } else {
        void loadDeleteImpact(accountId, { preserveSubmitError: true });
      }
      const staleMessage = '该账号的路由引用或固定状态刚刚发生了变化，已刷新最新影响清单，请确认后再删除。';
      setDeleteSubmitError(staleMessage);
      showNotice('info', staleMessage);
      return;
    }

    if (result && result.success !== false && !result.unsupported) {
      deletePreviewSeqRef.current += 1;
      setDeleteTarget(null);
      setDeleteImpact(null);
      setDeleteImpactError('');
      setDeleteSubmitError('');
    } else if (!useVerifiedDelete && deleteImpact?.unsupported !== true) {
      // 预览之后若并发新增了模型路由绑定导致严格删除被拦截，自动刷新影响清单供一键解绑。
      void loadDeleteImpact(accountId, { preserveSubmitError: true });
    }
  }, [deleteImpact, deleteImpactError, deleteImpactLoading, deleteTarget, loadDeleteImpact, runRowAction, showNotice]);

  const handleToggleAccount = useCallback(async (account) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法切换状态');
      return;
    }

    const nextEnabled = !account.enabled;
    await runRowAction(
      `account-toggle-${accountId}`,
      () => toggleUpstreamAccount(accountId, nextEnabled),
      nextEnabled ? `已启用「${account.account_name || account.accountName}」` : `已停用「${account.account_name || account.accountName}」`
    );
  }, [runRowAction, showNotice]);

  const handleClearAccountCooldown = useCallback(async (account) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法解除冷却');
      return;
    }
    await runRowAction(
      `account-cooldown-${accountId}`,
      () => clearUpstreamAccountCooldown(accountId),
      `已解除账号「${account.account_name || account.accountName || accountId}」的冷却`
    );
  }, [runRowAction, showNotice]);

  const handleMoveAccountToTier = useCallback(async (account, targetTier) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法调整组别');
      return;
    }

    setBusyKey(`account-switch-${accountId}`);
    try {
      const normalizedTargetTier = targetTier === 'cold'
        ? 'cold'
        : targetTier === 'backup'
          ? 'backup'
          : 'primary';
      const result = await moveUpstreamAccountToTier(accountId, normalizedTargetTier);

      if (result?.unsupported) {
        showNotice('info', result.message || '当前后端版本暂不支持账号改组');
        return;
      }

      if (result?.changed !== true) {
        if (normalizedTargetTier === 'cold') {
          showNotice('info', '该账号已在冷备');
        } else if (normalizedTargetTier === 'backup') {
          showNotice('info', '该账号已在备组');
        } else {
          showNotice('info', '该账号已在主组');
        }
        return;
      }

      const accountName = account.account_name || account.accountName || `账号 ${accountId}`;
      showNotice(
        'success',
        result?.message || buildManualSwitchSuccessMessage(accountName, normalizedTargetTier)
      );
      await Promise.all([
        loadData({ silent: true }),
        loadLatestScheduleSnapshot({ silent: true })
      ]);
    } catch (err) {
      showNotice('error', err.message || '账号改组失败');
    } finally {
      setBusyKey('');
    }
  }, [loadData, loadLatestScheduleSnapshot, showNotice]);

  const handleTestAccount = useCallback(async (account) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法测试');
      return;
    }

    await runRowAction(
      `account-test-${accountId}`,
      () => testUpstreamAccount(accountId),
      (result) => result?.message || `已触发账号「${account.account_name || account.accountName}」连通性测试`
    );
  }, [runRowAction, showNotice]);

  const handleRefreshAccountProfile = useCallback(async (account) => {
    const accountId = resolveAccountId(account);
    if (!isValidAccountId(accountId)) {
      showNotice('error', '账号缺少 ID，无法刷新账号信息');
      return;
    }

    await runRowAction(
      `account-profile-${accountId}`,
      () => refreshUpstreamAccountProfile(accountId),
      (result) => result?.message || `已刷新账号「${account.account_name || account.accountName}」的信息`
    );
  }, [runRowAction, showNotice]);

  const handleRefreshAll = useCallback(async () => {
    setBusyKey('reload');
    try {
      await Promise.all([
        loadData({ silent: true }),
        loadLatestScheduleSnapshot({ silent: true })
      ]);
    } finally {
      setBusyKey('');
    }
  }, [loadData, loadLatestScheduleSnapshot]);

  return {
    busyKey,
    deleteTarget,
    deleteImpact,
    deleteImpactLoading,
    deleteImpactError,
    deleteSubmitError,
    retryDeleteImpact,
    closeDeleteDialog,
    handleConfirmDeleteAccount,
    handleClearAccountCooldown,
    handleDeleteAccount,
    handleMoveAccountToTier,
    handleRefreshAccountProfile,
    handleRefreshAll,
    handleTestAccount,
    handleToggleAccount
  };
};

export default useAccountPoolActions;
