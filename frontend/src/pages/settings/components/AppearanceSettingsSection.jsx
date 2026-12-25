// ============================================
// 设置页内置「外观与主题」分组
// 与侧边栏左下角 ThemeMenu 双向同步，支持悬停皮肤实时预览。
// ============================================

import { useEffect } from 'react';
import { Check, Monitor, Moon, Sun } from 'lucide-react';
import { FormBlock, FormRow, FormSection } from '@components/desktop/FormSection.jsx';
import SegmentedControl from '@components/desktop/SegmentedControl.jsx';
import ThemePreview from '@components/layout/ThemePreview.jsx';
import { useTheme } from '@contexts/ThemeContext.jsx';
import { findSkin, MODEL_STYLES, SKINS } from '../../../theme/appearance.js';

const MODE_OPTIONS = [
  { value: 'system', label: <span className="inline-flex items-center gap-1"><Monitor size={12} />跟随系统</span> },
  { value: 'light', label: <span className="inline-flex items-center gap-1"><Sun size={12} />浅色</span> },
  { value: 'dark', label: <span className="inline-flex items-center gap-1"><Moon size={12} />深色</span> }
];

const AppearanceSettingsSection = ({ id }) => {
  const { preference, resolved, setPreference, appearance, setAppearance, palette, setPreviewSkin } = useTheme();
  const activeSkin = findSkin(appearance.skin);

  useEffect(() => () => setPreviewSkin?.(null), [setPreviewSkin]);

  return (
    <FormSection
      id={id}
      title="外观与主题"
      description="悬停皮肤磁贴即可实时预览，点击锁定；更精细的自定义调色可在侧边栏左下角外观菜单中进行"
      actions={palette.custom ? <span className="text-xs text-fg-muted">当前已自定义调色</span> : null}
    >
      <FormRow label="明暗模式" description="跟随系统或单独锁定浅色 / 深色外观，自定义调色按明暗分别保存。">
        <SegmentedControl
          ariaLabel="明暗模式"
          options={MODE_OPTIONS}
          value={preference}
          onChange={setPreference}
        />
      </FormRow>

      <FormBlock>
        <div className="mb-2 flex items-center justify-between text-xs text-fg-muted">
          <span className="font-medium text-fg">皮肤预设</span>
          <span>当前：{activeSkin.name}</span>
        </div>
        <div
          role="group"
          aria-label="设置页皮肤预设"
          className="appearance-skins max-w-[420px]"
          onMouseLeave={() => setPreviewSkin?.(null)}
        >
          {SKINS.map(({ id: skinId, name }) => (
            <button
              key={skinId}
              type="button"
              aria-pressed={skinId === activeSkin.id}
              className="appearance-tile"
              data-preview={skinId}
              onMouseEnter={() => setPreviewSkin?.(skinId)}
              onFocus={() => setPreviewSkin?.(skinId)}
              onBlur={() => setPreviewSkin?.(null)}
              onClick={() => setAppearance({ ...appearance, skin: skinId })}
            >
              <ThemePreview id={skinId} mode={resolved} />
              {skinId === activeSkin.id && <Check aria-hidden size={15} strokeWidth={3} />}
              {name}
            </button>
          ))}
        </div>
      </FormBlock>

      <FormRow label="模型标签配色" description="选择保留各模型原版辨识渐变，或融入当前皮肤主色。">
        <SegmentedControl
          ariaLabel="模型标签配色"
          options={MODEL_STYLES}
          value={appearance.modelStyle}
          onChange={(modelStyle) => setAppearance({ ...appearance, modelStyle })}
        />
      </FormRow>
    </FormSection>
  );
};

export default AppearanceSettingsSection;
