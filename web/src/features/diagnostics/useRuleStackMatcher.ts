import { useCallback, useEffect, useMemo, useState } from 'react';
import { api } from '../../api';
import type { RuleSourceLayer, RuleStackResponse } from '../../types';
import { normalizeRuleType, parseRuleLine } from '../../lib/rules';

interface ParsedStackRule {
  normType: string;
  payload: string;
}

export interface CompiledRuleStack {
  globalRules: ParsedStackRule[];
  profilePrependRules: ParsedStackRule[];
  managedProviders: Set<string>;
}

function parseStackRuleLine(raw: string): ParsedStackRule | null {
  const parts = raw.split(',');
  if (parts.length < 2 || !parts[0].trim()) return null;
  const parsed = parseRuleLine(raw);
  const normType = normalizeRuleType(parsed.type);
  if (!normType) return null;
  const rawPayload = parts.length >= 3 ? parsed.target : parsed.action;
  const payload = rawPayload.trim().toLowerCase();
  return { normType, payload };
}

export function compileRuleStack(stack: RuleStackResponse | null): CompiledRuleStack {
  const globalRules: ParsedStackRule[] = [];
  const profilePrependRules: ParsedStackRule[] = [];
  const managedProviders = new Set<string>();
  if (!stack) {
    return { globalRules, profilePrependRules, managedProviders };
  }
  for (const line of stack.global_rules ?? []) {
    const parsed = parseStackRuleLine(line);
    if (parsed) globalRules.push(parsed);
  }
  for (const line of stack.profile_prepend_rules ?? []) {
    const parsed = parseStackRuleLine(line);
    if (parsed) profilePrependRules.push(parsed);
  }
  for (const mod of stack.managed_modules ?? []) {
    for (const p of mod.providers ?? []) {
      const clean = p.trim().toLowerCase();
      if (clean) managedProviders.add(clean);
    }
  }
  return { globalRules, profilePrependRules, managedProviders };
}

function matchCompiledRuleList(
  rules: ParsedStackRule[],
  normType: string,
  payloadLower: string,
  payloadFirst: string,
): boolean {
  for (const r of rules) {
    if (r.normType !== normType) continue;
    if (r.payload === payloadLower || r.payload === payloadFirst) {
      return true;
    }
  }
  return false;
}

export function resolveConnRuleSourceLayer(
  rule: string | undefined | null,
  rulePayload: string | undefined | null,
  compiled: CompiledRuleStack,
): RuleSourceLayer | null {
  const trimmedRule = (rule ?? '').trim();
  if (!trimmedRule) return null;
  const normType = normalizeRuleType(trimmedRule);
  const payloadLower = (rulePayload ?? '').trim().toLowerCase();
  const payloadFirst = payloadLower.split(',')[0].trim();

  if (matchCompiledRuleList(compiled.globalRules, normType, payloadLower, payloadFirst)) {
    return 'global';
  }
  if (matchCompiledRuleList(compiled.profilePrependRules, normType, payloadLower, payloadFirst)) {
    return 'profile_override';
  }
  if (
    normType === 'ruleset' &&
    (payloadFirst.startsWith('sl-') || compiled.managedProviders.has(payloadFirst))
  ) {
    return 'managed_ruleset';
  }
  return 'profile_base';
}

export function formatRuleDisplay(
  rule: string | undefined | null,
  payload: string | undefined | null,
): string {
  const r = (rule ?? '').trim();
  const p = (payload ?? '').trim();
  if (!r) return '—';
  if (!p) return r;
  return `${r}(${p})`;
}

export function useRuleStackMatcher() {
  const [ruleStack, setRuleStack] = useState<RuleStackResponse | null>(null);
  const [stackRefreshKey, setStackRefreshKey] = useState(0);

  // Fetch live rule stack once on mount and on manual refresh / quick-rule change
  useEffect(() => {
    let cancelled = false;
    const ctrl = new AbortController();

    api
      .ruleStack(ctrl.signal)
      .then((res) => {
        if (!cancelled) setRuleStack(res);
      })
      .catch(() => {
        // gracefully keep prior stack snapshot if unavailable
      });

    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [stackRefreshKey]);

  const compiledRuleStack = useMemo(() => compileRuleStack(ruleStack), [ruleStack]);

  const refreshRuleStack = useCallback(() => {
    setStackRefreshKey((k) => k + 1);
  }, []);

  const resolveLayer = useCallback(
    (rule: string | undefined | null, rulePayload: string | undefined | null) =>
      resolveConnRuleSourceLayer(rule, rulePayload, compiledRuleStack),
    [compiledRuleStack],
  );

  return { compiledRuleStack, resolveLayer, refreshRuleStack };
}
