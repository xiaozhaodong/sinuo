import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import useContextMenu from '@components/desktop/useContextMenu.jsx';
import { useShellLayout } from '@components/layout/shellLayoutContext.js';
import { resolveErrorMessage } from '@utils/errors.js';
import { filterRoutingBindings, isRoutingAttention, isRoutingDormant, routingCatalogEntries, routingCounts, routingHealth } from './routingView.js';

const useRoutingTest = (testRouting, revision, { autoRefresh = false, ready = false } = {}) => {
  const [test, setTest] = useState({ model: '', result: null, error: '', testing: false, revision: 0 });
  const request = useRef(0);
  const setModel = useCallback((model) => {
    ++request.current;
    setTest({ model, result: null, error: '', testing: false, revision: 0 });
  }, []);
  const run = useCallback(async (input) => {
    const model = input.trim();
    if (!model) return;
    const id = ++request.current;
    setTest({ model, result: null, error: '', testing: true, revision });
    try {
      const result = await testRouting(model);
      if (id === request.current) setTest({ model, result, error: '', testing: false, revision });
    } catch (failure) {
      if (id === request.current) setTest({ model, result: null, error: resolveErrorMessage(failure, '路由试算失败'), testing: false, revision });
    }
  }, [revision, testRouting]);
  const stale = Boolean(revision && (test.result || test.error) && test.revision !== revision);
  const refreshing = stale && autoRefresh && ready && Boolean(test.model.trim());
  useEffect(() => {
    if (!refreshing) return undefined;
    const model = test.model.trim();
    const id = ++request.current;
    let cancelled = false;
    Promise.resolve()
      .then(() => testRouting(model))
      .then(
        (result) => {
          if (!cancelled && id === request.current) setTest({ model, result, error: '', testing: false, revision });
        },
        (failure) => {
          if (!cancelled && id === request.current) {
            setTest({ model, result: null, error: resolveErrorMessage(failure, '路由试算失败'), testing: false, revision });
          }
        }
      );
    return () => { cancelled = true; };
  }, [refreshing, revision, test.model, testRouting]);
  return {
    model: test.model,
    result: stale ? null : test.result,
    error: stale ? '' : test.error,
    testing: test.testing || refreshing,
    setModel,
    run
  };
};

export const useRoutingWorkspace = ({ data, actions, confirm, config, memberProps }) => {
  const [query, setQuery] = useState('');
  const [filter, setFilter] = useState('all');
  const [selectedId, setSelectedId] = useState(null);
  const [inspectorTab, setInspectorTab] = useState('detail');
  const { contextMenu, openContextMenu } = useContextMenu();
  const openInspector = useShellLayout()?.openInspector;
  const test = useRoutingTest(config.api.testRouting, data.revision, { autoRefresh: inspectorTab === 'test', ready: data.ready && !data.readFailed });
  const enabled = data.settings?.[config.settingsField];
  const modelBindings = useMemo(() => data.bindings.filter((binding) => !config.isSpecial(binding)), [config, data.bindings]);
  const rowDetails = useMemo(() => new Map(data.bindings.map((binding) => {
    const members = config.getMembers(binding, memberProps);
    const targetId = binding[config.targetField];
    const targetName = members.find((member) => member.id === targetId)?.name || config.targetFallback(targetId);
    const special = config.isSpecial(binding);
    const dormant = isRoutingDormant(enabled, special, config.specialAlwaysActive);
    return [binding.assignment_id, { members, targetId, targetName, special, dormant, health: routingHealth(binding, members, targetId, targetName) }];
  })), [config, data.bindings, enabled, memberProps]);
  const catalog = useMemo(() => routingCatalogEntries(data.catalog, modelBindings), [data.catalog, modelBindings]);
  const unbound = catalog.filter((entry) => entry.enabled && !entry.bound);
  const attention = [...rowDetails.values()].filter((row) => isRoutingAttention(row.health)).length;
  const rows = filterRoutingBindings(data.bindings, { query, filter, displayName: config.bindingDisplayName, rowDetails });
  const selected = rows.find((binding) => binding.assignment_id === selectedId) || rows[0] || null;
  const disabled = actions.busy || data.loading || data.readFailed || !data.settings || !data.ready;
  const clearFilters = () => { setQuery(''); setFilter('all'); };
  const onSelect = (id) => { setSelectedId(id); setInspectorTab('detail'); };
  const onCreate = (model = '') => { if (!disabled) actions.setEditor({ model }); };
  const onEdit = (binding) => { if (!disabled) actions.setEditor(binding); };
  const onCopy = (binding) => { if (!disabled) actions.setEditor({ copyFrom: binding }); };
  const onTestModel = (model) => {
    openInspector?.();
    setInspectorTab('test');
    void test.run(model);
  };
  const onSetRoute = (binding, routeMode, targetId) => actions.patch(binding, { route_mode: routeMode, [config.targetField]: targetId });
  const onRestoreAuto = (binding) => onSetRoute(binding, 'auto', config.emptyTarget);
  const onToggle = async (enabled) => {
    if (enabled && routingCounts(modelBindings).enabled === 0 && !(await confirm(config.enableConfirmation(modelBindings)))) return;
    return actions.run(() => config.api.updateSettings({ [config.settingsField]: enabled }));
  };
  const onDelete = async (binding) => {
    if (!(await confirm({ ...config.deleteConfirmation(binding), confirmText: '确认删除', danger: true }))) return;
    return actions.run(() => config.api.deleteBinding(binding.assignment_id));
  };
  const onRowContextMenu = (event, binding) => {
    setSelectedId(binding.assignment_id);
    const special = config.isSpecial(binding);
    openContextMenu(event, [
      { label: '编辑…', disabled, onSelect: () => onEdit(binding) },
      !special && { label: '试算此模型', disabled: !data.ready, onSelect: () => onTestModel(binding.model) },
      { label: binding.enabled ? '停用' : '启用', disabled, onSelect: () => actions.patch(binding, { enabled: !binding.enabled }) },
      { label: '恢复自动', disabled: disabled || binding.route_mode === 'auto', onSelect: () => onRestoreAuto(binding) },
      !special && { label: '复制为新映射…', disabled, onSelect: () => onCopy(binding) },
      '-', { label: '删除…', danger: true, disabled, onSelect: () => onDelete(binding) }
    ]);
  };
  return {
    query, setQuery, filter, setFilter, clearFilters, rows, rowDetails, selected, disabled, enabled, attention, catalog, unbound, modelBindings,
    inspectorTab, setInspectorTab, test, onSelect, onCreate, onEdit, onCopy, onTestModel, onRestoreAuto, onSetRoute,
    onToggle, onDelete, onRowContextMenu, contextMenu
  };
};
