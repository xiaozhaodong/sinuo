import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';
import { setImmediate } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { compileFunction } from 'node:vm';
import { transform } from 'esbuild';
import {
  buildDeleteBindingConsequenceLines,
  buildDeleteConfirmLabel,
  buildDeleteSuccessMessage,
  describeGlobalOverride,
  formatRemainingMemberSummary,
  splitDeleteImpactItems,
  UNBIND_ACTION_DELETE_BINDING,
  UNBIND_ACTION_REMOVE_MEMBER
} from './upstreamDeleteImpact.js';

const here = dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => readFile(resolve(here, '../..', rel), 'utf8');

test('splitDeleteImpactItems 按移出成员与一并删除分组并统计无可用成员', () => {
  const result = splitDeleteImpactItems({
    impact_token: 'tok-123',
    routing_enabled: true,
    global_override_mode: 'pinned',
    items: [
      { assignment_id: 1, kind: 'search', display_name: '联网搜索', action: UNBIND_ACTION_DELETE_BINDING, remaining_member_count: 0, remaining_enabled_member_count: 0, enabled: true },
      { assignment_id: 2, kind: 'model', display_name: 'gpt-6-astra', action: UNBIND_ACTION_REMOVE_MEMBER, reset_to_auto: true, remaining_member_count: 1, remaining_enabled_member_count: 0, enabled: true },
      { assignment_id: 3, kind: 'model', display_name: 'gpt-6-sol', action: UNBIND_ACTION_REMOVE_MEMBER, reset_to_auto: false, remaining_member_count: 2, remaining_enabled_member_count: 1, enabled: false }
    ]
  });

  assert.equal(result.hasBindings, true);
  assert.equal(result.routingEnabled, true);
  assert.equal(result.hasResetToAuto, true);
  assert.equal(result.hasZeroRemainingEnabled, true);
  assert.equal(result.impactToken, 'tok-123');
  assert.equal(result.globalOverrideMode, 'pinned');
  assert.equal(result.deleteBindingItems.length, 1);
  assert.equal(result.removeMemberItems.length, 2);
});

test('formatRemainingMemberSummary 明确区分全部不可调度/部分可调度/全部可调度', () => {
  assert.deepEqual(
    formatRemainingMemberSummary({ remaining_member_count: 1, remaining_enabled_member_count: 0 }, 'codex'),
    { text: '剩余 1 个（均不可调度）', unavailable: true }
  );
  assert.deepEqual(
    formatRemainingMemberSummary({ remaining_member_count: 2, remaining_enabled_member_count: 0 }, 'claude'),
    { text: '剩余 2 个（均不可调度）', unavailable: true }
  );
  assert.deepEqual(
    formatRemainingMemberSummary({ remaining_member_count: 3, remaining_enabled_member_count: 1 }, 'codex'),
    { text: '剩余 3 个（1 个可调度）', unavailable: false }
  );
  assert.deepEqual(
    formatRemainingMemberSummary({ remaining_member_count: 2, remaining_enabled_member_count: 2 }, 'codex'),
    { text: '剩余 2 个', unavailable: false }
  );
});

test('buildDeleteBindingConsequenceLines 按映射类型准确提示联网搜索、联网工具与普通模型去向', () => {
  const searchOnly = buildDeleteBindingConsequenceLines({
    deleteBindingItems: [{ kind: 'search', display_name: '联网搜索' }],
    family: 'codex',
    routingEnabled: true
  });
  assert.equal(searchOnly.length, 1);
  assert.match(searchOnly[0], /全局 OAuth 账号编排/);
  assert.doesNotMatch(searchOnly[0], /未分配/);

  const webToolsOnly = buildDeleteBindingConsequenceLines({
    deleteBindingItems: [{ kind: 'web_tools', display_name: '联网工具' }],
    family: 'claude',
    routingEnabled: true
  });
  assert.equal(webToolsOnly.length, 1);
  assert.match(webToolsOnly[0], /按模型名匹配已有模型映射/);
  assert.doesNotMatch(webToolsOnly[0], /未分配/);

  const mixed = buildDeleteBindingConsequenceLines({
    deleteBindingItems: [
      { kind: 'model', display_name: 'gpt-6-sol' },
      { kind: 'search', display_name: '联网搜索' }
    ],
    family: 'codex',
    routingEnabled: true
  });
  assert.equal(mixed.length, 2);
  assert.match(mixed[0], /普通模型映射删除后.*未分配/);
  assert.match(mixed[1], /全局 OAuth 账号编排/);
});

test('describeGlobalOverride 与文案辅助输出清晰提示', () => {
  assert.match(describeGlobalOverride('manual_fixed', 'claude'), /手动固定/);
  assert.match(describeGlobalOverride('manual_preferred', 'claude'), /手动优选/);
  assert.match(describeGlobalOverride('pinned', 'codex'), /已固定此账号/);
  assert.equal(describeGlobalOverride('', 'codex'), '');

  assert.equal(buildDeleteConfirmLabel({ hasBindings: false }), '确认删除');
  assert.equal(buildDeleteConfirmLabel({ hasBindings: true }), '解绑并删除');

  assert.equal(buildDeleteSuccessMessage('账号「a」', {}), '已删除账号「a」');
  assert.equal(
    buildDeleteSuccessMessage('账号「a」', { remove_member_count: 2, delete_binding_count: 1 }),
    '已删除账号「a」（已从 2 条映射中移出，并同步删除 1 条唯一上游映射）'
  );
});

test('Codex 与 Claude 删除弹窗校验预览指纹、保留提交错误并明确标记 HTTP 不支持', async () => {
  const [accountDialog, accountHook, endpointDialog, endpointPage, apiSrc] = await Promise.all([
    readSrc('pages/account-pool/components/DeleteAccountDialog.jsx'),
    readSrc('pages/account-pool/hooks/useAccountPoolActions.js'),
    readSrc('pages/endpoints/components/DeleteConfirmDialog.jsx'),
    readSrc('pages/endpoints/index.jsx'),
    readSrc('utils/api.js')
  ]);

  assert.match(accountDialog, /UpstreamDeleteImpactSection/);
  assert.match(accountHook, /previewUpstreamAccountDeleteImpact/);
  assert.match(accountHook, /useVerifiedDelete\s*=\s*deleteImpact\?\.unsupported\s*!==\s*true\s*&&\s*Boolean\(expectedImpactToken\)/);
  assert.match(accountHook, /deleteUpstreamAccountWithUnbind\(accountId, expectedImpactToken\)/);
  assert.match(accountHook, /result\?\.stale/);
  assert.match(accountHook, /preserveSubmitError:\s*true/);

  assert.match(endpointDialog, /UpstreamDeleteImpactSection/);
  assert.match(endpointPage, /previewEndpointDeleteImpact/);
  assert.match(endpointPage, /useVerifiedDelete\s*=\s*deleteImpact\?\.unsupported\s*!==\s*true\s*&&\s*Boolean\(expectedImpactToken\)/);
  assert.match(endpointPage, /deleteEndpointRecordWithUnbind\(endpointName, expectedImpactToken\)/);
  assert.match(endpointPage, /result\?\.stale/);
  assert.match(endpointPage, /loadDeleteImpact\(deleteTarget, \{ preserveSubmitError: true, expectedTargetKey \}\)/);

  // HTTP 模式不得伪造 has_bindings=false 跳过提示，应返回 unsupported=true
  assert.match(apiSrc, /previewUpstreamAccountDeleteImpact[\s\S]*?unsupported:\s*true/);
  assert.match(apiSrc, /deleteUpstreamAccountWithUnbind[\s\S]*?unsupported:\s*true/);
});

const loadComponent = async (path) => {
  const source = await readSrc(path);
  const { code } = await transform(source, { loader: 'jsx', jsx: 'automatic', format: 'cjs' });
  const evaluate = compileFunction(code, ['module', 'require']);
  return (modules) => {
    const module = { exports: {} };
    evaluate(module, (id) => modules[id] ?? {});
    return module.exports.default;
  };
};

// 执行实际端点页和弹窗，仅替换 Hook 调度、Wails 响应及基础控件。
const renderEndpointDelete = async (t, endpoint, { preview, submit, refreshError }) => {
  const [loadPage, loadDialog, loadImpactSection] = await Promise.all([
    loadComponent('pages/endpoints/index.jsx'),
    loadComponent('pages/endpoints/components/DeleteConfirmDialog.jsx'),
    loadComponent('components/model-routing/UpstreamDeleteImpactSection.jsx')
  ]);
  const slots = [];
  let cursor = 0;
  let open, dialog, confirm, alert;
  function element(type, props) {
    if (type === 'EndpointInspector') open = () => props.onDelete(props.endpoint);
    if (type === 'DeleteConfirmDialog') dialog = props;
    if (type === 'Button' && props.variant === 'danger') confirm = props;
    if (props.role === 'alert') alert = props.children;
    return { type, props };
  }
  const modules = {
    'react/jsx-runtime': { jsx: element, jsxs: element },
    '@components/ui': { Button: 'Button' },
    './upstreamDeleteImpact.js': {
      buildDeleteBindingConsequenceLines, describeGlobalOverride, formatRemainingMemberSummary, splitDeleteImpactItems
    },
    '@components/model-routing/upstreamDeleteImpact.js': { buildDeleteConfirmLabel }
  };
  const ImpactSection = loadImpactSection(modules);
  const DeleteDialog = loadDialog({ ...modules, '@components/model-routing/UpstreamDeleteImpactSection.jsx': 'ImpactSection' });
  const refresh = t.mock.fn(async () => {
    if (refreshError) throw refreshError;
  });
  const deleteWithUnbind = t.mock.fn(submit);
  const Page = loadPage({
    ...modules,
    react: {
      useState(initial) {
        const state = slots[cursor++] ??= { value: initial };
        return [state.value, (value) => { state.value = value; }];
      },
      useRef: (current) => slots[cursor++] ??= { current },
      useEffect() {},
      useMemo: (fn) => fn(),
      useCallback: (fn) => fn
    },
    '@hooks/useEndpointsData.js': () => ({ endpoints: [endpoint], stats: {}, refresh }),
    '@contexts/TimezoneContext.jsx': { useTimezone: () => ({}) },
    '@pages/claude/schedule/scheduleSnapshotView.js': { resolveSnapshotOutcome: () => ({}) },
    '@components/desktop/useContextMenu.jsx': () => ({}),
    '@components/desktop/useListKeyboard.js': () => {},
    './components': { DeleteConfirmDialog: 'DeleteConfirmDialog' },
    './components/EndpointInspector.jsx': 'EndpointInspector',
    '@utils/endpointScheduleApi.js': { fetchLatestEndpointScheduleSnapshot: async () => ({}) },
    '@utils/errors.js': { resolveErrorMessage: (error) => error.message },
    '@utils/wailsApi.js': {
      isWailsEnvironment: () => true,
      previewEndpointDeleteImpact: async () => preview,
      deleteEndpointRecordWithUnbind: deleteWithUnbind,
      getClaudeRoutingState: async () => ({}),
      getModelRoutingSettings: async () => ({})
    }
  });
  const render = () => {
    cursor = 0;
    dialog = confirm = alert = null;
    Page({});
    if (dialog) {
      DeleteDialog(dialog);
      ImpactSection({ loading: dialog.impactLoading, error: dialog.impactError, onRetry: dialog.onRetryImpact });
    }
  };
  render();
  open();
  await setImmediate();
  render();
  return {
    refresh,
    deleteWithUnbind,
    get dialog() { return dialog; },
    get confirm() { return confirm; },
    get alert() { return alert; },
    async submit() { await dialog.onConfirm(); render(); }
  };
};

const oldEndpoint = { name: 'ep-recreate', id: 1 };
const oldImpact = { target_key: 'ep-recreate#1', impact_token: 'old' };
const newImpact = { target_key: 'ep-recreate#2', impact_token: 'new' };

const assertReplacedEndpointBlocked = async (page, expectedDeleteCalls) => {
  assert.ok(page.alert?.[0].props.children.includes('原端点已被删除，请重新选择'));
  assert.equal(page.confirm.disabled, true);
  assert.equal(page.dialog.onRetryImpact, undefined);
  assert.equal(page.dialog.impact, null);
  await page.submit();
  assert.equal(page.deleteWithUnbind.mock.callCount(), expectedDeleteCalls);
};

test('打开删除弹窗时发现端点已同名重建，刷新列表并禁用确认', async (t) => {
  const page = await renderEndpointDelete(t, oldEndpoint, { preview: newImpact });
  await assertReplacedEndpointBlocked(page, 0);
  assert.equal(page.refresh.mock.callCount(), 1);
});

test('提交旧预览时发现端点已同名重建，禁用二次确认', async (t) => {
  for (const scenario of [{ id: 1 }, { id: undefined }, { id: 1, refreshError: new Error('刷新列表失败') }]) {
    const page = await renderEndpointDelete(t, { ...oldEndpoint, id: scenario.id }, {
      preview: oldImpact,
      refreshError: scenario.refreshError,
      submit: async () => ({ stale: true, current_impact: newImpact })
    });
    assert.equal(page.confirm.disabled, false);
    await page.submit();
    await assertReplacedEndpointBlocked(page, 1);
    assert.deepEqual(page.deleteWithUnbind.mock.calls[0].arguments, [oldEndpoint.name, oldImpact.impact_token]);
  }
});

test('端点身份相同时，影响变化后可用新指纹二次确认', async (t) => {
  const refreshedImpact = { ...oldImpact, impact_token: 'refreshed' };
  const page = await renderEndpointDelete(t, oldEndpoint, {
    preview: oldImpact,
    submit: async (_, token) => token === oldImpact.impact_token
      ? { stale: true, current_impact: refreshedImpact }
      : { deleted: true }
  });
  await page.submit();
  assert.equal(page.confirm.disabled, false);
  assert.equal(page.dialog.impact, refreshedImpact);
  await page.submit();
  assert.equal(page.dialog, null);
  assert.deepEqual(page.deleteWithUnbind.mock.calls[1].arguments, [oldEndpoint.name, refreshedImpact.impact_token]);
});
