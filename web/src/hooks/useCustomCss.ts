import { useEffect } from 'react';

export interface UseCustomCssOptions {
  enabled: boolean;
  version: number;
  safeTheme: boolean;
  hasCustomCss?: boolean;
}

const CUSTOM_CSS_LINK_ID = 'starline-custom-css';

/**
 * Dynamically mount, refresh, or remove the custom CSS stylesheet link.
 * Bypassed when safeTheme mode (?safe-theme=1) is active.
 */
export function useCustomCss({
  enabled,
  version,
  safeTheme,
  hasCustomCss,
}: UseCustomCssOptions): void {
  useEffect(() => {
    const existing = document.getElementById(CUSTOM_CSS_LINK_ID) as HTMLLinkElement | null;
    if (!enabled || safeTheme || hasCustomCss === false) {
      if (existing) existing.remove();
      return;
    }
    const href = `/api/theme/custom.css?v=${version}`;
    let link = existing;
    let created = false;
    if (link) {
      link.href = href;
    } else {
      link = document.createElement('link');
      link.id = CUSTOM_CSS_LINK_ID;
      link.rel = 'stylesheet';
      link.href = href;
      document.head.appendChild(link);
      created = true;
    }
    return () => {
      if (created && link?.parentNode) {
        link.remove();
      }
    };
  }, [enabled, version, safeTheme, hasCustomCss]);
}
