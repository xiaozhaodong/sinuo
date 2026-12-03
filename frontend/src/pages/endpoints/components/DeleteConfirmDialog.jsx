// ============================================
// DeleteConfirmDialog - 端点删除确认对话框（统一复用 AlertDialog）
// ============================================

import { AlertTriangle, Trash2 } from 'lucide-react';
import { Button } from '@components/ui';
import { AlertDialog } from '@components/ui/ConfirmDialog.jsx';
import UpstreamDeleteImpactSection from '@components/model-routing/UpstreamDeleteImpactSection.jsx';
import { buildDeleteConfirmLabel } from '@components/model-routing/upstreamDeleteImpact.js';

const DeleteConfirmDialog = ({
  endpoint,
  impact = null,
  impactLoading = false,
  impactError = '',
  submitError = '',
  onRetryImpact,
  onConfirm,
  onCancel,
  loading
}) => {
  const hasBindings = impact?.has_bindings === true && impact?.unsupported !== true;
  const expandWidth = hasBindings || impact?.unsupported === true;
  const confirmDisabled = loading || impactLoading || Boolean(impactError);
  const confirmLabel = buildDeleteConfirmLabel({ hasBindings });

  return (
    <AlertDialog
      label="确认删除端点"
      width={expandWidth ? 440 : 340}
      busy={loading}
      closeOnBackdrop={false}
      onClose={onCancel}
    >
      <AlertTriangle className="text-danger" size={28} strokeWidth={1.75} />
      <h3 className="mt-3 text-[13px] font-semibold text-fg">
        {hasBindings ? '确认解绑并删除端点' : '确认删除'}
      </h3>
      <p className="mt-1.5 text-xs text-fg-muted">此操作不可撤销</p>

      <p className="selectable mt-3 text-xs leading-relaxed text-fg-body">
        确定要删除端点 <span className="font-semibold">&quot;{endpoint?.name}&quot;</span> 吗？
        删除后将无法恢复。
      </p>

      <UpstreamDeleteImpactSection
        family="claude"
        impact={impact}
        loading={impactLoading}
        error={impactError}
        onRetry={onRetryImpact}
      />

      {submitError && (
        <div role="alert" className="selectable mt-3 rounded-lg border border-danger-line bg-danger-soft px-3 py-2 text-xs text-danger">
          {submitError}
        </div>
      )}

      <div className="mt-5 flex justify-end gap-2">
        <Button type="button" variant="secondary" onClick={onCancel} disabled={loading}>
          取消
        </Button>
        <Button
          type="button"
          variant="danger"
          icon={Trash2}
          onClick={onConfirm}
          loading={loading}
          disabled={confirmDisabled}
        >
          {confirmLabel}
        </Button>
      </div>
    </AlertDialog>
  );
};

export default DeleteConfirmDialog;
