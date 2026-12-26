import * as SwitchPrimitive from '@radix-ui/react-switch';
import { cn } from '../../lib/format';

export interface SwitchProps {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
  ariaLabel: string;
  id?: string;
  size?: 'sm' | 'md';
  className?: string;
}

/**
 * Shared accessible toggle switch using Radix UI Switch and semantic tokens.
 * Uses explicit property transitions (never transition-all) for crisp Zero-CLS feedback.
 */
export function Switch({
  checked,
  onCheckedChange,
  disabled = false,
  ariaLabel,
  id,
  size = 'md',
  className,
}: SwitchProps) {
  const isSm = size === 'sm';
  return (
    <SwitchPrimitive.Root
      id={id}
      checked={checked}
      disabled={disabled}
      onCheckedChange={onCheckedChange}
      aria-label={ariaLabel}
      className={cn(
        'relative inline-flex shrink-0 items-center rounded-full border transition-colors duration-150',
        "after:absolute after:inset-x-0 after:content-['']",
        isSm ? 'h-4 w-8 after:-inset-y-1.5' : 'h-5 w-9 after:-inset-y-1',
        disabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer',
        checked
          ? 'border-accent-border bg-accent'
          : 'border-line-control bg-sunken hover:border-text-faint',
        className,
      )}
    >
      <SwitchPrimitive.Thumb
        className={cn(
          'block rounded-full shadow-card transition-transform duration-150',
          isSm ? 'h-3 w-3' : 'h-3.5 w-3.5',
          checked
            ? cn('bg-on-accent', isSm ? 'translate-x-[17px]' : 'translate-x-[18px]')
            : 'translate-x-[2px] bg-text-2',
        )}
      />
    </SwitchPrimitive.Root>
  );
}
