import { cn } from '../../lib/format';

export type StatusPillState = 'live' | 'degraded' | 'offline' | 'reconnecting' | 'replay';

export interface StatusPillProps {
  state: StatusPillState;
  label?: string;
  /** Labels reserved in the overlapping grid stack so width never shifts (Zero-CLS). */
  reserveLabels?: string[];
  className?: string;
}

const DEFAULT_LABELS: Record<StatusPillState, string> = {
  live: 'Mihomo 实时',
  degraded: '控制口断开',
  offline: '守护进程离线',
  reconnecting: '重连中',
  replay: '历史回放',
};

const STATE_STYLES: Record<StatusPillState, string> = {
  live: 'bg-ok-soft/45 text-ok border-ok-border/45',
  degraded: 'bg-warn-soft/45 text-warn border-warn-border/45',
  offline: 'bg-err-soft/50 text-err border-err-border/50',
  reconnecting: 'bg-warn-soft/45 text-warn border-warn-border/45',
  replay: 'bg-info-soft/45 text-info border-info-border/45',
};

const DOT_STYLES: Record<StatusPillState, string> = {
  live: 'bg-ok dot-pulse',
  degraded: 'bg-warn',
  offline: 'bg-err',
  reconnecting: 'bg-warn',
  replay: 'bg-info',
};

export function StatusPill({
  state,
  label,
  reserveLabels = ['Mihomo 实时', '控制口断开', '守护进程离线'],
  className,
}: StatusPillProps) {
  const activeLabel = label ?? DEFAULT_LABELS[state];
  const allLabels = reserveLabels.includes(activeLabel)
    ? reserveLabels
    : [...reserveLabels, activeLabel];

  return (
    <span
      role="status"
      aria-live="polite"
      className={cn(
        'inline-flex items-center gap-1.5 h-6 rounded-full border px-2.5 text-micro font-medium whitespace-nowrap shrink-0 select-none',
        STATE_STYLES[state],
        className,
      )}
    >
      {state === 'offline' ? (
        <span className="fail-cross text-err" aria-hidden="true" />
      ) : (
        <span
          className={cn('h-1.5 w-1.5 rounded-full shrink-0', DOT_STYLES[state])}
          aria-hidden="true"
        />
      )}
      <span className="live-pill-stack">
        {allLabels.map((item) => (
          <span
            key={item}
            className={item === activeLabel ? 'opacity-100' : 'invisible select-none'}
            aria-hidden={item !== activeLabel}
          >
            {item}
          </span>
        ))}
      </span>
    </span>
  );
}
