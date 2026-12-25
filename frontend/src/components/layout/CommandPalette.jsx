// ============================================
// 全局命令面板（⌘K / Ctrl+K）
// 聚合页面/子页签直达、设置项跳转、快捷排查与皮肤切换。
// ============================================

import { useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Check, CornerDownLeft, Search } from 'lucide-react';
import useModalLifecycle from '@hooks/useModalLifecycle.js';
import { useTheme } from '@contexts/ThemeContext.jsx';
import { buildCommandPaletteItems, filterCommandPaletteItems } from './commandPaletteItems.js';

const CommandPaletteDialog = ({
  onClose,
  onNavigate,
  onOpenFailedRequests,
  onToggleSidebar,
  onToggleInspector,
  canToggleInspector = false,
  onOpenShortcuts
}) => {
  const { resolved, setPreference, appearance, setAppearance } = useTheme();
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef(null);
  const dialogRef = useRef(null);
  const listRef = useRef(null);

  useModalLifecycle({ open: true, onClose, initialFocusRef: inputRef, focusTrapRef: dialogRef });

  const allItems = useMemo(() => buildCommandPaletteItems({
    onNavigate,
    onOpenFailedRequests,
    onToggleThemeMode: () => setPreference(resolved === 'dark' ? 'light' : 'dark'),
    onSelectSkin: (skinId) => setAppearance({ ...appearance, skin: skinId }),
    onToggleSidebar,
    onToggleInspector,
    canToggleInspector,
    onOpenShortcuts,
    resolvedTheme: resolved,
    currentSkin: appearance.skin
  }), [
    appearance,
    canToggleInspector,
    onNavigate,
    onOpenFailedRequests,
    onOpenShortcuts,
    onToggleInspector,
    onToggleSidebar,
    resolved,
    setAppearance,
    setPreference
  ]);

  const items = useMemo(() => filterCommandPaletteItems(allItems, query), [allItems, query]);
  const safeIndex = items.length > 0 ? Math.min(activeIndex, items.length - 1) : 0;

  useEffect(() => {
    const node = listRef.current?.querySelector(`[data-cmd-idx="${safeIndex}"]`);
    node?.scrollIntoView({ block: 'nearest' });
  }, [safeIndex, query]);

  const runItem = (item) => {
    if (!item) return;
    onClose?.();
    item.run?.();
  };

  const handleKeyDown = (event) => {
    if (event.nativeEvent.isComposing || event.keyCode === 229) {
      // 输入法处理选词及取消，避免 Escape 冒泡到全局弹窗关闭逻辑。
      event.stopPropagation();
      return;
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      if (items.length > 0) setActiveIndex((safeIndex + 1) % items.length);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      if (items.length > 0) setActiveIndex((safeIndex - 1 + items.length) % items.length);
    } else if (event.key === 'Home') {
      event.preventDefault();
      setActiveIndex(0);
    } else if (event.key === 'End') {
      event.preventDefault();
      if (items.length > 0) setActiveIndex(items.length - 1);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      runItem(items[safeIndex]);
    }
  };

  // 按分组渲染（保留列表内扁平序号用于键盘导航）
  const grouped = [];
  let lastGroup = '';
  items.forEach((item, index) => {
    if (item.group !== lastGroup) {
      grouped.push({ type: 'group', label: item.group });
      lastGroup = item.group;
    }
    grouped.push({ type: 'item', item, index });
  });

  return createPortal(
    <div
      className="fixed inset-0 z-[80] flex items-start justify-center px-4 pt-[11vh]"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) onClose?.();
      }}
    >
      <div aria-hidden="true" className="motion-overlay pointer-events-none absolute inset-0 bg-overlay" />
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label="快速跳转与命令"
        data-command-palette="true"
        className="motion-dialog relative z-10 flex w-full max-w-[560px] flex-col overflow-hidden rounded-xl border border-line bg-surface/95 shadow-2xl ring-1 ring-hairline backdrop-blur-xl"
      >
        <div className="flex items-center gap-2.5 border-b border-line px-3.5 py-2.5">
          <Search size={15} className="shrink-0 text-fg-muted" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(0);
            }}
            onKeyDown={handleKeyDown}
            placeholder="跳转页面 / 子页签、排查失败请求或切换皮肤…"
            aria-label="搜索命令"
            className="min-w-0 flex-1 bg-transparent text-[13.5px] text-fg outline-none placeholder:text-fg-subtle"
          />
          <kbd className="inline-flex h-5 items-center rounded border border-line bg-surface-sub px-1.5 font-mono text-[10.5px] text-fg-muted">
            Esc
          </kbd>
        </div>

        <div ref={listRef} role="listbox" aria-label="匹配命令" className="max-h-[360px] overflow-y-auto p-1.5">
          {items.length === 0 ? (
            <div className="py-10 text-center text-xs text-fg-subtle">没有匹配的页面或命令</div>
          ) : (
            grouped.map((entry) => (entry.type === 'group' ? (
              <div key={`g-${entry.label}`} className="px-2.5 pb-1 pt-2 text-[11px] font-semibold text-fg-subtle first:pt-1">
                {entry.label}
              </div>
            ) : (
              <button
                key={entry.item.id}
                type="button"
                role="option"
                aria-selected={entry.index === safeIndex}
                data-cmd-idx={entry.index}
                onMouseEnter={() => setActiveIndex(entry.index)}
                onClick={() => runItem(entry.item)}
                className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-[13px] transition-colors ${
                  entry.index === safeIndex
                    ? 'bg-accent-soft text-accent-fg'
                    : 'text-fg-body hover:bg-surface-sub'
                }`}
              >
                <span className="min-w-0 flex-1 truncate font-medium">{entry.item.label}</span>
                {entry.item.subtitle && (
                  <span className="hidden max-w-[230px] shrink-0 truncate text-[11.5px] text-fg-muted sm:inline">
                    {entry.item.subtitle}
                  </span>
                )}
                {entry.item.active && <Check size={13} className="shrink-0 text-accent" />}
                {entry.item.shortcut && (
                  <kbd className="shrink-0 rounded border border-line bg-surface px-1.5 py-px font-mono text-[10.5px] text-fg-subtle">
                    {entry.item.shortcut}
                  </kbd>
                )}
              </button>
            )))
          )}
        </div>

        <div className="flex items-center gap-4 border-t border-line-soft bg-surface-sub/80 px-3.5 py-1.5 text-[11px] text-fg-muted">
          <span>↑↓ 选择</span>
          <span className="inline-flex items-center gap-1"><CornerDownLeft size={11} /> 执行</span>
          <span className="ml-auto">支持中文与英文关键词搜索</span>
        </div>
      </div>
    </div>,
    document.body
  );
};

// 各种关闭方式（含 Escape 和快捷键）都丢弃本次搜索及选中项。
const CommandPalette = ({ open, ...props }) => open ? <CommandPaletteDialog {...props} /> : null;

export default CommandPalette;
