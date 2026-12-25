import { useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { AlertTriangle, Plus, RefreshCw, Route, X } from 'lucide-react';
import { useShellLayout } from '@components/layout/shellLayoutContext.js';
import { Button, LoadingSpinner } from '@components/ui';
import { ToolbarButton } from '@components/layout/ToolbarButton.jsx';
import ToolbarSearch from '@components/layout/ToolbarSearch.jsx';
import { Inspector, InspectorBody } from '@components/desktop/Inspector.jsx';
import { StatusBar, StatusItem, StatusSpacer } from '@components/desktop/StatusBar.jsx';
import ListEmpty from '@components/desktop/ListEmpty.jsx';
import Switch from '@components/desktop/Switch.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import useListKeyboard from '@components/desktop/useListKeyboard.js';
import useConfirm from '@hooks/useConfirm.js';
import { fetchModelRoutingSettings } from '@utils/api.js';
import { isWailsEnvironment, subscribeToEvent } from '@utils/wailsApi.js';
import { routingCounts, routingFilters } from './routingView.js';
import RoutingTestPanel from './RoutingTestPanel.jsx';
import { RoutingLegend } from './RoutingTableCells.jsx';
import './routingTable.css';
import { useRoutingData } from './useRoutingData.js';
import { useBindingActions } from './useBindingActions.js';
import { useRoutingWorkspace } from './useRoutingWorkspace.js';

const RoutingToolbar = ({ query, setQuery, data, actions, disabled, onCreate }) => (
  <div className="flex items-center gap-1">
    <ToolbarSearch value={query} onChange={setQuery} placeholder="搜索模型、备注或成员" width={196} />
    <ToolbarButton icon={RefreshCw} title="刷新模型路由" onClick={data.load} loading={data.loading} disabled={actions.busy || !data.ready} />
    <ToolbarButton icon={Plus} title="添加模型映射" onClick={() => onCreate()} disabled={disabled} />
  </div>
);

const RoutingSwitchBar = ({ enabled, filter, setFilter, disabled, onToggle, attention, config }) => {
  const statusMessage = enabled === undefined ? '路由状态尚未加载' : enabled ? config.enabledMessage : config.disabledMessage;
  return (
    <div className="flex shrink-0 flex-nowrap items-center gap-x-2.5 gap-y-1.5 border-b border-line bg-inspector px-3 py-1.5 @max-[560px]:flex-wrap">
      <Switch checked={enabled === true} label={config.switchLabel} disabled={disabled} onChange={onToggle} />
      <span className="shrink-0 whitespace-nowrap text-[12.5px] font-medium text-fg">启用模型路由</span>
      {typeof enabled === 'boolean' && (
        <span className={`inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-2 text-[11px] font-medium leading-[18px] ${enabled ? 'tone-emerald' : 'tone-slate'}`}>
          <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${enabled ? 'bg-success-solid' : 'bg-fg-subtle'}`} />
          {enabled ? '已生效' : '未生效 · 休眠中'}
        </span>
      )}
      <span className="min-w-0 flex-1 truncate text-[11.5px] text-fg-muted @max-[780px]:hidden" title={statusMessage}>
        {statusMessage}
      </span>
      <div className="ml-auto shrink-0"><SegmentedControl options={routingFilters(attention)} value={filter} onChange={setFilter} ariaLabel="映射筛选" /></div>
    </div>
  );
};

const RoutingNotices = ({ data, enabled, modelBindings, disabled, onCreate, config }) => {
  const loadFailed = data.settings?.[config.statusField] === 'load_failed';
  return (
    <>
      {loadFailed ? (
        <div role="alert" className="selectable flex shrink-0 items-start gap-2 border-b border-danger-line bg-danger-soft px-4 py-2 text-xs text-danger">
          <AlertTriangle size={14} className="shrink-0" />
          <span><b>配置加载失败。</b> {enabled ? config.loadFailureEnabledMessage : config.loadFailureDisabledMessage}</span>
        </div>
      ) : enabled && !data.readFailed && routingCounts(modelBindings).enabled === 0 && (
        <div role="alert" className="flex shrink-0 items-center gap-2 border-b border-warn-line bg-warn-soft px-4 py-2 text-xs text-warn">
          <AlertTriangle size={14} className="shrink-0" />
          <span className="min-w-0 flex-1">{config.noEnabledMessage}</span>
          <Button size="sm" variant="secondary" className="shrink-0" disabled={disabled} onClick={() => onCreate()}>立即添加映射</Button>
        </div>
      )}
      {data.error && (
        <div role="alert" className="selectable flex shrink-0 items-start gap-2 border-b border-danger-line bg-danger-soft px-4 py-2 text-xs text-danger">
          <AlertTriangle size={14} className="shrink-0" /><span className="min-w-0 flex-1">{data.error}</span>
          <button type="button" onClick={data.load} className="shrink-0 underline">重试</button>
        </div>
      )}
    </>
  );
};

const RoutingList = ({ active, data, enabled, rows, rowDetails, selectedId, memberProps, onSelect, onPatch, onSetRoute, onRestoreAuto, onRowContextMenu, onEdit, onCreate, clearFilters, disabled, config }) => {
  const listRef = useRef(null);
  const ids = useMemo(() => rows.map((binding) => binding.assignment_id), [rows]);
  const handleListKeyDown = useListKeyboard({ ids, selectedId, onSelect, containerRef: listRef });
  const Table = config.Table;
  const hasBindings = data.bindings.length > 0;
  const emptyAction = data.readFailed ? null : hasBindings
    ? <Button size="sm" variant="secondary" onClick={clearFilters}>清除筛选</Button>
    : <Button size="sm" icon={Plus} onClick={() => onCreate()} disabled={disabled}>添加模型映射</Button>;
  return (
    <div ref={listRef} tabIndex={0} onKeyDown={handleListKeyDown} aria-label={config.listLabel} className="routing-list min-h-0 flex-1 overflow-auto focus:outline-none">
      {!data.ready ? <ListEmpty title="桌面环境中可编辑模型路由" />
        : data.loading && !data.settings ? <LoadingSpinner text="加载模型路由..." />
          : rows.length > 0 ? <Table {...memberProps} active={active} bindings={rows} rowDetails={rowDetails} enabled={enabled}
            specialAlwaysActive={Boolean(config.specialAlwaysActive)} selectedId={selectedId} busy={disabled}
            onSetRoute={onSetRoute} onRestoreAuto={onRestoreAuto} onSelect={onSelect} onPatch={onPatch}
            onRowContextMenu={onRowContextMenu} onEdit={onEdit} />
            : <ListEmpty icon={Route} title={data.readFailed ? '模型路由加载失败' : hasBindings ? '没有匹配的映射' : '还没有模型映射'} description={data.readFailed ? '点击刷新重试。' : undefined} action={emptyAction} />}
    </div>
  );
};

const RoutingStatus = ({ active, data, rows, query, filter, busy, attention, setFilter, unbound, onCreate, disabled }) => {
  const counts = routingCounts(data.bindings);
  return (
    <StatusBar>
      <StatusItem label="映射" value={counts.total} />
      <span className="inline-flex gap-3.5 @max-[490px]:hidden">
        <StatusItem label="已启用" value={counts.enabled} /><StatusItem label="已停用" value={counts.disabled} />
      </span>
      {attention > 0 && <button type="button" aria-pressed={filter === 'attention'} className="shrink-0 font-medium text-danger hover:underline" onClick={() => setFilter(filter === 'attention' ? 'all' : 'attention')}>需处理 {attention}</button>}
      {(query.trim() || filter !== 'all') && <span className="@max-[400px]:hidden"><StatusItem label="筛选后" value={rows.length} /></span>}
      <StatusSpacer />
      {active && <RoutingLegend />}
      {unbound.length > 0 && <button type="button" title={`为 ${unbound[0].id} 添加映射`} className="shrink-0 text-accent hover:underline disabled:opacity-50" disabled={disabled} onClick={() => onCreate(unbound[0].id)}>模型目录未绑定 {unbound.length} 个</button>}
      {busy && <StatusItem value="保存中…" />}
    </StatusBar>
  );
};

const INSPECTOR_TABS = [{ value: 'detail', label: '详情' }, { value: 'test', label: '路由试算' }];

const RoutingInspector = ({ view, data, memberProps, actions, config, drawer }) => {
  const shell = useShellLayout();
  const Details = config.Inspector;
  const TestBox = config.TestBox;
  const { inspectorTab, setInspectorTab, selected, rowDetails, disabled, test, modelBindings, onCreate, onEdit, onCopy, onDelete, onTestModel, onRestoreAuto, onSetRoute } = view;
  const models = modelBindings.map((binding) => binding.model);
  let content = <InspectorBody><ListEmpty icon={Route} title="选择映射查看详情" /></InspectorBody>;
  if (inspectorTab === 'test') {
    content = (
      <InspectorBody>
        {data.ready ? (
          <RoutingTestPanel test={test} models={models} onCreate={onCreate} createDisabled={disabled}>
            {(result) => <TestBox {...memberProps} result={result} />}
          </RoutingTestPanel>
        ) : <ListEmpty title="路由试算需要桌面环境" />}
      </InspectorBody>
    );
  } else if (selected) {
    content = <Details {...memberProps} binding={selected} row={rowDetails.get(selected.assignment_id)} busy={disabled}
      onEdit={onEdit} onCopy={onCopy} onDelete={onDelete} onTestModel={onTestModel} onRestoreAuto={onRestoreAuto} onSetRoute={onSetRoute} onPatch={actions.patch} />;
  }
  return (
    <Inspector label={config.inspectorLabel} resizable={!drawer} autoDrawer={false}>
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line px-4 py-2">
        <SegmentedControl options={INSPECTOR_TABS} value={inspectorTab} onChange={setInspectorTab} ariaLabel="检查器视图" />
        {drawer ? <ToolbarButton icon={X} title="关闭详情面板" onClick={shell.toggleInspector} />
          : <span className="truncate text-[11px] text-fg-subtle">{inspectorTab === 'test' ? '本地干跑模拟' : '双击行快速编辑'}</span>}
      </div>
      {content}
    </Inspector>
  );
};

const RoutingEditor = ({ data, actions, config, catalog }) => {
  const Editor = config.Editor;
  const memberProps = { [config.editorMembersProp]: data.members };
  return (
    <Editor key={actions.editor.assignment_id ?? 'new'} {...memberProps}
      binding={actions.editor.assignment_id ? actions.editor : null} bindings={data.bindings}
      prefillModel={actions.editor.model} copySource={actions.editor.copyFrom} catalog={catalog}
      busy={actions.busy} saveError={actions.saveError} onClearSaveError={actions.clearSaveError}
      onSave={actions.save} onClose={() => actions.setEditor(null)} />
  );
};

// 依据工作区实际宽度切换，侧栏折叠后也能恢复并排布局。
const useRoutingDrawer = (active, workspace) => {
  const registerDrawer = useShellLayout()?.registerInspectorDrawer;
  const [compact, setCompact] = useState(false);
  useLayoutEffect(() => {
    if (!active || !registerDrawer) return;
    const root = workspace.current;
    const measure = () => setCompact(root.clientWidth < 960);
    const observer = new ResizeObserver(measure);
    observer.observe(root);
    measure();
    return () => observer.disconnect();
  }, [active, workspace, registerDrawer]);
  const drawer = active && compact && Boolean(registerDrawer);
  useLayoutEffect(() => {
    if (drawer) return registerDrawer();
  }, [drawer, registerDrawer]);
  return drawer;
};

const ModelRoutingWorkspace = ({ active = true, headerTarget = null, config }) => {
  const workspace = useRef(null);
  const drawer = useRoutingDrawer(active, workspace);
  const data = useRoutingData({ active, ready: isWailsEnvironment(), fetchSettings: fetchModelRoutingSettings, fetchData: config.api.fetchData, fetchCatalog: config.api.fetchCatalog, subscribe: subscribeToEvent });
  const actions = useBindingActions({ data, createBinding: config.api.createBinding, updateBinding: config.api.updateBinding, buildPatch: config.buildPatch });
  const { confirm, confirmDialog } = useConfirm();
  const memberProps = useMemo(() => config.memberProps(data.members), [config, data.members]);
  const view = useRoutingWorkspace({ data, actions, confirm, config, memberProps });
  const toolbar = <RoutingToolbar {...view} data={data} actions={actions} />;
  return (
    <div ref={workspace} className="motion-page relative flex min-h-0 min-w-0 flex-1 bg-surface" data-routing-drawer={drawer}>
      {headerTarget && active && createPortal(toolbar, headerTarget)}
      <div className="@container flex min-w-0 flex-1 flex-col">
        {!headerTarget && <div className="flex shrink-0 justify-end border-b border-line px-3 py-2">{toolbar}</div>}
        <RoutingSwitchBar {...view} data={data} config={config} />
        <RoutingNotices {...view} data={data} config={config} />
        <RoutingList {...view} active={active} data={data} config={config} memberProps={memberProps} selectedId={view.selected?.assignment_id ?? null} onPatch={actions.patch} />
        <RoutingStatus {...view} active={active} data={data} busy={actions.busy} />
      </div>
      <RoutingInspector view={view} drawer={drawer} data={data} config={config} memberProps={memberProps} actions={actions} />
      {active && view.contextMenu}
      {active && confirmDialog}
      {active && actions.editor && <RoutingEditor data={data} actions={actions} config={config} catalog={view.catalog} />}
    </div>
  );
};

export default ModelRoutingWorkspace;
