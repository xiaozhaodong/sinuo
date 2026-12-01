import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';
import { build } from 'esbuild';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const srcRoot = path.resolve(__dirname, '../..');

const renderCardWithHookState = async (hookState) => {
  const compiled = await build({
    entryPoints: [path.resolve(__dirname, './ClaudeCodeEntryCard.jsx')],
    bundle: true,
    write: false,
    platform: 'node',
    format: 'cjs',
    jsx: 'automatic',
    external: ['react', 'react/jsx-runtime', 'react-dom', 'lucide-react'],
    plugins: [{
      name: 'claude-entry-card-mocks',
      setup(builder) {
        const mocks = {
          './useClaudeCodeEntry.js': `export default () => (${JSON.stringify(hookState)});`,
          '@components/ui': `
            import { createElement } from 'react';
            export const Button = ({ children, loading: _l, icon: _i, variant: _v, size: _s, ...props }) => createElement('button', { type: 'button', ...props }, children);
            export const LoadingSpinner = ({ text }) => createElement('div', { 'data-spinner': '1' }, text);
          `,
          '@components/desktop/FormSection.jsx': `
            import { createElement } from 'react';
            export const FormSection = ({ title, description, actions, children }) =>
              createElement('section', { 'data-section': title }, createElement('h2', null, title), description, actions, children);
            export const FormRow = ({ label, description, children }) =>
              createElement('div', { 'data-row': label }, createElement('span', null, label), description, children);
          `,
          '@components/desktop/SegmentedControl.jsx': `
            import { createElement } from 'react';
            export default ({ value, disabled }) => createElement('div', { 'data-segmented': value, 'data-disabled': String(Boolean(disabled)) });
          `,
          '@components/desktop/Switch.jsx': `
            import { createElement } from 'react';
            export default ({ checked, disabled, label }) => createElement('input', { type: 'checkbox', readOnly: true, checked: Boolean(checked), disabled: Boolean(disabled), 'aria-label': label });
          `,
          '@components/desktop/Sheet.jsx': `
            import { createElement } from 'react';
            export default ({ open, title, headerActions, footerStart, footer, children }) =>
              open ? createElement('div', { role: 'dialog', 'aria-label': title }, headerActions, children, footerStart, footer) : null;
          `,
          '@components/layout/ToolbarButton.jsx': `
            import { createElement } from 'react';
            export const ToolbarButton = ({ title }) => createElement('button', { type: 'button', title });
          `,
          '@pages/requests/components/clipboard.js': 'export const copyTextToClipboard = async () => true;'
        };
        builder.onResolve({ filter: /.*/ }, ({ path: req }) => (req in mocks ? { path: req, namespace: 'claude-mock' } : undefined));
        builder.onLoad({ filter: /.*/, namespace: 'claude-mock' }, ({ path: req }) => ({ contents: mocks[req], loader: 'jsx' }));
      }
    }]
  });
  const mod = { exports: {} };
  Function('require', 'module', 'exports', compiled.outputFiles[0].text)(createRequire(import.meta.url), mod, mod.exports);
  return renderToStaticMarkup(createElement(mod.exports.default, {}));
};

const renderSheet = async (props) => {
  const compiled = await build({
    entryPoints: [path.resolve(__dirname, './ClaudeCodeAccessSheet.jsx')],
    bundle: true,
    write: false,
    platform: 'node',
    format: 'cjs',
    jsx: 'automatic',
    external: ['react', 'react/jsx-runtime', 'react-dom', 'lucide-react'],
    plugins: [{
      name: 'claude-sheet-mocks',
      setup(builder) {
        const mocks = {
          '@components/ui': `
            import { createElement } from 'react';
            export const Button = ({ children, loading: _l, icon: _i, variant: _v, size: _s, ...props }) => createElement('button', { type: 'button', ...props }, children);
            export const LoadingSpinner = ({ text }) => createElement('div', { 'data-spinner': '1' }, text);
          `,
          '@components/desktop/Sheet.jsx': `
            import { createElement } from 'react';
            export default ({ open, title, headerActions, footerStart, footer, children }) =>
              open ? createElement('div', { role: 'dialog', 'aria-label': title }, headerActions, children, footerStart, footer) : null;
          `
        };
        builder.onResolve({ filter: /.*/ }, ({ path: req }) => (req in mocks ? { path: req, namespace: 'claude-sheet-mock' } : undefined));
        builder.onLoad({ filter: /.*/, namespace: 'claude-sheet-mock' }, ({ path: req }) => ({ contents: mocks[req], loader: 'jsx' }));
      }
    }]
  });
  const mod = { exports: {} };
  Function('require', 'module', 'exports', compiled.outputFiles[0].text)(createRequire(import.meta.url), mod, mod.exports);
  return renderToStaticMarkup(createElement(mod.exports.default, props));
};

test('未接入默认态提供「启用并接入…」主操作与折叠手动配置，不再出现空白行', async () => {
  const html = await renderCardWithHookState({
    available: true,
    loading: false,
    busy: false,
    error: '',
    info: {
      enabled: false,
      listenPort: 18088,
      mode: 'subscription',
      baseUrl: 'http://127.0.0.1:18088',
      running: false,
      error: '',
      clientPath: '/Users/alice/.claude/settings.json',
      clientUrl: '未设置',
      clientManaged: false,
      clientChanged: false,
      clientNeedsSync: false,
      clientPending: false,
      clientError: '',
      clientRestart: false
    }
  });
  assert.match(html, /尚未接入本机 Claude Code/);
  assert.match(html, /启用并接入…/);
  assert.match(html, /~\/\.claude\/settings\.json/);
  assert.match(html, /手动配置（不修改本机文件）/);
  assert.doesNotMatch(html, /<details/);
});

test('待完成态置顶警告条并锁定下方控件，双错误并存时互不遮蔽', async () => {
  const html = await renderCardWithHookState({
    available: true,
    loading: false,
    busy: false,
    error: '',
    info: {
      enabled: true,
      listenPort: 18088,
      mode: 'subscription',
      baseUrl: 'http://127.0.0.1:18088',
      running: false,
      error: '端口 18088 被占用',
      clientPath: '/Users/alice/.claude/settings.json',
      clientUrl: '',
      clientManaged: true,
      clientChanged: false,
      clientNeedsSync: false,
      clientPending: true,
      clientError: 'settings.json 格式无效',
      clientRestart: false
    }
  });
  assert.match(html, /有待完成的 Claude Code 接入操作/);
  assert.match(html, /继续完成…/);
  assert.match(html, /撤回改动…/);
  assert.match(html, /端口 18088 被占用/);
  assert.match(html, /settings\.json 格式无效/);
  assert.match(html, /data-disabled="true"/);
});

test('已接入停用后切回主端口时明确展示主端口转发状态', async () => {
  const html = await renderCardWithHookState({
    available: true,
    loading: false,
    busy: false,
    error: '',
    info: {
      enabled: false,
      listenPort: 18088,
      mode: 'subscription',
      baseUrl: 'http://127.0.0.1:18088',
      running: false,
      error: '',
      clientPath: '/Users/alice/.claude/settings.json',
      clientUrl: 'http://127.0.0.1:8087',
      clientRoute: 'main',
      clientManaged: true,
      clientChanged: false,
      clientNeedsSync: false,
      clientPending: false,
      clientError: '',
      clientRestart: false
    }
  });
  assert.match(html, /已接入 · Sinuo 主端口（端点）/);
  assert.match(html, /已接入主端口/);
  assert.match(html, /解除接入…/);
});

test('手动配置本次实际主端口时显示已接入，并只提供切换专用入口', async () => {
  const html = await renderCardWithHookState({
    available: true,
    info: {
      enabled: false,
      listenPort: 18088,
      mode: 'subscription',
      baseUrl: 'http://127.0.0.1:18088',
      running: false,
      clientPath: '/Users/alice/.claude/settings.json',
      clientUrl: 'http://127.0.0.1:8088',
      clientRoute: 'main',
      clientManaged: false
    }
  });
  assert.match(html, /已接入主端口/);
  assert.match(html, /主端口 127\.0\.0\.1:8088/);
  assert.match(html, /地址由你自行配置/);
  assert.match(html, /切换到专用入口…/);
  assert.doesNotMatch(html, /尚未接入本机 Claude Code|解除接入…|保留接入前的原值|启用并接入…/);
});

test('预览 Sheet 展示结构化差异、阻断提示与改用端点模式快捷操作', async () => {
  const diffHtml = await renderSheet({
    open: true,
    title: '启用并接入 Claude Code',
    confirmText: '确认启用并接入',
    plan: {
      token: 'tok-1',
      path: '/Users/alice/.claude/settings.json',
      before: 'http://127.0.0.1:8087',
      after: 'http://127.0.0.1:18088',
      message: '让 Claude Code 使用 Sinuo 专用入口。',
      blocker: '',
      changes: true
    }
  });
  assert.match(diffHtml, /将修改用户设置/);
  assert.match(diffHtml, /~\/\.claude\/settings\.json/);
  assert.match(diffHtml, /env\.ANTHROPIC_BASE_URL/);
  assert.match(diffHtml, /-   &quot;ANTHROPIC_BASE_URL&quot;: &quot;http:\/\/127\.0\.0\.1:8087&quot;/);
  assert.match(diffHtml, /\+   &quot;ANTHROPIC_BASE_URL&quot;: &quot;http:\/\/127\.0\.0\.1:18088&quot;/);
  assert.match(diffHtml, /请重启正在运行的 Claude Code/);

  const blockerHtml = await renderSheet({
    open: true,
    title: '启用并接入 Claude Code',
    confirmText: '确认启用并接入',
    onRecheck: () => {},
    onSwitchToEndpoint: () => {},
    plan: {
      token: 'tok-2',
      path: '/Users/alice/.claude/settings.json',
      before: '未设置',
      after: 'http://127.0.0.1:18088',
      message: '让 Claude Code 使用 Sinuo 专用入口。',
      blocker: 'ANTHROPIC_API_KEY 已配置，可能覆盖 claude.ai 订阅登录。请先自行处理这些配置，或选择端点模式',
      changes: true
    }
  });
  assert.match(blockerHtml, /需先处理/);
  assert.match(blockerHtml, /改用端点模式并重试/);
  assert.match(blockerHtml, /重新检查/);
  assert.doesNotMatch(blockerHtml, /确认启用并接入/);
});

test('侧边栏与请求页切换器感知 Claude 待办并提供客户端接入直达入口', async () => {
  const [sidebar, switcher, app] = await Promise.all([
    readFile(path.resolve(srcRoot, 'components/layout/Sidebar.jsx'), 'utf8'),
    readFile(path.resolve(srcRoot, 'pages/requests/components/ClaudeAccessSwitcher.jsx'), 'utf8'),
    readFile(path.resolve(srcRoot, 'App.jsx'), 'utf8')
  ]);
  assert.match(sidebar, /hasClaudePending = Boolean\(claudeCodeEntry\?\.clientPending\)/);
  assert.match(sidebar, /item\.name === 'endpoints' && hasClaudePending/);
  assert.match(switcher, /clientPending = Boolean\(info\?\.clientPending\)/);
  assert.match(switcher, /disabled=\{busy \|\| clientPending\}/);
  assert.match(switcher, /客户端接入设置…/);
  assert.match(app, /<RequestsPage[\s\S]*onNavigateToClaudeAccess=\{navigateToClaudeAccess\}/);
});
