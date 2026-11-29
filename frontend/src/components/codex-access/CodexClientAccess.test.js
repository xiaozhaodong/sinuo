import test from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { build, loadConfigFromFile } from 'vite';

const component = fileURLToPath(new URL('./CodexClientAccess.jsx', import.meta.url));
const frontend = fileURLToPath(new URL('../../../', import.meta.url));
const chrome = process.env.CHROME_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium', '/usr/bin/google-chrome'
].find(existsSync);

test('共用客户端接入 Sheet 与全局 Toast 处理范围、凭据、结果、延后、恢复与还原', { skip: !chrome && '需通过 CHROME_BIN 指定 Chrome' }, async t => {
  const dir = await mkdtemp(path.join(tmpdir(), 'codex-access-ui-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const entry = `
    import React from 'react';
    import { createRoot } from 'react-dom/client';
    import { ToastProvider } from '@contexts/ToastContext.jsx';
    import ToastHost from '@components/notifications/ToastHost.jsx';
    import useGlobalToasts from '@hooks/useGlobalToasts.js';
    import { CodexClientAccessProvider, useCodexClientAccess } from ${JSON.stringify(component)};
    const calls = [];
    let linked = true;
    let managed = true;
    let listenerMode = 'subscription';
    let waiting = null;
    let lastResult = null;
    let generationRequestID = '';
    let suspect = false;
    let scenario = 'scope';
    let finishExecution;
    let firstDeferAccessURL = 'http://127.0.0.1:28088/first-defer-secret/v1';
    const store = {path:'/tmp/state_5.sqlite',identity:'A',target:'openai',source:'候选库',candidate:true,
      total:2,active:1,archived:1,pending:2,expected:1,excluded:1,providers:{openai:2},
      activeByProvider:{openai:1},archivedByProvider:{openai:1}};
    const listener = {initialized:true,enabled:true,mode:'subscription',state:'running',listenAddr:'127.0.0.1:28088',
      activeRequests:2,activeWebSockets:1,clients:['CLI work']};
    const history = {state:'preview',discovery:{target:'openai',sqlitePath:store.path,stores:[store],configPaths:['/tmp/config.toml']},stores:[store],unique:2,
      logs:{update:1,aligned:0,blocked:1,grownFiles:1,growthBytes:1,skipped:{'日志未找到，续聊未验证':1}},excludedIds:0,
      activeExclusions:{ids:0,rows:0,files:0},archivedExclusions:{ids:1,rows:1,files:1},
      excluded:[{id:'thread-archive',path:store.path,provider:'openai',archived:true}]};
    const diff = [{file:'/tmp/config.toml',key:'model_provider',before:'"openai"',after:'"sinuoo"'},
      {file:'/tmp/config.toml',key:'features.api_key_model_discovery',before:'false',after:'true'},
      {file:'/tmp/config.toml',key:'experimental_bearer_token',after:'<入口令牌>'}];
    const status = () => ({state:'status',linked,managed,currentProvider:'openai',listener:{...listener,mode:listenerMode},pending:waiting,lastResult,generationRequestID,
      notice:suspect?'订阅直通连续返回 403':'',suggestMain:suspect,requestID:suspect?'request-403':''});
    async function invoke(input) {
      calls.push(input);
      switch(input.action) {
        case 'status':
          if (input.profile === 'review-missing') {
            return {...status(), currentProvider: '', managed: false, issues: ['未找到 profile "review-missing" 对应的配置']};
          }
          return status();
        case 'progress': return {phase:'scanning',done:1,total:2};
        case 'preview':
          if(!linked) return {...status(),state:'preview',token:'only-listener',target:'sinuoo'};
          if(input.token === 'pending-batch') return {...status(),state:'preview',token:'review-token',target:'openai',history};
          if(scenario === 'scope') {
            const base = {...status(),state:'preview',token:'scope-token',target:'sinuoo',diff,history};
            if(!input.stores?.length) return {...base,state:'needsSelection',history:{...history,state:'needsSelection'}};
            if(input.adopt !== true || input.mainToken !== 'demo-main-token' || input.correctURL !== true) {
              return {...base,issues:['已存在同名表'],canAdopt:true,needsMainToken:true,canCorrectURL:true};
            }
            return {...base,canCorrectURL:true};
          }
          return {...status(),state:'preview',token:'waiting-token',target:input.operation === 'enable' ? 'openai' : 'sinuoo',diff,history,
            running:'Codex 正在使用会话库',canDefer:true};
        case 'execute':
          if(scenario === 'cancel-executing') return new Promise(resolve => { finishExecution = resolve; });
          waiting=null; return {...status(),state:'partial',target:'sinuoo',diff,
            history:{...history,excludedIds:1,state:'partial',stores:[{...store,updated:1,pending:1}]}};
        case 'cancel':
          if(finishExecution) {
            finishExecution({...status(),state:'rolledBack'});
            finishExecution = undefined;
          }
          return status();
        case 'defer': {
          waiting = {state:'waiting',id:'pending-batch',operation:'enable',target:'openai',originalEnabled:false};
          const once = firstDeferAccessURL;
          firstDeferAccessURL = '';
          return {...status(),state:'pending',...(once ? {accessURL:once} : {})};
        }
        case 'continue': waiting={...waiting,state:'review'}; return {...status(),state:'review'};
        case 'reverse': waiting=null; return status();
        case 'preference': linked=input.linked; waiting=null; return status();
        case 'previewRestore':
          return {...status(),state:'restorePreview',batchId:input.token,currentProvider:'sinuoo',target:'openai',
            restoreConfigPaths:['/tmp/config.toml'],message:'检测到切换后有新对话',
            history:{state:'recovery',restoreCase:'B',files:1,unique:2,newThreads:1,restoreScope:['thread-1 · /tmp/a.jsonl'],conflicts:[]}};
        case 'restoreCompleted':
          return {...status(),state:'rolledBack',batchId:input.token,lastSwitch:input.token,canUndoRestore:true,message:'已还原上次切换'};
        case 'undoRestore':
          return {...status(),state:'status',lastSwitch:input.token,canUndoRestore:false};
        default: throw Error(input.action);
      }
    }
    function Actions() {
      const client = useCodexClientAccess();
      return React.createElement(React.Fragment, null,
        React.createElement('button',{onClick:()=>client.open({})},'打开切换选项'),
        React.createElement('button',{onClick:()=>client.open({operation:'enable'})},'从请求页启用'),
        React.createElement('button',{onClick:()=>client.open({operation:'disable'})},'反拨停用'),
        React.createElement('button',{onClick:()=>client.open({restoreSwitch:'snap-1'})},'打开还原预览'),
        React.createElement('button',{onClick:()=>client.setLinked(false)},'关闭联动'),
        React.createElement('button',{onClick:()=>{
          waiting=null;
          generationRequestID='completed-response';
          lastResult={state:'partial',batchId:'pending-batch',operation:'enable',target:'openai',listener,
            history:{...history,excludedIds:1,state:'partial',stores:[{...store,updated:1,pending:1}]}};
          client.refresh();
        }},'模拟检测到退出并完成'),
        React.createElement('button',{onClick:()=>{
          waiting=null;
          lastResult={state:'partial',batchId:'bg-batch-2',operation:'enable',target:'openai',listener,
            history:{...history,excludedIds:1,state:'partial',stores:[{...store,updated:1,pending:1}]}};
          client.refresh();
        }},'模拟后台关闭时完成'),
        React.createElement('button',{onClick:client.refresh},'刷新全局状态'));
    }
    const initialTrayIntent = { operation: 'disable' };
    function Harness() {
      const { toasts, pendingCount, showToast, dismissToast } = useGlobalToasts();
      return React.createElement(ToastProvider, { showToast },
        React.createElement(CodexClientAccessProvider, { invoke, enabled: true, trayIntent: initialTrayIntent },
          React.createElement(Actions)),
        React.createElement(ToastHost, { toasts, pendingCount, onDismiss: dismissToast }));
    }
    createRoot(document.getElementById('root')).render(React.createElement(Harness));
    const button = label => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === label);
    const wait = async fn => {for(let i=0;i<240;i++){if(fn())return;await new Promise(r=>setTimeout(r,10))}throw Error(document.body.innerText)};
    const has = text => document.body.innerText.includes(text);
    const check = (v,m) => {if(!v)throw Error(m)};
    const when = async label => {await wait(()=>button(label) && !button(label).disabled);button(label).click()};
    const checkboxes = () => [...document.querySelectorAll('[role=dialog] input[type=checkbox]')];
    const setField = (input, value) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(input,value);
      input.dispatchEvent(new Event('input',{bubbles:true}));
    };
    const lastCall = action => calls.findLast(c=>c.action===action);
    const same = (a,b) => JSON.stringify(a)===JSON.stringify(b);
    (async()=>{
      await wait(()=>has('停用 Codex 独立入口') && has('选择实际使用的库'));
      check(checkboxes()[0].checked,'应预选配置指向的库');
      await when('确认所选库并预览');
      await wait(()=>has('核对配置冲突与凭据'));
      const field = document.querySelector('#client-access-main-token');
      check(field.type==='password','凭据须遮蔽');
      check(button('重新预览').disabled,'需确认同名表与地址选项');
      checkboxes().forEach(input=>input.click());
      setField(field,'demo-main-token');await when('重新预览');
      await wait(()=>button('确认执行'));
      check(!has('demo-main-token') && has('<入口令牌>'),'预览须展示脱敏值');
      check(has('CLI work') && has('在途请求 2') && has('活动 1 · 归档 1'),'缺少客户端或库影响');
      check(has('首行变长 1 个文件') && has('共增加 1 字节') && has('分页 fork 或回退'),'需展示首行增量和分页风险');
      check(has('[features]') && has('api_key_model_discovery = true') && has('false → true'),'需显示功能配置差异');
      check(button('确认执行').disabled,'退出客户端后才能执行');
      checkboxes()[0].click();await when('确认执行');await wait(()=>has('部分完成'));
      check(same(lastCall('execute'),{action:'execute',token:'scope-token'}),'执行时只提交标识');
      check(has('thread-archive')&&has('日志未找到')&&has('实际更新 1 行'),'缺少同步结果明细');
      await when('关闭');

      // 未接管客户端（managed=false）但独立入口运行在账号池模式时，弹窗不得把独立入口卡片标成「当前」。
      managed=false;listenerMode='pool';
      await when('打开切换选项');await wait(()=>has('作用域 Profile') && has('独立入口 · 账号池'));
      const unmanagedSubCard = [...document.querySelectorAll('[role=dialog] button')].find(b=>b.textContent.includes('独立入口 · 账号池'));
      const unmanagedMainCard = [...document.querySelectorAll('[role=dialog] button')].find(b=>b.textContent.includes('主端口 · 账号池'));
      const hasCurrentBadge = card => [...card.querySelectorAll('span')].some(s=>s.textContent.trim()==='当前');
      check(unmanagedSubCard && !hasCurrentBadge(unmanagedSubCard) && unmanagedSubCard.textContent.includes('预览切换'),'未接管客户端时独立入口卡片不得标为当前');
      check(unmanagedMainCard && !hasCurrentBadge(unmanagedMainCard),'未接管客户端时主端口卡片不得标为当前');
      await when('关闭');
      managed=true;listenerMode='subscription';

      await when('打开切换选项');await wait(()=>has('作用域 Profile'));
      const profileInput = document.querySelector('#client-access-profile');
      setField(profileInput,'review-missing');await when('核对 profile');
      await wait(()=>has('未找到 profile "review-missing" 对应的配置') && has('配置异常'));
      const mainCard = [...document.querySelectorAll('[role=dialog] button')].find(b=>b.textContent.includes('主端口 · 账号池'));
      const subCard = [...document.querySelectorAll('[role=dialog] button')].find(b=>b.textContent.includes('独立入口 · 订阅直通'));
      check(mainCard?.disabled && subCard?.disabled,'profile 异常时应禁用切换卡片');
      setField(profileInput,'');await when('核对 profile');
      await wait(()=>!has('未找到 profile "review-missing" 对应的配置') && !mainCard.disabled);
      await when('关闭');

      scenario='defer';await when('从请求页启用');await wait(()=>has('正在使用会话库'));
      check(!button('确认执行'),'运行中不能立即执行');
      await when('先启停入口，退出后切换');await wait(()=>has('原入口状态'));
      check(has('一次性接入地址（仅展示这一次）') && has('http://127.0.0.1:28088/first-defer-secret/v1') && Boolean(button('复制地址')),'延后待办页须展示一次性接入地址');
      check(same(lastCall('defer'),{action:'defer',token:'waiting-token'}),'延后需用预览标识');
      await when('关闭');await when('查看待办');
      await wait(()=>button('重新检查并继续'));
      check(button('重新检查并继续').disabled,'恢复写入需确认退出客户端');
      checkboxes()[0].click();await when('重新检查并继续');await when('查看新预览');
      await wait(()=>button('确认执行'));check(same(lastCall('preview'),{action:'preview',operation:'enable',profile:'',token:'pending-batch'}),'新预览需关联待办');
      checkboxes()[0].click();await when('确认执行');await wait(()=>has('部分完成'));await when('关闭');

      await when('从请求页启用');await when('先启停入口，退出后切换');await wait(()=>has('原入口状态'));
      await when('关闭');await when('反拨停用');await when('撤回提前启停');await wait(()=>has('已恢复入口'));
      check(same(lastCall('reverse'),{action:'reverse',token:'pending-batch'}),'反拨使用待办标识');await when('关闭');

      await when('从请求页启用');await when('先启停入口，退出后切换');await wait(()=>has('原入口状态'));
      await when('模拟检测到退出并完成');await wait(()=>document.querySelector('[role=dialog]').innerText.includes('实际更新 1 行'));
      await when('核对生成请求');await wait(()=>has('completed-response'));
      await when('关闭');

      await when('模拟后台关闭时完成');await when('查看详情');
      await wait(()=>has('thread-archive'));await when('关闭');

      await when('打开还原预览');await wait(()=>has('预览还原上次切换') && has('情况 B'));
      check(button('确认还原').disabled,'还原前须确认退出');
      checkboxes()[0].click();await when('确认还原');await wait(()=>has('已撤回') && button('撤回上一次还原'));
      check(same(lastCall('restoreCompleted'),{action:'restoreCompleted',token:'snap-1'}),'还原提交快照标识');
      const undoBeforeConfirm = calls.filter(c=>c.action==='undoRestore').length;
      await when('撤回上一次还原');
      await wait(()=>has('确认撤回上次还原？') && button('确认撤回还原'));
      check(calls.filter(c=>c.action==='undoRestore').length===undoBeforeConfirm,'撤回上次还原须经二次确认后才能写盘');
      await when('确认撤回还原');
      await wait(()=>has('已撤回上次还原，配置与会话已恢复至还原前状态') && !has('作用域 Profile'));
      check(same(lastCall('undoRestore'),{action:'undoRestore',token:'snap-1'}),'撤回上次还原提交快照标识');
      await when('关闭');

      await when('关闭联动');await wait(()=>lastCall('preference'));
      const beforeNotice = calls.filter(c=>c.action==='execute').length;
      suspect=true;await when('刷新全局状态');await when('预览停用独立入口…');
      await wait(()=>button('确认执行'));check(!checkboxes().length && !has('SQLite 索引'),'关闭联动后启停只影响监听');
      await when('取消');check(calls.filter(c=>c.action==='execute').length===beforeNotice,'预览和取消期间不得提交');
      check(same(lastCall('cancel'),{action:'cancel',token:'only-listener'}),'取消释放预览标识');

      scenario='cancel-executing';await when('反拨停用');await when('确认执行');await when('取消执行');
      await wait(()=>has('已撤回'));check(same(lastCall('cancel'),{action:'cancel',token:'only-listener'}),'在办取消使用同一个预览标识');
      document.title='ACCESS_UI_PASS';
    })().catch(error=>document.title='ACCESS_UI_FAIL '+error.message);
  `;
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'test' }, path.join(frontend, 'vite.config.js'));
  const bundle = await build({
    configFile: false, root: frontend, logLevel: 'silent',
    resolve: config.resolve, esbuild: { jsx: 'automatic' },
    plugins: [{
      name: 'codex-access-component-test',
      resolveId(id) { if (id === 'codex-access-component-test') return '\0'+id; },
      load(id) { if (id === '\0codex-access-component-test') return entry; }
    }],
    build: { write: false, minify: false, rollupOptions: { input: 'codex-access-component-test',
      output: { format: 'iife', inlineDynamicImports: true } } }
  });
  const code = bundle.output.find(item => item.type === 'chunk' && item.isEntry).code;
  await writeFile(path.join(dir, 'page.js'), code);
  await writeFile(path.join(dir, 'index.html'), '<!doctype html><meta charset="utf-8"><title>test</title><div id="root"></div><script src="page.js"></script>');
  const { stdout } = await promisify(execFile)(chrome, [
    '--headless', '--disable-gpu', '--disable-background-networking', '--no-first-run',
    '--disable-breakpad', '--disable-crash-reporter', '--use-mock-keychain', '--password-store=basic',
    '--disable-extensions', '--no-sandbox', '--user-data-dir='+path.join(dir, 'profile'),
    '--dump-dom', '--virtual-time-budget=16000', pathToFileURL(path.join(dir, 'index.html')).href
  ], { timeout: 35000, maxBuffer: 2 ** 20 });
  assert.match(stdout, /<title>ACCESS_UI_PASS<\/title>/, stdout.match(/<title>[\s\S]*?<\/title>/)?.[0]);
});
