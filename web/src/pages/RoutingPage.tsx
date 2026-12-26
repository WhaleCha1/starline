import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Calendar, History, RotateCcw } from 'lucide-react';
import { toast } from 'sonner';
import { api, type DelayPreset, type RoutingResponse } from '../api';
import { useI18n } from '../i18n';
import type { ActiveConnection, ProxyGroup, TimeWindow } from '../types';
import {
  delayHealthKpiTone,
  formatDateTimeShort,
  formatDuration,
  formatTimeShort,
  resolveDelayHealth,
} from '../lib/format';
import { parseProxyLabel } from '../lib/proxyDisplay';
import {
  Button,
  ChainBreadcrumb,
  ConfirmAction,
  GLOSSARY,
  HelpTip,
  KpiSlab,
  Panel,
  SegmentedSwitch,
  StatusPill,
} from '../components/ui';
import { RoutingFlowCanvas, type SelectionMode } from '../components/RoutingFlowCanvas';
import { ActivityStrip } from '../components/ActivityStrip';

type ScrubberMode = 'live' | 'today' | 'yesterday' | 'date';

export interface RoutingPageProps {
  groups: ProxyGroup[];
  activeConns: ActiveConnection[];
  windowRange: TimeWindow;
  onRefreshGlobal: () => void;
  sidebarCollapsed: boolean;
  defaultGroup?: string;
}

function isoDateOffset(daysAgo: number): string {
  const d = new Date();
  d.setDate(d.getDate() - daysAgo);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const da = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${da}`;
}

const AUTO_GROUP_TYPES = new Set(['Fallback', 'URLTest', 'LoadBalance']);

export function RoutingPage({
  groups,
  activeConns,
  windowRange,
  onRefreshGlobal,
  sidebarCollapsed,
  defaultGroup,
}: RoutingPageProps) {
  const { t } = useI18n();
  const [searchParams] = useSearchParams();
  const initialConnId = searchParams.get('conn_id')?.trim() ?? '';
  const initialGroupParam = searchParams.get('group')?.trim() ?? '';

  const [selectionMode, setSelectionMode] = useState<SelectionMode>(
    initialConnId ? 'conn' : 'group',
  );
  const [selectedGroup, setSelectedGroup] = useState<string>(initialGroupParam);
  const [selectedConnId, setSelectedConnId] = useState<string>(initialConnId);

  // Sync deep-link query params when navigating from Logs / Diagnostics / Connections
  useEffect(() => {
    const connParam = searchParams.get('conn_id')?.trim();
    const groupParam = searchParams.get('group')?.trim();
    if (connParam) {
      setSelectionMode('conn');
      setSelectedConnId(connParam);
    } else if (groupParam) {
      setSelectionMode('group');
      setSelectedGroup(groupParam);
    }
  }, [searchParams]);
  const [scrubberMode, setScrubberMode] = useState<ScrubberMode>('live');
  const [customDate, setCustomDate] = useState<string>(() => isoDateOffset(2));
  const [routingState, setRoutingState] = useState<{ key: string; data: RoutingResponse } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [delayPendingTarget, setDelayPendingTarget] = useState<string | null>(null);
  const [unpinPending, setUnpinPending] = useState(false);

  // ConfirmAction state for switching Fallback/URLTest groups
  const [confirmSwitch, setConfirmSwitch] = useState<{
    group: string;
    groupType: string;
    target: string;
  } | null>(null);
  const [switchPending, setSwitchPending] = useState(false);
  const [switchError, setSwitchError] = useState<string | null>(null);

  // Track rationale announcement only when selection or chain changes (avoid 1s polling noise)
  const lastRationaleRef = useRef<string>('');
  const [liveRationale, setLiveRationale] = useState<string>('');

  // Auto-pick default group and reconcile if a profile switch removes the selected group
  useEffect(() => {
    if (groups.length === 0) return;
    if (selectedGroup && groups.some((g) => g.name === selectedGroup)) return;
    const configured = defaultGroup?.trim();
    const preferred =
      (configured ? groups.find((g) => g.name === configured) : undefined) ??
      groups.find((g) => !g.hidden && g.tier === 'business') ??
      groups.find((g) => !g.hidden) ??
      groups[0];
    if (preferred) setSelectedGroup(preferred.name);
  }, [groups, selectedGroup, defaultGroup]);

  // Auto-pick first active conn when switching to conn mode (preserve deep-linked conn_id for historical sessions)
  useEffect(() => {
    if (selectionMode !== 'conn') return;
    if (selectedConnId) return;
    if (activeConns.length > 0) setSelectedConnId(activeConns[0].id);
  }, [selectionMode, activeConns, selectedConnId]);

  const queryDate = useMemo(() => {
    if (scrubberMode === 'today') return isoDateOffset(0);
    if (scrubberMode === 'yesterday') return isoDateOffset(1);
    if (scrubberMode === 'date') return customDate;
    return undefined;
  }, [scrubberMode, customDate]);

  const isReplay = scrubberMode !== 'live';
  const requestKey = `${selectionMode}:${selectionMode === 'group' ? selectedGroup : selectedConnId}:${windowRange}:${queryDate ?? 'live'}`;
  const routing = routingState?.key === requestKey ? routingState.data : null;

  useEffect(() => {
    if (selectionMode === 'group' && !selectedGroup) return;
    if (selectionMode === 'conn' && !selectedConnId) return;

    let cancelled = false;
    const ctrl = new AbortController();

    const fetchRouting = async () => {
      try {
        const res = await api.routing(
          {
            group: selectionMode === 'group' ? selectedGroup : undefined,
            conn_id: selectionMode === 'conn' ? selectedConnId : undefined,
            window: windowRange,
            date: queryDate,
          },
          ctrl.signal,
        );
        if (cancelled) return;
        setRoutingState({ key: requestKey, data: res });
        setError(null);
        const key = `${requestKey}:${res.group?.now ?? ''}:${res.rationale}`;
        if (lastRationaleRef.current !== key) {
          lastRationaleRef.current = key;
          setLiveRationale(res.rationale || '');
        }
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    setError(null);
    lastRationaleRef.current = '';
    setLiveRationale('');
    setLoading(true);
    void fetchRouting();
    if (isReplay) {
      return () => {
        cancelled = true;
        ctrl.abort();
      };
    }
    const timer = window.setInterval(() => void fetchRouting(), 2500);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearInterval(timer);
    };
  }, [selectionMode, selectedGroup, selectedConnId, windowRange, queryDate, isReplay, requestKey]);

  const executeSwitch = useCallback(
    async (group: string, target: string) => {
      setSwitchPending(true);
      setSwitchError(null);
      try {
        const res = await api.switchProxy(group, { target, close_conns: false });
        toast.success(
          `${t('routing.switched', {
            group: parseProxyLabel(res.group).cleanName,
            target: parseProxyLabel(res.now).cleanName,
          })}${res.fixed ? t('routing.switchedFixedSuffix') : ''}`,
        );
        setConfirmSwitch(null);
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setSwitchError(msg);
        toast.error(t('routing.switchFailed', { error: msg }), { duration: 8000 });
      } finally {
        setSwitchPending(false);
      }
    },
    [onRefreshGlobal, t],
  );

  const handleRequestSwitch = useCallback(
    (group: string, target: string) => {
      const groupObj = groups.find((g) => g.name === group);
      const groupType = groupObj?.type ?? routing?.group?.type ?? 'Selector';
      if (AUTO_GROUP_TYPES.has(groupType)) {
        setSwitchError(null);
        setConfirmSwitch({ group, groupType, target });
        return;
      }
      void executeSwitch(group, target);
    },
    [groups, routing, executeSwitch],
  );

  const handleUnpin = useCallback(
    async (group: string) => {
      setUnpinPending(true);
      try {
        await api.unpinProxy(group);
        toast.success(t('routing.unpinned', { group }));
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('routing.unpinFailed', { error: msg }), { duration: 8000 });
      } finally {
        setUnpinPending(false);
      }
    },
    [onRefreshGlobal, t],
  );

  const handleTestDelay = useCallback(
    async (group: string, name?: string) => {
      const targetKey = name ?? group;
      setDelayPendingTarget(targetKey);
      try {
        const preset: DelayPreset = 'gstatic_204';
        const res = await api.testDelay({
          group: name ? undefined : group,
          name,
          preset,
          timeout_ms: 5000,
        });
        const okCount = res.results.filter((r) => r.alive).length;
        toast.success(
          t('routing.delayDone', {
            ok: okCount,
            total: res.results.length,
            elapsed: res.elapsed_ms,
          }),
        );
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('routing.delayFailed', { error: msg }), { duration: 8000 });
      } finally {
        setDelayPendingTarget(null);
      }
    },
    [onRefreshGlobal, t],
  );

  const chainForCrumb = useMemo(() => {
    if (selectionMode === 'conn') {
      const conn = activeConns.find((c) => c.id === selectedConnId);
      if (conn?.chain?.length) return conn.chain;
    }
    const hops: string[] = [];
    if (routing?.group?.name) hops.push(routing.group.name);
    if (routing?.group?.now) hops.push(routing.group.now);
    const activeCand = routing?.candidates?.find((c) => c.is_active);
    const firstChild = activeCand?.hop_tree?.[0]?.name;
    if (firstChild && !hops.includes(firstChild)) hops.push(firstChild);
    return hops;
  }, [selectionMode, activeConns, selectedConnId, routing]);

  const kpis = routing?.kpis;
  const kpiDelayHealth = resolveDelayHealth(
    kpis?.delay_health,
    routing?.group?.alive,
    kpis?.current_delay_ms,
  );
  const medianSamples = kpis?.delay_sample_count ?? 0;
  const medianDiff = kpis?.median_delay_diff_ms;
  const hasReliableMedian = medianSamples >= 3 && medianDiff !== null && medianDiff !== undefined;
  const marks = routing?.scrubber_marks ?? [];

  // Position scrubber marks by real timestamps strictly within the selected windowRange (zero edge clamping pile-up).
  const { clusteredMarks, axisStartLabel, axisMidLabel, axisEndLabel, outOfWindowCount } = useMemo(() => {
    const windowMsMap: Record<TimeWindow, number> = {
      '1h': 3600_000,
      '6h': 6 * 3600_000,
      '24h': 24 * 3600_000,
      '7d': 7 * 24 * 3600_000,
    };
    const validMarkTimes = marks
      .map((m) => Date.parse(m.ts))
      .filter((t) => Number.isFinite(t));

    let endMs = routing?.activity?.window_end ? Date.parse(routing.activity.window_end) : NaN;
    if (!Number.isFinite(endMs)) {
      endMs = validMarkTimes.length > 0 ? Math.max(...validMarkTimes) : Date.now();
    }
    const startMs = endMs - (windowMsMap[windowRange] ?? 24 * 3600_000);
    const spanMs = Math.max(60_000, endMs - startMs);

    type Cluster = {
      leftPct: number;
      ts: string;
      kind: 'conn_drop' | 'proxy_switch' | 'agy_retry';
      count: number;
      labels: string[];
    };
    const binSizePct = 5.0;
    const byBin = new Map<number, Cluster>();
    let skipped = 0;
    for (const m of marks) {
      const t = Date.parse(m.ts);
      if (!Number.isFinite(t)) continue;
      if (t < startMs || t > endMs) {
        skipped += 1;
        continue;
      }
      const pct = Math.max(2, Math.min(98, ((t - startMs) / spanMs) * 100));
      const bin = Math.round(pct / binSizePct);
      const existing = byBin.get(bin);
      if (!existing) {
        byBin.set(bin, {
          leftPct: pct,
          ts: m.ts,
          kind: m.kind,
          count: 1,
          labels: [m.label],
        });
      } else {
        existing.count += 1;
        if (existing.labels.length < 3) existing.labels.push(m.label);
        if (m.kind === 'conn_drop') existing.kind = 'conn_drop';
        else if (m.kind === 'proxy_switch' && existing.kind === 'agy_retry') {
          existing.kind = 'proxy_switch';
        }
      }
    }

    const fmtAxis = (ms: number) => {
      const iso = new Date(ms).toISOString();
      // Include MM-DD on >= 24h windows so start and end timestamps are unambiguous.
      if (windowRange === '24h' || windowRange === '7d') {
        return formatDateTimeShort(iso).slice(0, 11);
      }
      return formatTimeShort(iso);
    };

    return {
      clusteredMarks: Array.from(byBin.values()),
      axisStartLabel: fmtAxis(startMs),
      axisMidLabel: fmtAxis((startMs + endMs) / 2),
      axisEndLabel: fmtAxis(endMs),
      outOfWindowCount: skipped,
    };
  }, [marks, windowRange, routing?.activity?.window_end]);

  return (
    <div className="space-y-3 min-w-0">
      {/* Replay warning banner */}
      {isReplay && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-info-border bg-info-soft px-3.5 py-2 text-xs text-info">
          <div className="inline-flex items-center gap-2">
            <StatusPill state="replay" label={t('routing.replay.badge')} />
            <span>
              {t('routing.replay.prefix')}{' '}
              <span className="font-mono font-medium">{queryDate}</span>{' '}
              {t('routing.replay.suffix')}
            </span>
          </div>
          <Button
            variant="secondary"
            size="xs"
            onClick={() => setScrubberMode('live')}
            className="h-7 border-info-border bg-raised px-2.5 text-text"
          >
            <RotateCcw className="h-3 w-3" />
            {t('routing.replay.backToLive')}
          </Button>
        </div>
      )}

      {/* Top rationale bar + 3-cell KpiSlab */}
      <div className="grid grid-cols-1 xl:grid-cols-12 gap-3 items-stretch">
        <Panel padding="sm" className="xl:col-span-7 justify-between gap-1.5">
          <div className="flex items-start justify-between gap-3">
            <div className="space-y-1 min-w-0">
              <div className="text-micro font-medium text-text-3 cjk-label">
                {t('routing.rationale.heading')}
              </div>
              <p
                aria-live="polite"
                className="text-sm text-text leading-relaxed break-words"
              >
                {error
                  ? t('routing.apiError', { error })
                  : liveRationale ||
                    (loading && !routing
                      ? t('routing.loadingRationale')
                      : t('routing.rationaleUpdated'))}
              </p>
            </div>
          </div>
          <div className="pt-2 border-t border-line-subtle">
            <ChainBreadcrumb
              chain={chainForCrumb}
              isolation={routing?.isolation_status}
            />
          </div>
        </Panel>

        <div className="xl:col-span-5 min-w-0">
          <KpiSlab
            columns={3}
            compact
            loading={loading && !routing}
            className="h-full"
            items={[
              {
                label: t('routing.kpi.delay'),
                value: kpis && kpis.current_delay_ms > 0 ? Math.round(kpis.current_delay_ms) : '—',
                unit: kpis && kpis.current_delay_ms > 0 ? 'ms' : undefined,
                tone: delayHealthKpiTone(kpiDelayHealth),
                meta: hasReliableMedian
                  ? Math.round(medianDiff) === 0
                    ? t('routing.kpi.delayMedianEven')
                    : t('routing.kpi.delayMedianDiff', {
                        diff: `${medianDiff > 0 ? '+' : ''}${Math.round(medianDiff)}`,
                      })
                  : undefined,
                hint: hasReliableMedian && kpis?.median_delay_ms
                  ? t('routing.kpi.delayMedianHint', {
                      ms: Math.round(kpis.median_delay_ms),
                      count: medianSamples,
                    })
                  : t('routing.kpi.delayMedianInsufficient'),
              },
              {
                label: t('routing.kpi.activeIdle'),
                value: kpis ? kpis.active_count : '—',
                unit: kpis ? t('routing.unit.conn') : undefined,
                tone:
                  (kpis?.max_idle_ms ?? 0) >= 50_000
                    ? 'drift'
                    : (kpis?.max_idle_ms ?? 0) >= 30_000
                      ? 'warn'
                      : 'default',
                hint: kpis
                  ? t('routing.kpi.idlePeakHint', { duration: formatDuration(kpis.max_idle_ms) })
                  : t('routing.kpi.waitingSamples'),
              },
              {
                label: (
                  <span className="inline-flex items-center gap-1">
                    <span>{t('routing.kpi.anomalyDrops')}</span>
                    <HelpTip
                      text={GLOSSARY.cliff_drop.summary}
                      label={t('routing.kpi.anomalyHelpLabel')}
                    />
                  </span>
                ),
                value: kpis
                  ? (kpis.anomaly_drop_count ?? kpis.cliff_drop_count ?? kpis.cliff_count)
                  : '—',
                unit: kpis ? t('routing.unit.times') : undefined,
                failMark:
                  (kpis?.anomaly_drop_count ?? kpis?.cliff_drop_count ?? kpis?.cliff_count ?? 0) > 0,
                tone:
                  (kpis?.anomaly_drop_count ?? kpis?.cliff_drop_count ?? kpis?.cliff_count ?? 0) > 0
                    ? 'drift'
                    : 'default',
                hint: kpis
                  ? `${t('routing.kpi.dropHint', { total: kpis.closed_count ?? kpis.drop_count })}${
                      (kpis.idle_recycle_count ?? 0) > 0
                        ? t('routing.kpi.dropIdleSuffix', { count: kpis.idle_recycle_count })
                        : ''
                    }`
                  : t('routing.kpi.statsWindow'),
              },
            ]}
          />
        </div>
      </div>

      {/* Centerpiece 3-column RoutingFlowCanvas */}
      <RoutingFlowCanvas
        selectionMode={selectionMode}
        onSelectionModeChange={setSelectionMode}
        groups={groups}
        activeConns={activeConns}
        selectedGroup={selectedGroup}
        onSelectGroup={setSelectedGroup}
        selectedConnId={selectedConnId}
        onSelectConn={setSelectedConnId}
        routing={routing}
        loading={loading}
        onSwitchCandidate={handleRequestSwitch}
        onUnpinGroup={(g) => void handleUnpin(g)}
        onTestDelay={(g, name) => void handleTestDelay(g, name)}
        delayPendingTarget={delayPendingTarget}
        unpinPending={unpinPending}
        layoutKey={sidebarCollapsed}
      />

      {/* Honest ActivityStrip */}
      <ActivityStrip activity={routing?.activity} loading={loading && !routing} />

      {/* Bottom Timeline Scrubber */}
      <Panel padding="sm" className="h-auto gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <History className="h-4 w-4 text-accent shrink-0" />
            <span className="text-micro font-medium text-text-3 cjk-label">
              {t('routing.scrubber.title')} · <span className="font-mono text-text-2">{windowRange}</span>
            </span>
            <SegmentedSwitch<ScrubberMode>
              value={scrubberMode}
              onChange={setScrubberMode}
              size="sm"
              ariaLabel={t('routing.scrubber.modeAria')}
              options={[
                { value: 'live', label: t('routing.scrubber.live') },
                { value: 'today', label: t('routing.scrubber.today') },
                { value: 'yesterday', label: t('routing.scrubber.yesterday') },
                {
                  value: 'date',
                  label: (
                    <span className="inline-flex items-center gap-1">
                      <Calendar className="h-3 w-3" />
                      {t('routing.scrubber.date')}
                    </span>
                  ),
                },
              ]}
            />
            {scrubberMode === 'date' && (
              <input
                type="date"
                value={customDate}
                max={isoDateOffset(0)}
                onChange={(e) => setCustomDate(e.target.value)}
                aria-label={t('routing.scrubber.pickDateAria')}
                className="h-7 rounded-md border border-line bg-sunken px-2 font-mono text-micro text-text"
              />
            )}
          </div>

          <div className="flex items-center gap-3 text-micro text-text-3">
            <span className="inline-flex items-center gap-1 text-drift">
              <span className="fail-cross scale-75 text-drift" aria-hidden="true" />
              {t('routing.scrubber.legendDrop')}
            </span>
            <span className="inline-flex items-center gap-1 text-info">
              <span className="inline-block h-2 w-2 rotate-45 bg-info" aria-hidden="true" />
              {t('routing.scrubber.legendSwitch')}
            </span>
            <span className="inline-flex items-center gap-1 text-warn">
              <span className="inline-block h-2.5 w-[2px] bg-warn" aria-hidden="true" />
              {t('routing.scrubber.legendRetry')}
            </span>
            {isReplay && (
              <Button variant="primary" size="xs" onClick={() => setScrubberMode('live')}>
                <RotateCcw className="h-3 w-3" />
                {t('routing.replay.backToLive')}
              </Button>
            )}
          </div>
        </div>

        {/* Event density rail positioned by real timestamps */}
        <div className="space-y-1">
          <div className="relative h-8 w-full rounded-md bg-sunken/80 px-2 overflow-hidden flex items-center">
            <div className="h-[1px] w-full bg-line" />
            {clusteredMarks.length === 0 ? (
              <span className="absolute inset-0 flex items-center justify-center text-micro text-text-faint">
                {t('routing.scrubber.empty')}
              </span>
            ) : (
              clusteredMarks.map((c, idx) => {
                const retryBarH = Math.min(22, 8 + Math.round(Math.log2(c.count + 1) * 3.5));
                const markTitle = `${formatDateTimeShort(c.ts)} · ${c.labels.join('；')}${
                  c.count > 1 ? t('routing.scrubber.clusterCount', { count: c.count }) : ''
                }`;
                return (
                <button
                  key={`${c.ts}-${c.kind}-${idx}`}
                  type="button"
                  title={markTitle}
                  aria-label={markTitle}
                  style={{ left: `${c.leftPct}%` }}
                  className="absolute -translate-x-1/2 flex h-7 min-w-3 items-center justify-center rounded-sm cursor-pointer focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-focus"
                >
                  {c.kind === 'conn_drop' ? (
                    <span className="fail-cross text-drift" aria-hidden="true" />
                  ) : c.kind === 'proxy_switch' ? (
                    <span className="inline-block h-2 w-2 rotate-45 bg-info" aria-hidden="true" />
                  ) : (
                    <span
                      className="inline-block w-[3px] rounded-full bg-warn/85 hover:bg-warn transition-colors"
                      style={{ height: `${retryBarH}px` }}
                      aria-hidden="true"
                    />
                  )}
                </button>
                );
              })
            )}
          </div>
          <div className="flex items-center justify-between text-micro font-mono text-text-faint tabular-nums px-0.5">
            <span>{axisStartLabel}</span>
            <span className="flex items-center gap-2">
              <span>{axisMidLabel}</span>
              {outOfWindowCount > 0 && (
                <span className="font-sans text-text-faint">
                  {t('routing.scrubber.filteredOut', { count: outOfWindowCount })}
                </span>
              )}
            </span>
            <span>{axisEndLabel}</span>
          </div>
        </div>
      </Panel>

      {/* ConfirmAction for Fallback / URLTest fixed pin */}
      <ConfirmAction
        open={Boolean(confirmSwitch)}
        onOpenChange={(open) => {
          if (!open) setConfirmSwitch(null);
        }}
        title={t('routing.confirmPin.title')}
        tone="warn"
        pending={switchPending}
        error={switchError}
        confirmLabel={t('routing.confirmPin.confirm')}
        description={
          confirmSwitch && (
            <span>
              {t('routing.confirmPin.prefix')}
              <span className="font-mono font-medium text-text">{confirmSwitch.group}</span> (
              <span className="font-mono">{confirmSwitch.groupType}</span>)
              {t('routing.confirmPin.middle')}
              <span className="font-mono font-medium text-accent">{confirmSwitch.target}</span>
              {t('routing.confirmPin.suffix')}
            </span>
          )
        }
        impact={t('routing.confirmPin.impact')}
        onConfirm={() => {
          if (confirmSwitch) {
            return executeSwitch(confirmSwitch.group, confirmSwitch.target);
          }
        }}
      />
    </div>
  );
}
