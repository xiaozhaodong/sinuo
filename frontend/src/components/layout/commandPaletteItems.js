// ============================================
// 全局命令面板条目构建与模糊匹配（纯逻辑，便于单测）
// ============================================

import { SKINS } from '../../theme/appearance.js';
import { formatAltShortcut, formatShortcut } from '../../utils/platform.js';

export const buildCommandPaletteItems = ({
  onNavigate,
  onOpenFailedRequests,
  onToggleThemeMode,
  onSelectSkin,
  onToggleSidebar,
  onToggleInspector,
  canToggleInspector,
  onOpenShortcuts,
  resolvedTheme,
  currentSkin
}) => {
  const nav = (route) => () => onNavigate?.(route);

  const pages = [
    { id: 'nav-overview', group: '页面与工作区', label: '概览', subtitle: '今日 KPI、用量热力图与时段统计', keywords: 'overview dashboard 概览 统计 费用', shortcut: formatShortcut('1'), run: nav({ tab: 'overview' }) },
    { id: 'nav-requests', group: '页面与工作区', label: '请求追踪', subtitle: '实时请求列表、生命周期与成本明细', keywords: 'requests trace 请求 追踪 耗时', shortcut: formatShortcut('2'), run: nav({ tab: 'requests' }) },
    { id: 'nav-logs', group: '页面与工作区', label: '系统日志', subtitle: '实时日志流与级别过滤', keywords: 'logs 日志 错误 警告', shortcut: formatShortcut('3'), run: nav({ tab: 'logs' }) },
    { id: 'nav-claude-endpoints', group: '页面与工作区', label: 'Claude · 端点', subtitle: '管理 Claude 第三方端点与健康检测', keywords: 'claude endpoints 端点 渠道', shortcut: formatShortcut('4'), run: nav({ tab: 'endpoints', claudeTab: 'endpoints' }) },
    { id: 'nav-claude-access', group: '页面与工作区', label: 'Claude · 客户端接入', subtitle: 'Claude Code 专用入口与流量拓扑', keywords: 'claude code access 订阅 直通 客户端 接入', run: nav({ tab: 'endpoints', claudeTab: 'client-access' }) },
    { id: 'nav-claude-routing', group: '页面与工作区', label: 'Claude · 模型路由', subtitle: '按模型绑定端点与路由试算', keywords: 'claude model routing 模型 路由 映射', run: nav({ tab: 'endpoints', claudeTab: 'routing' }) },
    { id: 'nav-claude-models', group: '页面与工作区', label: 'Claude · 模型目录', subtitle: '维护 /v1/models 展示目录', keywords: 'claude models catalog 模型 目录', run: nav({ tab: 'endpoints', claudeTab: 'models' }) },
    { id: 'nav-claude-schedule', group: '页面与工作区', label: 'Claude · 调度快照', subtitle: '查看最近一次端点调度决策', keywords: 'claude schedule snapshot 调度 快照', run: nav({ tab: 'endpoints', claudeTab: 'schedule' }) },
    { id: 'nav-codex-accounts', group: '页面与工作区', label: 'Codex · 账号池', subtitle: 'OAuth / API Key 账号资产与额度监控', keywords: 'codex account pool 账号池 额度', shortcut: formatShortcut('5'), run: nav({ tab: 'account-pool', codexTab: 'accounts' }) },
    { id: 'nav-codex-access', group: '页面与工作区', label: 'Codex · 客户端接入', subtitle: '独立订阅代理、会话同步与快照', keywords: 'codex access subscription 会话 同步 接入', run: nav({ tab: 'account-pool', codexTab: 'client-access' }) },
    { id: 'nav-codex-routing', group: '页面与工作区', label: 'Codex · 模型路由', subtitle: '按模型编排账号与联网搜索映射', keywords: 'codex model routing 模型 路由', run: nav({ tab: 'account-pool', codexTab: 'routing' }) },
    { id: 'nav-codex-models', group: '页面与工作区', label: 'Codex · 模型目录', subtitle: '维护 Codex 客户端可见模型目录', keywords: 'codex models catalog 模型 目录', run: nav({ tab: 'account-pool', codexTab: 'models' }) },
    { id: 'nav-codex-schedule', group: '页面与工作区', label: 'Codex · 调度编排', subtitle: '主/备/冷分组编排与最近调度快照', keywords: 'codex schedule 编排 主组 备组 冷备', run: nav({ tab: 'account-pool', codexTab: 'schedule' }) },
    { id: 'nav-codex-images', group: '页面与工作区', label: 'Codex · 图像生成', subtitle: '图像接口转发与默认模型配置', keywords: 'codex images 图像 图片', run: nav({ tab: 'account-pool', codexTab: 'images' }) },
    { id: 'nav-privacy-exact', group: '页面与工作区', label: '隐私保护 · 本地敏感值', subtitle: '精确敏感词脱敏与扫描参数', keywords: 'privacy secret 隐私 脱敏 敏感值', shortcut: formatShortcut('6'), run: nav({ tab: 'privacy-protection', privacyTab: 'exact' }) },
    { id: 'nav-privacy-sources', group: '页面与工作区', label: '隐私保护 · 配置来源', subtitle: '从本机配置文件导入候选敏感值', keywords: 'privacy sources 配置 来源', run: nav({ tab: 'privacy-protection', privacyTab: 'sources' }) },
    { id: 'nav-privacy-restore', group: '页面与工作区', label: '隐私保护 · 内存回填字典', subtitle: '查看响应回填映射字典', keywords: 'privacy restore 回填 字典', run: nav({ tab: 'privacy-protection', privacyTab: 'restore' }) },
    { id: 'nav-pricing', group: '页面与工作区', label: '基础定价', subtitle: '维护模型 USD / 1M tokens 单价', keywords: 'pricing cost 定价 费率 计费', shortcut: formatShortcut('7'), run: nav({ tab: 'pricing' }) },
    { id: 'nav-settings-appearance', group: '设置直达', label: '设置 · 外观与主题', subtitle: `${SKINS.length} 套皮肤、明暗模式与模型标签样式`, keywords: 'settings theme appearance skin 外观 主题 皮肤 颜色', run: nav({ tab: 'settings', settingsSection: 'appearance' }) },
    { id: 'nav-settings-server', group: '设置直达', label: '设置 · 服务与端口', subtitle: '主监听端口与代理网关参数', keywords: 'settings server port 服务 端口 监听', shortcut: formatShortcut(','), run: nav({ tab: 'settings', settingsSection: 'server' }) },
    { id: 'nav-settings-desktop', group: '设置直达', label: '设置 · 桌面与托盘', subtitle: '菜单栏显示内容与托盘行为', keywords: 'settings desktop tray 托盘 菜单栏', run: nav({ tab: 'settings', settingsSection: 'desktop' }) },
    { id: 'nav-settings-update', group: '设置直达', label: '设置 · 应用更新', subtitle: '检查新版本与更新频道', keywords: 'settings update version 更新 版本', run: nav({ tab: 'settings', settingsSection: 'app_update' }) }
  ];

  const actions = [
    {
      id: 'act-failed-requests',
      group: '快捷操作',
      label: '查看今日失败请求',
      subtitle: '跳转到请求追踪并自动筛选已失败记录',
      keywords: 'failed error requests 失败 报错 排查',
      run: () => onOpenFailedRequests?.()
    },
    {
      id: 'act-toggle-theme',
      group: '快捷操作',
      label: resolvedTheme === 'dark' ? '切换到浅色模式' : '切换到深色模式',
      subtitle: '保留当前皮肤并切换明暗外观',
      keywords: 'theme dark light 深色 浅色 暗黑 明亮',
      run: () => onToggleThemeMode?.()
    },
    {
      id: 'act-toggle-sidebar',
      group: '快捷操作',
      label: '显示 / 隐藏左侧边栏',
      subtitle: '扩大主内容区视野',
      keywords: 'sidebar collapse 侧边栏 折叠',
      shortcut: formatAltShortcut('S'),
      run: () => onToggleSidebar?.()
    },
    ...(canToggleInspector ? [{
      id: 'act-toggle-inspector',
      group: '快捷操作',
      label: '显示 / 隐藏详情面板',
      subtitle: '切换右侧检查器或底部请求详情',
      keywords: 'inspector detail 详情 检查器 面板',
      shortcut: formatAltShortcut('I'),
      run: () => onToggleInspector?.()
    }] : []),
    {
      id: 'act-shortcuts',
      group: '快捷操作',
      label: '打开快捷键速查',
      subtitle: '查看全部键盘导航与窗口快捷键',
      keywords: 'shortcuts keyboard 快捷键 帮助',
      shortcut: formatShortcut('/'),
      run: () => onOpenShortcuts?.()
    }
  ];

  const skins = SKINS.map((skin) => ({
    id: `skin-${skin.id}`,
    group: '快速切换皮肤',
    label: `皮肤：${skin.name}`,
    subtitle: currentSkin === skin.id ? '当前使用中' : `切换为「${skin.name}」配色主题`,
    keywords: `skin theme color 皮肤 主题 颜色 ${skin.id} ${skin.name}`,
    active: currentSkin === skin.id,
    run: () => onSelectSkin?.(skin.id)
  }));

  return [...pages, ...actions, ...skins];
};

export const filterCommandPaletteItems = (items = [], query = '') => {
  const terms = String(query || '').trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (terms.length === 0) return items;
  return items.filter((item) => {
    const haystack = `${item.group} ${item.label} ${item.subtitle || ''} ${item.keywords || ''}`.toLowerCase();
    return terms.every((term) => haystack.includes(term));
  });
};
