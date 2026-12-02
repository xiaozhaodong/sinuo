import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { runBindingOperation } from './useBindingActions.js';

const here = dirname(fileURLToPath(import.meta.url));

test('runBindingOperation 将错误定向写入指定通道，并在完成后释放并发锁', async () => {
  let saving = false;
  let busy = false;
  let saveError = '';
  let loadCalls = 0;
  const tryAcquire = () => {
    if (saving) return false;
    saving = true;
    return true;
  };
  const release = () => { saving = false; };

  const failed = await runBindingOperation({
    operation: async () => { throw new Error('模型名包含非法字符'); },
    load: async () => { loadCalls += 1; },
    setBusy: (value) => { busy = value; },
    onError: (message) => { saveError = message; },
    tryAcquire,
    release
  });
  assert.equal(failed, false);
  assert.equal(saveError, '模型名包含非法字符');
  assert.equal(loadCalls, 0);
  assert.equal(busy, false);
  assert.equal(saving, false);

  const succeeded = await runBindingOperation({
    operation: async () => {},
    load: async () => { loadCalls += 1; },
    setBusy: (value) => { busy = value; },
    onError: (message) => { saveError = message; },
    tryAcquire,
    release
  });
  assert.equal(succeeded, true);
  assert.equal(saveError, '');
  assert.equal(loadCalls, 1);
  assert.equal(busy, false);
});

test('runBindingOperation 在前一次操作未完成时阻止并发重入', async () => {
  let saving = false;
  let calls = 0;
  let releaseFirst;
  const tryAcquire = () => {
    if (saving) return false;
    saving = true;
    return true;
  };
  const release = () => { saving = false; };

  const first = runBindingOperation({
    operation: () => new Promise((resolvePromise) => {
      calls += 1;
      releaseFirst = resolvePromise;
    }),
    load: async () => {},
    setBusy: () => {},
    onError: () => {},
    tryAcquire,
    release
  });

  const second = await runBindingOperation({
    operation: async () => { calls += 1; },
    load: async () => {},
    setBusy: () => {},
    onError: () => {},
    tryAcquire,
    release
  });
  assert.equal(second, false);
  assert.equal(calls, 1);

  releaseFirst();
  assert.equal(await first, true);
  assert.equal(saving, false);
});

test('编辑弹窗使用独立 saveError，打开/关闭或修改字段时自动清空且不污染工作区错误', async () => {
  const [actionsSource, workspace, claudeDialog, codexEditor] = await Promise.all([
    readFile(resolve(here, 'useBindingActions.js'), 'utf8'),
    readFile(resolve(here, 'ModelRoutingWorkspace.jsx'), 'utf8'),
    readFile(resolve(here, '../../pages/endpoints/components/model-routing/ModelBindingDialog.jsx'), 'utf8'),
    readFile(resolve(here, '../../pages/account-pool/components/CodexBindingEditor.jsx'), 'utf8')
  ]);

  assert.match(actionsSource, /const \[saveError, setSaveError\] = useState\(''\)/);
  assert.match(actionsSource, /const setEditor = useCallback\(\(next\) => \{\s*setSaveError\(''\);\s*setEditorState\(next\);\s*\}, \[\]\)/);
  assert.match(actionsSource, /const run = \(operation\) => execute\(operation, data\.setError\)/);
  assert.match(actionsSource, /execute\(\(\) => \(id \? updateBinding\(id, payload\) : createBinding\(payload\)\), setSaveError\)/);
  assert.match(workspace, /saveError=\{actions\.saveError\} onClearSaveError=\{actions\.clearSaveError\}/);
  assert.doesNotMatch(workspace, /saveError=\{data\.error\}/);
  assert.match(claudeDialog, /onClearSaveError\?\.\(\)/);
  assert.match(codexEditor, /onClearSaveError\?\.\(\)/);
});

test('ModelCatalogInput 切换按钮与候选项在 mousedown 阻止默认失焦，避免 WKWebView 点击收起失败', async () => {
  const catalogInput = await readFile(resolve(here, 'ModelCatalogInput.jsx'), 'utf8');
  const buttonBlock = catalogInput.match(/<button type="button" aria-label="浏览模型目录"[\s\S]*?<\/button>/)?.[0] || '';
  const optionBlock = catalogInput.match(/<li[\s\S]*?<\/li>/)?.[0] || '';

  assert.match(buttonBlock, /onMouseDown=\{\(event\) => event\.preventDefault\(\)\}/);
  assert.match(optionBlock, /onMouseDown=\{\(event\) => event\.preventDefault\(\)\}/);
});
