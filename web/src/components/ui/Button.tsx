import { forwardRef, type ButtonHTMLAttributes } from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '../../lib/format';

export const buttonVariants = cva(
  'inline-flex items-center justify-center border font-medium whitespace-nowrap shrink-0 cursor-pointer select-none transition-colors duration-150 disabled:opacity-55 disabled:pointer-events-none',
  {
    variants: {
      variant: {
        primary:
          'border-accent-border bg-accent-soft text-accent hover:border-accent hover:bg-selected',
        secondary:
          'border-line bg-sunken text-text-2 hover:border-line-strong hover:bg-hover hover:text-text',
        ghost:
          'border-transparent bg-transparent text-text-2 hover:bg-hover/70 hover:text-text',
        danger:
          'border-err-border bg-err-soft text-err hover:border-err hover:bg-err-soft/80',
      },
      size: {
        xs: 'h-6 gap-1 rounded-sm px-2 text-micro',
        sm: 'h-8 gap-1.5 rounded-md px-2.5 text-xs',
        md: 'h-9 gap-1.5 rounded-lg px-3.5 text-xs',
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
    VariantProps<typeof buttonVariants> {}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, type = 'button', ...props }, ref) => {
    return (
      <button
        ref={ref}
        type={type}
        className={cn(buttonVariants({ variant, size }), className)}
        {...props}
      />
    );
  },
);

Button.displayName = 'Button';
