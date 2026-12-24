import { useCallback, useEffect, useState } from 'react';

export type ThemeMode = 'dark' | 'light' | 'system';
export type EffectiveTheme = 'dark' | 'light';
export type DensityMode = 'comfortable' | 'compact';
export type SurfaceMode = 'glass' | 'solid';
export type ThemePreset = 'obsidian' | 'arctic' | 'graphite';
export type AccentColor = 'starlight' | 'teal' | 'violet' | 'amber';
export type Locale = 'zh-CN' | 'en-US';
export type PinnedNodesMap = Record<string, string[]>;

const THEME_KEY = 'starline:theme';
const DENSITY_KEY = 'starline:density';
const SIDEBAR_KEY = 'starline:sidebar-collapsed';
const SURFACE_KEY = 'starline:surface';
const PRESET_KEY = 'starline:preset';
const ACCENT_KEY = 'starline:accent';
const LOCALE_KEY = 'starline:locale';
const CUSTOM_CSS_KEY = 'starline:custom-css-enabled';
const CUSTOM_BG_KEY = 'starline:custom-bg-asset';
const PINNED_NODES_KEY = 'starline:pinned-nodes';

const ALLOWED_THEMES = ['dark', 'light', 'system'] as const;
const ALLOWED_DENSITIES = ['comfortable', 'compact'] as const;
const ALLOWED_SURFACES = ['glass', 'solid'] as const;
const ALLOWED_PRESETS = ['obsidian', 'arctic', 'graphite'] as const;
const ALLOWED_ACCENTS = ['starlight', 'teal', 'violet', 'amber'] as const;
const ALLOWED_LOCALES = ['zh-CN', 'en-US'] as const;

function readStorage<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  if (typeof window === 'undefined') return fallback;
  try {
    const v = window.localStorage.getItem(key) as T | null;
    if (v && allowed.includes(v)) return v;
  } catch {
    // ignore storage access errors
  }
  return fallback;
}

function readRawStorage(key: string): string {
  if (typeof window === 'undefined') return '';
  try {
    return window.localStorage.getItem(key) ?? '';
  } catch {
    return '';
  }
}

function readBoolStorage(key: string, fallback: boolean): boolean {
  if (typeof window === 'undefined') return fallback;
  try {
    const v = window.localStorage.getItem(key);
    if (v === '1' || v === 'true') return true;
    if (v === '0' || v === 'false') return false;
  } catch {
    // ignore
  }
  return fallback;
}

function readPinnedNodes(): PinnedNodesMap {
  if (typeof window === 'undefined') return {};
  try {
    const raw = window.localStorage.getItem(PINNED_NODES_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
    const out: PinnedNodesMap = {};
    for (const [group, list] of Object.entries(parsed)) {
      if (Array.isArray(list)) {
        out[group] = list.filter((x): x is string => typeof x === 'string' && x.length > 0);
      }
    }
    return out;
  } catch {
    return {};
  }
}

function writeStorage(key: string, value: string): void {
  if (typeof window === 'undefined') return;
  try {
    window.localStorage.setItem(key, value);
  } catch {
    // ignore
  }
}

export function isSafeThemeMode(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    const params = new URLSearchParams(window.location.search);
    return params.get('safe-theme') === '1';
  } catch {
    return false;
  }
}

export function resolveEffectiveTheme(mode: ThemeMode): EffectiveTheme {
  if (mode === 'dark' || mode === 'light') return mode;
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return 'dark';
  }
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

export function applyTheme(theme: ThemeMode): EffectiveTheme {
  const effective = resolveEffectiveTheme(theme);
  const root = document.documentElement;
  root.dataset.theme = effective;
  root.classList.toggle('dark', effective === 'dark');
  return effective;
}

export function applyDensity(density: DensityMode): void {
  document.documentElement.dataset.density = density;
}

export function applySurface(surface: SurfaceMode): void {
  document.documentElement.dataset.surface = surface;
}

export function applyPreset(preset: ThemePreset): void {
  document.documentElement.dataset.preset = preset;
}

export function applyAccent(accent: AccentColor): void {
  document.documentElement.dataset.accent = accent;
}

export function applyLocale(locale: Locale): void {
  document.documentElement.lang = locale;
}

export function applyCustomBg(assetName: string): void {
  const root = document.documentElement;
  const trimmed = assetName.trim();
  const safe = isSafeThemeMode();
  if (!trimmed || safe || /[\\/'")(\s]/.test(trimmed)) {
    root.style.removeProperty('--starline-custom-bg');
    delete root.dataset.hasCustomBg;
    return;
  }
  const url = `/api/theme/assets/${encodeURIComponent(trimmed)}`;
  root.style.setProperty('--starline-custom-bg', `url("${url}")`);
  root.dataset.hasCustomBg = '1';
}

interface StoredPrefsSnapshot {
  theme: ThemeMode;
  density: DensityMode;
  sidebarCollapsed: boolean;
  surface: SurfaceMode;
  preset: ThemePreset;
  accent: AccentColor;
  locale: Locale;
  customCssEnabled: boolean;
  customBgAsset: string;
  customCssVersion: number;
  pinnedNodes: PinnedNodesMap;
}

const listeners = new Set<() => void>();
let snapshot: StoredPrefsSnapshot | null = null;

function getSnapshot(): StoredPrefsSnapshot {
  if (!snapshot) {
    snapshot = {
      theme: readStorage(THEME_KEY, ALLOWED_THEMES, 'dark'),
      density: readStorage(DENSITY_KEY, ALLOWED_DENSITIES, 'comfortable'),
      sidebarCollapsed: readBoolStorage(SIDEBAR_KEY, false),
      surface: readStorage(SURFACE_KEY, ALLOWED_SURFACES, 'glass'),
      preset: readStorage(PRESET_KEY, ALLOWED_PRESETS, 'obsidian'),
      accent: readStorage(ACCENT_KEY, ALLOWED_ACCENTS, 'starlight'),
      locale: readStorage(LOCALE_KEY, ALLOWED_LOCALES, 'zh-CN'),
      customCssEnabled: readBoolStorage(CUSTOM_CSS_KEY, true),
      customBgAsset: readRawStorage(CUSTOM_BG_KEY),
      customCssVersion: 1,
      pinnedNodes: readPinnedNodes(),
    };
  }
  return snapshot;
}

function updateSnapshot(updater: (prev: StoredPrefsSnapshot) => StoredPrefsSnapshot): void {
  snapshot = updater(getSnapshot());
  for (const listener of listeners) {
    listener();
  }
}

export function getStoredLocale(): Locale {
  return getSnapshot().locale;
}

export function setStoredLocale(locale: Locale): void {
  if (!ALLOWED_LOCALES.includes(locale)) return;
  writeStorage(LOCALE_KEY, locale);
  if (typeof document !== 'undefined') applyLocale(locale);
  updateSnapshot((prev) => (prev.locale === locale ? prev : { ...prev, locale }));
}

export interface PreferencesState {
  theme: ThemeMode;
  effectiveTheme: EffectiveTheme;
  density: DensityMode;
  sidebarCollapsed: boolean;
  surface: SurfaceMode;
  preset: ThemePreset;
  accent: AccentColor;
  locale: Locale;
  customCssEnabled: boolean;
  customBgAsset: string;
  customCssVersion: number;
  safeTheme: boolean;
  pinnedNodes: PinnedNodesMap;
  setTheme: (theme: ThemeMode) => void;
  setDensity: (density: DensityMode) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  toggleSidebar: () => void;
  setSurface: (surface: SurfaceMode) => void;
  setPreset: (preset: ThemePreset) => void;
  setAccent: (accent: AccentColor) => void;
  setLocale: (locale: Locale) => void;
  setCustomCssEnabled: (enabled: boolean) => void;
  setCustomBgAsset: (assetName: string) => void;
  bumpCustomCssVersion: () => void;
  togglePinnedNode: (group: string, node: string) => boolean;
  isNodePinned: (group: string, node: string) => boolean;
  resetAppearance: () => void;
}

export function usePreferences(): PreferencesState {
  const [state, setState] = useState<StoredPrefsSnapshot>(() => getSnapshot());
  const [effectiveTheme, setEffectiveTheme] = useState<EffectiveTheme>(() =>
    resolveEffectiveTheme(getSnapshot().theme),
  );
  const [safeTheme] = useState<boolean>(() => isSafeThemeMode());

  useEffect(() => {
    const sync = () => setState(getSnapshot());
    listeners.add(sync);
    return () => {
      listeners.delete(sync);
    };
  }, []);

  useEffect(() => {
    const resolved = applyTheme(state.theme);
    setEffectiveTheme(resolved);
    writeStorage(THEME_KEY, state.theme);

    if (
      state.theme !== 'system' ||
      typeof window === 'undefined' ||
      typeof window.matchMedia !== 'function'
    ) {
      return;
    }

    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => {
      setEffectiveTheme(applyTheme('system'));
    };
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [state.theme]);

  useEffect(() => {
    applyDensity(state.density);
    writeStorage(DENSITY_KEY, state.density);
  }, [state.density]);

  useEffect(() => {
    applySurface(safeTheme ? 'solid' : state.surface);
    writeStorage(SURFACE_KEY, state.surface);
  }, [state.surface, safeTheme]);

  useEffect(() => {
    applyPreset(safeTheme ? 'obsidian' : state.preset);
    writeStorage(PRESET_KEY, state.preset);
  }, [state.preset, safeTheme]);

  useEffect(() => {
    applyAccent(safeTheme ? 'starlight' : state.accent);
    writeStorage(ACCENT_KEY, state.accent);
  }, [state.accent, safeTheme]);

  useEffect(() => {
    applyLocale(state.locale);
    writeStorage(LOCALE_KEY, state.locale);
  }, [state.locale]);

  useEffect(() => {
    writeStorage(SIDEBAR_KEY, state.sidebarCollapsed ? '1' : '0');
  }, [state.sidebarCollapsed]);

  useEffect(() => {
    writeStorage(CUSTOM_CSS_KEY, state.customCssEnabled ? '1' : '0');
  }, [state.customCssEnabled]);

  useEffect(() => {
    applyCustomBg(state.customBgAsset);
    writeStorage(CUSTOM_BG_KEY, state.customBgAsset);
  }, [state.customBgAsset]);

  const setTheme = useCallback((theme: ThemeMode) => {
    updateSnapshot((prev) => ({ ...prev, theme }));
  }, []);

  const setDensity = useCallback((density: DensityMode) => {
    updateSnapshot((prev) => ({ ...prev, density }));
  }, []);

  const setSidebarCollapsed = useCallback((sidebarCollapsed: boolean) => {
    updateSnapshot((prev) => ({ ...prev, sidebarCollapsed }));
  }, []);

  const toggleSidebar = useCallback(() => {
    updateSnapshot((prev) => ({ ...prev, sidebarCollapsed: !prev.sidebarCollapsed }));
  }, []);

  const setSurface = useCallback((surface: SurfaceMode) => {
    updateSnapshot((prev) => ({ ...prev, surface }));
  }, []);

  const setPreset = useCallback((preset: ThemePreset) => {
    updateSnapshot((prev) => ({ ...prev, preset }));
  }, []);

  const setAccent = useCallback((accent: AccentColor) => {
    updateSnapshot((prev) => ({ ...prev, accent }));
  }, []);

  const setLocale = useCallback((locale: Locale) => {
    updateSnapshot((prev) => ({ ...prev, locale }));
  }, []);

  const setCustomCssEnabled = useCallback((customCssEnabled: boolean) => {
    updateSnapshot((prev) => ({ ...prev, customCssEnabled }));
  }, []);

  const setCustomBgAsset = useCallback((customBgAsset: string) => {
    updateSnapshot((prev) => ({ ...prev, customBgAsset }));
  }, []);

  const bumpCustomCssVersion = useCallback(() => {
    updateSnapshot((prev) => ({ ...prev, customCssVersion: prev.customCssVersion + 1 }));
  }, []);

  const togglePinnedNode = useCallback((group: string, node: string): boolean => {
    let added = false;
    updateSnapshot((prev) => {
      const current = prev.pinnedNodes[group] ?? [];
      const exists = current.includes(node);
      const nextList = exists ? current.filter((n) => n !== node) : [node, ...current];
      added = !exists;
      const nextMap: PinnedNodesMap = { ...prev.pinnedNodes };
      if (nextList.length > 0) {
        nextMap[group] = nextList;
      } else {
        delete nextMap[group];
      }
      writeStorage(PINNED_NODES_KEY, JSON.stringify(nextMap));
      return { ...prev, pinnedNodes: nextMap };
    });
    return added;
  }, []);

  const isNodePinned = useCallback(
    (group: string, node: string): boolean => {
      return (state.pinnedNodes[group] ?? []).includes(node);
    },
    [state.pinnedNodes],
  );

  const resetAppearance = useCallback(() => {
    updateSnapshot((prev) => ({
      ...prev,
      theme: 'dark',
      density: 'comfortable',
      surface: 'glass',
      preset: 'obsidian',
      accent: 'starlight',
      customCssEnabled: false,
      customBgAsset: '',
      customCssVersion: prev.customCssVersion + 1,
    }));
  }, []);

  return {
    theme: state.theme,
    effectiveTheme,
    density: state.density,
    sidebarCollapsed: state.sidebarCollapsed,
    surface: state.surface,
    preset: state.preset,
    accent: state.accent,
    locale: state.locale,
    customCssEnabled: state.customCssEnabled,
    customBgAsset: state.customBgAsset,
    customCssVersion: state.customCssVersion,
    safeTheme,
    pinnedNodes: state.pinnedNodes,
    setTheme,
    setDensity,
    setSidebarCollapsed,
    toggleSidebar,
    setSurface,
    setPreset,
    setAccent,
    setLocale,
    setCustomCssEnabled,
    setCustomBgAsset,
    bumpCustomCssVersion,
    togglePinnedNode,
    isNodePinned,
    resetAppearance,
  };
}
