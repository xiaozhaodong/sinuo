// ============================================
// 布局组件 - 主题菜单
// 2026-09-30：跟随系统 / 浅色 / 深色 三选一，替代原浅深两态快捷开关
// 2026-10-07：移到侧边栏底部，菜单向上展开
// ============================================

import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { Check, ChevronLeft, Monitor, Moon, Palette, RotateCcw, Sun, X } from 'lucide-react';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import { useTheme } from '@contexts/ThemeContext.jsx';
import useAnchoredPanel from '@hooks/useAnchoredPanel.js';
import {
  changeColor, COLOR_FIELDS, contrastRatio, findSkin, isHexColor, MODEL_STYLES, SKINS
} from '../../theme/appearance.js';
import ThemePreview from './ThemePreview.jsx';

const MENU_WIDTH = 390;

const THEME_OPTIONS = [
  { value: 'system', label: '跟随系统', icon: Monitor },
  { value: 'light', label: '浅色', icon: Sun },
  { value: 'dark', label: '深色', icon: Moon }
];

const THEME_LABELS = { light: '浅色', dark: '深色' };

const ColorField = ({ label, color, onChange }) => {
  const [draft, setDraft] = useState(null);
  return (
    <div className="flex items-center justify-between gap-2">
      <label className="flex items-center gap-2.5">
        <input type="color" value={color} onChange={e => onChange(e.target.value)} />
        {label}
      </label>
      <input
        className="desk-field w-24 font-mono text-xs"
        type="text"
        spellCheck={false}
        aria-label={label + '（十六进制）'}
        aria-invalid={draft !== null && !isHexColor(draft)}
        maxLength={7}
        value={draft ?? color}
        onChange={e => {
          const next = e.target.value;
          setDraft(next);
          if (isHexColor(next)) onChange(next);
        }}
        onBlur={() => setDraft(null)}
        onKeyDown={e => { if (e.key === 'Enter') e.currentTarget.blur(); }}
      />
    </div>
  );
};

const ColorEditor = () => {
  const { appearance, palette, resolved, setAppearance } = useTheme();
  const update = (field, value) => setAppearance(changeColor(appearance, resolved, field, value));
  return (
    <div className="grid gap-2.5">
      {Object.entries(COLOR_FIELDS).map(([field, label]) => (
        <ColorField key={field} label={label} color={palette[field]} onChange={value => update(field, value)} />
      ))}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-muted">
        {['body', 'accent'].map(field => {
          const ratio = contrastRatio(palette[field], palette.surface);
          return (
            <span key={field} title="与面板背景的对比度">
              {COLOR_FIELDS[field]}对比度 <b className={ratio < 4.5 ? 'text-warn' : 'text-fg'}>{ratio.toFixed(1)}∶1</b>
            </span>
          );
        })}
        <button
          type="button" className="ml-auto flex items-center gap-1 text-fg disabled:opacity-40"
          disabled={!palette.custom} onClick={() => update(null)}
          title="只重置当前皮肤和明暗模式下的调色"
        >
          <RotateCcw size={12} /> 重置配色
        </button>
      </div>
    </div>
  );
};

const AppearancePanel = ({ onClose }) => {
  const { preference, system, resolved, setPreference, appearance, setAppearance, palette, setPreviewSkin } = useTheme();
  const [editing, setEditing] = useState(false);
  const update = changes => setAppearance({ ...appearance, ...changes });
  const skin = findSkin(appearance.skin);
  const options = THEME_OPTIONS.map(({ value, label, icon: Icon }) => ({
    value, label: <><Icon size={14} />{label}</>
  }));

  useEffect(() => () => setPreviewSkin?.(null), [setPreviewSkin]);

  return (
    <>
      <div className="mb-3 flex items-center gap-2">
        <h2 className="text-sm font-semibold">外观</h2>
        {preference === 'system' && <span className="text-xs text-fg-muted">当前{THEME_LABELS[system]}</span>}
        <button type="button" aria-label="关闭外观设置" className="ml-auto rounded-md p-1 text-fg-muted hover:bg-surface-mut hover:text-fg" onClick={onClose}>
          <X size={15} />
        </button>
      </div>
      <SegmentedControl ariaLabel="明暗模式" options={options} value={preference} onChange={setPreference} />
      <div className="my-3 flex items-center justify-between">
        <span className="font-medium">
          {editing ? `${skin.name} · ${THEME_LABELS[resolved]}` : '皮肤'}
          {palette.custom && <span className="ml-2 text-xs text-fg-muted">已调色</span>}
        </span>
        <button
          type="button" onClick={() => { setPreviewSkin?.(null); setEditing(!editing); }}
          className="flex items-center gap-1 rounded-md px-1 py-0.5 text-xs text-accent-fg hover:bg-accent-soft"
        >
          {editing ? <><ChevronLeft size={14} />返回皮肤</> : <><Palette size={14} />调色</>}
        </button>
      </div>
      {editing ? <ColorEditor key={resolved} /> : (
        <div
          role="group"
          aria-label="皮肤"
          className="appearance-skins"
          onMouseLeave={() => setPreviewSkin?.(null)}
        >
          {SKINS.map(({ id, name }) => (
            <button
              key={id}
              type="button"
              aria-pressed={id === skin.id}
              className="appearance-tile"
              data-preview={id}
              onMouseEnter={() => setPreviewSkin?.(id)}
              onFocus={() => setPreviewSkin?.(id)}
              onBlur={() => setPreviewSkin?.(null)}
              onClick={() => update({ skin: id })}
            >
              <ThemePreview id={id} mode={resolved} />
              {id === skin.id && <Check aria-hidden size={15} strokeWidth={3} />}
              {name}
            </button>
          ))}
        </div>
      )}
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3">
        <span>模型标签</span>
        <SegmentedControl
          ariaLabel="模型标签" options={MODEL_STYLES} value={appearance.modelStyle}
          onChange={modelStyle => update({ modelStyle })}
        />
      </div>
    </>
  );
};

const ThemeMenu = ({ placement = 'bottom' }) => {
  const { preference, system, appearance } = useTheme();
  const [open, setOpen] = useState(false);
  const triggerRef = useRef(null);
  const panelRef = useRef(null);
  const menuId = useId();
  const position = useAnchoredPanel({ open, setOpen, triggerRef, panelRef, maxWidth: MENU_WIDTH, placement });
  const visible = open && !!position;

  // 浮层定位完成后聚焦当前明暗选项，滚动和换肤时保留用户所在的控件。
  useLayoutEffect(() => {
    if (visible) panelRef.current.querySelector('[role="radio"][aria-checked="true"]')?.focus({ preventScroll: true });
  }, [visible]);

  const current = THEME_OPTIONS.find((option) => option.value === preference) || THEME_OPTIONS[0];
  const CurrentIcon = current.icon;
  const summary = preference === 'system' ? `跟随系统（当前${THEME_LABELS[system]}）` : current.label;

  const title = `主题：${summary} · ${findSkin(appearance.skin).name}`;
  const close = () => {
    setOpen(false);
    triggerRef.current?.focus();
  };

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={menuId}
        aria-label={title}
        title={title}
        onClick={() => setOpen((value) => !value)}
        className={`grid h-7 w-7 shrink-0 place-items-center rounded-md transition-colors hover:text-fg hover:bg-sidebar-sel ${open ? 'text-fg bg-sidebar-sel' : 'text-fg-muted'}`}
      >
        <CurrentIcon size={15} strokeWidth={1.75} />
      </button>

      {visible && createPortal(
        <div
          ref={panelRef}
          id={menuId}
          role="dialog"
          aria-label="外观"
          style={position}
          className={`appearance-panel fixed z-50 overflow-y-auto rounded-xl border border-line bg-surface p-4 text-[13px] text-fg shadow-xl ring-1 ring-hairline motion-popover ${placement === 'top' ? 'origin-bottom-left' : 'origin-top-right'}`}
        >
          <AppearancePanel onClose={close} />
        </div>,
        document.body
      )}
    </>
  );
};

export default ThemeMenu;
