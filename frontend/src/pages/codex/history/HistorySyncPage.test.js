import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { mkdtemp, writeFile, rm } from 'node:fs/promises';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { build, loadConfigFromFile } from 'vite';

const page = fileURLToPath(new URL('./HistorySyncPage.jsx', import.meta.url));
const frontend = fileURLToPath(new URL('../../../../', import.meta.url));
const chrome = process.env.CHROME_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium', '/usr/bin/google-chrome'
].find(existsSync);

// 在独立临时浏览器配置中点击真实 React 组件，验证单页融合后的态势、Sheet 预览、阻断拦截、中断恢复与快照还原/清理。
test('同步会话组件支持态势展示、Sheet 预览、阻断拦截、恢复与快照管理', { skip: !chrome && '需通过 CHROME_BIN 指定 Chrome' }, async t => {
  const dir = await mkdtemp(path.join(tmpdir(), 'history-ui-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const entry = `
    import React from 'react';
    import { createRoot } from 'react-dom/client';
    import Page from ${JSON.stringify(page)};
    const calls = [];
    const store = {path:'/tmp/state_5.sqlite',identity:'A',target:'sinuoo',source:'测试库',candidate:false,total:2,
      pending:2,active:1,archived:1,expected:1,excluded:1,updated:0,providers:{openai:2},
      activeByProvider:{openai:1},archivedByProvider:{openai:1}};
    const discovery = {target:'sinuoo',stores:[store],configPaths:['/tmp/config.toml']};
    const base = {discovery,stores:[store],unique:2,logs:{update:1,aligned:0,blocked:1,skipped:{'日志未找到，续聊未验证':1}},
      excludedIds:1,activeExclusions:{ids:0,rows:0,files:0},archivedExclusions:{ids:1,rows:1,files:1},
      excluded:[{id:'thread-archived',path:store.path,provider:'openai',archived:true}]};
    let recovery = false, repaired = false, hasSnapshot = true;
    let failExecuteTimes = 3;
    let activeStatusToken = '';
    let statusSeq = 0;
    let activePreviewToken = '';
    let previewSeq = 0;
    let holdNextPreview = false;
    let runningPreview = null;
    async function invoke(input) {
      calls.push(input);
      switch(input.action) {
        case 'status':
          if (runningPreview) throw new Error('另一项会话操作正在进行');
          activeStatusToken = 'status-token-' + (++statusSeq);
          return {
            ...base,
            state:'status',
            token:activeStatusToken,
            unfinished: recovery ? [{id:'batch-id',message:'写入阶段中断'}] : [],
            completed: hasSnapshot ? [{
              id:'done-batch-1',state:'complete',fromProvider:'openai',targetProvider:'sinuoo',
              threads:2,backupBytes:1048576,created:'2026-11-28T10:00:00Z'
            }] : []
          };
        case 'progress': return {phase:'scanning',done:1,total:2};
        case 'preview':
          if (runningPreview) throw new Error('另一项会话操作正在进行');
          if (!input.id || input.id !== activeStatusToken) {
            throw new Error('状态已失效，请刷新');
          }
          if (holdNextPreview) {
            holdNextPreview = false;
            return new Promise((_, reject) => {
              runningPreview = { id: input.id, cancel: () => reject(new Error('已取消')) };
            });
          }
          activePreviewToken = repaired && failExecuteTimes === 0 ? 'preview-token' : 'preview-token-' + (++previewSeq);
          return {...base,excludedIds:repaired?0:1,state:'preview',token:activePreviewToken};
        case 'execute':
          // 模拟后端在 Execute 入口立刻消费 previewToken；失败时旧 token 已失效。
          activePreviewToken = '';
          if (failExecuteTimes > 0) {
            failExecuteTimes -= 1;
            throw new Error('预览后库、日志或目标已变化，请重新预览');
          }
          return {...base,state:'partial',stores:[{...store,updated:1,pending:1}]};
        case 'cancel':
          if (runningPreview) {
            if (input.id === runningPreview.id) {
              const target = runningPreview;
              runningPreview = null;
              target.cancel();
              return {};
            }
            throw new Error('操作已变化，请刷新状态');
          }
          if (!input.id || input.id !== activePreviewToken) {
            throw new Error('预览已失效，请刷新状态');
          }
          activePreviewToken = '';
          return {};
        case 'inspect':
          if (input.id === 'done-batch-1') {
            return {state:'recovery',batchId:'done-batch-1',restoreCase:'A',files:1,unique:2,newThreads:0,
              backupBytes:1048576,discovery:{target:'openai'},message:'所有文件未变动'};
          }
          return {state:'recovery',batchId:'batch-id',message:'已核对',canResume:recovery==='resume',canFinish:recovery==='finish'};
        case 'rollback':
          if (input.id === 'done-batch-1') {
            return {state:'rolledBack',batchId:'done-batch-1',restoreCase:'A',message:'已还原该批快照'};
          }
          return {state:'rolledBack',message:'已撤回本批改动'};
        case 'undoRestore':
          return {...base,state:'complete',batchId:input.id,message:'已撤回上次还原'};
        case 'resume': return {...base,state:'partial'};
        case 'finish': return {...base,state:'blocked'};
        case 'discardBackup':
          hasSnapshot = false;
          return {...base,state:'status',token:'status-token',unfinished:[],completed:[]};
        default: throw Error(input.action);
      }
    }
    createRoot(document.getElementById('root')).render(React.createElement(Page,{invoke}));
    const button = label => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === label);
    const wait = async fn => {for(let i=0;i<200;i++){if(fn())return;await new Promise(r=>setTimeout(r,10))}throw Error('界面未到达预期状态：'+document.body.innerText)};
    const check = (v,m) => {if(!v)throw Error(m)};
    const when = async label => {await wait(()=>button(label) && !button(label).disabled);button(label).click()};
    const dialogCheckbox = () => document.querySelector('[role=dialog] input[type=checkbox]');
    (async()=>{
      await wait(()=>document.body.innerText.includes('发现 2 个待对齐线程') && document.body.innerText.includes('openai → sinuoo'));
      await when('对齐 2 个会话…');
      await wait(()=>button('执行同步') && document.body.innerText.includes('整批已停止'));
      check(button('执行同步').disabled,'有排除项必须拦住整批');
      check(document.body.innerText.includes('thread-archived') && document.body.innerText.includes('归档'),'预览须展示排除明细');
      repaired=true;await when('取消');
      // 回归测试：执行因日志变化失败后，后端已消费预览 token，弹窗须清掉旧预览并保留原始错误，可关闭也可直接重新预览。
      await when('对齐 2 个会话…');await wait(()=>button('执行同步') && dialogCheckbox());
      dialogCheckbox().click();await when('执行同步');
      await wait(()=>document.body.innerText.includes('预览后库、日志或目标已变化，请重新预览') && button('重新预览'));
      check(!button('执行同步'),'执行失败后须清掉已失效的旧预览');
      const cancelsBeforeClose = calls.filter(c=>c.action==='cancel').length;
      await when('关闭');
      await wait(()=>!document.querySelector('[role=dialog]'));
      check(calls.filter(c=>c.action==='cancel').length===cancelsBeforeClose,'执行失败后关闭不得复用失效预览标识调用 cancel');

      // 回归测试：重新预览扫描进行中点「取消」，须传本次重新预览的新状态标识以真正中断后台扫描。
      await when('对齐 2 个会话…');await wait(()=>button('执行同步') && dialogCheckbox());
      dialogCheckbox().click();await when('执行同步');
      await wait(()=>document.body.innerText.includes('预览后库、日志或目标已变化，请重新预览') && button('重新预览'));
      holdNextPreview = true;
      await when('重新预览');
      await wait(()=>Boolean(runningPreview) && button('取消') && !button('取消').disabled);
      const retryScanToken = runningPreview.id;
      await when('取消');
      await wait(()=>!document.querySelector('[role=dialog]'));
      check(!runningPreview,'重新预览期间点取消须真正停止后台扫描');
      const lastCancel = calls.findLast(c=>c.action==='cancel');
      check(lastCancel?.id===retryScanToken,'重新预览期间取消应提交本次新状态标识');
      // 取消后立刻刷新状态不得报「另一项会话操作正在进行」。
      await when('刷新状态');
      await wait(()=>document.body.innerText.includes('发现 2 个待对齐线程'));

      await when('对齐 2 个会话…');await wait(()=>button('执行同步') && dialogCheckbox());
      dialogCheckbox().click();await when('执行同步');
      await wait(()=>document.body.innerText.includes('预览后库、日志或目标已变化，请重新预览') && button('重新预览'));
      const statusBeforeRetry = calls.filter(c=>c.action==='status').length;
      await when('重新预览');await wait(()=>button('执行同步') && dialogCheckbox());
      check(calls.filter(c=>c.action==='status').length===statusBeforeRetry+1,'重新预览只应刷新一次 status，避免作废新标识');
      check(button('执行同步').disabled,'执行前须确认已退出');
      dialogCheckbox().click();await when('执行同步');
      await wait(()=>document.body.innerText.includes('部分完成'));
      check(document.body.innerText.includes('thread-archived') && document.body.innerText.includes('归档'),'缺少排除明细');
      check(document.body.innerText.includes('实际更新 1 行') && document.body.innerText.includes('日志未找到'),'结算或日志缺失');
      const exec = calls.findLast(c=>c.action==='execute');
      check(JSON.stringify(exec)===JSON.stringify({action:'execute',id:'preview-token'}),'客户端提交了写入清单');
      await when('关闭');

      await when('预览还原…');
      await wait(()=>document.body.innerText.includes('情况 A') && button('确认还原'));
      check(button('确认还原').disabled,'还原前须确认已退出');
      dialogCheckbox().click();await when('确认还原');
      await wait(()=>document.body.innerText.includes('已还原该批快照') && button('撤回上一次还原'));
      const undoCountBefore = calls.filter(c=>c.action==='undoRestore').length;
      await when('撤回上一次还原');
      await wait(()=>document.body.innerText.includes('确认撤回上次还原？') && button('确认撤回还原'));
      check(calls.filter(c=>c.action==='undoRestore').length===undoCountBefore,'手动快照撤回还原前须二次确认');
      await when('确认撤回还原');
      await wait(()=>document.body.innerText.includes('已撤回上次还原'));
      await when('关闭');

      await when('清理');
      await wait(()=>document.body.innerText.includes('永久清理此批备份快照') && button('确认永久清理'));
      await when('确认永久清理');
      await wait(()=>document.body.innerText.includes('尚无同步快照'));
      const discard = calls.find(c=>c.action==='discardBackup');
      check(JSON.stringify(discard)===JSON.stringify({action:'discardBackup',id:'done-batch-1',profile:''}),'清理备份参数不匹配');

      recovery=true;await when('刷新状态');await when('核对并恢复…');await wait(()=>button('撤回本批写入'));
      check(button('撤回本批写入').disabled,'撤回前须确认');
      dialogCheckbox().click();await when('撤回本批写入');
      await wait(()=>document.body.innerText.includes('已撤回本批改动'));
      await when('关闭');

      for (const [mode, action, expected] of [['resume','继续同步余下的库','部分完成'],['finish','核验并完成','已迁移 0']]) {
        recovery=mode;await when('刷新状态');await when('核对并恢复…');await wait(()=>button(action));
        check(button(action).disabled,'恢复前须确认');
        dialogCheckbox().click();await when(action);
        await wait(()=>document.body.innerText.includes(expected));
        await when('关闭');
      }
      document.title='HISTORY_UI_PASS';
    })().catch(e=>document.title='HISTORY_UI_FAIL '+e.message);
  `;
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'test' }, path.join(frontend, 'vite.config.js'));
  const bundle = await build({
    configFile: false, root: frontend, logLevel: 'silent',
    resolve: config.resolve, esbuild: { jsx: 'automatic' },
    plugins: [{ name: 'history-component-test', resolveId(id) { if (id === 'history-component-test') return '\0'+id; },
      load(id) { if (id === '\0history-component-test') return entry; } }],
    build: { write: false, minify: false, rollupOptions: { input: 'history-component-test',
      output: { format: 'iife', inlineDynamicImports: true, manualChunks: undefined } } }
  });
  const code = bundle.output.find(item => item.type === 'chunk' && item.isEntry).code;
  await writeFile(path.join(dir, 'page.js'), code);
  await writeFile(path.join(dir, 'index.html'), '<!doctype html><meta charset="utf-8"><title>test</title><div id="root"></div><script src="page.js"></script>');
  const { stdout } = await promisify(execFile)(chrome, [
    '--headless', '--disable-gpu', '--disable-background-networking', '--no-first-run',
    '--disable-breakpad', '--disable-crash-reporter', '--use-mock-keychain', '--password-store=basic',
    '--disable-extensions', '--no-sandbox', '--user-data-dir='+path.join(dir,'profile'),
    '--dump-dom', '--virtual-time-budget=15000', new URL('file://'+path.join(dir,'index.html')).href
  ], { timeout: 35000, maxBuffer: 2 ** 20 });
  assert.match(stdout, /<title>HISTORY_UI_PASS<\/title>/, stdout.match(/<title>.*?<\/title>/)?.[0]);
});

test('仅发现候选库时支持按已选候选库展示统计、空选降级待确认并在聚焦时自动转正', { skip: !chrome && '需通过 CHROME_BIN 指定 Chrome' }, async t => {
  const dir = await mkdtemp(path.join(tmpdir(), 'history-candidate-ui-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const entry = `
    import React from 'react';
    import { createRoot } from 'react-dom/client';
    import Page from ${JSON.stringify(page)};
    const calls = [];
    const primaryPath = '/Users/demo/.codex/state_5.sqlite';
    const legacyPath = '/Users/demo/.codex/sqlite/state_5.sqlite';
    const candidatePrimary = {
      path: primaryPath, identity: 'A', target: 'sinuoo', source: 'CODEX_HOME 默认目录',
      candidate: true, threadCount: 42, modifiedAt: '2026-11-28T14:30:00Z'
    };
    const candidateLegacy = {
      path: legacyPath, identity: 'B', target: 'sinuoo', source: 'App 候选路径',
      candidate: true, stale: true, threadCount: 3, modifiedAt: '2026-06-01T08:00:00Z'
    };
    const candidatePrimaryStat = {
      ...candidatePrimary, total: 42, pending: 0, active: 40, archived: 2,
      providers: { sinuoo: 42 }, activeByProvider: { sinuoo: 40 }, archivedByProvider: { sinuoo: 2 }
    };
    const candidateLegacyStat = {
      ...candidateLegacy, total: 3, pending: 3, active: 2, archived: 1,
      providers: { openai: 3 }, activeByProvider: { openai: 2 }, archivedByProvider: { openai: 1 }
    };
    const activePrimary = {
      ...candidatePrimaryStat, candidate: false,
      uses: [{ client: 'Codex CLI', target: 'sinuoo', providerSource: 'config.toml' }]
    };
    let mode = 'candidate-stats';
    async function invoke(input) {
      calls.push(input);
      switch (input.action) {
        case 'status':
          if (mode === 'candidate-unreadable') {
            return {
              state: 'status',
              token: 'candidate-unreadable-token',
              unique: 0,
              stores: [],
              candidateStores: [],
              discovery: {
                target: 'sinuoo',
                sqlitePath: primaryPath,
                selectionReason: '未观察到 Codex 打开的数据库，请从候选中确认实际使用的库',
                stores: [candidatePrimary, candidateLegacy],
                configPaths: ['/Users/demo/.codex/config.toml']
              },
              unfinished: [],
              completed: []
            };
          }
          if (mode === 'candidate-stats') {
            return {
              state: 'status',
              token: 'candidate-token',
              unique: 0,
              stores: [],
              candidateStores: [candidatePrimaryStat, candidateLegacyStat],
              discovery: {
                target: 'sinuoo',
                sqlitePath: primaryPath,
                selectionReason: '未观察到 Codex 打开的数据库，请从候选中确认实际使用的库',
                stores: [candidatePrimary, candidateLegacy],
                configPaths: ['/Users/demo/.codex/config.toml']
              },
              unfinished: [],
              completed: []
            };
          }
          return {
            state: 'status',
            token: 'observed-token',
            unique: 42,
            stores: [activePrimary],
            candidateStores: [candidateLegacyStat],
            discovery: {
              target: 'sinuoo',
              sqlitePath: primaryPath,
              stores: [activePrimary, candidateLegacy],
              configPaths: ['/Users/demo/.codex/config.toml']
            },
            unfinished: [],
            completed: []
          };
        case 'preview':
          return {
            state: 'preview',
            token: 'preview-candidate-token',
            unique: 42,
            stores: [{ ...activePrimary, expected: 0, excluded: 0, updated: 0 }],
            discovery: { target: 'sinuoo', sqlitePath: primaryPath, stores: [candidatePrimary, candidateLegacy], configPaths: ['/Users/demo/.codex/config.toml'] },
            logs: { update: 0, aligned: 42, blocked: 0, skipped: {} },
            excludedIds: 0
          };
        case 'cancel':
          return {};
        default:
          throw Error(input.action);
      }
    }
    const realDateNow = Date.now;
    let clockOffset = 0;
    Date.now = () => realDateNow() + clockOffset;
    createRoot(document.getElementById('root')).render(React.createElement(Page, { invoke }));
    const button = label => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === label);
    const disclosure = () => [...document.querySelectorAll('button')].find(b => b.textContent.includes('在用会话库与解析来源'));
    const checkboxByPath = p => document.querySelector('input[type="checkbox"][aria-label="' + p + '"]');
    const wait = async fn => { for (let i = 0; i < 200; i++) { if (fn()) return; await new Promise(r => setTimeout(r, 10)); } throw Error('界面未到达预期状态：' + document.body.innerText); };
    const check = (v, m) => { if (!v) throw Error(m); };
    const when = async label => { await wait(() => button(label) && !button(label).disabled); button(label).click(); };
    (async () => {
      // 1. 有候选库只读统计时：直接按预选主库展示真实线程数与对齐条，并明确标注候选库。
      await wait(() => document.body.innerText.includes('42 / 42 个线程 · 已选 1/2 候选库'));
      check(document.body.innerText.includes('未检测到运行中的 Codex，当前按已选候选库统计'), '缺少候选库统计说明');
      check(!document.body.innerText.includes('0 / 0 个线程') && !document.body.innerText.includes('2 个在用库'), '不得误显 0/0 或 2 个在用库');
      check(disclosure()?.getAttribute('aria-expanded') === 'false', '已有默认候选库统计时保持默认折叠');

      // 2. 展开后清空勾选并切回窗口聚焦：自动刷新须保留用户的空选择，不能重新勾回默认库。
      disclosure().click();
      await wait(() => checkboxByPath(primaryPath) && checkboxByPath(legacyPath));
      check(document.body.innerText.includes('已按默认路径预选') && document.body.innerText.includes('默认不勾选'), '默认预选与未选候选库提示应区分');
      checkboxByPath(primaryPath).click();
      await wait(() => document.body.innerText.includes('待确认在用会话库'));
      check(!document.body.innerText.includes('全部会话已对齐') && !document.body.innerText.includes('0 / 0 个线程'), '取消全部勾选时须降级待确认');
      check(button('手动同步…')?.disabled, '清空勾选后手动同步必须保持禁用');
      const statusBeforeEmptyFocus = calls.filter(c => c.action === 'status').length;
      window.dispatchEvent(new Event('focus'));
      await wait(() => calls.filter(c => c.action === 'status').length === statusBeforeEmptyFocus + 1);
      await new Promise(r => setTimeout(r, 40));
      check(!checkboxByPath(primaryPath).checked && !checkboxByPath(legacyPath).checked, '窗口重新聚焦后应保留用户清空的候选库选择');
      check(button('手动同步…')?.disabled && document.body.innerText.includes('待确认在用会话库'), '保留空选择后手动同步不得重新变可点');
      checkboxByPath(legacyPath).click();
      await wait(() => document.body.innerText.includes('发现 3 个待对齐线程') && Boolean(button('对齐 3 个会话…')));

      // 3. 候选库不可读时同样降级待确认并自动展开列表。
      mode = 'candidate-unreadable';
      await when('刷新状态');
      await wait(() => document.body.innerText.includes('待确认在用会话库') && document.body.innerText.includes('发现 2 个候选库'));
      check(disclosure()?.getAttribute('aria-expanded') === 'true', '无法统计候选库时应自动展开列表');

      // 4. 切回候选库统计并验证手动同步预览与窗口聚焦自动转正。
      mode = 'candidate-stats';
      await when('刷新状态');
      await wait(() => document.body.innerText.includes('42 / 42 个线程 · 已选 1/2 候选库'));
      await when('手动同步…');
      await wait(() => button('执行同步') && document.body.innerText.includes('42 个线程'));
      const previewCall = calls.find(c => c.action === 'preview');
      check(JSON.stringify(previewCall) === JSON.stringify({ action: 'preview', id: 'candidate-token', stores: ['A'] }), '手动同步应携带预选候选库');
      await when('取消');
      await wait(() => !document.querySelector('[role=dialog]'));

      // 模拟启动 Codex 后切回窗口聚焦（越过 3s 节流窗口）-> 自动触发一次 status 刷新并升级为正式在用库态。
      mode = 'observed';
      clockOffset += 4000;
      const statusCountBeforeFocus = calls.filter(c => c.action === 'status').length;
      window.dispatchEvent(new Event('focus'));
      await wait(() => document.body.innerText.includes('42 / 42 个线程 · 1 个在用库') && !document.body.innerText.includes('未检测到运行中的 Codex'));
      const statusCountAfterFocus = calls.filter(c => c.action === 'status').length;
      check(statusCountAfterFocus === statusCountBeforeFocus + 1, '窗口聚焦应自动刷新一次转正在用库');

      // 已确认在用库后再次聚焦不得重复触发 status 刷新。
      window.dispatchEvent(new Event('focus'));
      await new Promise(r => setTimeout(r, 80));
      check(calls.filter(c => c.action === 'status').length === statusCountAfterFocus, '已确认在用库后聚焦不得重复刷状态');
      document.title = 'CANDIDATE_UI_PASS';
    })().catch(e => document.title = 'CANDIDATE_UI_FAIL ' + e.message);
  `;
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'test' }, path.join(frontend, 'vite.config.js'));
  const bundle = await build({
    configFile: false, root: frontend, logLevel: 'silent',
    resolve: config.resolve, esbuild: { jsx: 'automatic' },
    plugins: [{
      name: 'history-candidate-test',
      resolveId(id) { if (id === 'history-candidate-test') return '\0' + id; },
      load(id) { if (id === '\0history-candidate-test') return entry; }
    }],
    build: {
      write: false, minify: false,
      rollupOptions: {
        input: 'history-candidate-test',
        output: { format: 'iife', inlineDynamicImports: true, manualChunks: undefined }
      }
    }
  });
  const code = bundle.output.find(item => item.type === 'chunk' && item.isEntry).code;
  await writeFile(path.join(dir, 'page.js'), code);
  await writeFile(path.join(dir, 'index.html'), '<!doctype html><meta charset="utf-8"><title>test</title><div id="root"></div><script src="page.js"></script>');
  const { stdout } = await promisify(execFile)(chrome, [
    '--headless', '--disable-gpu', '--disable-background-networking', '--no-first-run',
    '--disable-breakpad', '--disable-crash-reporter', '--use-mock-keychain', '--password-store=basic',
    '--disable-extensions', '--no-sandbox', '--user-data-dir=' + path.join(dir, 'profile'),
    '--dump-dom', '--virtual-time-budget=15000', new URL('file://' + path.join(dir, 'index.html')).href
  ], { timeout: 35000, maxBuffer: 2 ** 20 });
  assert.match(stdout, /<title>CANDIDATE_UI_PASS<\/title>/, stdout.match(/<title>.*?<\/title>/)?.[0]);
});
