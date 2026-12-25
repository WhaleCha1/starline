import type { RuleSourceLayer } from '../types';
import type { BadgeTone } from '../components/ui';
import type { TranslationKey } from '../i18n';

export const TERMINAL_PROXIES: ReadonlySet<string> = new Set([
  'DIRECT',
  'REJECT',
  'REJECT-DROP',
  'PASS',
  'GLOBAL',
]);

export const SOURCE_LAYER_TONE: Record<RuleSourceLayer, BadgeTone> = {
  global: 'accent',
  profile_override: 'info',
  managed_patch: 'warn',
  managed_ruleset: 'drift',
  profile_base: 'neutral',
};

export const SOURCE_LAYER_LABEL_KEYS: Record<RuleSourceLayer, TranslationKey> = {
  global: 'rules.layer.global',
  profile_override: 'rules.layer.profile_override',
  managed_patch: 'rules.layer.managed_patch',
  managed_ruleset: 'rules.layer.managed_ruleset',
  profile_base: 'rules.layer.profile_base',
};

export interface ParsedRuleLine {
  type: string;
  target: string;
  action: string;
  extra: string;
}

export function parseRuleLine(raw: string): ParsedRuleLine {
  const parts = raw.split(',').map((p) => p.trim());
  if (parts.length >= 3) {
    return {
      type: parts[0] || 'RULE',
      target: parts[1] || '',
      action: parts[2] || '',
      extra: parts.slice(3).join(','),
    };
  }
  if (parts.length === 2) {
    return { type: parts[0] || 'RULE', target: '', action: parts[1] || '', extra: '' };
  }
  return { type: 'RAW', target: raw, action: '', extra: '' };
}

export function normalizeRuleType(raw: string | undefined | null): string {
  return (raw ?? '').trim().replace(/[-_\s]/g, '').toLowerCase();
}

export function isTerminalProxy(name: string | undefined | null): boolean {
  if (!name) return true;
  return TERMINAL_PROXIES.has(name.trim().toUpperCase());
}
