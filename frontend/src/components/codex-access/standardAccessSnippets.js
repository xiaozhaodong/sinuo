// ============================================
// standardAccessSnippets - 标准 Codex 接入的纯函数
// 生成 3 档手动配置片段、汇总首行增长风险、推导标准前提状态。
// ============================================

import { MANAGED_PROVIDER, shortenHomePath } from './codexAccessFormat.js';

export const MANUAL_SNIPPET_VARIANTS = [
  { value: 'no-account', label: '无账号 · 纯主端口 API Key' },
  { value: 'main-std', label: '主端口（已登免费号）' },
  { value: 'entry-std', label: '独立入口（订阅直通）' }
];

export const formatCodexConfigPath = (profile = '') => {
  const trimmed = String(profile || '').trim();
  return trimmed ? `~/.codex/${trimmed}.config.toml` : '~/.codex/config.toml';
};

const joinCodexConfigPath = (configHome, fileName) => {
  const trimmed = String(configHome || '').trim();
  if (!trimmed) return '';
  if (/^[/\\]+$/.test(trimmed)) {
    const sep = trimmed.includes('\\') && !trimmed.includes('/') ? '\\' : '/';
    return `${sep}${fileName}`;
  }
  const base = trimmed.replace(/[\\/]+$/, '');
  const sep = base.includes('\\') && !base.includes('/') ? '\\' : '/';
  return shortenHomePath(`${base}${sep}${fileName}`);
};

const isMainConfigFile = (filePath) => /(?:^|[\\/])config\.toml$/i.test(String(filePath || ''));

const joinSiblingConfigPath = (sampleFilePath, fileName) => {
  const value = String(sampleFilePath || '');
  const idx = Math.max(value.lastIndexOf('/'), value.lastIndexOf('\\'));
  if (idx < 0) return fileName;
  return `${value.slice(0, idx + 1)}${fileName}`;
};

export const resolveCodexConfigPaths = ({
  configPaths = [],
  configHome = '',
  profile = '',
  profileLegacy = undefined,
  standardConflicts = []
} = {}) => {
  const trimmedProfile = String(profile || '').trim();
  const hasExplicitLegacy = typeof profileLegacy === 'boolean';
  const normalized = (configPaths || [])
    .map((p) => String(p || '').trim())
    .filter(Boolean)
    .map((p) => shortenHomePath(p));
  const homeMain = joinCodexConfigPath(configHome, 'config.toml');
  if (normalized.length > 0) {
    const explicitMain = normalized.find((p) => isMainConfigFile(p));
    const mainPath = explicitMain || homeMain || joinSiblingConfigPath(normalized[0], 'config.toml');
    const overlayPath = trimmedProfile
      ? normalized.find((p) => !isMainConfigFile(p))
      : '';
    const isLegacyProfile = Boolean(
      trimmedProfile && (
        hasExplicitLegacy
          ? profileLegacy
          : (!overlayPath && Boolean(explicitMain))
      )
    );
    const activePath = !trimmedProfile
      ? mainPath
      : (overlayPath || (isLegacyProfile
        ? mainPath
        : (homeMain ? joinCodexConfigPath(configHome, `${trimmedProfile}.config.toml`) : joinSiblingConfigPath(mainPath, `${trimmedProfile}.config.toml`))));
    return {
      mainPath,
      activePath,
      hasProfileLayer: normalized.length > 1 || Boolean(trimmedProfile),
      isLegacyProfile,
      profileName: trimmedProfile
    };
  }
  if (homeMain) {
    const activePath = trimmedProfile && !profileLegacy
      ? joinCodexConfigPath(configHome, `${trimmedProfile}.config.toml`)
      : homeMain;
    return {
      mainPath: homeMain,
      activePath,
      hasProfileLayer: Boolean(trimmedProfile),
      isLegacyProfile: Boolean(trimmedProfile && profileLegacy),
      profileName: trimmedProfile
    };
  }
  const conflictFile = String(standardConflicts?.[0]?.file || '').trim();
  if (conflictFile) {
    const shortConflict = shortenHomePath(conflictFile);
    return {
      mainPath: shortConflict,
      activePath: shortConflict,
      hasProfileLayer: Boolean(trimmedProfile),
      isLegacyProfile: Boolean(trimmedProfile && profileLegacy),
      profileName: trimmedProfile
    };
  }
  const fallback = formatCodexConfigPath(trimmedProfile);
  return {
    mainPath: fallback,
    activePath: fallback,
    hasProfileLayer: Boolean(trimmedProfile),
    isLegacyProfile: Boolean(trimmedProfile && profileLegacy),
    profileName: trimmedProfile
  };
};

export const buildManualCodexSnippet = ({
  variant = 'no-account',
  mainPort = 0,
  requireMainAuth = false,
  listenHost = '127.0.0.1',
  listenPort = 28088,
  profile = '',
  configHome = '',
  configPaths = [],
  profileLegacy = undefined,
  standardConflicts = [],
  accessUrl = ''
} = {}) => {
  const { mainPath, activePath, hasProfileLayer, isLegacyProfile, profileName } = resolveCodexConfigPaths({
    configPaths,
    configHome,
    profile,
    profileLegacy,
    standardConflicts
  });
  const portText = Number(mainPort) > 0 ? String(mainPort) : '<主端口>';
  const baseUrl = `http://127.0.0.1:${portText}/v1`;

  if (variant === 'entry-std') {
    const host = String(listenHost || '127.0.0.1').trim() || '127.0.0.1';
    const port = String(listenPort || 28088).trim() || '28088';
    const url = accessUrl
      || `http://${host}:${port}/subscription/<先点击上方按钮启动独立入口获取地址>/backend-api/codex`;
    if (isLegacyProfile && profileName) {
      return [
        `# 独立入口 · 订阅直通手动片段（openai_base_url 写入 ${mainPath} 顶层；若 [profiles.${profileName}] 指定了第三方 model_provider 请改为 "openai"）`,
        `openai_base_url = ${JSON.stringify(url)}`,
        '',
        `[profiles.${profileName}]`,
        'model_provider = "openai"'
      ].join('\n');
    }
    const layerHint = hasProfileLayer
      ? `（openai_base_url 写入顶层 ${mainPath}；model_provider = "openai" 需在生效配置 ${activePath} 中覆盖或删除原第三方配置）`
      : `（写入 ${mainPath}；若原配置指定了第三方 model_provider 请改为 "openai" 或删除）`;
    return [
      `# 独立入口 · 订阅直通手动片段${layerHint}`,
      'model_provider = "openai"',
      `openai_base_url = ${JSON.stringify(url)}`
    ].join('\n');
  }

  if (variant === 'main-std') {
    const layerHint = isLegacyProfile && profileName
      ? `（写入 ${mainPath}，[profiles.${profileName}] 选用 ${MANAGED_PROVIDER}）`
      : hasProfileLayer
        ? `（model_provider 在 ${activePath} 生效，[model_providers.${MANAGED_PROVIDER}] 写入顶层 ${mainPath}）`
        : `（写入 ${mainPath}）`;
    const providerSelection = isLegacyProfile && profileName
      ? [`[profiles.${profileName}]`, `model_provider = "${MANAGED_PROVIDER}"`]
      : [`model_provider = "${MANAGED_PROVIDER}"`];
    const providerLines = [
      `[model_providers.${MANAGED_PROVIDER}]`,
      'name = "OpenAI"',
      `base_url = "${baseUrl}"`,
      'wire_api = "responses"',
      'requires_openai_auth = true',
      ...(requireMainAuth ? ['experimental_bearer_token = "<你的主端口访问令牌>"'] : []),
      'supports_websockets = false',
      'stream_max_retries = 20',
      `model_catalog_url = "${baseUrl}/models"`
    ];
    return [
      `# 已登录免费 ChatGPT 账号 · 主端口标准片段${layerHint}`,
      ...providerSelection,
      '',
      '[features]',
      'api_key_model_discovery = true',
      '',
      ...providerLines
    ].join('\n');
  }

  const tokenValue = requireMainAuth ? '<你的主端口访问令牌>' : 'sinuo-local';
  const layerHint = isLegacyProfile && profileName
    ? `（写入 ${mainPath}，[profiles.${profileName}] 选用 ${MANAGED_PROVIDER}）`
    : hasProfileLayer
      ? `（model_provider 在 ${activePath} 生效，[model_providers.${MANAGED_PROVIDER}] 写入顶层 ${mainPath}）`
      : `（写入 ${mainPath}）`;
  const providerSelection = isLegacyProfile && profileName
    ? [`[profiles.${profileName}]`, `model_provider = "${MANAGED_PROVIDER}"`]
    : [`model_provider = "${MANAGED_PROVIDER}"`];
  return [
    `# 无 ChatGPT 账号 · 纯 API Key / 账号池手动配置${layerHint}`,
    ...providerSelection,
    '',
    '[features]',
    'api_key_model_discovery = true',
    '',
    `[model_providers.${MANAGED_PROVIDER}]`,
    'name = "OpenAI"',
    `base_url = "${baseUrl}"`,
    'wire_api = "responses"',
    'requires_openai_auth = false',
    `experimental_bearer_token = "${tokenValue}"`,
    'supports_websockets = false',
    'stream_max_retries = 20',
    `model_catalog_url = "${baseUrl}/models"`
  ].join('\n');
};

// 从预览报告中提取首行增长风险摘要；仅当存在会变长的日志文件时返回非空对象。
export const summarizeHeadGrowth = (history, target = '') => {
  const grownFiles = Number(history?.logs?.grownFiles || 0);
  if (!Number.isFinite(grownFiles) || grownFiles <= 0) return null;
  const growthBytes = Number(history?.logs?.growthBytes || 0);
  const targetName = String(target || history?.discovery?.target || '');
  const targetLen = targetName.length;
  const providerCounts = new Map();

  for (const store of history?.stores || []) {
    const changes = store?.changesByProvider || store?.providers || {};
    for (const [provider, rawCount] of Object.entries(changes)) {
      const count = Number(rawCount || 0);
      if (count <= 0 || !provider || provider === targetName) continue;
      if (targetLen > 0 && provider.length < targetLen) {
        providerCounts.set(provider, (providerCounts.get(provider) || 0) + count);
      }
    }
  }

  const shortProviders = [...providerCounts.entries()]
    .sort(([, a], [, b]) => b - a)
    .map(([provider, count]) => ({ provider, count }));

  return {
    grownFiles,
    growthBytes: Number.isFinite(growthBytes) && growthBytes > 0 ? growthBytes : 0,
    shortProviders
  };
};

// 判断预览是否处于全新空白 Codex 环境（仅限确实完成历史盘点的客户端写入预览）。
export const isFreshCodexEnvironment = (report, { writesClient = true } = {}) => (
  Boolean(report)
  && writesClient === true
  && Boolean(report.history)
  && report.configExists === false
  && !(report.history?.stores?.length > 0)
  && !(report.history?.discovery?.stores?.length > 0)
  && !report.running
);

// 推导未接入态前提条右侧的环境状态徽章。
export const describeStandardPremiseBadge = (accessStatus) => {
  if (!accessStatus) return null;
  if (accessStatus.standardConflicts?.length > 0) {
    return { label: '检测到自定义配置', tone: 'amber' };
  }
  if (accessStatus.configExists === false) {
    return { label: '未发现配置文件', tone: 'indigo' };
  }
  return null;
};
