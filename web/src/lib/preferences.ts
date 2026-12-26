import { useCallback, useSyncExternalStore } from 'react';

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
const UNSAFE_OBJECT_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

const MANAGED_STORAGE_KEYS = new Set([
  THEME_KEY,
  DENSITY_KEY,
  SIDEBAR_KEY,
  SURFACE_KEY,
  PRESET_KEY,
  ACCENT_KEY,
  LOCALE_KEY,
  CUSTOM_CSS_KEY,
  CUSTOM_BG_KEY,
  PINNED_NODES_KEY,
]);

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

export function readPinnedNodes(): PinnedNodesMap {
  const out = Object.create(null) as PinnedNodesMap;
  if (typeof window === 'undefined') return out;
  try {
    const raw = window.localStorage.getItem(PINNED_NODES_KEY);
    if (!raw) return out;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return out;
    for (const [group, list] of Object.entries(parsed)) {
      if (UNSAFE_OBJECT_KEYS.has(group)) continue;
      if (Array.isArray(list)) {
        out[group] = list.filter((x): x is string => typeof x === 'string' && x.length > 0);
      }
    }
    return out;
  } catch {
    return out;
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
  if (typeof document !== 'undefined') {
    const root = document.documentElement;
    root.dataset.theme = effective;
    root.classList.toggle('dark', effective === 'dark');
  }
  return effective;
}

export function applyDensity(density: DensityMode): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.density = density;
  }
}

export function applySurface(surface: SurfaceMode): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.surface = surface;
  }
}

export function applyPreset(preset: ThemePreset): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.preset = preset;
  }
}

export function applyAccent(accent: AccentColor): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.accent = accent;
  }
}

export function applyLocale(locale: Locale): void {
  if (typeof document !== 'undefined') {
    document.documentElement.lang = locale;
  }
}

export function applyCustomBg(assetName: string): void {
  if (typeof document === 'undefined') return;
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
}

const SERVER_SNAPSHOT: StoredPrefsSnapshot = {
  theme: 'dark',
  effectiveTheme: 'dark',
  density: 'comfortable',
  sidebarCollapsed: false,
  surface: 'glass',
  preset: 'obsidian',
  accent: 'starlight',
  locale: 'zh-CN',
  customCssEnabled: true,
  customBgAsset: '',
  customCssVersion: 1,
  safeTheme: false,
  pinnedNodes: Object.create(null) as PinnedNodesMap,
};

const listeners = new Set<() => void>();
let snapshot: StoredPrefsSnapshot | null = null;
let systemMediaQuery: MediaQueryList | null = null;
let envListenersAttached = false;

function applyAllDomPrefs(snap: StoredPrefsSnapshot): void {
  applyTheme(snap.theme);
  applyDensity(snap.density);
  applySurface(snap.safeTheme ? 'solid' : snap.surface);
  applyPreset(snap.safeTheme ? 'obsidian' : snap.preset);
  applyAccent(snap.safeTheme ? 'starlight' : snap.accent);
  applyLocale(snap.locale);
  applyCustomBg(snap.customBgAsset);
}

function readSnapshotFromStorage(prevCssVersion = 1): StoredPrefsSnapshot {
  const theme = readStorage(THEME_KEY, ALLOWED_THEMES, 'dark');
  return {
    theme,
    effectiveTheme: resolveEffectiveTheme(theme),
    density: readStorage(DENSITY_KEY, ALLOWED_DENSITIES, 'comfortable'),
    sidebarCollapsed: readBoolStorage(SIDEBAR_KEY, false),
    surface: readStorage(SURFACE_KEY, ALLOWED_SURFACES, 'glass'),
    preset: readStorage(PRESET_KEY, ALLOWED_PRESETS, 'obsidian'),
    accent: readStorage(ACCENT_KEY, ALLOWED_ACCENTS, 'starlight'),
    locale: readStorage(LOCALE_KEY, ALLOWED_LOCALES, 'zh-CN'),
    customCssEnabled: readBoolStorage(CUSTOM_CSS_KEY, true),
    customBgAsset: readRawStorage(CUSTOM_BG_KEY),
    customCssVersion: prevCssVersion,
    safeTheme: isSafeThemeMode(),
    pinnedNodes: readPinnedNodes(),
  };
}

function getSnapshot(): StoredPrefsSnapshot {
  if (!snapshot) {
    snapshot = readSnapshotFromStorage(1);
    if (typeof document !== 'undefined') {
      applyAllDomPrefs(snapshot);
    }
  }
  return snapshot;
}

function getServerSnapshot(): StoredPrefsSnapshot {
  return SERVER_SNAPSHOT;
}

function emit(): void {
  for (const listener of listeners) {
    listener();
  }
}

function updateSnapshot(updater: (prev: StoredPrefsSnapshot) => StoredPrefsSnapshot): StoredPrefsSnapshot {
  const prev = getSnapshot();
  const next = updater(prev);
  if (next === prev) return prev;
  snapshot = next;
  emit();
  return next;
}

const handleSystemThemeChange = () => {
  const current = getSnapshot();
  if (current.theme !== 'system') return;
  const resolved = applyTheme('system');
  if (resolved !== current.effectiveTheme) {
    snapshot = { ...current, effectiveTheme: resolved };
    emit();
  }
};

const handleStorageEvent = (ev: StorageEvent) => {
  if (ev.key !== null && !MANAGED_STORAGE_KEYS.has(ev.key)) return;
  const prev = getSnapshot();
  const next = readSnapshotFromStorage(prev.customCssVersion);
  snapshot = next;
  applyAllDomPrefs(next);
  emit();
};

function attachEnvListeners(): void {
  if (envListenersAttached || typeof window === 'undefined') return;
  envListenersAttached = true;
  window.addEventListener('storage', handleStorageEvent);
  if (typeof window.matchMedia === 'function') {
    systemMediaQuery = window.matchMedia('(prefers-color-scheme: dark)');
    systemMediaQuery.addEventListener('change', handleSystemThemeChange);
  }
}

function detachEnvListeners(): void {
  if (!envListenersAttached || typeof window === 'undefined') return;
  envListenersAttached = false;
  window.removeEventListener('storage', handleStorageEvent);
  if (systemMediaQuery) {
    systemMediaQuery.removeEventListener('change', handleSystemThemeChange);
    systemMediaQuery = null;
  }
}

function subscribe(listener: () => void): () => void {
  if (listeners.size === 0) {
    attachEnvListeners();
  }
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      detachEnvListeners();
    }
  };
}

export const ONBOARDING_DISMISSED_KEY = 'starline.onboarding.dismissed';

export function readOnboardingDismissed(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    return window.localStorage.getItem(ONBOARDING_DISMISSED_KEY) === '1';
  } catch {
    return false;
  }
}

export function writeOnboardingDismissed(dismissed: boolean): void {
  if (typeof window === 'undefined') return;
  try {
    if (dismissed) window.localStorage.setItem(ONBOARDING_DISMISSED_KEY, '1');
    else window.localStorage.removeItem(ONBOARDING_DISMISSED_KEY);
  } catch {
    // ignore storage errors
  }
}

export function getStoredLocale(): Locale {
  return getSnapshot().locale;
}

export function setStoredLocale(locale: Locale): void {
  if (!ALLOWED_LOCALES.includes(locale)) return;
  writeStorage(LOCALE_KEY, locale);
  applyLocale(locale);
  updateSnapshot((prev) => (prev.locale === locale ? prev : { ...prev, locale }));
}

function setThemePref(theme: ThemeMode): void {
  writeStorage(THEME_KEY, theme);
  const effectiveTheme = applyTheme(theme);
  updateSnapshot((prev) =>
    prev.theme === theme && prev.effectiveTheme === effectiveTheme
      ? prev
      : { ...prev, theme, effectiveTheme },
  );
}

function setDensityPref(density: DensityMode): void {
  writeStorage(DENSITY_KEY, density);
  applyDensity(density);
  updateSnapshot((prev) => (prev.density === density ? prev : { ...prev, density }));
}

function setSidebarCollapsedPref(sidebarCollapsed: boolean): void {
  writeStorage(SIDEBAR_KEY, sidebarCollapsed ? '1' : '0');
  updateSnapshot((prev) =>
    prev.sidebarCollapsed === sidebarCollapsed ? prev : { ...prev, sidebarCollapsed },
  );
}

function toggleSidebarPref(): void {
  const next = !getSnapshot().sidebarCollapsed;
  writeStorage(SIDEBAR_KEY, next ? '1' : '0');
  updateSnapshot((prev) => ({ ...prev, sidebarCollapsed: next }));
}

function setSurfacePref(surface: SurfaceMode): void {
  writeStorage(SURFACE_KEY, surface);
  applySurface(getSnapshot().safeTheme ? 'solid' : surface);
  updateSnapshot((prev) => (prev.surface === surface ? prev : { ...prev, surface }));
}

function setPresetPref(preset: ThemePreset): void {
  writeStorage(PRESET_KEY, preset);
  applyPreset(getSnapshot().safeTheme ? 'obsidian' : preset);
  updateSnapshot((prev) => (prev.preset === preset ? prev : { ...prev, preset }));
}

function setAccentPref(accent: AccentColor): void {
  writeStorage(ACCENT_KEY, accent);
  applyAccent(getSnapshot().safeTheme ? 'starlight' : accent);
  updateSnapshot((prev) => (prev.accent === accent ? prev : { ...prev, accent }));
}

function setCustomCssEnabledPref(customCssEnabled: boolean): void {
  writeStorage(CUSTOM_CSS_KEY, customCssEnabled ? '1' : '0');
  updateSnapshot((prev) =>
    prev.customCssEnabled === customCssEnabled ? prev : { ...prev, customCssEnabled },
  );
}

function setCustomBgAssetPref(customBgAsset: string): void {
  writeStorage(CUSTOM_BG_KEY, customBgAsset);
  applyCustomBg(customBgAsset);
  updateSnapshot((prev) =>
    prev.customBgAsset === customBgAsset ? prev : { ...prev, customBgAsset },
  );
}

function bumpCustomCssVersionPref(): void {
  updateSnapshot((prev) => ({ ...prev, customCssVersion: prev.customCssVersion + 1 }));
}

function togglePinnedNodePref(group: string, node: string): boolean {
  if (UNSAFE_OBJECT_KEYS.has(group)) return false;
  const prev = getSnapshot();
  const current = prev.pinnedNodes[group] ?? [];
  const exists = current.includes(node);
  const nextList = exists ? current.filter((n) => n !== node) : [node, ...current];
  const nextMap = Object.create(null) as PinnedNodesMap;
  for (const [k, v] of Object.entries(prev.pinnedNodes)) {
    if (!UNSAFE_OBJECT_KEYS.has(k)) {
      nextMap[k] = v;
    }
  }
  if (nextList.length > 0) {
    nextMap[group] = nextList;
  } else {
    delete nextMap[group];
  }
  writeStorage(PINNED_NODES_KEY, JSON.stringify(nextMap));
  updateSnapshot((cur) => ({ ...cur, pinnedNodes: nextMap }));
  return !exists;
}

function resetAppearancePref(): void {
  writeStorage(THEME_KEY, 'dark');
  writeStorage(DENSITY_KEY, 'comfortable');
  writeStorage(SURFACE_KEY, 'glass');
  writeStorage(PRESET_KEY, 'obsidian');
  writeStorage(ACCENT_KEY, 'starlight');
  writeStorage(CUSTOM_CSS_KEY, '0');
  writeStorage(CUSTOM_BG_KEY, '');
  const safe = getSnapshot().safeTheme;
  const effectiveTheme = applyTheme('dark');
  applyDensity('comfortable');
  applySurface(safe ? 'solid' : 'glass');
  applyPreset('obsidian');
  applyAccent('starlight');
  applyCustomBg('');
  updateSnapshot((prev) => ({
    ...prev,
    theme: 'dark',
    effectiveTheme,
    density: 'comfortable',
    surface: 'glass',
    preset: 'obsidian',
    accent: 'starlight',
    customCssEnabled: false,
    customBgAsset: '',
    customCssVersion: prev.customCssVersion + 1,
  }));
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
  const state = useSyncExternalStore(subscribe, getSnapshot, getServerSnapshot);

  const isNodePinned = useCallback(
    (group: string, node: string): boolean => {
      if (UNSAFE_OBJECT_KEYS.has(group)) return false;
      return (state.pinnedNodes[group] ?? []).includes(node);
    },
    [state.pinnedNodes],
  );

  return {
    theme: state.theme,
    effectiveTheme: state.effectiveTheme,
    density: state.density,
    sidebarCollapsed: state.sidebarCollapsed,
    surface: state.surface,
    preset: state.preset,
    accent: state.accent,
    locale: state.locale,
    customCssEnabled: state.customCssEnabled,
    customBgAsset: state.customBgAsset,
    customCssVersion: state.customCssVersion,
    safeTheme: state.safeTheme,
    pinnedNodes: state.pinnedNodes,
    setTheme: setThemePref,
    setDensity: setDensityPref,
    setSidebarCollapsed: setSidebarCollapsedPref,
    toggleSidebar: toggleSidebarPref,
    setSurface: setSurfacePref,
    setPreset: setPresetPref,
    setAccent: setAccentPref,
    setLocale: setStoredLocale,
    setCustomCssEnabled: setCustomCssEnabledPref,
    setCustomBgAsset: setCustomBgAssetPref,
    bumpCustomCssVersion: bumpCustomCssVersionPref,
    togglePinnedNode: togglePinnedNodePref,
    isNodePinned,
    resetAppearance: resetAppearancePref,
  };
}
