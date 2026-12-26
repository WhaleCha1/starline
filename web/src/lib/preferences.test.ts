import assert from 'node:assert/strict';
import { beforeEach, describe, it } from 'node:test';

function createMemoryStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      map.set(k, String(v));
    },
    removeItem: (k: string) => {
      map.delete(k);
    },
    clear: () => map.clear(),
  };
}

function createMockDOM() {
  const props = new Map<string, string>();
  const dataset: Record<string, string> = {};
  const classes = new Set<string>();
  const docEl = {
    dataset,
    lang: 'zh-CN',
    classList: {
      toggle: (name: string, force?: boolean) => {
        const next = force ?? !classes.has(name);
        if (next) classes.add(name);
        else classes.delete(name);
        return next;
      },
    },
    style: {
      setProperty: (k: string, v: string) => {
        props.set(k, v);
      },
      removeProperty: (k: string) => {
        props.delete(k);
      },
      getPropertyValue: (k: string) => props.get(k) ?? '',
    },
  };
  const storage = createMemoryStorage();
  const win = {
    localStorage: storage,
    location: { search: '' },
    matchMedia: () => ({
      matches: true,
      addEventListener: () => {},
      removeEventListener: () => {},
    }),
    addEventListener: () => {},
    removeEventListener: () => {},
  };
  Object.defineProperty(globalThis, 'window', { value: win, configurable: true, writable: true });
  Object.defineProperty(globalThis, 'document', {
    value: { documentElement: docEl },
    configurable: true,
    writable: true,
  });
  return { docEl, storage, win };
}

describe('lib/preferences.ts', () => {
  beforeEach(() => {
    createMockDOM();
  });

  it('[FEARCH-6b] strips __proto__, constructor, and prototype keys from pinnedNodes', async () => {
    const { storage } = createMockDOM();
    storage.setItem(
      'starline:pinned-nodes',
      '{"__proto__":["evil"],"constructor":["bad"],"prototype":["nope"],"Proxy":["HK-01"]}',
    );
    const prefs = await import(`./preferences.ts?t=${Math.random()}`);
    const pinned = prefs.readPinnedNodes();
    assert.equal(Object.getPrototypeOf(pinned), null);
    assert.equal(({} as Record<string, unknown>).evil, undefined);
    assert.equal(Object.prototype.hasOwnProperty.call(pinned, '__proto__'), false);
    assert.equal(Object.prototype.hasOwnProperty.call(pinned, 'constructor'), false);
    assert.equal(Object.prototype.hasOwnProperty.call(pinned, 'prototype'), false);
    assert.deepEqual(pinned['Proxy'], ['HK-01']);
    assert.equal(prefs.getStoredLocale(), 'zh-CN');
  });

  it('[FEARCH-8] persists ONBOARDING_DISMISSED_KEY via read/write helpers', async () => {
    const { storage } = createMockDOM();
    const prefs = await import(`./preferences.ts?t=${Math.random()}`);
    assert.equal(prefs.ONBOARDING_DISMISSED_KEY, 'starline.onboarding.dismissed');
    assert.equal(prefs.readOnboardingDismissed(), false);

    prefs.writeOnboardingDismissed(true);
    assert.equal(storage.getItem('starline.onboarding.dismissed'), '1');
    assert.equal(prefs.readOnboardingDismissed(), true);

    prefs.writeOnboardingDismissed(false);
    assert.equal(storage.getItem('starline.onboarding.dismissed'), null);
    assert.equal(prefs.readOnboardingDismissed(), false);
  });

  it('guards applyCustomBg against CSS injection characters and safe-theme mode', async () => {
    const { docEl, win } = createMockDOM();
    const prefs = await import(`./preferences.ts?t=${Math.random()}`);

    prefs.applyCustomBg('bg.png');
    assert.equal(docEl.dataset.hasCustomBg, '1');
    assert.equal(docEl.style.getPropertyValue('--starline-custom-bg'), 'url("/api/theme/assets/bg.png")');

    prefs.applyCustomBg('evil.png");background:url(https://x.test)');
    assert.equal(docEl.dataset.hasCustomBg, undefined);
    assert.equal(docEl.style.getPropertyValue('--starline-custom-bg'), '');

    win.location.search = '?safe-theme=1';
    prefs.applyCustomBg('bg.png');
    assert.equal(docEl.dataset.hasCustomBg, undefined);
  });

  it('ignores invalid locales in setStoredLocale', async () => {
    const { docEl, storage } = createMockDOM();
    const prefs = await import(`./preferences.ts?t=${Math.random()}`);

    prefs.setStoredLocale('en-US');
    assert.equal(prefs.getStoredLocale(), 'en-US');
    assert.equal(storage.getItem('starline:locale'), 'en-US');
    assert.equal(docEl.lang, 'en-US');

    prefs.setStoredLocale('fr-FR' as never);
    assert.equal(prefs.getStoredLocale(), 'en-US');
  });
});
