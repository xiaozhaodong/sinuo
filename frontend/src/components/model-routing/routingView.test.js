import test from 'node:test';
import assert from 'node:assert/strict';
import {
  canCreateFromRoutingTest,
  filterRoutingBindings,
  isRoutingDormant,
  routingCatalogEntries,
  routingCounts,
  routingFilters,
  routingHealth,
  routingOutcomeLabel,
  routingOutcomeTone,
  routingMemberState,
  routingMemberMarker,
  routingPoolSummary,
  canSetRoutingTarget
} from './routingView.js';

const bindings = [
  { assignment_id: 1, model: 'Claude-Opus', note: '主力', enabled: true },
  { assignment_id: 2, model: 'GPT-6', note: '备用', enabled: false }
];

test('路由筛选匹配模型、备注，并叠加启用状态', () => {
  assert.deepEqual(filterRoutingBindings(bindings, { query: ' OPUS ' }), [bindings[0]]);
  assert.deepEqual(filterRoutingBindings(bindings, { query: '主力', filter: 'enabled' }), [bindings[0]]);
  assert.deepEqual(filterRoutingBindings(bindings, { query: 'opus 主力' }), [bindings[0]]);
  assert.deepEqual(filterRoutingBindings(bindings, { query: 'gpt-6', filter: 'disabled' }), [bindings[1]]);
  assert.deepEqual(filterRoutingBindings(bindings, { query: '备用', filter: 'enabled' }), []);
  assert.deepEqual(filterRoutingBindings(bindings), bindings);
});

test('状态栏计数使用全量映射，不受筛选影响', () => {
  assert.deepEqual(routingCounts(bindings), { total: 2, enabled: 1, disabled: 1 });
  assert.deepEqual(routingCounts([]), { total: 0, enabled: 0, disabled: 0 });
});

test('搜索覆盖模型、成员姓名和 #ID，需处理筛选只包含会阻断请求的红色行', () => {
  const [model, disabled] = bindings;
  const special = { assignment_id: 3, target_model: 'DeepSeek-Flash', enabled: true };
  const rows = [model, disabled, special];
  const rowDetails = new Map([
    [1, { health: { level: 'warn' }, members: [{ name: '备用账号', reference: '#27' }] }],
    [2, { health: { level: 'disabled' }, members: [] }],
    [3, { health: { level: 'danger' }, members: [{ name: 'Relay-EU', reference: '#36' }] }]
  ]);
  assert.deepEqual(filterRoutingBindings(rows, { query: 'flash', rowDetails }), [special]);
  assert.deepEqual(filterRoutingBindings(rows, { query: ' RELAY-EU ', rowDetails }), [special]);
  assert.deepEqual(filterRoutingBindings(rows, { query: '备用账号', rowDetails }), [model]);
  assert.deepEqual(filterRoutingBindings(rows, { query: '#27', filter: 'attention', rowDetails }), []);
  assert.deepEqual(filterRoutingBindings(rows, { query: '#36', filter: 'attention', rowDetails }), [special]);
  assert.deepEqual(filterRoutingBindings(rows, { filter: 'attention', rowDetails }), [special]);
  assert.equal(routingFilters(2).at(-1).label, '需处理 2');
  assert.equal(routingFilters(0).at(-1).label, '需处理');
});

test('健康状态区分正确的手动目标、所有成员不可用以及部分降级', () => {
  const active = { enabled: true, route_mode: 'auto' };
  const available = { id: 1, schedulable: true, fixedUsable: true, preferredUsable: true };
  const paused = { id: 2, fixedUsable: true };
  const blocked = { id: 3, label: '冷却中' };
  assert.equal(routingHealth(active, []).level, 'danger');
  assert.equal(routingHealth(active, [paused]).level, 'danger');
  assert.equal(routingHealth(active, [available, blocked]).level, 'warn');
  assert.equal(routingHealth(active, [available]).level, 'ok');
  assert.equal(routingHealth({ ...active, enabled: false }, []).level, 'disabled');
  const fixed = { ...active, route_mode: 'manual_fixed' };
  assert.equal(routingHealth(fixed, [paused], 2, '暂停成员').level, 'ok');
  assert.equal(routingHealth(fixed, [{ ...available, probeWarning: true }], 1, '探测失败').level, 'warn');
  assert.equal(routingHealth(fixed, [{ ...available, probeWarning: true }], 1, '探测失败').fixedBlocked, undefined);
  assert.equal(routingHealth(fixed, [available, blocked], 3, '备用').fixedBlocked, true);
  assert.match(routingHealth(fixed, [available], 3, '缺失').reason, /固定目标.*缺失.*不可用/);
  const preferredUnavailable = routingHealth({ ...active, route_mode: 'manual_preferred' }, [available, paused], 2);
  assert.equal(preferredUnavailable.level, 'warn');
  assert.equal(preferredUnavailable.reason, '优选目标当前不可用，将尝试其余成员');
  const preferredPartial = routingHealth({ ...active, route_mode: 'manual_preferred' }, [available, blocked], 1);
  assert.equal(preferredPartial.level, 'warn');
  assert.equal(preferredPartial.reason, '部分成员当前不可参与调度');
  assert.equal(routingHealth(active, [{ ...available, probeWarning: true }]).level, 'warn');
});

test('只有总开关明确关闭才使依赖它的行休眠', () => {
  assert.equal(isRoutingDormant(undefined, false), false);
  assert.equal(isRoutingDormant(false, false, true), true);
  assert.equal(isRoutingDormant(false, true), true);
  assert.equal(isRoutingDormant(false, true, true), false);
});

test('目录匹配忽略大小写，试算只允许给缺少映射的普通模型新建', () => {
  const catalog = [{ id: 'gpt-6', enabled: true }, { id: 'next', enabled: true }, { id: 'retired', enabled: false }, { id: '' }];
  assert.deepEqual(routingCatalogEntries(catalog, bindings), [
    { id: 'gpt-6', enabled: true, bound: true }, { id: 'next', enabled: true, bound: false }, { id: 'retired', enabled: false, bound: false }
  ]);
  const result = { model: 'next', scope_kind: 'unassigned', unassigned_reason: 'model_routing_unassigned' };
  assert.equal(canCreateFromRoutingTest(result, ['GPT-6']), true);
  assert.equal(canCreateFromRoutingTest({ ...result, model: ' gpt-6 ' }, ['GPT-6']), false);
  assert.equal(canCreateFromRoutingTest({ ...result, scope_kind: 'global' }, []), false);
  assert.equal(canCreateFromRoutingTest({ ...result, unassigned_reason: 'model_routing_load_failed' }, []), false);
  assert.equal(canCreateFromRoutingTest({ ...result, model: 'server_tool:search' }, []), false);
});

test('最近命中保留所有旧结果文案，未知结果不被掩盖', () => {
  assert.equal(routingOutcomeLabel('quality_incomplete'), '响应不完整');
  assert.equal(routingOutcomeLabel('manual_fixed_blocked'), '固定目标不可用');
  assert.equal(routingOutcomeLabel('future_outcome'), 'future_outcome');
  assert.equal(routingOutcomeLabel(''), '—');
});

test('固定只看指定目标，优选回退只统计能自动调度的其余成员', () => {
  const normal = { id: 1, schedulable: true, fixedUsable: true, preferredUsable: true };
  const manual = { id: 2, fixedUsable: true, preferredUsable: true };
  const probe = { ...normal, id: 3, probeWarning: true };
  const cooling = { id: 4, tone: 'tone-amber', label: '冷却中' };
  const members = [normal, manual, probe, cooling];
  assert.deepEqual(members.map(routingMemberState), ['ok', 'manual', 'probe', 'limited']);
  const active = { enabled: true, route_mode: 'manual_fixed' };
  assert.equal(routingHealth(active, members, 2).available, 1);
  assert.equal(routingHealth(active, members, 4).available, 0);
  const pref = { ...active, route_mode: 'manual_preferred' };
  const degraded = routingHealth(pref, members, 4);
  assert.equal(degraded.preferredFallback, true);
  assert.equal(degraded.available, 2);
  assert.deepEqual(degraded.counts, { ok: 1, manual: 1, limited: 1, probe: 1, blocked: 0 });
  assert.equal(routingHealth(pref, members, 2).available, 3);
  assert.equal(routingHealth(pref, [manual, cooling], 4).level, 'danger');
  assert.equal(routingHealth(pref, [normal, manual], 1).level, 'ok');
  assert.equal(routingHealth({ ...active, enabled: false }, members, 4).level, 'disabled');
});

test('策略菜单和详情面板共用目标选择限制，暂停账号可固定但不可优选', () => {
  const paused = { selectable: true, paused: true };
  assert.equal(canSetRoutingTarget(paused, 'manual_fixed'), true);
  assert.equal(canSetRoutingTarget(paused, 'manual_preferred'), false);
  assert.equal(canSetRoutingTarget({ selectable: true, schedulable: false }, 'manual_preferred'), true);
  assert.equal(canSetRoutingTarget({ selectable: false }, 'manual_fixed'), false);
});

test('顺位点阵保留成员原状态和顺序，只有固定策略将其他成员置灰', () => {
  const members = [
    { id: 3, schedulable: true }, { id: 1, fixedUsable: true },
    { id: 2, tone: 'tone-amber' }, { id: 5, probeWarning: true }, { id: 4 }
  ];
  const markers = mode => members.map(member => routingMemberMarker(member, mode, 1));
  assert.deepEqual(markers('auto').map(marker => marker.state), ['ok', 'manual', 'limited', 'probe', 'blocked']);
  assert.equal(markers('auto').some(marker => marker.target), false);
  assert.deepEqual(markers('manual_preferred').map(marker => marker.state), ['ok', 'manual', 'limited', 'probe', 'blocked']);
  assert.deepEqual(markers('manual_fixed').map(marker => marker.state), ['inactive', 'manual', 'inactive', 'inactive', 'inactive']);
  for (const mode of ['manual_fixed', 'manual_preferred']) {
    assert.deepEqual(markers(mode).map(marker => marker.target), [false, true, false, false, false]);
    assert.deepEqual(routingMemberMarker(members[4], mode, 4), { state: 'blocked', target: true });
  }
});

test('点阵摘要区分可用数、固定阻断、优选回退、探测异常与未生效的映射', () => {
  const ok = { id: 1, schedulable: true, fixedUsable: true, preferredUsable: true };
  const probe = { ...ok, id: 2, probeWarning: true };
  const blocked = { id: 3 };
  const label = (mode, members, targetId, enabled = true, dormant = false) => {
    const health = routingHealth({ enabled, route_mode: mode }, members, targetId);
    return routingPoolSummary({ health, members, dormant }, mode).label;
  };
  assert.equal(label('auto', [ok]), '1/1 可用');
  assert.equal(label('auto', [ok, blocked, probe]), '2/3 可用');
  assert.equal(label('auto', [blocked]), '无可用成员');
  assert.equal(label('manual_fixed', [ok, blocked], 1), '固定就绪');
  assert.equal(label('manual_fixed', [ok, blocked], 3), '不回退');
  assert.equal(label('manual_fixed', [ok], 99), '不回退');
  assert.equal(label('manual_preferred', [ok, blocked, probe], 3), '可回退 2');
  assert.equal(label('manual_preferred', [ok, blocked], 1), '1/2 可用');
  assert.equal(label('manual_fixed', [probe], 2), '探测异常，仍会尝试');
  assert.equal(label('auto', [probe]), '探测异常，仍会尝试');
  assert.equal(label('manual_fixed', [blocked], 3, false), '已停用');
  assert.equal(label('manual_fixed', [blocked], 3, true, true), '休眠中');
});

test('路由结果色调覆盖成功、进行中、取消、失败和空值', () => {
  assert.equal(routingOutcomeTone('success'), 'success');
  assert.equal(routingOutcomeTone('pending'), 'neutral');
  assert.equal(routingOutcomeTone('cancelled'), 'neutral');
  assert.equal(routingOutcomeTone('quality_incomplete'), 'danger');
  assert.equal(routingOutcomeTone('future_outcome'), 'danger');
  assert.equal(routingOutcomeTone(''), '');
  assert.equal(routingOutcomeTone(null), '');
});
