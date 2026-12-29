import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState, useSyncExternalStore } from 'react';
import { readStorage, writeStorage } from '@components/desktop/storage.js';
import { isWailsEnvironment } from '@utils/wailsApi.js';
import { APPEARANCE_KEY, applyAppearance, decodeAppearance, getPalette } from '../theme/appearance.js';

const STORAGE_KEY = 'sinuo-theme';
const DARK_QUERY = '(prefers-color-scheme: dark)';
const PREFERENCES = ['system', 'light', 'dark'];

const ThemeContext = createContext(null);
let iconRevision = 0;

// 图标只跟随生效的明暗模式。Wails 异步分发事件，连切时让桌面端能识别迟到的旧事件。
const syncThemeIcon = (theme) => {
  const favicon = document.querySelector('link[rel="icon"]');
  if (favicon) {
    favicon.type = theme === 'light' ? 'image/png' : 'image/x-icon';
    favicon.href = theme === 'light' ? '/favicon-light.png' : '/favicon.ico';
  }
  if (!isWailsEnvironment()) return;

  const revision = Math.max(Date.now(), iconRevision + 1);
  iconRevision = revision;
  import('@wailsio/runtime').then(({ Events }) => {
    if (revision === iconRevision) return Events.Emit('desktop:theme-changed', { theme, revision });
  }).catch(error => console.error('同步应用图标失败', error));
};

const readStoredPreference = () => {
  const stored = readStorage(STORAGE_KEY);
  return PREFERENCES.includes(stored) ? stored : 'system';
};

// useSyncExternalStore 的 getSnapshot：每次渲染现读，快照不会过期
const matchSystemDark = () => {
  try {
    return window.matchMedia(DARK_QUERY).matches;
  } catch {
    return false;
  }
};

const subscribeSystemDark = (onChange) => {
  let mediaQuery;
  try {
    mediaQuery = window.matchMedia(DARK_QUERY);
  } catch {
    return () => {};
  }
  mediaQuery.addEventListener('change', onChange);
  return () => mediaQuery.removeEventListener('change', onChange);
};

export const ThemeProvider = ({ children }) => {
  // 初值同步可得：index.html 的内联脚本已按同一口径定妥 <html class>，此处不会造成首屏跳变
  const [preference, setPreferenceState] = useState(readStoredPreference);
  const [appearance, setAppearanceState] = useState(() => decodeAppearance(readStorage(APPEARANCE_KEY)));
  // 悬停皮肤磁贴时的临时预览态：只驻留内存、不写 localStorage，离开后自动还原
  const [previewSkin, setPreviewSkin] = useState(null);
  // 显式浅色 / 深色时也订阅：主题菜单要实时展示「跟随系统」会得到哪一种
  const systemDark = useSyncExternalStore(subscribeSystemDark, matchSystemDark);

  const system = systemDark ? 'dark' : 'light';
  const resolved = preference === 'system' ? system : preference;

  const effectiveAppearance = useMemo(
    () => (previewSkin ? { ...appearance, skin: previewSkin } : appearance),
    [appearance, previewSkin]
  );
  const effectiveSkin = effectiveAppearance.skin;
  const palette = useMemo(() => getPalette(effectiveAppearance, resolved), [effectiveAppearance, resolved]);

  useLayoutEffect(() => {
    syncThemeIcon(resolved);
  }, [resolved]);

  useLayoutEffect(() => {
    const root = document.documentElement;
    root.classList.add('theme-switching');
    root.classList.toggle('dark', resolved === 'dark');
    const clearTokens = applyAppearance(root, effectiveAppearance, palette);
    const frame = window.requestAnimationFrame(() => {
      root.classList.remove('theme-switching');
    });
    return () => {
      clearTokens();
      window.cancelAnimationFrame(frame);
      root.classList.remove('theme-switching');
    };
  }, [resolved, effectiveAppearance, palette]);

  const setPreference = useCallback((next) => {
    const value = PREFERENCES.includes(next) ? next : 'system';
    setPreferenceState(value);
    writeStorage(STORAGE_KEY, value);
  }, []);

  const setAppearance = useCallback((next) => {
    setPreviewSkin(null);
    setAppearanceState(next);
    writeStorage(APPEARANCE_KEY, JSON.stringify(next));
  }, []);

  const value = useMemo(
    () => ({
      preference,
      resolved,
      system,
      setPreference,
      appearance,
      setAppearance,
      palette,
      previewSkin,
      effectiveSkin,
      setPreviewSkin
    }),
    [preference, resolved, system, setPreference, appearance, setAppearance, palette, previewSkin, effectiveSkin]
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
};

// Context 配套 Hook 与 Provider 同文件是项目惯例；仅影响 HMR 精度，不影响构建。
// eslint-disable-next-line react-refresh/only-export-components
export const useTheme = () => {
  const context = useContext(ThemeContext);
  if (!context) throw new Error('useTheme 必须在 ThemeProvider 内使用');
  return context;
};
