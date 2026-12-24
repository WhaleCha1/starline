import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Calendar, History, RotateCcw } from 'lucide-react';
import { toast } from 'sonner';
import { api, type DelayPreset, type RoutingResponse } from '../api';
import type { ActiveConnection, ProxyGroup, TimeWindow } from '../types';
import {
  delayHealthKpiTone,
  formatDateTimeShort,
  formatDuration,
  formatTimeShort,
  resolveDelayHealth,
} from '../lib/format';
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
  const [routing, setRouting] = useState<RoutingResponse | null>(null);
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
  const [liveRationale, setLiveRationale] = useState<string>('正在加载路由状态…');

  // Auto-pick default group (prefer profile ui.default_group, else first visible business group)
  useEffect(() => {
    if (selectedGroup || groups.length === 0) return;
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
        setRouting(res);
        setError(null);
        const key = `${selectionMode}:${selectedGroup}:${selectedConnId}:${res.group?.now ?? ''}:${res.rationale}`;
        if (lastRationaleRef.current !== key) {
          lastRationaleRef.current = key;
          setLiveRationale(res.rationale || '当前路径已更新。');
        }
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    setLoading((prev) => (routing ? prev : true));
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
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectionMode, selectedGroup, selectedConnId, windowRange, queryDate, isReplay]);

  const executeSwitch = useCallback(
    async (group: string, target: string) => {
      setSwitchPending(true);
      setSwitchError(null);
      try {
        const res = await api.switchProxy(group, { target, close_conns: false });
        toast.success(`已切换 ${res.group} → ${res.now}${res.fixed ? '（已手动固定，自动切换暂停）' : ''}`);
        setConfirmSwitch(null);
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setSwitchError(msg);
        toast.error(`切换失败：${msg}`, { duration: Infinity });
      } finally {
        setSwitchPending(false);
      }
    },
    [onRefreshGlobal],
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
        toast.success(`已解除 ${group} 的手动固定，恢复自动切换`);
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`解除锁定失败：${msg}`, { duration: Infinity });
      } finally {
        setUnpinPending(false);
      }
    },
    [onRefreshGlobal],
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
        toast.success(`测速完成：${okCount}/${res.results.length} 可用 (${res.elapsed_ms} ms)`);
        onRefreshGlobal();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`测速失败：${msg}`, { duration: Infinity });
      } finally {
        setDelayPendingTarget(null);
      }
    },
    [onRefreshGlobal],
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
            <StatusPill state="replay" label="历史回放" />
            <span>
              当前查看日期 <span className="font-mono font-medium">{queryDate}</span> 的聚合快照（60s 分桶）。
            </span>
          </div>
          <Button
            variant="secondary"
            size="xs"
            onClick={() => setScrubberMode('live')}
            className="h-7 border-info-border bg-raised px-2.5 text-text"
          >
            <RotateCcw className="h-3 w-3" />
            回到实时
          </Button>
        </div>
      )}

      {/* Top rationale bar + 3-cell KpiSlab */}
      <div className="grid grid-cols-1 xl:grid-cols-12 gap-3 items-stretch">
        <Panel padding="sm" className="xl:col-span-7 justify-between gap-1.5">
          <div className="flex items-start justify-between gap-3">
            <div className="space-y-1 min-w-0">
              <div className="text-micro font-medium text-text-3 cjk-label">
                当前路由判定
              </div>
              <p
                aria-live="polite"
                className="text-sm text-text leading-relaxed break-words"
              >
                {error ? `路由接口异常：${error}` : liveRationale}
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
                label: '当前延迟',
                value: kpis && kpis.current_delay_ms > 0 ? Math.round(kpis.current_delay_ms) : '—',
                unit: kpis && kpis.current_delay_ms > 0 ? 'ms' : undefined,
                tone: delayHealthKpiTone(kpiDelayHealth),
                meta: hasReliableMedian
                  ? Math.round(medianDiff) === 0
                    ? '持平中位'
                    : `${medianDiff > 0 ? '+' : ''}${Math.round(medianDiff)} ms vs 中位`
                  : undefined,
                hint: hasReliableMedian && kpis?.median_delay_ms
                  ? `中位 ${Math.round(kpis.median_delay_ms)} ms · n=${medianSamples}`
                  : '中位样本不足',
              },
              {
                label: '活跃 / 最大静默',
                value: kpis ? kpis.active_count : '—',
                unit: kpis ? '条' : undefined,
                tone:
                  (kpis?.max_idle_ms ?? 0) >= 50_000
                    ? 'drift'
                    : (kpis?.max_idle_ms ?? 0) >= 30_000
                      ? 'warn'
                      : 'default',
                hint: kpis ? `静默峰值 ${formatDuration(kpis.max_idle_ms)}` : '等待采样',
              },
              {
                label: (
                  <span className="inline-flex items-center gap-1">
                    <span>异常中断</span>
                    <HelpTip text={GLOSSARY.cliff_drop.summary} label="异常中断与空闲回收的区别" />
                  </span>
                ),
                value: kpis
                  ? (kpis.anomaly_drop_count ?? kpis.cliff_drop_count ?? kpis.cliff_count)
                  : '—',
                unit: kpis ? '次' : undefined,
                failMark:
                  (kpis?.anomaly_drop_count ?? kpis?.cliff_drop_count ?? kpis?.cliff_count ?? 0) > 0,
                tone:
                  (kpis?.anomaly_drop_count ?? kpis?.cliff_drop_count ?? kpis?.cliff_count ?? 0) > 0
                    ? 'drift'
                    : 'default',
                hint: kpis
                  ? `窗口总断开 ${kpis.closed_count ?? kpis.drop_count} 次${
                      (kpis.idle_recycle_count ?? 0) > 0
                        ? ` · 另含 ${kpis.idle_recycle_count} 次空闲回收`
                        : ''
                    }`
                  : '统计窗口',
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
              事件分布 · <span className="font-mono text-text-2">{windowRange}</span>
            </span>
            <SegmentedSwitch<ScrubberMode>
              value={scrubberMode}
              onChange={setScrubberMode}
              size="sm"
              ariaLabel="时间轴模式"
              options={[
                { value: 'live', label: '实时' },
                { value: 'today', label: '今天' },
                { value: 'yesterday', label: '昨天' },
                {
                  value: 'date',
                  label: (
                    <span className="inline-flex items-center gap-1">
                      <Calendar className="h-3 w-3" />
                      指定日期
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
                aria-label="选择回放日期"
                className="h-7 rounded-md border border-line bg-sunken px-2 font-mono text-micro text-text"
              />
            )}
          </div>

          <div className="flex items-center gap-3 text-micro text-text-3">
            <span className="inline-flex items-center gap-1 text-drift">
              <span className="fail-cross scale-75 text-drift" aria-hidden="true" />
              断连
            </span>
            <span className="inline-flex items-center gap-1 text-info">
              <span className="inline-block h-2 w-2 rotate-45 bg-info" aria-hidden="true" />
              切换
            </span>
            <span className="inline-flex items-center gap-1 text-warn">
              <span className="inline-block h-2.5 w-[2px] bg-warn" aria-hidden="true" />
              重试
            </span>
            {isReplay && (
              <Button variant="primary" size="xs" onClick={() => setScrubberMode('live')}>
                <RotateCcw className="h-3 w-3" />
                回到实时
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
                当前时段暂无断连、切换或重试事件标记
              </span>
            ) : (
              clusteredMarks.map((c, idx) => {
                const retryBarH = Math.min(22, 8 + Math.round(Math.log2(c.count + 1) * 3.5));
                return (
                <span
                  key={`${c.ts}-${c.kind}-${idx}`}
                  title={`${formatDateTimeShort(c.ts)} · ${c.labels.join('；')}${c.count > 1 ? `（共 ${c.count} 条）` : ''}`}
                  style={{ left: `${c.leftPct}%` }}
                  className="absolute -translate-x-1/2 flex items-center justify-center cursor-default"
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
                </span>
                );
              })
            )}
          </div>
          <div className="flex items-center justify-between text-micro font-mono text-text-faint tabular-nums px-0.5">
            <span>{axisStartLabel}</span>
            <span className="flex items-center gap-2">
              <span>{axisMidLabel}</span>
              {outOfWindowCount > 0 && (
                <span className="font-sans text-text-faint">（已过滤 {outOfWindowCount} 条窗外事件）</span>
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
        title="手动切换自动策略组"
        tone="warn"
        pending={switchPending}
        error={switchError}
        confirmLabel="确认切换并固定"
        description={
          confirmSwitch && (
            <span>
              即将把 <span className="font-mono font-medium text-text">{confirmSwitch.group}</span>（
              <span className="font-mono">{confirmSwitch.groupType}</span>）切换至{' '}
              <span className="font-mono font-medium text-accent">{confirmSwitch.target}</span>。
            </span>
          )
        }
        impact="该操作会设为已手动固定（自动切换暂停），同时受 store-selected: true 影响，选择结果将写入运行态缓存。"
        onConfirm={() => {
          if (confirmSwitch) {
            return executeSwitch(confirmSwitch.group, confirmSwitch.target);
          }
        }}
      />
    </div>
  );
}
