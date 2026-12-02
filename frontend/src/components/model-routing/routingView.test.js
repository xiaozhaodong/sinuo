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
  splitRoutingMembers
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

test('路由成员按上限拆分，溢出色调按 rose、amber、slate 降级', () => {
  const members = [
    { key: 'a', tone: 'tone-emerald' },
    { key: 'b', tone: 'tone-amber' },
    { key: 'c', tone: 'tone-rose' },
    { key: 'd', tone: 'tone-emerald' }
  ];
  assert.deepEqual(splitRoutingMembers(members), { visible: members.slice(0, 3), hidden: members.slice(3), overflowTone: 'tone-slate' });
  assert.deepEqual(splitRoutingMembers(members, 2), { visible: members.slice(0, 2), hidden: members.slice(2), overflowTone: 'tone-rose' });
  assert.deepEqual(splitRoutingMembers(members.slice(0, 2), 2), { visible: members.slice(0, 2), hidden: [], overflowTone: '' });
  assert.deepEqual(splitRoutingMembers(members.slice(0, 1), 2), { visible: members.slice(0, 1), hidden: [], overflowTone: '' });
  assert.equal(splitRoutingMembers([
    { key: 'a', tone: 'tone-emerald' },
    { key: 'b', tone: 'tone-amber' },
    { key: 'c', tone: 'tone-emerald' }
  ], 1).overflowTone, 'tone-amber');
  assert.equal(splitRoutingMembers([
    { key: 'a', tone: 'tone-emerald' },
    { key: 'b', tone: 'tone-emerald' },
    { key: 'c', tone: 'tone-slate' }
  ], 1).overflowTone, 'tone-slate');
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
