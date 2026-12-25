import test from 'node:test';
import assert from 'node:assert/strict';
import {
  appearanceTokens, applyAppearance, changeColor, contrastRatio, decodeAppearance,
  getPalette, isHexColor, MODEL_STYLES, SKINS
} from './appearance.js';

test('未设置外观时不覆盖原有浅色和深色样式', () => {
  const initial = decodeAppearance(null);
  assert.deepEqual(initial, { skin: 'default', colors: {}, modelStyle: 'original' });
  for (const mode of ['light', 'dark']) {
    assert.deepEqual(appearanceTokens(getPalette(initial, mode)), {});
  }
});

test('默认皮肤只在自定义页面背景时同步内容区，恢复原色后保留其他调色', () => {
  for (const mode of ['light', 'dark']) {
    const other = changeColor(decodeAppearance(null), mode, 'sidebar', '#546789');
    const edited = changeColor(other, mode, 'canvas', '#456789');
    const tokens = appearanceTokens(getPalette(decodeAppearance(JSON.stringify(edited)), mode));
    assert.equal(tokens.canvas, '#456789');
    assert.equal(tokens.pane, tokens.canvas);

    const restored = changeColor(edited, mode, 'canvas', SKINS[0][mode].canvas);
    const resetTokens = appearanceTokens(getPalette(restored, mode));
    assert.equal(resetTokens.sidebar, '#546789');
    assert.ok(!Object.hasOwn(resetTokens, 'pane'));
  }
});

test('纯白强调色保留图表和焦点环原色，白字和白勾使用可读的实心底色', () => {
  const edited = changeColor(decodeAppearance(null), 'dark', 'accent', '#ffffff');
  const tokens = appearanceTokens(getPalette(edited, 'dark'));
  assert.equal(tokens['accent-ring'], '#ffffff');
  assert.ok(contrastRatio(tokens['accent-solid'], '#ffffff') >= 4.5);
});

test('15 套皮肤都有完整的明暗色板，实心按钮可读', () => {
  assert.equal(SKINS.length, 15);
  assert.equal(new Set(SKINS.map(s => s.id)).size, 15);
  assert.equal(SKINS.find(s => s.id === 'prism').name, '稜镜');
  for (const id of ['moss', 'coral', 'basalt', 'dusk']) {
    assert.ok(SKINS.some(s => s.id === id), `应包含新增皮肤 ${id}`);
  }
  for (const skin of SKINS) {
    for (const mode of ['light', 'dark']) {
      assert.ok(Object.values(skin[mode]).every(isHexColor), skin.name + mode);
      const palette = getPalette({ ...decodeAppearance(null), skin: skin.id }, mode);
      assert.ok(contrastRatio(palette.body, palette.surface) >= 4.5, `${skin.id}/${mode} 正文对比度不足`);
      if (!palette.preset) continue;
      const tokens = appearanceTokens(palette);
      assert.equal(tokens.pane, palette.canvas);
      assert.ok(contrastRatio(tokens['accent-solid'], '#ffffff') >= 4.5);
      assert.equal(tokens['accent-ring'], palette.primary);
    }
  }
});

test('忽略预览中保存的完整模型名开关，保留皮肤和标签配色', () => {
  const saved = { skin: 'prism', modelStyle: 'themed', colors: {} };
  assert.deepEqual(decodeAppearance(JSON.stringify({ ...saved, fullModelName: true })), saved);
});

test('切换皮肤、单独修改模型标签配色并重新读取时保留其他偏好', () => {
  let settings = { ...decodeAppearance(null), skin: 'prism' };
  settings = changeColor(settings, 'dark', 'accent', '#66DDAA');
  for (const { value } of MODEL_STYLES) {
    const saved = { ...settings, modelStyle: value, skin: 'mist' };
    const restored = decodeAppearance(JSON.stringify(saved));
    assert.deepEqual(restored, saved);
    assert.equal(getPalette(restored, 'dark').custom, false);
    const prism = { ...restored, skin: 'prism' };
    assert.equal(getPalette(prism, 'dark').primary, '#66ddaa');
    assert.equal(getPalette(prism, 'light').custom, false);
  }
});

test('重置仅作用于当前皮肤和明暗模式，恢复原值后不再覆盖默认色', () => {
  let settings = changeColor(decodeAppearance(null), 'light', 'body', '#345678');
  settings = changeColor(settings, 'dark', 'sidebar', '#000000');
  settings = changeColor({ ...settings, skin: 'prism' }, 'light', 'canvas', '#e0e0e0');
  settings = changeColor({ ...settings, skin: 'default' }, 'light', null);
  assert.deepEqual(settings.colors, {
    'default/dark': { sidebar: '#000000' }, 'prism/light': { canvas: '#e0e0e0' }
  });
  settings = changeColor(settings, 'dark', 'sidebar', SKINS[0].dark.sidebar);
  assert.deepEqual(appearanceTokens(getPalette(settings, 'dark')), {});
});

test('只读取有效选项与六位十六进制颜色，忽略损坏的本机数据', () => {
  const initial = decodeAppearance(null);
  for (const bad of ['{', 'null', 'true', '[]']) assert.deepEqual(decodeAppearance(bad), initial);
  assert.deepEqual(decodeAppearance(JSON.stringify({
    skin: 'other', modelStyle: 'invalid',
    colors: { 'other/light': { accent: '#abcdef' }, 'default/light': {
      canvas: '#eee', accent: 'url(foo)', ink: '#abcdef', body: '#334155', surface: '#FFEECC'
    } }
  })), { ...initial, colors: { 'default/light': { surface: '#ffeecc' } } });
  assert.equal(changeColor(initial, 'light', 'accent', '#eeee'), initial);
  assert.equal(changeColor(initial, 'light', 'ink', '#112233'), initial);
});

test('切回默认皮肤时清除之前的变量，模型标签选项可独立保留', () => {
  const properties = new Map([['--other', 'keep']]);
  const attributes = new Map();
  const root = {
    dataset: {},
    toggleAttribute: (key, value) => attributes.set(key, value),
    style: {
      setProperty: (key, value) => properties.set(key, value),
      removeProperty: key => properties.delete(key)
    }
  };
  const initial = decodeAppearance(null);
  const themed = { ...initial, skin: 'prism', modelStyle: 'themed' };
  const clear = applyAppearance(root, themed, getPalette(themed, 'dark'));
  assert.equal(properties.get('--app-surface'), '#141418');
  assert.equal(root.dataset.modelStyle, 'themed');
  assert.equal(attributes.get('data-custom-accent'), true);
  clear();
  const restored = { ...initial, modelStyle: 'themed' };
  applyAppearance(root, restored, getPalette(restored, 'dark'));
  assert.equal(root.dataset.skin, 'default');
  assert.equal(root.dataset.modelStyle, 'themed');
  assert.equal(attributes.get('data-custom-accent'), false);
  assert.deepEqual([...properties], [['--other', 'keep']]);
});
