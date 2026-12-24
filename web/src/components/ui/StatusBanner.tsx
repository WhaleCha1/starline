import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import {
  ArrowRight,
  CheckCircle2,
  Info,
  ShieldAlert,
  WifiOff,
  XCircle,
} from 'lucide-react';
import { cn } from '../../lib/format';
import { Badge, type BadgeTone } from './Badge';

export type StatusBannerTone = 'ok' | 'warn' | 'err' | 'offline' | 'info';

export interface StatusBannerReason {
  label: ReactNode;
  to?: string;
  onClick?: () => void;
  tone?: BadgeTone;
}

export interface StatusBannerProps {
  tone: StatusBannerTone;
  icon?: ReactNode;
  title: ReactNode;
  badge?: ReactNode;
  summary?: ReactNode;
  reasons?: StatusBannerReason[];
  actions?: ReactNode;
  children?: ReactNode;
  className?: string;
}

const TONE_META: Record<
  StatusBannerTone,
  {
    icon: typeof CheckCircle2;
    iconBox: string;
    containerBorder: string;
    defaultReasonTone: BadgeTone;
  }
> = {
  ok: {
    icon: CheckCircle2,
    iconBox: 'border-ok-border bg-ok-soft text-ok',
    containerBorder: 'border-line',
    defaultReasonTone: 'ok',
  },
  warn: {
    icon: ShieldAlert,
    iconBox: 'border-warn-border bg-warn-soft text-warn',
    containerBorder: 'border-warn-border',
    defaultReasonTone: 'warn',
  },
  err: {
    icon: XCircle,
    iconBox: 'border-err-border bg-err-soft text-err',
    containerBorder: 'border-err-border',
    defaultReasonTone: 'err',
  },
  offline: {
    icon: WifiOff,
    iconBox: 'border-err-border bg-err-soft text-err',
    containerBorder: 'border-err-border',
    defaultReasonTone: 'err',
  },
  info: {
    icon: Info,
    iconBox: 'border-info-border bg-info-soft text-info',
    containerBorder: 'border-line',
    defaultReasonTone: 'info',
  },
};

const REASON_LINK_TONE: Record<BadgeTone, string> = {
  neutral: 'border-line-subtle bg-sunken text-text-2 hover:border-line-strong hover:text-text',
  accent: 'border-accent-border bg-accent-soft text-accent hover:border-accent',
  ok: 'border-ok-border bg-ok-soft text-ok hover:border-ok',
  warn: 'border-warn-border bg-warn-soft text-warn hover:border-warn',
  err: 'border-err-border bg-err-soft text-err hover:border-err',
  drift: 'border-drift-border bg-drift-soft text-drift hover:border-drift',
  info: 'border-info-border bg-info-soft text-info hover:border-info',
};

/**
 * High-signal health banner listing concrete clickable attention reasons
 * instead of vague filler status copy.
 */
export function StatusBanner({
  tone,
  icon,
  title,
  badge,
  summary,
  reasons,
  actions,
  children,
  className,
}: StatusBannerProps) {
  const meta = TONE_META[tone];
  const DefaultIcon = meta.icon;

  return (
    <section
      role="status"
      aria-live="polite"
      className={cn(
        'rounded-xl border bg-raised shadow-card p-4 sm:p-5 space-y-3 min-w-0',
        meta.containerBorder,
        className,
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-4 min-w-0">
        <div className="flex items-start gap-3.5 min-w-0 flex-1">
          <span
            className={cn(
              'inline-flex h-10 w-10 items-center justify-center rounded-xl border shrink-0',
              meta.iconBox,
            )}
          >
            {icon ?? <DefaultIcon className="h-5 w-5" />}
          </span>

          <div className="space-y-1 min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2 min-w-0">
              <h2 className="text-base font-semibold text-text cjk-label">{title}</h2>
              {badge}
            </div>

            {summary && (
              <p className="text-xs text-text-3 leading-relaxed">{summary}</p>
            )}

            {reasons && reasons.length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 pt-1">
                {reasons.map((reason, idx) => {
                  const rTone = reason.tone ?? meta.defaultReasonTone;
                  const chipClass = cn(
                    'inline-flex h-6 items-center gap-1 rounded-sm border px-2 text-micro font-medium whitespace-nowrap transition-colors duration-150 cursor-pointer',
                    REASON_LINK_TONE[rTone],
                  );
                  if (reason.to) {
                    return (
                      <Link key={idx} to={reason.to} className={chipClass}>
                        <span>{reason.label}</span>
                        <ArrowRight className="h-3 w-3 shrink-0 opacity-80" />
                      </Link>
                    );
                  }
                  if (reason.onClick) {
                    return (
                      <button
                        key={idx}
                        type="button"
                        onClick={reason.onClick}
                        className={chipClass}
                      >
                        <span>{reason.label}</span>
                        <ArrowRight className="h-3 w-3 shrink-0 opacity-80" />
                      </button>
                    );
                  }
                  return (
                    <Badge key={idx} tone={rTone} size="xs">
                      {reason.label}
                    </Badge>
                  );
                })}
              </div>
            )}
          </div>
        </div>

        {actions && (
          <div className="flex flex-wrap items-center gap-2 shrink-0">{actions}</div>
        )}
      </div>

      {children && (
        <div className="border-t border-line-subtle pt-3 min-w-0">{children}</div>
      )}
    </section>
  );
}
