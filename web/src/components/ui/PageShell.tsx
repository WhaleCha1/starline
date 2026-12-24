import type { HTMLAttributes, ReactNode } from 'react';
import { cn } from '../../lib/format';

export interface PageShellProps extends HTMLAttributes<HTMLDivElement> {
  /** Apply shared responsive horizontal padding (`px-3 sm:px-5`). Default true. */
  padded?: boolean;
  /** Rail width constraint matching `--layout-content-max` (1480px). Default `rail`. */
  width?: 'rail' | 'full';
}

/**
 * Shared horizontal rail used across Topbar, main content, and footer so left
 * and right edges align pixel-for-pixel across every viewport width.
 */
export function PageShell({
  padded = true,
  width = 'rail',
  className,
  children,
  ...props
}: PageShellProps) {
  return (
    <div
      className={cn(
        'mx-auto w-full min-w-0',
        width === 'rail' && 'max-w-[var(--layout-content-max)]',
        padded && 'px-3 sm:px-5',
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

export interface PageSectionProps extends Omit<HTMLAttributes<HTMLElement>, 'title'> {
  icon?: ReactNode;
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  spacing?: 'sm' | 'md';
}

/**
 * Borderless vertical grouping container to separate sections with rhythm
 * instead of wrapping bordered cards inside another border.
 */
export function PageSection({
  icon,
  title,
  description,
  actions,
  spacing = 'md',
  className,
  children,
  ...props
}: PageSectionProps) {
  const hasHeader = Boolean(title || description || actions || icon);

  return (
    <section
      className={cn(
        'min-w-0',
        spacing === 'sm' ? 'space-y-2.5' : 'space-y-3',
        className,
      )}
      {...props}
    >
      {hasHeader && (
        <div className="flex flex-wrap items-end justify-between gap-3 min-w-0">
          <div className="min-w-0 space-y-0.5">
            {title && (
              <div className="flex items-center gap-2 min-w-0">
                {icon && <span className="text-accent shrink-0">{icon}</span>}
                <h2 className="text-sm font-semibold text-text cjk-label cjk-truncate">
                  {title}
                </h2>
              </div>
            )}
            {description && (
              <p className="text-xs text-text-3 leading-relaxed">{description}</p>
            )}
          </div>
          {actions && (
            <div className="flex flex-wrap items-center gap-2 shrink-0">{actions}</div>
          )}
        </div>
      )}
      {children}
    </section>
  );
}
