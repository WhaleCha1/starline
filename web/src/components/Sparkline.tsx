import { useId, useState } from 'react';
import { useI18n } from '../i18n';
import type { ProxyHistoryPoint } from '../types';
import { formatTimeShort } from '../lib/format';

interface SparklineProps {
  points: ProxyHistoryPoint[];
  width?: number;
  height?: number;
  alive?: boolean;
}

export function Sparkline({ points, width = 124, height = 30, alive = true }: SparklineProps) {
  const { t } = useI18n();
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const gradId = useId();

  const valid = points.filter((p) => Number.isFinite(p.delay));
  if (valid.length === 0) {
    return (
      <div
        className="flex items-center justify-end text-micro text-text-faint/60 font-mono"
        style={{ width, height }}
        title={t('sparkline.noHistory')}
        aria-label={t('sparkline.noHistory')}
      >
        —
      </div>
    );
  }

  const delays = valid.map((p) => p.delay);
  const nonZero = delays.filter((d) => d > 0);
  const maxVal = Math.max(nonZero.length > 0 ? Math.max(...nonZero) : 100, 60);
  const padX = 3;
  const padY = 4;
  const innerW = width - padX * 2;
  const innerH = height - padY * 2;
  const baseY = height - padY;

  const coords = valid.map((p, idx) => {
    const x = valid.length === 1 ? width / 2 : padX + (idx / (valid.length - 1)) * innerW;
    const isDead = p.delay <= 0;
    const y = isDead ? baseY : padY + (1 - Math.min(p.delay, maxVal) / maxVal) * innerH;
    return { x, y, p, isDead };
  });

  const linePath = coords
    .map((c, i) => `${i === 0 ? 'M' : 'L'} ${c.x.toFixed(1)} ${c.y.toFixed(1)}`)
    .join(' ');

  const areaPath =
    coords.length > 1
      ? `${linePath} L ${coords[coords.length - 1].x.toFixed(1)} ${baseY.toFixed(1)} L ${coords[0].x.toFixed(1)} ${baseY.toFixed(1)} Z`
      : '';

  const strokeColor = !alive
    ? 'var(--status-err-fg)'
    : nonZero.length === 0
      ? 'var(--status-warn-fg)'
      : 'var(--accent-primary)';

  const activePoint = hoverIdx !== null ? coords[hoverIdx] : null;

  return (
    <div
      className="relative inline-flex items-center shrink-0"
      onMouseLeave={() => setHoverIdx(null)}
    >
      <svg
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        className="overflow-visible"
        role="img"
        aria-label={t('sparkline.aria')}
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={strokeColor} stopOpacity={0.18} />
            <stop offset="100%" stopColor={strokeColor} stopOpacity={0.01} />
          </linearGradient>
        </defs>

        <line
          x1={padX}
          y1={baseY}
          x2={width - padX}
          y2={baseY}
          stroke="var(--border-subtle)"
          strokeWidth={1}
          strokeDasharray="2 3"
        />

        {areaPath && <path d={areaPath} fill={`url(#${gradId})`} />}

        {coords.length > 1 && (
          <path
            d={linePath}
            fill="none"
            stroke={strokeColor}
            strokeWidth={1.5}
            strokeLinecap="round"
            strokeLinejoin="round"
            vectorEffect="non-scaling-stroke"
          />
        )}

        {coords.map((c, idx) => (
          <g key={`${c.p.time}-${idx}`}>
            <rect
              x={Math.max(0, c.x - innerW / Math.max(coords.length, 4) / 2)}
              y={0}
              width={Math.max(8, innerW / Math.max(coords.length, 2))}
              height={height}
              fill="transparent"
              onMouseEnter={() => setHoverIdx(idx)}
            />
            {c.isDead ? (
              <g
                stroke="var(--status-err-fg)"
                strokeWidth={1.4}
                strokeLinecap="round"
              >
                <line x1={c.x - 2.4} y1={c.y - 2.4} x2={c.x + 2.4} y2={c.y + 2.4} />
                <line x1={c.x + 2.4} y1={c.y - 2.4} x2={c.x - 2.4} y2={c.y + 2.4} />
              </g>
            ) : (
              (hoverIdx === idx || idx === coords.length - 1) && (
                <circle
                  cx={c.x}
                  cy={c.y}
                  r={hoverIdx === idx ? 3 : 2.1}
                  fill={strokeColor}
                />
              )
            )}
          </g>
        ))}
      </svg>

      {activePoint && (
        <div className="pointer-events-none absolute -top-8 right-0 z-popover whitespace-nowrap rounded-md border border-line-strong bg-overlay px-2 py-0.5 text-micro font-mono text-text shadow-float tabular-nums">
          {formatTimeShort(activePoint.p.time)} ·{' '}
          {activePoint.isDead ? t('sparkline.timeout') : `${activePoint.p.delay} ms`}
        </div>
      )}
    </div>
  );
}
