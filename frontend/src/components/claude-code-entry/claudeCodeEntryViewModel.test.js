import test from 'node:test';
import assert from 'node:assert/strict';

import {
  buildClaudeAccessDiffLines,
  buildClaudeCodeSettingsSnippet,
  buildClaudeCodeTrialCommand,
  CLAUDE_CODE_ENTRY_MODE_OPTIONS,
  describeClaudeClientAccessHero,
  describeClaudeClientUrl,
  describeClaudeCodeEntryMode,
  describeClaudeCodeEntryState,
  isSubscriptionCredentialConflictBlocker,
  parseClaudeCodeEntryPort,
  resolveClaudeAccessActionMeta,
  resolveClaudeAccessPrimaryAction,
  resolveClaudeAccessLabel,
  shortenClaudePath
} from './claudeCodeEntryViewModel.js';

test('端口只接受 1-65535 的整数', () => {
  assert.equal(parseClaudeCodeEntryPort('18088'), 18088);
  assert.equal(parseClaudeCodeEntryPort(' 1 '), 1);
  assert.equal(parseClaudeCodeEntryPort(65535), 65535);
  for (const invalid of ['', '0', '65536', '-1', '80.5', 'abc', null, undefined]) {
    assert.equal(parseClaudeCodeEntryPort(invalid), null, `${invalid} 应判为非法`);
  }
});

test('状态徽章：启动失败优先于运行态与启用意图', () => {
  assert.equal(describeClaudeCodeEntryState(null).label, '加载中');
  assert.equal(describeClaudeCodeEntryState({ enabled: true, running: false, error: '端口被占用' }).label, '启动失败');
  assert.equal(describeClaudeCodeEntryState({ enabled: true, running: true, error: '' }).label, '运行中');
  assert.equal(describeClaudeCodeEntryState({ enabled: true, running: false, error: '' }).label, '未运行');
  assert.equal(describeClaudeCodeEntryState({ enabled: false, running: false, error: '' }).label, '未启用');
});

test('配置片段与试用命令只设置入口地址', () => {
  const snippet = buildClaudeCodeSettingsSnippet('http://127.0.0.1:18088');
  assert.deepEqual(JSON.parse(snippet), { env: { ANTHROPIC_BASE_URL: 'http://127.0.0.1:18088' } });
  assert.equal(buildClaudeCodeTrialCommand('http://127.0.0.1:18088'), 'ANTHROPIC_BASE_URL=http://127.0.0.1:18088 claude');
});

test('接入模式只有订阅直通与端点，未知值回落到订阅直通', () => {
  assert.deepEqual(CLAUDE_CODE_ENTRY_MODE_OPTIONS.map((option) => option.value), ['subscription', 'endpoint']);
  assert.equal(describeClaudeCodeEntryMode('endpoint').label, '端点');
  assert.equal(describeClaudeCodeEntryMode('auto').value, 'subscription');
});

test('请求页按钮标签：入口未启用时显示端点策略，运行中按接入模式显示', () => {
  const running = { enabled: true, running: true, error: '' };
  assert.deepEqual(resolveClaudeAccessLabel({ loading: true }), { label: '读取中', detail: '' });
  assert.equal(resolveClaudeAccessLabel({ error: 'boom', routeLabel: 'Auto' }).label, 'Auto');
  assert.deepEqual(
    resolveClaudeAccessLabel({ info: { enabled: false }, routeLabel: '模型路由 · 3 模型' }),
    { label: '模型路由 · 3 模型', detail: 'Claude Code 入口未启用' }
  );
  assert.equal(resolveClaudeAccessLabel({ info: { enabled: true, error: '端口被占用' } }).label, '入口启动失败');
  assert.equal(resolveClaudeAccessLabel({ info: { enabled: true, running: false, error: '' } }).label, '入口未运行');
  assert.equal(resolveClaudeAccessLabel({ info: { ...running, mode: 'subscription' } }).label, '订阅直通');
  assert.equal(resolveClaudeAccessLabel({ info: { ...running, mode: 'endpoint' }, routeLabel: 'Auto · vendor' }).label, '端点 · Auto · vendor');
  assert.equal(resolveClaudeAccessLabel({ info: { ...running, clientPending: true } }).label, '接入待完成');
});

test('路径缩写与客户端地址状态分类', () => {
  assert.equal(shortenClaudePath('/Users/alice/.claude/settings.json'), '~/.claude/settings.json');
  assert.equal(shortenClaudePath('/home/bob/.claude/settings.json'), '~/.claude/settings.json');
  assert.equal(shortenClaudePath(''), '~/.claude/settings.json');

  assert.deepEqual(describeClaudeClientUrl('未设置'), { text: '未设置', tone: 'muted', isUrl: false });
  assert.deepEqual(describeClaudeClientUrl('空字符串'), { text: '空字符串', tone: 'warn', isUrl: false });
  assert.deepEqual(describeClaudeClientUrl('自定义值（已隐藏）'), { text: '自定义值（已隐藏）', tone: 'muted', isUrl: false });
  assert.deepEqual(describeClaudeClientUrl('http://127.0.0.1:18088'), { text: 'http://127.0.0.1:18088', tone: 'url', isUrl: true });
  assert.deepEqual(describeClaudeClientUrl('', 'JSON 解析失败'), { text: '无法读取', tone: 'danger', isUrl: false });
});

test('总览模型：覆盖未接入、专用入口、主端口、手改、需对齐与待办状态', () => {
  const initial = describeClaudeClientAccessHero({
    enabled: false, running: false, mode: 'subscription', listenPort: 18088,
    baseUrl: 'http://127.0.0.1:18088', clientUrl: '未设置', clientManaged: false
  });
  assert.equal(initial.badge.label, '未接入');
  assert.equal(initial.tone, 'slate');

  const dedicatedSub = describeClaudeClientAccessHero({
    enabled: true, running: true, mode: 'subscription', listenPort: 18088,
    baseUrl: 'http://127.0.0.1:18088', clientUrl: 'http://127.0.0.1:18088', clientRoute: 'dedicated', clientManaged: true
  });
  assert.equal(dedicatedSub.title, '已接入 · 专用入口（订阅直通）');
  assert.equal(dedicatedSub.tone, 'emerald');
  assert.equal(dedicatedSub.targetActive, true);

  const mainPort = describeClaudeClientAccessHero({
    enabled: false, running: false, mode: 'subscription', listenPort: 18088,
    baseUrl: 'http://127.0.0.1:18088', clientUrl: 'http://127.0.0.1:8087', clientRoute: 'main', clientManaged: true
  });
  assert.equal(mainPort.title, '已接入 · Sinuo 主端口（端点）');
  assert.equal(mainPort.badge.label, '已接入主端口');
  assert.match(mainPort.targetText, /127\.0\.0\.1:8087/);

  const changed = describeClaudeClientAccessHero({
    enabled: true, running: true, mode: 'subscription', listenPort: 18088,
    clientUrl: 'https://custom.example.com', clientManaged: true, clientChanged: true
  });
  assert.equal(changed.badge.label, '已手动修改');
  assert.equal(changed.tone, 'amber');

  const needsSync = describeClaudeClientAccessHero({
    enabled: false, running: false, mode: 'subscription', listenPort: 18088,
    clientUrl: 'http://127.0.0.1:8087', clientManaged: true, clientNeedsSync: true
  });
  assert.equal(needsSync.title, '主端口地址需对齐');
  assert.equal(needsSync.badge.label, '需要对齐');

  const pending = describeClaudeClientAccessHero({
    enabled: true, running: true, clientPending: true, clientUrl: 'http://127.0.0.1:18088'
  });
  assert.equal(pending.badge.label, '待完成');
  assert.equal(pending.tone, 'amber');
});

test('真实接入与管理独立，手改或待完成时仍显示当前路线', () => {
  const main = { enabled: false, clientUrl: 'http://localhost:8088/', clientRoute: 'main', clientManaged: false };
  const manualMain = describeClaudeClientAccessHero(main);
  assert.equal(manualMain.badge.label, '已接入主端口');
  assert.match(manualMain.targetText, /主端口 localhost:8088/);
  assert.match(manualMain.hint, /自行配置/);
  assert.deepEqual(resolveClaudeAccessPrimaryAction(main), { action: 'enable', label: '切换到专用入口…' });
  assert.equal(resolveClaudeAccessPrimaryAction({ ...main, enabled: true, running: true }).action, 'connect');
  assert.equal(resolveClaudeAccessActionMeta('enable', main).title, '切换到 Claude Code 专用入口');

  const dedicated = { enabled: true, running: true, clientUrl: 'http://127.0.0.1:18088', clientRoute: 'dedicated' };
  assert.equal(describeClaudeClientAccessHero(dedicated).targetActive, true);
  assert.equal(resolveClaudeAccessPrimaryAction(dedicated).label, '交由 Sinuo 管理…');
  assert.equal(resolveClaudeAccessActionMeta('connect', dedicated).title, '由 Sinuo 管理 Claude Code 地址');

  const changed = { ...main, clientManaged: true, clientChanged: true };
  assert.equal(describeClaudeClientAccessHero(changed).badge.label, '已手动修改');
  assert.equal(describeClaudeClientAccessHero(changed).targetActive, true);
  assert.equal(resolveClaudeAccessPrimaryAction(changed), null);
  const pending = { ...main, clientPending: true };
  assert.equal(describeClaudeClientAccessHero(pending).badge.label, '待完成');
  assert.equal(describeClaudeClientAccessHero(pending).targetActive, true);
  assert.equal(resolveClaudeAccessPrimaryAction(pending), null);

  const closed = { ...main, clientManaged: true, clientRoute: '' };
  assert.equal(describeClaudeClientAccessHero(closed).badge.label, '入口不可用');
  assert.equal(describeClaudeClientAccessHero(closed).targetActive, false);
});

test('操作元数据区分首次接入与重新对齐，并正确生成 JSON 差异与阻断判断', () => {
  assert.equal(resolveClaudeAccessActionMeta('connect', { clientManaged: false }).title, '接入本机 Claude Code');
  assert.equal(resolveClaudeAccessActionMeta('connect', { clientManaged: true }).title, '重新对齐 Claude Code 地址');
  assert.equal(resolveClaudeAccessActionMeta('detach', { clientManaged: true }).danger, true);

  const addLines = buildClaudeAccessDiffLines({ before: '未设置', after: 'http://127.0.0.1:18088', changes: true });
  assert.equal(addLines.some((l) => l.kind === 'del'), false);
  assert.equal(addLines.some((l) => l.kind === 'add' && l.text.includes('18088')), true);

  const replaceLines = buildClaudeAccessDiffLines({ before: 'http://127.0.0.1:8087', after: 'http://127.0.0.1:18088', changes: true });
  assert.equal(replaceLines.some((l) => l.kind === 'del' && l.text.includes('8087')), true);
  assert.equal(replaceLines.some((l) => l.kind === 'add' && l.text.includes('18088')), true);

  const removeLines = buildClaudeAccessDiffLines({ before: 'http://127.0.0.1:18088', after: '未设置', changes: true });
  assert.equal(removeLines.some((l) => l.kind === 'del'), true);
  assert.equal(removeLines.some((l) => l.kind === 'ctx' && l.text.includes('恢复为未设置')), true);

  const sameLines = buildClaudeAccessDiffLines({ before: 'http://127.0.0.1:18088', after: 'http://127.0.0.1:18088', changes: false });
  assert.equal(sameLines.some((l) => l.kind === 'ctx' && l.text.includes('保持不变')), true);

  assert.equal(isSubscriptionCredentialConflictBlocker('ANTHROPIC_API_KEY 已配置，可能覆盖 claude.ai 订阅登录。请先自行处理这些配置，或选择端点模式'), true);
  assert.equal(isSubscriptionCredentialConflictBlocker('Sinuo 主端口尚未监听'), false);
});
