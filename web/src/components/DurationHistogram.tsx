import { useEffect, useMemo, useState } from 'react';
import { BarChart3, X } from 'lucide-react';
import {
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  ReferenceArea,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import type { DetectionConfig, HistogramBucket } from '../types';
import { cn } from '../lib/format';
import { Badge, Panel, SegmentedSwitch } from './ui';

export type BandKind = 'anomaly' | 'recycle' | 'normal';
type ScaleMode = 'linear' | 'log';

export interface SelectedBucket {
  label: string;
  min_s: number;
  max_s: number | null;
}

interface ChartBucket extends HistogramBucket {
  plotCount: number;
}

interface DurationHistogramProps {
  buckets: HistogramBucket[];
  loading: boolean;
  error: string | null;
  onSelectDanger?: () => void;
  windowLabel: string;
  detectionConfig?: DetectionConfig | null;
  selectedBucket?: SelectedBucket | null;
  onSelectBucket?: (bucket: SelectedBucket | null) => void;
}

const DEFAULT_BUCKETS: HistogramBucket[] = [
  { label: '0-30s', min_s: 0, max_s: 30, count: 0, cliff_danger: false, band_kind: 'normal' },
  { label: '30-55s', min_s: 30, max_s: 55, count: 0, cliff_danger: false, band_kind: 'normal' },
  { label: '55-65s', min_s: 55, max_s: 65, count: 0, cliff_danger: true, band_kind: 'anomaly' },
  { label: '65-85s', min_s: 65, max_s: 85, count: 0, cliff_danger: false, band_kind: 'normal' },
  { label: '85-95s', min_s: 85, max_s: 95, count: 0, cliff_danger: false, band_kind: 'recycle' },
  { label: '95-115s', min_s: 95, max_s: 115, count: 0, cliff_danger: false, band_kind: 'normal' },
  { label: '115-125s', min_s: 115, max_s: 125, count: 0, cliff_danger: false, band_kind: 'recycle' },
  { label: '125-185s', min_s: 125, max_s: 185, count: 0, cliff_danger: false, band_kind: 'recycle' },
  { label: '185s+', min_s: 185, max_s: null, count: 0, cliff_danger: false, band_kind: 'normal' },
];

const SCALE_OPTIONS: Array<{ value: ScaleMode; label: string }> = [
  { value: 'linear', label: '线性' },
  { value: 'log', label: '对数' },
];

function bucketOverlapsWindow(
  b: HistogramBucket,
  centerS: number,
  toleranceS: number,
): boolean {
  const winMin = Math.max(0, centerS - toleranceS);
  const winMax = centerS + toleranceS;
  const bMin = b.min_s;
  const bMax = b.max_s === null ? Number.POSITIVE_INFINITY : b.max_s;
  return bMin <= winMax && bMax > winMin;
}

function resolveBandKind(
  b: HistogramBucket,
  detectionConfig?: DetectionConfig | null,
): BandKind {
  if (b.band_kind === 'anomaly' || b.band_kind === 'recycle' || b.band_kind === 'normal') {
    return b.band_kind;
  }
  if (detectionConfig) {
    const tol = Math.max(0, detectionConfig.window_tolerance_s ?? 5);
    const inAnomaly = (detectionConfig.anomaly_windows_s ?? []).some((w) =>
      bucketOverlapsWindow(b, w, tol),
    );
    if (inAnomaly) return 'anomaly';
    const inRecycle = (detectionConfig.recycle_windows_s ?? []).some((w) =>
      bucketOverlapsWindow(b, w, tol),
    );
    if (inRecycle) return 'recycle';
    return 'normal';
  }
  return b.cliff_danger ? 'anomaly' : 'normal';
}

function formatRangeMeta(b: HistogramBucket): string {
  if (b.max_s === null) return `≥ ${b.min_s}s`;
  return `${b.min_s}s – ${b.max_s}s`;
}

function formatWindowsList(windows: number[] | undefined): string {
  if (!windows || windows.length === 0) return '';
  return windows.map((w) => `${w}s`).join(' / ');
}

function formatCompactCount(val: number): string {
  if (val >= 1000) {
    const k = val / 1000;
    return Number.isInteger(k) ? `${k}k` : `${k.toFixed(1)}k`;
  }
  return String(val);
}

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return false;
    }
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  });

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }
    const mql = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = (e: MediaQueryListEvent) => setReduced(e.matches);
    setReduced(mql.matches);
    mql.addEventListener('change', onChange);
    return () => mql.removeEventListener('change', onChange);
  }, []);

  return reduced;
}

export function DurationHistogram({
  buckets,
  loading,
  error,
  onSelectDanger,
  windowLabel,
  detectionConfig,
  selectedBucket,
  onSelectBucket,
}: DurationHistogramProps) {
  const [scaleMode, setScaleMode] = useState<ScaleMode>('linear');
  const prefersReducedMotion = usePrefersReducedMotion();

  const displayBuckets = buckets.length > 0 ? buckets : DEFAULT_BUCKETS;
  const totalCount = displayBuckets.reduce((acc, b) => acc + b.count, 0);
  const maxCount = displayBuckets.reduce((acc, b) => Math.max(acc, b.count), 0);

  const chartData = useMemo<ChartBucket[]>(
    () =>
      displayBuckets.map((b) => ({
        ...b,
        plotCount: scaleMode === 'log' ? Math.log10(Math.max(0, b.count) + 1) : b.count,
      })),
    [displayBuckets, scaleMode],
  );

  const logTicks = useMemo<number[]>(() => {
    const raw = [0, 1, 10, 100, 1000, 10000, 100000];
    const cutoff = Math.max(10, maxCount);
    const chosen: number[] = [];
    for (const v of raw) {
      chosen.push(Math.log10(v + 1));
      if (v >= cutoff) break;
    }
    return chosen;
  }, [maxCount]);

  const hasPerBucketCounts = displayBuckets.some(
    (b) => typeof b.anomaly_count === 'number' || typeof b.recycle_count === 'number',
  );

  const anomalyTotal = hasPerBucketCounts
    ? displayBuckets.reduce((acc, b) => acc + (b.anomaly_count ?? 0), 0)
    : displayBuckets
        .filter((b) => resolveBandKind(b, detectionConfig) === 'anomaly')
        .reduce((acc, b) => acc + b.count, 0);

  const recycleTotal = hasPerBucketCounts
    ? displayBuckets.reduce((acc, b) => acc + (b.recycle_count ?? 0), 0)
    : 0;

  const anomalyRatio = totalCount > 0 ? (anomalyTotal / totalCount) * 100 : 0;

  const anomalyBands = displayBuckets.filter(
    (b) => resolveBandKind(b, detectionConfig) === 'anomaly',
  );
  const recycleBands = displayBuckets.filter(
    (b) => resolveBandKind(b, detectionConfig) === 'recycle',
  );

  const anomalyLabelList = formatWindowsList(detectionConfig?.anomaly_windows_s);
  const recycleLabelList = formatWindowsList(detectionConfig?.recycle_windows_s);
  const tolS = detectionConfig?.window_tolerance_s;

  const toggleBucket = (bucket: HistogramBucket) => {
    if (!onSelectBucket) return;
    if (selectedBucket && selectedBucket.label === bucket.label) {
      onSelectBucket(null);
      return;
    }
    onSelectBucket({
      label: bucket.label,
      min_s: bucket.min_s,
      max_s: bucket.max_s,
    });
  };

  return (
    <Panel padding="md" className="min-w-0">
      <div className="flex flex-wrap items-start justify-between gap-3 mb-4">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <BarChart3 className="h-4 w-4 text-accent shrink-0" />
            <h2 className="text-base font-semibold text-text cjk-label">连接时长分布</h2>
            <Badge tone="neutral" size="xs" mono>
              {windowLabel}
            </Badge>
          </div>
          <p className="mt-1 text-xs text-text-3 leading-relaxed">
            {anomalyLabelList || recycleLabelList ? (
              <>
                {anomalyLabelList && (
                  <>
                    斜纹红带为异常断连窗（
                    <span className="font-mono text-err">{anomalyLabelList}</span>
                    {typeof tolS === 'number' && tolS > 0 ? ` ±${tolS}s` : ''}
                    ）
                  </>
                )}
                {anomalyLabelList && recycleLabelList ? '；' : ''}
                {recycleLabelList && (
                  <>
                    淡蓝灰带为连接池回收窗（
                    <span className="font-mono text-info">{recycleLabelList}</span>
                    ）
                  </>
                )}
                。
              </>
            ) : (
              '斜纹红带标识异常断连窗口，淡蓝灰带标识常规连接池空闲回收窗口。'
            )}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2.5 text-xs tabular-nums shrink-0">
          <div className="flex items-center gap-1.5 text-text-2">
            <span className="inline-block h-2.5 w-2.5 rounded-sm bg-accent" />
            <span>常规</span>
          </div>
          <div className="flex items-center gap-1.5 text-err">
            <span className="fail-cross text-err" aria-hidden="true" />
            <span>
              异常中断 {anomalyTotal}
              {totalCount > 0 && anomalyTotal > 0 ? ` (${anomalyRatio.toFixed(1)}%)` : ''}
            </span>
          </div>
          <div className="flex items-center gap-1.5 text-info">
            <span className="inline-block h-2.5 w-2.5 rounded-sm bg-info/45 border border-info-border" />
            <span>空闲回收 {recycleTotal}</span>
          </div>
          <SegmentedSwitch<ScaleMode>
            value={scaleMode}
            onChange={setScaleMode}
            size="sm"
            ariaLabel="直方图纵轴比例"
            options={SCALE_OPTIONS}
          />
          {onSelectDanger && anomalyTotal > 0 && (
            <button
              type="button"
              onClick={onSelectDanger}
              className="inline-flex items-center gap-1.5 rounded-md border border-err-border bg-err-soft px-2 py-0.5 text-micro font-medium text-err hover:bg-drift-soft transition-colors cursor-pointer"
            >
              <span className="fail-cross text-err" aria-hidden="true" />
              仅看异常中断
            </button>
          )}
        </div>
      </div>

      {error ? (
        <div className="flex flex-1 min-h-[220px] items-center justify-center rounded-lg bg-sunken px-4 text-sm text-err">
          无法加载分布数据：{error}
        </div>
      ) : loading && buckets.length === 0 ? (
        <div className="flex flex-1 min-h-[220px] items-end gap-2 sm:gap-3 rounded-lg bg-sunken px-4 py-6">
          {DEFAULT_BUCKETS.map((b, i) => (
            <div key={b.label} className="flex-1 flex flex-col items-center gap-2">
              <div
                className="w-full rounded-t bg-overlay animate-pulse"
                style={{ height: `${28 + ((i * 29) % 100)}px` }}
              />
              <div className="h-3 w-10 rounded bg-overlay animate-pulse" />
            </div>
          ))}
        </div>
      ) : (
        <div className="flex flex-1 flex-col rounded-lg bg-sunken px-2 sm:px-3 pt-4 pb-3">
          <div className="min-h-[220px] flex-1 w-full min-w-0">
            <ResponsiveContainer width="100%" height={236}>
              <BarChart
                data={chartData}
                margin={{ top: 8, right: 8, left: -14, bottom: 2 }}
                barCategoryGap="22%"
                style={{ cursor: onSelectBucket ? 'pointer' : 'default' }}
                onClick={(state) => {
                  const label =
                    typeof state?.activeLabel === 'string'
                      ? state.activeLabel
                      : state?.activeLabel !== undefined
                        ? String(state.activeLabel)
                        : '';
                  if (!label) return;
                  const target = displayBuckets.find((b) => b.label === label);
                  if (target) toggleBucket(target);
                }}
              >
                <defs>
                  <pattern
                    id="anomaly-band-hatch"
                    width="8"
                    height="8"
                    patternUnits="userSpaceOnUse"
                    patternTransform="rotate(45)"
                  >
                    <line
                      x1="0"
                      y1="0"
                      x2="0"
                      y2="8"
                      stroke="var(--status-drift-fg)"
                      strokeWidth="1.2"
                      strokeOpacity="0.22"
                    />
                  </pattern>
                </defs>
                <CartesianGrid
                  vertical={false}
                  stroke="var(--border-subtle)"
                  strokeDasharray="2 3"
                />
                {recycleBands.map((b) => (
                  <ReferenceArea
                    key={`recycle-${b.label}`}
                    x1={b.label}
                    x2={b.label}
                    fill="var(--status-info-fg)"
                    fillOpacity={0.07}
                    stroke="var(--status-info-fg)"
                    strokeOpacity={0.18}
                    strokeDasharray="3 4"
                    ifOverflow="extendDomain"
                  />
                ))}
                {anomalyBands.map((b) => (
                  <ReferenceArea
                    key={`anomaly-${b.label}`}
                    x1={b.label}
                    x2={b.label}
                    fill="url(#anomaly-band-hatch)"
                    fillOpacity={1}
                    stroke="var(--status-drift-fg)"
                    strokeOpacity={0.28}
                    strokeDasharray="2 3"
                    ifOverflow="extendDomain"
                  />
                ))}
                <XAxis
                  dataKey="label"
                  tick={(props: {
                    x?: string | number;
                    y?: string | number;
                    payload?: { value?: string };
                  }) => {
                    const label = String(props.payload?.value ?? '');
                    const x = Number(props.x ?? 0);
                    const y = Number(props.y ?? 0);
                    const bucket = displayBuckets.find((b) => b.label === label);
                    const kind = bucket ? resolveBandKind(bucket, detectionConfig) : 'normal';
                    const isSelected = selectedBucket?.label === label;
                    const textFill = isSelected
                      ? 'var(--text-primary)'
                      : kind === 'anomaly'
                        ? 'var(--status-err-fg)'
                        : kind === 'recycle'
                          ? 'var(--status-info-fg)'
                          : 'var(--text-tertiary)';
                    return (
                      <g transform={`translate(${x},${y})`}>
                        <text
                          x={0}
                          y={0}
                          dy={12}
                          textAnchor="middle"
                          fill={textFill}
                          fontSize={11}
                          fontWeight={isSelected ? 600 : 400}
                        >
                          {label}
                        </text>
                        {kind === 'anomaly' && (
                          <circle
                            cx={0}
                            cy={21}
                            r={2.2}
                            fill="var(--status-err-fg)"
                            fillOpacity={0.85}
                          />
                        )}
                        {kind === 'recycle' && (
                          <circle
                            cx={0}
                            cy={21}
                            r={1.8}
                            fill="var(--status-info-fg)"
                            fillOpacity={0.65}
                          />
                        )}
                      </g>
                    );
                  }}
                  height={34}
                  axisLine={{ stroke: 'var(--border-subtle)' }}
                  tickLine={false}
                />
                <YAxis
                  allowDecimals={scaleMode === 'log'}
                  ticks={scaleMode === 'log' ? logTicks : undefined}
                  domain={
                    scaleMode === 'log'
                      ? [0, logTicks[logTicks.length - 1] ?? 1]
                      : [0, 'auto']
                  }
                  tickFormatter={
                    scaleMode === 'log'
                      ? (v: number) => {
                          const real = Math.max(0, Math.round(Math.pow(10, Number(v)) - 1));
                          return formatCompactCount(real);
                        }
                      : (v: number) => formatCompactCount(Number(v))
                  }
                  tick={{ fill: 'var(--text-faint)', fontSize: 11 }}
                  axisLine={false}
                  tickLine={false}
                />
                <Tooltip
                  cursor={{ fill: 'var(--surface-hover)', opacity: 0.45 }}
                  content={({ active, payload }) => {
                    if (!active || !payload || payload.length === 0) return null;
                    const bucket = payload[0].payload as ChartBucket;
                    const kind = resolveBandKind(bucket, detectionConfig);
                    const share = totalCount > 0 ? (bucket.count / totalCount) * 100 : 0;
                    const aCnt = bucket.anomaly_count ?? 0;
                    const rCnt = bucket.recycle_count ?? 0;
                    const normalCnt = Math.max(0, bucket.count - aCnt - rCnt);
                    const activeCategories =
                      (aCnt > 0 ? 1 : 0) + (rCnt > 0 ? 1 : 0) + (normalCnt > 0 ? 1 : 0);
                    const hasMixedReasons = activeCategories >= 2 && (aCnt > 0 || rCnt > 0);
                    return (
                      <div className="rounded-md border border-line-strong bg-overlay px-2.5 py-2 text-micro shadow-float tabular-nums space-y-1">
                        <div className="flex items-center gap-1.5 font-mono text-text">
                          <span className="font-semibold">{bucket.label}</span>
                          {kind === 'anomaly' ? (
                            <Badge tone="err" size="xs">
                              异常窗口
                            </Badge>
                          ) : kind === 'recycle' ? (
                            <Badge tone="info" size="xs">
                              回收窗口
                            </Badge>
                          ) : (
                            <Badge tone="neutral" size="xs">
                              常规
                            </Badge>
                          )}
                        </div>
                        <div className="text-text-3 font-mono">
                          区间：{formatRangeMeta(bucket)}
                        </div>
                        <div className="text-text-2 font-mono">
                          {bucket.count} 次 · 占比 {share.toFixed(1)}%
                        </div>
                        {(aCnt > 0 || rCnt > 0) && (
                          <div className="border-t border-line-subtle pt-1 space-y-0.5">
                            <div className="flex flex-wrap items-center gap-2 font-mono">
                              <span className={aCnt > 0 ? 'text-err' : 'text-text-faint'}>
                                异常 {aCnt}
                              </span>
                              <span className={rCnt > 0 ? 'text-info' : 'text-text-faint'}>
                                回收 {rCnt}
                              </span>
                              <span className={normalCnt > 0 ? 'text-text-2' : 'text-text-faint'}>
                                常规 {normalCnt}
                              </span>
                            </div>
                            {hasMixedReasons && (
                              <div className="text-text-faint">含边界重叠 / 多种关闭原因</div>
                            )}
                          </div>
                        )}
                        {onSelectBucket && (
                          <div className="text-text-faint pt-0.5">
                            {selectedBucket?.label === bucket.label
                              ? '再次点击取消筛选'
                              : '点击柱条筛选时间线'}
                          </div>
                        )}
                      </div>
                    );
                  }}
                />
                <Bar
                  dataKey="plotCount"
                  isAnimationActive={!prefersReducedMotion}
                  radius={[3, 3, 0, 0]}
                  maxBarSize={42}
                  minPointSize={(val: unknown) => (Number(val) > 0 ? 4 : 0)}
                  style={{ cursor: onSelectBucket ? 'pointer' : 'default' }}
                  onClick={(barData) => {
                    const bucket = barData?.payload as HistogramBucket | undefined;
                    if (bucket) toggleBucket(bucket);
                  }}
                >
                  {chartData.map((entry) => {
                    const kind = resolveBandKind(entry, detectionConfig);
                    const isSelected = selectedBucket?.label === entry.label;
                    const dimmed = Boolean(selectedBucket && !isSelected);
                    const fill =
                      kind === 'anomaly'
                        ? 'var(--status-err-fg)'
                        : kind === 'recycle'
                          ? 'var(--status-info-fg)'
                          : 'var(--accent-primary)';
                    const baseOpacity =
                      entry.count <= 0 ? 0 : kind === 'recycle' ? 0.62 : 0.9;
                    const fillOpacity = dimmed ? baseOpacity * 0.35 : isSelected ? 1 : baseOpacity;
                    return (
                      <Cell
                        key={`cell-${entry.label}`}
                        fill={fill}
                        fillOpacity={fillOpacity}
                        stroke={isSelected ? 'var(--text-primary)' : undefined}
                        strokeWidth={isSelected ? 1.5 : 0}
                      />
                    );
                  })}
                </Bar>
              </BarChart>
            </ResponsiveContainer>
          </div>

          <div
            className={cn(
              'mt-2 flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-2 text-micro text-text-3',
            )}
          >
            <div className="flex flex-wrap items-center gap-2">
              <span className="tabular-nums font-mono">总采样会话：{totalCount}</span>
              {selectedBucket && onSelectBucket && (
                <button
                  type="button"
                  onClick={() => onSelectBucket(null)}
                  className="inline-flex items-center gap-1 rounded-sm border border-accent-border bg-accent-soft px-1.5 py-0.5 font-mono text-micro text-accent hover:bg-selected cursor-pointer"
                >
                  <span>已筛选区间 {selectedBucket.label}</span>
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>
            <span>
              {totalCount === 0
                ? '等待已关闭连接写入本地历史数据后生成分布'
                : onSelectBucket
                  ? selectedBucket
                    ? '下方时间线已限定至所选时长区间'
                    : scaleMode === 'log'
                      ? '对数缩放展示 · 悬停查看真实次数'
                      : '点击柱条可筛选下方时间线'
                  : anomalyTotal > 0
                    ? '请结合下方时间线区分「异常中断」与无报错的「空闲回收」'
                    : '当前窗口内未见明显异常断连尖峰'}
            </span>
          </div>
        </div>
      )}
    </Panel>
  );
}
