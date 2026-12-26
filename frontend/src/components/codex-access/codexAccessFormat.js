// ============================================
// Codex 客户端接入与会话同步共用的纯数据格式化与视图模型
// ============================================

// Sinuo 主端口在 Codex 里的 provider 名，与后端 codexhistory.ManagedProvider 保持一致。
export const MANAGED_PROVIDER = 'sinuoo';
export const LEGACY_MANAGED_PROVIDERS = ['sinuo', 'sinuo1'];

export const isManagedProvider = (name) =>
  name === MANAGED_PROVIDER || LEGACY_MANAGED_PROVIDERS.includes(name);

export const ACCESS_TITLES = {
  enable: '启用 Codex 独立入口',
  disable: '停用 Codex 独立入口',
  'attach-main': '接入主端口',
  'attach-subscription': '接入订阅入口',
  maintain: '校准 Codex 客户端配置',
  detach: '解除 Codex 客户端接入'
};

export const RESULT_META = {
  complete: { label: '操作完成', tone: 'emerald' },
  verified: { label: '已核验完成', tone: 'emerald' },
  partial: { label: '部分完成', tone: 'amber' },
  blocked: { label: '已迁移 0', tone: 'rose' },
  pending: { label: '待完成', tone: 'amber' },
  failed: { label: '操作失败', tone: 'rose' },
  interrupted: { label: '待恢复', tone: 'amber' },
  conflict: { label: '存在恢复冲突', tone: 'rose' },
  backfill: { label: '本轮已跳过', tone: 'amber' },
  review: { label: '待重新确认', tone: 'amber' },
  restored: { label: '已撤回', tone: 'indigo' },
  kept: { label: '已保留现状', tone: 'slate' },
  rolledBack: { label: '已撤回', tone: 'indigo' },
  reversed: { label: '已恢复入口', tone: 'indigo' }
};

export const WORKING_LABELS = {
  status: '正在读取客户端状态…',
  preview: '正在核对配置、监听和会话库…',
  execute: '正在应用并核验改动…',
  defer: '正在核验入口并登记待办…',
  continue: '正在核对并继续待办…',
  reverse: '正在撤回提前启停…',
  restore: '正在撤回本批改动…',
  keep: '正在保留现状…',
  verifyGeneration: '正在查找切换后的生成请求…',
  previewRestore: '正在盘点快照与受影响文件…',
  restoreCompleted: '正在还原快照并核验完整性…',
  undoRestore: '正在撤回上次还原…',
  discardBackup: '正在清理快照备份…',
  inspect: '正在核对批次与快照记录…',
  rollback: '正在撤回并恢复本批快照…',
  resume: '正在继续同步余下的库…',
  finish: '正在核验并完成本批记录…'
};

export const PENDING_META = {
  waiting: { title: '待完成的切换任务', badge: '等待 Codex 退出', tone: 'amber' },
  review: { title: '待重新确认的切换', badge: '待重新确认', tone: 'amber' },
  recovery: { title: '待恢复的中断批次', badge: '待恢复', tone: 'rose' }
};

export const pendingMetaOf = (state) => PENDING_META[state] || PENDING_META.waiting;

export const formatBytesMiB = (bytes) => {
  const n = Number(bytes || 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  const mib = n / 1048576;
  return mib < 0.1 ? '< 0.1 MiB' : `${mib.toFixed(1)} MiB`;
};

export const formatDurationMs = (ms) => {
  const n = Number(ms || 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  if (n < 1000) return `${Math.round(n)}ms`;
  return `${(n / 1000).toFixed(1)}s`;
};

export const totalTimingsMs = (timings) => {
  if (!timings || typeof timings !== 'object') return 0;
  return Object.values(timings).reduce((sum, value) => sum + (Number.isFinite(Number(value)) ? Number(value) : 0), 0);
};

export const formatShortTime = (value) => {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return String(value);
  const pad = (v) => String(v).padStart(2, '0');
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
};

export const formatFullTime = (value) => {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return String(value);
  return d.toLocaleString();
};

export const shortenHomePath = (rawPath) => {
  const value = String(rawPath || '');
  if (!value) return '';
  return value.replace(/^\/(?:Users|home)\/[^/]+\//, '~/');
};

export const splitFilePath = (rawPath) => {
  const value = String(rawPath || '');
  const idx = Math.max(value.lastIndexOf('/'), value.lastIndexOf('\\'));
  if (idx < 0) return { file: value, dir: '' };
  return {
    file: value.slice(idx + 1),
    dir: shortenHomePath(value.slice(0, idx + 1))
  };
};

// 合并客户端接入中单个配置文件的差异行（- before / + after，按段分组）。
const isAbsentValue = (value) => !value || value === '（缺省）';

export const buildConfigDiffLines = (rows = []) => {
  const groups = new Map();
  for (const row of rows) {
    const pieces = String(row.key || '').split('.');
    const leaf = pieces.pop();
    const section = pieces.join('.');
    if (!groups.has(section)) groups.set(section, []);
    groups.get(section).push({ ...row, leaf });
  }
  const lines = [];
  const sorted = [...groups.entries()].sort(([a], [b]) => a.localeCompare(b));
  sorted.forEach(([section, items], groupIndex) => {
    if (groupIndex > 0) lines.push({ kind: 'ctx', text: ' ' });
    if (section) lines.push({ kind: 'ctx', text: `  [${section}]` });
    for (const item of items) {
      const beforeAbsent = isAbsentValue(item.before);
      const afterAbsent = isAbsentValue(item.after);
      const fmtVal = (v) => (String(v).startsWith('（') ? JSON.stringify(v) : String(v));
      if (!beforeAbsent && afterAbsent) {
        const note = item.key === 'openai_base_url' ? '  # 删除（原文已保存）' : '  # 删除';
        lines.push({ kind: 'del', text: `- ${item.leaf} = ${fmtVal(item.before)}${note}` });
      } else if (!beforeAbsent && !afterAbsent) {
        lines.push({ kind: 'del', text: `- ${item.leaf} = ${fmtVal(item.before)}` });
        lines.push({ kind: 'add', text: `+ ${item.leaf} = ${fmtVal(item.after)}` });
      } else if (beforeAbsent && !afterAbsent) {
        lines.push({ kind: 'add', text: `+ ${item.leaf} = ${fmtVal(item.after)}` });
      }
    }
  });
  return lines;
};

// 聚合当前在用库（或在仅发现候选库时按已选候选库）的线程态势与 provider 分布（供态势卡与占比色条使用）。
export const aggregateStoreMetrics = (report, selectedIds = null) => {
  const activeStores = report?.stores || [];
  const discoveredStores = report?.discovery?.stores || [];
  const candidateStats = report?.candidateStores || [];
  const target = report?.discovery?.target || '';
  const candidateOnly = activeStores.length === 0 && discoveredStores.length > 0;
  const selectedCandidates = candidateOnly
    ? (Array.isArray(selectedIds)
      ? candidateStats.filter((store) => selectedIds.includes(store.identity))
      : candidateStats)
    : [];
  const usingCandidates = candidateOnly && selectedCandidates.length > 0;
  const stores = usingCandidates ? selectedCandidates : activeStores;
  const providerTotals = new Map();
  const providerActive = new Map();
  const providerArchived = new Map();
  let totalRows = 0;
  let pendingRows = 0;
  let activePending = 0;
  let archivedPending = 0;
  let backfilling = false;

  for (const store of stores) {
    totalRows += Number(store.total || 0);
    pendingRows += Number(store.pending || 0);
    if (store.backfilling) backfilling = true;
    for (const [provider, rawCount] of Object.entries(store.providers || {})) {
      const count = Number(rawCount || 0);
      if (count <= 0) continue;
      providerTotals.set(provider, (providerTotals.get(provider) || 0) + count);
      const act = Number(store.activeByProvider?.[provider] || 0);
      const arc = Number(store.archivedByProvider?.[provider] || 0);
      providerActive.set(provider, (providerActive.get(provider) || 0) + act);
      providerArchived.set(provider, (providerArchived.get(provider) || 0) + arc);
      if (provider !== target) {
        activePending += act;
        archivedPending += arc;
      }
    }
  }

  const distribution = [...providerTotals.entries()]
    .sort(([a, ca], [b, cb]) => {
      if (a === target && b !== target) return -1;
      if (b === target && a !== target) return 1;
      if (cb !== ca) return cb - ca;
      return a.localeCompare(b);
    })
    .map(([provider, count]) => ({
      provider,
      label: provider || '未指定 provider',
      count,
      active: providerActive.get(provider) || 0,
      archived: providerArchived.get(provider) || 0,
      aligned: Boolean(target && provider === target),
      pct: totalRows > 0 ? Math.max(2, (count / totalRows) * 100) : 0
    }));

  return {
    target,
    unique: usingCandidates ? totalRows : Number(report?.unique ?? totalRows),
    totalRows,
    pendingRows,
    activePending,
    archivedPending,
    backfilling,
    storeCount: activeStores.length,
    discoveredCount: discoveredStores.length,
    selectedCandidateCount: selectedCandidates.length,
    candidateOnly,
    usingCandidates,
    distribution
  };
};

// 提取去重后的客户端标签（CLI / Codex.app / IDE 扩展等）。
export const extractStoreClientBadges = (store) => {
  const seen = new Set();
  const badges = [];
  for (const use of store?.uses || []) {
    const raw = String(use?.client || '').trim();
    if (!raw || seen.has(raw)) continue;
    seen.add(raw);
    let tone = 'slate';
    const lower = raw.toLowerCase();
    if (lower.includes('cli') || raw.includes('终端')) tone = 'sky';
    else if (lower.includes('app') || raw.includes('桌面')) tone = 'violet';
    else if (lower.includes('ide') || lower.includes('vscode') || raw.includes('扩展')) tone = 'indigo';
    badges.push({ label: raw, tone });
  }
  return badges;
};

// 将联动切换最近快照（lastSwitch）与手动同步快照（completed[]）融合为按时间倒序的统一列表。
export const mergeSnapshots = ({ accessStatus, completed = [] } = {}) => {
  const items = [];
  if (accessStatus?.lastSwitch) {
    const summary = accessStatus.lastSwitchSummary;
    const completedAt = summary?.completedAt || '';
    items.push({
      key: `linked:${accessStatus.lastSwitch}`,
      kind: 'linked',
      id: accessStatus.lastSwitch,
      state: accessStatus.canUndoRestore ? 'rolledBack' : 'complete',
      canUndoRestore: Boolean(accessStatus.canUndoRestore),
      fromProvider: summary?.fromProvider || '',
      targetProvider: summary?.target || '',
      threads: Number(summary?.threads || 0),
      backupBytes: Number(summary?.backupBytes || 0),
      timestamp: completedAt,
      sortTime: completedAt ? new Date(completedAt).getTime() || 0 : 0
    });
  }
  for (const batch of completed || []) {
    const ts = batch.created || '';
    items.push({
      key: `manual:${batch.id}`,
      kind: 'manual',
      id: batch.id,
      state: batch.state || 'complete',
      canUndoRestore: batch.state === 'rolledBack',
      fromProvider: batch.fromProvider || '',
      targetProvider: batch.targetProvider || '',
      threads: Number(batch.threads || 0),
      backupBytes: Number(batch.backupBytes || 0),
      message: batch.message || '',
      timestamp: ts,
      sortTime: ts ? new Date(ts).getTime() || 0 : 0
    });
  }
  items.sort((a, b) => b.sortTime - a.sortTime);
  return items;
};

// 推导客户端接入首页 Hero 拓扑卡片的标题、目标端点文本与视觉色系。
// 接入路径与 internal/api/codexaccess/signals.go 中的 accessGenerationRoute 保持一致。
// openai + 独立入口运行于 pool 模式时，流量实际经由独立入口进入账号池，而非订阅直通。
export const describeClientAccessHero = ({ accessStatus, status, config } = {}) => {
  const currentProvider = accessStatus?.currentProvider || '';
  const managed = Boolean(accessStatus?.managed);
  const isOpenAI = currentProvider === 'openai';
  const entry = isManagedProvider(currentProvider) ? 'main' : managed && isOpenAI ? 'dedicated' : null;
  const running = status?.state === 'running';
  const entryMode = status?.mode || accessStatus?.listener?.mode || config?.mode;
  const entryModeLabel = entryMode === 'pool' ? '账号池' : entryMode === 'subscription' ? '订阅直通' : '模式未知';
  const entryListenDisplay = status?.listenAddr || `${config?.listenHost || '127.0.0.1'}:${config?.listenPort || 28088}`;

  let title = currentProvider ? `本机 Codex（${currentProvider}）` : '配置本机 Codex 接入';
  let tone = 'slate';
  let targetEndpointText = currentProvider ? `自定义 provider (${currentProvider})` : '未配置 Sinuo 接入';
  let exit = null;

  if (entry === 'main') {
    exit = 'account';
    targetEndpointText = '主端口账号池';
    if (managed) {
      title = '已接入 · 主端口账号池';
      tone = 'indigo';
    }
  } else if (entry === 'dedicated') {
    if (running && entryMode === 'pool') exit = 'account';
    if (running && entryMode === 'subscription') exit = 'subscription';
    title = running
      ? `已接入 · 独立入口（${entryModeLabel}）`
      : `已配置独立入口 · ${entryModeLabel}（未运行）`;
    tone = exit === 'account' ? 'indigo' : exit === 'subscription' ? 'emerald' : 'slate';
    targetEndpointText = `独立入口 ${entryListenDisplay} · ${entryModeLabel}`;
  } else if (isOpenAI) {
    targetEndpointText = running
      ? '本地入口运行中（未接管客户端）'
      : '官方默认（未接入 Sinuo）';
  }

  return {
    currentProvider,
    title,
    tone,
    targetEndpointText,
    entry,
    exit,
    targetEndpointActive: exit !== null
  };
};

export const describeClientAccessExit = ({ entry, exit }) => {
  if (exit === 'account') {
    return { title: 'Codex 账号池', value: '主 / 备 / 冷分组与模型路由', subtitle: '按编排调度并记录用量成本', tone: 'active' };
  }
  if (exit === 'subscription') {
    return { title: 'Codex 订阅直通', value: 'chatgpt.com/backend-api', subtitle: '透传本机 ChatGPT 订阅登录', tone: 'ok' };
  }
  if (entry === 'dedicated') {
    return { title: '出口未就绪', value: '客户端仍指向独立入口', subtitle: '请检查独立入口的运行状态和模式', tone: 'warn' };
  }
  return { title: '未接入 Sinuo', value: '使用客户端当前配置', subtitle: '可通过接入向导配置', tone: 'neutral' };
};

export const formatSnapshotSummaryLine = (snap) => {
  const parts = [];
  if (snap.fromProvider && snap.targetProvider && snap.fromProvider !== snap.targetProvider) {
    parts.push(`${snap.fromProvider} → ${snap.targetProvider}`);
  } else if (snap.targetProvider) {
    parts.push(`目标 ${snap.targetProvider}`);
  }
  if (snap.threads > 0) parts.push(`${snap.threads.toLocaleString()} 个线程`);
  const size = formatBytesMiB(snap.backupBytes);
  if (size) parts.push(`备份 ${size}`);
  if (parts.length > 0) return parts.join(' · ');
  return snap.message || snap.id;
};
