import { useEffect, useRef, useState } from 'react';
import {
  Check,
  ChevronDown,
  ChevronRight,
  FileCode2,
  Image as ImageIcon,
  Layers,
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
  ThemeAssetItem,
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
import { cn, formatBytes } from '../../lib/format';
import { Badge, Button, Panel, PanelHeader, SegmentedSwitch, SettingRow, Switch } from '../../components/ui';

export interface AppearanceCardProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
  proMode?: boolean;
  onProModeChange?: (next: boolean) => void;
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
  onOpenWizard,
}: AppearanceCardProps) {
  const { t, locale, setLocale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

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

  const [advancedOpen, setAdvancedOpen] = useState(false);
  // Custom CSS & local theme assets state
  const [cssSaving, setCssSaving] = useState(false);
  const [cssDraft, setCssDraft] = useState('');
  const [cssBaseline, setCssBaseline] = useState('');
  const [cssError, setCssError] = useState<string | null>(null);
  const [hasCustomCss, setHasCustomCss] = useState(false);

  const [assets, setAssets] = useState<ThemeAssetItem[]>([]);
  const [assetsUploading, setAssetsUploading] = useState(false);
  const [deletingAsset, setDeletingAsset] = useState<string | null>(null);
  const [assetError, setAssetError] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [loadedOnce, setLoadedOnce] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const cssDirty = cssDraft !== cssBaseline;

  const [loadAttempt, setLoadAttempt] = useState(0);
  useEffect(() => {
    if (!advancedOpen || loadedOnce) return;
    const controller = new AbortController();
    const { signal } = controller;
    setLoadError(null);
    setCssError(null);
    setAssetError(null);
    void Promise.all([api.themeStatus(signal), api.getCustomCss(signal)])
      .then(([status, cssText]) => {
        if (signal.aborted) return;
        setAssets(status.assets ?? []);
        setHasCustomCss(Boolean(status.has_custom_css));
        setCssDraft(cssText);
        setCssBaseline(cssText);
        setLoadedOnce(true);
      })
      .catch((err) => {
        if (!signal.aborted) setLoadError(err instanceof Error ? err.message : String(err));
      });
    return () => controller.abort();
  }, [advancedOpen, loadedOnce, loadAttempt]);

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
          ? tr('冷调微透 · 银蓝棱镜', 'Cool Frost · Prism')
          : tr('深灰底色 · 柔和微光', 'Dark slate · Soft glow'),
    },
    {
      id: 'arctic',
      label: t('appearance.preset.arctic'),
      sub:
        effectiveTheme === 'light'
          ? tr('冰川青雾 · 清透玻璃', 'Glacial Mist · Clear')
          : tr('深海极光 · 青蓝光晕', 'Ocean Aurora · Glow'),
    },
    {
      id: 'graphite',
      label: t('appearance.preset.graphite'),
      sub: tr('纯粹中性 · 低反光', 'Pure Neutral · Matte'),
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
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<Palette className="h-4 w-4" />}
          title={t('appearance.title')}
          actions={
            <Button
              variant="secondary"
              size="sm"
              onClick={onOpenWizard}
            >
              <Sparkles className="h-3.5 w-3.5 text-accent" />
              {tr('配置向导', 'Reopen wizard')}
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
                    className={cn(
                      'relative h-14 w-full rounded-md border bg-canvas p-1.5 flex items-stretch gap-1.5 overflow-hidden',
                      item.id === 'arctic' ? 'border-info-border' : 'border-line',
                    )}
                  >
                    {item.id !== 'graphite' && (
                      <div
                        aria-hidden="true"
                        className="pointer-events-none absolute inset-0"
                        style={{ background: 'radial-gradient(ellipse at top right, var(--ambient-glow-1), transparent 80%)' }}
                      />
                    )}
                    <div
                      className={cn(
                        'relative w-4 rounded-sm border shrink-0',
                        item.id === 'graphite'
                          ? 'bg-sidebar border-line'
                          : item.id === 'arctic'
                            ? 'bg-sidebar border-info-border'
                            : 'bg-glass border-line-subtle',
                      )}
                    />
                    <div
                      className={cn(
                        'relative flex-1 rounded-sm border p-1.5 flex flex-col justify-between',
                        item.id === 'graphite'
                          ? 'bg-raised border-line'
                          : item.id === 'arctic'
                            ? 'bg-glass-strong border-info-border'
                            : 'bg-glass-strong border-line-subtle',
                      )}
                    >
                      <div className="h-1.5 w-8 rounded-full bg-accent" />
                      <div className="flex items-center gap-1">
                        <div
                          className={cn(
                            'h-1.5 w-1.5 rounded-full shrink-0',
                            item.id === 'graphite'
                              ? 'bg-text-faint'
                              : item.id === 'arctic'
                                ? 'bg-info'
                                : 'bg-text-3',
                          )}
                        />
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
                      <div className="text-xs text-text-3">{item.sub}</div>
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

        {/* Pro Mode */}
        <SettingRow
          title={t('settings.proMode.label')}
          description={t('settings.proMode.desc')}
          control={
            <Switch
              checked={proMode}
              onCheckedChange={(checked) => onProModeChange?.(checked)}
              ariaLabel={t('settings.proMode.label')}
            />
          }
        />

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
              size="sm"
              onClick={handleResetAppearance}
              className="text-text-2 hover:text-warn"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t('appearance.advanced.resetDefault')}
            </Button>
          </div>

          {safeTheme && (
            <div className="rounded-lg border border-warn-border bg-warn-soft/50 px-3 py-2 text-xs text-warn">
              {t('banner.safeTheme.title')} — {t('banner.safeTheme.summary')}
            </div>
          )}

          {advancedOpen && !loadedOnce && (
            <div role="status" className="flex items-center justify-between gap-3 text-xs text-text-2">
              {loadError ? (
                <>
                  <span className="break-all text-err">{loadError}</span>
                  <Button size="sm" onClick={() => setLoadAttempt(v => v + 1)}>{t('common.retry')}</Button>
                </>
              ) : t('common.loading')}
            </div>
          )}
          {advancedOpen && loadedOnce && (
            <div className="space-y-4 border-t border-line-subtle pt-3">
              {/* Custom CSS Toggle */}
              <SettingRow
                divider={false}
                className="py-1"
                title={t('appearance.advanced.toggle')}
                description={t('appearance.advanced.cssHint')}
                control={
                  <Switch
                    checked={customCssEnabled}
                    onCheckedChange={setCustomCssEnabled}
                    ariaLabel={t('appearance.advanced.toggle')}
                  />
                }
              />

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
                    size="sm"
                    disabled={cssSaving}
                    onClick={handleInsertTemplate}
                  >
                    {t('appearance.advanced.insertTemplate')}
                  </Button>
                </div>

                  <textarea
                    id="custom-css-editor"
                    disabled={cssSaving}
                    rows={8}
                    value={cssDraft}
                    onChange={(e) => {
                      setCssDraft(e.target.value);
                      if (cssError) setCssError(null);
                    }}
                    placeholder={t('appearance.advanced.cssPlaceholder')}
                    spellCheck={false}
                    className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                  />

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
                      disabled={!cssDirty || cssSaving}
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
                            'rounded-lg overflow-hidden flex flex-col border',
                            isCurrent
                              ? 'border-accent-border bg-selected/35 shadow-card'
                              : 'border-line-subtle bg-raised',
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
                              <div className="text-xs font-mono text-text-3 tabular-nums">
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
    </div>
  );
}
