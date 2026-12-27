import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { usePageQuery, usePageVisible } from '../lib/pageQuery';
import { Navigate, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import type { ColumnDef } from '@tanstack/react-table';
import {
  Activity,
  ArrowUpRight,
  ScrollText,
  ShieldCheck,
  Sparkles,
  Stethoscope,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import { useI18n } from '../i18n';
import type {
  ActiveConnection,
  DiagScope,
  NodeReliability,
  ProbeRecord,
  ProxyGroup,
  TimeWindow,
} from '../types';
import {
  cn,
  formatBytes,
  formatDelay,
  resolveHonestSurvival,
} from '../lib/format';
import {
  Badge,
  Button,
  DataTable,
  EmptyStateGlyph,
  GLOSSARY,
  HelpTip,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../components/ui';
import type { SelectedBucket } from '../components/DurationHistogram';
import { IdleProbeCard } from '../components/IdleProbeCard';
import {
  CorrelationTimeline,
  type TimelineFilter,
} from '../components/CorrelationTimeline';
import { ConnectionsPage } from './ConnectionsPage';
import { DiagnosticSummary, histogramCounts } from '../features/diagnostics/DiagnosticSummary';
import { ServiceDiagnosisPanel } from '../features/diagnostics/ServiceDiagnosisPanel';
import { LogsPage } from './LogsPage';

const DurationHistogram = lazy(() =>
  import('../components/DurationHistogram').then((module) => ({ default: module.DurationHistogram })),
);

export type DiagnosticsTab = 'drops' | 'service' | 'connections' | 'logs';

export interface DiagnosticsPageProps {
  windowRange: TimeWindow;
  onWindowRangeChange: (next: TimeWindow) => void;
  probes: ProbeRecord[];
  probesLoading: boolean;
  probesError: string | null;
  nowMs?: number;
  refreshTick: number;
  onRefresh: () => void;
  onJumpToCliffSessions: () => void;
  hostFilterChips?: string[];
  probeTargets?: string[];
  proxyGroups?: ProxyGroup[];
  defaultGroup?: string;
  mixedProxyUrl?: string;
  activeConns: ActiveConnection[];
  activeLoading: boolean;
  activeError: string | null;
  lastActiveFetchMs: number;
  noiseGroups?: string[];
  noiseHosts?: string[];
  initialCliffOnly?: boolean;
}

const WINDOW_OPTIONS: Array<{ value: TimeWindow; label: string }> = [
  { value: '1h', label: '1h' },
  { value: '6h', label: '6h' },
  { value: '24h', label: '24h' },
  { value: '7d', label: '7d' },
];

function parseTab(raw: string | null): DiagnosticsTab {
  if (raw === 'connections' || raw === 'logs' || raw === 'service') return raw;
  return 'drops';
}

function useNowTicker(intervalMs = 1000, enabled = true) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!enabled) return;
    const timer = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs, enabled]);
  return now;
}

export function DiagnosticsPage(props: DiagnosticsPageProps) {
  const location = useLocation();
  const params = new URLSearchParams(location.search);
  if (params.get('tab') === 'rules') {
    params.set('tab', 'stack');
    return <Navigate replace to={{ pathname: '/rules', search: params.toString(), hash: location.hash }} state={location.state} />;
  }
  return <DiagnosticsViews {...props} />;
}

function DiagnosticsViews({
  windowRange,
  onWindowRangeChange,
  probes,
  probesLoading,
  probesError,
  nowMs,
  refreshTick,
  onRefresh,
  hostFilterChips,
  probeTargets,
  proxyGroups,
  defaultGroup,
  mixedProxyUrl,
  activeConns,
  activeLoading,
  activeError,
  lastActiveFetchMs,
  noiseGroups,
  noiseHosts,
  initialCliffOnly = false,
}: DiagnosticsPageProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseTab(searchParams.get('tab'));
  const visible = usePageVisible();
  const localNowMs = useNowTicker(1000, visible && nowMs === undefined && (activeTab === 'drops' || activeTab === 'connections'));
  const effectiveNowMs = nowMs ?? localNowMs;
  const urlCliffOnly = searchParams.get('cliff') === '1';
  const [cliffOnly, setCliffOnly] = useState(initialCliffOnly || urlCliffOnly);

  useEffect(() => {
    if (initialCliffOnly || urlCliffOnly) setCliffOnly(true);
  }, [initialCliffOnly, urlCliffOnly]);

  const setActiveTab = useCallback(
    (tab: DiagnosticsTab) => {
      const next = new URLSearchParams(searchParams);
      if (tab === 'drops') next.delete('tab');
      else next.set('tab', tab);
      if (tab !== 'connections') {
        next.delete('cliff');
        setCliffOnly(false);
      }
      setSearchParams(next, { replace: true });
    },
    [searchParams, setSearchParams],
  );

  const requestedScope = searchParams.get('scope');
  const scope: DiagScope = requestedScope === 'all' || requestedScope === 'direct' ? requestedScope : 'proxy';
  function setScope(value: DiagScope) {
    const next = new URLSearchParams(searchParams);
    if (value === 'proxy') next.delete('scope');
    else next.set('scope', value);
    setSearchParams(next, { replace: true });
  }
  const [timelineFilter, setTimelineFilter] = useState<TimelineFilter>('all');
  const [selectedProcess, setSelectedProcess] = useState('');
  const [selectedBucket, setSelectedBucket] = useState<SelectedBucket | null>(null);

  const [probeSubmitting, setProbeSubmitting] = useState(false);
  const [probeSubmitError, setProbeSubmitError] = useState<string | null>(null);

  const scopeOptions = useMemo<Array<{ value: DiagScope; label: string }>>(
    () => [
      { value: 'proxy', label: pick('代理', 'Proxied') },
      { value: 'all', label: t('common.all') },
      { value: 'direct', label: pick('直连', 'Direct') },
    ],
    [pick, t],
  );

  const tabs = useMemo<Array<{ id: DiagnosticsTab; label: string; icon: typeof Stethoscope }>>(
    () => [
      { id: 'drops', label: t('diag.tab.overview'), icon: Stethoscope },
      { id: 'service', label: pick('AI 服务', 'AI services'), icon: Sparkles },
      { id: 'connections', label: t('diag.tab.connections'), icon: Activity },
      { id: 'logs', label: t('diag.tab.logs'), icon: ScrollText },
    ],
    [pick, t],
  );

  const groupNameSet = useMemo(() => {
    const s = new Set<string>();
    for (const g of proxyGroups ?? []) {
      if (g.name) s.add(g.name);
    }
    return s;
  }, [proxyGroups]);

  const activeChainInfo = useMemo(() => {
    const groups = proxyGroups ?? [];
    if (groups.length === 0) return { groupName: '', chain: [] as string[] };
    const configured = defaultGroup?.trim();
    const head =
      (configured ? groups.find((g) => g.name === configured) : undefined) ??
      groups.find((g) => !g.hidden && g.tier === 'business') ??
      groups.find((g) => !g.hidden) ??
      groups[0];
    if (!head) return { groupName: '', chain: [] as string[] };

    const byName = new Map(groups.map((g) => [g.name, g]));
    const chain: string[] = [head.name];
    const visited = new Set<string>([head.name]);
    let cursor = head.now;
    while (cursor && !visited.has(cursor) && chain.length < 5) {
      visited.add(cursor);
      chain.push(cursor);
      const next = byName.get(cursor);
      if (!next?.now) break;
      cursor = next.now;
    }
    return { groupName: head.name, chain };
  }, [proxyGroups, defaultGroup]);

  const drops = { enabled: activeTab === 'drops', interval: 10_000, refreshTick };
  const histogramQuery = usePageQuery({
    ...drops,
    queryKey: ['histogram', windowRange, scope],
    read: (signal) => api.histogram({ window: windowRange, scope }, signal),
  });
  const reliabilityQuery = usePageQuery({
    ...drops,
    queryKey: ['reliability', windowRange, scope],
    read: (signal) => api.reliability(windowRange, signal, scope),
  });
  const detectionQuery = usePageQuery({
    ...drops,
    queryKey: ['detection-settings'],
    read: (signal) => api.detectionSettings(signal),
    interval: 60_000,
  });
  const timelineParams = {
    window: windowRange,
    host: timelineFilter !== 'all' && timelineFilter !== 'anomaly_only' && timelineFilter !== 'suspected_only' ? timelineFilter : undefined,
    scope,
    limit: 200,
    process: selectedProcess || undefined,
    min_s: selectedBucket?.min_s,
    max_s: selectedBucket?.max_s ?? undefined,
  };
  const timelineQuery = usePageQuery({
    ...drops,
    queryKey: ['timeline', timelineParams],
    read: (signal) => api.timeline(timelineParams, signal),
  });

  const detectionConfig = detectionQuery.data?.effective ?? null;
  const histogram = histogramQuery.data?.buckets ?? [];
  const histogramLoading = histogramQuery.isPending;
  const histogramError = histogramQuery.error?.message ?? null;
  const reliability = reliabilityQuery.data?.nodes ?? [];
  const reliabilityLoading = reliabilityQuery.isPending;
  const reliabilityError = reliabilityQuery.error?.message ?? null;
  const timeline = timelineQuery.data?.events ?? [];
  const timelineLoading = timelineQuery.isPending;
  const timelineError = timelineQuery.error?.message ?? null;
  const availableProcesses = timelineQuery.data?.processes;
  const totalAnomalyDrops = useMemo(
    () => reliability.reduce((acc, n) => acc + (n.anomaly_drops ?? n.cliff_drops ?? 0), 0),
    [reliability],
  );

  const handleStartProbe = useCallback(
    async (waitSeconds: number, targetHost: string) => {
      setProbeSubmitting(true);
      setProbeSubmitError(null);
      try {
        await api.startProbe({ wait_seconds: waitSeconds, target_host: targetHost });
        toast.success(
          pick(
            `已发起 ${waitSeconds}s 静默保活探测（${targetHost}）`,
            `Started ${waitSeconds}s idle keepalive probe (${targetHost})`,
          ),
        );
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setProbeSubmitError(msg);
        toast.error(pick(`探测启动失败：${msg}`, `Probe failed: ${msg}`), {
          duration: 8000,
        });
      } finally {
        setProbeSubmitting(false);
      }
    },
    [onRefresh, pick],
  );

  const handleSelectDangerBucket = useCallback(() => {
    setCliffOnly(true);
    setActiveTab('connections');
  }, [setActiveTab]);

  const reliabilityColumns = useMemo<ColumnDef<NodeReliability, unknown>[]>(
    () => [
      {
        accessorKey: 'name',
        header: pick('节点 / 出口', 'Node / Exit'),
        cell: ({ row }) => {
          const n = row.original;
          const targetGroup =
            n.chain_head && groupNameSet.has(n.chain_head)
              ? n.chain_head
              : groupNameSet.has(n.name)
                ? n.name
                : n.chain_head || n.name;
          const canJump = Boolean(targetGroup);
          return (
            <div className="flex items-center gap-2 min-w-[180px] max-w-[300px]">
              {n.alive ? (
                <span
                  className="h-2 w-2 rounded-full bg-ok shrink-0"
                  title={pick('在线', 'Online')}
                />
              ) : (
                <span
                  className="fail-cross text-err"
                  title={pick('离线/超时', 'Offline / Timeout')}
                  aria-label={pick('离线', 'Offline')}
                />
              )}
              <div className="min-w-0">
                {canJump ? (
                  <button
                    type="button"
                    onClick={() => navigate(`/routing?group=${encodeURIComponent(targetGroup)}`)}
                    title={pick(`跳转至路由视图查看 ${targetGroup}`, `Open ${targetGroup} in routing view`)}
                    className="group/node inline-flex items-center gap-1 max-w-full text-left text-text font-medium hover:text-accent transition-colors cursor-pointer"
                  >
                    <span className="cjk-truncate">{n.name}</span>
                    <ArrowUpRight className="h-3 w-3 shrink-0 text-text-faint opacity-70 group-hover/node:text-accent group-hover/node:opacity-100" />
                  </button>
                ) : (
                  <div className="text-text font-medium cjk-truncate" title={n.name}>
                    {n.name}
                  </div>
                )}
                {n.chain_head && n.chain_head !== n.name && (
                  <div className="text-xs text-text-3 cjk-truncate">{n.chain_head}</div>
                )}
              </div>
            </div>
          );
        },
      },
      {
        accessorKey: 'conn_count',
        header: pick('会话', 'Sessions'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums">
            {row.original.conn_count}
          </span>
        ),
      },
      {
        accessorKey: 'over_60s_survival_pct',
        header: () => (
          <span className="inline-flex items-center gap-1">
            <span>{pick('>60s 存活率', '>60s Survival')}</span>
            <HelpTip
              text={GLOSSARY.over_60s_survival.summary}
              label={pick('如何计算 >60s 存活率？', 'How is >60s survival calculated?')}
            />
          </span>
        ),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const s = resolveHonestSurvival(row.original);
          return (
            <div className="inline-flex items-center justify-end gap-2" title={s.tooltip}>
              <div className="hidden sm:block h-[3px] w-16 overflow-hidden rounded-full bg-line-subtle">
                {s.sufficient && (
                  <div
                    className={cn('h-full rounded-full', s.barClass)}
                    style={{ width: `${s.barPct}%` }}
                  />
                )}
              </div>
              <span
                className={cn(
                  'font-mono tabular-nums whitespace-nowrap text-right',
                  s.sufficient ? 'w-12' : 'min-w-16',
                  s.textClass,
                )}
              >
                {s.sufficient ? s.label : s.compactLabel}
              </span>
            </div>
          );
        },
      },
      {
        id: 'anomaly_drops',
        accessorFn: (n) => n.anomaly_drops ?? n.cliff_drops,
        header: t('diag.kpi.anomalyCount'),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const count = row.original.anomaly_drops ?? row.original.cliff_drops;
          return count > 0 ? (
            <Badge tone="err" size="xs" mono>
              <span className="fail-cross scale-75 text-err" aria-hidden="true" />
              {count}
            </Badge>
          ) : (
            <span className="font-mono text-text-faint tabular-nums">0</span>
          );
        },
      },
      {
        accessorKey: 'suspected_timeouts',
        header: t('diag.kpi.suspectedCount'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-3 tabular-nums">{row.original.suspected_timeouts ?? '—'}</span>
        ),
      },
      {
        id: 'idle_recycles',
        accessorFn: (n) => n.idle_recycles ?? 0,
        header: t('diag.kpi.recycleCount'),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const count = row.original.idle_recycles ?? 0;
          return count > 0 ? (
            <span className="font-mono text-text-3 tabular-nums">{count}</span>
          ) : (
            <span className="font-mono text-text-faint tabular-nums">0</span>
          );
        },
      },
      {
        accessorKey: 'avg_delay_ms',
        header: pick('均值', 'Avg'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums whitespace-nowrap">
            {formatDelay(row.original.avg_delay_ms)}
          </span>
        ),
      },
      {
        accessorKey: 'p95_delay_ms',
        header: 'P95',
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-3 tabular-nums whitespace-nowrap">
            {formatDelay(row.original.p95_delay_ms)}
          </span>
        ),
      },
      {
        id: 'traffic',
        header: pick('上传 / 下载', 'Up / Down'),
        accessorFn: (n) => n.up_bytes + n.down_bytes,
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums whitespace-nowrap">
            <span className="text-text-faint">↑</span>
            {formatBytes(row.original.up_bytes)}{' '}
            <span className="text-text-faint">/ ↓</span>
            {formatBytes(row.original.down_bytes)}
          </span>
        ),
      },
    ],
    [groupNameSet, navigate, pick, t],
  );

  const counts = histogramCounts(histogram);
  const hasSamples = counts.total !== null && counts.total > 0;
  const showTimeline = hasSamples || timeline.length > 0 || timelineError ||
    timelineFilter !== 'all' || selectedProcess || selectedBucket;
  const showCalmBanner =
    hasSamples &&
    counts.anomalies === 0 &&
    !counts.suspected &&
    !reliabilityLoading &&
    !reliabilityError &&
    !histogramLoading &&
    !histogramError &&
    reliability.length > 0 &&
    totalAnomalyDrops === 0;

  const tabRefs = useRef<Partial<Record<DiagnosticsTab, HTMLButtonElement | null>>>({});

  return (
    <div className="space-y-4 min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line-subtle pb-2.5">
        <div
          role="tablist"
          aria-label={pick('诊断视图', 'Diagnostics view')}
          className="inline-flex flex-wrap items-center gap-1 rounded-lg seg-track p-1"
        >
          {tabs.map((tab, idx) => {
            const Icon = tab.icon;
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                ref={(el) => {
                  tabRefs.current[tab.id] = el;
                }}
                id={`diagnostics-tab-${tab.id}`}
                type="button"
                role="tab"
                aria-selected={active}
                aria-controls={`diagnostics-panel-${tab.id}`}
                tabIndex={active ? 0 : -1}
                onClick={() => setActiveTab(tab.id)}
                onKeyDown={(e) => {
                  let nextIdx = -1;
                  if (e.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
                  else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
                  else if (e.key === 'Home') nextIdx = 0;
                  else if (e.key === 'End') nextIdx = tabs.length - 1;
                  if (nextIdx >= 0) {
                    e.preventDefault();
                    const nextId = tabs[nextIdx].id;
                    setActiveTab(nextId);
                    tabRefs.current[nextId]?.focus();
                  }
                }}
                className={cn(
                  'inline-flex items-center gap-1.5 h-7 rounded-md px-3 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
                  active
                    ? 'seg-thumb text-text'
                    : 'text-text-3 hover:text-text-2',
                )}
              >
                <Icon className={cn('h-3.5 w-3.5 shrink-0', active && 'text-accent')} />
                <span>{tab.label}</span>
              </button>
            );
          })}
        </div>

        {activeTab === 'drops' && (
          <div className="flex flex-wrap items-center gap-2">
            <SegmentedSwitch<DiagScope>
              value={scope}
              onChange={setScope}
              size="sm"
              ariaLabel={pick('流量范围筛选', 'Traffic scope filter')}
              options={scopeOptions}
            />
            <SegmentedSwitch<TimeWindow>
              value={windowRange}
              onChange={onWindowRangeChange}
              size="sm"
              ariaLabel={pick('诊断时间窗口', 'Diagnostics time window')}
              options={WINDOW_OPTIONS}
            />
            <DiagnosticSummary
              counts={counts}
              range={windowRange}
              scope={scope}
              disabled={histogramLoading || Boolean(histogramError)}
            />
          </div>
        )}
      </div>

      <div
        id={`diagnostics-panel-${activeTab}`}
        role="tabpanel"
        aria-labelledby={`diagnostics-tab-${activeTab}`}
        className="min-w-0 space-y-4"
      >
      {activeTab === 'service' && <ServiceDiagnosisPanel refreshTick={refreshTick} />}
      {activeTab === 'drops' && (
        <div className="space-y-4 min-w-0">
          {/* Histogram + Idle Probe */}
          <div className="grid grid-cols-1 xl:grid-cols-12 gap-4 items-stretch">
            <div className="xl:col-span-7 min-w-0 h-full">
              {histogramLoading || histogramError || !hasSamples ? (
                <Panel>
                  <PanelHeader title={t('hist.title')} />
                  <div className="flex min-h-52 flex-1 flex-col items-center justify-center gap-3 py-6 text-center text-xs text-text-3">
                    {histogramLoading ? (
                      <span role="status">{t('common.loading')}</span>
                    ) : histogramError || counts.total === null ? (
                      <>
                        <p role="alert" className="break-all text-err">
                          {t('hist.loadError', { error: histogramError || pick('样本计数无效', 'Invalid sample count') })}
                        </p>
                        <Button onClick={onRefresh}>{pick('重试', 'Retry')}</Button>
                      </>
                    ) : (
                      <>
                        <EmptyStateGlyph variant="standby" className="h-14 w-14" />
                        <div className="space-y-1">
                          <h3 className="text-sm font-medium text-text">{pick('还没有已结束的连接', 'No closed connections yet')}</h3>
                          <p>{pick('当前范围内的连接结束后，这里会显示时长分布。', 'Durations appear here when connections in this scope close.')}</p>
                        </div>
                        <div className="flex flex-wrap justify-center gap-2">
                          <Button variant="primary" onClick={() => setActiveTab('connections')}>
                            {pick('查看实时连接', 'View live connections')}
                          </Button>
                          {windowRange !== '7d' && (
                            <Button variant="ghost" onClick={() => onWindowRangeChange('7d')}>
                              {pick('扩大至 7 天', 'Show 7 days')}
                            </Button>
                          )}
                        </div>
                      </>
                    )}
                  </div>
                </Panel>
              ) : (
                <Suspense fallback={<div role="status" className="min-h-64 p-4 text-sm text-text-3">{t('common.loading')}</div>}>
                  <DurationHistogram
                    buckets={histogram}
                    loading={histogramLoading}
                    error={histogramError}
                    onSelectDanger={handleSelectDangerBucket}
                    windowLabel={windowRange}
                    detectionConfig={detectionConfig}
                    selectedBucket={selectedBucket}
                    onSelectBucket={setSelectedBucket}
                  />
                </Suspense>
              )}
            </div>
            <div className="xl:col-span-5 min-w-0 h-full">
              <IdleProbeCard
                probes={probes}
                loading={probesLoading}
                error={probesError}
                onStartProbe={handleStartProbe}
                submitting={probeSubmitting}
                submitError={probeSubmitError}
                nowMs={effectiveNowMs}
                probeTargets={probeTargets}
                activeChainSummary={activeChainInfo.chain}
                activeChainGroup={activeChainInfo.groupName}
                mixedProxyUrl={mixedProxyUrl}
              />
            </div>
          </div>

          {/* Calm zero-anomaly status strip */}
          {showCalmBanner && (
            <Panel padding="sm" className="h-auto flex-row items-center gap-3.5">
              <EmptyStateGlyph variant="calm" className="h-10 w-10" />
              <div className="min-w-0 flex-1">
                <div className="text-xs font-semibold text-ok">
                  {pick(`当前 ${counts.total} 条连接样本中未检测到异常断连`, `No abnormal drops detected in ${counts.total} closed connections`)}
                </div>
              </div>
              <Badge tone="ok" size="xs" mono>
                0 {pick('异常', 'drops')}
              </Badge>
            </Panel>
          )}

          {/* Correlation Timeline */}
          {showTimeline && (
            <CorrelationTimeline
              events={timeline}
              loading={timelineLoading}
              error={timelineError}
              filter={timelineFilter}
              onFilterChange={setTimelineFilter}
              hostFilterChips={hostFilterChips}
              onSelectConn={(connId) => navigate(`/routing?conn_id=${encodeURIComponent(connId)}`)}
              availableProcesses={availableProcesses}
              selectedProcess={selectedProcess}
              onProcessChange={setSelectedProcess}
              selectedBucket={selectedBucket}
              onClearBucket={() => setSelectedBucket(null)}
            />
          )}

          {/* Node Reliability Table */}
          {(hasSamples || reliability.length > 0 || reliabilityError) && (
            <Panel padding="none" className="h-auto overflow-hidden">
              <PanelHeader
                bordered
                padded
                icon={<ShieldCheck className="h-4 w-4" />}
                title={pick('节点可靠性', 'Node reliability')}
                meta={
                  <Badge tone="neutral" size="xs" mono>
                    {reliability.length}
                  </Badge>
                }
              />

              <DataTable<NodeReliability>
                data={reliability}
                columns={reliabilityColumns}
                getRowId={(n) => `${n.name}-${n.chain_head}`}
                initialSorting={[{ id: 'over_60s_survival_pct', desc: true }]}
                loading={reliabilityLoading}
                error={reliabilityError}
                onRetry={onRefresh}
                emptyTitle={pick('暂无节点统计', 'No node statistics yet')}
                emptyHint={pick(
                  '当前时间窗口内暂无节点会话统计；产生流量后此处会自动汇总节点可靠性。',
                  'No node session telemetry in this window yet. Browse or run a check to collect stats.',
                )}
                emptyAction={
                  <div className="flex flex-col items-center gap-2.5">
                    <EmptyStateGlyph variant="calm" />
                    <Button variant="primary" size="sm" onClick={() => navigate('/')}>
                      {pick('前往首页发起连通性检测', 'Go to Home to run a check')}
                    </Button>
                  </div>
                }
                maxHeightClass="max-h-[420px]"
                className="border-0 rounded-none"
              />
            </Panel>
          )}
        </div>
      )}

      {activeTab === 'connections' && (
        <ConnectionsPage
          activeConns={activeConns}
          activeLoading={activeLoading}
          activeError={activeError}
          lastActiveFetchMs={lastActiveFetchMs}
          nowMs={effectiveNowMs}
          windowRange={windowRange}
          refreshTick={refreshTick}
          onRefresh={onRefresh}
          initialCliffOnly={cliffOnly}
          proxyGroups={proxyGroups}
          defaultGroup={defaultGroup}
        />
      )}

      {activeTab === 'logs' && (
        <LogsPage
          noiseGroups={noiseGroups}
          noiseHosts={noiseHosts}
        />
      )}
      </div>
    </div>
  );
}
