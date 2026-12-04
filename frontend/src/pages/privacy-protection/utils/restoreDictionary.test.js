import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createDictionaryRefreshController,
  isSameDictionaryPage,
  shouldClearRevealedOnPrivacyEvent
} from './restoreDictionary.js';

const sampleEntry = (overrides = {}) => ({
  entry_id: '101',
  token: '{{SNU_0123456789abcdef0123456789abcdef}}',
  masked_value: 'sk-pro…a1b2',
  text_count: 1,
  tool_count: 0,
  last_restored_at: '2026-12-04T06:00:00Z',
  ...overrides
});

const deferred = () => {
  let resolve;
  let reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
};

test('isSameDictionaryPage 在内容一致时返回 true，避免无变更轮询重渲染', () => {
  const prev = { enabled: true, total: 2, entries: [sampleEntry(), sampleEntry({ entry_id: '102', token: '{{SNU_fedcba9876543210fedcba9876543210}}' })] };
  const next = { enabled: true, total: 2, entries: [sampleEntry(), sampleEntry({ entry_id: '102', token: '{{SNU_fedcba9876543210fedcba9876543210}}' })] };
  assert.equal(isSameDictionaryPage(prev, next), true);
});

test('isSameDictionaryPage 识别总数、开关、顺序与计数变化', () => {
  const base = { enabled: true, total: 1, entries: [sampleEntry()] };
  assert.equal(isSameDictionaryPage(null, base), false);
  assert.equal(isSameDictionaryPage(base, { ...base, enabled: false }), false);
  assert.equal(isSameDictionaryPage(base, { ...base, total: 2 }), false);
  assert.equal(isSameDictionaryPage(base, { ...base, entries: [sampleEntry({ text_count: 2 })] }), false);
  assert.equal(isSameDictionaryPage(base, { ...base, entries: [sampleEntry({ entry_id: '103' })] }), false);
});

test('shouldClearRevealedOnPrivacyEvent 准确识别清空字典与停用回填事件', () => {
  assert.equal(shouldClearRevealedOnPrivacyEvent(null), true);
  assert.equal(shouldClearRevealedOnPrivacyEvent({ data: { dict_cleared: true } }), true);
  assert.equal(shouldClearRevealedOnPrivacyEvent({ data: { mode: 'detect', response_restore_enabled: true } }), true);
  assert.equal(shouldClearRevealedOnPrivacyEvent({ data: { mode: 'redact', response_restore_enabled: false } }), true);
  assert.equal(shouldClearRevealedOnPrivacyEvent({ data: { mode: 'redact', response_restore_enabled: true } }), false);
});

test('清空通知撞上在途轮询时立即收起原值、作废旧响应并刷新出空字典', async () => {
  const firstPoll = deferred();
  const secondPoll = deferred();
  const polls = [firstPoll, secondPoll];
  let fetchCalls = 0;
  let clearedCount = 0;
  const pages = [];

  const controller = createDictionaryRefreshController({
    fetchPage: () => polls[fetchCalls++].promise,
    isHidden: () => false,
    onPage: (page) => pages.push(page),
    onError: (err) => assert.fail(`不应出错: ${err}`),
    onClearRevealed: () => { clearedCount += 1; },
    scheduleTimer: () => 1,
    clearTimer: () => {}
  });

  // 1. 发起常规轮询（在途，尚未返回）
  const firstPromise = controller.read();
  assert.equal(fetchCalls, 1);

  // 2. 托盘清空字典事件到达：立刻收起已展开原值，并强制发起新读取（不被 inFlight 跳过）
  controller.handlePrivacyEvent({ data: { dict_cleared: true } });
  assert.equal(clearedCount, 1);
  assert.equal(fetchCalls, 2);

  // 3. 清空前发出的旧轮询迟到返回（仍含旧条目）：必须作废，不能写回旧数据
  firstPoll.resolve({ enabled: true, total: 1, entries: [sampleEntry()] });
  await firstPromise;
  assert.equal(pages.length, 0);

  // 4. 清空后的新读取返回空字典：正常生效
  secondPoll.resolve({ enabled: true, total: 0, entries: [] });
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(pages, [{ enabled: true, total: 0, entries: [] }]);

  controller.dispose();
});

test('已作废的慢请求超过轮询间隔才返回时，不会阻断后续自动刷新', async () => {
  const staleSlowPoll = deferred();
  const clearPoll = deferred();
  const nextTimerPoll = deferred();
  const polls = [staleSlowPoll, clearPoll, nextTimerPoll];
  let fetchCalls = 0;
  let scheduledCallback = null;
  let nextTimerId = 1;
  const pages = [];

  const controller = createDictionaryRefreshController({
    fetchPage: () => polls[fetchCalls++].promise,
    isHidden: () => false,
    onPage: (page) => pages.push(page),
    onError: (err) => assert.fail(`不应出错: ${err}`),
    onClearRevealed: () => {},
    scheduleTimer: (fn) => {
      scheduledCallback = fn;
      return nextTimerId++;
    },
    clearTimer: () => {
      scheduledCallback = null;
    }
  });

  // 1. 启动旧轮询（一直挂起，模拟慢请求）
  const slowPromise = controller.read();
  assert.equal(fetchCalls, 1);

  // 2. 清空事件触发强制新读取并很快返回，排定下一次 3 秒定时器
  controller.handlePrivacyEvent({ data: { dict_cleared: true } });
  assert.equal(fetchCalls, 2);
  clearPoll.resolve({ enabled: true, total: 0, entries: [] });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(typeof scheduledCallback, 'function');

  // 3. 此时旧请求仍未返回，触发 3 秒定时器：不得被旧请求拦住，必须正常发起第 3 次轮询
  scheduledCallback();
  assert.equal(fetchCalls, 3);
  nextTimerPoll.resolve({ enabled: true, total: 1, entries: [sampleEntry()] });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(pages.length, 2);
  assert.equal(pages[1].total, 1);
  assert.equal(typeof scheduledCallback, 'function');

  // 4. 较慢的旧请求最终结束：被静默丢弃，不影响当前轮询链
  staleSlowPoll.resolve({ enabled: true, total: 99, entries: [sampleEntry({ entry_id: 'old' })] });
  await slowPromise;
  assert.equal(pages.length, 2);

  controller.dispose();
});
