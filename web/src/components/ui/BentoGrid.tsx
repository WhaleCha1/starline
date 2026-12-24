import type { HTMLAttributes, ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { ArrowUpRight, type LucideIcon } from 'lucide-react';
import { cn } from '../../lib/format';

export type BentoColumns = '1' | '2' | '3' | '4' | 'hero-split';

const BENTO_COLUMNS_CLASS: Record<BentoColumns, string> = {
  '1': 'grid-cols-1',
  '2': 'grid-cols-1 md:grid-cols-2',
  '3': 'grid-cols-1 md:grid-cols-2 xl:grid-cols-3',
  '4': 'grid-cols-1 sm:grid-cols-2 xl:grid-cols-4',
  'hero-split': 'grid-cols-1 lg:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]',
};

export interface BentoGridProps extends HTMLAttributes<HTMLDivElement> {
  columns?: BentoColumns;
}

/**
 * Equal-height stretch grid (`items-stretch gap-4`). Pair with `Panel` /
 * `ShortcutCard` (`h-full`) so side-by-side blocks terminate on the exact same baseline.
 */
export function BentoGrid({
  columns,
  className,
  children,
  ...props
}: BentoGridProps) {
  return (
    <div
      className={cn(
        'grid items-stretch gap-4 min-w-0',
        columns && BENTO_COLUMNS_CLASS[columns],
        className,
      )}
      {...props}
    >
      {children}
    </div>
  );
}

export interface ShortcutCardProps {
  icon: LucideIcon | ReactNode;
  title: ReactNode;
  description: ReactNode;
  badge?: ReactNode;
  to?: string;
  onClick?: () => void;
  className?: string;
}

function renderIcon(icon: LucideIcon | ReactNode) {
  if (typeof icon === 'function' || (typeof icon === 'object' && icon !== null && 'render' in icon)) {
    const Icon = icon as LucideIcon;
    return <Icon className="h-4 w-4" />;
  }
  return icon;
}

/**
 * Equal-height navigation card without redundant CTA footer text.
 * Uses a subtle top-right hover arrow and strictly clamped 2-line description.
 */
export function ShortcutCard({
  icon,
  title,
  description,
  badge,
  to,
  onClick,
  className,
}: ShortcutCardProps) {
  const classes = cn(
    'group relative flex h-full flex-col justify-between gap-3 rounded-xl border border-line bg-raised p-4 text-left shadow-card transition-colors duration-150 hover:border-accent-border hover:bg-hover/35 min-w-0 cursor-pointer',
    className,
  );

  const inner = (
    <>
      <div className="flex items-start justify-between gap-2 min-w-0">
        <span className="inline-flex h-8 w-8 items-center justify-center rounded-lg bg-accent-soft text-accent shrink-0">
          {renderIcon(icon)}
        </span>
        <div className="flex items-center gap-1.5 shrink-0">
          {badge}
          <ArrowUpRight
            className="h-3.5 w-3.5 text-text-faint opacity-60 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-accent group-hover:opacity-100"
            aria-hidden="true"
          />
        </div>
      </div>

      <div className="space-y-1 min-w-0">
        <div className="text-sm font-semibold text-text group-hover:text-accent transition-colors cjk-label cjk-truncate">
          {title}
        </div>
        <p className="line-clamp-2 text-micro leading-relaxed text-text-3">
          {description}
        </p>
      </div>
    </>
  );

  if (to) {
    return (
      <Link to={to} className={classes}>
        {inner}
      </Link>
    );
  }

  return (
    <button type="button" onClick={onClick} className={classes}>
      {inner}
    </button>
  );
}
