import type { HTMLAttributes } from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '../../lib/format';

export const badgeVariants = cva(
  'inline-flex items-center border font-medium leading-none whitespace-nowrap shrink-0 select-none',
  {
    variants: {
      tone: {
        neutral: 'border-line-subtle bg-overlay/30 text-text-2',
        accent: 'border-accent-border/55 bg-accent-soft/45 text-accent',
        ok: 'border-ok-border/50 bg-ok-soft/45 text-ok',
        warn: 'border-warn-border/50 bg-warn-soft/45 text-warn',
        err: 'border-err-border/55 bg-err-soft/50 text-err',
        drift: 'border-drift-border/55 bg-drift-soft/50 text-drift',
        info: 'border-info-border/50 bg-info-soft/45 text-info',
      },
      size: {
        xs: 'h-5 gap-1 rounded-sm px-1.5 text-micro',
        sm: 'h-6 gap-1.5 rounded-md px-2 text-xs',
      },
    },
    defaultVariants: {
      tone: 'neutral',
      size: 'xs',
    },
  },
);

export type BadgeTone = NonNullable<VariantProps<typeof badgeVariants>['tone']>;

const DOT_TONE_CLASS: Record<BadgeTone, string> = {
  neutral: 'bg-text-3',
  accent: 'bg-accent',
  ok: 'bg-ok',
  warn: 'bg-warn',
  err: 'bg-err',
  drift: 'bg-drift',
  info: 'bg-info',
};

export interface BadgeProps
  extends HTMLAttributes<HTMLSpanElement>,
    VariantProps<typeof badgeVariants> {
  dot?: boolean;
  mono?: boolean;
}

export function Badge({
  tone = 'neutral',
  size,
  dot = false,
  mono = false,
  className,
  children,
  ...props
}: BadgeProps) {
  const resolvedTone = tone ?? 'neutral';

  return (
    <span
      className={cn(
        badgeVariants({ tone: resolvedTone, size }),
        mono && 'font-mono tabular-nums',
        className,
      )}
      {...props}
    >
      {dot && (
        <span
          className={cn('h-1.5 w-1.5 rounded-full shrink-0', DOT_TONE_CLASS[resolvedTone])}
          aria-hidden="true"
        />
      )}
      {children}
    </span>
  );
}
