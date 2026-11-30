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

const cardComponent = fileURLToPath(new URL('./CodexSubscriptionProxyCard.jsx', import.meta.url));
const accessComponent = fileURLToPath(new URL('./CodexClientAccess.jsx', import.meta.url));
const frontend = fileURLToPath(new URL('../../../', import.meta.url));
const chrome = process.env.CHROME_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/chromium', '/usr/bin/google-chrome'
].find(existsSync);

test('CodexStandardAccessView 与未接入切换守卫：P2-1/P2-2/P1-10/P2-6', { skip: !chrome && '需通过 CHROME_BIN 指定 Chrome' }, async (t) => {
  const dir = await mkdtemp(path.join(tmpdir(), 'codex-standard-view-ui-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const entry = `
    import React, { useState } from 'react';
    import { createRoot } from 'react-dom/client';
    import { ToastProvider } from '@contexts/ToastContext.jsx';
    import { CodexClientAccessProvider } from ${JSON.stringify(accessComponent)};
    import CodexSubscriptionProxyCard from ${JSON.stringify(cardComponent)};

    const accessCalls = [];
    const proxySaveCalls = [];
    let historyMode = 'pending'; // 'pending' | 'error' | 'ready' | 'delayedUnfinished' | 'snapshots'
    let canUndoRestore = false;
    let restoreIncomplete = false;
    let lastSwitch = '';
    let lastSwitchSummary = null;
    let completedManual = [];
    let poolEnabled = true;
    let poolStatusError = '';
    let poolAvailableCount = 2;
    let historyCalls = 0;
    let allowAdvancedSave = false;
    let lagAccessRevision = 0;
    let statusDelayMs = 0;
    let accessStatusDelayMs = 0;
    let raceRotateReads = false;
    let runtimeReadDone = false;
    let releaseAccessRead;
    let capturedAccessRevision;
    let rotateSeq = 0;
    let proxyConfig = {
      initialized: true,
      enabled: false,
      mode: 'pool',
      listenHost: '127.0.0.1',
      listenPort: 28088,
      wsCompression: 'auto',
      accessConfigured: true,
      revision: 3
    };
    let proxyStatus = {
      state: 'stopped',
      listenAddr: '',
      activeRequests: 0,
      activeWebSockets: 0,
      mode: 'pool'
    };

    window._wails = { environment: { OS: 'darwin' } };
    window.__wailsListeners = {};
    window.__mockWails = {
      GetCodexSubscriptionProxyConfig: async () => ({
        initialized: proxyConfig.initialized,
        enabled: proxyConfig.enabled,
        mode: proxyConfig.mode,
        listen_host: proxyConfig.listenHost,
        listen_port: proxyConfig.listenPort,
        ws_compression: proxyConfig.wsCompression,
        access_configured: proxyConfig.accessConfigured,
        revision: proxyConfig.revision
      }),
      GetCodexSubscriptionProxyStatus: async () => {
        if (statusDelayMs > 0) {
          await new Promise((r) => setTimeout(r, statusDelayMs));
        }
        if (raceRotateReads) runtimeReadDone = true;
        return {
          state: proxyStatus.state,
          revision: proxyStatus.revision || 0,
          listen_addr: proxyStatus.listenAddr,
          active_requests: proxyStatus.activeRequests,
          active_websockets: proxyStatus.activeWebSockets,
          mode: proxyStatus.mode
        };
      },
      RotateCodexSubscriptionProxyAccess: async () => {
        rotateSeq += 1;
        proxyConfig = {
          ...proxyConfig,
          initialized: true,
          enabled: true,
          revision: proxyConfig.revision + 1
        };
        proxyStatus = {
          ...proxyStatus,
          state: 'running',
          revision: proxyConfig.revision,
          listenAddr: '127.0.0.1:28088',
          mode: proxyConfig.mode
        };
        const secret = 'rotated-secret-' + rotateSeq;
        return {
          config: {
            initialized: proxyConfig.initialized,
            enabled: proxyConfig.enabled,
            mode: proxyConfig.mode,
            listen_host: proxyConfig.listenHost,
            listen_port: proxyConfig.listenPort,
            ws_compression: proxyConfig.wsCompression,
            access_configured: true,
            revision: proxyConfig.revision
          },
          access_secret: secret,
          access_url: 'http://127.0.0.1:28088/subscription/' + secret + '/backend-api/codex'
        };
      },
      GetPrivacySettings: async () => ({}),
      SaveCodexSubscriptionProxyConfig: async (input) => {
        proxySaveCalls.push(input);
        if (!allowAdvancedSave) {
          throw new Error('SaveCodexSubscriptionProxyConfig must not be called by manual start button');
        }
        proxyConfig = {
          ...proxyConfig,
          enabled: input.enabled,
          mode: input.mode,
          listenHost: input.listen_host,
          listenPort: input.listen_port,
          wsCompression: input.ws_compression,
          revision: proxyConfig.revision + 1
        };
        proxyStatus = {
          ...proxyStatus,
          revision: proxyConfig.revision,
          mode: proxyConfig.mode
        };
        return {
          config: {
            initialized: proxyConfig.initialized,
            enabled: proxyConfig.enabled,
            mode: proxyConfig.mode,
            listen_host: proxyConfig.listenHost,
            listen_port: proxyConfig.listenPort,
            ws_compression: proxyConfig.wsCompression,
            access_configured: proxyConfig.accessConfigured,
            revision: proxyConfig.revision
          }
        };
      }
    };

    let resolvePendingHistory;
    let resolveDelayedHistory;
    async function historyInvoke(input) {
      historyCalls++;
      if (historyMode === 'pending') {
        return new Promise((resolve) => {
          resolvePendingHistory = resolve;
        });
      }
      if (historyMode === 'delayedUnfinished') {
        return new Promise((resolve) => {
          resolveDelayedHistory = resolve;
        });
      }
      if (historyMode === 'error') {
        throw new Error('history sqlite unreadable');
      }
      if (historyMode === 'snapshots') {
        return {
          state: 'status',
          discovery: { target: 'openai', configPaths: ['/custom/home/config.toml'], stores: [] },
          stores: [],
          unfinished: [],
          completed: completedManual
        };
      }
      return {
        state: 'status',
        discovery: { target: 'openai', configPaths: ['/custom/home/config.toml'], stores: [] },
        stores: [],
        unfinished: [],
        completed: []
      };
    }

    let manualSeq = 0;
    async function accessInvoke(input) {
      accessCalls.push(input);
      if (input.action === 'status') {
        const gateThisRead = raceRotateReads;
        if (!gateThisRead && accessStatusDelayMs > 0) {
          await new Promise((r) => setTimeout(r, accessStatusDelayMs));
        }
        const readResult = {
          state: 'status',
          linked: true,
          managed: false,
          currentProvider: 'openai',
          profile: '',
          configExists: true,
          configPaths: ['/custom/home/config.toml'],
          mainPort: 8010,
          requireMainAuth: false,
          poolEnabled,
          poolAvailableCount,
          poolStatusError,
          canUndoRestore,
          restoreIncomplete,
          lastSwitch,
          lastSwitchSummary,
          listener: {
            ...proxyConfig,
            revision: lagAccessRevision > 0 ? lagAccessRevision : proxyConfig.revision,
            listen_host: proxyConfig.listenHost,
            listen_port: proxyConfig.listenPort,
            ws_compression: proxyConfig.wsCompression,
            state: proxyStatus.state,
            listenAddr: proxyStatus.listenAddr
          }
        };
        if (gateThisRead) {
          capturedAccessRevision = readResult.listener.revision;
          await new Promise((resolve) => { releaseAccessRead = resolve; });
        }
        return readResult;
      }
      if (input.action === 'startManualEntry') {
        manualSeq += 1;
        proxyConfig = { ...proxyConfig, enabled: true, mode: 'subscription', revision: proxyConfig.revision + 1 };
        proxyStatus = { ...proxyStatus, state: 'running', revision: proxyConfig.revision, listenAddr: '127.0.0.1:28088', mode: 'subscription' };
        return {
          state: 'complete',
          linked: true,
          listener: {
            ...proxyConfig,
            listen_host: proxyConfig.listenHost,
            listen_port: proxyConfig.listenPort,
            ws_compression: proxyConfig.wsCompression,
            state: 'running',
            listenAddr: '127.0.0.1:28088'
          },
          accessURL: 'http://127.0.0.1:28088/subscription/manual-secret-' + manualSeq + '/backend-api/codex',
          message: '独立入口已按订阅直通模式启动并生成新接入地址（未修改本机 Codex 配置）。'
        };
      }
      throw new Error('unexpected access action: ' + input.action);
    }

    function Harness() {
      const [key, setKey] = useState(0);
      const [tabActive, setTabActive] = useState(true);
      return React.createElement(ToastProvider, { showToast: () => {} },
        React.createElement('div', null,
          React.createElement('button', {
            id: 'btn-history-error',
            onClick: () => { historyMode = 'error'; setKey((k) => k + 1); }
          }, '切换历史报错'),
          React.createElement('button', {
            id: 'btn-history-ready',
            onClick: () => { historyMode = 'ready'; canUndoRestore = false; setKey((k) => k + 1); }
          }, '切换历史就绪'),
          React.createElement('button', {
            id: 'btn-undo-restore',
            onClick: () => { historyMode = 'ready'; canUndoRestore = true; setKey((k) => k + 1); }
          }, '切换待撤回还原'),
          React.createElement('button', {
            id: 'btn-pool-err',
            onClick: () => {
              historyMode = 'ready';
              restoreIncomplete = false;
              canUndoRestore = false;
              lastSwitch = '';
              lastSwitchSummary = null;
              completedManual = [];
              poolStatusError = 'sqlite busy';
              poolAvailableCount = 0;
              setKey((k) => k + 1);
            }
          }, '模拟账号池失败'),
          React.createElement('button', {
            id: 'btn-pool-disabled',
            onClick: () => {
              poolEnabled = false;
              poolStatusError = '';
              poolAvailableCount = 0;
              setKey((k) => k + 1);
            }
          }, '模拟账号池未启用'),
          React.createElement('button', {
            id: 'btn-rotate-external',
            onClick: () => {
              proxyConfig = { ...proxyConfig, enabled: true, mode: 'subscription', revision: proxyConfig.revision + 1 };
              proxyStatus = { ...proxyStatus, state: 'running', listenAddr: '127.0.0.1:28088', mode: 'subscription' };
              window.__wailsListeners['codex-subscription-proxy:status']?.({
                state: 'running',
                revision: proxyConfig.revision,
                listen_addr: '127.0.0.1:28088',
                active_requests: 0,
                active_websockets: 0,
                mode: 'subscription'
              });
            }
          }, '模拟外部轮换密钥'),
          React.createElement('button', {
            id: 'btn-tab-deactivate',
            onClick: () => { setTabActive(false); }
          }, '切出页签'),
          React.createElement('button', {
            id: 'btn-tab-reactivate-delayed',
            onClick: () => { historyMode = 'delayedUnfinished'; setTabActive(true); }
          }, '切回页签且延迟返回未完成批次'),
          React.createElement('button', {
            id: 'btn-resolve-delayed',
            onClick: () => {
              resolveDelayedHistory?.({
                state: 'status',
                discovery: { target: 'openai', configPaths: ['/custom/home/config.toml'], stores: [] },
                stores: [],
                unfinished: [{ id: 'batch-unfinished-1', operation: 'attach-main', target: 'sinuoo', state: 'interrupted' }],
                completed: []
              });
            }
          }, '完成延迟历史返回'),
          React.createElement('button', {
            id: 'btn-restore-incomplete',
            onClick: () => {
              historyMode = 'snapshots';
              canUndoRestore = true;
              restoreIncomplete = true;
              lastSwitch = 'linked-snap-1';
              lastSwitchSummary = {
                id: 'linked-snap-1',
                operation: 'attach-subscription',
                fromProvider: 'sinuoo',
                target: 'openai',
                threads: 1,
                backupBytes: 2048,
                completedAt: '2026-11-30T11:00:00Z'
              };
              completedManual = [{
                id: 'manual-snap-1',
                created: '2026-11-30T10:00:00Z',
                target: 'sinuoo',
                fromProvider: 'openai',
                files: 1,
                unique: 1,
                backupBytes: 1024
              }];
              setKey((k) => k + 1);
            }
          }, '模拟未完成还原快照列表'),
          React.createElement('button', {
            id: 'btn-stop-entry',
            onClick: () => {
              proxyConfig = { ...proxyConfig, enabled: false, mode: 'pool', revision: proxyConfig.revision + 1 };
              proxyStatus = { ...proxyStatus, state: 'stopped', revision: 0, listenAddr: '', mode: 'pool' };
              window.__wailsListeners['codex-subscription-proxy:status']?.({
                state: 'stopped',
                listen_addr: '',
                active_requests: 0,
                active_websockets: 0,
                mode: 'pool'
              });
            }
          }, '模拟停用入口'),
          React.createElement('button', {
            id: 'btn-prepare-lagged-save',
            onClick: () => {
              allowAdvancedSave = true;
              lagAccessRevision = proxyConfig.revision;
            }
          }, '准备滞后普通保存'),
          React.createElement('button', {
            id: 'btn-sync-access-rev',
            onClick: () => {
              lagAccessRevision = 0;
              setKey((k) => k + 1);
            }
          }, '同步全局版本'),
          React.createElement('button', {
            id: 'btn-enable-rotate-delays',
            onClick: () => {
              statusDelayMs = 120;
              accessStatusDelayMs = 180;
            }
          }, '启用轮换刷新延迟'),
          React.createElement('button', {
            id: 'btn-clear-rotate-delays',
            onClick: () => {
              statusDelayMs = 0;
              accessStatusDelayMs = 0;
            }
          }, '清除轮换刷新延迟'),
          React.createElement('button', {
            id: 'btn-delete-recreate',
            onClick: () => {
              lagAccessRevision = 0;
              proxyConfig = { ...proxyConfig, initialized: true, enabled: true, mode: 'subscription', revision: 1 };
              proxyStatus = { ...proxyStatus, state: 'running', revision: 1, listenAddr: '127.0.0.1:28088', mode: 'subscription' };
              window.__wailsListeners['codex-subscription-proxy:status']?.({
                state: 'running',
                revision: 1,
                listen_addr: '127.0.0.1:28088',
                active_requests: 0,
                active_websockets: 0,
                mode: 'subscription'
              });
            }
          }, '模拟删除重建回到版本1')
        ),
        React.createElement(CodexClientAccessProvider, { key, invoke: accessInvoke, enabled: true },
          React.createElement(CodexSubscriptionProxyCard, { active: tabActive, historyInvoke, onOpenAccountsTab: () => undefined })
        )
      );
    }

    createRoot(document.getElementById('root')).render(React.createElement(Harness));
    const wait = async (fn) => {
      for (let i = 0; i < 240; i++) {
        if (fn()) return;
        await new Promise((r) => setTimeout(r, 10));
      }
      throw new Error('timeout: ' + document.body.innerText);
    };
    const has = (text) => document.body.innerText.includes(text);
    const check = (cond, msg) => { if (!cond) throw new Error(msg); };
    const button = (label) => [...document.querySelectorAll('button')].find((b) => b.textContent.trim() === label);
    const buttonMatching = (text) => [...document.querySelectorAll('button')].find((b) => b.textContent.includes(text));

    (async () => {
      // P2-2a: 历史尚在加载中时不得闪烁进入标准接入单屏
      await new Promise((r) => setTimeout(r, 80));
      check(!has('独立入口 · 订阅直通'), '历史盘点尚未完成时不应渲染标准接入单屏');
      if (resolvePendingHistory) resolvePendingHistory(null);

      // P2-2b: 历史读取失败时不得进标准接入单屏，必须留在工作台显示读取失败
      document.querySelector('#btn-history-error').click();
      await wait(() => has('本机 Codex 接入') && has('history sqlite unreadable'));
      check(!has('标准前提：'), '历史读取失败时不应进入标准单屏');

      // P2-2c: 存在待撤回还原时不应进标准接入单屏
      document.querySelector('#btn-undo-restore').click();
      await wait(() => has('本机 Codex 接入'));
      check(!has('标准前提：'), 'canUndoRestore=true 时不应进入标准单屏');

      // P2-2d + P2-1: 历史就绪且无待还原时展示标准单屏；展开高级设置后仍无 Profile 输入框。
      document.querySelector('#btn-history-ready').click();
      await wait(() => has('接入本机 Codex') && has('标准前提：'));
      buttonMatching('高级设置（独立入口监听地址）').click();
      await wait(() => Boolean(document.querySelector('input[aria-label="独立入口监听主机"]')));
      check(!document.querySelector('input[aria-label="Codex Profile"]'), 'P2-1 标准页高级设置不应再保留 Profile 输入框');

      // P1-10: 展开手动逃生舱，选择「独立入口（订阅直通）」，即使初始为 pool 停用态也显示「仅启动独立入口获取地址」
      buttonMatching('无 ChatGPT 账号或手动配置').click();
      await wait(() => button('独立入口（订阅直通）'));
      button('独立入口（订阅直通）').click();
      await wait(() => button('仅启动独立入口获取地址'));
      button('仅启动独立入口获取地址').click();
      await wait(() => has('http://127.0.0.1:28088/subscription/manual-secret-1/backend-api/codex') && has('独立入口运行中 · 订阅直通'));
      check(proxySaveCalls.length === 0, '手动启动按钮不得调用 SaveCodexSubscriptionProxyConfig');
      check(accessCalls.some((c) => c.action === 'startManualEntry' && c.settings?.mode === 'subscription'), '应调用后端 startManualEntry');

      // 若内存里已有缓存 URL，但入口随后停用，不卸载组件时仍必须展示「仅启动独立入口获取地址」且片段不含失效 URL
      document.querySelector('#btn-stop-entry').click();
      await wait(() => button('仅启动独立入口获取地址'));
      check(has('请先点击上方按钮启动'), '入口已停用时不应隐藏启动按钮，并应提示当前未运行');
      check(!has('http://127.0.0.1:28088/subscription/manual-secret-1/backend-api/codex'), '入口已停用时片段不得暴露失效 URL');

      // P1-7a: 仅触发真实生产事件 codex-subscription-proxy:status(revision)（不发 codex:client-access-changed），缓存 URL 必须立即失效。
      button('仅启动独立入口获取地址').click();
      await wait(() => has('http://127.0.0.1:28088/subscription/manual-secret-2/backend-api/codex') && has('独立入口运行中 · 订阅直通'));
      document.querySelector('#btn-rotate-external').click();
      await wait(() => button('轮换并获取接入地址') && !has('http://127.0.0.1:28088/subscription/manual-secret-2/backend-api/codex'));

      // P1-6a: 签发新 URL 后进高级页做同端口普通保存（config/status/accessInfo 升至下一版本，但全局 accessStatus 仍滞后 1 个版本），
      // 立即返回标准页时该有效 URL 必须继续可见、不得退化为「轮换并获取接入地址」。
      button('轮换并获取接入地址').click();
      await wait(() => button('确认重新签发'));
      button('确认重新签发').click();
      await wait(() => has('http://127.0.0.1:28088/subscription/manual-secret-3/backend-api/codex'));
      document.querySelector('#btn-prepare-lagged-save').click();
      button('进入高级管理 →').click();
      await wait(() => button('保存配置'));
      button('保存配置').click();
      await wait(() => proxySaveCalls.length === 1 && button('← 返回标准接入'));
      button('← 返回标准接入').click();
      await wait(() => has('接入本机 Codex') && has('http://127.0.0.1:28088/subscription/manual-secret-3/backend-api/codex'));
      check(!button('轮换并获取接入地址') && Boolean(button('重新签发地址')), '同端口普通保存后 accessStatus 短暂滞后时不得退化为轮换按钮');

      // P1-6b: 设置行被外部删除并同端口重建回到版本 1（revision 回退），旧缓存 URL 必须立即清除并提示重新轮换。
      document.querySelector('#btn-delete-recreate').click();
      await wait(() => !has('http://127.0.0.1:28088/subscription/manual-secret-3/backend-api/codex') && Boolean(button('轮换并获取接入地址')));

      // P1-3 (Round 5): 高级页点击真实「轮换密钥」，让运行态和全局状态分别延迟 120ms / 180ms 返回新版本，
      // 两次刷新均完成后新签发的一次性 URL 必须保留可复制；随后收到外部轮换事件则立即清除。
      button('进入高级管理 →').click();
      await wait(() => Boolean(button('轮换密钥')));
      document.querySelector('#btn-enable-rotate-delays').click();
      button('轮换密钥').click();
      await wait(() => Boolean(button('确认轮换')));
      button('确认轮换').click();
      await wait(() => has('http://127.0.0.1:28088/subscription/rotated-secret-1/backend-api/codex'));
      await new Promise((r) => setTimeout(r, 260));
      check(has('http://127.0.0.1:28088/subscription/rotated-secret-1/backend-api/codex'), '高级页主动轮换后延迟回读完成，新签发 URL 必须保持可见可复制');
      check(Boolean(button('复制')), '高级页轮换后应保持可复制按钮');
      document.querySelector('#btn-clear-rotate-delays').click();
      document.querySelector('#btn-rotate-external').click();
      await wait(() => !has('http://127.0.0.1:28088/subscription/rotated-secret-1/backend-api/codex'));

      // 外部轮换发生在运行态读完、全局回读仍在途时，旧回读随后才返回。
      document.querySelector('#btn-enable-rotate-delays').click();
      raceRotateReads = true;
      button('轮换密钥').click();
      await wait(() => Boolean(button('确认轮换')));
      button('确认轮换').click();
      const issuedURL = 'http://127.0.0.1:28088/subscription/rotated-secret-2/backend-api/codex';
      await wait(() => has(issuedURL) && runtimeReadDone && Boolean(releaseAccessRead));
      check(Boolean(button('复制')), 'control: URL should be visible before external rotation');
      check(capturedAccessRevision === proxyConfig.revision, 'control: in-flight global refresh reads the locally rotated revision');
      document.querySelector('#btn-clear-rotate-delays').click();
      document.querySelector('#btn-rotate-external').click();
      proxyStatus = { ...proxyStatus, revision: proxyConfig.revision };
      check(capturedAccessRevision + 1 === proxyConfig.revision, 'control: external event carries the newer revision');
      raceRotateReads = false;
      releaseAccessRead();
      await wait(() => Boolean(button('轮换密钥')) && !button('轮换密钥').disabled);
      await new Promise((r) => setTimeout(r, 120));
      check(!has(issuedURL) && !button('复制'), 'stale URL visible=' + has(issuedURL) + ', copy button visible=' + Boolean(button('复制')) + ' after refresh');
      button('← 返回标准接入').click();
      await wait(() => has('接入本机 Codex'));

      // P2-2: 切回页签期间在刷新完成前不得渲染旧标准页按钮，完成后才按新结果退出标准页显示未完成批次。
      const callsBeforeTabSwitch = historyCalls;
      document.querySelector('#btn-tab-deactivate').click();
      await new Promise((r) => setTimeout(r, 30));
      document.querySelector('#btn-tab-reactivate-delayed').click();
      await wait(() => historyCalls > callsBeforeTabSwitch && has('加载 Codex 客户端接入') && !has('独立入口 · 订阅直通'));
      document.querySelector('#btn-resolve-delayed').click();
      await wait(() => has('发现 1 个未完成的同步批次') && has('batch-unfinished-1'));
      check(!has('标准前提：'), '切回页签发现未完成批次时必须退出标准视图');

      // P2-3: 恢复未完成状态下，历史列表里的联动快照行隐藏清理按钮，但手动同步历史快照仍可清理。
      document.querySelector('#btn-restore-incomplete').click();
      await wait(() => has('最近快照') && has('撤回上次还原'));
      check([...document.querySelectorAll('button')].filter((b) => b.textContent.trim() === '清理').length === 0, 'restoreIncomplete 时联动快照行不得渲染清理按钮');
      buttonMatching('历史同步快照').click();
      await wait(() => [...document.querySelectorAll('button')].filter((b) => b.textContent.trim() === '清理').length === 1);

      // P2-6: 账号池查询失败时展示读取失败与重试按钮，而不是「去添加账号」
      document.querySelector('#btn-pool-err').click();
      await wait(() => has('账号池状态读取失败') && Boolean(button('重试')));
      check(!has('需先添加至少 1 个可用账号'), '账号池报错时不应伪装成 0 账号');

      document.querySelector('#btn-pool-disabled').click();
      await wait(() => has('Codex 账号池路由未启用') && has('account_pool.enabled: true'));
      check(!has('去添加账号'), '账号池未启用时不应引导添加账号');
      check(Boolean(button('刷新状态')), '账号池未启用时应提供刷新入口');
      check([...document.querySelectorAll('button')].filter((b) => b.textContent.trim() === '一键接入…').length === 1, '账号池未启用时只能发起订阅直通接入');

      document.title = 'STANDARD_VIEW_PASS';
    })().catch((err) => {
      document.title = 'STANDARD_VIEW_FAIL ' + err.message;
    });
  `;
  const { config } = await loadConfigFromFile({ command: 'build', mode: 'test' }, path.join(frontend, 'vite.config.js'));
  const bundle = await build({
    configFile: false,
    root: frontend,
    logLevel: 'silent',
    resolve: config.resolve,
    esbuild: { jsx: 'automatic' },
    plugins: [
      {
        name: 'mock-wails-bindings',
        enforce: 'pre',
        resolveId(id) {
          if (id === '@wailsjs/sinuo/app.js' || id.endsWith('/bindings/sinuo/app.js') || id.includes('bindings/sinuo/app')) return '\0mock-wails-app';
          if (id === '@wailsio/runtime') return '\0mock-wails-runtime';
          if (id.includes('@wailsjs')) return '\0mock-wails-app';
          return null;
        },
        load(id) {
          if (id === '\0mock-wails-app') {
            return `
              export const GetCodexSubscriptionProxyConfig = (...args) => window.__mockWails.GetCodexSubscriptionProxyConfig(...args);
              export const GetCodexSubscriptionProxyStatus = (...args) => window.__mockWails.GetCodexSubscriptionProxyStatus(...args);
              export const GetPrivacySettings = (...args) => window.__mockWails.GetPrivacySettings(...args);
              export const SaveCodexSubscriptionProxyConfig = (...args) => window.__mockWails.SaveCodexSubscriptionProxyConfig(...args);
              export const RotateCodexSubscriptionProxyAccess = (...args) => window.__mockWails.RotateCodexSubscriptionProxyAccess(...args);
            `;
          }
          if (id === '\0mock-wails-runtime') {
            return `export const Events = { On: (name, cb) => { window.__wailsListeners[name] = (ev) => cb(ev?.data ?? ev); return () => {}; } };`;
          }
          return null;
        }
      },
      {
        name: 'codex-standard-view-test',
        resolveId(id) { if (id === 'codex-standard-view-test') return `\0${id}`; },
        load(id) { if (id === '\0codex-standard-view-test') return entry; }
      }
    ],
    build: {
      write: false,
      minify: false,
      rollupOptions: {
        input: 'codex-standard-view-test',
        output: { format: 'iife', inlineDynamicImports: true }
      }
    }
  });
  const code = bundle.output.find((item) => item.type === 'chunk' && item.isEntry).code;
  await writeFile(path.join(dir, 'page.js'), code);
  await writeFile(path.join(dir, 'index.html'), '<!doctype html><meta charset="utf-8"><title>test</title><div id="root"></div><script src="page.js"></script>');
  const { stdout } = await promisify(execFile)(chrome, [
    '--headless', '--disable-gpu', '--disable-background-networking', '--no-first-run',
    '--disable-breakpad', '--disable-crash-reporter', '--use-mock-keychain', '--password-store=basic',
    '--disable-extensions', '--no-sandbox', `--user-data-dir=${path.join(dir, 'profile')}`,
    '--dump-dom', '--virtual-time-budget=16000', pathToFileURL(path.join(dir, 'index.html')).href
  ], { timeout: 35000, maxBuffer: 2 ** 20 });
  assert.match(stdout, /<title>STANDARD_VIEW_PASS<\/title>/, stdout.match(/<title>[\s\S]*?<\/title>/)?.[0]);
});
