import type { HTMLAttributes, ReactNode } from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '../../lib/format';

export const panelVariants = cva(
  'flex h-full flex-col min-w-0 rounded-xl border transition-colors duration-150',
  {
    variants: {
      surface: {
        raised: 'border-line starline-specular-edge',
        sunken: 'border-line-subtle starline-glass-trough',
        overlay: 'border-line-strong starline-glass-overlay',
      },
      padding: {
        none: 'p-0',
        sm: 'p-3 sm:p-4',
        md: 'p-4 sm:p-5',
      },
      interactive: {
        true: 'hover:border-accent-border hover:bg-hover/35',
        false: '',
      },
    },
    defaultVariants: {
      surface: 'raised',
      padding: 'md',
      interactive: false,
    },
  },
);

export interface PanelProps
  extends HTMLAttributes<HTMLDivElement>,
    VariantProps<typeof panelVariants> {}

/**
 * Primary surface container. Keeps `h-full flex flex-col` so sibling panels in
 * stretch grids end on the exact same bottom pixel.
 */
export function Panel({
  surface,
  padding,
  interactive,
  className,
  children,
  ...props
}: PanelProps) {
  return (
    <div
      className={cn(panelVariants({ surface, padding, interactive }), className)}
      {...props}
    >
      {children}
    </div>
  );
}

export interface PanelHeaderProps extends Omit<HTMLAttributes<HTMLDivElement>, 'title'> {
  icon?: ReactNode;
  title: ReactNode;
  subtitle?: ReactNode;
  meta?: ReactNode;
  actions?: ReactNode;
  /** Render a hairline bottom divider separating header from body content. */
  bordered?: boolean;
  /** Add standard horizontal/top padding when used inside `<Panel padding="none">`. */
  padded?: boolean;
}

export function PanelHeader({
  icon,
  title,
  subtitle,
  meta,
  actions,
  bordered = false,
  padded = false,
  className,
  ...props
}: PanelHeaderProps) {
  return (
    <div
      className={cn(
        'flex flex-wrap items-center justify-between gap-2.5 min-w-0 shrink-0',
        bordered && 'border-b border-line-subtle pb-3',
        padded && (bordered ? 'px-4 py-3' : 'px-4 pt-4 pb-2'),
        className,
      )}
      {...props}
    >
      <div className="flex items-center gap-2 min-w-0 flex-1">
        {icon && <span className="text-accent shrink-0">{icon}</span>}
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2 min-w-0">
            <h3 className="text-sm font-semibold text-text cjk-label cjk-truncate">
              {title}
            </h3>
            {meta && <span className="shrink-0">{meta}</span>}
          </div>
          {subtitle && (
            <p className="mt-0.5 text-micro text-text-3 cjk-truncate">{subtitle}</p>
          )}
        </div>
      </div>

      {actions && (
        <div className="flex flex-wrap items-center gap-2 shrink-0">{actions}</div>
      )}
    </div>
  );
}
