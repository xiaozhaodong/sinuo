// ============================================
// 账号池删除确认弹窗（统一收敛至 340px AlertDialog）
// 2026-03-07
// ============================================

import { AlertTriangle, Trash2 } from 'lucide-react';
import { Button } from '@components/ui';
import { AlertDialog } from '@components/ui/ConfirmDialog.jsx';
import UpstreamDeleteImpactSection from '@components/model-routing/UpstreamDeleteImpactSection.jsx';
import { buildDeleteConfirmLabel } from '@components/model-routing/upstreamDeleteImpact.js';
import { resolveAccountId } from '../utils.js';

const DeleteAccountDialog = ({
  deleteTarget,
  impact = null,
  impactLoading = false,
  impactError = '',
  submitError = '',
  onRetryImpact,
  busyKey = '',
  onClose,
  onSubmit
}) => {
  const deleteId = deleteTarget ? resolveAccountId(deleteTarget) : null;
  const submitting = deleteTarget ? busyKey === `account-delete-${deleteId}` : false;

  if (!deleteTarget) return null;

  const hasBindings = impact?.has_bindings === true && impact?.unsupported !== true;
  const expandWidth = hasBindings || impact?.unsupported === true;
  const confirmDisabled = submitting || impactLoading || Boolean(impactError);
  const confirmLabel = buildDeleteConfirmLabel({ hasBindings });

  const handleSubmit = (event) => {
    event.preventDefault();
    if (!confirmDisabled) onSubmit?.(event);
  };

  return (
    <AlertDialog
      open={Boolean(deleteTarget)}
      label="确认删除账号"
      width={expandWidth ? 440 : 340}
      busy={submitting}
      closeOnBackdrop={false}
      onClose={onClose}
    >
      <form onSubmit={handleSubmit}>
        <AlertTriangle className="text-danger" size={28} strokeWidth={1.75} />
        <h3 className="mt-3 text-[13px] font-semibold text-fg">
          {hasBindings ? '确认解绑并删除账号' : '确认删除账号'}
        </h3>
        <p className="mt-1.5 text-xs text-fg-muted">此操作不可撤销。</p>
        <p className="selectable mt-3 text-xs leading-relaxed text-fg-body">
          确认删除账号
          <span className="mx-1 font-semibold">
            {`「${deleteTarget?.account_name || deleteTarget?.accountName || '-'}」`}
          </span>
          吗？
        </p>

        <UpstreamDeleteImpactSection
          family="codex"
          impact={impact}
          loading={impactLoading}
          error={impactError}
          onRetry={onRetryImpact}
        />

        {submitError && (
          <div role="alert" className="selectable mt-3 rounded-lg border border-warn-line bg-warn-soft px-3 py-2 text-xs text-warn">
            {submitError}
          </div>
        )}

        <div className="mt-5 flex justify-end gap-2">
          <Button type="button" variant="secondary" onClick={onClose} disabled={submitting}>取消</Button>
          <Button type="submit" variant="danger" icon={Trash2} loading={submitting} disabled={confirmDisabled}>
            {confirmLabel}
          </Button>
        </div>
      </form>
    </AlertDialog>
  );
};

export default DeleteAccountDialog;
