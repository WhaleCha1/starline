import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import type { ColumnDef } from '@tanstack/react-table';
import { ArrowRight, RefreshCw, Search, Trash2, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import { useI18n, type TranslationKey } from '../i18n';
import type {
  ActiveConnection,
  CloseConnectionsScope,
  ConnSession,
  ProxyGroup,
  RuleSourceLayer,
  RuleStackResponse,
  TimeWindow,
} from '../types';
import {
  cn,
  detectOuterTunnel,
  formatBytes,
  formatCloseReasonSubtitle,
  formatDateTimeShort,
  formatDuration,
  isDirectChain,
  resolveCloseReason,
} from '../lib/format';
import { parseProxyLabel } from '../lib/proxyDisplay';
import {
  Badge,
  type BadgeTone,
  Button,
  ChainBreadcrumb,
  ConfirmAction,
  DataTable,
  GLOSSARY,
  HelpTip,
  Panel,
  SegmentedSwitch,
  Select,
} from '../components/ui';

type ConnTab = 'active' | 'grouped' | 'sessions';
type GroupedBy = 'process' | 'host';
type RouteScope = 'proxied' | 'all' | 'direct';

const SOURCE_LAYER_TONE: Record<RuleSourceLayer, BadgeTone> = {
  global: 'accent',
  profile_override: 'info',
  managed_patch: 'warn',
  managed_ruleset: 'drift',
  profile_base: 'neutral',
};

const SOURCE_LAYER_LABEL_KEYS: Record<RuleSourceLayer, TranslationKey> = {
  global: 'rules.layer.global',
  profile_override: 'rules.layer.profile_override',
  managed_patch: 'rules.layer.managed_patch',
  managed_ruleset: 'rules.layer.managed_ruleset',
  profile_base: 'rules.layer.profile_base',
};

interface ParsedStackRule {
  normType: string;
  payload: string;
}

interface CompiledRuleStack {
  globalRules: ParsedStackRule[];
  profilePrependRules: ParsedStackRule[];
  managedProviders: Set<string>;
}

function normalizeRuleType(raw: string | undefined | null): string {
  return (raw ?? '').trim().replace(/[-_\s]/g, '').toLowerCase();
}

function parseStackRuleLine(raw: string): ParsedStackRule | null {
  const parts = raw.split(',').map((p) => p.trim());
  if (parts.length < 2) return null;
  const normType = normalizeRuleType(parts[0]);
  if (!normType) return null;
  const payload = (parts[1] ?? '').toLowerCase();
  return { normType, payload };
}

function compileRuleStack(stack: RuleStackResponse | null): CompiledRuleStack {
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

function resolveConnRuleSourceLayer(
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

function formatRuleDisplay(rule: string | undefined | null, payload: string | undefined | null): string {
  const r = (rule ?? '').trim();
  const p = (payload ?? '').trim();
  if (!r) return '—';
  if (!p) return r;
  return `${r}(${p})`;
}

interface AggregatedConnGroup {
  key: string;
  isUnknown: boolean;
  displayLabel: string;
  count: number;
  peerCount: number;
  upBytes: number;
  downBytes: number;
  totalBytes: number;
  maxDurationMs: number;
  topDomain: string | null;
  dominantRule: string;
  dominantRulePayload: string;
  dominantLayer: RuleSourceLayer | null;
  dominantChain: string[];
}

const TERMINAL_PROXY_NAMES = new Set([
  'DIRECT',
  'REJECT',
  'REJECT-DROP',
  'PASS',
  'GLOBAL',
]);

// Valid FQDN hostname (strictly excludes bare IPv4/IPv6, ports, whitespace, commas, control chars).
const VALID_DOMAIN_RE =
  /^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:[a-z]{2,63}|xn--[a-z0-9-]{2,59})$/i;
const BARE_IPV4_RE = /^\d{1,3}(?:\.\d{1,3}){3}$/;

function extractQuickRuleDomain(rawHost: string | undefined | null): string | null {
  if (!rawHost) return null;
  let host = rawHost.trim().replace(/\.$/, '');
  if (!host || host.startsWith('[')) return null;
  // Strip optional ":port" when there is exactly one colon (not IPv6).
  const firstColon = host.indexOf(':');
  if (firstColon !== -1) {
    if (host.indexOf(':', firstColon + 1) !== -1) return null;
    host = host.slice(0, firstColon);
  }
  if (!host || BARE_IPV4_RE.test(host) || !VALID_DOMAIN_RE.test(host)) {
    return null;
  }
  return host.toLowerCase();
}

function resolveQuickRuleProxyOptions(
  proxyGroups?: ProxyGroup[],
  defaultGroup?: string,
): { options: string[]; defaultTarget: string } {
  const groups = proxyGroups ?? [];
  const visible = groups.filter(
    (g) => g.name && !g.hidden && !TERMINAL_PROXY_NAMES.has(g.name.trim().toUpperCase()),
  );
  const pool =
    visible.length > 0
      ? visible
      : groups.filter((g) => g.name && !TERMINAL_PROXY_NAMES.has(g.name.trim().toUpperCase()));

  const names: string[] = [];
  const seen = new Set<string>();
  const push = (name: string | undefined) => {
    const clean = name?.trim();
    if (!clean || seen.has(clean)) return;
    seen.add(clean);
    names.push(clean);
  };

  // Prefer configured default group, then business-tier groups, then remaining visible groups.
  const preferred = defaultGroup?.trim();
  if (preferred && pool.some((g) => g.name === preferred)) {
    push(preferred);
  }
  for (const g of pool) {
    if (g.tier === 'business') push(g.name);
  }
  for (const g of pool) {
    push(g.name);
  }

  if (names.length === 0) {
    return { options: ['PROXY'], defaultTarget: 'PROXY' };
  }
  return { options: names, defaultTarget: names[0] };
}

export interface ConnectionsPageProps {
  activeConns: ActiveConnection[];
  activeLoading: boolean;
  activeError: string | null;
  lastActiveFetchMs: number;
  nowMs: number;
  windowRange: TimeWindow;
  refreshTick: number;
  onRefresh: () => void;
  defaultTab?: ConnTab;
  initialCliffOnly?: boolean;
  proxyGroups?: ProxyGroup[];
  defaultGroup?: string;
}

export function ConnectionsPage({
  activeConns,
  activeLoading,
  activeError,
  lastActiveFetchMs,
  nowMs,
  windowRange,
  refreshTick,
  onRefresh,
  defaultTab = 'active',
  initialCliffOnly = false,
  proxyGroups,
  defaultGroup,
}: ConnectionsPageProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);
  const [searchParams] = useSearchParams();
  const initialQuery = searchParams.get('q')?.trim() ?? '';

  const [tab, setTab] = useState<ConnTab>(defaultTab);
  const [groupBy, setGroupBy] = useState<GroupedBy>('process');
  const [routeScope, setRouteScope] = useState<RouteScope>('proxied');
  const [query, setQuery] = useState(initialQuery);
  const [cliffOnly, setCliffOnly] = useState(initialCliffOnly);
  const [sessions, setSessions] = useState<ConnSession[]>([]);
  const [sessionsTotalCount, setSessionsTotalCount] = useState<number | null>(null);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsError, setSessionsError] = useState<string | null>(null);
  const [closingId, setClosingId] = useState<string | null>(null);
  const [quickRulePendingRow, setQuickRulePendingRow] = useState<string | null>(null);
  const [ruleStack, setRuleStack] = useState<RuleStackResponse | null>(null);
  const [stackRefreshKey, setStackRefreshKey] = useState(0);

  const { options: proxyTargetOptions, defaultTarget: defaultProxyTarget } = useMemo(
    () => resolveQuickRuleProxyOptions(proxyGroups, defaultGroup),
    [proxyGroups, defaultGroup],
  );
  const [selectedProxyTarget, setSelectedProxyTarget] = useState<string>(defaultProxyTarget);

  useEffect(() => {
    if (!proxyTargetOptions.includes(selectedProxyTarget)) {
      setSelectedProxyTarget(defaultProxyTarget);
    }
  }, [proxyTargetOptions, selectedProxyTarget, defaultProxyTarget]);

  const effectiveProxyTarget = proxyTargetOptions.includes(selectedProxyTarget)
    ? selectedProxyTarget
    : defaultProxyTarget;

  useEffect(() => {
    const qParam = searchParams.get('q')?.trim();
    if (qParam !== undefined && qParam !== '') {
      setQuery(qParam);
    }
  }, [searchParams]);

  // Bulk close state with dry_run preview
  const [bulkScope, setBulkScope] = useState<CloseConnectionsScope>('host');
  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkPreviewCount, setBulkPreviewCount] = useState<number | null>(null);
  const [bulkLoadingPreview, setBulkLoadingPreview] = useState(false);
  const [bulkPending, setBulkPending] = useState(false);
  const [bulkError, setBulkError] = useState<string | null>(null);

  useEffect(() => {
    if (initialCliffOnly) {
      setTab('sessions');
      setCliffOnly(true);
    }
  }, [initialCliffOnly]);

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

  const handleManualRefresh = useCallback(() => {
    setStackRefreshKey((k) => k + 1);
    onRefresh();
  }, [onRefresh]);

  // Eagerly fetch total_count for the History tab badge even before clicking it
  useEffect(() => {
    if (tab === 'sessions') return;
    let cancelled = false;
    const ctrl = new AbortController();

    api
      .sessions(
        {
          window: windowRange,
          limit: 1,
        },
        ctrl.signal,
      )
      .then((res) => {
        if (cancelled) return;
        const count =
          typeof res.total_count === 'number'
            ? res.total_count
            : (res.sessions?.length ?? 0);
        setSessionsTotalCount(count);
      })
      .catch(() => {
        // leave previous badge count intact
      });

    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [tab, windowRange, refreshTick]);

  useEffect(() => {
    if (tab !== 'sessions') return;
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchSessions = async () => {
      setSessionsLoading(true);
      try {
        const res = await api.sessions(
          {
            window: windowRange,
            host: query.trim() || undefined,
            cliff_only: cliffOnly,
            limit: 200,
          },
          ctrl.signal,
        );
        if (cancelled) return;
        setSessions(res.sessions ?? []);
        if (typeof res.total_count === 'number') {
          setSessionsTotalCount(res.total_count);
        } else {
          setSessionsTotalCount((res.sessions ?? []).length);
        }
        setSessionsError(null);
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setSessionsError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setSessionsLoading(false);
      }
    };

    const timer = window.setTimeout(() => void fetchSessions(), 160);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearTimeout(timer);
    };
  }, [tab, windowRange, query, cliffOnly, refreshTick]);

  const elapsedMs =
    lastActiveFetchMs > 0 ? Math.max(0, Math.min(5000, nowMs - lastActiveFetchMs)) : 0;

  const activeCounts = useMemo(() => {
    let direct = 0;
    let proxied = 0;
    for (const c of activeConns) {
      if (isDirectChain(c.chain)) direct += 1;
      else proxied += 1;
    }
    return { all: activeConns.length, proxied, direct };
  }, [activeConns]);

  const filteredActive = useMemo(() => {
    const q = query.trim().toLowerCase();
    return activeConns.filter((c) => {
      const direct = isDirectChain(c.chain);
      if (routeScope === 'proxied' && direct) return false;
      if (routeScope === 'direct' && !direct) return false;
      if (!q) return true;
      return (
        (c.host ?? '').toLowerCase().includes(q) ||
        (c.process ?? '').toLowerCase().includes(q) ||
        (c.rule ?? '').toLowerCase().includes(q) ||
        (c.rule_payload ?? '').toLowerCase().includes(q) ||
        (c.chain ?? []).some((h) => h.toLowerCase().includes(q))
      );
    });
  }, [activeConns, query, routeScope]);

  const aggregatedGroups = useMemo<AggregatedConnGroup[]>(() => {
    interface Acc {
      key: string;
      isUnknown: boolean;
      displayLabel: string;
      count: number;
      peers: Set<string>;
      upBytes: number;
      downBytes: number;
      maxDurationMs: number;
      domains: Map<string, number>;
      rules: Map<string, { rule: string; payload: string; count: number; layer: RuleSourceLayer | null }>;
      chains: Map<string, { chain: string[]; count: number }>;
    }
    const map = new Map<string, Acc>();
    const unknownProcLabel = t('connections.grouped.unknownProcess');

    for (const c of filteredActive) {
      const rawHost = c.host || `${c.dst_ip}:${c.dst_port}`;
      const rawProc = (c.process ?? '').trim();
      const isUnknown = groupBy === 'process' && !rawProc;
      const key = groupBy === 'process' ? (rawProc || '__unknown_process__') : rawHost;
      const displayLabel = groupBy === 'process' ? (rawProc || unknownProcLabel) : rawHost;

      let acc = map.get(key);
      if (!acc) {
        acc = {
          key,
          isUnknown,
          displayLabel,
          count: 0,
          peers: new Set<string>(),
          upBytes: 0,
          downBytes: 0,
          maxDurationMs: 0,
          domains: new Map<string, number>(),
          rules: new Map(),
          chains: new Map(),
        };
        map.set(key, acc);
      }

      acc.count += 1;
      acc.upBytes += c.up_bytes;
      acc.downBytes += c.down_bytes;
      const dur = c.duration_ms + elapsedMs;
      if (dur > acc.maxDurationMs) acc.maxDurationMs = dur;

      if (groupBy === 'process') {
        if (rawHost) acc.peers.add(rawHost);
      } else {
        acc.peers.add(rawProc || unknownProcLabel);
      }

      const validDomain = extractQuickRuleDomain(c.host);
      if (validDomain) {
        acc.domains.set(validDomain, (acc.domains.get(validDomain) ?? 0) + 1);
      }

      const ruleName = (c.rule ?? '').trim();
      if (ruleName) {
        const rulePayload = (c.rule_payload ?? '').trim();
        const rKey = `${ruleName}\0${rulePayload}`;
        const existing = acc.rules.get(rKey);
        if (existing) {
          existing.count += 1;
        } else {
          acc.rules.set(rKey, {
            rule: ruleName,
            payload: rulePayload,
            count: 1,
            layer: resolveConnRuleSourceLayer(ruleName, rulePayload, compiledRuleStack),
          });
        }
      }

      const chainArr = c.chain ?? [];
      if (chainArr.length > 0) {
        const cKey = chainArr.join('\0');
        const existing = acc.chains.get(cKey);
        if (existing) {
          existing.count += 1;
        } else {
          acc.chains.set(cKey, { chain: chainArr, count: 1 });
        }
      }
    }

    const result: AggregatedConnGroup[] = [];
    for (const acc of map.values()) {
      let topDomain: string | null = null;
      let topDomainCount = -1;
      for (const [d, cnt] of acc.domains.entries()) {
        if (cnt > topDomainCount) {
          topDomainCount = cnt;
          topDomain = d;
        }
      }

      let domRule = '';
      let domPayload = '';
      let domLayer: RuleSourceLayer | null = null;
      let domRuleCount = -1;
      for (const r of acc.rules.values()) {
        if (r.count > domRuleCount) {
          domRuleCount = r.count;
          domRule = r.rule;
          domPayload = r.payload;
          domLayer = r.layer;
        }
      }

      let domChain: string[] = [];
      let domChainCount = -1;
      for (const ch of acc.chains.values()) {
        if (ch.count > domChainCount) {
          domChainCount = ch.count;
          domChain = ch.chain;
        }
      }

      result.push({
        key: acc.key,
        isUnknown: acc.isUnknown,
        displayLabel: acc.displayLabel,
        count: acc.count,
        peerCount: acc.peers.size,
        upBytes: acc.upBytes,
        downBytes: acc.downBytes,
        totalBytes: acc.upBytes + acc.downBytes,
        maxDurationMs: acc.maxDurationMs,
        topDomain,
        dominantRule: domRule,
        dominantRulePayload: domPayload,
        dominantLayer: domLayer,
        dominantChain: domChain,
      });
    }

    result.sort((a, b) => {
      if (b.totalBytes !== a.totalBytes) return b.totalBytes - a.totalBytes;
      if (b.count !== a.count) return b.count - a.count;
      return b.maxDurationMs - a.maxDurationMs;
    });
    return result;
  }, [filteredActive, groupBy, elapsedMs, compiledRuleStack, t]);

  const handleCloseOne = useCallback(
    async (id: string) => {
      setClosingId(id);
      try {
        await api.closeConnection(id);
        toast.success(pick('已中断该连接', 'Connection closed'));
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(pick(`中断失败：${msg}`, `Failed to close: ${msg}`), {
          duration: 8000,
        });
      } finally {
        setClosingId(null);
      }
    },
    [onRefresh, pick],
  );

  const handleAddQuickRule = useCallback(
    async (rowKey: string, domain: string, action: string) => {
      if (quickRulePendingRow !== null) return;
      setQuickRulePendingRow(rowKey);
      try {
        const res = await api.addQuickRule({
          domain,
          match_type: 'domain_suffix',
          action,
          scope: 'global',
        });
        const baseMsg = t('connections.quickRule.added', { rule: res.rule });
        if (res.reloaded) {
          toast.success(`${baseMsg}${t('connections.quickRule.reloaded')}`);
        } else if (res.reload_error) {
          toast.warning(
            `${baseMsg}${t('connections.quickRule.reloadWarn', { error: res.reload_error })}`,
          );
        } else {
          toast.success(`${baseMsg}${t('connections.quickRule.savedPending')}`);
        }
        setStackRefreshKey((k) => k + 1);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('connections.quickRule.failed', { error: msg }), {
          duration: 8000,
        });
      } finally {
        setQuickRulePendingRow(null);
      }
    },
    [onRefresh, quickRulePendingRow, t],
  );

  const openBulkConfirm = async (scope: CloseConnectionsScope) => {
    const val = scope === 'all' ? undefined : query.trim();
    if (scope !== 'all' && !val) {
      toast.warning(
        pick(
          '请先在搜索框输入匹配值（主机/组名/进程）',
          'Enter a host, group, or process filter first',
        ),
      );
      return;
    }
    setBulkScope(scope);
    setBulkError(null);
    setBulkPreviewCount(null);
    setBulkLoadingPreview(true);
    setBulkOpen(true);
    try {
      const preview = await api.closeConnections({
        scope,
        value: val,
        dry_run: true,
      });
      setBulkPreviewCount(preview.matched_count);
    } catch (err) {
      setBulkError(err instanceof Error ? err.message : String(err));
    } finally {
      setBulkLoadingPreview(false);
    }
  };

  const executeBulkClose = async () => {
    setBulkPending(true);
    setBulkError(null);
    try {
      const res = await api.closeConnections({
        scope: bulkScope,
        value: bulkScope === 'all' ? undefined : query.trim(),
        confirm: bulkScope === 'all' ? 'close_all' : undefined,
      });
      const closed = res.closed_count ?? res.matched_count;
      toast.success(
        pick(`已关闭 ${closed} 条连接`, `Closed ${closed} connection(s)`),
      );
      setBulkOpen(false);
      onRefresh();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setBulkError(msg);
      toast.error(pick(`批量关闭失败：${msg}`, `Bulk close failed: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setBulkPending(false);
    }
  };

  const renderQuickRuleControls = useCallback(
    (rowKey: string, rawHost: string | undefined | null) => {
      const domain = extractQuickRuleDomain(rawHost);
      if (!domain) return null;
      const busy = quickRulePendingRow === rowKey;
      const anyBusy = quickRulePendingRow !== null;
      return (
        <div
          className={cn(
            'inline-flex items-center rounded-md border border-line-subtle bg-raised p-0.5 gap-0.5 shrink-0',
            busy && 'opacity-65',
          )}
          role="group"
          aria-label={t('connections.quickRule.aria', { host: domain })}
          onClick={(e) => e.stopPropagation()}
        >
          <button
            type="button"
            disabled={anyBusy}
            onClick={(e) => {
              e.stopPropagation();
              void handleAddQuickRule(rowKey, domain, 'DIRECT');
            }}
            title={`DOMAIN-SUFFIX,${domain},DIRECT`}
            className="h-5 rounded-sm px-1.5 text-micro font-medium text-text-2 hover:bg-ok-soft hover:text-ok transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t('connections.quickRule.direct')}
          </button>
          <button
            type="button"
            disabled={anyBusy}
            onClick={(e) => {
              e.stopPropagation();
              void handleAddQuickRule(rowKey, domain, effectiveProxyTarget);
            }}
            title={`DOMAIN-SUFFIX,${domain},${effectiveProxyTarget}`}
            className="h-5 rounded-sm px-1.5 text-micro font-medium text-text-2 hover:bg-accent-soft hover:text-accent transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t('connections.quickRule.proxy')}
          </button>
          <button
            type="button"
            disabled={anyBusy}
            onClick={(e) => {
              e.stopPropagation();
              void handleAddQuickRule(rowKey, domain, 'REJECT');
            }}
            title={`DOMAIN-SUFFIX,${domain},REJECT`}
            className="h-5 rounded-sm px-1.5 text-micro font-medium text-text-2 hover:bg-err-soft hover:text-err transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t('connections.quickRule.reject')}
          </button>
        </div>
      );
    },
    [effectiveProxyTarget, handleAddQuickRule, quickRulePendingRow, t],
  );

  const proxyTargetSelectOptions = useMemo(
    () => proxyTargetOptions.map((name) => ({ value: name, label: name })),
    [proxyTargetOptions],
  );

  const activeColumns = useMemo<ColumnDef<ActiveConnection, unknown>[]>(
    () => [
      {
        accessorKey: 'host',
        header: t('connections.col.host'),
        cell: ({ row }) => {
          const c = row.original;
          const host = c.host || `${c.dst_ip}:${c.dst_port}`;
          const tunnel = detectOuterTunnel(c);
          return (
            <div className="min-w-[150px] max-w-[260px]">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="font-mono text-text cjk-truncate" title={host}>
                  {host}
                </span>
                {tunnel.isOuterTunnel && (
                  <Badge
                    tone={tunnel.hasCompatible ? 'warn' : 'neutral'}
                    size="xs"
                    title={tunnel.reason}
                    className="px-1 h-auto py-0"
                  >
                    {tunnel.hasCompatible
                      ? pick('旧连接残留', 'Stale conn')
                      : pick('外层隧道', 'Outer tunnel')}
                    {tunnel.hasCompatible && (
                      <HelpTip
                        text={GLOSSARY.compatible.summary}
                        label={pick('旧连接残留（建议关闭重连）', 'Stale connection (close to reconnect)')}
                      />
                    )}
                  </Badge>
                )}
              </div>
              {c.process && (
                <div className="text-micro text-text-3 cjk-truncate">{c.process}</div>
              )}
            </div>
          );
        },
      },
      {
        accessorKey: 'network',
        header: t('connections.col.network'),
        cell: ({ row }) => (
          <Badge tone="neutral" size="xs" mono>
            {row.original.network}
          </Badge>
        ),
      },
      {
        accessorKey: 'duration_ms',
        header: t('connections.col.duration'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text whitespace-nowrap">
            {formatDuration(row.original.duration_ms + elapsedMs)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_ms',
        header: pick('静默', 'Idle'),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const liveIdle = row.original.idle_ms + elapsedMs;
          const danger = liveIdle >= 55_000 && liveIdle <= 66_000;
          const warn = liveIdle >= 45_000;
          return (
            <span
              className={cn(
                'font-mono tabular-nums whitespace-nowrap',
                danger ? 'text-drift font-medium' : warn ? 'text-warn' : 'text-text-3',
              )}
            >
              {formatDuration(liveIdle)}
            </span>
          );
        },
      },
      {
        id: 'rule',
        header: t('connections.col.rule'),
        accessorFn: (c) => formatRuleDisplay(c.rule, c.rule_payload),
        cell: ({ row }) => {
          const c = row.original;
          const label = formatRuleDisplay(c.rule, c.rule_payload);
          const layer = resolveConnRuleSourceLayer(c.rule, c.rule_payload, compiledRuleStack);
          const showBadge =
            layer === 'global' || layer === 'profile_override' || layer === 'managed_ruleset';
          return (
            <div className="flex flex-wrap items-center gap-1 min-w-[110px] max-w-[200px]">
              <span className="font-mono text-micro text-text-2 cjk-truncate" title={label}>
                {label}
              </span>
              {showBadge && layer && (
                <Badge tone={SOURCE_LAYER_TONE[layer]} size="xs" className="px-1 h-4 text-micro">
                  {t(SOURCE_LAYER_LABEL_KEYS[layer])}
                </Badge>
              )}
            </div>
          );
        },
      },
      {
        id: 'chain',
        header: t('connections.col.chains'),
        enableSorting: false,
        cell: ({ row }) => {
          const direct = isDirectChain(row.original.chain);
          return direct ? (
            <Badge tone="neutral" size="xs" mono className="text-text-faint">
              DIRECT
            </Badge>
          ) : (
            <div className="min-w-[160px] max-w-[260px]">
              <ChainBreadcrumb chain={row.original.chain} />
            </div>
          );
        },
      },
      {
        id: 'traffic',
        header: `${t('connections.col.traffic')} (↑/↓)`,
        accessorFn: (c) => c.up_bytes + c.down_bytes,
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums whitespace-nowrap">
            <span className="text-text-faint">↑</span>
            {formatBytes(row.original.up_bytes)}{' '}
            <span className="text-text-faint">/ ↓</span>
            {formatBytes(row.original.down_bytes)}
          </span>
        ),
      },
      {
        id: 'actions',
        header: t('connections.col.quickRule'),
        enableSorting: false,
        meta: { align: 'right' },
        cell: ({ row }) => {
          const c = row.original;
          const rowKey = `active:${c.id}`;
          return (
            <div className="inline-flex items-center justify-end gap-1.5">
              {renderQuickRuleControls(rowKey, c.host)}
              <Button
                variant="secondary"
                size="xs"
                disabled={closingId === c.id}
                onClick={(e) => {
                  e.stopPropagation();
                  void handleCloseOne(c.id);
                }}
                title={pick('中断此连接', 'Close this connection')}
                aria-label={t('connections.closeOne')}
                className="h-6 px-1.5 hover:border-err-border hover:bg-err-soft hover:text-err"
              >
                <XCircle className="h-3 w-3" />
              </Button>
            </div>
          );
        },
      },
    ],
    [elapsedMs, closingId, compiledRuleStack, handleCloseOne, pick, renderQuickRuleControls, t],
  );

  const sessionColumns = useMemo<ColumnDef<ConnSession, unknown>[]>(
    () => [
      {
        accessorKey: 'close_ts',
        header: pick('关闭时间', 'Closed'),
        cell: ({ row }) => (
          <span className="font-mono text-text-3 whitespace-nowrap tabular-nums">
            {formatDateTimeShort(row.original.close_ts)}
          </span>
        ),
      },
      {
        accessorKey: 'host',
        header: t('connections.col.host'),
        cell: ({ row }) => {
          const s = row.original;
          const host = s.host || `${s.dst_ip}:${s.dst_port}`;
          const tunnel = detectOuterTunnel(s);
          return (
            <div className="min-w-[140px] max-w-[240px]">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="font-mono text-text cjk-truncate" title={host}>
                  {host}
                </span>
                {tunnel.isOuterTunnel && (
                  <Badge
                    tone={tunnel.hasCompatible ? 'warn' : 'neutral'}
                    size="xs"
                    title={tunnel.reason}
                    className="px-1 h-auto py-0"
                  >
                    {tunnel.hasCompatible
                      ? pick('旧连接残留', 'Stale conn')
                      : pick('外层隧道', 'Outer tunnel')}
                    {tunnel.hasCompatible && (
                      <HelpTip
                        text={GLOSSARY.compatible.summary}
                        label={pick('旧连接残留（建议关闭重连）', 'Stale connection (close to reconnect)')}
                      />
                    )}
                  </Badge>
                )}
              </div>
              {s.process && (
                <div className="text-micro text-text-3 cjk-truncate">{s.process}</div>
              )}
            </div>
          );
        },
      },
      {
        accessorKey: 'cliff_bucket',
        header: t('common.status'),
        cell: ({ row }) => {
          const s = row.original;
          const reason = resolveCloseReason(s);
          const subtitle = formatCloseReasonSubtitle(reason, s);
          if (reason === 'anomaly_drop') {
            return (
              <Badge
                tone="err"
                size="xs"
                className="gap-1.5 rounded-full px-2"
                title={subtitle}
              >
                <span className="fail-cross scale-75 text-err" aria-hidden="true" />
                {pick('异常中断', 'Anomaly drop')}
              </Badge>
            );
          }
          if (reason === 'idle_recycle') {
            return (
              <Badge
                tone="neutral"
                size="xs"
                className="rounded-full px-2"
                title={subtitle}
              >
                {pick('空闲回收', 'Idle recycle')}
              </Badge>
            );
          }
          return (
            <span className="text-micro text-text-faint">
              {pick('正常关闭', 'Normal close')}
            </span>
          );
        },
      },
      {
        accessorKey: 'duration_ms',
        header: t('connections.col.duration'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span
            className={cn(
              'font-mono tabular-nums whitespace-nowrap',
              resolveCloseReason(row.original) === 'anomaly_drop'
                ? 'text-drift font-medium'
                : 'text-text',
            )}
          >
            {formatDuration(row.original.duration_ms)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_before_close_ms',
        header: pick('断前静默', 'Pre-close idle'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text-2 whitespace-nowrap">
            {formatDuration(row.original.idle_before_close_ms)}
          </span>
        ),
      },
      {
        id: 'rule',
        header: t('connections.col.rule'),
        accessorFn: (c) => formatRuleDisplay(c.rule, c.rule_payload),
        cell: ({ row }) => {
          const c = row.original;
          const label = formatRuleDisplay(c.rule, c.rule_payload);
          const layer = resolveConnRuleSourceLayer(c.rule, c.rule_payload, compiledRuleStack);
          const showBadge =
            layer === 'global' || layer === 'profile_override' || layer === 'managed_ruleset';
          return (
            <div className="flex flex-wrap items-center gap-1 min-w-[110px] max-w-[200px]">
              <span className="font-mono text-micro text-text-2 cjk-truncate" title={label}>
                {label}
              </span>
              {showBadge && layer && (
                <Badge tone={SOURCE_LAYER_TONE[layer]} size="xs" className="px-1 h-4 text-micro">
                  {t(SOURCE_LAYER_LABEL_KEYS[layer])}
                </Badge>
              )}
            </div>
          );
        },
      },
      {
        id: 'chain',
        header: t('connections.col.chains'),
        enableSorting: false,
        cell: ({ row }) => (
          <div className="min-w-[160px] max-w-[240px]">
            <ChainBreadcrumb chain={row.original.chain} />
          </div>
        ),
      },
      {
        id: 'traffic',
        header: `${t('connections.col.traffic')} (↑/↓)`,
        accessorFn: (s) => s.up_bytes + s.down_bytes,
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums whitespace-nowrap">
            <span className="text-text-faint">↑</span>
            {formatBytes(row.original.up_bytes)}{' '}
            <span className="text-text-faint">/ ↓</span>
            {formatBytes(row.original.down_bytes)}
          </span>
        ),
      },
      {
        id: 'quick_rule',
        header: t('connections.col.quickRule'),
        enableSorting: false,
        meta: { align: 'right' },
        cell: ({ row }) => {
          const s = row.original;
          const ctrl = renderQuickRuleControls(`session:${s.id}-${s.close_ts}`, s.host);
          return (
            ctrl ?? (
              <span
                className="text-micro text-text-faint"
                title={t('connections.quickRule.noDomain')}
              >
                —
              </span>
            )
          );
        },
      },
    ],
    [pick, renderQuickRuleControls, t],
  );

  return (
    <div className="space-y-4 min-w-0">
      {/* Toolbar */}
      <Panel
        padding="sm"
        className="h-auto flex-row flex-wrap items-center justify-between gap-3"
      >
        <div className="flex flex-wrap items-center gap-2.5">
          <SegmentedSwitch<ConnTab>
            value={tab}
            onChange={setTab}
            ariaLabel={pick('连接视图', 'Connection view')}
            options={[
              {
                value: 'active',
                label: t('connections.tab.active'),
                badge: activeConns.length,
              },
              {
                value: 'grouped',
                label: t('connections.tab.grouped'),
                badge: aggregatedGroups.length > 0 ? aggregatedGroups.length : undefined,
              },
              {
                value: 'sessions',
                label: t('connections.tab.sessions'),
                badge: sessionsTotalCount ?? (sessions.length > 0 ? sessions.length : undefined),
              },
            ]}
          />

          {(tab === 'active' || tab === 'grouped') && (
            <SegmentedSwitch<RouteScope>
              value={routeScope}
              onChange={setRouteScope}
              size="sm"
              ariaLabel={pick('路由类型筛选', 'Route filter')}
              options={[
                { value: 'proxied', label: pick('代理', 'Proxied'), badge: activeCounts.proxied },
                { value: 'all', label: t('common.all'), badge: activeCounts.all },
                { value: 'direct', label: pick('直连', 'Direct'), badge: activeCounts.direct },
              ]}
            />
          )}

          {tab === 'grouped' && (
            <SegmentedSwitch<GroupedBy>
              value={groupBy}
              onChange={setGroupBy}
              size="sm"
              ariaLabel={pick('聚合维度', 'Group dimension')}
              options={[
                { value: 'process', label: t('connections.grouped.byProcess') },
                { value: 'host', label: t('connections.grouped.byHost') },
              ]}
            />
          )}

          <div className="relative w-52 sm:w-60">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                tab === 'sessions'
                  ? pick('过滤 host，例如 api.example.com', 'Filter host, e.g. api.example.com')
                  : t('connections.searchPlaceholder')
              }
              className="h-8 w-full rounded-md border border-line bg-sunken pl-8 pr-2.5 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
            />
          </div>

          {tab === 'sessions' && (
            <Button
              variant={cliffOnly ? 'danger' : 'secondary'}
              size="sm"
              aria-pressed={cliffOnly}
              onClick={() => setCliffOnly((v) => !v)}
            >
              {cliffOnly && <span className="fail-cross scale-75 text-err" aria-hidden="true" />}
              {t('connections.cliffOnly')}
            </Button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {proxyTargetOptions.length > 1 && (
            <div className="inline-flex items-center gap-1.5">
              <span className="hidden xl:inline text-micro text-text-3 whitespace-nowrap">
                {pick('代理目标', 'Proxy target')}
              </span>
              <Select
                value={effectiveProxyTarget}
                onValueChange={setSelectedProxyTarget}
                options={proxyTargetSelectOptions}
                size="sm"
                ariaLabel={pick('快捷分流默认代理组', 'Default proxy group for quick rules')}
                className="min-w-[108px] max-w-[180px]"
              />
            </div>
          )}

          {tab === 'active' && (
            <>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void openBulkConfirm('host')}
                disabled={!query.trim()}
                className="border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
              >
                {pick('按搜索关闭', 'Close matched')}
              </Button>
              <Button
                variant="danger"
                size="sm"
                onClick={() => void openBulkConfirm('all')}
                disabled={activeConns.length === 0}
              >
                <Trash2 className="h-3.5 w-3.5" />
                {t('connections.closeAll')}
              </Button>
            </>
          )}
          <Button
            variant="secondary"
            size="sm"
            onClick={handleManualRefresh}
            className="w-8 px-0"
            aria-label={t('common.refresh')}
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </Panel>

      {/* Solid high-performance views (no backdrop-filter on scroll area) */}
      {tab === 'active' ? (
        <DataTable<ActiveConnection>
          data={filteredActive}
          columns={activeColumns}
          getRowId={(r) => r.id}
          initialSorting={[{ id: 'duration_ms', desc: true }]}
          onRowClick={(r) => navigate(`/routing?conn_id=${encodeURIComponent(r.id)}`)}
          loading={activeLoading}
          error={activeError}
          onRetry={handleManualRefresh}
          emptyTitle={t('connections.empty')}
          emptyHint={pick(
            '流量建立后将按 1s 轮询更新持续与静默时长。',
            'Duration and idle counters refresh as new connections appear.',
          )}
          maxHeightClass="max-h-[640px]"
        />
      ) : tab === 'grouped' ? (
        activeLoading && aggregatedGroups.length === 0 ? (
          <div className="space-y-2.5">
            {[0, 1, 2].map((i) => (
              <Panel key={i} className="h-24 animate-pulse" padding="none" />
            ))}
          </div>
        ) : aggregatedGroups.length === 0 ? (
          <Panel padding="md" className="h-auto py-12 items-center text-center gap-2">
            <p className="text-sm font-medium text-text">{t('connections.grouped.empty')}</p>
            <p className="text-xs text-text-3">
              {pick(
                '切换路由范围或清空搜索词后查看聚合结果。',
                'Adjust route filter or clear search to view aggregated groups.',
              )}
            </p>
          </Panel>
        ) : (
          <div className="space-y-2.5">
            {aggregatedGroups.map((grp) => {
              const rowKey = `grouped:${groupBy}:${grp.key}`;
              const ruleLabel = formatRuleDisplay(grp.dominantRule, grp.dominantRulePayload);
              const cleanChain = grp.dominantChain.map((hop) => ({
                raw: hop,
                clean: parseProxyLabel(hop).cleanName,
              }));
              const isDirect = isDirectChain(grp.dominantChain);
              const busy = quickRulePendingRow === rowKey;
              const anyBusy = quickRulePendingRow !== null;

              return (
                <Panel
                  key={rowKey}
                  padding="sm"
                  className="gap-2.5 bg-surface border border-line-subtle"
                >
                  {/* Row 1: Identity + Counts + Traffic + Duration */}
                  <div className="flex flex-wrap items-center justify-between gap-2 min-w-0">
                    <div className="flex flex-wrap items-center gap-2 min-w-0">
                      <span
                        className="font-mono text-sm font-semibold text-text cjk-truncate max-w-[320px]"
                        title={grp.displayLabel}
                      >
                        {grp.displayLabel}
                      </span>
                      <Badge tone="accent" size="xs" mono>
                        {t('connections.grouped.conns', { count: grp.count })}
                      </Badge>
                      <Badge tone="neutral" size="xs" mono>
                        {groupBy === 'process'
                          ? t('connections.grouped.domains', { count: grp.peerCount })
                          : t('connections.grouped.processes', { count: grp.peerCount })}
                      </Badge>
                    </div>

                    <div className="flex flex-wrap items-center gap-3 font-mono text-xs tabular-nums shrink-0">
                      <span className="text-text-2 whitespace-nowrap">
                        <span className="text-text-faint">↑</span>
                        {formatBytes(grp.upBytes)}{' '}
                        <span className="text-text-faint">/ ↓</span>
                        {formatBytes(grp.downBytes)}
                      </span>
                      <span className="text-text-3 whitespace-nowrap">
                        {t('connections.grouped.maxDuration', {
                          duration: formatDuration(grp.maxDurationMs),
                        })}
                      </span>
                    </div>
                  </div>

                  {/* Row 2: Dominant Rule + Source Layer Badge + Dominant Proxy Chain */}
                  <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-2">
                    <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 min-w-0 flex-1 text-xs">
                      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                        <span className="text-micro text-text-faint shrink-0">
                          {t('connections.grouped.dominantRule')}
                        </span>
                        <span
                          className="font-mono text-micro text-text-2 cjk-truncate max-w-[220px]"
                          title={ruleLabel}
                        >
                          {ruleLabel}
                        </span>
                        {grp.dominantLayer && (
                          <Badge
                            tone={SOURCE_LAYER_TONE[grp.dominantLayer]}
                            size="xs"
                          >
                            {t(SOURCE_LAYER_LABEL_KEYS[grp.dominantLayer])}
                          </Badge>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                        <span className="text-micro text-text-faint shrink-0">
                          {t('connections.grouped.dominantChain')}
                        </span>
                        {cleanChain.length === 0 ? (
                          <span className="text-micro text-text-faint">—</span>
                        ) : isDirect ? (
                          <Badge tone="neutral" size="xs" mono className="text-text-faint">
                            DIRECT
                          </Badge>
                        ) : (
                          <span
                            className="inline-flex flex-wrap items-center gap-1 min-w-0"
                            title={grp.dominantChain.join(' › ')}
                          >
                            {cleanChain.map((hop, idx) => (
                              <span
                                key={`${hop.raw}-${idx}`}
                                className="inline-flex items-center gap-1 min-w-0"
                              >
                                {idx > 0 && (
                                  <ArrowRight
                                    className="h-2.5 w-2.5 text-text-faint shrink-0"
                                    aria-hidden="true"
                                  />
                                )}
                                <span
                                  className={cn(
                                    'text-micro cjk-truncate max-w-[140px]',
                                    idx === cleanChain.length - 1
                                      ? 'font-medium text-accent'
                                      : 'text-text-2',
                                  )}
                                  title={hop.raw}
                                >
                                  {hop.clean}
                                </span>
                              </span>
                            ))}
                          </span>
                        )}
                      </div>
                    </div>

                    {/* Quick Actions */}
                    <div className="flex flex-wrap items-center gap-1.5 shrink-0">
                      {grp.topDomain && (
                        <div
                          className={cn(
                            'inline-flex items-center rounded-md border border-line-subtle bg-sunken p-0.5 gap-0.5 shrink-0',
                            busy && 'opacity-65',
                          )}
                          role="group"
                          aria-label={t('connections.quickRule.aria', { host: grp.topDomain })}
                        >
                          <button
                            type="button"
                            disabled={anyBusy}
                            onClick={() =>
                              void handleAddQuickRule(rowKey, grp.topDomain!, 'DIRECT')
                            }
                            title={`DOMAIN-SUFFIX,${grp.topDomain},DIRECT`}
                            className="h-6 rounded-sm px-2 text-micro font-medium text-text-2 hover:bg-ok-soft hover:text-ok transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
                          >
                            {t('connections.grouped.setGlobalDirect')}
                          </button>
                          <button
                            type="button"
                            disabled={anyBusy}
                            onClick={() =>
                              void handleAddQuickRule(rowKey, grp.topDomain!, effectiveProxyTarget)
                            }
                            title={`DOMAIN-SUFFIX,${grp.topDomain},${effectiveProxyTarget}`}
                            className="h-6 rounded-sm px-2 text-micro font-medium text-text-2 hover:bg-accent-soft hover:text-accent transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
                          >
                            {t('connections.quickRule.proxy')}
                          </button>
                          <button
                            type="button"
                            disabled={anyBusy}
                            onClick={() =>
                              void handleAddQuickRule(rowKey, grp.topDomain!, 'REJECT')
                            }
                            title={`DOMAIN-SUFFIX,${grp.topDomain},REJECT`}
                            className="h-6 rounded-sm px-2 text-micro font-medium text-text-2 hover:bg-err-soft hover:text-err transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50"
                          >
                            {t('connections.quickRule.reject')}
                          </button>
                        </div>
                      )}

                      <Button
                        variant="secondary"
                        size="xs"
                        className="h-7 px-2.5 text-micro"
                        onClick={() => {
                          const targetQuery = grp.isUnknown
                            ? (grp.topDomain ?? '')
                            : grp.key;
                          setQuery(targetQuery);
                          setTab('active');
                        }}
                      >
                        {t('connections.grouped.viewDetails')}
                      </Button>
                    </div>
                  </div>

                  {groupBy === 'process' && grp.topDomain && (
                    <div className="text-micro text-text-faint font-mono cjk-truncate">
                      {t('connections.grouped.topDomainRule', { domain: grp.topDomain })}
                    </div>
                  )}
                </Panel>
              );
            })}
          </div>
        )
      ) : (
        <DataTable<ConnSession>
          data={sessions}
          columns={sessionColumns}
          getRowId={(s) => `${s.id}-${s.close_ts}`}
          initialSorting={[{ id: 'close_ts', desc: true }]}
          onRowClick={(s) => navigate(`/routing?conn_id=${encodeURIComponent(s.conn_id || s.id)}`)}
          loading={sessionsLoading}
          error={sessionsError}
          onRetry={handleManualRefresh}
          emptyTitle={pick('当前筛选条件下暂无历史会话', 'No history sessions match current filters')}
          emptyHint={pick(
            `时间窗口：${windowRange} · 连接关闭后自动记录至本地历史数据。`,
            `Window: ${windowRange} · Closed connections are recorded locally.`,
          )}
          rowClassName={(s) =>
            resolveCloseReason(s) === 'anomaly_drop'
              ? 'bg-drift-soft/35 hover:bg-drift-soft/60'
              : undefined
          }
          maxHeightClass="max-h-[640px]"
        />
      )}

      {/* Scoped Bulk Close ConfirmAction with dry_run count */}
      <ConfirmAction
        open={bulkOpen}
        onOpenChange={setBulkOpen}
        title={
          bulkScope === 'all'
            ? pick('关闭全部活跃连接', 'Close all active connections')
            : pick(`批量关闭匹配连接（${bulkScope}）`, `Close matched connections (${bulkScope})`)
        }
        tone={bulkScope === 'all' ? 'danger' : 'warn'}
        confirmWord={bulkScope === 'all' ? 'close_all' : undefined}
        confirmLabel={
          bulkScope === 'all'
            ? pick('确认全部关闭', 'Close all')
            : pick('确认关闭', 'Confirm close')
        }
        pending={bulkPending}
        error={bulkError}
        description={
          bulkLoadingPreview ? (
            <span>
              {pick('正在执行 dry_run 预演统计影响范围…', 'Running dry-run preview…')}
            </span>
          ) : (
            <span>
              {pick('预演命中 ', 'Preview matched ')}
              <span className="font-mono font-semibold text-text tabular-nums">
                {bulkPreviewCount ?? '—'}
              </span>
              {pick(' 条活跃连接', ' active connection(s)')}
              {bulkScope !== 'all' ? (
                <>
                  {pick('（条件：', ' (filter: ')}
                  <span className="font-mono text-accent">{query.trim()}</span>
                  {pick('）', ')')}
                </>
              ) : null}
              {pick('。', '.')}
            </span>
          )
        }
        impact={
          bulkScope === 'all'
            ? pick(
                '所有进行中的长连接（含 AI 流式请求与下载）将被立即中断，客户端需自行重连。',
                'All active long connections (including streaming requests and downloads) will be terminated immediately.',
              )
            : pick(
                '仅关闭命中当前筛选条件的活跃连接，不影响其他会话。',
                'Only active connections matching the current filter will be closed.',
              )
        }
        onConfirm={executeBulkClose}
      />
    </div>
  );
}
