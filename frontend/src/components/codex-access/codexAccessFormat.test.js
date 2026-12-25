import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import {
  MANAGED_PROVIDER,
  aggregateStoreMetrics,
  buildConfigDiffLines,
  describeClientAccessExit,
  describeClientAccessHero,
  extractStoreClientBadges,
  formatBytesMiB,
  formatDurationMs,
  formatSnapshotSummaryLine,
  isManagedProvider,
  mergeSnapshots,
  shortenHomePath,
  splitFilePath,
  totalTimingsMs
} from './codexAccessFormat.js';

test('识别受管 provider（sinuoo 与历史名称 sinuo/sinuo1）', () => {
  assert.equal(MANAGED_PROVIDER, 'sinuoo');
  assert.equal(isManagedProvider('sinuoo'), true);
  assert.equal(isManagedProvider('sinuo'), true);
  assert.equal(isManagedProvider('sinuo1'), true);
  assert.equal(isManagedProvider('openai'), false);
  assert.equal(isManagedProvider(''), false);
});

test('字节、耗时与路径格式化函数覆盖边界值', () => {
  assert.equal(formatBytesMiB(0), '');
  assert.equal(formatBytesMiB(1024), '< 0.1 MiB');
  assert.equal(formatBytesMiB(2.5 * 1048576), '2.5 MiB');

  assert.equal(formatDurationMs(0), '');
  assert.equal(formatDurationMs(420), '420ms');
  assert.equal(formatDurationMs(2350), '2.4s');
  assert.equal(totalTimingsMs({ backup: 120, db: 80, logs: 300 }), 500);
  assert.equal(totalTimingsMs(null), 0);

  assert.equal(shortenHomePath('/Users/alice/.codex/config.toml'), '~/.codex/config.toml');
  assert.equal(shortenHomePath('/home/bob/.codex/state_5.sqlite'), '~/.codex/state_5.sqlite');
  assert.deepEqual(splitFilePath('/Users/alice/.codex/state_5.sqlite'), {
    file: 'state_5.sqlite',
    dir: '~/.codex/'
  });
});

test('buildConfigDiffLines 按 section 分组并输出红绿差异行', () => {
  const lines = buildConfigDiffLines([
    { key: 'model_provider', before: '"openai"', after: '"sinuoo"' },
    { key: 'openai_base_url', before: '"http://127.0.0.1:28088"', after: '（缺省）' },
    { key: 'features.api_key_model_discovery', before: 'false', after: 'true' },
    { key: 'model_providers.sinuoo.experimental_bearer_token', before: '', after: '<入口令牌>' }
  ]);
  const texts = lines.map((l) => `${l.kind}:${l.text}`);
  assert.ok(texts.includes('del:- model_provider = "openai"'));
  assert.ok(texts.includes('add:+ model_provider = "sinuoo"'));
  assert.ok(texts.includes('del:- openai_base_url = "http://127.0.0.1:28088"  # 删除（原文已保存）'));
  assert.ok(texts.includes('ctx:  [features]'));
  assert.ok(texts.includes('add:+ api_key_model_discovery = true'));
  assert.ok(texts.includes('ctx:  [model_providers.sinuoo]'));
  assert.ok(texts.includes('add:+ experimental_bearer_token = <入口令牌>'));
});

test('aggregateStoreMetrics 正确汇总目标 provider 优先序与待迁计数', () => {
  const metrics = aggregateStoreMetrics({
    unique: 10,
    discovery: { target: 'sinuoo' },
    stores: [
      {
        total: 10,
        pending: 3,
        providers: { openai: 2, sinuoo: 7, custom: 1 },
        activeByProvider: { openai: 1, sinuoo: 5, custom: 1 },
        archivedByProvider: { openai: 1, sinuoo: 2, custom: 0 }
      }
    ]
  });
  assert.equal(metrics.target, 'sinuoo');
  assert.equal(metrics.pendingRows, 3);
  assert.equal(metrics.activePending, 2);
  assert.equal(metrics.archivedPending, 1);
  assert.equal(metrics.distribution[0].provider, 'sinuoo');
  assert.equal(metrics.distribution[0].aligned, true);
  assert.equal(metrics.distribution[1].provider, 'openai');
  assert.equal(metrics.distribution[1].aligned, false);
  assert.equal(metrics.candidateOnly, false);
});

test('aggregateStoreMetrics 区分仅有候选库、按已选候选库统计与已确认在用库状态', () => {
  const candidateNoStats = aggregateStoreMetrics({
    unique: 0,
    discovery: {
      target: 'sinuoo',
      stores: [
        { identity: 'A', candidate: true, threadCount: 42 },
        { identity: 'B', candidate: true, threadCount: 3 }
      ]
    },
    stores: []
  });
  assert.equal(candidateNoStats.candidateOnly, true);
  assert.equal(candidateNoStats.usingCandidates, false);
  assert.equal(candidateNoStats.storeCount, 0);
  assert.equal(candidateNoStats.discoveredCount, 2);
  assert.equal(candidateNoStats.unique, 0);
  assert.equal(candidateNoStats.pendingRows, 0);

  const candidateReport = {
    unique: 0,
    discovery: {
      target: 'sinuoo',
      stores: [
        { identity: 'A', candidate: true, threadCount: 42 },
        { identity: 'B', candidate: true, threadCount: 3 }
      ]
    },
    stores: [],
    candidateStores: [
      {
        identity: 'A',
        candidate: true,
        total: 42,
        pending: 0,
        active: 40,
        archived: 2,
        providers: { sinuoo: 42 },
        activeByProvider: { sinuoo: 40 },
        archivedByProvider: { sinuoo: 2 }
      },
      {
        identity: 'B',
        candidate: true,
        total: 3,
        pending: 3,
        active: 2,
        archived: 1,
        providers: { openai: 3 },
        activeByProvider: { openai: 2 },
        archivedByProvider: { openai: 1 }
      }
    ]
  };
  const selectedA = aggregateStoreMetrics(candidateReport, ['A']);
  assert.equal(selectedA.candidateOnly, true);
  assert.equal(selectedA.usingCandidates, true);
  assert.equal(selectedA.selectedCandidateCount, 1);
  assert.equal(selectedA.storeCount, 0);
  assert.equal(selectedA.unique, 42);
  assert.equal(selectedA.pendingRows, 0);
  assert.equal(selectedA.distribution[0].provider, 'sinuoo');

  const selectedB = aggregateStoreMetrics(candidateReport, ['B']);
  assert.equal(selectedB.usingCandidates, true);
  assert.equal(selectedB.unique, 3);
  assert.equal(selectedB.pendingRows, 3);
  assert.equal(selectedB.activePending, 2);
  assert.equal(selectedB.archivedPending, 1);

  const selectedNone = aggregateStoreMetrics(candidateReport, []);
  assert.equal(selectedNone.candidateOnly, true);
  assert.equal(selectedNone.usingCandidates, false);
  assert.equal(selectedNone.selectedCandidateCount, 0);
  assert.equal(selectedNone.unique, 0);

  const empty = aggregateStoreMetrics({
    unique: 0,
    discovery: { target: 'sinuoo', stores: [] },
    stores: []
  });
  assert.equal(empty.candidateOnly, false);
  assert.equal(empty.usingCandidates, false);
  assert.equal(empty.storeCount, 0);
  assert.equal(empty.discoveredCount, 0);
});

test('extractStoreClientBadges 去重并映射客户端色系', () => {
  const badges = extractStoreClientBadges({
    uses: [
      { client: 'CLI work' },
      { client: 'CLI work' },
      { client: 'Codex.app' },
      { client: 'IDE 扩展' }
    ]
  });
  assert.deepEqual(badges, [
    { label: 'CLI work', tone: 'sky' },
    { label: 'Codex.app', tone: 'violet' },
    { label: 'IDE 扩展', tone: 'indigo' }
  ]);
});

test('mergeSnapshots 按时间倒序融合联动切换快照与手动同步快照', () => {
  const list = mergeSnapshots({
    accessStatus: {
      lastSwitch: 'switch-2',
      canUndoRestore: false,
      lastSwitchSummary: {
        fromProvider: 'openai',
        target: 'sinuoo',
        threads: 120,
        backupBytes: 2 * 1048576,
        completedAt: '2026-11-28T11:00:00Z'
      }
    },
    completed: [
      {
        id: 'manual-1',
        state: 'complete',
        fromProvider: 'sinuoo',
        targetProvider: 'openai',
        threads: 45,
        backupBytes: 1048576,
        created: '2026-11-28T12:00:00Z'
      },
      {
        id: 'manual-0',
        state: 'rolledBack',
        fromProvider: 'openai',
        targetProvider: 'sinuoo',
        threads: 10,
        backupBytes: 0,
        created: '2026-11-28T09:00:00Z'
      }
    ]
  });
  assert.deepEqual(list.map((item) => item.id), ['manual-1', 'switch-2', 'manual-0']);
  assert.equal(list[0].kind, 'manual');
  assert.equal(list[1].kind, 'linked');
  assert.equal(list[2].canUndoRestore, true);
  assert.equal(
    formatSnapshotSummaryLine(list[1]),
    'openai → sinuoo · 120 个线程 · 备份 2.0 MiB'
  );

  // 旧版无 completedAt 的联动快照不应永久置顶压过更新的手动同步快照。
  const legacyList = mergeSnapshots({
    accessStatus: { lastSwitch: 'legacy-switch', canUndoRestore: false },
    completed: [{ id: 'manual-newer', state: 'complete', created: '2026-11-28T12:00:00Z' }]
  });
  assert.deepEqual(legacyList.map((item) => item.id), ['manual-newer', 'legacy-switch']);
});

test('describeClientAccessHero 按客户端 provider 与独立入口实际模式一致推导总览路由', () => {
  const sub = describeClientAccessHero({
    accessStatus: { managed: true, currentProvider: 'openai' },
    status: { state: 'running', mode: 'subscription', listenAddr: '127.0.0.1:28088' }
  });
  assert.equal(sub.title, '已接入 · 独立入口（订阅直通）');
  assert.equal(sub.tone, 'emerald');
  assert.equal(sub.targetEndpointText, '独立入口 127.0.0.1:28088 · 订阅直通');
  assert.equal(sub.targetEndpointActive, true);
  assert.equal(sub.entry, 'dedicated');
  assert.equal(sub.exit, 'subscription');

  const poolEntry = describeClientAccessHero({
    accessStatus: { managed: true, currentProvider: 'openai' },
    status: { state: 'running', mode: 'pool', listenAddr: '127.0.0.1:28088' }
  });
  assert.equal(poolEntry.title, '已接入 · 独立入口（账号池）');
  assert.equal(poolEntry.tone, 'indigo');
  assert.equal(poolEntry.targetEndpointText, '独立入口 127.0.0.1:28088 · 账号池');
  assert.equal(poolEntry.targetEndpointActive, true);
  assert.equal(poolEntry.entry, 'dedicated');
  assert.equal(poolEntry.exit, 'account');

  const stoppedPool = describeClientAccessHero({
    accessStatus: { managed: true, currentProvider: 'openai' },
    status: { state: 'stopped', mode: 'pool' },
    config: { listenHost: '127.0.0.1', listenPort: 28088, mode: 'pool' }
  });
  assert.equal(stoppedPool.title, '已配置独立入口 · 账号池（未运行）');
  assert.equal(stoppedPool.tone, 'slate');
  assert.equal(stoppedPool.targetEndpointActive, false);
  assert.equal(stoppedPool.entry, 'dedicated');
  assert.equal(stoppedPool.exit, null);
  assert.equal(describeClientAccessExit(stoppedPool).title, '出口未就绪');

  const main = describeClientAccessHero({
    accessStatus: { managed: true, currentProvider: 'sinuoo' },
    status: { state: 'stopped', mode: 'subscription' }
  });
  assert.equal(main.title, '已接入 · 主端口账号池');
  assert.equal(main.tone, 'indigo');
  assert.equal(main.targetEndpointActive, true);

  // 未接管客户端时，即使本地入口正在运行也不得误判本机已走独立入口或点亮绿点。
  const unmanagedRunning = describeClientAccessHero({
    accessStatus: { managed: false, currentProvider: 'openai' },
    status: { state: 'running', mode: 'pool', listenAddr: '127.0.0.1:28088' }
  });
  assert.equal(unmanagedRunning.title, '本机 Codex（openai）');
  assert.equal(unmanagedRunning.tone, 'slate');
  assert.equal(unmanagedRunning.targetEndpointText, '本地入口运行中（未接管客户端）');
  assert.equal(unmanagedRunning.targetEndpointActive, false);
  assert.equal(unmanagedRunning.entry, null);
  assert.equal(unmanagedRunning.exit, null);

  const unmanagedStopped = describeClientAccessHero({
    accessStatus: { managed: false, currentProvider: 'openai' },
    status: { state: 'stopped', mode: 'subscription' }
  });
  assert.equal(unmanagedStopped.targetEndpointText, '官方默认（未接入 Sinuo）');
  assert.equal(unmanagedStopped.targetEndpointActive, false);
});

test('独立入口在订阅模式运行或启动失败，都不改变主端口的账号池出口', () => {
  for (const currentProvider of ['sinuoo', 'sinuo', 'sinuo1']) {
    for (const state of ['running', 'failed']) {
      const hero = describeClientAccessHero({
        accessStatus: { managed: true, linked: false, currentProvider },
        status: { state, mode: 'subscription' }
      });
      assert.equal(hero.entry, 'main');
      assert.equal(hero.exit, 'account');
      assert.equal(describeClientAccessExit(hero).title, 'Codex 账号池');
      assert.equal(hero.targetEndpointActive, true);
    }
  }
});

test('备份与还原说明不向用户过度承诺 APFS 零空间克隆', async () => {
  const reportSrc = await readFile(new URL('./HistoryReport.jsx', import.meta.url), 'utf8');
  assert.doesNotMatch(reportSrc, /不额外占用大量磁盘|APFS 克隆整份恢复|APFS 快照完整恢复/);
  assert.match(reportSrc, /预计备份大小/);
  assert.match(reportSrc, /否则完整复制/);
});
