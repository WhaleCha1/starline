import type { ReactNode } from 'react';
import { useI18n } from '../../i18n';
import { cn } from '../../lib/format';

export type KpiTone = 'default' | 'ok' | 'warn' | 'err' | 'drift' | 'accent';

export interface KpiItem {
  id?: string;
  label: ReactNode;
  value: string | number;
  unit?: string;
  hint?: ReactNode;
  tone?: KpiTone;
  /** Render colorblind-safe × marker next to value or hint */
  failMark?: boolean;
  /** Optional inline delta/extra slot */
  meta?: ReactNode;
  title?: string;
  onClick?: () => void;
}

export interface KpiSlabProps {
  items: KpiItem[];
  columns?: 2 | 3 | 4;
  loading?: boolean;
  compact?: boolean;
  className?: string;
}

const VALUE_TONE_CLASS: Record<KpiTone, string> = {
  default: 'text-text',
  ok: 'text-ok',
  warn: 'text-warn',
  err: 'text-err',
  drift: 'text-drift',
  accent: 'text-accent',
};

export function KpiSlab({
  items,
  columns = 4,
  loading = false,
  compact = false,
  className,
}: KpiSlabProps) {
  const { t } = useI18n();
  return (
    <div
      className={cn('kpi-slab starline-glint-mid', className)}
      data-cols={columns}
      role="region"
      aria-label={t('common.keyMetrics')}
    >
      {items.map((item, idx) => {
        const tone = item.tone ?? 'default';
        const key = item.id ?? (typeof item.label === 'string' ? `${item.label}-${idx}` : `kpi-${idx}`);
        const inner = (
          <>
            <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 min-w-0">
              <span className="text-micro font-medium text-text-3 cjk-label cjk-truncate">
                {item.label}
              </span>
              {item.meta && (
                <span className="text-micro font-mono tabular-nums text-text-3 shrink-0 whitespace-nowrap">
                  {item.meta}
                </span>
              )}
            </div>

            {loading ? (
              <div className="mt-2 h-7 w-20 rounded-sm bg-overlay/45 animate-pulse" />
            ) : (
              <div className="mt-2 flex items-baseline gap-1.5 min-w-0">
                {item.failMark && (
                  <span
                    className={cn(
                      'fail-cross self-center',
                      tone === 'drift' ? 'text-drift' : 'text-err',
                    )}
                    aria-hidden="true"
                  />
                )}
                <span
                  className={cn(
                    compact ? 'text-title font-semibold' : 'text-kpi font-semibold',
                    'font-mono tabular-nums leading-none tracking-tight',
                    VALUE_TONE_CLASS[tone],
                  )}
                >
                  {item.value}
                </span>
                {item.unit && (
                  <span className="text-xs font-normal text-text-3 shrink-0">
                    {item.unit}
                  </span>
                )}
              </div>
            )}

            {item.hint && (
              <div className="mt-1.5 text-micro text-text-faint cjk-truncate">
                {item.hint}
              </div>
            )}
          </>
        );

        const cellClass = cn(
          'kpi-cell flex flex-col justify-between min-w-0 text-left',
          compact ? 'px-3.5 py-2.5' : 'px-5 py-4 sm:px-6 sm:py-5',
          item.onClick && 'hover:bg-hover/30 transition-colors cursor-pointer',
        );

        if (item.onClick) {
          return (
            <button
              key={key}
              type="button"
              title={item.title}
              onClick={item.onClick}
              className={cellClass}
            >
              {inner}
            </button>
          );
        }

        return (
          <div key={key} title={item.title} className={cellClass}>
            {inner}
          </div>
        );
      })}
    </div>
  );
}
