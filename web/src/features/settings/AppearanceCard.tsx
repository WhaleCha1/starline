import { useCallback, useEffect, useRef, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import {
  BookOpen,
  Check,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  Image as ImageIcon,
  Layers,
  Loader2,
  Monitor,
  Moon,
  Palette,
  RotateCcw,
  Save,
  Sparkles,
  Sun,
  Trash2,
  Upload,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type {
  AutomationSettingsResponse,
  RuntimeConfigResponse,
  ThemeAssetItem,
  UpdateAutomationSettingsRequest,
} from '../../types';
import {
  usePreferences,
  type AccentColor,
  type DensityMode,
  type Locale,
  type SurfaceMode,
  type ThemeMode,
  type ThemePreset,
} from '../../lib/preferences';
import { cn, DEFAULT_ZASHBOARD_URL, formatBytes, safeHttpUrl } from '../../lib/format';
import { Badge, Button, Panel, PanelHeader, SegmentedSwitch } from '../../components/ui';
import { GuidePage } from './GuidePage';

export interface AppearanceCardProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
  proMode?: boolean;
  onProModeChange?: (next: boolean) => void;
  automation?: AutomationSettingsResponse | null;
  automationBusy?: boolean;
  onUpdateAutomation?: (patch: UpdateAutomationSettingsRequest) => Promise<void>;
  zashboardUrl?: string;
  runtime: RuntimeConfigResponse | null;
  onOpenWizard: () => void;
}

const MAX_ASSET_BYTES = 4 * 1024 * 1024;
const ALLOWED_ASSET_EXT_RE = /\.(png|jpe?g|webp|svg)$/i;

const CSS_TEMPLATE = `/* Starline semantic token overrides */
:root {
  /* Example: tune glass blur / surface radius */
  --p-radius-lg: 14px;
}

[data-theme="dark"] {
  /* Example: softer ambient glow */
  --accent-hero-sheen: var(--accent-glow);
}
`;

function fileToBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const result = typeof reader.result === 'string' ? reader.result : '';
      const comma = result.indexOf(',');
      resolve(comma >= 0 ? result.slice(comma + 1) : result);
    };
    reader.onerror = () => reject(reader.error ?? new Error('Failed to read file'));
    reader.readAsDataURL(file);
  });
}

export function AppearanceCard({
  theme,
  density,
  onThemeChange,
  onDensityChange,
  proMode = false,
  onProModeChange,
  automation = null,
  automationBusy = false,
  onUpdateAutomation,
  zashboardUrl = DEFAULT_ZASHBOARD_URL,
  runtime,
  onOpenWizard,
}: AppearanceCardProps) {
  const { t, locale, setLocale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);
  const safeZashboardUrl = safeHttpUrl(zashboardUrl);

  const {
    effectiveTheme,
    surface,
    preset,
    accent,
    customCssEnabled,
    customBgAsset,
    safeTheme,
    setSurface,
    setPreset,
    setAccent,
    setCustomCssEnabled,
    setCustomBgAsset,
    bumpCustomCssVersion,
    resetAppearance,
  } = usePreferences();

  const launchAtLogin = Boolean(automation?.launch_at_login);
  const launchAtLoginSupported = automation?.launch_at_login_supported !== false;

  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [guideOpen, setGuideOpen] = useState(
    () => typeof window !== 'undefined' && window.location.hash === '#guide',
  );

  // Custom CSS & local theme assets state
  const [cssLoading, setCssLoading] = useState(false);
  const [cssSaving, setCssSaving] = useState(false);
  const [cssDraft, setCssDraft] = useState('');
  const [cssBaseline, setCssBaseline] = useState('');
  const [cssError, setCssError] = useState<string | null>(null);
  const [hasCustomCss, setHasCustomCss] = useState(false);

  const [assets, setAssets] = useState<ThemeAssetItem[]>([]);
  const [assetsUploading, setAssetsUploading] = useState(false);
  const [deletingAsset, setDeletingAsset] = useState<string | null>(null);
  const [assetError, setAssetError] = useState<string | null>(null);
  const [loadedOnce, setLoadedOnce] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const cssDirty = cssDraft !== cssBaseline;

  const loadThemeWorkspace = useCallback(async () => {
    setCssLoading(true);
    setCssError(null);
    setAssetError(null);
    try {
      const [statusRes, cssText] = await Promise.all([
        api.themeStatus(),
        api.getCustomCss().catch(() => ''),
      ]);
      setAssets(statusRes.assets ?? []);
      setHasCustomCss(Boolean(statusRes.has_custom_css));
      setCssDraft(cssText);
      setCssBaseline(cssText);
      setLoadedOnce(true);
    } catch (err) {
      setAssetError(err instanceof Error ? err.message : String(err));
    } finally {
      setCssLoading(false);
    }
  }, []);

  useEffect(() => {
    if (advancedOpen && !loadedOnce) {
      void loadThemeWorkspace();
    }
  }, [advancedOpen, loadedOnce, loadThemeWorkspace]);

  useEffect(() => {
    const onHashChange = () => {
      if (window.location.hash === '#guide') {
        setGuideOpen(true);
      }
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  const handleSaveCss = async () => {
    setCssSaving(true);
    setCssError(null);
    try {
      await api.saveCustomCss(cssDraft);
      setCssBaseline(cssDraft);
      setHasCustomCss(cssDraft.trim().length > 0);
      if (cssDraft.trim().length > 0 && !customCssEnabled) {
        setCustomCssEnabled(true);
      }
      bumpCustomCssVersion();
      toast.success(t('appearance.advanced.cssSaved'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setCssError(msg);
      toast.error(msg, { duration: 8000 });
    } finally {
      setCssSaving(false);
    }
  };

  const handleClearCss = async () => {
    setCssSaving(true);
    setCssError(null);
    try {
      await api.deleteCustomCss();
      setCssDraft('');
      setCssBaseline('');
      setHasCustomCss(false);
      bumpCustomCssVersion();
      toast.success(t('appearance.advanced.cssCleared'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setCssError(msg);
      toast.error(msg, { duration: 8000 });
    } finally {
      setCssSaving(false);
    }
  };

  const handleInsertTemplate = () => {
    setCssDraft((prev) => (prev.trim() ? `${prev.trimEnd()}\n\n${CSS_TEMPLATE}` : CSS_TEMPLATE));
    setCssError(null);
  };

  const handleUploadAsset = async (file: File | null) => {
    if (!file) return;
    setAssetError(null);
    if (!ALLOWED_ASSET_EXT_RE.test(file.name)) {
      setAssetError(
        tr(
          '仅支持 .png / .jpg / .jpeg / .webp / .svg 格式图片',
          'Only .png, .jpg, .jpeg, .webp, or .svg images are supported',
        ),
      );
      if (fileInputRef.current) fileInputRef.current.value = '';
      return;
    }
    if (file.size > MAX_ASSET_BYTES) {
      setAssetError(t('appearance.assets.tooLarge'));
      if (fileInputRef.current) fileInputRef.current.value = '';
      return;
    }
    setAssetsUploading(true);
    try {
      const base64 = await fileToBase64(file);
      const uploaded = await api.uploadThemeAsset(file.name, base64);
      setAssets((prev) => {
        const filtered = prev.filter((item) => item.name !== uploaded.name);
        return [uploaded, ...filtered];
      });
      toast.success(t('appearance.assets.uploaded', { name: uploaded.name }));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setAssetError(msg);
      toast.error(msg, { duration: 8000 });
    } finally {
      setAssetsUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleDeleteAsset = async (name: string) => {
    setDeletingAsset(name);
    setAssetError(null);
    try {
      await api.deleteThemeAsset(name);
      setAssets((prev) => prev.filter((item) => item.name !== name));
      if (customBgAsset === name) {
        setCustomBgAsset('');
      }
      toast.success(t('appearance.assets.deleted', { name }));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setAssetError(msg);
      toast.error(msg, { duration: 8000 });
    } finally {
      setDeletingAsset(null);
    }
  };

  const handleResetAppearance = () => {
    resetAppearance();
    setCssError(null);
    setAssetError(null);
    toast.success(t('toast.appearanceReset'));
  };

  const presetOptions: ReadonlyArray<{
    id: ThemePreset;
    label: string;
    sub: string;
  }> = [
    {
      id: 'obsidian',
      label: t('appearance.preset.obsidian'),
      sub:
        effectiveTheme === 'light'
          ? tr('冰川白琉璃 · 方案 B', 'Frost Crystal · Light B')
          : tr('暗夜光学棱镜 · 方案 C', 'Smoked Prism · Dark C'),
    },
    {
      id: 'arctic',
      label:
        effectiveTheme === 'light'
          ? t('appearance.preset.arctic')
          : tr('极光深海', 'Aurora Deep'),
      sub:
        effectiveTheme === 'light'
          ? tr('极地清透 · 冰晶蓝', 'Polar Frost · Glacial')
          : tr('深海极光 · 方案 A', 'Liquid Aurora · Dark A'),
    },
    {
      id: 'graphite',
      label: t('appearance.preset.graphite'),
      sub: tr('极简中性石墨', 'Neutral Graphite'),
    },
  ];

  const accentOptions: ReadonlyArray<{ id: AccentColor; label: string }> = [
    { id: 'starlight', label: t('appearance.accent.starlight') },
    { id: 'teal', label: t('appearance.accent.teal') },
    { id: 'violet', label: t('appearance.accent.violet') },
    { id: 'amber', label: t('appearance.accent.amber') },
  ];

  return (
    <div id="appearance" className="space-y-4 scroll-mt-16">
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Palette className="h-4 w-4" />}
          title={t('appearance.title')}
          subtitle={t('appearance.subtitle')}
          actions={
            <Button
              variant="secondary"
              size="xs"
              onClick={onOpenWizard}
              className="h-7 px-2.5 text-xs"
            >
              <Sparkles className="h-3 w-3 text-accent" />
              {tr('重开首次向导', 'Reopen wizard')}
            </Button>
          }
        />

        {/* Language */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-sm font-medium text-text">{t('appearance.language')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">{t('appearance.languageDesc')}</p>
          </div>
          <SegmentedSwitch<Locale>
            value={locale}
            onChange={setLocale}
            ariaLabel={t('appearance.language')}
            options={[
              { value: 'zh-CN', label: t('appearance.lang.zh') },
              { value: 'en-US', label: t('appearance.lang.en') },
            ]}
          />
        </div>

        {/* Theme Mode */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="text-sm font-medium text-text">{t('appearance.theme')}</div>
          <SegmentedSwitch<ThemeMode>
            value={theme}
            onChange={onThemeChange}
            ariaLabel={t('appearance.theme')}
            options={[
              {
                value: 'dark',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Moon className="h-3.5 w-3.5" />
                    {t('appearance.theme.dark')}
                  </span>
                ),
              },
              {
                value: 'light',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Sun className="h-3.5 w-3.5" />
                    {t('appearance.theme.light')}
                  </span>
                ),
              },
              {
                value: 'system',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Monitor className="h-3.5 w-3.5" />
                    {t('appearance.theme.system')}
                  </span>
                ),
              },
            ]}
          />
        </div>

        {/* Surface Material */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <Layers className="h-3.5 w-3.5 text-text-3 shrink-0" />
              <span className="text-sm font-medium text-text">{t('appearance.surface')}</span>
            </div>
            <p className="text-xs text-text-3 max-w-[68ch]">{t('appearance.surfaceDesc')}</p>
          </div>
          <SegmentedSwitch<SurfaceMode>
            value={surface}
            onChange={setSurface}
            ariaLabel={t('appearance.surface')}
            options={[
              { value: 'glass', label: t('appearance.surface.glass') },
              { value: 'solid', label: t('appearance.surface.solid') },
            ]}
          />
        </div>

        {/* Theme Presets */}
        <div className="space-y-2.5 py-2 border-t border-line-subtle">
          <div className="text-sm font-medium text-text">{t('appearance.preset')}</div>
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
            {presetOptions.map((item) => {
              const selected = preset === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => setPreset(item.id)}
                  className={cn(
                    'group flex flex-col gap-2 rounded-lg p-2.5 text-left transition-all cursor-pointer',
                    selected
                      ? 'border border-accent-border bg-selected/65 shadow-card'
                      : 'starline-glass-trough hover:border-line-strong hover:bg-hover/30',
                  )}
                >
                  {/* Visual Swatch Card driven purely by semantic CSS tokens */}
                  <div
                    data-theme={effectiveTheme}
                    data-preset={item.id}
                    data-accent={accent}
                    style={{
                      backgroundImage:
                        item.id === 'obsidian'
                          ? 'linear-gradient(128deg, transparent 26%, var(--prism-beam-halo) 44%, var(--prism-beam-core) 56%, var(--prism-beam-halo) 66%, transparent 80%)'
                          : item.id === 'arctic'
                            ? 'radial-gradient(110% 100% at 88% 8%, var(--ambient-glow-1), transparent 62%), radial-gradient(95% 95% at 14% 96%, var(--ambient-glow-2), transparent 65%), linear-gradient(135deg, var(--prism-beam-halo), var(--prism-beam-accent))'
                            : 'none',
                    }}
                    className="relative h-14 w-full rounded-md border border-line bg-canvas p-1.5 flex items-stretch gap-1.5 overflow-hidden"
                  >
                    {item.id !== 'graphite' && (
                      <div
                        aria-hidden="true"
                        style={{
                          background:
                            'linear-gradient(90deg, transparent 0%, var(--glass-glint-soft) 36%, var(--glass-glint-peak) 64%, transparent 100%)',
                        }}
                        className="pointer-events-none absolute top-0 left-2 right-2 h-px"
                      />
                    )}
                    <div className="w-4 rounded-sm bg-glass border border-line-subtle shrink-0" />
                    <div
                      className={cn(
                        'flex-1 rounded-sm border border-line-subtle p-1.5 flex flex-col justify-between',
                        item.id === 'graphite' ? 'bg-raised' : 'bg-glass-strong',
                      )}
                    >
                      <div className="h-1.5 w-8 rounded-full bg-accent" />
                      <div className="flex gap-1">
                        <div className="h-1 w-5 rounded-full bg-text-faint" />
                        <div className="h-1 w-3 rounded-full bg-line-strong" />
                      </div>
                    </div>
                  </div>
                  <div className="flex items-center justify-between gap-2 min-w-0">
                    <div className="min-w-0">
                      <div className="text-xs font-semibold text-text cjk-truncate">
                        {item.label}
                      </div>
                      <div className="text-micro font-mono text-text-3">{item.sub}</div>
                    </div>
                    {selected && (
                      <span className="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-accent text-on-accent">
                        <Check className="h-2.5 w-2.5" />
                      </span>
                    )}
                  </div>
                </button>
              );
            })}
          </div>
        </div>

        {/* Accent Color Swatches */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="text-sm font-medium text-text">{t('appearance.accent')}</div>
          <div className="flex flex-wrap items-center gap-2" role="group" aria-label={t('appearance.accent')}>
            {accentOptions.map((item) => {
              const selected = accent === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => setAccent(item.id)}
                  className={cn(
                    'inline-flex h-8 items-center gap-2 rounded-full px-3 text-xs font-medium transition-colors cursor-pointer',
                    selected
                      ? 'border border-accent-border bg-selected/80 text-text shadow-card'
                      : 'starline-glass-trough text-text-2 hover:text-text',
                  )}
                >
                  <span
                    data-theme={effectiveTheme}
                    data-accent={item.id}
                    aria-hidden="true"
                    className="h-3 w-3 rounded-full bg-accent border border-line-strong shrink-0"
                  />
                  <span>{item.label}</span>
                </button>
              );
            })}
          </div>
        </div>

        {/* Density */}
        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="text-sm font-medium text-text">{t('appearance.density')}</div>
          <SegmentedSwitch<DensityMode>
            value={density}
            onChange={onDensityChange}
            ariaLabel={t('appearance.density')}
            options={[
              { value: 'comfortable', label: t('appearance.density.comfortable') },
              { value: 'compact', label: t('appearance.density.compact') },
            ]}
          />
        </div>

        {/* Launch at Login */}
        <div className="flex items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-sm font-medium text-text">
              {tr('开机静默自启', 'Launch at login')}
            </div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {launchAtLoginSupported
                ? tr(
                    '登录系统后静默启动至托盘，无需管理员权限。',
                    'Starts minimized to the system tray on login without elevation.',
                  )
                : tr(
                    '当前平台不支持开机自启设置。',
                    'Launch at login is not supported on this platform.',
                  )}
            </p>
          </div>
          <Switch.Root
            checked={launchAtLogin}
            disabled={!launchAtLoginSupported || !onUpdateAutomation || automationBusy}
            onCheckedChange={(checked) => {
              if (onUpdateAutomation) void onUpdateAutomation({ launch_at_login: checked });
            }}
            aria-label={tr('开机静默自启', 'Launch at login')}
            className={cn(
              'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
              launchAtLoginSupported && onUpdateAutomation && !automationBusy
                ? 'cursor-pointer'
                : 'cursor-not-allowed opacity-50',
              launchAtLogin
                ? 'bg-accent border-accent-border'
                : 'bg-hover/35 border-line-strong',
            )}
          >
            <Switch.Thumb
              className={cn(
                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                launchAtLogin ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
              )}
            />
          </Switch.Root>
        </div>

        {/* Pro Mode */}
        <div className="flex items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-sm font-medium text-text">{t('settings.proMode.label')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">{t('settings.proMode.desc')}</p>
          </div>
          <Switch.Root
            checked={proMode}
            onCheckedChange={(checked) => onProModeChange?.(checked)}
            aria-label={t('settings.proMode.label')}
            className={cn(
              'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
              proMode
                ? 'bg-accent border-accent-border'
                : 'bg-hover/35 border-line-strong',
            )}
          >
            <Switch.Thumb
              className={cn(
                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                proMode ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
              )}
            />
          </Switch.Root>
        </div>

        {/* Collapsible Advanced Custom CSS & Assets */}
        <div className="border-t border-line-subtle pt-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <button
              type="button"
              aria-expanded={advancedOpen}
              onClick={() => setAdvancedOpen((v) => !v)}
              className="inline-flex items-center gap-1.5 text-sm font-medium text-text hover:text-accent transition-colors cursor-pointer"
            >
              {advancedOpen ? (
                <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
              ) : (
                <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
              )}
              <FileCode2 className="h-4 w-4 text-accent shrink-0" />
              <span>{t('appearance.advanced.title')}</span>
              {(hasCustomCss || customBgAsset) && (
                <Badge tone="accent" size="xs">
                  {tr('已配置', 'Active')}
                </Badge>
              )}
            </button>

            <Button
              variant="ghost"
              size="xs"
              onClick={handleResetAppearance}
              className="h-7 px-2.5 text-xs text-text-2 hover:text-warn"
            >
              <RotateCcw className="h-3 w-3" />
              {t('appearance.advanced.resetDefault')}
            </Button>
          </div>

          {safeTheme && (
            <div className="rounded-lg border border-warn-border bg-warn-soft/50 px-3 py-2 text-xs text-warn">
              {t('banner.safeTheme.title')} — {t('banner.safeTheme.summary')}
            </div>
          )}

          {advancedOpen && (
            <div className="space-y-4 rounded-lg starline-glass-trough p-4">
              {/* Custom CSS Toggle */}
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="space-y-0.5 min-w-0 flex-1">
                  <div className="text-xs font-semibold text-text">
                    {t('appearance.advanced.toggle')}
                  </div>
                  <p className="text-xs text-text-3 max-w-[68ch]">
                    {t('appearance.advanced.cssHint')}
                  </p>
                </div>
                <Switch.Root
                  checked={customCssEnabled}
                  onCheckedChange={setCustomCssEnabled}
                  aria-label={t('appearance.advanced.toggle')}
                  className={cn(
                    'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                    customCssEnabled
                      ? 'bg-accent border-accent-border'
                      : 'bg-hover/35 border-line-strong',
                  )}
                >
                  <Switch.Thumb
                    className={cn(
                      'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                      customCssEnabled
                        ? 'translate-x-[18px] bg-on-accent'
                        : 'translate-x-[2px] bg-text-3',
                    )}
                  />
                </Switch.Root>
              </div>

              {/* custom.css Editor */}
              <div className="space-y-2 border-t border-line-subtle pt-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label
                    htmlFor="custom-css-editor"
                    className="text-xs font-medium text-text-2 font-mono"
                  >
                    {t('appearance.advanced.cssLabel')}
                  </label>
                  <Button
                    variant="secondary"
                    size="xs"
                    disabled={cssLoading || cssSaving}
                    onClick={handleInsertTemplate}
                    className="h-7 px-2.5 text-xs"
                  >
                    {t('appearance.advanced.insertTemplate')}
                  </Button>
                </div>

                {cssLoading ? (
                  <div className="flex items-center gap-2 py-6 text-xs text-text-3 justify-center">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    {t('common.loading')}
                  </div>
                ) : (
                  <textarea
                    id="custom-css-editor"
                    rows={8}
                    value={cssDraft}
                    onChange={(e) => {
                      setCssDraft(e.target.value);
                      if (cssError) setCssError(null);
                    }}
                    placeholder={t('appearance.advanced.cssPlaceholder')}
                    spellCheck={false}
                    className="w-full rounded-lg starline-glass-trough p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                  />
                )}

                {cssError && (
                  <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                    {cssError}
                  </div>
                )}

                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs text-text-3">
                    {cssDirty
                      ? t('common.unsavedChanges')
                      : hasCustomCss
                        ? tr('已加载自定义样式', 'Custom stylesheet saved')
                        : tr('当前使用内置默认样式', 'Using built-in default styles')}
                  </span>
                  <div className="flex items-center gap-2">
                    {cssDirty && (
                      <Button
                        variant="ghost"
                        size="xs"
                        disabled={cssSaving}
                        onClick={() => {
                          setCssDraft(cssBaseline);
                          setCssError(null);
                        }}
                      >
                        {t('common.discard')}
                      </Button>
                    )}
                    <Button
                      variant="secondary"
                      size="xs"
                      disabled={cssSaving || (!hasCustomCss && !cssDraft.trim())}
                      onClick={() => void handleClearCss()}
                    >
                      {t('appearance.advanced.clearCss')}
                    </Button>
                    <Button
                      variant="primary"
                      size="xs"
                      loading={cssSaving}
                      disabled={cssLoading || (!cssDirty && hasCustomCss)}
                      onClick={() => void handleSaveCss()}
                    >
                      <Save className="h-3 w-3" />
                      {t('appearance.advanced.saveCss')}
                    </Button>
                  </div>
                </div>
              </div>

              {/* Local Asset Library */}
              <div className="space-y-3 border-t border-line-subtle pt-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="space-y-0.5 min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-text">
                      <ImageIcon className="h-3.5 w-3.5 text-accent shrink-0" />
                      <span>{t('appearance.assets.title')}</span>
                    </div>
                    <p className="text-xs text-text-3 max-w-[68ch]">
                      {t('appearance.assets.hint')}
                    </p>
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    {customBgAsset && (
                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => {
                          setCustomBgAsset('');
                          toast.success(t('appearance.assets.bgCleared'));
                        }}
                      >
                        {t('appearance.assets.clearBg')}
                      </Button>
                    )}
                    <Button
                      variant="secondary"
                      size="xs"
                      loading={assetsUploading}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      <Upload className="h-3 w-3" />
                      {assetsUploading
                        ? t('appearance.assets.uploading')
                        : t('appearance.assets.upload')}
                    </Button>
                    <input
                      ref={fileInputRef}
                      type="file"
                      accept=".png,.jpg,.jpeg,.webp,.svg"
                      className="hidden"
                      onChange={(e) => void handleUploadAsset(e.target.files?.[0] ?? null)}
                    />
                  </div>
                </div>

                {assetError && (
                  <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                    {assetError}
                  </div>
                )}

                {assets.length === 0 ? (
                  <div className="rounded-lg border border-dashed border-line bg-hover/15 px-3 py-5 text-center text-xs text-text-faint">
                    {t('appearance.assets.empty')}
                  </div>
                ) : (
                  <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
                    {assets.map((asset) => {
                      const isCurrent = customBgAsset === asset.name;
                      return (
                        <div
                          key={asset.name}
                          className={cn(
                            'rounded-lg overflow-hidden flex flex-col',
                            isCurrent
                              ? 'border border-accent-border bg-selected/35 shadow-card'
                              : 'starline-glass-trough',
                          )}
                        >
                          <div className="relative h-24 w-full bg-hover/20 overflow-hidden">
                            <img
                              src={asset.url}
                              alt={asset.name}
                              loading="lazy"
                              className="h-full w-full object-cover"
                            />
                            {isCurrent && (
                              <span className="absolute top-1.5 right-1.5">
                                <Badge tone="accent" size="xs">
                                  {t('appearance.assets.currentBg')}
                                </Badge>
                              </span>
                            )}
                          </div>
                          <div className="p-2 space-y-2 flex-1 flex flex-col">
                            <div className="min-w-0">
                              <div
                                className="text-xs font-mono text-text cjk-truncate"
                                title={asset.name}
                              >
                                {asset.name}
                              </div>
                              <div className="text-micro font-mono text-text-3 tabular-nums">
                                {formatBytes(asset.size)}
                              </div>
                            </div>
                            <div className="mt-auto flex items-center justify-between gap-1.5">
                              {isCurrent ? (
                                <Button
                                  variant="secondary"
                                  size="xs"
                                  onClick={() => {
                                    setCustomBgAsset('');
                                    toast.success(t('appearance.assets.bgCleared'));
                                  }}
                                  className="flex-1"
                                >
                                  {t('appearance.assets.clearBg')}
                                </Button>
                              ) : (
                                <Button
                                  variant="primary"
                                  size="xs"
                                  onClick={() => {
                                    setCustomBgAsset(asset.name);
                                    toast.success(
                                      t('appearance.assets.bgApplied', { name: asset.name }),
                                    );
                                  }}
                                  className="flex-1"
                                >
                                  {t('appearance.assets.setBg')}
                                </Button>
                              )}
                              <Button
                                variant="ghost"
                                size="xs"
                                loading={deletingAsset === asset.name}
                                aria-label={`${t('appearance.assets.delete')} ${asset.name}`}
                                onClick={() => void handleDeleteAsset(asset.name)}
                                className="text-text-3 hover:text-err px-1.5"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      </Panel>

      {safeZashboardUrl && (
        <Panel padding="md" className="h-auto space-y-3">
          <PanelHeader
            icon={<ExternalLink className="h-4 w-4" />}
            title={tr('高级工具与外链', 'External tools')}
          />
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3 text-xs">
            <div className="font-medium text-text">
              {tr('Zashboard 外部控制台', 'Zashboard external console')}
            </div>
            <a
              href={safeZashboardUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-1.5 h-8 rounded-md starline-glass-trough px-3 text-xs font-medium text-text-2 hover:text-text transition-colors"
            >
              <span>{tr('打开 Zashboard', 'Open Zashboard')}</span>
              <ExternalLink className="h-3.5 w-3.5 text-text-3" />
            </a>
          </div>
        </Panel>
      )}

      <Panel id="guide" padding="md" className="h-auto space-y-3">
        <button
          type="button"
          aria-expanded={guideOpen}
          onClick={() => setGuideOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 text-left cursor-pointer"
        >
          <div className="flex items-center gap-2 min-w-0">
            <BookOpen className="h-4 w-4 text-accent shrink-0" />
            <span className="text-sm font-semibold text-text">{t('settings.guide.title')}</span>
          </div>
          {guideOpen ? (
            <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
          ) : (
            <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
          )}
        </button>

        {guideOpen && (
          <div className="border-t border-line-subtle pt-4">
            <GuidePage runtimeConfig={runtime} onReopenOnboarding={onOpenWizard} />
          </div>
        )}
      </Panel>
    </div>
  );
}
