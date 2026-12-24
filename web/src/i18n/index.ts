import { createContext, createElement, useCallback, useContext, useMemo, type ReactNode } from 'react';
import { usePreferences, type Locale } from '../lib/preferences';
import { enUS } from './en-US';
import { zhCN, type TranslationKey } from './zh-CN';

export type { Locale, TranslationKey };
export { zhCN, enUS };

export type TranslateParams = Record<string, string | number | undefined | null>;

export type TranslateFn = (key: TranslationKey, params?: TranslateParams) => string;

const DICTS: Record<Locale, Record<TranslationKey, string>> = {
  'zh-CN': zhCN,
  'en-US': enUS,
};

function interpolate(template: string, params?: TranslateParams): string {
  if (!params) return template;
  return template.replace(/\{([a-zA-Z0-9_]+)\}/g, (_match, name: string) => {
    const val = params[name];
    return val === undefined || val === null ? '' : String(val);
  });
}

export function translate(locale: Locale, key: TranslationKey, params?: TranslateParams): string {
  const dict = DICTS[locale] ?? DICTS['zh-CN'];
  const template = dict[key] ?? zhCN[key] ?? key;
  return interpolate(template, params);
}

export interface I18nContextValue {
  locale: Locale;
  setLocale: (locale: Locale) => void;
  t: TranslateFn;
}

const I18nContext = createContext<I18nContextValue>({
  locale: 'zh-CN',
  setLocale: () => {},
  t: (key, params) => translate('zh-CN', key, params),
});

export function I18nProvider({ children }: { children: ReactNode }) {
  const { locale, setLocale } = usePreferences();

  const t = useCallback<TranslateFn>(
    (key, params) => translate(locale, key, params),
    [locale],
  );

  const value = useMemo<I18nContextValue>(
    () => ({ locale, setLocale, t }),
    [locale, setLocale, t],
  );

  return createElement(I18nContext.Provider, { value }, children);
}

export function useI18n(): I18nContextValue {
  return useContext(I18nContext);
}
