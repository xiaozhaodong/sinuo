// 皮肤、明暗模式和模型标签互相独立。只持久化用户覆盖项，预设调整后沿用新默认值。
export const APPEARANCE_KEY = 'sinuo-appearance';
export const MODEL_STYLES = [
  { value: 'original', label: '原版渐变' },
  { value: 'themed', label: '随主题' }
];

export const COLOR_FIELDS = {
  accent: '强调色',
  canvas: '页面背景',
  surface: '面板',
  sidebar: '侧边栏',
  body: '正文'
};

const fields = ['canvas', 'surface', 'sidebar', 'ink', 'body', 'muted', 'subtle',
  'accent', 'line', 'control', 'sub', 'primary', 'second', 'third'];
const palette = (values) => {
  const colors = values.split(' ');
  if (colors.length !== fields.length) throw new Error('皮肤预设色值数量有误');
  return Object.fromEntries(fields.map((key, i) => [key, '#' + colors[i]]));
};

// 默认皮肤不重写 index.css 的现有样式，色值用作调色器和预览的初值。
// 14 张单列预设 + 1 张双列稜镜 = 4×4 整洁排布。
export const SKINS = [
  { id: 'default', name: '默认',
    light: palette('fafafa ffffff eef1f5 0f172a 334155 64748b 94a3b8 4f46e5 e2e8f0 f1f5f9 f8fafc 4f46e5 059980 9560db'),
    dark: palette('0b1120 0f172a 151d2e e2e8f0 cbd5e1 94a3b8 64748b 818cf8 2c3a4f 1e293b 172033 818cf8 34d399 c084fc') },
  { id: 'mist', name: '雾蓝',
    light: palette('f7f9fc ffffff eff2f7 172238 35445d 6b7b93 8998ae 4257de e0e5ee edf1f7 fafbfd 4169ee 0ca68c 9468de'),
    dark: palette('111722 19212f 141c29 f1f5fe c6d1e5 98aac7 8799b7 99adff 2e3a4e 101826 161f2d 779cff 37ceaf b487ff') },
  { id: 'pine', name: '松林',
    light: palette('eef5f0 fcfffc dfece5 112f29 29483f 547068 668379 076b57 d3e3da e4efe9 f4f9f5 08836d 5175bd c68b45'),
    dark: palette('0e1714 15221e 111c18 e3eee8 bdd4c9 8da89d 728e83 5fc79a 263d35 0f1a17 192823 5fc79a 7eb6f2 e8b86d') },
  { id: 'moss', name: '苔原',
    light: palette('f3f6ee fcfef9 e4ebda 1c2b1a 344730 5c7257 758b6f 386c2e d5e0c8 e8efe0 f6f9f2 3f7b33 3d7a8a b07638'),
    dark: palette('10160f 172014 131a11 e6eddf c4d2ba 92a687 74886a a9d15e 2c3a27 11180f 1c2719 a9d15e 5ec4b8 e6b267') },
  { id: 'clay', name: '赤陶',
    light: palette('f6f0e6 fffdf7 f0e4d3 3a281e 574133 806554 947966 a34423 e8d9c8 f4eadd faf5ec b8582c 2c8e88 8170b6'),
    dark: palette('211916 30241f 281e1a f9eadd e4cbbb bda494 ae9079 ffa37c 503d32 201915 382a23 ffa47b 61c6bb c2abff') },
  { id: 'coral', name: '珊瑚',
    light: palette('fdf6f3 fffdfb f6e6e0 2f1d1b 523633 805c58 997470 b23a34 ecd6ce f7eae5 fef8f6 c4453e 1f858a 7e63b8'),
    dark: palette('1c1313 271b1b 211616 f9e9e7 dfc5c2 b59490 967672 f2847d 453030 1d1414 2f2121 f2847d 5dc7c1 c59df2') },
  { id: 'sakura', name: '樱雪',
    light: palette('fbf1f3 fffbfc f6e3e8 3d2031 60384b 845d71 9a7186 aa315f eed6de f7e8ed fff5f8 cb4577 527ab1 359484'),
    dark: palette('23151f 311f2c 2b1825 fde8f0 e5c2d2 c499af b3879e ff98bd 513145 23151e 3a2533 ff94bb 8ebcff 74d6bc') },
  { id: 'wheat', name: '麦田',
    light: palette('faf8f2 fffefb efeadc 23211b 443e2d 6e6752 8a826a 7a5d0f e3dccb f1ece0 faf7f0 967414 4f7662 8469b0'),
    dark: palette('1b1c12 28281a 212218 f9f3cf e2dab2 bcb58e a59e73 f3d465 45442a 191b10 303120 f3d465 8ecb9a bfa9fc') },
  { id: 'iris', name: '暮紫',
    light: palette('f5f2fa fffeff ece4f6 2a2040 46385d 706286 897b9f 7340ae e6def0 f1eafa f9f6fc 8651c5 238995 cc6e8c'),
    dark: palette('191622 251f35 1e192c f1eafc d5c6e9 aa9cbe 988aad c6a2ff 403651 1b1628 2b253b c1a0ff 64d2cb f8a5bf') },
  { id: 'sea', name: '海盐',
    light: palette('edf6fa fbfeff dceff6 10314a 24465d 4d6d80 638394 00679a cfe3ed e3f1f7 f1f9fc 007eae 049377 d37648'),
    dark: palette('0b1622 132434 0e1c2b e2edf4 b9d3e4 85a8bf 688ba3 4fb3d9 233c54 0d1926 172a3d 4fb3d9 4ad4ae f0a870') },
  { id: 'graphite', name: '石墨',
    light: palette('f1f2f3 fdfdfd e5e6e8 18191b 36383b 62646a 73777d 30343a dcdde0 ecedef f7f7f8 393f46 41869f a57457'),
    dark: palette('090a0b 171819 101112 f3f4f5 d5d6d8 a1a4a7 888c90 edeff2 333639 0d0e10 1c1e20 f1f2f4 63bddc e4a57a') },
  { id: 'basalt', name: '玄武',
    light: palette('f3f3f4 fdfdfd e9eaec 181a1f 383d46 636a75 7d8490 c2521d dcdfe4 ecedef f7f8f9 d45f26 1f7f8c 8463b8'),
    dark: palette('111316 181b20 13161a e8eaed c8cdd4 8f97a3 717a86 f0915a 2d333b 111418 1f2328 f0915a 58b8c9 c893f2') },
  { id: 'dusk', name: '暮雪',
    light: palette('f2f4f8 fdfeff e6eaf2 181e2c 384154 636e85 7c879e 9a6714 d9dfe9 e9edf5 f7f9fc b37a18 2d6da8 7d5db3'),
    dark: palette('0e1118 161a24 12151c e9ebf0 c7ccd8 9099ad 737d92 e8b15c 2a3142 0f121a 1c212c e8b15c 6cb2eb b894ec') },
  { id: 'aurora', name: '极光',
    light: palette('eff3fc fcfdff e2e7f8 182344 364264 586889 7584ad 5346b8 d9dff2 e9eefb f4f7ff 5d50ce 059f97 c34b8a'),
    dark: palette('090e21 131b35 10152d e9f3ff c4d1f2 97add7 8292be 54f0ce 2a3556 0b1026 192344 54f0ce b69dff ff86bf') },
  { id: 'prism', name: '稜镜',
    light: palette('f4f7fb ffffff e8eef6 0f172a 334155 4b5b73 596880 235acc d6deeb e9eff8 f4f7fb 366ee1 9060c6 d37836'),
    dark: palette('0e0e11 141418 09090b f2f2f5 c4c4ce 9da1b0 8e93a4 8ab4f8 2e303a 090a0e 101116 74adff c995f6 f2b84b') }
];

export const findSkin = (id) => SKINS.find(s => s.id === id) ?? SKINS[0];
export const isHexColor = value => typeof value === 'string' && /^#[0-9a-f]{6}$/i.test(value);
export const colorKey = (skin, mode) => skin + '/' + mode;

export function decodeAppearance(raw) {
  let stored;
  try {
    stored = JSON.parse(raw || '{}');
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error;
    stored = {};
  }
  const colors = {};
  for (const skin of SKINS) {
    for (const mode of ['light', 'dark']) {
      const key = colorKey(skin.id, mode);
      const edits = stored?.colors?.[key];
      if (!edits) continue;
      for (const field of Object.keys(COLOR_FIELDS)) {
        if (isHexColor(edits[field]) && edits[field].toLowerCase() !== skin[mode][field]) {
          (colors[key] ??= {})[field] = edits[field].toLowerCase();
        }
      }
    }
  }
  return {
    skin: findSkin(stored?.skin).id,
    modelStyle: MODEL_STYLES.some(s => s.value === stored?.modelStyle) ? stored.modelStyle : 'original',
    colors
  };
}

export function changeColor(settings, mode, field, color) {
  if (field !== null && (!Object.hasOwn(COLOR_FIELDS, field) || !isHexColor(color))) return settings;
  const skin = findSkin(settings.skin);
  const key = colorKey(skin.id, mode);
  const colors = { ...settings.colors };
  const next = { ...colors[key] };
  if (field !== null) {
    if (skin[mode][field] === color.toLowerCase()) delete next[field];
    else next[field] = color.toLowerCase();
  }
  if (field === null || !Object.keys(next).length) delete colors[key];
  else colors[key] = next;
  return { ...settings, colors };
}

export function getPalette(settings, mode) {
  const skin = findSkin(settings.skin);
  const edits = settings.colors[colorKey(skin.id, mode)];
  const base = skin[mode];
  const preset = skin.id !== 'default';
  return {
    ...base, ...edits, primary: edits?.accent ?? base.primary,
    custom: !!edits, preset,
    canvasChanged: preset || !!edits?.canvas,
    accentChanged: preset || !!edits?.accent
  };
}

function luminance(color) {
  const [r, g, b] = color.slice(1).match(/../g).map(pair => {
    const n = parseInt(pair, 16) / 255;
    return n <= .04045 ? n / 12.92 : ((n + .055) / 1.055) ** 2.4;
  });
  return .2126 * r + .7152 * g + .0722 * b;
}

export function contrastRatio(a, b) {
  const first = luminance(a), second = luminance(b);
  return (Math.max(first, second) + .05) / (Math.min(first, second) + .05);
}

// 实心控件上的白字和白勾在深浅模式下都需要足够的对比度。
function solidAccent(accent) {
  const rgb = accent.slice(1).match(/../g).map(pair => parseInt(pair, 16));
  let solid = accent;
  while (contrastRatio(solid, '#ffffff') < 4.5) {
    solid = '#' + rgb.map((v, i) => {
      rgb[i] = Math.floor(v * .94);
      return rgb[i].toString(16).padStart(2, '0');
    }).join('');
  }
  return solid;
}

export function appearanceTokens(p) {
  if (!p.preset && !p.custom) return {};
  const tokens = {
    canvas: p.canvas, surface: p.surface, sidebar: p.sidebar, 'fg-body': p.body
  };
  if (p.preset) Object.assign(tokens, {
    fg: p.ink, 'fg-muted': p.muted, 'fg-subtle': p.subtle, line: p.line,
    'surface-mut': p.control, 'surface-sub': p.sub, inspector: p.sub, zebra: p.sub,
    'scrollbar-track': p.control
  });
  // 默认浅色的内容区与窗口底色不同，只在换肤或调了页面背景时同步。
  if (p.canvasChanged) tokens.pane = p.canvas;
  if (p.accentChanged) Object.assign(tokens, {
    accent: p.accent, 'accent-ring': p.primary, 'accent-solid': solidAccent(p.accent)
  });
  return tokens;
}

// 仅清理上次设置过的属性，不替换 html 上的其他行内样式。
export function applyAppearance(root, settings, palette) {
  root.dataset.skin = settings.skin;
  root.dataset.modelStyle = settings.modelStyle;
  root.toggleAttribute('data-custom-accent', palette.accentChanged);
  const tokens = appearanceTokens(palette);
  for (const [key, color] of Object.entries(tokens)) root.style.setProperty('--app-' + key, color);
  return () => {
    for (const key of Object.keys(tokens)) root.style.removeProperty('--app-' + key);
  };
}
