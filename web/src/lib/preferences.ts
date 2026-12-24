import { useCallback, useEffect, useState } from 'react';

export type ThemeMode = 'dark' | 'light' | 'system';
export type EffectiveTheme = 'dark' | 'light';
export type DensityMode = 'comfortable' | 'compact';

const THEME_KEY = 'starline:theme';
const DENSITY_KEY = 'starline:density';
const SIDEBAR_KEY = 'starline:sidebar-collapsed';

function readStorage<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  try {
    const v = window.localStorage.getItem(key) as T | null;
    if (v && allowed.includes(v)) return v;
  } catch {
    // ignore storage access errors
  }
  return fallback;
}

function readBoolStorage(key: string, fallback: boolean): boolean {
  try {
    const v = window.localStorage.getItem(key);
    if (v === '1' || v === 'true') return true;
    if (v === '0' || v === 'false') return false;
  } catch {
    // ignore
  }
  return fallback;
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

export interface PreferencesState {
  theme: ThemeMode;
  effectiveTheme: EffectiveTheme;
  density: DensityMode;
  sidebarCollapsed: boolean;
  setTheme: (theme: ThemeMode) => void;
  setDensity: (density: DensityMode) => void;
  setSidebarCollapsed: (collapsed: boolean) => void;
  toggleSidebar: () => void;
}

export function usePreferences(): PreferencesState {
  const [theme, setThemeState] = useState<ThemeMode>(() =>
    typeof window === 'undefined'
      ? 'dark'
      : readStorage(THEME_KEY, ['dark', 'light', 'system'], 'dark'),
  );
  const [effectiveTheme, setEffectiveTheme] = useState<EffectiveTheme>(() =>
    resolveEffectiveTheme(
      typeof window === 'undefined'
        ? 'dark'
        : readStorage(THEME_KEY, ['dark', 'light', 'system'], 'dark'),
    ),
  );
  const [density, setDensityState] = useState<DensityMode>(() =>
    typeof window === 'undefined'
      ? 'comfortable'
      : readStorage(DENSITY_KEY, ['comfortable', 'compact'], 'comfortable'),
  );
  const [sidebarCollapsed, setSidebarCollapsedState] = useState<boolean>(() =>
    typeof window === 'undefined' ? false : readBoolStorage(SIDEBAR_KEY, false),
  );

  useEffect(() => {
    const resolved = applyTheme(theme);
    setEffectiveTheme(resolved);
    try {
      window.localStorage.setItem(THEME_KEY, theme);
    } catch {
      // ignore
    }

    if (theme !== 'system' || typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }

    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => {
      setEffectiveTheme(applyTheme('system'));
    };
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [theme]);

  useEffect(() => {
    applyDensity(density);
    try {
      window.localStorage.setItem(DENSITY_KEY, density);
    } catch {
      // ignore
    }
  }, [density]);

  useEffect(() => {
    try {
      window.localStorage.setItem(SIDEBAR_KEY, sidebarCollapsed ? '1' : '0');
    } catch {
      // ignore
    }
  }, [sidebarCollapsed]);

  const setTheme = useCallback((next: ThemeMode) => setThemeState(next), []);
  const setDensity = useCallback((next: DensityMode) => setDensityState(next), []);
  const setSidebarCollapsed = useCallback((next: boolean) => setSidebarCollapsedState(next), []);
  const toggleSidebar = useCallback(() => setSidebarCollapsedState((v) => !v), []);

  return {
    theme,
    effectiveTheme,
    density,
    sidebarCollapsed,
    setTheme,
    setDensity,
    setSidebarCollapsed,
    toggleSidebar,
  };
}
