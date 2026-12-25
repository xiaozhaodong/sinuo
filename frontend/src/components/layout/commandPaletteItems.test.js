import test from 'node:test';
import assert from 'node:assert/strict';
import { buildCommandPaletteItems, filterCommandPaletteItems } from './commandPaletteItems.js';

test('命令面板包含核心工作区、失败排查、外观设置与全部皮肤条目', () => {
  const routes = [];
  let failedOpened = false;
  let pickedSkin = '';

  const items = buildCommandPaletteItems({
    onNavigate: (route) => routes.push(route),
    onOpenFailedRequests: () => { failedOpened = true; },
    onToggleThemeMode: () => {},
    onSelectSkin: (skinId) => { pickedSkin = skinId; },
    onToggleSidebar: () => {},
    onToggleInspector: () => {},
    canToggleInspector: true,
    onOpenShortcuts: () => {},
    resolvedTheme: 'light',
    currentSkin: 'default'
  });

  const routingItem = items.find((item) => item.id === 'nav-codex-routing');
  assert.ok(routingItem, '应提供 Codex 模型路由直达');
  routingItem.run();
  assert.deepEqual(routes[0], { tab: 'account-pool', codexTab: 'routing' });

  const failedItem = items.find((item) => item.id === 'act-failed-requests');
  assert.ok(failedItem, '应提供今日失败请求快捷排查');
  failedItem.run();
  assert.equal(failedOpened, true);

  const claySkin = items.find((item) => item.id === 'skin-clay');
  assert.ok(claySkin, '应列出赤陶皮肤切换项');
  claySkin.run();
  assert.equal(pickedSkin, 'clay');
});

test('命令面板模糊筛选支持中英文多词组合', () => {
  const items = buildCommandPaletteItems({
    onNavigate: () => {},
    canToggleInspector: false,
    resolvedTheme: 'dark',
    currentSkin: 'prism'
  });

  const claudeRouting = filterCommandPaletteItems(items, 'claude 路由');
  assert.ok(claudeRouting.some((item) => item.id === 'nav-claude-routing'));
  assert.ok(!claudeRouting.some((item) => item.id === 'nav-codex-routing'));

  const prismSkin = filterCommandPaletteItems(items, 'prism');
  assert.equal(prismSkin.length, 1);
  assert.equal(prismSkin[0].active, true);
});
