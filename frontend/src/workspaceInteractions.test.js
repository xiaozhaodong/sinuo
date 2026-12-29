import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { createServer } from 'node:http';
import { env } from 'node:process';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { build } from 'vite';

const chrome = env.CHROME_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'
].find(existsSync);

// 只替换桌面绑定，使用真实的 API 适配、页面状态和 Tailwind 生成的样式。
const bindings = `
  export const GetConfig = () => ({ timezone: 'Asia/Shanghai' });
  export const GetMigrationStatus = () => ({ state: 'ready' });
  export const GetSystemStatus = () => ({});
  export const GetAppUpdateStatus = () => ({});
  export const GetEndpoints = () => [];
  export const GetEndpointRecords = () => [];
  export const GetUpstreamAccounts = () => [];
  export const GetModelPricings = () => [];
  export const GetCodexModelCatalog = () => ({ models: [] });
  export const GetSettingsByCategory = category => category === 'image_generation'
    ? [{ category, key: 'model', label: '图像默认模型', value: 'demo', value_type: 'string' }]
    : [];
  export const GetSettingCategories = () => [{ name: 'desktop', label: '桌面与托盘' }];
  export const GetAllSettings = () => [];
  export const GetPortInfo = () => ({});
  export const GetPrivacySettings = () => ({ mode: 'disabled' });
  export const GetClaudeCodeEntryStatus = () => ({
    enabled: true, mode: 'subscription', running: true, client_route: 'dedicated',
    client_url: 'http://127.0.0.1:18088', listen_port: 18088, client_managed: true
  });
  export const GetCodexSubscriptionProxyConfig = () => ({
    initialized: true, enabled: true, revision: 1, mode: 'subscription', listen_port: 28088
  });
  export const GetCodexSubscriptionProxyStatus = () => ({
    revision: 1, state: 'running', mode: 'subscription', listen_addr: '127.0.0.1:28088'
  });
  export const CodexClientAccess = () => ({
    managed: true, linked: false, currentProvider: 'sinuoo', listener: { initialized: true, revision: 1 }
  });
  export const GetUsageStats = () => ({ total_requests: 2, failed_requests: 1, total_cost_usd: 3.2 });
  export const GetRequestTrendData = () => ({ points: [] });
  export const GetEndpointCosts = (query) => {
    window.costQuery = query;
    return [{ upstream_type: 'endpoint', name: '未知上游', cost: 1 }, { upstream_type: 'endpoint', name: 'demo', cost: 9 }];
  };
  export const GetModelUsageStats = () => { throw new Error('模型统计暂不可用'); };
  export const GetRequests = (query) => {
    window.requestQuery = query;
    const row = { timestamp: '2026-01-01T12:00:00Z', request_family: 'codex', session_id: 'sess-test' };
    return { requests: [
      { ...row, request_id: 'id-1', status: 'failed', model: 'demo-1', failure_reason: 'error' },
      { ...row, request_id: 'id-2', status: 'completed', model: 'demo-2' },
      { ...row, request_id: 'id-3', status: 'processing', model: 'demo-3' }
    ], total: 126000, page: 1, page_size: 30 };
  };
  export const GetRequestUpstreamOptions = () => [];
  export const GetRequestSessions = () => ({ rows: [{
    request_family: 'codex', session_id: 'sess-test', request_count: 1, missing_costs: 0,
    missing_cache_usage: 0, last_activity: '2026-01-01T12:00:00Z'
  }], total: 1, total_requests: 1 });
  export const GetRequestSessionTrend = () => ({
    points: [{ request_id: 'id-2', ordinal: 1, start_time: '2026-01-01T12:00:00Z', full_input: 10 }],
    selected_id: 'id-2', total: 1, page: 1, page_size: 10
  });
`;

async function exerciseWorkspace() {
  const $ = (selector) => document.querySelector(selector);
  const find = (selector, label) => [...document.querySelectorAll(selector)].find(el => el.textContent.startsWith(label));
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  const until = async (read, message) => {
    for (let attempt = 0; attempt < 120; attempt++) {
      const result = read();
      if (result) return result;
      await new Promise(resolve => setTimeout(resolve, 25));
    }
    throw new Error(message + '\n' + document.querySelector('main')?.innerText.slice(0, 480));
  };
  const click = async (selector, label = '') => {
    const target = await until(() => {
      const item = find(selector, label);
      return item && !item.disabled && item;
    }, label || selector);
    target.click();
  };
  const nav = label => click(`nav button[title^="${label}  "]`);
  const key = (key, options) => document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {
    key, bubbles: true, cancelable: true, ...options
  }));
  const palette = () => key('k', /Mac/i.test(navigator.userAgent) ? { metaKey: true } : { ctrlKey: true });
  const command = async (label) => {
    palette();
    await click('[data-command-palette] [role=option]', label);
    await until(() => !$('[data-command-palette]'), '命令面板未关闭');
  };
  const fill = (input, value) => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, value);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  };

  await until(() => $('button[title*="demo"]'), '成本排行未加载');
  const expectIcon = async (theme, count) => {
    const href = theme === 'light' ? '/favicon-light.png' : '/favicon.ico';
    await until(() => $('link[rel="icon"]')?.getAttribute('href') === href &&
      window.iconChanges.at(-1)?.theme === theme, '图标没有跟随应用主题 ' + theme);
    check(document.documentElement.classList.contains('dark') === (theme === 'dark'), '页面与图标主题不一致');
    check(window.iconChanges.length === count, '相同明暗模式重复下发图标');
  };
  await expectIcon('light', 1); // 系统深色，应用恢复上次选定的浅色
  await click('button[aria-label^="主题："]');
  const selectMode = label => click('[aria-label="明暗模式"] [role=radio]', label);
  await selectMode('深色');
  await expectIcon('dark', 2);
  window.changeSystemDark(false);
  await new Promise(resolve => setTimeout(resolve, 0));
  await expectIcon('dark', 2);
  await selectMode('跟随系统');
  await expectIcon('light', 3);
  window.changeSystemDark(true);
  await expectIcon('dark', 4);
  await selectMode('浅色');
  await expectIcon('light', 5);
  // 同一轮交互内连续改动，只要求最终状态准确，允许跳过尚未发送的中间态。
  const modes = '[aria-label="明暗模式"] [role=radio]';
  for (const label of ['深色', '浅色', '深色']) find(modes, label).click();
  await until(() => window.iconChanges.at(-1)?.theme === 'dark' &&
    $('link[rel="icon"]')?.getAttribute('href') === '/favicon.ico', '连续切换后没有采用最终主题');
  const count = window.iconChanges.length;
  await selectMode('跟随系统');
  await until(() => $('[role=dialog][aria-label="外观"]')?.textContent.includes('当前深色'), '没有切回跟随系统');
  await expectIcon('dark', count);
  check(window.iconChanges.every(({ revision }, i, all) => revision > (all[i - 1]?.revision ?? 0)), '图标事件顺序无效');
  await click('button[aria-label="关闭外观设置"]');
  await until(() => !$('[role=dialog][aria-label="外观"]'), '外观菜单未关闭');
  check(!$('button[title*="未知上游"]'), '合成上游不能下钻到整类请求');
  await click('button[title*="demo"]');
  const query = await until(() => window.requestQuery, '模型统计失败不应阻断上游下钻');
  check(query.source_view === 'endpoint' && query.upstream_name === 'demo'
    && query.start_date === window.costQuery.start_date && query.end_date === window.costQuery.end_date, '上游筛选或快照时间不一致');

  for (const [index, status, include] of [[0, '', false], [1, '', undefined], [4, 'failed', false]]) {
    await nav('概览');
    window.requestQuery = null;
    const kpi = await until(() => document.querySelectorAll('section[aria-label="今日核心指标"] article')[index], '今日指标未加载');
    kpi.click();
    const filters = await until(() => window.requestQuery, '今日指标未跳转');
    check(filters.status === status && filters.include_compaction === include, '今日指标统计口径不一致 ' + index);
  }

  const more = 'button[title="更多列表操作"]';
  await until(() => $(more)?.offsetWidth > 0, '窄窗口未显示更多操作');
  await click(more);
  await click('[role=menuitem]', '显示列');
  await until(() => $('[role=menu]')?.innerText.includes('恢复默认列'), '列菜单未打开');
  key('Escape');
  const maximize = async () => {
    await click('.requests-table tbody tr');
    await click('button[title="最大化详情面板"]');
    await until(() => $('button[title="还原详情面板高度"]'), '详情未最大化');
  };
  const splitter = () => $('[aria-label="调整详情面板高度"]');
  await maximize();
  await click(more);
  await click('[role=menuitemradio]', '时间：7天');
  await until(splitter, '切换时间后详情无法还原');
  await maximize();
  const search = () => $('[aria-label="搜索当前页请求"]');
  fill(search(), 'nomatch');
  await until(splitter, '搜索过滤掉选中请求后仍在显示最大化的旧详情');
  fill(search(), '');
  await maximize();
  await click('[role=radio]', '按会话');
  await until(splitter, '会话详情继承请求最大化');
  await click('[role=radio]', '按请求');
  await until(search, '未切回请求视图');
  await click('button[title="只看当前正在进行的请求"]');
  fill(search(), 'nomatch');
  await until(() => $('.requests-table tbody')?.innerText.includes('没有符合筛选条件'), '当前页过滤未生效');
  await click('[role=radio]', '按会话');
  await until(() => $('[aria-label="会话排行表"]'), '未切换到会话视图');
  await click('button', '只看此会话');
  await until(() => search()?.value === '' && $('.requests-table tbody')?.innerText.includes('demo-1'), '会话下钻残留当前页过滤');

  await nav('Claude');
  const drawer = await until(() => $('aside[aria-label="端点详情"][data-inspector-drawer]'), '未进入抽屉布局');
  const list = drawer.parentElement.firstElementChild;
  const width = list.clientWidth;
  const dockedPreference = localStorage.getItem('shell.inspectorOpen');
  await click('button[title^="显示右侧详情面板"]');
  await until(() => !drawer.hidden, '抽屉未展开');
  check(getComputedStyle(drawer).position === 'absolute' && width > 0 && width === list.clientWidth, '抽屉挤压列表');
  await command('Claude · 模型目录');
  await until(() => $('#claude-panel-models:not([hidden]) [aria-label="Claude 模型列表"]'), 'Claude 模型目录首次跳转空白');
  await click('button[title="添加模型"]');
  await until(() => $('#claude-panel-models aside:not([hidden]) form'), '新建模型时未自动展开抽屉');
  const draft = () => $('#claude-panel-models aside form input');
  fill(draft(), 'model-draft');
  await click('button[aria-label="关闭模型详情"]');
  await new Promise(resolve => setTimeout(resolve, 100));
  check($('#claude-panel-models aside').hidden, '新建模型时抽屉无法关闭');
  await click('button[title^="显示右侧详情面板"]');
  await until(() => !$('#claude-panel-models aside').hidden && draft().value === 'model-draft', '重新打开抽屉后草稿丢失');
  await click('#claude-panel-models aside button', '取消');
  await until(() => !draft(), '新建未取消');
  check(localStorage.getItem('shell.inspectorOpen') === dockedPreference, '抽屉修改了宽屏侧栏偏好');
  await nav('Codex');
  await until(() => $('#codex-tab-models'), 'Codex 未挂载');
  await command('Codex · 模型目录');
  await until(() => $('#codex-panel-models:not([hidden]) [aria-label="Codex 模型列表"]'), 'Codex 模型目录首次跳转空白');
  await command('Codex · 图像生成');
  await until(() => $('#codex-panel-images')?.innerText.includes('图像默认模型'), '图像生成首次跳转空白');
  await command('Claude · 客户端接入');
  await until(() => find('#claude-panel-client-access span', 'Sinuo 专用入口'), 'Claude 接入状态未加载');
  check(!$('#claude-panel-client-access').innerText.includes('隐私脱敏生效中'), '脱敏关闭时误报');
  await command('Codex · 客户端接入');
  await until(() => find('#codex-panel-client-access *', 'Sinuo 主端口'), 'Codex 接入与主端口不一致');
  check($('#codex-panel-client-access').innerText.includes('启停联动已关闭'), '未联动时误报');

  await nav('设置');
  const settings = await until(() => $('input[placeholder="搜索设置项"]'), '设置未加载');
  fill(settings, '托盘');
  await until(() => !$('#settings-appearance'), '搜索未过滤外观');
  await command('设置 · 外观与主题');
  await until(() => settings.value === '' && $('#settings-appearance'), '设置直达未清除搜索');
  palette();
  const field = await until(() => $('[aria-label="搜索命令"]'), '命令搜索未打开');
  field.focus();
  fill(field, '基础定价');
  await until(() => find('[data-command-palette] [role=option]', '基础定价'), '搜索结果未显示');
  key('Enter', { isComposing: true, keyCode: 229 });
  key('Escape', { isComposing: true, keyCode: 229 });
  await new Promise(resolve => setTimeout(resolve, 100));
  check(field.isConnected, '输入法选词时误执行命令或关闭面板');
  key('Escape');
  await until(() => !field.isConnected, '退出输入法后 Esc 未关闭面板');
  palette();
  await until(() => $('[aria-label="搜索命令"]')?.value === '', '重新打开时残留上次命令');
  const skinCount = document.querySelectorAll('#settings-appearance [data-preview]').length;
  check(find('[role=option]', '设置 · 外观与主题')?.textContent.includes(skinCount + ' 套皮肤'), '皮肤数量与设置面板不一致');
}

test('最小窗口下的工作区跳转、筛选、接入和面板交互', { skip: !chrome && '需要 Chrome 或 Chromium' }, async (t) => {
  const { output } = await build({
    root: fileURLToPath(new URL('../', import.meta.url)),
    logLevel: 'error',
    build: { write: false, minify: false },
    plugins: [{
      name: 'test-desktop-bindings',
      enforce: 'pre',
      resolveId(id) {
        if (id.endsWith('/bindings/sinuo/app.js')) return '\0test-app';
        if (id === '@wailsio/runtime') return '\0test-runtime';
      },
      load(id) {
        if (id === '\0test-app') return bindings;
        if (id === '\0test-runtime') return `
          export const Events = {
            On: () => () => {},
            Emit: async (name, data) => {
              if (name === 'desktop:theme-changed') window.iconChanges.push(data);
            }
          };`;
      }
    }]
  });
  const files = new Map(output.map(file => ['/' + file.fileName, file.source ?? file.code]));
  const probe = `<script>
    window._wails = { environment: { OS: 'darwin' } };
    window.iconChanges = [];
    const media = Object.assign(new EventTarget(), { matches: true });
    const matchMedia = window.matchMedia.bind(window);
    window.matchMedia = query => query === '(prefers-color-scheme: dark)' ? media : matchMedia(query);
    window.changeSystemDark = dark => {
      media.matches = dark;
      media.dispatchEvent(new Event('change'));
    };
    localStorage.setItem('sinuo-theme', 'light');
    localStorage.setItem('shell.inspectorOpen', 'false');
    const report = message => { document.getElementById('result').textContent ||= message; };
    addEventListener('error', event => report(event.message));
    addEventListener('unhandledrejection', event => report(String(event.reason)));
    addEventListener('load', () => (${exerciseWorkspace.toString()})().then(() => report('passed'), error => report(error.stack)));
  </script>`;
  files.set('/', files.get('/index.html').replace('<body>', () => '<body><pre id="result" hidden></pre>' + probe));
  const server = createServer((req, res) => {
    const path = req.url.split('?')[0];
    if (!files.has(path)) return res.writeHead(404).end();
    const type = path === '/' ? 'text/html' : path.endsWith('.css') ? 'text/css' : 'text/javascript';
    res.setHeader('Content-Type', type + '; charset=utf-8');
    res.end(files.get(path));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.close(); server.closeAllConnections(); });
  const { stdout } = await promisify(execFile)(chrome, [
    '--headless', '--disable-background-networking', '--disable-extensions', '--no-first-run', '--disable-gpu',
    '--use-mock-keychain', '--password-store=basic', '--window-size=1024,840', '--virtual-time-budget=20000',
    '--dump-dom', 'http://127.0.0.1:' + server.address().port + '/'
  ], { timeout: 30000, maxBuffer: 8 * 1024 * 1024 });
  assert.equal(stdout.match(/<pre id="result"[^>]*>(.*?)<\/pre>/s)?.[1], 'passed');
});
