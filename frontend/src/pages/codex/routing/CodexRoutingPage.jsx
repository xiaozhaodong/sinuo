import { createCodexModelRouteBinding, deleteCodexModelRouteBinding, fetchCodexModelRouteBindings, fetchUpstreamAccounts, testCodexModelRouting, updateCodexModelRouteBinding, updateModelRoutingSettings } from '@utils/api.js';
import { getCodexModelCatalog } from '@utils/wailsApi.js';
import CodexBindingEditor from '../../account-pool/components/CodexBindingEditor.jsx';
import CodexRouteTestBox from '../../account-pool/components/CodexRouteTestBox.jsx';
import CodexRoutingTable from './CodexRoutingTable.jsx';
import CodexRoutingInspector from './CodexRoutingInspector.jsx';
import { accountId, codexBindingDisplayName, codexBindingPayload, codexRoutingMember, isCodexSearchBinding, sortCodexBindings } from './codexRoutingView.js';
import ModelRoutingWorkspace from '@components/model-routing/ModelRoutingWorkspace.jsx';

const fetchRoutingData = async () => {
  const [bindings, accounts] = await Promise.all([fetchCodexModelRouteBindings(), fetchUpstreamAccounts()]);
  return { bindings: sortCodexBindings(bindings), members: accounts };
};

const fetchCatalog = async () => (await getCodexModelCatalog()).models;

const enableConfirmation = () => ({
  title: '开启 Codex 模型路由',
  message: '当前没有启用中的 Codex 模型路由，开启后未绑定模型会返回 400。仍要开启吗？',
  confirmText: '仍要开启'
});

const deleteConfirmation = (binding) => isCodexSearchBinding(binding) ? ({
  title: '删除联网搜索映射',
  message: '删除后联网搜索请求恢复按账号池编排调度（只用 ChatGPT OAuth 账号）。'
}) : ({
  title: '删除模型路由',
  message: `确定删除模型「${binding.model}」的路由吗？`
});

const config = {
  api: {
    fetchData: fetchRoutingData,
    fetchCatalog,
    createBinding: createCodexModelRouteBinding,
    updateBinding: updateCodexModelRouteBinding,
    deleteBinding: deleteCodexModelRouteBinding,
    updateSettings: updateModelRoutingSettings,
    testRouting: testCodexModelRouting
  },
  buildPatch: codexBindingPayload,
  bindingDisplayName: codexBindingDisplayName,
  isSpecial: isCodexSearchBinding,
  specialAlwaysActive: true,
  targetField: 'route_target_account_id',
  emptyTarget: 0,
  targetFallback: (id) => id ? `#${id}` : '',
  getMembers: (binding, { accountById }) => binding.account_ids.map((id) => codexRoutingMember(binding, id, accountById.get(Number(id)))),
  settingsField: 'codex_enabled',
  statusField: 'codex_status',
  loadFailureEnabledMessage: '模型路由已启用，按模型调度和独立联网搜索的请求会返回 400。请修复配置后重新加载。',
  loadFailureDisabledMessage: 'Codex 请求按全局账号池编排，独立联网搜索使用 OAuth 账号。请修复配置后重新加载。',
  noEnabledMessage: '没有启用中的模型映射。按模型调度的 Codex 请求会返回 400。',
  switchLabel: '启用 Codex 模型路由',
  enabledMessage: 'Codex 请求按模型映射选择账号。联网搜索独立生效。',
  disabledMessage: 'Codex 请求按账号池编排。联网搜索独立生效。',
  listLabel: 'Codex 模型路由列表',
  inspectorLabel: 'Codex 模型路由检查器',
  enableConfirmation,
  deleteConfirmation,
  memberProps: (members) => ({ accountById: new Map(members.map((account) => [accountId(account), account])) }),
  editorMembersProp: 'accounts',
  Table: CodexRoutingTable,
  Inspector: CodexRoutingInspector,
  TestBox: CodexRouteTestBox,
  Editor: CodexBindingEditor
};

const CodexRoutingPage = ({ active = true, headerTarget = null }) => <ModelRoutingWorkspace active={active} headerTarget={headerTarget} config={config} />;

export default CodexRoutingPage;
