import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { compileFunction } from 'node:vm';
import { transform } from 'esbuild';
import * as privacyRules from './utils/privacyRules.js';

const here = dirname(fileURLToPath(import.meta.url));
const pageSourcePath = join(here, 'index.jsx');

test('隐私扫描参数保存失败时保留编辑浮层，仅在保存成功后关闭', async (t) => {
  const source = await readFile(pageSourcePath, 'utf8');
  const { code } = await transform(source, { loader: 'jsx', jsx: 'automatic', format: 'cjs' });
  const settings = {
    scan_max_bytes: 4096, response_restore_enabled: true,
    over_limit_action: 'scan_prefix', on_error: 'fail_closed'
  };
  const saveSettings = t.mock.fn(async () => {});
  saveSettings.mock.mockImplementationOnce(async () => { throw new Error('保存失败'); });

  // 执行页面和扫描参数组件的实际事件处理器，模拟 Hook 状态与设置接口。
  const states = [];
  let cursor, view;
  function element(type, props) {
    if (type?.name === 'ScanSettingsBar') return type(props);
    if (props['aria-haspopup'] === 'dialog') view.trigger = props;
    if (props.role === 'dialog') view.dialog = props;
    if (props.role === 'alert') view.error = props.children;
    if (type === 'input' && props.type === 'number') view.limit = props;
    if (type === 'Button' && props.children === '保存') view.save = props;
  }
  const modules = {
    react: {
      useState(initial) {
        const slot = states[cursor++] ??= { value: initial };
        return [slot.value, (next) => { slot.value = typeof next === 'function' ? next(slot.value) : next; }];
      },
      useRef: (current) => ({ current }),
      useMemo: (fn) => fn(),
      useEffect() {}
    },
    'react/jsx-runtime': { jsx: element, jsxs: element },
    'react-dom': { createPortal: (children) => children },
    '@components/ui': { Button: 'Button' },
    '@hooks/useAnchoredPanel.js': () => ({}),
    '@hooks/useConfirm.js': () => ({}),
    './utils/privacyRules.js': privacyRules,
    './hooks/usePrivacyProtection.js': () => ({ settings, rules: [], saveSettings })
  };
  const module = { exports: {} };
  compileFunction(code, ['module', 'require', 'document'])(module, (id) => modules[id] ?? {}, { body: {} });
  const render = () => {
    cursor = 0;
    view = {};
    module.exports.default({});
  };

  render();
  view.trigger.onClick();
  render();
  assert.equal(view.save.disabled, true);
  view.limit.onChange({ target: { value: '8192' } });
  render();
  assert.equal(view.save.disabled, false);
  await view.save.onClick();
  render();
  assert.ok(view.dialog);
  assert.equal(view.limit.value, '8192');
  assert.equal(view.error, '保存失败');
  assert.equal(view.save.disabled, false);

  await view.save.onClick();
  render();
  assert.equal(view.dialog, undefined);
  assert.equal(view.error, undefined);
  assert.deepEqual(saveSettings.mock.calls.map((call) => call.arguments), [
    [{ scan_max_bytes: 8192 }], [{ scan_max_bytes: 8192 }]
  ]);
});
