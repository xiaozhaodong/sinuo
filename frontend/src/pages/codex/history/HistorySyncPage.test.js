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

// 在独立临时浏览器配置中点击真实 React 组件，Wails 边界只收动作、选择项和后端标识。
test('同步会话组件支持预览、取消、确认、分页明细和恢复', { skip: !chrome && '需通过 CHROME_BIN 指定 Chrome' }, async t => {
  const dir = await mkdtemp(path.join(tmpdir(), 'history-ui-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const entry = `
    import React from 'react';
    import { createRoot } from 'react-dom/client';
    import Page from ${JSON.stringify(page)};
    const calls = [];
    const store = {path:'/tmp/state_5.sqlite',identity:'A',target:'local',source:'测试库',candidate:false,total:2,
      pending:2,active:1,archived:1,expected:1,excluded:1,updated:0,providers:{openai:2}};
    const discovery = {target:'local',stores:[store],configPaths:['/tmp/config.toml']};
    const base = {discovery,stores:[store],unique:2,logs:{update:1,aligned:0,blocked:1,skipped:{'日志未找到，续聊未验证':1}},
      excludedIds:1,activeExclusions:{ids:0,rows:0,files:0},archivedExclusions:{ids:1,rows:1,files:1},
      excluded:[{id:'thread-archived',path:store.path,provider:'openai',archived:true}]};
    let recovery = false, repaired = false;
    async function invoke(input) {
      calls.push(input);
      switch(input.action) {
        case 'pending': return {state:'pending',unfinished:recovery ? [{id:'batch-id'}] : []};
        case 'status': return {...base,state:'status',token:'status-token'};
        case 'preview': return {...base,excludedIds:repaired?0:1,state:'preview',token:'preview-token'};
        case 'execute': return {...base,state:'partial',stores:[{...store,updated:1,pending:1}]};
        case 'cancel': return {};
        case 'inspect':return {state:'recovery',batchId:'batch-id',message:'已核对',canResume:recovery==='resume',canFinish:recovery==='finish'};
        case 'rollback': return {state:'rolledBack',message:'已撤回'};
        case 'resume':return {...base,state:'partial'};
        case 'finish':return {...base,state:'blocked'};
        default: throw Error(input.action);
      }
    }
    createRoot(document.getElementById('root')).render(React.createElement(Page,{invoke}));
    const button = label => [...document.querySelectorAll('button')].find(b => b.textContent === label);
    const wait = async fn => {for(let i=0;i<200;i++){if(fn())return;await new Promise(r=>setTimeout(r,10))}throw Error('界面未到达预期状态：'+document.body.innerText)};
    const check = (v,m) => {if(!v)throw Error(m)};
    const when = async label => {await wait(()=>button(label) && !button(label).disabled);button(label).click()};
    (async()=>{
      await when('预览同步'); await wait(()=>button('执行同步')); check(button('执行同步').disabled,'须确认');
      document.querySelector('input[type=checkbox]').click();check(button('执行同步').disabled,'有排除项必须拦住整批');
      repaired=true;await when('取消');await when('预览同步');await wait(()=>button('执行同步'));
      document.querySelector('input[type=checkbox]').click();await when('执行同步');
      await wait(()=>document.body.innerText.includes('部分完成'));
      check(document.body.innerText.includes('thread-archived') && document.body.innerText.includes('归档'),'缺少排除明细');
      check(document.body.innerText.includes('实际更新 1 行') && document.body.innerText.includes('日志未找到'),'结算或日志缺失');
      const exec = calls.find(c=>c.action==='execute');
      check(JSON.stringify(exec)===JSON.stringify({action:'execute',id:'preview-token'}),'客户端提交了写入清单');
      recovery=true;await when('刷新状态');await when('核对批次');await wait(()=>button('撤回本批写入'));
      check(button('撤回本批写入').disabled,'撤回前须确认');
      document.querySelector('input[type=checkbox]').click();await when('撤回本批写入');
      await wait(()=>document.body.innerText.includes('已撤回本批改动'));
      for (const [mode, action, expected] of [['resume','继续同步余下的库','部分完成'],['finish','核验并完成','已迁移 0']]) {
        recovery=mode;await when('刷新状态');await when('核对批次');await wait(()=>button(action));
        check(button(action).disabled,'恢复前须确认');
        document.querySelector('input[type=checkbox]').click();await when(action);
        await wait(()=>document.body.innerText.includes(expected));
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
