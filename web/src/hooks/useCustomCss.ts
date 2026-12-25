import { useEffect } from 'react';

export interface UseCustomCssOptions {
  enabled: boolean;
  version: number;
  safeTheme: boolean;
}

const CUSTOM_CSS_LINK_ID = 'starline-custom-css';

/**
 * Dynamically mount, refresh, or remove the custom CSS stylesheet link.
 * Bypassed when safeTheme mode (?safe-theme=1) is active.
 */
export function useCustomCss({ enabled, version, safeTheme }: UseCustomCssOptions): void {
  useEffect(() => {
    const existing = document.getElementById(CUSTOM_CSS_LINK_ID) as HTMLLinkElement | null;
    if (!enabled || safeTheme) {
      if (existing) existing.remove();
      return;
    }
    const href = `/api/theme/custom.css?v=${version}`;
    if (existing) {
      existing.href = href;
      return;
    }
    const link = document.createElement('link');
    link.id = CUSTOM_CSS_LINK_ID;
    link.rel = 'stylesheet';
    link.href = href;
    document.head.appendChild(link);
  }, [enabled, version, safeTheme]);
}
