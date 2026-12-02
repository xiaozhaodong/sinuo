import { testModelRouting, createModelRouteBinding, deleteModelRouteBinding, fetchEndpointRecords, fetchEndpoints, fetchEndpointStorageStatus, fetchModelRouteBindings, updateModelRouteBinding, updateModelRoutingSettings } from '@utils/api.js';
import { getSettingsByCategory } from '@utils/wailsApi.js';
import { bindingDisplayName, isWebToolsBinding, patchBindingPayload } from '../../endpoints/utils/modelRouting.js';
import ModelBindingDialog from '../../endpoints/components/model-routing/ModelBindingDialog.jsx';
import RouteTestBox from '../../endpoints/components/model-routing/RouteTestBox.jsx';
import ClaudeRoutingTable from './ClaudeRoutingTable.jsx';
import ClaudeRoutingInspector from './ClaudeRoutingInspector.jsx';
import { claudeRoutingMember, sortClaudeBindings } from './routingView.js';
import { CLAUDE_MODELS_CATEGORY, CLAUDE_MODELS_KEY, parseClaudeCatalog } from '../models/claudeModelCatalog.js';
import ModelRoutingWorkspace from '@components/model-routing/ModelRoutingWorkspace.jsx';

const fetchRoutingEndpoints = async () => {
  const storage = await fetchEndpointStorageStatus();
  if (storage.enabled) return fetchEndpointRecords();
  return (await fetchEndpoints()).endpoints;
};

const fetchRoutingData = async () => {
  const [bindings, members] = await Promise.all([fetchModelRouteBindings(), fetchRoutingEndpoints()]);
  return { bindings: sortClaudeBindings(bindings), members };
};

const fetchCatalog = async () => {
  const settings = await getSettingsByCategory(CLAUDE_MODELS_CATEGORY);
  return parseClaudeCatalog(settings.find((setting) => setting.key === CLAUDE_MODELS_KEY)?.value).models;
};

const enableConfirmation = (bindings) => ({
  title: '开启模型路由',
  message: bindings.length > 0
    ? `当前 ${bindings.length} 条模型映射均已停用，开启后按模型调度的请求会返回 422。仍要开启吗？`
    : '当前没有模型映射，开启后按模型调度的请求会返回 422。仍要开启吗？',
  confirmText: '仍要开启'
});

const deleteConfirmation = (binding) => (isWebToolsBinding(binding)
  ? { title: '删除联网工具映射', message: '确定删除联网工具映射吗？删除后带 web_search / web_fetch 的请求会改按模型映射调度。' }
  : { title: '删除模型映射', message: `确定删除模型「${binding.model}」的映射吗？删除后该模型的请求会返回未分配错误。` });

const config = {
  api: {
    fetchData: fetchRoutingData,
    fetchCatalog,
    createBinding: createModelRouteBinding,
    updateBinding: updateModelRouteBinding,
    deleteBinding: deleteModelRouteBinding,
    updateSettings: updateModelRoutingSettings,
    testRouting: testModelRouting
  },
  buildPatch: patchBindingPayload,
  bindingDisplayName,
  isSpecial: isWebToolsBinding,
  targetField: 'route_target',
  emptyTarget: '',
  targetFallback: (name) => name,
  getMembers: (binding, { endpointByName }) => binding.endpoints.map((endpoint) => claudeRoutingMember(endpoint, endpointByName.get(endpoint.name))),
  settingsField: 'claude_enabled',
  statusField: 'claude_status',
  loadFailureEnabledMessage: '模型路由已启用，Claude 请求会返回 422。请修复配置后重新加载。',
  loadFailureDisabledMessage: 'Claude 请求按全局端点策略调度。请修复配置后重新加载。',
  noEnabledMessage: '没有启用中的模型映射。按模型调度的 Claude 请求会返回 422。',
  switchLabel: '启用 Claude 模型路由',
  enabledMessage: 'Claude 请求按模型选择端点，端点页的全局手动路由暂不参与。',
  disabledMessage: 'Claude 请求按端点页的全局调度策略执行。',
  listLabel: 'Claude 模型路由列表',
  inspectorLabel: 'Claude 模型路由检查器',
  enableConfirmation,
  deleteConfirmation,
  memberProps: (members) => ({ endpointByName: new Map(members.map((endpoint) => [endpoint.name, endpoint])) }),
  editorMembersProp: 'endpoints',
  Table: ClaudeRoutingTable,
  Inspector: ClaudeRoutingInspector,
  TestBox: RouteTestBox,
  Editor: ModelBindingDialog
};

const ClaudeRoutingPage = ({ active = true, headerTarget = null }) => <ModelRoutingWorkspace active={active} headerTarget={headerTarget} config={config} />;

export default ClaudeRoutingPage;
