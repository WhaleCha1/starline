import { useId } from 'react';
import { cn } from '../../lib/format';

/**
 * Canonical geometric Starline brand mark (synchronized with desktop .ico & favicon):
 * Slender concave 4-point Polaris star intersected by a -40deg translucent orbital arc
 * and upper-right satellite pearl. Pure currentColor / CSS tokens (zero raw colors).
 */
export function StarlineMark({ className }: { className?: string }) {
  const uid = useId();
  const starGradId = `starline-star-${uid}`;
  const orbitGradId = `starline-orbit-${uid}`;

  return (
    <svg
      viewBox="0 0 28 28"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={cn('h-6 w-6 shrink-0', className)}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={starGradId} x1="6" y1="4" x2="22" y2="24" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="currentColor" stopOpacity="1" />
          <stop offset="100%" stopColor="currentColor" stopOpacity="0.68" />
        </linearGradient>
        <linearGradient id={orbitGradId} x1="4" y1="22" x2="24" y2="6" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="currentColor" stopOpacity="0.32" />
          <stop offset="55%" stopColor="currentColor" stopOpacity="0.86" />
          <stop offset="100%" stopColor="currentColor" stopOpacity="0.45" />
        </linearGradient>
      </defs>

      {/* Back half of slanted orbital ring (-40 deg) */}
      <ellipse
        cx="14"
        cy="14"
        rx="10.8"
        ry="4.2"
        transform="rotate(-40 14 14)"
        stroke={`url(#${orbitGradId})`}
        strokeWidth="1.45"
      />

      {/* Slender concave 4-point Polaris star */}
      <path
        d="M14 3.4 Q15.35 12.65 24.6 14 Q15.35 15.35 14 24.6 Q12.65 15.35 3.4 14 Q12.65 12.65 14 3.4 Z"
        fill={`url(#${starGradId})`}
      />

      {/* Crisp center glass highlight */}
      <circle cx="14" cy="14" r="1.45" fill="currentColor" fillOpacity="0.35" />

      {/* Upper-right satellite pearl dot on orbital trajectory */}
      <circle cx="20.4" cy="7.5" r="1.65" fill="currentColor" />
    </svg>
  );
}

export function HeroOrbitMotif({ className }: { className?: string }) {
  const aura = useId();
  return (
    <svg
      aria-hidden="true"
      className={cn('pointer-events-none text-accent', className)}
      viewBox="0 0 250 126"
      fill="none"
    >
      <defs>
        <radialGradient id={aura}>
          <stop stopColor="currentColor" stopOpacity=".14" />
          <stop offset="1" stopColor="currentColor" stopOpacity="0" />
        </radialGradient>
      </defs>
      <ellipse cx="156" cy="44" rx="120" ry="80" fill={`url(#${aura})`} />
      <g transform="rotate(-24 160 48)" stroke="currentColor" strokeWidth=".8">
        <ellipse cx="160" cy="48" rx="115" ry="29" opacity=".32" />
        <ellipse cx="160" cy="48" rx="140" ry="46" opacity=".16" strokeDasharray="2 5" />
        <circle cx="91" cy="71.2" r="2.6" fill="currentColor" />
        <circle cx="91" cy="71.2" r="6" opacity=".28" />
      </g>
      <path d="M160 30 Q162 46 178 48 Q162 50 160 66 Q158 50 142 48 Q158 46 160 30Z" fill="currentColor" />
      <path d="M100 22v8m-4-4h8m104 55v6m-3-3h6" stroke="currentColor" opacity=".64" />
    </svg>
  );
}

export type EmptyGlyphVariant = 'standby' | 'profiles' | 'proxies' | 'calm';

/**
 * Restrained 44x44 geometric glass-orbit micro-illustrations for empty states.
 * 100% token-driven so light and dark themes remain seamless.
 */
export function EmptyStateGlyph({
  variant,
  className,
}: {
  variant: EmptyGlyphVariant;
  className?: string;
}) {
  const uid = useId();
  const plateGradId = `empty-plate-${uid}`;

  return (
    <svg
      viewBox="0 0 44 44"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={cn('h-11 w-11 shrink-0', className)}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={plateGradId} x1="6" y1="4" x2="38" y2="40" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="var(--surface-overlay)" stopOpacity="0.92" />
          <stop offset="100%" stopColor="var(--surface-sunken)" stopOpacity="0.8" />
        </linearGradient>
      </defs>

      {/* Translucent frosted glass tile backdrop */}
      <rect
        x="2"
        y="2"
        width="40"
        height="40"
        rx="10"
        fill={`url(#${plateGradId})`}
        stroke="var(--border-default)"
        strokeWidth="1"
      />
      <rect
        x="3"
        y="3"
        width="38"
        height="38"
        rx="9"
        stroke="var(--accent-orbit-faint)"
        strokeWidth="0.75"
      />

      {variant === 'standby' && (
        <>
          <ellipse
            cx="22"
            cy="22"
            rx="12.5"
            ry="5.2"
            transform="rotate(-32 22 22)"
            stroke="var(--text-tertiary)"
            strokeWidth="1.2"
            strokeDasharray="2.5 3"
          />
          <path
            d="M22 12.5 Q23.3 20.7 31.5 22 Q23.3 23.3 22 31.5 Q20.7 23.3 12.5 22 Q20.7 20.7 22 12.5 Z"
            fill="var(--accent-primary)"
            fillOpacity="0.24"
            stroke="var(--accent-primary)"
            strokeWidth="1.15"
            strokeLinejoin="round"
          />
          <circle cx="30.5" cy="14.2" r="1.8" fill="var(--text-tertiary)" />
        </>
      )}

      {variant === 'profiles' && (
        <>
          <rect
            x="13"
            y="12"
            width="18"
            height="20"
            rx="3.5"
            fill="var(--accent-soft)"
            stroke="var(--accent-primary)"
            strokeWidth="1.2"
          />
          <path
            d="M17 18H27M17 22H24M17 26H21.5"
            stroke="var(--accent-primary)"
            strokeWidth="1.35"
            strokeLinecap="round"
          />
          <path
            d="M31 12.5 Q31.7 16.3 35.5 17 Q31.7 17.7 31 21.5 Q30.3 17.7 26.5 17 Q30.3 16.3 31 12.5 Z"
            fill="var(--accent-primary)"
          />
        </>
      )}

      {variant === 'proxies' && (
        <>
          <circle
            cx="22"
            cy="22"
            r="10.5"
            stroke="var(--border-strong)"
            strokeWidth="1.15"
            strokeDasharray="2 3"
          />
          <path
            d="M13.5 26C16.5 20.5 27.5 20.5 30.5 16"
            stroke="var(--accent-primary)"
            strokeWidth="1.4"
            strokeLinecap="round"
          />
          <circle cx="13.5" cy="26" r="2.2" fill="var(--text-tertiary)" />
          <circle cx="30.5" cy="16" r="2.4" fill="var(--accent-primary)" />
          <circle cx="22" cy="21" r="1.75" fill="var(--surface-overlay)" stroke="var(--accent-primary)" strokeWidth="1.2" />
        </>
      )}

      {variant === 'calm' && (
        <>
          <path
            d="M10 24C14 24 16 19 22 19C28 19 30 24 34 24"
            stroke="var(--status-ok-fg)"
            strokeWidth="1.4"
            strokeLinecap="round"
          />
          <circle cx="22" cy="19" r="3" fill="var(--status-ok-bg)" stroke="var(--status-ok-fg)" strokeWidth="1.3" />
          <circle cx="22" cy="19" r="1.2" fill="var(--status-ok-fg)" />
        </>
      )}
    </svg>
  );
}
