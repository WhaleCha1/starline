import { ChevronRight, Link2 } from 'lucide-react';
import { useI18n } from '../i18n';
import type { ProxyChainHop, ProxyGroup } from '../types';
import { cn, delayHealthTextClass, resolveDelayHealth } from '../lib/format';
import {
  formatGroupTypeLabel,
  getEffectiveChain,
  parseProxyLabel,
  summarizeChainForCard,
} from '../lib/proxyDisplay';

export interface ChainPathStripProps {
  group: ProxyGroup;
  groupByName: ReadonlyMap<string, ProxyGroup>;
  /** `compact` renders a calm single-line summary for collapsed cards / Home rows.
   *  `interactive` renders clickable hop pills inside the expanded Proxies card. */
  variant: 'compact' | 'interactive';
  /** Currently selected hop group name when `variant === 'interactive'`. */
  activeHopName?: string;
  /** Called when user clicks a switchable hop pill in interactive mode. */
  onSelectHop?: (hop: ProxyChainHop) => void;
  className?: string;
}

export function ChainPathStrip({
  group,
  groupByName,
  variant,
  activeHopName,
  onSelectHop,
  className,
}: ChainPathStripProps) {
  const { locale, t } = useI18n();
  const chain = getEffectiveChain(group, groupByName);
  const summary = summarizeChainForCard(chain, group.now);

  if (variant === 'compact') {
    if (!summary.exitHop) {
      return null;
    }

    const exitMeta = group.member_meta?.[summary.exitHop.name];
    const exitLabel = parseProxyLabel(
      summary.exitHop.name,
      summary.exitHop.type || exitMeta?.type,
    );

    if (summary.hasDialerChain && summary.relayLeafHop) {
      const relayLabel = parseProxyLabel(
        summary.relayLeafHop.name,
        summary.relayLeafHop.type,
      );
      return (
        <div
          className={cn(
            'flex items-center gap-1.5 min-w-0 max-w-full text-xs text-text-3',
            className,
          )}
          title={summary.rawPathTitle}
        >
          <Link2 className="h-3 w-3 shrink-0 text-accent" aria-hidden="true" />
          <span className="text-micro text-text-faint shrink-0">
            {t('proxies.chain.exit')}
          </span>
          <span className="font-medium text-text-2 cjk-truncate min-w-0">
            {exitLabel.cleanName}
          </span>
          {exitLabel.protocol && (
            <span className="font-mono text-micro text-text-faint shrink-0">
              {exitLabel.protocol}
            </span>
          )}
          <span className="inline-flex items-center gap-0.5 rounded-sm bg-accent-soft/50 px-1 py-px text-micro font-medium text-accent shrink-0 whitespace-nowrap">
            <span aria-hidden="true">⇄</span>
            <span>{t('proxies.chain.relay')}</span>
          </span>
          <span className="font-mono text-text-2 cjk-truncate min-w-0">
            {relayLabel.cleanName}
          </span>
        </div>
      );
    }

    if (summary.intermediateGroup && summary.exitHop.name !== summary.intermediateGroup.name) {
      const subLabel = parseProxyLabel(summary.intermediateGroup.name);
      return (
        <div
          className={cn(
            'flex items-center gap-1 min-w-0 max-w-full text-xs text-text-3',
            className,
          )}
          title={summary.rawPathTitle}
        >
          <span className="text-text-2 cjk-truncate min-w-0">
            {subLabel.cleanName}
          </span>
          <ChevronRight className="h-3 w-3 shrink-0 text-text-faint" aria-hidden="true" />
          <span className="font-medium text-accent cjk-truncate min-w-0">
            {exitLabel.cleanName}
          </span>
          {exitLabel.protocol && (
            <span className="font-mono text-micro text-text-faint shrink-0">
              {exitLabel.protocol}
            </span>
          )}
        </div>
      );
    }

    return (
      <div
        className={cn(
          'flex items-center gap-1.5 min-w-0 max-w-full text-xs text-text-3',
          className,
        )}
        title={summary.rawPathTitle || summary.exitHop.name}
      >
        <span
          className={cn(
            'cjk-truncate min-w-0',
            exitLabel.isBuiltin ? 'font-mono text-text-3' : 'font-medium text-accent',
          )}
        >
          {exitLabel.cleanName}
        </span>
        {exitLabel.protocol && (
          <span className="font-mono text-micro text-text-faint shrink-0">
            {exitLabel.protocol}
          </span>
        )}
      </div>
    );
  }

  // Interactive multi-hop switcher inside expanded ProxiesPage card
  if (chain.length <= 1) {
    return null;
  }

  return (
    <div
      className={cn('flex flex-wrap items-center gap-1.5 min-w-0', className)}
      role="group"
      aria-label={t('proxies.chain.pathAria')}
    >
      {chain.map((hop, idx) => {
        const isRelayBoundary =
          idx > 0 && idx - 1 === summary.relayBoundaryIndex;
        const hopParsed = parseProxyLabel(hop.name, hop.type);
        const canSelect = Boolean(
          hop.switchable && groupByName.has(hop.name) && onSelectHop,
        );
        const isSelected = canSelect && activeHopName === hop.name;
        const isRelayExit = hop.kind === 'relay_exit';
        const isGroupHop = hop.kind === 'group';
        const hopTypeText = isGroupHop
          ? formatGroupTypeLabel(hop.type, locale)
          : isRelayExit
            ? t('proxies.chain.exit')
            : hopParsed.protocol;
        const hasDelay = hop.delay_ms > 0;
        const delayTone = delayHealthTextClass(
          resolveDelayHealth(undefined, hop.alive, hop.delay_ms),
        );
        const titleParts = [hop.name];
        if (hop.type) titleParts.push(`(${hop.type})`);
        if (hop.dialer_proxy) titleParts.push(`⇄ ${hop.dialer_proxy}`);
        const tooltip = titleParts.join(' ');

        return (
          <span
            key={`${hop.name}-${idx}`}
            className="inline-flex items-center gap-1.5 min-w-0 max-w-full shrink-0"
          >
            {idx > 0 &&
              (isRelayBoundary ? (
                <span className="inline-flex items-center gap-0.5 rounded-sm border border-accent-border/45 bg-accent-soft/50 px-1.5 py-0.5 text-micro font-medium text-accent whitespace-nowrap shrink-0">
                  <Link2 className="h-2.5 w-2.5 shrink-0" aria-hidden="true" />
                  <span>⇄ {t('proxies.chain.relay')}</span>
                </span>
              ) : (
                <ChevronRight
                  className="h-3 w-3 shrink-0 text-text-faint"
                  aria-hidden="true"
                />
              ))}

            {canSelect ? (
              <button
                type="button"
                aria-pressed={isSelected}
                onClick={() => onSelectHop?.(hop)}
                title={tooltip}
                className={cn(
                  'inline-flex h-7 items-center gap-1.5 rounded-md border px-2 text-xs transition-colors max-w-[240px] cursor-pointer shrink-0',
                  isSelected
                    ? 'border-accent-border/65 bg-selected/85 text-accent shadow-inset-highlight font-medium'
                    : 'starline-glass-chip text-text-2 hover:text-text',
                )}
              >
                <span
                  className={cn(
                    'h-1.5 w-1.5 rounded-full shrink-0',
                    hop.alive ? (isSelected ? 'bg-accent' : 'bg-ok') : 'bg-err',
                  )}
                  aria-hidden="true"
                />
                <span className="cjk-truncate min-w-0">{hopParsed.cleanName}</span>
                {hopTypeText && (
                  <span
                    className={cn(
                      'text-micro shrink-0 whitespace-nowrap',
                      isSelected ? 'text-accent/80' : 'text-text-faint',
                    )}
                  >
                    {hopTypeText}
                  </span>
                )}
              </button>
            ) : (
              <span
                title={tooltip}
                className={cn(
                  'inline-flex h-7 items-center gap-1.5 rounded-md border px-2 text-xs max-w-[220px] shrink-0',
                  isRelayExit
                    ? 'border-accent-border/40 bg-accent-soft/25 text-text'
                    : 'border-line-subtle bg-overlay/25 text-text-2',
                )}
              >
                {isRelayExit && (
                  <Link2 className="h-3 w-3 shrink-0 text-accent" aria-hidden="true" />
                )}
                <span className="cjk-truncate min-w-0 font-mono">
                  {hopParsed.cleanName}
                </span>
                {hopTypeText && (
                  <span className="text-micro text-text-faint shrink-0 whitespace-nowrap">
                    {hopTypeText}
                  </span>
                )}
                {hasDelay && (
                  <span className={cn('font-mono text-micro tabular-nums shrink-0', delayTone)}>
                    {Math.round(hop.delay_ms)}ms
                  </span>
                )}
              </span>
            )}
          </span>
        );
      })}
    </div>
  );
}
