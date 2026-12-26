import * as SelectPrimitive from '@radix-ui/react-select';
import { Check, ChevronDown, ChevronUp } from 'lucide-react';
import { useI18n } from '../../i18n';
import { cn } from '../../lib/format';

/**
 * Sentinel mapped transparently for empty-string option values (e.g. "全部").
 * Radix Select treats `value=""` as "no selection / show placeholder", so
 * empty options cannot be passed directly to SelectPrimitive.Item.
 */
const EMPTY_SENTINEL = '__starline_empty__';

export interface SelectOption {
  value: string;
  label: string;
  disabled?: boolean;
}

export interface SelectProps {
  value: string;
  onValueChange: (value: string) => void;
  options: ReadonlyArray<SelectOption>;
  placeholder?: string;
  disabled?: boolean;
  size?: 'sm' | 'md';
  ariaLabel?: string;
  className?: string;
}

export function Select({
  value,
  onValueChange,
  options,
  placeholder,
  disabled = false,
  size = 'md',
  ariaLabel,
  className,
}: SelectProps) {
  const { t } = useI18n();
  const resolvedPlaceholder = placeholder ?? t('common.selectPlaceholder');
  const hasEmptyOption = options.some((opt) => opt.value === '');
  const radixValue =
    value === ''
      ? hasEmptyOption
        ? EMPTY_SENTINEL
        : undefined
      : value;

  return (
    <SelectPrimitive.Root
      value={radixValue}
      onValueChange={(next) => {
        onValueChange(next === EMPTY_SENTINEL ? '' : next);
      }}
      disabled={disabled}
    >
      <SelectPrimitive.Trigger
        aria-label={ariaLabel}
        className={cn(
          'inline-flex items-center justify-between gap-2 border border-line bg-overlay/25 shadow-inset-highlight font-medium text-text rounded-md whitespace-nowrap cursor-pointer transition-[background-color,border-color,color,box-shadow] duration-150',
          'hover:border-line-strong hover:bg-hover/45',
          'data-[state=open]:border-focus data-[state=open]:ring-1 data-[state=open]:ring-focus',
          'data-[placeholder]:text-text-faint',
          'disabled:bg-sunken/70 disabled:text-text-faint disabled:border-line-subtle disabled:shadow-none disabled:cursor-not-allowed',
          size === 'sm' ? 'h-7 px-2.5 text-xs min-w-[96px]' : 'h-8 px-3 text-xs min-w-[120px]',
          className,
        )}
      >
        <SelectPrimitive.Value placeholder={resolvedPlaceholder} className="cjk-truncate" />
        <SelectPrimitive.Icon asChild>
          <ChevronDown className="h-3.5 w-3.5 text-text-3 shrink-0" aria-hidden="true" />
        </SelectPrimitive.Icon>
      </SelectPrimitive.Trigger>

      <SelectPrimitive.Portal>
        <SelectPrimitive.Content
          position="popper"
          sideOffset={4}
          className={cn(
            'z-tooltip min-w-[var(--radix-select-trigger-width)] max-h-[var(--radix-select-content-available-height)] overflow-hidden rounded-lg border starline-glass-overlay text-text shadow-float',
          )}
        >
          <SelectPrimitive.ScrollUpButton className="flex h-6 items-center justify-center text-text-3 cursor-default">
            <ChevronUp className="h-3.5 w-3.5" aria-hidden="true" />
          </SelectPrimitive.ScrollUpButton>

          <SelectPrimitive.Viewport className="max-h-[280px] overflow-y-auto overscroll-contain p-1">
            {options.map((opt) => {
              const itemValue = opt.value === '' ? EMPTY_SENTINEL : opt.value;
              return (
                <SelectPrimitive.Item
                  key={itemValue}
                  value={itemValue}
                  disabled={opt.disabled}
                  className={cn(
                    'relative flex items-center gap-2 rounded-md py-1.5 pl-7 pr-2.5 text-xs text-text-2 outline-none select-none cursor-pointer transition-colors',
                    'data-[highlighted]:bg-selected/75 data-[highlighted]:text-text',
                    'data-[state=checked]:text-text',
                    'data-[disabled]:text-text-faint data-[disabled]:cursor-not-allowed data-[disabled]:data-[highlighted]:bg-transparent',
                  )}
                >
                  <span className="absolute left-2 inline-flex h-3.5 w-3.5 items-center justify-center">
                    <SelectPrimitive.ItemIndicator>
                      <Check className="h-3.5 w-3.5 text-accent" aria-hidden="true" />
                    </SelectPrimitive.ItemIndicator>
                  </span>
                  <SelectPrimitive.ItemText className="cjk-truncate">
                    {opt.label}
                  </SelectPrimitive.ItemText>
                </SelectPrimitive.Item>
              );
            })}
          </SelectPrimitive.Viewport>

          <SelectPrimitive.ScrollDownButton className="flex h-6 items-center justify-center text-text-3 cursor-default">
            <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
          </SelectPrimitive.ScrollDownButton>
        </SelectPrimitive.Content>
      </SelectPrimitive.Portal>
    </SelectPrimitive.Root>
  );
}
