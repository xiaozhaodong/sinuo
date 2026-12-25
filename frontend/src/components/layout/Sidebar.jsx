// ============================================
// 布局组件 - 侧边栏导航
// 2026-10-07：替代顶部胶囊页签，分「监控 / 路由 / 策略」三组，设置与代理状态固定在底部
// 2026-11：支持折叠收起（⌥⌘S）、导航轻悬停态、底部状态直达与快捷键速查入口
// ============================================
// 顶部 52px 与工具栏同高：macOS 下留给系统红绿灯（统一工具栏，实测横跨 x≈19–79pt），
// 其他平台没有红绿灯，放品牌标识。

import {
  Activity,
  Boxes,
  Keyboard,
  LayoutDashboard,
  PanelLeftClose,
  ScrollText,
  Server,
  Settings,
  ShieldCheck,
  Tag
} from 'lucide-react';
import { formatAltShortcut, formatShortcut, isMacPlatform } from '@utils/platform.js';
import useClaudeCodeEntry from '@components/claude-code-entry/useClaudeCodeEntry.js';
import useCodexSubscriptionProxy from '@components/codex-access/useCodexSubscriptionProxy.js';
import { useCodexClientAccess } from '@components/codex-access/CodexClientAccess.jsx';
import BrandMark from './BrandMark.jsx';
import ThemeMenu from './ThemeMenu.jsx';
import { NAV_SECTIONS, SETTINGS_NAV_ITEM } from './navigation.js';
import { resolveClaudeCodeEntryStatus, resolveCodexEntryStatus, resolveMainPortStatus } from './sidebarStatus.js';
import AppUpdateTrigger from '@components/app-update/AppUpdateTrigger.jsx';

const NAV_ICONS = {
  overview: LayoutDashboard,
  requests: Activity,
  logs: ScrollText,
  endpoints: Server,
  'account-pool': Boxes,
  'privacy-protection': ShieldCheck,
  pricing: Tag,
  settings: Settings
};

const NavItem = ({ item, active, onSelect, badge = null, className = '' }) => {
  const Icon = NAV_ICONS[item.name];
  return (
    <button
      type="button"
      onClick={() => onSelect(item.name)}
      aria-current={active ? 'page' : undefined}
      title={`${item.label}  ${formatShortcut(item.shortcut)}`}
      className={`flex h-7 w-full min-w-0 items-center gap-2 rounded-md px-2 text-left text-[13px] transition-colors ${
        active
          ? 'bg-sidebar-sel font-medium text-fg'
          : 'text-fg-body hover:bg-sidebar-sel/55 hover:text-fg'
      } ${className}`}
    >
      <Icon size={16} strokeWidth={1.75} className="sidebar-icon shrink-0" />
      <span className="truncate">{item.label}</span>
      {badge}
    </button>
  );
};

const StatusRow = ({ row, onClick }) => (
  <button
    type="button"
    onClick={onClick}
    title={onClick ? `${row.title}（点击前往配置）` : row.title}
    className={`flex w-full items-center gap-2 rounded-md px-1.5 py-0.5 text-left text-xs transition-colors ${
      row.alert
        ? 'bg-danger-soft/70 text-danger hover:bg-danger-soft'
        : 'text-fg-body hover:bg-sidebar-sel/60 hover:text-fg'
    }`}
  >
    <span className={`h-[7px] w-[7px] shrink-0 rounded-full ${row.dot}`} />
    <span className="truncate">
      {row.name}
      {row.detail && <span className={row.alert ? 'font-medium text-danger' : 'text-fg-muted'}> · {row.detail}</span>}
    </span>
    {row.port > 0 && <span className="ml-auto shrink-0 font-mono text-[11.5px] text-fg-muted">:{row.port}</span>}
  </button>
);

// 主端口固定显示；两个独立入口运行中才各占一行，点击直达对应配置页
const ProxyStatusList = ({ connectionStatus, proxyStatus, claudeCodeEntry, onOpenServerSettings, onOpenClaudeAccess, onOpenCodexAccess }) => {
  const codexEntry = useCodexSubscriptionProxy();
  const rows = [
    resolveMainPortStatus(connectionStatus, proxyStatus),
    resolveClaudeCodeEntryStatus(claudeCodeEntry),
    resolveCodexEntryStatus(codexEntry)
  ].filter(Boolean);

  const handlerFor = (key) => {
    if (key === 'main') return onOpenServerSettings;
    if (key === 'claude-code') return onOpenClaudeAccess;
    if (key === 'codex') return onOpenCodexAccess;
    return undefined;
  };

  return (
    <div className="flex flex-col gap-0.5 px-0.5 pb-1.5 pt-1">
      {rows.map((row) => <StatusRow key={row.key} row={row} onClick={handlerFor(row.key)} />)}
    </div>
  );
};

const Sidebar = ({
  activeTab,
  onTabChange,
  connectionStatus = 'connected',
  proxyStatus = {},
  appUpdate,
  onOpenUpdateSettings,
  onOpenServerSettings,
  onOpenClaudeAccess,
  onOpenCodexAccess,
  collapsed = false,
  onToggleCollapse,
  onOpenShortcuts
}) => {
  const mac = isMacPlatform();
  const clientAccess = useCodexClientAccess();
  const { info: claudeCodeEntry } = useClaudeCodeEntry();
  const hasCodexPending = Boolean(clientAccess?.status?.pending);
  const hasClaudePending = Boolean(claudeCodeEntry?.clientPending);

  if (collapsed) return null;

  return (
    <nav aria-label="主导航" className="flex w-[220px] shrink-0 flex-col border-r border-line bg-sidebar">
      <div className="app-drag flex h-[52px] shrink-0 items-center px-3">
        {!mac && (
          <div className="flex items-center gap-2 pl-1 text-xs font-medium text-fg-body">
            <BrandMark className="h-3.5 w-3.5" />
            Sinuo
          </div>
        )}
        <div className="ml-auto flex items-center gap-0.5">
          {onOpenShortcuts && (
            <button
              type="button"
              onClick={onOpenShortcuts}
              aria-label="快捷键速查"
              title={`快捷键速查  ${formatShortcut('/')}`}
              className="grid h-7 w-7 shrink-0 place-items-center rounded-md text-fg-muted transition-colors hover:bg-sidebar-sel hover:text-fg"
            >
              <Keyboard size={15} strokeWidth={1.75} />
            </button>
          )}
          {onToggleCollapse && (
            <button
              type="button"
              onClick={onToggleCollapse}
              aria-label="隐藏侧边栏"
              title={`隐藏侧边栏  ${formatAltShortcut('S')}`}
              className="grid h-7 w-7 shrink-0 place-items-center rounded-md text-fg-muted transition-colors hover:bg-sidebar-sel hover:text-fg"
            >
              <PanelLeftClose size={15} strokeWidth={1.75} />
            </button>
          )}
        </div>
      </div>

      <div className="flex-1 overflow-y-auto px-2.5 pb-2.5">
        {NAV_SECTIONS.map((section) => (
          <div key={section.label}>
            <div className="px-2 pb-1 pt-3 text-[11px] font-semibold text-fg-subtle">{section.label}</div>
            {section.items.map((item) => (
              <NavItem
                key={item.name}
                item={item}
                active={activeTab === item.name}
                onSelect={onTabChange}
                badge={item.name === 'account-pool' && hasCodexPending ? (
                  <span
                    title="有待完成的 Codex 客户端切换"
                    className="tone-amber ml-auto inline-flex h-4 shrink-0 items-center rounded border px-1 text-[10.5px] font-medium leading-none"
                  >
                    待办
                  </span>
                ) : item.name === 'endpoints' && hasClaudePending ? (
                  <span
                    title="有待完成的 Claude Code 客户端接入操作"
                    className="tone-amber ml-auto inline-flex h-4 shrink-0 items-center rounded border px-1 text-[10.5px] font-medium leading-none"
                  >
                    待办
                  </span>
                ) : null}
              />
            ))}
          </div>
        ))}
      </div>

      <div className="border-t border-line px-2.5 pb-2.5 pt-2">
        <ProxyStatusList
          connectionStatus={connectionStatus}
          proxyStatus={proxyStatus}
          claudeCodeEntry={claudeCodeEntry}
          onOpenServerSettings={onOpenServerSettings}
          onOpenClaudeAccess={onOpenClaudeAccess}
          onOpenCodexAccess={onOpenCodexAccess}
        />
        <div className="flex items-center gap-1">
          <NavItem item={SETTINGS_NAV_ITEM} active={activeTab === SETTINGS_NAV_ITEM.name} onSelect={onTabChange} className="flex-1" />
          <AppUpdateTrigger update={appUpdate} onOpenSettings={onOpenUpdateSettings} />
          <ThemeMenu placement="top" />
        </div>
      </div>
    </nav>
  );
};

export default Sidebar;
