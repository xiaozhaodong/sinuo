import test from 'node:test';
import assert from 'node:assert/strict';
import { claudeRoutingMember, sortClaudeBindings } from './routingView.js';
import { filterRoutingBindings } from '../../../components/model-routing/routingView.js';
import { bindingDisplayName, patchBindingPayload } from '../../endpoints/utils/modelRouting.js';

const bindings = [
  { assignment_id: 1, model: 'Claude-Opus', note: '主力', enabled: true },
  { assignment_id: 2, kind: 'web_tools', model: '', enabled: false }
];

test('Claude 筛选由协议显示名保留联网工具标识', () => {
  const filter = (options) => filterRoutingBindings(bindings, { ...options, displayName: bindingDisplayName });
  assert.deepEqual(filter({ query: ' OPUS ' }), [bindings[0]]);
  assert.deepEqual(filter({ query: '主力', filter: 'enabled' }), [bindings[0]]);
  assert.deepEqual(filter({ query: 'web_fetch', filter: 'disabled' }), [bindings[1]]);
  assert.deepEqual(filter({ query: 'web_search', filter: 'enabled' }), []);
  assert.deepEqual(filter({}), bindings);
});

test('Claude 联网工具置顶，普通模型保持原顺序', () => {
  const anotherModel = { model: 'another' };
  const rows = [...bindings, anotherModel];
  assert.deepEqual(sortClaudeBindings(rows), [rows[1], rows[0], rows[2]]);
  assert.deepEqual(rows, [...bindings, anotherModel]);
});

test('Claude 多成员映射可一次修改策略和目标，并保留成员与备注', () => {
  const binding = { model: 'opus', enabled: true, endpoints: [{ name: 'a' }, { name: 'b' }], route_mode: 'auto', note: '保留' };
  const fixed = patchBindingPayload(binding, { route_mode: 'manual_fixed', route_target: 'b' });
  assert.deepEqual(fixed, { kind: 'model', model: 'opus', target_model: '', endpoints: ['a', 'b'], route_mode: 'manual_fixed', route_target: 'b', enabled: true, note: '保留' });
  const preferred = patchBindingPayload({ ...binding, route_mode: 'manual_fixed', route_target: 'b' }, { route_mode: 'manual_preferred', route_target: 'a' });
  assert.equal(preferred.route_target, 'a');
});

test('Claude 成员搜索使用端点记录 ID，主动探测失败只作提示不阻断，冷却和缺失才阻断', () => {
  const endpoint = { name: 'relay', status: 'auto_schedule_disabled', healthy: true };
  const manual = claudeRoutingMember(endpoint, { id: 27 });
  assert.equal(manual.reference, '#27');
  assert.equal(manual.schedulable, false);
  assert.equal(manual.preferredUsable, true);
  assert.equal(manual.fixedUsable, true);
  const cooling = claudeRoutingMember({ ...endpoint, cooldown_until: '2999-01-01', cooldown_reason: '上游暂不可用' });
  assert.equal(cooling.fixedUsable, false);
  assert.equal(cooling.label, '冷却中');
  assert.equal(cooling.detail, '上游暂不可用');
  const unhealthyAuto = claudeRoutingMember({ name: 'probe-fail', status: 'unhealthy', healthy: false });
  assert.equal(unhealthyAuto.fixedUsable, true);
  assert.equal(unhealthyAuto.schedulable, true);
  assert.equal(unhealthyAuto.probeWarning, true);
  const unhealthyManual = claudeRoutingMember({ ...endpoint, healthy: false });
  assert.equal(unhealthyManual.fixedUsable, true);
  assert.equal(unhealthyManual.probeWarning, true);
  assert.equal(claudeRoutingMember({ ...endpoint, status: 'availability_disabled' }).fixedUsable, false);
  assert.equal(claudeRoutingMember({ ...endpoint, status: 'missing' }).selectable, false);
});
