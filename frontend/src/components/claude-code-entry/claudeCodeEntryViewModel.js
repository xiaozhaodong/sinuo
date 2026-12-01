// Claude Code 接入的纯函数：模式说明、端口校验、状态文案、总览模型、差异预览、客户端配置片段与请求页按钮标签

export const CLAUDE_CODE_ENTRY_DEFAULT_PORT = 18088;

// 接入模式，与后端 endpoint.ClaudeCodeEntryMode* 一致；两种模式不混用
export const CLAUDE_CODE_ENTRY_MODE_OPTIONS = [
  {
    value: 'subscription',
    label: '订阅直通',
    shortHint: '用 claude.ai 登录直连 Anthropic 官方',
    hint: '全部请求带 Claude Code 自己的 claude.ai 登录直连 Anthropic，官方 5h / 周额度照常显示；不经过端点与模型路由。'
  },
  {
    value: 'endpoint',
    label: '端点',
    shortHint: '与主端口相同，转发到第三方端点',
    hint: '与主端口相同，按全局路由或模型路由使用第三方端点；订阅额度用完或暂停订阅时切到这里。'
  }
];

export const describeClaudeCodeEntryMode = (mode) => (
  CLAUDE_CODE_ENTRY_MODE_OPTIONS.find((option) => option.value === mode) || CLAUDE_CODE_ENTRY_MODE_OPTIONS[0]
);

/**
 * 缩短主目录前缀，便于在桌面界面紧凑展示（悬停仍可展示完整路径）
 * @param {string} rawPath
 */
export const shortenClaudePath = (rawPath) => {
  const value = String(rawPath || '').trim();
  if (!value) return '~/.claude/settings.json';
  return value
    .replace(/^\/(?:Users|home)\/[^/]+\//, '~/')
    .replace(/^[A-Za-z]:\\Users\\[^\\]+\\/, '~\\');
};

/**
 * 提取 URL 中的 host:port 便于紧凑展示
 * @param {string} rawUrl
 */
export const extractClaudeHostPort = (rawUrl) => {
  const value = String(rawUrl || '').trim();
  if (!value) return '';
  try {
    return new URL(value).host;
  } catch {
    return value.replace(/^https?:\/\//, '').replace(/\/.*$/, '');
  }
};

/**
 * 归一当前 settings.json 里 ANTHROPIC_BASE_URL 的展示语义
 * @param {string} clientUrl
 * @param {string} clientError
 */
export const describeClaudeClientUrl = (clientUrl, clientError = '') => {
  if (clientError) return { text: '无法读取', tone: 'danger', isUrl: false };
  const value = String(clientUrl || '').trim();
  if (!value || value === '未设置') return { text: '未设置', tone: 'muted', isUrl: false };
  if (value === '空字符串') return { text: '空字符串', tone: 'warn', isUrl: false };
  if (value === '自定义值（已隐藏）') return { text: value, tone: 'muted', isUrl: false };
  return { text: value, tone: 'url', isUrl: true };
};

/**
 * 推导「本机 Claude Code 接入」总览卡片的标题、状态徽章、目标链路与说明文案
 * @param {object|null} info
 */
export const describeClaudeClientAccessHero = (info) => {
  if (!info) {
    return {
      title: '正在读取 Claude Code 接入状态…',
      badge: { label: '加载中', tone: 'slate' },
      tone: 'slate',
      targetText: '检查中',
      targetActive: false,
      hint: ''
    };
  }

  const hostPort = extractClaudeHostPort(info.baseUrl) || (info.listenPort ? `127.0.0.1:${info.listenPort}` : '127.0.0.1:18088');
  const modeLabel = describeClaudeCodeEntryMode(info.mode).label;
  const isSubscription = info.mode === 'subscription';
  const currentUrlDisplay = info.clientUrl && info.clientUrl !== '未设置'
    ? info.clientUrl
    : '官方默认（未设置）';
  const currentHostPort = extractClaudeHostPort(info.clientUrl);
  const onMainPort = info.clientRoute === 'main';
  const onDedicatedPort = info.clientRoute === 'dedicated';
  const activeTarget = {
    targetText: onMainPort
      ? `主端口 ${currentHostPort} · 端点转发`
      : onDedicatedPort
        ? `专用入口 ${currentHostPort} · ${modeLabel}`
        : currentUrlDisplay,
    targetActive: onMainPort || onDedicatedPort
  };

  if (info.clientPending) {
    return {
      title: '有待完成的接入操作',
      badge: { label: '待完成', tone: 'amber' },
      tone: 'amber',
      ...activeTarget,
      targetText: info.clientError ? '配置读取异常' : activeTarget.targetText,
      hint: '上次接入操作尚未完成，入口启停、端口和模式切换已暂时锁定；请先在上方继续或撤回。'
    };
  }

  if (info.clientError) {
    return {
      title: '无法读取 Claude Code 用户设置',
      badge: { label: '读取失败', tone: 'rose' },
      tone: 'rose',
      targetText: '无法读取 settings.json',
      targetActive: false,
      hint: '请先按提示修复配置文件，再重新读取状态。'
    };
  }

  if (info.clientManaged && info.clientChanged) {
    return {
      title: 'Claude Code 地址已手动修改',
      badge: { label: '已手动修改', tone: 'amber' },
      tone: 'amber',
      ...activeTarget,
      hint: '检测到 settings.json 的地址或文件位置已被手动改动。启停或改端口前需先解除接入（解除接入会保留你修改后的地址）。'
    };
  }

  if (info.clientManaged && info.clientNeedsSync) {
    if (info.enabled && !info.running) {
      return {
        title: info.error ? '专用入口启动失败' : '专用入口未运行',
        badge: { label: info.error ? '启动失败' : '需要对齐', tone: info.error ? 'rose' : 'amber' },
        tone: info.error ? 'rose' : 'amber',
        ...activeTarget,
        targetText: activeTarget.targetActive ? activeTarget.targetText : `专用入口 ${hostPort}（未监听）`,
        hint: onMainPort
          ? '当前地址仍指向主端口。点击「切换到专用入口」可以重试启动专用入口。'
          : info.error
            ? '专用入口未能监听当前端口，请更换下方监听端口，或点击「重新对齐」重试。'
            : '专用入口当前未运行，点击「重新对齐」可恢复监听并核对客户端地址。'
      };
    }
    if (!info.enabled) {
      return {
        title: '主端口地址需对齐',
        badge: { label: '需要对齐', tone: 'amber' },
        tone: 'amber',
        ...activeTarget,
        hint: 'Sinuo 当前实际主端口与客户端配置中的地址不一致，点击「重新对齐」同步到当前主端口。'
      };
    }
    return {
      title: '入口地址需对齐',
      badge: { label: '需要对齐', tone: 'amber' },
      tone: 'amber',
      ...activeTarget,
      hint: onMainPort
        ? '当前地址指向主端口，点击「切换到专用入口」可更新地址。'
        : '客户端地址与当前专用入口不一致，点击「重新对齐」同步更新。'
    };
  }

  if (onMainPort) {
    return {
      title: '已接入 · Sinuo 主端口（端点）',
      badge: { label: '已接入主端口', tone: 'indigo' },
      tone: 'indigo',
      ...activeTarget,
      hint: info.clientManaged
        ? '当前地址由 Sinuo 管理，指向主端口并走端点转发。'
        : '当前地址由你自行配置，指向主端口并走端点转发。'
    };
  }

  if (onDedicatedPort) {
    const tone = isSubscription ? 'emerald' : 'indigo';
    return {
      title: `已接入 · 专用入口（${modeLabel}）`,
      badge: { label: '已接入', tone },
      tone,
      ...activeTarget,
      hint: !info.clientManaged
        ? '当前地址由你自行配置，已指向正在监听的专用入口。'
        : isSubscription
          ? '请求带 Claude Code 自己的 claude.ai 登录直连 Anthropic，额度不足时可随时热切到端点模式。'
          : '请求经专用入口按全局策略或模型路由转发到第三方端点，可随时热切回订阅直通。'
    };
  }

  if (info.clientManaged) {
    return {
      title: '地址已由 Sinuo 管理 · 当前入口不可用',
      badge: { label: '入口不可用', tone: 'amber' },
      tone: 'amber',
      ...activeTarget,
      hint: '当前地址未指向正在监听的 Sinuo 入口。'
    };
  }

  if (info.enabled && info.running) {
    return {
      title: '专用入口运行中（未接管客户端）',
      badge: { label: '未接入', tone: 'amber' },
      tone: 'amber',
      targetText: currentUrlDisplay,
      targetActive: false,
      hint: '专用入口已在监听，点击「一键接入」自动写入 settings.json，或展开下方手动配置自行复制。'
    };
  }

  if (info.enabled && !info.running) {
    return {
      title: info.error ? '专用入口启动失败（未接入）' : '专用入口未运行（未接入）',
      badge: { label: info.error ? '启动失败' : '未接入', tone: info.error ? 'rose' : 'slate' },
      tone: info.error ? 'rose' : 'slate',
      targetText: currentUrlDisplay,
      targetActive: false,
      hint: info.error
        ? '请先在下方修改监听端口排除冲突，再接入本机 Claude Code。'
        : '点击「一键接入」启动专用入口并写入 Claude Code 配置。'
    };
  }

  return {
    title: '尚未接入本机 Claude Code',
    badge: { label: '未接入', tone: 'slate' },
    tone: 'slate',
    targetText: currentUrlDisplay,
    targetActive: false,
    hint: '点击「启用并接入」自动启动专用入口并写入 ANTHROPIC_BASE_URL，原值会自动留存以便随时恢复。'
  };
};

export const resolveClaudeAccessPrimaryAction = (info) => {
  if (!info || info.clientPending || info.clientError || info.clientChanged) return null;
  if (info.clientRoute === 'main') {
    return { action: info.enabled ? 'connect' : 'enable', label: '切换到专用入口…' };
  }
  if (info.clientManaged) {
    return info.clientNeedsSync ? { action: 'connect', label: '重新对齐…' } : null;
  }
  if (info.clientRoute === 'dedicated') return { action: 'connect', label: '交由 Sinuo 管理…' };
  return info.enabled ? { action: 'connect', label: '一键接入…' } : { action: 'enable', label: '启用并接入…' };
};

/**
 * 按操作类型与当前状态生成预览弹窗标题与主按钮文案
 * @param {string} accessAction
 * @param {object|null} info
 */
export const resolveClaudeAccessActionMeta = (accessAction, info = null) => {
  if (info?.clientRoute === 'main' && resolveClaudeAccessPrimaryAction(info)?.action === accessAction) {
    return { title: '切换到 Claude Code 专用入口', confirmText: '确认切换', danger: false };
  }
  switch (accessAction) {
    case 'enable':
      return info?.clientManaged
        ? { title: '启用 Claude Code 专用入口', confirmText: '确认启用', danger: false }
        : { title: '启用并接入 Claude Code', confirmText: '确认启用并接入', danger: false };
    case 'disable':
      return { title: '停用专用入口', confirmText: '确认停用', danger: true };
    case 'set_port':
      return { title: '更改专用入口端口', confirmText: '确认更改', danger: false };
    case 'connect':
      if (info?.clientRoute === 'dedicated' && !info.clientManaged) {
        return { title: '由 Sinuo 管理 Claude Code 地址', confirmText: '确认管理', danger: false };
      }
      return info?.clientManaged
        ? { title: '重新对齐 Claude Code 地址', confirmText: '确认重新对齐', danger: false }
        : { title: '接入本机 Claude Code', confirmText: '确认接入', danger: false };
    case 'detach':
      return { title: '解除 Claude Code 接入', confirmText: '确认解除', danger: true };
    case 'resume':
      return { title: '继续待完成的接入操作', confirmText: '继续完成', danger: false };
    case 'undo':
      return { title: '撤回未完成的接入操作', confirmText: '确认撤回', danger: true };
    default:
      return { title: '确认 Claude Code 接入变更', confirmText: '确认', danger: false };
  }
};

const formatClaudeJsonDiffValue = (displayValue) => {
  if (displayValue === '空字符串') return '""';
  return JSON.stringify(String(displayValue ?? ''));
};

/**
 * 构建 env.ANTHROPIC_BASE_URL 的 JSON 差异预览行
 * @param {{before?:string, after?:string, changes?:boolean}|null} plan
 */
export const buildClaudeAccessDiffLines = (plan) => {
  if (!plan) return [];
  const before = String(plan.before || '未设置');
  const after = String(plan.after || '未设置');
  const beforeUnset = before === '未设置';
  const afterUnset = after === '未设置';
  const lines = [{ kind: 'ctx', text: '  "env": {' }];

  if (!plan.changes) {
    lines.push({
      kind: 'ctx',
      text: beforeUnset
        ? '    // ANTHROPIC_BASE_URL 未设置（保持不变）'
        : `    "ANTHROPIC_BASE_URL": ${formatClaudeJsonDiffValue(before)}  // 保持不变`
    });
  } else {
    if (!beforeUnset) {
      lines.push({
        kind: 'del',
        text: `-   "ANTHROPIC_BASE_URL": ${formatClaudeJsonDiffValue(before)}`
      });
    }
    if (!afterUnset) {
      lines.push({
        kind: 'add',
        text: `+   "ANTHROPIC_BASE_URL": ${formatClaudeJsonDiffValue(after)}`
      });
    } else {
      lines.push({
        kind: 'ctx',
        text: '    // 移除 ANTHROPIC_BASE_URL（恢复为未设置）'
      });
    }
  }

  lines.push({ kind: 'ctx', text: '  }' });
  return lines;
};

/**
 * 判断后端阻断文案是否属于「订阅凭据冲突（建议改用端点模式）」
 * @param {string} blocker
 */
export const isSubscriptionCredentialConflictBlocker = (blocker) => (
  String(blocker || '').includes('选择端点模式')
);

/**
 * 解析端口输入；合法返回整数，否则返回 null
 * @param {string|number} value
 */
export const parseClaudeCodeEntryPort = (value) => {
  const text = String(value ?? '').trim();
  if (!/^\d+$/.test(text)) return null;
  const port = Number(text);
  return port >= 1 && port <= 65535 ? port : null;
};

/**
 * 入口状态徽章：启动失败优先，其次运行态，最后启用意图
 * @param {{enabled:boolean, running:boolean, error:string}|null} info
 */
export const describeClaudeCodeEntryState = (info) => {
  if (!info) return { label: '加载中', tone: 'tone-slate' };
  if (info.error) return { label: '启动失败', tone: 'tone-rose' };
  if (info.running) return { label: '运行中', tone: 'tone-emerald' };
  if (info.enabled) return { label: '未运行', tone: 'tone-amber' };
  return { label: '未启用', tone: 'tone-slate' };
};

/**
 * 写入 ~/.claude/settings.json 的配置片段
 * @param {string} baseUrl
 */
export const buildClaudeCodeSettingsSnippet = (baseUrl) => JSON.stringify({
  env: { ANTHROPIC_BASE_URL: baseUrl }
}, null, 2);

/**
 * 首次试用命令：只对这一次启动的进程生效，不影响正在使用的 Claude Code
 * @param {string} baseUrl
 */
export const buildClaudeCodeTrialCommand = (baseUrl) => `ANTHROPIC_BASE_URL=${baseUrl} claude`;

/**
 * 请求页 Claude 按钮的主标签，回答「经入口的 Claude Code 请求现在走哪」。
 * 入口未启用时只有主端口，标签就是端点策略；入口异常时由入口状态抢标签。
 * @param {{info:object|null, loading:boolean, error:string, routeLabel:string}} state
 * @returns {{label:string, detail:string}}
 */
export const resolveClaudeAccessLabel = ({ info = null, loading = false, error = '', routeLabel = 'Auto' } = {}) => {
  if (!info) {
    if (loading) return { label: '读取中', detail: '' };
    return { label: routeLabel, detail: error ? `入口状态读取失败：${error}` : '' };
  }
  if (info.clientPending) return { label: '接入待完成', detail: '请到「Claude 管理 → 客户端接入」继续或撤回' };
  if (!info.enabled) return { label: routeLabel, detail: 'Claude Code 入口未启用' };
  if (info.error) return { label: '入口启动失败', detail: info.error };
  if (!info.running) return { label: '入口未运行', detail: '' };
  if (info.mode === 'endpoint') return { label: `端点 · ${routeLabel}`, detail: '' };
  // 按钮宽度随内容（最多 236px），不再为定宽缩写成「订阅」
  return { label: '订阅直通', detail: '' };
};
