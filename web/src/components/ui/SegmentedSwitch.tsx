import type { ReactNode } from 'react';
import { cn } from '../../lib/format';

export interface SegmentedOption<T extends string> {
  value: T;
  label: ReactNode;
  badge?: ReactNode;
  icon?: ReactNode;
  disabled?: boolean;
  title?: string;
}

export interface SegmentedSwitchProps<T extends string> {
  value: T;
  options: ReadonlyArray<SegmentedOption<T>>;
  onChange: (value: T) => void;
  ariaLabel: string;
  size?: 'sm' | 'md';
  variant?: 'default' | 'glass';
  disabled?: boolean;
  className?: string;
}

export function SegmentedSwitch<T extends string>({
  value,
  options,
  onChange,
  ariaLabel,
  size = 'md',
  variant = 'default',
  disabled = false,
  className,
}: SegmentedSwitchProps<T>) {
  const isGlass = variant === 'glass';
  return (
    <div
      role="radiogroup"
      aria-label={ariaLabel}
      className={cn(
        'inline-flex items-center gap-0.5 rounded-md p-0.5 shrink-0',
        isGlass ? 'starline-glass-control h-7' : 'seg-track',
        className,
      )}
    >
      {options.map((opt) => {
        const selected = opt.value === value;
        const isDisabled = disabled || Boolean(opt.disabled);
        return (
          <button
            key={opt.value}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={isDisabled}
            title={opt.title}
            onClick={() => {
              if (!isDisabled && opt.value !== value) {
                onChange(opt.value);
              }
            }}
            className={cn(
              'inline-flex items-center justify-center gap-1.5 rounded-sm font-medium transition-[background-color,color,box-shadow] duration-150 whitespace-nowrap shrink-0 cursor-pointer',
              isGlass
                ? 'h-full px-2 text-micro'
                : size === 'sm'
                  ? 'h-6 px-2 text-micro'
                  : 'h-7 px-2.5 text-xs',
              selected
                ? cn(isGlass ? 'starline-glass-control-active' : 'seg-thumb', 'text-text')
                : 'text-text-2 hover:text-text',
              isDisabled && 'opacity-50 cursor-not-allowed hover:text-text-2',
            )}
          >
            {opt.icon && <span className={cn('shrink-0', selected && 'text-accent')}>{opt.icon}</span>}
            <span>{opt.label}</span>
            {opt.badge !== undefined && (
              <span
                className={cn(
                  'rounded px-1 font-mono text-micro tabular-nums',
                  selected ? 'bg-canvas/50 text-accent' : 'bg-sunken/70 text-text-3',
                )}
              >
                {opt.badge}
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}
