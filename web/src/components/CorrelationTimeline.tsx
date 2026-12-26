import { useEffect, useMemo, useState } from 'react';
import {
  AlertOctagon,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  GitCompareArrows,
  ListFilter,
  RefreshCw,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { useI18n, type TranslateFn } from '../i18n';
import type { TimelineEvent } from '../types';
import {
  cn,
  formatCloseReasonSubtitle,
  formatDateTimeShort,
  formatDuration,
  formatTimeShort,
  resolveCloseReason,
  sanitizeHint,
} from '../lib/format';
import { Badge, Button, Panel, PanelHeader, Select } from './ui';
import type { SelectedBucket } from './DurationHistogram';

export type TimelineFilter = 'all' | 'anomaly_only' | (string & {});

interface CorrelationTimelineProps {
  events: TimelineEvent[];
  loading: boolean;
  error: string | null;
  filter: TimelineFilter;
  onFilterChange: (next: TimelineFilter) => void;
  hostFilterChips?: string[];
  onSelectConn?: (connId: string) => void;
  availableProcesses?: string[];
  selectedProcess?: string;
  onProcessChange?: (proc: string) => void;
  selectedBucket?: SelectedBucket | null;
  onClearBucket?: () => void;
  windowLabel?: string;
  scopeLabel?: string;
}

const RETRY_GROUP_GAP_MS = 120_000; // 2 minutes
const IPV4_IN_TEXT_RE = /\b\d{1,3}(?:\.\d{1,3}){3}\b/g;

function maskSummaryText(raw: string | undefined | null): string {
  return sanitizeHint(raw).replace(IPV4_IN_TEXT_RE, '[IP]');
}

function isAnomalyEvent(ev: TimelineEvent): boolean {
  if (ev.kind !== 'conn_drop') return false;
  return resolveCloseReason(ev) === 'anomaly_drop';
}

function isIdleRecycleEvent(ev: TimelineEvent): boolean {
  if (ev.kind !== 'conn_drop') return false;
  return resolveCloseReason(ev) === 'idle_recycle';
}

function kindMeta(kind: TimelineEvent['kind'], t: TranslateFn) {
  switch (kind) {
    case 'conn_drop':
      return {
        label: 'conn_drop',
        text: t('timeline.kind.drop'),
        icon: AlertOctagon,
        tone: 'neutral' as const,
      };
    case 'agy_retry':
      return {
        label: 'agy_retry',
        text: t('timeline.kind.retry'),
        icon: RefreshCw,
        tone: 'warn' as const,
      };
    case 'proxy_switch':
    default:
      return {
        label: 'proxy_switch',
        text: t('timeline.kind.switch'),
        icon: GitCompareArrows,
        tone: 'info' as const,
      };
  }
}

interface TimelineRow {
  rowKey: string;
  head: TimelineEvent;
  items: TimelineEvent[];
  startTs: string;
  endTs: string;
}

function groupEvents(list: TimelineEvent[]): TimelineRow[] {
  const rows: TimelineRow[] = [];
  for (const ev of list) {
    const prev = rows[rows.length - 1];
    if (
      prev &&
      ev.kind === 'agy_retry' &&
      prev.head.kind === 'agy_retry' &&
      (ev.host || '') === (prev.head.host || '')
    ) {
      const prevTail = prev.items[prev.items.length - 1];
      const tCur = Date.parse(ev.ts);
      const tPrev = Date.parse(prevTail.ts);
      if (
        Number.isFinite(tCur) &&
        Number.isFinite(tPrev) &&
        Math.abs(tPrev - tCur) <= RETRY_GROUP_GAP_MS
      ) {
        prev.items.push(ev);
        if (tCur < Date.parse(prev.startTs)) prev.startTs = ev.ts;
        if (tCur > Date.parse(prev.endTs)) prev.endTs = ev.ts;
        continue;
      }
    }
    rows.push({
      rowKey: `row-${ev.id}`,
      head: ev,
      items: [ev],
      startTs: ev.ts,
      endTs: ev.ts,
    });
  }
  return rows;
}

function buildDiagnosticMarkdown(
  params: {
    windowLabel?: string;
    scopeLabel?: string;
    filter: TimelineFilter;
    selectedProcess: string;
    selectedBucket?: SelectedBucket | null;
    counts: { anomaly: number; idleRecycle: number; retries: number };
    visibleEvents: TimelineEvent[];
  },
  t: TranslateFn,
): string {
  const filters: string[] = [];
  if (params.filter === 'anomaly_only') filters.push(t('timeline.anomalyOnly'));
  else if (params.filter !== 'all') {
    filters.push(t('timeline.md.filterHost', { host: maskSummaryText(params.filter) }));
  }
  if (params.selectedProcess) {
    filters.push(t('timeline.md.filterProc', { proc: params.selectedProcess }));
  }
  if (params.selectedBucket) {
    filters.push(t('timeline.md.filterBucket', { bucket: params.selectedBucket.label }));
  }

  const lines: string[] = [
    t('timeline.md.heading'),
    t('timeline.md.window', {
      window: params.windowLabel || '—',
      scope: params.scopeLabel || t('timeline.md.defaultScope'),
    }),
    t('timeline.md.filter', {
      filters: filters.length > 0 ? filters.join(' · ') : t('timeline.allChip'),
    }),
    t('timeline.md.stats', {
      anomaly: params.counts.anomaly,
      recycle: params.counts.idleRecycle,
      retries: params.counts.retries,
      visible: params.visibleEvents.length,
    }),
  ];

  const sample = params.visibleEvents.slice(0, 10);
  if (sample.length > 0) {
    lines.push('', t('timeline.md.recent'));
    for (const ev of sample) {
      const ts = formatDateTimeShort(ev.ts);
      const reason = ev.kind === 'conn_drop' ? resolveCloseReason(ev) : ev.kind;
      const target = maskSummaryText(ev.host || ev.title);
      const proc = (ev.process ?? '').trim();
      const dur =
        ev.duration_ms && ev.duration_ms > 0
          ? t('timeline.dur', { duration: formatDuration(ev.duration_ms) })
          : '';
      const idle =
        ev.idle_ms && ev.idle_ms > 0
          ? t('timeline.idle', { duration: formatDuration(ev.idle_ms) })
          : '';
      const rule = ev.rule ? t('timeline.md.rulePrefix', { rule: ev.rule }) : '';
      const chain =
        ev.chain && ev.chain.length > 0
          ? t('timeline.md.chainPrefix', { chain: ev.chain.slice(-2).join(' › ') })
          : '';
      const extras = [proc && t('timeline.md.procPrefix', { proc }), dur, idle, rule, chain]
        .filter(Boolean)
        .join(' · ');
      lines.push(`- \`${ts}\` [${reason}] ${target}${extras ? ` (${extras})` : ''}`);
    }
  } else {
    lines.push('', t('timeline.md.empty'));
  }
  return lines.join('\n');
}

export function CorrelationTimeline({
  events,
  loading,
  error,
  filter,
  onFilterChange,
  hostFilterChips,
  onSelectConn,
  availableProcesses,
  selectedProcess = '',
  onProcessChange,
  selectedBucket,
  onClearBucket,
  windowLabel,
  scopeLabel,
}: CorrelationTimelineProps) {
  const { t } = useI18n();
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [hideIdleRecycle, setHideIdleRecycle] = useState(false);
  const [seenHosts, setSeenHosts] = useState<string[]>([]);
  const [copied, setCopied] = useState(false);

  const counts = useMemo(() => {
    let anomaly = 0;
    let idleRecycle = 0;
    let retries = 0;
    for (const ev of events) {
      if (ev.kind === 'agy_retry') {
        retries += 1;
        continue;
      }
      if (ev.kind !== 'conn_drop') continue;
      const reason = resolveCloseReason(ev);
      if (reason === 'anomaly_drop') anomaly += 1;
      else if (reason === 'idle_recycle') idleRecycle += 1;
    }
    return { anomaly, idleRecycle, retries };
  }, [events]);

  const processOptions = useMemo(() => {
    const set = new Set<string>();
    if (availableProcesses && availableProcesses.length > 0) {
      for (const p of availableProcesses) {
        const cleaned = p.trim();
        if (cleaned) set.add(cleaned);
      }
    } else {
      for (const ev of events) {
        const cleaned = (ev.process ?? '').trim();
        if (cleaned) set.add(cleaned);
      }
    }
    if (selectedProcess.trim()) set.add(selectedProcess.trim());
    return Array.from(set).sort((a, b) => a.localeCompare(b, 'en'));
  }, [availableProcesses, events, selectedProcess]);

  const processSelectOptions = useMemo(
    () => [
      { value: '', label: t('timeline.allProcesses') },
      ...processOptions.map((proc) => ({ value: proc, label: proc })),
    ],
    [processOptions, t],
  );

  const derivedHosts = useMemo(() => {
    const countsMap = new Map<string, number>();
    for (const ev of events) {
      const h = ev.host?.trim();
      if (!h) continue;
      countsMap.set(h, (countsMap.get(h) ?? 0) + 1);
    }
    return Array.from(countsMap.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, 3)
      .map(([h]) => h);
  }, [events]);

  const filterChips = useMemo(() => {
    const configured = (hostFilterChips ?? []).map((h) => h.trim()).filter(Boolean);
    let hostList = configured.length > 0 ? configured : derivedHosts;
    if (hostList.length === 0 && seenHosts.length > 0) {
      hostList = seenHosts;
    }
    if (
      filter !== 'all' &&
      filter !== 'anomaly_only' &&
      !hostList.includes(filter)
    ) {
      hostList = [filter, ...hostList];
    }
    const chips: Array<{ id: TimelineFilter; label: string; mono?: boolean; count?: number }> = [
      { id: 'all', label: t('timeline.allChip') },
      ...hostList.map((h) => ({ id: h, label: h, mono: true })),
      { id: 'anomaly_only', label: t('timeline.anomalyOnly'), count: counts.anomaly },
    ];
    return chips;
  }, [hostFilterChips, derivedHosts, seenHosts, filter, counts.anomaly, t]);

  useEffect(() => {
    if (
      filter === 'all' &&
      !(hostFilterChips && hostFilterChips.length > 0) &&
      derivedHosts.length > 0
    ) {
      setSeenHosts((prev) =>
        prev.join('|') === derivedHosts.join('|') ? prev : derivedHosts,
      );
    }
  }, [filter, hostFilterChips, derivedHosts]);

  const visibleEvents = useMemo(() => {
    if (filter === 'anomaly_only') return events.filter(isAnomalyEvent);
    if (hideIdleRecycle) return events.filter((ev) => !isIdleRecycleEvent(ev));
    return events;
  }, [events, filter, hideIdleRecycle]);

  const rows = useMemo(() => groupEvents(visibleEvents), [visibleEvents]);

  const hasAnyFilter =
    filter !== 'all' || hideIdleRecycle || Boolean(selectedProcess) || Boolean(selectedBucket);

  const handleResetAll = () => {
    onFilterChange('all');
    setHideIdleRecycle(false);
    onProcessChange?.('');
    onClearBucket?.();
  };

  const handleCopySummary = async () => {
    const md = buildDiagnosticMarkdown(
      {
        windowLabel,
        scopeLabel,
        filter,
        selectedProcess,
        selectedBucket,
        counts,
        visibleEvents,
      },
      t,
    );
    try {
      await navigator.clipboard.writeText(md);
      setCopied(true);
      toast.success(t('timeline.copiedToast'));
      window.setTimeout(() => setCopied(false), 1800);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(t('timeline.copyFailed', { error: msg }));
    }
  };

  return (
    <Panel padding="md" className="h-auto space-y-3">
      <PanelHeader
        icon={<ListFilter className="h-4 w-4" />}
        title={t('timeline.title')}
        meta={
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge tone="neutral" size="xs" mono>
              {rows.length}
              {rows.length !== visibleEvents.length ? ` / ${visibleEvents.length}` : ''}
            </Badge>
            {filter === 'anomaly_only' && counts.idleRecycle > 0 && (
              <span className="text-micro text-text-faint tabular-nums">
                {t('timeline.hiddenRecycle', { count: counts.idleRecycle })}
              </span>
            )}
          </div>
        }
        actions={
          <div className="flex flex-wrap items-center gap-1.5">
            {onProcessChange && (
              <Select
                value={selectedProcess}
                onValueChange={onProcessChange}
                options={processSelectOptions}
                ariaLabel={t('timeline.processAria')}
                size="sm"
                className="max-w-[160px] font-mono"
              />
            )}
            <Button
              variant="secondary"
              size="xs"
              onClick={() => void handleCopySummary()}
              title={t('timeline.copySummaryTitle')}
              className="h-7 px-2.5 text-micro"
            >
              {copied ? (
                <Check className="h-3 w-3 text-ok" />
              ) : (
                <Copy className="h-3 w-3" />
              )}
              <span>{copied ? t('timeline.copied') : t('timeline.copySummary')}</span>
            </Button>
          </div>
        }
      />

      {/* Filter chip bar */}
      <div className="flex flex-wrap items-center gap-1.5">
        {filterChips.map((chip) => {
          const active = filter === chip.id;
          return (
            <button
              key={chip.id}
              type="button"
              title={chip.label}
              onClick={() => onFilterChange(chip.id)}
              className={cn(
                'inline-flex items-center gap-1.5 h-7 rounded-md px-2.5 text-xs transition-colors cursor-pointer whitespace-nowrap border',
                chip.mono && 'font-mono',
                active
                  ? chip.id === 'anomaly_only'
                    ? 'bg-err-soft text-err border-err-border font-medium'
                    : 'bg-accent-soft text-accent border-accent-border font-medium'
                  : 'bg-sunken text-text-2 border-line-subtle hover:bg-overlay hover:text-text',
              )}
            >
              <span>{chip.label}</span>
              {chip.count !== undefined && (
                <span className="font-mono text-micro tabular-nums opacity-80">
                  {chip.count}
                </span>
              )}
            </button>
          );
        })}

        {filter !== 'anomaly_only' && counts.idleRecycle > 0 && (
          <button
            type="button"
            aria-pressed={!hideIdleRecycle}
            onClick={() => setHideIdleRecycle((v) => !v)}
            className={cn(
              'inline-flex items-center gap-1 h-7 rounded-md px-2 text-micro transition-colors cursor-pointer whitespace-nowrap border',
              hideIdleRecycle
                ? 'bg-sunken text-text-faint border-line-subtle hover:text-text-2'
                : 'bg-sunken text-text-3 border-line-subtle hover:bg-overlay hover:text-text',
            )}
          >
            <span>{hideIdleRecycle ? t('timeline.showRecycle') : t('timeline.recycleChip')}</span>
            <span className="font-mono tabular-nums">{counts.idleRecycle}</span>
          </button>
        )}

        {selectedBucket && (
          <button
            type="button"
            onClick={() => onClearBucket?.()}
            className="inline-flex items-center gap-1 h-7 rounded-md border border-accent-border bg-accent-soft px-2 font-mono text-micro text-accent hover:bg-selected cursor-pointer"
          >
            <span>{t('timeline.bucketChip', { label: selectedBucket.label })}</span>
            <X className="h-3 w-3" />
          </button>
        )}

        {hasAnyFilter && (
          <Button
            variant="ghost"
            size="xs"
            onClick={handleResetAll}
            className="h-7 text-micro text-text-3 hover:text-text"
          >
            {t('timeline.resetFilters')}
          </Button>
        )}
      </div>

      {error ? (
        <div className="flex h-[220px] items-center justify-center rounded-lg bg-sunken px-4 text-sm text-err">
          {t('timeline.loadError', { error })}
        </div>
      ) : loading && events.length === 0 ? (
        <div className="space-y-2 rounded-lg bg-sunken p-3">
          {[0, 1, 2, 3, 4].map((i) => (
            <div key={i} className="h-10 rounded bg-overlay animate-pulse" />
          ))}
        </div>
      ) : rows.length === 0 ? (
        <div className="flex h-[200px] flex-col items-center justify-center gap-2 rounded-lg bg-sunken px-4 text-center">
          <p className="text-sm text-text-2">{t('timeline.emptyTitle')}</p>
          <p className="text-xs text-text-3">{t('timeline.emptyHint')}</p>
          {hasAnyFilter && (
            <Button variant="secondary" size="xs" onClick={handleResetAll} className="mt-1">
              {t('timeline.resetFilters')}
            </Button>
          )}
        </div>
      ) : (
        <div className="max-h-[380px] overflow-y-auto overscroll-contain rounded-lg bg-sunken divide-y divide-line-subtle">
          {rows.map((row) => {
            const ev = row.head;
            const meta = kindMeta(ev.kind, t);
            const Icon = meta.icon;
            const expanded = expandedKey === row.rowKey;
            const isConnDrop = ev.kind === 'conn_drop';
            const closeReason = isConnDrop ? resolveCloseReason(ev) : 'normal';
            const isAnomaly = isConnDrop && closeReason === 'anomaly_drop';
            const isIdleRecycle = isConnDrop && closeReason === 'idle_recycle';
            const isGrouped = row.items.length > 1;
            const rangeText = isGrouped
              ? `${formatTimeShort(row.startTs).slice(0, 5)}–${formatTimeShort(row.endTs).slice(0, 5)}`
              : '';
            const canOpenConn = isConnDrop && Boolean(ev.conn_id) && Boolean(onSelectConn);
            const processLabel = (ev.process ?? '').trim();
            const reasonSubtitle = isConnDrop
              ? formatCloseReasonSubtitle(closeReason, ev)
              : '';

            return (
              <div key={row.rowKey}>
                <div
                  className={cn(
                    'flex w-full items-start gap-2 px-3 py-2.5 transition-colors',
                    expanded ? 'bg-overlay' : 'hover:bg-hover/70',
                  )}
                >
                  <button
                    type="button"
                    onClick={() => setExpandedKey(expanded ? null : row.rowKey)}
                    aria-expanded={expanded}
                    className="flex flex-1 min-w-0 items-start gap-2.5 text-left cursor-pointer"
                  >
                    <span className="mt-0.5 text-text-3 shrink-0">
                      {expanded ? (
                        <ChevronDown className="h-3.5 w-3.5" />
                      ) : (
                        <ChevronRight className="h-3.5 w-3.5" />
                      )}
                    </span>

                    <span className="w-[104px] shrink-0 font-mono text-micro text-text-3 leading-5 tabular-nums">
                      {formatDateTimeShort(row.endTs)}
                    </span>

                    {isAnomaly ? (
                      <Badge tone="err" size="xs" className="shrink-0 mt-0.5">
                        <span className="fail-cross scale-75 text-err" aria-hidden="true" />
                        {t('timeline.kind.anomaly')}
                      </Badge>
                    ) : isIdleRecycle ? (
                      <Badge tone="neutral" size="xs" className="shrink-0 mt-0.5">
                        {t('timeline.kind.recycle')}
                      </Badge>
                    ) : isConnDrop ? (
                      <Badge tone="neutral" size="xs" className="shrink-0 mt-0.5 text-text-faint">
                        {t('timeline.kind.drop')}
                      </Badge>
                    ) : (
                      <Badge tone={meta.tone} size="xs" className="shrink-0 mt-0.5">
                        <Icon className="h-3 w-3" />
                        {meta.text}
                      </Badge>
                    )}

                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span
                          className={cn(
                            'text-xs font-medium break-words',
                            isAnomaly
                              ? 'text-text'
                              : isConnDrop
                                ? 'text-text-2'
                                : 'text-text',
                          )}
                        >
                          {isConnDrop && ev.host
                            ? ev.host
                            : sanitizeHint(ev.title)}
                          {isGrouped && (
                            <span className="ml-1.5 font-mono text-warn">
                              × {row.items.length}
                            </span>
                          )}
                        </span>
                        {isGrouped && rangeText && (
                          <span className="font-mono text-micro text-text-faint tabular-nums">
                            ({rangeText})
                          </span>
                        )}
                        {isConnDrop && (
                          <Badge
                            tone="neutral"
                            size="xs"
                            mono={Boolean(processLabel)}
                            className={processLabel ? undefined : 'text-text-faint'}
                          >
                            {processLabel || t('timeline.viaProxyPort')}
                          </Badge>
                        )}
                        {!isConnDrop && ev.host && (
                          <span className="font-mono text-micro text-text-3 cjk-truncate max-w-[260px]">
                            {ev.host}
                          </span>
                        )}
                      </div>
                      {isConnDrop && (
                        <div
                          className={cn(
                            'text-micro',
                            isAnomaly ? 'text-drift' : 'text-text-faint',
                          )}
                        >
                          {reasonSubtitle}
                        </div>
                      )}
                    </div>

                    <div className="hidden sm:flex items-center gap-3 shrink-0 text-micro font-mono text-text-3 tabular-nums pt-0.5">
                      {ev.duration_ms !== undefined && ev.duration_ms > 0 && (
                        <span className={isAnomaly ? 'text-drift' : undefined}>
                          {t('timeline.dur', { duration: formatDuration(ev.duration_ms) })}
                        </span>
                      )}
                      {ev.idle_ms !== undefined && ev.idle_ms > 0 && (
                        <span>{t('timeline.idle', { duration: formatDuration(ev.idle_ms) })}</span>
                      )}
                    </div>
                  </button>

                  {canOpenConn && ev.conn_id && (
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        onSelectConn!(ev.conn_id!);
                      }}
                      title={t('timeline.openStripTitle')}
                      className="inline-flex items-center gap-0.5 shrink-0 mt-0.5 rounded-sm px-1.5 py-0.5 text-micro text-text-3 hover:bg-canvas hover:text-accent transition-colors cursor-pointer"
                    >
                      <span className="hidden md:inline">{t('timeline.openStrip')}</span>
                      <ArrowUpRight className="h-3 w-3" />
                    </button>
                  )}
                </div>

                {expanded && isGrouped ? (
                  <div className="bg-canvas/70 border-t border-line-subtle px-9 py-2.5 space-y-1.5">
                    <div className="text-micro text-text-3">
                      {t('timeline.groupedRetries', { count: row.items.length })}
                    </div>
                    <ul className="divide-y divide-line-subtle/60 rounded-md bg-sunken">
                      {row.items.map((item) => (
                        <li
                          key={item.id}
                          className="flex flex-col gap-1 px-2.5 py-1.5 text-micro"
                        >
                          <div className="flex flex-wrap items-center gap-2 font-mono text-text-2 tabular-nums">
                            <span className="text-text-3">{formatDateTimeShort(item.ts)}</span>
                            <span>{sanitizeHint(item.title)}</span>
                          </div>
                          {item.detail && (
                            <pre className="whitespace-pre-wrap break-all font-mono text-micro text-text-faint leading-relaxed">
                              {sanitizeHint(item.detail)}
                            </pre>
                          )}
                        </li>
                      ))}
                    </ul>
                  </div>
                ) : expanded ? (
                  <div className="bg-canvas/70 border-t border-line-subtle px-9 py-3 text-xs space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap gap-x-5 gap-y-1.5 text-micro">
                        <div>
                          <span className="text-text-3 mr-1.5">{t('timeline.eventType')}</span>
                          <span className="font-mono text-text-2">{meta.label}</span>
                        </div>
                        {isConnDrop && (
                          <div>
                            <span className="text-text-3 mr-1.5">close_reason</span>
                            <span className="font-mono text-text-2">{closeReason}</span>
                          </div>
                        )}
                        {ev.duration_ms !== undefined && (
                          <div>
                            <span className="text-text-3 mr-1.5">dur</span>
                            <span className="font-mono text-text-2 tabular-nums">
                              {formatDuration(ev.duration_ms)}
                            </span>
                          </div>
                        )}
                        {ev.idle_ms !== undefined && (
                          <div>
                            <span className="text-text-3 mr-1.5">idle</span>
                            <span className="font-mono text-text-2 tabular-nums">
                              {formatDuration(ev.idle_ms)}
                            </span>
                          </div>
                        )}
                        {ev.matched_window_s !== undefined && ev.matched_window_s > 0 && (
                          <div>
                            <span className="text-text-3 mr-1.5">matched_window_s</span>
                            <span className="font-mono text-text-2 tabular-nums">
                              {ev.matched_window_s}s
                            </span>
                          </div>
                        )}
                        {isConnDrop && (
                          <div>
                            <span className="text-text-3 mr-1.5">correlated_error</span>
                            <span
                              className={cn(
                                'font-mono',
                                ev.correlated_error ? 'text-err font-medium' : 'text-text-2',
                              )}
                            >
                              {String(Boolean(ev.correlated_error))}
                            </span>
                          </div>
                        )}
                        {(ev.rule || ev.rule_payload) && (
                          <div>
                            <span className="text-text-3 mr-1.5">rule</span>
                            <span className="font-mono text-text-2">
                              {ev.rule || '—'}
                              {ev.rule_payload ? ` · ${ev.rule_payload}` : ''}
                            </span>
                          </div>
                        )}
                      </div>

                      {canOpenConn && ev.conn_id && (
                        <Button
                          variant="secondary"
                          size="xs"
                          onClick={(e) => {
                            e.stopPropagation();
                            onSelectConn!(ev.conn_id!);
                          }}
                        >
                          {t('timeline.openStrip')}
                          <ArrowUpRight className="h-3 w-3" />
                        </Button>
                      )}
                    </div>
                    {ev.chain && ev.chain.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1 text-micro">
                        <span className="text-text-3 mr-1">{t('timeline.proxyChain')}</span>
                        {ev.chain.map((hop, idx) => (
                          <span key={`${hop}-${idx}`} className="inline-flex items-center gap-1">
                            {idx > 0 && <span className="text-text-faint">›</span>}
                            <span
                              className={cn(
                                'font-mono',
                                idx === ev.chain!.length - 1 ? 'text-accent' : 'text-text-2',
                              )}
                            >
                              {hop}
                            </span>
                          </span>
                        ))}
                      </div>
                    )}
                    {ev.detail && (
                      <pre className="whitespace-pre-wrap break-all rounded-md bg-sunken px-3 py-2 font-mono text-micro leading-relaxed text-text-2">
                        {sanitizeHint(ev.detail)}
                      </pre>
                    )}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </Panel>
  );
}
