import test from 'node:test';
import assert from 'node:assert/strict';
import {
  buildManualCodexSnippet,
  describeStandardPremiseBadge,
  formatCodexConfigPath,
  isFreshCodexEnvironment,
  resolveCodexConfigPaths,
  summarizeHeadGrowth
} from './standardAccessSnippets.js';

test('formatCodexConfigPath and resolveCodexConfigPaths handle custom CODEX_HOME and profile layers', () => {
  assert.equal(formatCodexConfigPath(''), '~/.codex/config.toml');
  assert.equal(formatCodexConfigPath(' work '), '~/.codex/work.config.toml');
  assert.deepEqual(resolveCodexConfigPaths({
    configPaths: ['/custom/codex/config.toml', '/custom/codex/work.config.toml'],
    profile: 'work'
  }), {
    mainPath: '/custom/codex/config.toml',
    activePath: '/custom/codex/work.config.toml',
    hasProfileLayer: true,
    isLegacyProfile: false,
    profileName: 'work'
  });

  // P2-1: 自定义空白 CODEX_HOME 时回退到 <configHome>/config.toml（而非 ~/.codex/config.toml）。
  assert.deepEqual(resolveCodexConfigPaths({
    configPaths: [],
    configHome: '/tmp/custom-codex-home/',
    profile: ''
  }), {
    mainPath: '/tmp/custom-codex-home/config.toml',
    activePath: '/tmp/custom-codex-home/config.toml',
    hasProfileLayer: false,
    isLegacyProfile: false,
    profileName: ''
  });

  // P2-1 边界 1: 仅有 work.config.toml（无 config.toml）时 mainPath 仍指向 config.toml，activePath 指向 work.config.toml。
  assert.deepEqual(resolveCodexConfigPaths({
    configPaths: ['/custom/codex/work.config.toml'],
    configHome: '/custom/codex',
    profile: 'work'
  }), {
    mainPath: '/custom/codex/config.toml',
    activePath: '/custom/codex/work.config.toml',
    hasProfileLayer: true,
    isLegacyProfile: false,
    profileName: 'work'
  });

  // P2-1 边界 2: 仅存在主文件且后端明确给出 profileLegacy=false 时，不得误判成旧式 [profiles.*] 表。
  assert.deepEqual(resolveCodexConfigPaths({
    configPaths: ['/custom/codex/config.toml'],
    configHome: '/custom/codex',
    profile: 'work',
    profileLegacy: false
  }), {
    mainPath: '/custom/codex/config.toml',
    activePath: '/custom/codex/work.config.toml',
    hasProfileLayer: true,
    isLegacyProfile: false,
    profileName: 'work'
  });

  // P2-1 边界 3: CODEX_HOME="/" 保留根目录，不得退回 ~/.codex/config.toml。
  assert.deepEqual(resolveCodexConfigPaths({
    configPaths: [],
    configHome: '/',
    profile: ''
  }), {
    mainPath: '/config.toml',
    activePath: '/config.toml',
    hasProfileLayer: false,
    isLegacyProfile: false,
    profileName: ''
  });
});

test('buildManualCodexSnippet supports empty custom CODEX_HOME and legacy [profiles.*] snippets', () => {
  const nonLegacyProfileSingleFile = buildManualCodexSnippet({
    variant: 'main-std',
    mainPort: 8010,
    configPaths: ['/custom/codex/config.toml'],
    configHome: '/custom/codex',
    profile: 'work',
    profileLegacy: false
  });
  assert.doesNotMatch(nonLegacyProfileSingleFile, /\[profiles\.work\]/);
  assert.match(nonLegacyProfileSingleFile, /\/custom\/codex\/work\.config\.toml 生效/);
  const emptyCustomHome = buildManualCodexSnippet({
    variant: 'main-std',
    mainPort: 8010,
    configPaths: [],
    configHome: '/tmp/custom-codex-home'
  });
  assert.match(emptyCustomHome, /\/tmp\/custom-codex-home\/config\.toml/);
  assert.doesNotMatch(emptyCustomHome, /~\/\.codex\/config\.toml/);

  const legacyEntry = buildManualCodexSnippet({
    variant: 'entry-std',
    listenHost: '127.0.0.1',
    listenPort: 28088,
    configPaths: ['/custom/codex/config.toml'],
    profile: 'work',
    profileLegacy: true,
    accessUrl: 'http://127.0.0.1:28088/subscription/tok/backend-api/codex'
  });
  assert.match(legacyEntry, /^#.*\nopenai_base_url = "http:\/\/127\.0\.0\.1:28088\/subscription\/tok\/backend-api\/codex"\n\n\[profiles\.work\]\nmodel_provider = "openai"/);

  const legacyMain = buildManualCodexSnippet({
    variant: 'main-std',
    mainPort: 8010,
    configPaths: ['/custom/codex/config.toml'],
    profile: 'work',
    profileLegacy: true
  });
  assert.match(legacyMain, /\[profiles\.work\]\nmodel_provider = "sinuoo"\n\n\[features\]/);

  // P2-1: 直接用真实 Go json.Marshal(Result) 的 JSON 形态驱动片段生成（显式 profileLegacy: false，仅有主文件），不得误生成 [profiles.work]。
  const goSerializedResult = JSON.parse(JSON.stringify({
    state: 'status',
    profile: 'work',
    configHome: '/custom/codex',
    configPaths: ['/custom/codex/config.toml'],
    profileLegacy: false,
    configExists: true
  }));
  const snippetFromGoJSON = buildManualCodexSnippet({
    variant: 'main-std',
    mainPort: 8010,
    configPaths: goSerializedResult.configPaths,
    configHome: goSerializedResult.configHome,
    profile: goSerializedResult.profile,
    profileLegacy: goSerializedResult.profileLegacy
  });
  assert.doesNotMatch(snippetFromGoJSON, /\[profiles\.work\]/);
  assert.match(snippetFromGoJSON, /\/custom\/codex\/work\.config\.toml 生效/);
});

test('buildManualCodexSnippet generates no-account, main-std, and entry-std snippets', () => {
  const noAccNoAuth = buildManualCodexSnippet({ variant: 'no-account', mainPort: 8010, requireMainAuth: false });
  assert.match(noAccNoAuth, /requires_openai_auth = false/);
  assert.match(noAccNoAuth, /experimental_bearer_token = "sinuo-local"/);
  assert.match(noAccNoAuth, /base_url = "http:\/\/127\.0\.0\.1:8010\/v1"/);

  const noAccAuth = buildManualCodexSnippet({ variant: 'no-account', mainPort: 8010, requireMainAuth: true });
  assert.match(noAccAuth, /experimental_bearer_token = "<你的主端口访问令牌>"/);

  const mainStd = buildManualCodexSnippet({ variant: 'main-std', mainPort: 8088, requireMainAuth: false });
  assert.match(mainStd, /requires_openai_auth = true/);
  assert.doesNotMatch(mainStd, /experimental_bearer_token/);

  const entryStd = buildManualCodexSnippet({
    variant: 'entry-std',
    listenHost: '127.0.0.1',
    listenPort: 28088,
    configPaths: ['/custom/codex/config.toml', '/custom/codex/work.config.toml'],
    profile: 'work',
    accessUrl: 'http://127.0.0.1:28088/subscription/abc/backend-api/codex'
  });
  assert.match(entryStd, /model_provider = "openai"/);
  assert.match(entryStd, /openai_base_url = "http:\/\/127\.0\.0\.1:28088\/subscription\/abc\/backend-api\/codex"/);
  assert.match(entryStd, /\/custom\/codex\/config\.toml/);
  assert.match(entryStd, /\/custom\/codex\/work\.config\.toml/);
});

test('summarizeHeadGrowth identifies shorter legacy providers when grownFiles > 0', () => {
  assert.equal(summarizeHeadGrowth({ logs: { grownFiles: 0 } }, 'sinuoo'), null);
  const summary = summarizeHeadGrowth({
    logs: { grownFiles: 12, growthBytes: 12 },
    stores: [{ changesByProvider: { local: 12, openai: 6, sinuoo: 2 } }]
  }, 'sinuoo');
  assert.deepEqual(summary, {
    grownFiles: 12,
    growthBytes: 12,
    shortProviders: [{ provider: 'local', count: 12 }]
  });
});

test('isFreshCodexEnvironment and describeStandardPremiseBadge reflect status', () => {
  assert.equal(isFreshCodexEnvironment({ configExists: false, history: { stores: [] }, running: '' }), true);
  assert.equal(isFreshCodexEnvironment({ configExists: false, history: null, running: '' }), false);
  assert.equal(isFreshCodexEnvironment({ configExists: false, history: { stores: [] }, running: '' }, { writesClient: false }), false);
  assert.equal(isFreshCodexEnvironment({ configExists: true, history: { stores: [] }, running: '' }), false);
  assert.equal(isFreshCodexEnvironment({ configExists: false, history: { stores: [] }, running: 'PID 1' }), false);

  assert.deepEqual(describeStandardPremiseBadge({ standardConflicts: [{ key: 'model_provider' }] }), {
    label: '检测到自定义配置',
    tone: 'amber'
  });
  assert.deepEqual(describeStandardPremiseBadge({ configExists: false }), {
    label: '未发现配置文件',
    tone: 'indigo'
  });
  assert.equal(describeStandardPremiseBadge({ configExists: true }), null);
});
