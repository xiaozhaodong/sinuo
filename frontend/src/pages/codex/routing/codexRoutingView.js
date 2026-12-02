import { isAccountSchedulable, providerTypeToAuthMethod, toAccountStateLabel, toScheduleOutcomeLabel } from '../../account-pool/utils/accountPool.js';

export const CODEX_SEARCH_KIND = 'search';
export const CODEX_SEARCH_LABEL = '联网搜索';
export const isCodexSearchBinding = (binding) => binding?.kind === CODEX_SEARCH_KIND;
export const codexBindingDisplayName = (binding) => isCodexSearchBinding(binding) ? CODEX_SEARCH_LABEL : binding.model;
export const codexModelBindings = (bindings) => bindings.filter((binding) => !isCodexSearchBinding(binding));
export const sortCodexBindings = (bindings) => [...bindings].sort((a, b) => Number(isCodexSearchBinding(b)) - Number(isCodexSearchBinding(a)));
export const isCodexOAuthAccount = (account) => providerTypeToAuthMethod(account.provider_type ?? account.providerType) === 'chatgpt_refresh_token';
export const accountId = (account) => Number(account?.id ?? account?.ID ?? account?.account_id ?? account?.accountId);
export const accountName = (account) => account?.account_name || account?.accountName || account?.name || `账号 ${accountId(account)}`;

// 与账号池的状态和结果文案共用一套规则；暂停成员仍可被手动固定。
export const codexMemberState = (binding, id, account) => {
  if (!account) return { label: '账号不存在', tone: 'tone-rose' };
  if (isCodexSearchBinding(binding) && !isCodexOAuthAccount(account)) {
    return { label: '需要 ChatGPT OAuth', tone: 'tone-rose' };
  }
  if (account.enabled === false || account.state === 'disabled_auth') {
    return { label: toAccountStateLabel(account.enabled === false ? 'disabled' : account.state), tone: 'tone-rose' };
  }
  if (!account.has_credential && !account.hasCredential && !account.credential_raw && !account.credentialRaw) {
    return { label: '无凭据', tone: 'tone-amber' };
  }
  const cooldownUntil = account.cooldown_until ?? account.cooldownUntil;
  const cooldownAt = Date.parse(cooldownUntil);
  if (cooldownAt > Date.now()) return { label: '冷却中', tone: 'tone-amber', cooldownUntil };
  if (account.state === 'cooldown' && !Number.isFinite(cooldownAt)) {
    return { label: '冷却中', tone: 'tone-amber' };
  }
  if (!isAccountSchedulable(account)) return { label: '额度已耗尽', tone: 'tone-amber' };
  if (binding.member_enabled?.[id] === false) {
    return { label: '未参与自动调度', tone: 'tone-amber', detail: '不参与自动或优选调度，仍可被手动固定使用', fixedUsable: true };
  }
  return { label: '可参与', tone: 'tone-emerald', schedulable: true, fixedUsable: true, preferredUsable: true };
};

export const codexRoutingMember = (binding, id, account) => ({
  ...codexMemberState(binding, id, account),
  id: Number(id),
  name: account ? accountName(account) : `账号 ${id}`,
  reference: `#${id}`,
  account,
  paused: binding.member_enabled?.[id] === false,
  selectable: Boolean(account) && (!isCodexSearchBinding(binding) || isCodexOAuthAccount(account))
});

export const codexOutcomeLabel = (outcome) => {
  if (!outcome) return '—';
  const label = toScheduleOutcomeLabel(outcome);
  return label === '未知' ? outcome : label;
};

// 后端整条覆盖写：顺序、成员开关、备注都必须随行内修改保留。
export const codexBindingPayload = (binding, patch) => {
  const next = { ...binding, ...patch };
  return {
    kind: next.kind || 'model',
    model: next.model,
    account_ids: next.account_ids,
    member_enabled: next.member_enabled,
    route_mode: next.route_mode,
    route_target_account_id: next.route_mode === 'auto' ? 0 : Number(next.route_target_account_id) || Number(next.account_ids?.[0]) || 0,
    enabled: next.enabled,
    note: next.note
  };
};
