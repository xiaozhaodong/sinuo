import { useMemo, useRef, useState } from 'react';
import { AlertTriangle, Check, ChevronDown, ChevronUp, Search, X } from 'lucide-react';
import { Button, CustomSelect } from '@components/ui';
import Sheet from '@components/desktop/Sheet.jsx';
import Switch from '@components/desktop/Switch.jsx';
import { FormBlock, FormFieldRow, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import ModelCatalogInput from '@components/model-routing/ModelCatalogInput.jsx';
import { CODEX_SEARCH_KIND, accountId, accountName, codexBindingDisplayName, codexMemberState, isCodexOAuthAccount, isCodexSearchBinding } from '../../codex/routing/codexRoutingView.js';
import { toAccountAuthLabel } from '../utils/accountPool.js';

const BINDING_KINDS = [
  { value: 'model', label: '模型名', hint: '按请求 model 精确匹配，大小写不敏感' },
  { value: 'search', label: '联网搜索', hint: 'Codex 联网搜索请求，不看模型名，不受模型路由开关影响' }
];

const MODES = [
  { value: 'auto', label: '自动', hint: '按账号顺序尝试所有可用账号' },
  { value: 'manual_preferred', label: '优选', hint: '优先使用目标账号，失败后继续尝试其他成员' },
  { value: 'manual_fixed', label: '固定', hint: '只使用目标账号，失败后直接结束，不切换账号' }
];
const accountProvider = (account) => account.provider_type ?? account.providerType;
const accountLabel = (account, id) => account ? accountName(account) : `账号 ${id}`;

const replaceAccounts = (draft, accountIds) => {
  const routeMode = accountIds.length === 0 ? 'auto' : draft.routeMode;
  const targetId = accountIds.includes(draft.targetId) ? draft.targetId : accountIds.length === 1 ? accountIds[0] : 0;
  return {
    ...draft,
    accountIds,
    memberEnabled: Object.fromEntries(accountIds.map((id) => [id, draft.memberEnabled[id] !== false])),
    routeMode,
    targetId: routeMode === 'auto' ? 0 : targetId
  };
};

const copyAccountConfig = (draft, source, byId) => {
  const accountIds = source.account_ids.map(Number).filter((id) => {
    const account = byId.get(id);
    return account && (!isCodexSearchBinding(draft) || isCodexOAuthAccount(account));
  });
  return replaceAccounts({
    ...draft,
    memberEnabled: source.member_enabled || {},
    routeMode: source.route_mode,
    targetId: Number(source.route_target_account_id) || 0
  }, accountIds);
};

const SelectedAccounts = ({ draft, byId, busy, onMove, onToggleMember, onRemove }) => {
  const buttonClass = 'inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-fg-muted hover:bg-surface-mut hover:text-fg disabled:opacity-30';
  if (draft.accountIds.length === 0) return null;
  return (
    <FormBlock>
      <h4 className="mb-1.5 text-xs font-medium text-fg-body">已选顺序与自动调度</h4>
      <ol className="divide-y divide-line-soft rounded-lg border border-line bg-surface">
        {draft.accountIds.map((id, index) => {
          const account = byId.get(id);
          const name = accountLabel(account, id);
          const state = codexMemberState({ kind: draft.kind, member_enabled: draft.memberEnabled }, id, account);
          return (
            <li key={id} className="flex min-h-8 items-center gap-2 px-2.5 py-1.5">
              <span className="w-5 text-center font-mono text-[11px] text-fg-muted">{index + 1}</span>
              <span className="min-w-0 flex-1 truncate text-xs text-fg-body" title={`${name} #${id}`}>{name} <span className="font-mono text-[11px] text-fg-muted">#{id}</span></span>
              <span className={`${state.tone} shrink-0 rounded border px-1.5 text-[10.5px] leading-4`}>{state.label}</span>
              {draft.routeMode !== 'auto' && id === draft.targetId && <span className="tone-indigo shrink-0 rounded border px-1 text-[10.5px] leading-4">目标</span>}
              <label className="flex shrink-0 items-center gap-1.5 text-[11px] text-fg-body">
                <input type="checkbox" className="app-checkbox" aria-label={`${name} 参与自动`} disabled={busy} checked={draft.memberEnabled[id] !== false} onChange={() => onToggleMember(id)} />
                参与自动
              </label>
              <button type="button" title="上移" aria-label={`上移 ${name}`} disabled={busy || index === 0} onClick={() => onMove(id, -1)} className={buttonClass}><ChevronUp size={14} /></button>
              <button type="button" title="下移" aria-label={`下移 ${name}`} disabled={busy || index === draft.accountIds.length - 1} onClick={() => onMove(id, 1)} className={buttonClass}><ChevronDown size={14} /></button>
              <button type="button" title="移除" aria-label={`移除 ${name}`} disabled={busy} onClick={() => onRemove(id)} className={buttonClass}><X size={14} /></button>
            </li>
          );
        })}
      </ol>
    </FormBlock>
  );
};

const CodexBindingEditor = ({ binding, accounts, bindings, catalog = [], prefillModel = '', copySource, busy, saveError, onClearSaveError, onSave, onClose }) => {
  const inputRef = useRef(null);
  const noteInputRef = useRef(null);
  const byId = useMemo(() => new Map(accounts.map((account) => [accountId(account), account])), [accounts]);

  const [draft, setDraft] = useState(() => {
    const next = {
      assignmentId: binding?.assignment_id || null,
      kind: binding?.kind || 'model',
      model: binding?.model || prefillModel,
      accountIds: (binding?.account_ids || []).map(Number),
      memberEnabled: binding?.member_enabled || {},
      routeMode: binding?.route_mode || 'auto',
      targetId: Number(binding?.route_target_account_id || 0),
      enabled: binding?.enabled !== false,
      note: binding?.note || ''
    };
    return copySource ? copyAccountConfig(next, copySource, byId) : next;
  });

  const [query, setQuery] = useState('');

  const [error, setError] = useState('');
  const isSearch = draft.kind === CODEX_SEARCH_KIND;
  const searchTaken = bindings.some((item) => isCodexSearchBinding(item) && item.assignment_id !== draft.assignmentId);
  const kindOptions = BINDING_KINDS.filter((kind) => kind.value !== CODEX_SEARCH_KIND || isSearch || !searchTaken);
  const title = isSearch
    ? (draft.assignmentId ? '编辑联网搜索映射' : '新建联网搜索映射')
    : (draft.assignmentId ? '编辑 Codex 模型映射' : '新建 Codex 模型映射');

  const visible = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return accounts.filter(account => (!isSearch || isCodexOAuthAccount(account) || draft.accountIds.includes(accountId(account)))
      && (!needle || `${accountName(account)} ${toAccountAuthLabel(accountProvider(account))} ${accountProvider(account) || ''} #${accountId(account)}`.toLowerCase().includes(needle)));
  }, [accounts, query, isSearch, draft.accountIds]);
  const visibleIds = visible.map(accountId);
  const allVisibleSelected = visibleIds.length > 0 && visibleIds.every((id) => draft.accountIds.includes(id));
  const copySources = bindings.filter((item) => item.assignment_id !== draft.assignmentId && item.account_ids.some((id) => {
    const account = byId.get(Number(id));
    return account && (!isSearch || isCodexOAuthAccount(account));
  }));

  const targetOptions = draft.accountIds.map(id => ({
    value: id,
    label: `${accountLabel(byId.get(id), id)} (#${id})`
  }));

  const patch = next => {
    setDraft(next);
    setError('');
    onClearSaveError?.();
  };

  const toggleAccount = id => {
    const selected = draft.accountIds.includes(id);
    const next = selected ? draft.accountIds.filter(item => item !== id) : [...draft.accountIds, id];
    patch(replaceAccounts(draft, next));
  };

  const toggleVisible = () => patch(replaceAccounts(draft, allVisibleSelected
    ? draft.accountIds.filter((id) => !visibleIds.includes(id))
    : [...new Set([...draft.accountIds, ...visibleIds])]));

  const copyFrom = (assignmentId) => {
    const source = copySources.find((item) => item.assignment_id === Number(assignmentId));
    if (source) patch(copyAccountConfig(draft, source, byId));
  };

  const toggleMember = id => patch({
    ...draft,
    memberEnabled: {
      ...draft.memberEnabled,
      [id]: draft.memberEnabled[id] === false
    }
  });

  const move = (id, delta) => {
    const index = draft.accountIds.indexOf(id);
    const nextIndex = index + delta;
    if (index < 0 || nextIndex < 0 || nextIndex >= draft.accountIds.length) return;
    const next = [...draft.accountIds];
    [next[index], next[nextIndex]] = [next[nextIndex], next[index]];
    patch({
      ...draft,
      accountIds: next
    });
  };

  const submit = async () => {
    const model = isSearch ? '' : draft.model.trim();
    if (!isSearch && !model) return setError('请输入模型名');
    if (isSearch && searchTaken) return setError('联网搜索映射已经存在，只能配置一条');
    if (!draft.accountIds.length) return setError('至少选择一个账号');
    if (draft.accountIds.some((id) => !byId.has(id))) return setError('请先移除已不存在的账号');
    if (isSearch && draft.accountIds.some((id) => {
      const account = byId.get(id);
      return !account || !isCodexOAuthAccount(account);
    })) return setError('联网搜索只能使用 ChatGPT OAuth 账号，请取消勾选 api_key 账号');
    if (draft.routeMode !== 'auto' && !draft.targetId) return setError('优选 / 固定模式需要选择目标账号');
    if (draft.routeMode !== 'auto' && !draft.accountIds.includes(draft.targetId)) return setError('目标账号必须在成员列表中');
    if (!isSearch && bindings.some(item => item.assignment_id !== draft.assignmentId && !isCodexSearchBinding(item) && item.model.trim().toLowerCase() === model.toLowerCase())) return setError(`模型「${model}」已经配置过路由`);
    await onSave(draft.assignmentId, {
      kind: draft.kind,
      model,
      account_ids: draft.accountIds,
      member_enabled: Object.fromEntries(draft.accountIds.map((id) => [id, draft.memberEnabled[id] !== false])),
      route_mode: draft.routeMode,
      route_target_account_id: draft.routeMode === 'auto' ? 0 : draft.targetId,
      enabled: draft.enabled,
      note: draft.note.trim()
    });
  };

  return (
    <Sheet
      title={title}
      label={title}
      width={640}
      closeLabel="关闭 Codex 映射编辑"
      closeDisabled={busy}
      subtitle={isSearch ? '联网搜索只会在这里选中的 OAuth 账号之间调度，不受模型路由开关影响。' : '模型只会在这里选中的账号之间调度。'}
      onClose={onClose}
      initialFocusRef={isSearch ? noteInputRef : inputRef}
      footerStart={(error || saveError) && (
        <span role="alert" className="flex items-start gap-2 text-danger">
          <AlertTriangle size={14} className="shrink-0" />
          {error || saveError}
        </span>
      )}
      footer={(
        <>
          <Button variant="ghost" size="sm" onClick={onClose} disabled={busy}>取消</Button>
          <Button size="sm" onClick={submit} loading={busy}>保存</Button>
        </>
      )}
    >
      <FormSection title="匹配规则">
        <FormFieldRow label="匹配方式" hint={kindOptions.find((kind) => kind.value === draft.kind)?.hint}>
          <CustomSelect options={kindOptions} value={draft.kind} disabled={busy || Boolean(draft.assignmentId)}
            size="sm" className="w-full" onChange={(kind) => patch({ ...draft, kind })} />
        </FormFieldRow>
        <FormFieldRow label={isSearch ? '请求路径' : '模型名'} htmlFor="codex-model-name" hint={isSearch ? '不按模型名匹配' : '精确匹配，大小写不敏感'}>
          {isSearch
            ? <input id="codex-model-name" className="desk-field w-full font-mono" value="/v1/alpha/search" readOnly />
            : <ModelCatalogInput id="codex-model-name" inputRef={inputRef} value={draft.model} catalog={catalog} disabled={busy}
              onChange={(model) => patch({ ...draft, model })} placeholder="输入模型名或从目录选择" />}
        </FormFieldRow>
      </FormSection>
      <FormSection title="上游成员" description="自动调度按已选账号顺序尝试">
        <FormFieldRow label="从现有映射复制账号成员与策略">
          <CustomSelect options={copySources.map((item) => ({ value: item.assignment_id, label: codexBindingDisplayName(item) }))}
            value="" disabled={busy || copySources.length === 0} size="sm" placeholder={copySources.length ? '选择映射…' : '暂无可复制的映射'}
            className="w-full" onChange={copyFrom} />
        </FormFieldRow>
        {isSearch && <p className="px-3.5 py-2 text-xs text-fg-muted">只列出 ChatGPT OAuth 账号，api_key 账号不支持联网搜索</p>}
        <div className="flex items-center gap-2 border-b border-line-soft px-3.5 py-2">
          <Search size={14} className="shrink-0 text-fg-subtle" />
          <input
            className="desk-field min-w-0 flex-1"
            value={query}
            disabled={busy}
            onChange={(event) => setQuery(event.target.value)}
            aria-label="搜索账号名称、类型或 ID"
            placeholder="搜索账号名称、类型或 ID"
          />
          <button type="button" disabled={busy || visibleIds.length === 0} onClick={toggleVisible}
            className="shrink-0 rounded-md px-2 py-1 text-[11px] text-accent hover:bg-accent-soft/60 disabled:opacity-40">{allVisibleSelected ? '清空' : '全选'}</button>
          <span className="shrink-0 text-[11.5px] text-fg-muted">已选 {draft.accountIds.length}</span>
        </div>
        <div className="max-h-[250px] divide-y divide-line-soft overflow-y-auto">
          {visible.length === 0 && <p className="px-3 py-6 text-center text-xs text-fg-muted">没有匹配的账号</p>}
          {visible.map((account) => {
            const id = accountId(account);
            const selected = draft.accountIds.includes(id);
            const state = codexMemberState({ kind: draft.kind }, id, account);
            return (
              <button
                key={id}
                type="button"
                disabled={busy}
                aria-pressed={selected}
                onClick={() => toggleAccount(id)}
                className={`flex w-full items-center gap-2 px-3.5 py-2 text-left disabled:opacity-50 ${selected ? 'bg-accent-soft/60' : 'hover:bg-surface-mut/60'}`}
              >
                <span
                  aria-hidden="true"
                  className={`flex h-4 w-4 shrink-0 items-center justify-center rounded-[5px] border ${selected ? 'border-accent-solid bg-accent-solid text-white' : 'border-line-strong bg-surface'}`}
                >
                  {selected && <Check size={11} strokeWidth={2.5} />}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-xs font-medium text-fg-body">
                    {accountName(account)} <span className="font-mono text-[11px] text-fg-muted">#{id}</span>
                  </span>
                  <span className="block truncate text-[11.5px] text-fg-muted">{toAccountAuthLabel(accountProvider(account))}</span>
                </span>
                <span className={`${state.tone} rounded border px-1.5 text-[11px] leading-[18px]`}>{state.label}</span>
              </button>
            );
          })}
        </div>
        <SelectedAccounts draft={draft} byId={byId} busy={busy} onMove={move} onToggleMember={toggleMember} onRemove={toggleAccount} />
      </FormSection>
      <FormSection title="调度策略与状态">
        <FormFieldRow label="调度策略" hint={MODES.find((mode) => mode.value === draft.routeMode)?.hint}>
          <CustomSelect options={MODES} value={draft.routeMode} disabled={busy} size="sm" className="w-full"
            onChange={(routeMode) => patch({
              ...draft, routeMode,
              targetId: routeMode === 'auto' ? 0 : (draft.targetId || (draft.accountIds.length === 1 ? draft.accountIds[0] : 0))
            })} />
        </FormFieldRow>
        <FormFieldRow label="目标账号" hint="仅优选 / 固定模式使用">
          <CustomSelect
            options={targetOptions}
            value={draft.targetId || ''}
            disabled={busy || draft.routeMode === 'auto'}
            size="sm"
            className="w-full"
            placeholder={draft.routeMode === 'auto' ? '自动模式无需目标' : '选择目标账号'}
            onChange={(value) => patch({ ...draft, targetId: Number(value) })}
          />
        </FormFieldRow>
        <FormFieldRow label="备注（可选）" htmlFor="codex-route-note">
          <input
            id="codex-route-note"
            ref={noteInputRef}
            className="desk-field w-full"
            value={draft.note}
            disabled={busy}
            onChange={(event) => patch({ ...draft, note: event.target.value })}
            placeholder="例如：高性能账号"
          />
        </FormFieldRow>
        <FormRow label="启用该路由">
          <Switch
            label="启用该路由"
            checked={draft.enabled}
            disabled={busy}
            onChange={(enabled) => patch({ ...draft, enabled })}
          />
        </FormRow>
      </FormSection>
    </Sheet>
  );
};

export default CodexBindingEditor;
