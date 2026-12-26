import type { ReactNode } from 'react';
import { cn } from '../../lib/format';

export interface SettingRowProps {
  title: ReactNode;
  description?: ReactNode;
  icon?: ReactNode;
  control: ReactNode;
  divider?: boolean;
  wrap?: boolean;
  className?: string;
}

/**
 * Unified settings row anatomy: Title + optional concise note on the left,
 * right-aligned control on the right, separated by subtle hairlines instead of nested boxes.
 */
export function SettingRow({
  title,
  description,
  icon,
  control,
  divider = true,
  wrap = true,
  className,
}: SettingRowProps) {
  return (
    <div
      className={cn(
        'flex items-center justify-between gap-4 py-3 min-w-0',
        wrap && 'flex-wrap sm:flex-nowrap',
        divider && 'border-t border-line-subtle',
        className,
      )}
    >
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex items-center gap-2 min-w-0 text-sm font-medium text-text">
          {icon && <span className="shrink-0 text-text-3">{icon}</span>}
          <span className="min-w-0">{title}</span>
        </div>
        {description && (
          <p className="max-w-[68ch] text-xs leading-relaxed text-text-3">
            {description}
          </p>
        )}
      </div>
      <div className="flex max-w-full flex-wrap items-center justify-end gap-2 sm:shrink-0">{control}</div>
    </div>
  );
}
