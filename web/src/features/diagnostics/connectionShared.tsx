import { useI18n } from '../../i18n';
import type { ProxyGroup, RuleSourceLayer } from '../../types';
import { cn, connectionTransport } from '../../lib/format';
import {
  isTerminalProxy,
  SOURCE_LAYER_LABEL_KEYS,
  SOURCE_LAYER_TONE,
} from '../../lib/rules';
import { Badge, GLOSSARY, HelpTip } from '../../components/ui';
import { formatRuleDisplay } from './useRuleStackMatcher';

export type ConnTab = 'active' | 'grouped' | 'sessions';
export type GroupedBy = 'process' | 'host';
export type RouteScope = 'proxied' | 'all' | 'direct';

// Valid FQDN hostname (strictly excludes bare IPv4/IPv6, ports, whitespace, commas, control chars).
const VALID_DOMAIN_RE =
  /^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+(?:[a-z]{2,63}|xn--[a-z0-9-]{2,59})$/i;
const BARE_IPV4_RE = /^\d{1,3}(?:\.\d{1,3}){3}$/;

export function extractQuickRuleDomain(rawHost: string | undefined | null): string | null {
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

export function resolveQuickRuleProxyOptions(
  proxyGroups?: ProxyGroup[],
  defaultGroup?: string,
): { options: string[]; defaultTarget: string } {
  const groups = proxyGroups ?? [];
  const visible = groups.filter((g) => g.name && !g.hidden && !isTerminalProxy(g.name));
  const pool =
    visible.length > 0 ? visible : groups.filter((g) => g.name && !isTerminalProxy(g.name));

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

export interface QuickRuleButtonsProps {
  rowKey: string;
  domain: string;
  proxyTarget: string;
  pendingRow: string | null;
  onAddQuickRule: (rowKey: string, domain: string, action: string) => void;
  variant?: 'table' | 'grouped';
}

export function QuickRuleButtons({
  rowKey,
  domain,
  proxyTarget,
  pendingRow,
  onAddQuickRule,
  variant = 'table',
}: QuickRuleButtonsProps) {
  const { t } = useI18n();
  const busy = pendingRow === rowKey;
  const anyBusy = pendingRow !== null;
  const isGrouped = variant === 'grouped';
  const btnSize = isGrouped ? 'h-6 px-2' : 'h-5 px-1.5';

  return (
    <div
      className={cn(
        'inline-flex items-center rounded-md border border-line-subtle p-0.5 gap-0.5 shrink-0',
        isGrouped ? 'bg-sunken' : 'bg-raised',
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
          onAddQuickRule(rowKey, domain, 'DIRECT');
        }}
        title={`DOMAIN-SUFFIX,${domain},DIRECT`}
        className={cn(
          btnSize,
          'rounded-sm text-micro font-medium text-text-2 hover:bg-ok-soft hover:text-ok transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50',
        )}
      >
        {isGrouped ? t('connections.grouped.setGlobalDirect') : t('connections.quickRule.direct')}
      </button>
      <button
        type="button"
        disabled={anyBusy}
        onClick={(e) => {
          e.stopPropagation();
          onAddQuickRule(rowKey, domain, proxyTarget);
        }}
        title={`DOMAIN-SUFFIX,${domain},${proxyTarget}`}
        className={cn(
          btnSize,
          'rounded-sm text-micro font-medium text-text-2 hover:bg-accent-soft hover:text-accent transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50',
        )}
      >
        {t('connections.quickRule.proxy')}
      </button>
      <button
        type="button"
        disabled={anyBusy}
        onClick={(e) => {
          e.stopPropagation();
          onAddQuickRule(rowKey, domain, 'REJECT');
        }}
        title={`DOMAIN-SUFFIX,${domain},REJECT`}
        className={cn(
          btnSize,
          'rounded-sm text-micro font-medium text-text-2 hover:bg-err-soft hover:text-err transition-colors cursor-pointer whitespace-nowrap disabled:cursor-not-allowed disabled:opacity-50',
        )}
      >
        {t('connections.quickRule.reject')}
      </button>
    </div>
  );
}

export function TransportBadge({ conn }: { conn: Parameters<typeof connectionTransport>[0] }) {
  const { t } = useI18n();
  const kind = connectionTransport(conn);
  if (!kind) return null;
  const transport = kind === 'transport';
  return (
    <Badge tone="neutral" size="xs" className="shrink-0 gap-1">
      {transport ? t('connections.transport') : 'COMPATIBLE'}
      <HelpTip
        text={transport ? t('connections.transportHint') : GLOSSARY.compatible.summary}
        label={transport ? t('connections.transport') : 'COMPATIBLE'}
      />
    </Badge>
  );
}

export interface ConnectionHostCellProps {
  conn: Parameters<typeof connectionTransport>[0] & {
    host?: string;
    dst_ip?: string;
    dst_port?: string | number;
    process?: string;
  };
  minWidthClass: string;
  maxWidthClass: string;
  pick: (zh: string, en: string) => string;
}

export function ConnectionHostCell({
  conn,
  minWidthClass,
  maxWidthClass,
  pick,
}: ConnectionHostCellProps) {
  const host = conn.host || (conn.dst_ip ? `${conn.dst_ip}:${conn.dst_port}` : pick('目标未知', 'Unknown destination'));
  return (
    <div className={cn(minWidthClass, maxWidthClass)}>
      <div className="flex items-center gap-1.5 min-w-0">
        <span className="font-mono text-text cjk-truncate" title={host}>
          {host}
        </span>
        <TransportBadge conn={conn} />
      </div>
      {conn.process && <div className="text-micro text-text-3 cjk-truncate">{conn.process}</div>}
    </div>
  );
}

export interface RuleLayerCellProps {
  rule: string | undefined | null;
  rulePayload: string | undefined | null;
  layer: RuleSourceLayer | null;
}

export function RuleLayerCell({ rule, rulePayload, layer }: RuleLayerCellProps) {
  const { t } = useI18n();
  const label = formatRuleDisplay(rule, rulePayload);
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
}
