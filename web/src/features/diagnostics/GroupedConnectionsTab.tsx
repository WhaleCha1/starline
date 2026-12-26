import { useCallback } from 'react';
import { ArrowRight } from 'lucide-react';
import { useI18n } from '../../i18n';
import type { ActiveConnection, RuleSourceLayer } from '../../types';
import { cn, formatBytes, formatDuration, isDirectChain } from '../../lib/format';
import { parseProxyLabel } from '../../lib/proxyDisplay';
import { SOURCE_LAYER_LABEL_KEYS, SOURCE_LAYER_TONE } from '../../lib/rules';
import { Badge, Button, Panel } from '../../components/ui';
import { formatRuleDisplay } from './useRuleStackMatcher';
import {
  extractQuickRuleDomain,
  QuickRuleButtons,
  type GroupedBy,
} from './connectionShared';

export interface AggregatedConnGroup {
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

export function aggregateConnections(
  connections: ActiveConnection[],
  groupBy: GroupedBy,
  elapsedMs: number,
  unknownProcLabel: string,
  resolveLayer: (rule: string | undefined | null, rulePayload: string | undefined | null) => RuleSourceLayer | null,
): AggregatedConnGroup[] {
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

  for (const c of connections) {
    const rawHost = c.host || `${c.dst_ip}:${c.dst_port}`;
    const rawProc = (c.process ?? '').trim();
    const isUnknown = groupBy === 'process' && !rawProc;
    const key = groupBy === 'process' ? rawProc || '__unknown_process__' : rawHost;
    const displayLabel = groupBy === 'process' ? rawProc || unknownProcLabel : rawHost;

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
          layer: resolveLayer(ruleName, rulePayload),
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
}

export interface GroupedConnectionsTabProps {
  groups: AggregatedConnGroup[];
  groupBy: GroupedBy;
  loading: boolean;
  error?: string | null;
  onRetry?: () => void;
  proxyTarget: string;
  quickRulePendingRow: string | null;
  onAddQuickRule: (rowKey: string, domain: string, action: string) => void;
  onViewDetails: (targetQuery: string) => void;
}

export function GroupedConnectionsTab({
  groups,
  groupBy,
  loading,
  error = null,
  onRetry,
  proxyTarget,
  quickRulePendingRow,
  onAddQuickRule,
  onViewDetails,
}: GroupedConnectionsTabProps) {
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  if (error) {
    return (
      <Panel padding="md" className="h-auto py-10 items-center text-center gap-3 border-err-border bg-err-soft/50">
        <div role="alert" className="text-sm font-medium text-err break-all">
          {pick(`加载连接失败：${error}`, `Failed to load connections: ${error}`)}
        </div>
        {onRetry && (
          <Button variant="secondary" size="sm" onClick={onRetry}>
            {t('common.retry')}
          </Button>
        )}
      </Panel>
    );
  }

  if (loading && groups.length === 0) {
    return (
      <div className="space-y-2.5">
        {[0, 1, 2].map((i) => (
          <Panel key={i} className="h-24 animate-pulse" padding="none" />
        ))}
      </div>
    );
  }

  if (groups.length === 0) {
    return (
      <Panel padding="md" className="h-auto py-12 items-center text-center gap-2">
        <p className="text-sm font-medium text-text">{t('connections.grouped.empty')}</p>
        <p className="text-xs text-text-3">
          {pick(
            '切换路由范围或清空搜索词后查看聚合结果。',
            'Adjust route filter or clear search to view aggregated groups.',
          )}
        </p>
      </Panel>
    );
  }

  return (
    <div className="space-y-2.5">
      {groups.map((grp) => {
        const rowKey = `grouped:${groupBy}:${grp.key}`;
        const ruleLabel = formatRuleDisplay(grp.dominantRule, grp.dominantRulePayload);
        const cleanChain = grp.dominantChain.map((hop) => ({
          raw: hop,
          clean: parseProxyLabel(hop).cleanName,
        }));
        const isDirect = isDirectChain(grp.dominantChain);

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
                    <Badge tone={SOURCE_LAYER_TONE[grp.dominantLayer]} size="xs">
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
                  <QuickRuleButtons
                    rowKey={rowKey}
                    domain={grp.topDomain}
                    proxyTarget={proxyTarget}
                    pendingRow={quickRulePendingRow}
                    onAddQuickRule={onAddQuickRule}
                    variant="grouped"
                  />
                )}

                <Button
                  variant="secondary"
                  size="xs"
                  className="h-7 px-2.5 text-micro"
                  onClick={() => {
                    const targetQuery = grp.isUnknown ? grp.topDomain ?? '' : grp.key;
                    onViewDetails(targetQuery);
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
  );
}
