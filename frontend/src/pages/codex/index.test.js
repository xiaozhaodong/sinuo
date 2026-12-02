import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const pageSourcePath = join(here, 'index.jsx');
const cardSourcePath = resolve(here, '../../components/codex-access/CodexSubscriptionProxyCard.jsx');
const accountPoolSourcePath = resolve(here, '../account-pool/index.jsx');
const accountPoolHeaderSourcePath = resolve(here, '../account-pool/components/PageHeader.jsx');
const appSourcePath = resolve(here, '../../App.jsx');
const navigationSourcePath = resolve(here, '../../components/layout/navigation.js');
const routingWorkspaceSourcePath = resolve(here, '../../components/model-routing/ModelRoutingWorkspace.jsx');
const routingInteractionSourcePath = resolve(here, '../../components/model-routing/useRoutingWorkspace.js');

test('Codex 管理页按顺序承载账号池、客户端接入、模型路由、模型目录、调度编排与图像生成', async () => {
  const source = await readFile(pageSourcePath, 'utf8');
  const tabs = source.match(/const TABS = \[([\s\S]*?)\];/)[1];

  assert.match(source, /label: '账号池'/);
  assert.deepEqual(
    [...tabs.matchAll(/id: '([\w-]+)'/g)].map((match) => match[1]),
    ['accounts', 'client-access', 'routing', 'models', 'schedule', 'images']
  );
  assert.match(source, /label: '客户端接入'/);
  assert.match(source, /<AccountPoolPage embedded active=\{activeTab === 'accounts'\} headerTarget=\{accountActionsTarget\}[^>]*\/>/);
  assert.match(source, /<CodexSubscriptionProxyCard[\s\S]*active=\{activeTab === 'client-access'\}[\s\S]*headerTarget=\{clientAccessActionsTarget\}[\s\S]*\/>/);
  assert.doesNotMatch(source, /id:\s*'session-sync'/);
  assert.match(source, /<PageToolbar>[\s\S]*<PageTabs tabs=\{TABS\}[\s\S]*<\/PageToolbar>/);
  assert.match(source, /role="tabpanel"/);
});

test('客户端接入页融合会话历史与工具栏刷新，全局通知走 Toast 与侧边栏待办徽标', async () => {
  const [pageSource, cardSource, appSource, sidebarSource] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(cardSourcePath, 'utf8'),
    readFile(appSourcePath, 'utf8'),
    readFile(resolve(here, '../../components/layout/Sidebar.jsx'), 'utf8')
  ]);

  assert.match(pageSource, /ref=\{setClientAccessActionsTarget\}[^>]*hidden=\{activeTab !== 'client-access'\}/);
  assert.match(pageSource, /if \(activeTab === 'client-access' && !clientAccessVisited\) setClientAccessVisited\(true\)/);
  assert.match(cardSource, /headerTarget && active && createPortal\(/);
  assert.match(cardSource, /CodexHistorySection/);
  assert.match(cardSource, /CodexStandardAccessView/);
  assert.match(cardSource, /UnfinishedBatchesCallout/);
  assert.match(cardSource, /CodexHistoryLicenseFooter/);
  assert.doesNotMatch(appSource, /<CodexClientAccessNotice/);
  assert.match(sidebarSource, /useCodexClientAccess/);
  assert.match(sidebarSource, /待办/);
});

test('顶层导航保留原路由键，并支持设置页直达客户端接入', async () => {
  const appSource = await readFile(appSourcePath, 'utf8');
  const navigationSource = await readFile(navigationSourcePath, 'utf8');

  assert.match(navigationSource, /\{ name: 'account-pool', label: 'Codex', shortcut: '5' \}/);
  assert.match(appSource, /const \[activeCodexTab, setActiveCodexTab\] = useState\('accounts'\)/);
  assert.match(appSource, /setActiveCodexTab\('client-access'\)/);
  assert.match(appSource, /setActiveTab\('account-pool'\)/);
  assert.match(appSource, /<SettingsPage onNavigateToCodexAccess=\{navigateToCodexAccess\}/);
});

test('页签隐藏已挂载面板，并将账号池 portal 可见性绑定到当前页签', async () => {
  const source = await readFile(pageSourcePath, 'utf8');
  const accountPoolSource = await readFile(accountPoolSourcePath, 'utf8');

  assert.match(source, /hidden=\{activeTab !== 'accounts'\}/);
  assert.match(source, /hidden=\{activeTab !== 'client-access'\}/);
  assert.match(source, /clientAccessVisited/);
  assert.match(source, /setClientAccessVisited\(true\)/);
  assert.doesNotMatch(source, /activeTab === 'accounts'\s*&&\s*<AccountPoolPage/);

  assert.match(accountPoolSource, /useNotice\(\{\s*enabled:\s*active\s*\}\)/);
  assert.match(accountPoolSource, /open=\{active && Boolean\(sharedDrawerRow\)\}/);
  assert.doesNotMatch(accountPoolSource, /schedulerDrawerOpen|SchedulerDrawer/);
  assert.doesNotMatch(accountPoolSource, /CodexModelRoutingDrawer|codexModelRoutingOpen|modelRoutingOpenRequest/);
  assert.match(accountPoolSource, /open=\{active && accountModalOpen\}/);
  assert.match(accountPoolSource, /deleteTarget=\{active \? deleteTarget : null\}/);
});

test('模型路由首次访问挂载，独立加载账号并保留编辑器重挂载与路由试算', async () => {
  const [page, routing, workspace, interaction, table, app, header] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(join(here, 'routing/CodexRoutingPage.jsx'), 'utf8'),
    readFile(routingWorkspaceSourcePath, 'utf8'),
    readFile(routingInteractionSourcePath, 'utf8'),
    readFile(join(here, 'routing/CodexRoutingTable.jsx'), 'utf8'),
    readFile(appSourcePath, 'utf8'),
    readFile(accountPoolHeaderSourcePath, 'utf8')
  ]);
  assert.match(page, /hidden=\{activeTab !== 'routing'\}/);
  assert.match(page, /routingVisited && <CodexRoutingPage active=\{activeTab === 'routing'\} headerTarget=\{routingActionsTarget\} \/>/);
  assert.match(page, /if \(activeTab === 'routing' && !routingVisited\) setRoutingVisited\(true\)/);
  assert.match(routing, /fetchUpstreamAccounts\(\)/);
  assert.match(routing, /ModelRoutingWorkspace/);
  assert.match(workspace, /headerTarget && active && createPortal\(toolbar, headerTarget\)/);
  assert.match(workspace, /active && actions.editor && <RoutingEditor/);
  assert.match(workspace, /<Editor key=\{actions.editor.assignment_id \?\? 'new'\}/);
  assert.match(routing, /Editor: CodexBindingEditor/);
  assert.match(routing, /TestBox: CodexRouteTestBox/);
  assert.match(workspace, /<TestBox \{\.\.\.memberProps\} result=\{result\}/);
  assert.match(workspace, /label: '路由试算'/);
  assert.match(workspace, /useListKeyboard/);
  assert.match(interaction, /useContextMenu/);
  for (const label of ['编辑…', '恢复自动', '删除…', '复制为新映射…']) assert.ok(interaction.includes(label));
  assert.match(table, /<RoutingTable/);
  assert.doesNotMatch(table, /CustomSelect/);
  assert.match(app, /navigateToCodexModelRouting[\s\S]*setActiveCodexTab\('routing'\)/);
  assert.doesNotMatch(page, /modelRoutingOpenRequest/);
  assert.doesNotMatch(header, /onOpenCodexModelRouting|label="模型路由"/);
});

test('调度编排根据 Codex 路由状态显示接管提示，并跳回模型路由', async () => {
  const [page, schedule] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(join(here, 'schedule/CodexSchedulePage.jsx'), 'utf8')
  ]);
  assert.match(schedule, /fetchModelRoutingSettings\(\)/);
  assert.match(schedule, /subscribeToEvent\('model-routing:update'/);
  assert.match(schedule, /setEnabled\(settings.codex_enabled\)/);
  assert.match(schedule, /\{modelRoutingEnabled && \(/);
  assert.match(schedule, /模型路由已接管 <code>\/v1\/responses<\/code>/);
  assert.match(schedule, /onClick=\{onOpenModelRouting\}>前往模型路由 →/);
  assert.match(page, /onOpenModelRouting=\{\(\) => handleTabChange\('routing'\)\}/);
});

test('嵌入账号池时只隐藏重复标题，账号操作以工具栏按钮保留', async () => {
  const source = await readFile(accountPoolHeaderSourcePath, 'utf8');

  assert.match(source, /!embedded &&/);
  assert.match(source, /<ToolbarButton icon=\{Plus\} title="新增账号"/);
  assert.match(source, /<ToolbarButton icon=\{RefreshCw\} title="刷新数据"/);
  assert.doesNotMatch(source, /onOpenScheduler|label="调度编排"/);
});

test('一次性接入地址继续由客户端接入卡片内存承载', async () => {
  const source = await readFile(cardSourcePath, 'utf8');

  assert.match(source, /buildSubscriptionProxyAccessURL/);
  assert.match(source, /secret:/);
  assert.match(source, /listenAddressKey\(config\)/);
});

test('隐私读取失败只降级隐私区块，不阻断代理控制', async () => {
  const source = await readFile(cardSourcePath, 'utf8');

  assert.doesNotMatch(source, /Promise\.all\(\[\s*getCodexSubscriptionProxyConfig\(\)[\s\S]{0,200}getPrivacySettings\(\)/);
  assert.match(source, /const loadPrivacy = useCallback/);
  assert.match(source, /setPrivacyError/);
});

test('模型目录首次访问挂载并保留页签状态，工具栏按当前页签投送', async () => {
  const [source, modelsSource, accountPoolSource, headerSource] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(join(here, 'models/CodexModelsPage.jsx'), 'utf8'),
    readFile(accountPoolSourcePath, 'utf8'),
    readFile(accountPoolHeaderSourcePath, 'utf8')
  ]);
  assert.match(source, /label: '模型目录'/);
  assert.match(source, /hidden=\{activeTab !== 'models'\}/);
  assert.match(source, /useState\(activeTab === 'models'\)/);
  assert.match(source, /setModelsVisited\(true\)/);
  assert.match(source, /modelsVisited && <CodexModelsPage active=\{activeTab === 'models'\} headerTarget=\{modelsActionsTarget\} \/>/);
  assert.match(modelsSource, /headerTarget && active && createPortal\(/);
  assert.doesNotMatch(accountPoolSource, /CodexModelsPanel|codexModelsOpen|onOpenCodexModels/);
  assert.doesNotMatch(headerSource, /title="Codex 模型"|onOpenCodexModels/);
});

test('调度编排排在图像生成之前并首次访问挂载，隐藏时保留视图并投送工具栏', async () => {
  const source = await readFile(pageSourcePath, 'utf8');
  assert.match(source, /id: 'models'[\s\S]*\{ id: 'schedule', label: '调度编排' \}[\s\S]*id: 'images'/);
  assert.match(source, /useState\(activeTab === 'schedule'\)/);
  assert.match(source, /if \(nextTab === 'schedule'\) setScheduleVisited\(true\)/);
  assert.match(source, /if \(activeTab === 'schedule' && !scheduleVisited\) setScheduleVisited\(true\)/);
  assert.match(source, /scheduleVisited && <CodexSchedulePage active=\{activeTab === 'schedule'\}/);
  assert.match(source, /id="codex-panel-schedule" role="tabpanel" aria-labelledby="codex-tab-schedule" hidden=\{activeTab !== 'schedule'\}/);
  assert.match(source, /ref=\{setScheduleActionsTarget\}[\s\S]*?hidden=\{activeTab !== 'schedule'\}/);
});

test('两个页签共用一个账号与快照数据 hook，并可跳回账号池查看本组', async () => {
  const [source, dataSource, accountSource] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(join(here, 'useCodexPoolData.js'), 'utf8'),
    readFile(accountPoolSourcePath, 'utf8')
  ]);
  assert.match(source, /useCodexPoolData\(\{ enabled: activeTab === 'accounts' \|\| activeTab === 'schedule' \}\)/);
  assert.match(source, /<AccountPoolPage[^>]*poolData=\{poolData\}/);
  assert.match(source, /<CodexSchedulePage[^>]*poolData=\{poolData\}/);
  assert.match(dataSource, /useAccountPoolAccounts\(\)/);
  assert.match(dataSource, /useLatestScheduleSnapshot\(\{ showNotice, enabled \}\)/);
  assert.match(dataSource, /useNotice\(\{ enabled \}\)/);
  assert.doesNotMatch(accountSource, /useAccountPoolAccounts|useLatestScheduleSnapshot/);
  assert.match(source, /setInventoryViewRequest\(\{ type: 'focus-group', groupKey, requestId: Date\.now\(\) \}\);\s*handleTabChange\('accounts'\)/);
});

test('调度页面轮询不改变刷新加载态，检查器无副标题，列表时间和右键规则共用', async () => {
  const [page, inspector, table] = await Promise.all([
    readFile(join(here, 'schedule/CodexSchedulePage.jsx'), 'utf8'),
    readFile(join(here, 'schedule/SchedulerInspector.jsx'), 'utf8'),
    readFile(join(here, 'schedule/SchedulerGroupsTable.jsx'), 'utf8')
  ]);
  assert.match(page, /headerTarget && active && createPortal\(toolbar, headerTarget\)/);
  assert.match(page, /loading=\{loading \|\| refreshing\}/);
  assert.match(page, /Promise\.all\(\[loadData\(\{ silent: true \}\), loadLatestScheduleSnapshot\(\{ silent: true \}\)\]\)/);
  assert.doesNotMatch(page, /setInterval/);
  assert.doesNotMatch(inspector, /subtitle=/);
  assert.match(inspector, /PropertyList labelWidth=\{96\}/);
  assert.match(inspector, /formatTimestamp\(time\)/);
  assert.match(page, /formatListTimestamp\(updatedAt\)/);
  assert.match(table, /formatListTimestamp\(account\.lastSuccessAt\)/);
  assert.doesNotMatch(table, /aria-selected/);
  assert.match(page, /useContextMenu/);
  assert.match(page, /buildAccountActionState\(account, group, actions\.busyKey\)/);
  assert.match(table, /buildAccountActionState\(account, group, actions\.busyKey\)/);
});

test('图像生成页签首次访问挂载并保留草稿，复用设置控件和可见工具栏', async () => {
  const [source, imagesSource] = await Promise.all([
    readFile(pageSourcePath, 'utf8'),
    readFile(join(here, 'images/CodexImagesPage.jsx'), 'utf8')
  ]);

  assert.match(source, /id: 'schedule'[\s\S]*\{ id: 'images', label: '图像生成' \}/);
  assert.match(source, /useState\(activeTab === 'images'\)/);
  assert.match(source, /if \(nextTab === 'images'\) setImagesVisited\(true\)/);
  assert.match(source, /ref=\{setImagesActionsTarget\}[^>]*hidden=\{activeTab !== 'images'\}/);
  assert.match(source, /id="codex-panel-images"[\s\S]*?role="tabpanel"[\s\S]*?aria-labelledby="codex-tab-images"[\s\S]*?hidden=\{activeTab !== 'images'\}/);
  assert.match(source, /imagesVisited && <CodexImagesPage active=\{activeTab === 'images'\} headerTarget=\{imagesActionsTarget\} \/>/);
  assert.match(imagesSource, /import SettingItem from '@pages\/settings\/components\/SettingItem\.jsx'/);
  assert.match(imagesSource, /<SettingItem key=\{setting\.key\} setting=\{setting\} value=\{currentValue\(setting\)\} onChange=\{handleChange\} disabled=\{saving\} \/>/);
  assert.match(imagesSource, /headerTarget && active && createPortal\(toolbar, headerTarget\)/);
  assert.match(imagesSource, /useNotice\(\{ enabled: active \}\)/);
  assert.match(imagesSource, /resolveErrorMessage\(err, '保存失败'\)/);
  assert.doesNotMatch(imagesSource, /err\.message\s*\|\|/);
  assert.doesNotMatch(imagesSource, /subscribeToEvent|setInterval|setTimeout/);
});

test('图像配置保存和恢复默认后静默读回，首次加载与手动重载保留加载态', async () => {
  const source = await readFile(join(here, 'images/CodexImagesPage.jsx'), 'utf8');
  const loader = source.match(/const loadSettings = useCallback\(async \(\{ silent = false \} = \{\}\) => \{([\s\S]*?)\n  \}, \[isWails\]\);/);

  assert.ok(loader);
  assert.match(loader[1], /if \(!silent\) setLoading\(true\);/);
  assert.equal([...loader[1].matchAll(/setLoading\(true\)/g)].length, 1);
  for (const handler of ['handleSave', 'handleReset']) {
    const body = source.match(new RegExp(`const ${handler} = async \\(\\) => \\{([\\s\\S]*?)\\n  \\};`));
    assert.ok(body);
    assert.match(body[1], /await loadSettings\(\{ silent: true \}\)/);
  }
  assert.match(source, /useEffect\(\(\) => \{\s*loadSettings\(\);/);
  assert.match(source, /const handleReload = async \(\) => \{[\s\S]*?await loadSettings\(\);\n  \};/);
  assert.match(source, /onRetry=\{loadSettings\}/);
});
