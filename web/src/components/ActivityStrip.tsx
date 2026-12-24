import { useMemo } from 'react';
import * as Tooltip from '@radix-ui/react-tooltip';
import type { ActivityData, ActivitySegment } from '../types';
import { cn, formatBytes, formatDuration, formatTimeShort } from '../lib/format';

export interface ActivityStripProps {
  activity: ActivityData | null | undefined;
  loading?: boolean;
  className?: string;
}

const FIXED_SLOT_COUNT = 60;

const STATE_LABEL: Record<ActivitySegment['state'], string> = {
  upload: '上传',
  download: '下载',
  idle: '静默',
  drop: '断连',
};

function segmentBarClass(seg: ActivitySegment): string {
  switch (seg.state) {
    case 'upload':
      return 'bg-activity-upload h-[70%]';
    case 'download':
      return 'bg-activity-download h-[66%]';
    case 'drop':
      // Slim muted baseline — real drops are highlighted by the top × mark + thin pin, never a flat pink slab.
      return 'bg-activity-idle h-[22%]';
    case 'idle':
    default:
      return 'bg-activity-idle h-[22%]';
  }
}

function idleRiskLevel(idleMs: number): 'none' | 'warn' | 'drift' {
  if (idleMs >= 50_000) return 'drift';
  if (idleMs >= 30_000) return 'warn';
  return 'none';
}

interface SlottedBucket {
  index: number;
  slotStartMs: number;
  seg: ActivitySegment | null;
}

function mergeSegments(base: ActivitySegment, incoming: ActivitySegment): ActivitySegment {
  const upDelta = (base.up_delta ?? 0) + (incoming.up_delta ?? 0);
  const downDelta = (base.down_delta ?? 0) + (incoming.down_delta ?? 0);
  const dropCount = (base.drop_count ?? (base.state === 'drop' ? 1 : 0)) +
    (incoming.drop_count ?? (incoming.state === 'drop' ? 1 : 0));
  const cliffCount = (base.cliff_count ?? (base.cliff_bucket ? 1 : 0)) +
    (incoming.cliff_count ?? (incoming.cliff_bucket ? 1 : 0));
  const idleMs = Math.max(base.idle_ms ?? 0, incoming.idle_ms ?? 0);

  let state: ActivitySegment['state'] = 'idle';
  if (dropCount > 0) state = 'drop';
  else if (upDelta > 0 && upDelta >= downDelta) state = 'upload';
  else if (downDelta > 0) state = 'download';

  return {
    ts: incoming.ts || base.ts,
    state,
    up_delta: upDelta,
    down_delta: downDelta,
    idle_ms: idleMs,
    drop_count: dropCount,
    cliff_count: cliffCount,
    cliff_bucket: incoming.cliff_bucket || base.cliff_bucket,
    tail_node: incoming.tail_node || base.tail_node,
  };
}

export function ActivityStrip({ activity, loading = false, className }: ActivityStripProps) {
  const isGroup = (activity?.scope ?? 'group') === 'group';
  const maxIdleMs = activity?.max_idle_ms ?? 0;
  const maxIdleRisk = idleRiskLevel(maxIdleMs);

  const { slots, gridStartMs, gridEndMs, slotMs, stats, hasAnyData } = useMemo(() => {
    const rawSegs = activity?.segments ?? [];
    const resMs = Math.max(1, activity?.resolution_s ?? 1) * 1000;
    const minSpanMs = FIXED_SLOT_COUNT * resMs;

    let parsedEnd = activity?.window_end ? Date.parse(activity.window_end) : NaN;
    let parsedStart = activity?.window_start ? Date.parse(activity.window_start) : NaN;

    const validSegTimes = rawSegs
      .map((s) => Date.parse(s.ts))
      .filter((t) => Number.isFinite(t));

    if (!Number.isFinite(parsedEnd)) {
      parsedEnd = validSegTimes.length > 0 ? Math.max(...validSegTimes) : Date.now();
    }
    if (!Number.isFinite(parsedStart)) {
      parsedStart = validSegTimes.length > 0 ? Math.min(...validSegTimes) : parsedEnd - minSpanMs;
    }

    // Guarantee at least FIXED_SLOT_COUNT * resolution_s so a single bucket never stretches to 100% width.
    const spanMs = Math.max(parsedEnd - parsedStart, minSpanMs);
    const endMs = parsedEnd;
    const startMs = endMs - spanMs;
    const slotMs = spanMs / FIXED_SLOT_COUNT;

    const buckets: Array<ActivitySegment | null> = new Array(FIXED_SLOT_COUNT).fill(null);

    for (const seg of rawSegs) {
      const t = Date.parse(seg.ts);
      if (!Number.isFinite(t)) continue;
      let idx = Math.floor((t - startMs) / slotMs);
      if (idx < 0) continue;
      if (idx >= FIXED_SLOT_COUNT) idx = FIXED_SLOT_COUNT - 1;
      const existing = buckets[idx];
      buckets[idx] = existing ? mergeSegments(existing, seg) : { ...seg };
    }

    let drops = 0;
    let cliffs = 0;
    let activeBars = 0;
    let populated = 0;
    const outSlots: SlottedBucket[] = buckets.map((seg, index) => {
      if (seg) {
        populated += 1;
        if (seg.state === 'drop' || (seg.drop_count ?? 0) > 0) drops += seg.drop_count ?? 1;
        if (seg.cliff_bucket || (seg.cliff_count ?? 0) > 0) cliffs += seg.cliff_count ?? 1;
        if (seg.state === 'upload' || seg.state === 'download') activeBars += 1;
      }
      return {
        index,
        slotStartMs: startMs + index * slotMs,
        seg,
      };
    });

    return {
      slots: outSlots,
      gridStartMs: startMs,
      gridEndMs: endMs,
      slotMs,
      stats: { drops, cliffs, activeBars, populated },
      hasAnyData: rawSegs.length > 0,
    };
  }, [activity]);

  const slotLabel = useMemo(() => {
    const sec = Math.max(1, Math.round(slotMs / 1000));
    if (sec < 60) return `${sec}s/槽`;
    const m = Math.round(sec / 60);
    if (m < 60) return `${m}m/槽`;
    return `${(sec / 3600).toFixed(1)}h/槽`;
  }, [slotMs]);

  const startLabel = Number.isFinite(gridStartMs)
    ? formatTimeShort(new Date(gridStartMs).toISOString())
    : '—';
  const midLabel = Number.isFinite(gridStartMs) && Number.isFinite(gridEndMs)
    ? formatTimeShort(new Date((gridStartMs + gridEndMs) / 2).toISOString())
    : '—';
  const endLabel = Number.isFinite(gridEndMs)
    ? formatTimeShort(new Date(gridEndMs).toISOString())
    : '—';

  return (
    <section
      className={cn(
        'rounded-xl border border-line bg-raised shadow-card p-3.5 sm:p-4 space-y-2 min-w-0',
        className,
      )}
      aria-label={isGroup ? '流量聚合活动条' : '单连接真实静默条'}
    >
      {/* Header row with honest scope badge */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 min-w-0">
          <span className="text-xs font-semibold text-text cjk-label">
            {isGroup ? '流量聚合' : '单连接真实静默条（1s 采样）'}
          </span>
          <span className="inline-flex items-center h-5 rounded-sm border border-line-subtle bg-sunken px-1.5 font-mono text-micro text-text-3 tabular-nums">
            {activity
              ? `${FIXED_SLOT_COUNT} 槽 · ${slotLabel}${activity.bucketed ? ' · 历史分桶' : ' · 实时缓冲'}`
              : '等待采样'}
          </span>
          {maxIdleRisk === 'drift' && (
            <span className="inline-flex items-center gap-1 h-5 rounded-sm border border-drift-border bg-drift-soft px-1.5 text-micro font-medium text-drift">
              <span aria-hidden="true" className="font-mono font-bold">
                !
              </span>
              最大静默 {formatDuration(maxIdleMs)}（高危）
            </span>
          )}
          {maxIdleRisk === 'warn' && (
            <span className="inline-flex items-center gap-1 h-5 rounded-sm border border-warn-border bg-warn-soft px-1.5 text-micro font-medium text-warn">
              最大静默 {formatDuration(maxIdleMs)}
            </span>
          )}
        </div>

        {/* Color + shape legend */}
        <div className="flex flex-wrap items-center gap-3 text-micro text-text-3 tabular-nums shrink-0">
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-1.5 rounded-[1px] bg-activity-upload" />
            上传
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-2.5 w-1.5 rounded-[1px] bg-activity-download" />
            下载
          </span>
          <span className="inline-flex items-center gap-1">
            <span className="h-1 w-2 rounded-[1px] bg-activity-idle" />
            静默
          </span>
          <span className="inline-flex items-center gap-1 text-text-3">
            <span className="fail-cross text-drift" aria-hidden="true" />
            断连
            {(() => {
              const dropsTotal =
                typeof activity?.drop_count === 'number'
                  ? activity.drop_count
                  : stats.drops;
              return dropsTotal > 0 ? ` ${dropsTotal}` : '';
            })()}
            {(() => {
              const cliffsTotal =
                typeof activity?.cliff_count === 'number'
                  ? activity.cliff_count
                  : stats.cliffs;
              return cliffsTotal > 0 ? (
                <span className="text-drift font-medium">（异常 {cliffsTotal}）</span>
              ) : null;
            })()}
          </span>
        </div>
      </div>

      {/* Fixed 60-slot time grid */}
      {loading && !hasAnyData ? (
        <div className="h-14 w-full rounded-md bg-sunken/80 animate-pulse" />
      ) : !hasAnyData ? (
        <div className="flex h-14 items-center justify-center rounded-md bg-sunken/80 text-xs text-text-3">
          {isGroup
            ? '当前业务组暂无活动采样数据'
            : '当前连接暂无 1s 静默采样数据'}
        </div>
      ) : (
        <Tooltip.Provider delayDuration={80}>
          <div className="relative flex h-14 w-full items-end gap-[2px] rounded-md bg-sunken/80 px-2 pt-3.5 pb-1.5 overflow-hidden">
            {slots.map(({ index, slotStartMs, seg }) => {
              const isMajorTick = index > 0 && index % 10 === 0;
              if (!seg) {
                return (
                  <div
                    key={`empty-${index}`}
                    title={`${formatTimeShort(new Date(slotStartMs).toISOString())} · 无采样`}
                    className={cn(
                      'flex h-full flex-1 min-w-0 flex-col items-center justify-end',
                      isMajorTick && 'border-l border-line-subtle/45',
                    )}
                    aria-hidden="true"
                  >
                    <span className="h-[2px] w-full rounded-full bg-line-subtle/60" />
                  </div>
                );
              }

              const risk = isGroup ? idleRiskLevel(seg.idle_ms) : 'none';
              const hasDrop = seg.state === 'drop' || (seg.drop_count ?? 0) > 0;
              const hasCliff = Boolean(seg.cliff_bucket || (seg.cliff_count ?? 0) > 0);
              return (
                <Tooltip.Root key={`slot-${index}-${seg.ts}`}>
                  <Tooltip.Trigger asChild>
                    <button
                      type="button"
                      tabIndex={-1}
                      aria-label={`${formatTimeShort(seg.ts)} ${STATE_LABEL[seg.state]}`}
                      className={cn(
                        'relative flex h-full flex-1 min-w-0 flex-col items-center justify-end rounded-[1px] cursor-pointer focus-visible:outline-none hover:bg-hover/50',
                        isMajorTick && 'border-l border-line-subtle/45',
                        risk === 'drift' && 'ring-1 ring-inset ring-drift-border/60',
                        risk === 'warn' && 'ring-1 ring-inset ring-warn-border/50',
                      )}
                    >
                      {isGroup && risk === 'drift' && !hasDrop && (
                        <span
                          className="absolute -top-2.5 text-micro font-mono font-bold leading-none text-drift"
                          aria-hidden="true"
                        >
                          !
                        </span>
                      )}
                      {isGroup && risk === 'warn' && !hasDrop && (
                        <span
                          className="absolute -top-1 h-[2px] w-full bg-warn rounded-full"
                          aria-hidden="true"
                        />
                      )}
                      {hasDrop && (
                        <>
                          <span
                            className="fail-cross absolute -top-0.5 text-drift scale-75 z-10"
                            aria-hidden="true"
                          />
                          <span
                            className={cn(
                              'w-[2px] rounded-full mb-0.5',
                              hasCliff ? 'h-[42%] bg-activity-drop' : 'h-[28%] bg-activity-drop/60',
                            )}
                            aria-hidden="true"
                          />
                        </>
                      )}
                      <span
                        className={cn(
                          'w-full rounded-[1px] transition-opacity',
                          segmentBarClass(seg),
                        )}
                      />
                    </button>
                  </Tooltip.Trigger>
                  <Tooltip.Portal>
                    <Tooltip.Content
                      sideOffset={6}
                      className="z-popover rounded-md border border-line bg-overlay px-2.5 py-2 text-micro text-text shadow-float space-y-1 tabular-nums"
                    >
                      <div className="flex items-center justify-between gap-4 font-mono">
                        <span className="text-text-2">{formatTimeShort(seg.ts)}</span>
                        <span
                          className={cn(
                            'font-medium',
                            hasDrop
                              ? 'text-drift'
                              : seg.state === 'upload'
                                ? 'text-accent'
                                : seg.state === 'download'
                                  ? 'text-activity-download'
                                  : 'text-text-3',
                          )}
                        >
                          主导活动: {STATE_LABEL[seg.state]}
                        </span>
                      </div>
                      <div className="text-text-2 font-mono">
                        ↑ {formatBytes(seg.up_delta)} · ↓ {formatBytes(seg.down_delta)}
                      </div>
                      <div className="text-text-2 font-mono">
                        {isGroup ? '最大静默' : '静默时长'}: {formatDuration(seg.idle_ms)}
                      </div>
                      {(hasDrop || seg.cliff_bucket) && (
                        <div className="text-drift font-mono">
                          关闭 {seg.drop_count ?? 1}
                          {seg.cliff_count ? ` · 异常中断 ${seg.cliff_count}` : ''}
                          {seg.cliff_bucket ? ` (${seg.cliff_bucket})` : ''}
                        </div>
                      )}
                      {seg.tail_node && (
                        <div className="text-text-3 font-mono max-w-[260px] break-all">
                          末跳: {seg.tail_node}
                        </div>
                      )}
                      <Tooltip.Arrow className="fill-line" />
                    </Tooltip.Content>
                  </Tooltip.Portal>
                </Tooltip.Root>
              );
            })}
          </div>
        </Tooltip.Provider>
      )}

      {/* Footer timestamps */}
      <div className="flex flex-wrap items-center justify-between gap-2 text-micro font-mono text-text-faint tabular-nums">
        <span>{startLabel}</span>
        <span>
          已采样 {stats.populated}/{FIXED_SLOT_COUNT} 槽 · 活跃{' '}
          {typeof activity?.active_count === 'number'
            ? activity.active_count
            : stats.activeBars}{' '}
          ·{' '}
          <span className="font-sans">
            {isGroup
              ? '组级静默取组内活跃连接最大值'
              : '单连接 1s 流量差分采样'}
          </span>
        </span>
        <span className="hidden sm:inline text-text-faint/80">{midLabel}</span>
        <span>{endLabel}</span>
      </div>
    </section>
  );
}
