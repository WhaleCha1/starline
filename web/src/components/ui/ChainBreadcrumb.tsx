import { useState } from 'react';
import * as Tooltip from '@radix-ui/react-tooltip';
import { ChevronRight } from 'lucide-react';
import type { IsolationStatus } from '../../types';
import { cn, collapseChain } from '../../lib/format';

export interface ChainBreadcrumbProps {
  chain: string[] | undefined | null;
  isolation?: IsolationStatus;
  /** Collapse chains longer than 2 hops to `首跳 › … › 末跳` by default. */
  collapsible?: boolean;
  defaultExpanded?: boolean;
  className?: string;
}

const ISOLATION_META: Record<
  IsolationStatus,
  { label: string; className: string }
> = {
  isolated: {
    label: '策略隔离',
    className: 'bg-ok-soft text-ok border-ok-border',
  },
  mixed: {
    label: '混流链路',
    className: 'bg-warn-soft text-warn border-warn-border',
  },
  direct: {
    label: '直连',
    className: 'bg-info-soft text-info border-info-border',
  },
  unknown: {
    label: '未判定',
    className: 'bg-sunken text-text-3 border-line-subtle',
  },
};

export function ChainBreadcrumb({
  chain,
  isolation,
  collapsible = true,
  defaultExpanded = false,
  className,
}: ChainBreadcrumbProps) {
  const [expanded, setExpanded] = useState(defaultExpanded);
  const hops = chain ?? [];

  if (hops.length === 0) {
    return <span className={cn('text-xs text-text-faint', className)}>—</span>;
  }

  const canCollapse = collapsible && hops.length > 2;
  const shown = canCollapse && !expanded ? collapseChain(hops) : hops;
  const fullText = hops.join(' › ');
  const isoMeta = isolation ? ISOLATION_META[isolation] : null;

  const content = (
    <span
      className={cn(
        'inline-flex items-center flex-wrap gap-x-1 gap-y-0.5 text-micro leading-snug min-w-0 max-w-full',
        className,
      )}
    >
      {isoMeta && (
        <span
          className={cn(
            'inline-flex items-center h-4 rounded-sm border px-1.5 mr-1 text-micro font-medium whitespace-nowrap shrink-0',
            isoMeta.className,
          )}
        >
          {isoMeta.label}
        </span>
      )}
      {shown.map((hop, idx) => {
        const isEllipsis = hop === '…' && canCollapse && !expanded;
        const isTail = idx === shown.length - 1;
        return (
          <span
            key={`${hop}-${idx}`}
            className="inline-flex items-center gap-0.5 min-w-0 max-w-full"
          >
            {idx > 0 && (
              <ChevronRight className="h-3 w-3 text-text-faint shrink-0" aria-hidden="true" />
            )}
            {isEllipsis ? (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  setExpanded(true);
                }}
                aria-label={`展开完整代理链（${hops.length} 跳）`}
                className="inline-flex items-center rounded-sm bg-sunken border border-line-subtle px-1 font-mono text-text-3 hover:text-text hover:border-line-strong cursor-pointer shrink-0"
              >
                …
              </button>
            ) : (
              <span
                className={cn(
                  'font-mono cjk-truncate max-w-[200px]',
                  isTail ? 'text-accent font-medium' : 'text-text-2',
                )}
              >
                {hop}
              </span>
            )}
          </span>
        );
      })}
      {canCollapse && expanded && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            setExpanded(false);
          }}
          className="ml-1 text-micro text-text-faint hover:text-text-2 cursor-pointer shrink-0"
        >
          收起
        </button>
      )}
    </span>
  );

  if (!canCollapse) return content;

  return (
    <Tooltip.Provider delayDuration={240}>
      <Tooltip.Root>
        <Tooltip.Trigger asChild>{content}</Tooltip.Trigger>
        <Tooltip.Portal>
          <Tooltip.Content
            sideOffset={6}
            className="z-popover max-w-[420px] rounded-md border border-line bg-overlay px-2.5 py-1.5 font-mono text-micro text-text shadow-float break-all"
          >
            {fullText}
            <Tooltip.Arrow className="fill-line" />
          </Tooltip.Content>
        </Tooltip.Portal>
      </Tooltip.Root>
    </Tooltip.Provider>
  );
}
