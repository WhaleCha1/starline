import { forwardRef, type ButtonHTMLAttributes } from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { Loader2 } from 'lucide-react';
import { cn } from '../../lib/format';

export const buttonVariants = cva(
  'relative inline-flex items-center justify-center border font-medium whitespace-nowrap shrink-0 cursor-pointer select-none transition-[background-color,border-color,color,box-shadow] duration-150 disabled:bg-sunken/70 disabled:text-text-faint disabled:border-line-subtle disabled:shadow-none disabled:cursor-not-allowed disabled:hover:bg-sunken/70 disabled:hover:text-text-faint disabled:hover:border-line-subtle',
  {
    variants: {
      variant: {
        /** Strictly reserved for the single primary Decide CTA per screen. */
        solid:
          'starline-cta-crystal bg-accent text-on-accent hover:bg-accent-hover',
        primary:
          'border-accent-border/75 bg-accent-soft/60 text-accent shadow-inset-highlight hover:border-accent hover:bg-accent-soft/90',
        secondary:
          'border-line bg-overlay/30 text-text-2 shadow-inset-highlight hover:border-line-strong hover:bg-hover/55 hover:text-text',
        ghost:
          'border-transparent bg-transparent text-text-2 hover:bg-hover/50 hover:text-text',
        danger:
          'border-err-border/75 bg-err-soft/60 text-err shadow-inset-highlight hover:border-err hover:bg-err-soft/85',
      },
      size: {
        xs: 'h-6 gap-1 rounded-sm px-2 text-xs',
        sm: 'h-8 gap-1.5 rounded-md px-2.5 text-xs',
        md: 'h-9 gap-1.5 rounded-md px-3.5 text-xs',
      },
    },
    defaultVariants: {
      variant: 'secondary',
      size: 'sm',
    },
  },
);

export interface ButtonProps
  extends ButtonHTMLAttributes<HTMLButtonElement>,
    VariantProps<typeof buttonVariants> {
  /** Renders a centered spinner overlay while keeping children laid out (Zero-CLS). */
  loading?: boolean;
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size = 'sm', type = 'button', loading = false, disabled, children, ...props }, ref) => {
    const innerGap = size === 'xs' ? 'gap-1' : 'gap-1.5';
    const spinnerSize = size === 'xs' ? 'h-3 w-3' : 'h-3.5 w-3.5';

    return (
      <button
        ref={ref}
        type={type}
        disabled={disabled || loading}
        aria-busy={loading || undefined}
        className={cn(buttonVariants({ variant, size }), className)}
        {...props}
      >
        <span
          className={cn(
            'inline-flex items-center justify-center whitespace-nowrap',
            innerGap,
            loading && 'invisible',
          )}
        >
          {children}
        </span>
        {loading && (
          <span
            className="pointer-events-none absolute inset-0 inline-flex items-center justify-center"
            aria-hidden="true"
          >
            <Loader2 className={cn('animate-spin shrink-0', spinnerSize)} />
          </span>
        )}
      </button>
    );
  },
);

Button.displayName = 'Button';
