import { useCallback, useEffect, useMemo, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import type { ColumnDef } from '@tanstack/react-table';
import { RefreshCw, Search, Trash2, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import type {
  ActiveConnection,
  CloseConnectionsScope,
  ConnSession,
  TimeWindow,
} from '../types';
import {
  cn,
  detectOuterTunnel,
  formatBytes,
  formatCloseReasonSubtitle,
  formatDateTimeShort,
  formatDuration,
  isDirectChain,
  resolveCloseReason,
} from '../lib/format';
import {
  Badge,
  Button,
  ChainBreadcrumb,
  ConfirmAction,
  DataTable,
  GLOSSARY,
  HelpTip,
  Panel,
  SegmentedSwitch,
} from '../components/ui';

type ConnTab = 'active' | 'sessions';
type RouteScope = 'proxied' | 'all' | 'direct';

export interface ConnectionsPageProps {
  activeConns: ActiveConnection[];
  activeLoading: boolean;
  activeError: string | null;
  lastActiveFetchMs: number;
  nowMs: number;
  windowRange: TimeWindow;
  refreshTick: number;
  onRefresh: () => void;
  defaultTab?: ConnTab;
  initialCliffOnly?: boolean;
}

export function ConnectionsPage({
  activeConns,
  activeLoading,
  activeError,
  lastActiveFetchMs,
  nowMs,
  windowRange,
  refreshTick,
  onRefresh,
  defaultTab = 'active',
  initialCliffOnly = false,
}: ConnectionsPageProps) {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const initialQuery = searchParams.get('q')?.trim() ?? '';

  const [tab, setTab] = useState<ConnTab>(defaultTab);
  const [routeScope, setRouteScope] = useState<RouteScope>('proxied');
  const [query, setQuery] = useState(initialQuery);
  const [cliffOnly, setCliffOnly] = useState(initialCliffOnly);
  const [sessions, setSessions] = useState<ConnSession[]>([]);
  const [sessionsTotalCount, setSessionsTotalCount] = useState<number | null>(null);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsError, setSessionsError] = useState<string | null>(null);
  const [closingId, setClosingId] = useState<string | null>(null);

  useEffect(() => {
    const qParam = searchParams.get('q')?.trim();
    if (qParam !== undefined && qParam !== '') {
      setQuery(qParam);
    }
  }, [searchParams]);

  // Bulk close state with dry_run preview
  const [bulkScope, setBulkScope] = useState<CloseConnectionsScope>('host');
  const [bulkOpen, setBulkOpen] = useState(false);
  const [bulkPreviewCount, setBulkPreviewCount] = useState<number | null>(null);
  const [bulkLoadingPreview, setBulkLoadingPreview] = useState(false);
  const [bulkPending, setBulkPending] = useState(false);
  const [bulkError, setBulkError] = useState<string | null>(null);

  useEffect(() => {
    if (initialCliffOnly) {
      setTab('sessions');
      setCliffOnly(true);
    }
  }, [initialCliffOnly]);

  // Eagerly fetch total_count for the 历史会话 tab badge even before clicking it
  useEffect(() => {
    if (tab === 'sessions') return;
    let cancelled = false;
    const ctrl = new AbortController();

    api
      .sessions(
        {
          window: windowRange,
          limit: 1,
        },
        ctrl.signal,
      )
      .then((res) => {
        if (cancelled) return;
        const count =
          typeof res.total_count === 'number'
            ? res.total_count
            : (res.sessions?.length ?? 0);
        setSessionsTotalCount(count);
      })
      .catch(() => {
        // leave previous badge count intact
      });

    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [tab, windowRange, refreshTick]);

  useEffect(() => {
    if (tab !== 'sessions') return;
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchSessions = async () => {
      setSessionsLoading(true);
      try {
        const res = await api.sessions(
          {
            window: windowRange,
            host: query.trim() || undefined,
            cliff_only: cliffOnly,
            limit: 200,
          },
          ctrl.signal,
        );
        if (cancelled) return;
        setSessions(res.sessions ?? []);
        if (typeof res.total_count === 'number') {
          setSessionsTotalCount(res.total_count);
        } else {
          setSessionsTotalCount((res.sessions ?? []).length);
        }
        setSessionsError(null);
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setSessionsError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setSessionsLoading(false);
      }
    };

    const timer = window.setTimeout(() => void fetchSessions(), 160);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearTimeout(timer);
    };
  }, [tab, windowRange, query, cliffOnly, refreshTick]);

  const elapsedMs =
    lastActiveFetchMs > 0 ? Math.max(0, Math.min(5000, nowMs - lastActiveFetchMs)) : 0;

  const activeCounts = useMemo(() => {
    let direct = 0;
    let proxied = 0;
    for (const c of activeConns) {
      if (isDirectChain(c.chain)) direct += 1;
      else proxied += 1;
    }
    return { all: activeConns.length, proxied, direct };
  }, [activeConns]);

  const filteredActive = useMemo(() => {
    const q = query.trim().toLowerCase();
    return activeConns.filter((c) => {
      const direct = isDirectChain(c.chain);
      if (routeScope === 'proxied' && direct) return false;
      if (routeScope === 'direct' && !direct) return false;
      if (!q) return true;
      return (
        (c.host ?? '').toLowerCase().includes(q) ||
        (c.process ?? '').toLowerCase().includes(q) ||
        (c.rule_payload ?? '').toLowerCase().includes(q) ||
        (c.chain ?? []).some((h) => h.toLowerCase().includes(q))
      );
    });
  }, [activeConns, query, routeScope]);

  const handleCloseOne = useCallback(
    async (id: string) => {
      setClosingId(id);
      try {
        await api.closeConnection(id);
        toast.success('已中断该连接');
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`中断失败：${msg}`, { duration: Infinity });
      } finally {
        setClosingId(null);
      }
    },
    [onRefresh],
  );

  const openBulkConfirm = async (scope: CloseConnectionsScope) => {
    const val = scope === 'all' ? undefined : query.trim();
    if (scope !== 'all' && !val) {
      toast.warning('请先在搜索框输入匹配值（主机/组名/进程）');
      return;
    }
    setBulkScope(scope);
    setBulkError(null);
    setBulkPreviewCount(null);
    setBulkLoadingPreview(true);
    setBulkOpen(true);
    try {
      const preview = await api.closeConnections({
        scope,
        value: val,
        dry_run: true,
      });
      setBulkPreviewCount(preview.matched_count);
    } catch (err) {
      setBulkError(err instanceof Error ? err.message : String(err));
    } finally {
      setBulkLoadingPreview(false);
    }
  };

  const executeBulkClose = async () => {
    setBulkPending(true);
    setBulkError(null);
    try {
      const res = await api.closeConnections({
        scope: bulkScope,
        value: bulkScope === 'all' ? undefined : query.trim(),
        confirm: bulkScope === 'all' ? 'close_all' : undefined,
      });
      toast.success(`已关闭 ${res.closed_count ?? res.matched_count} 条连接`);
      setBulkOpen(false);
      onRefresh();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setBulkError(msg);
      toast.error(`批量关闭失败：${msg}`, { duration: Infinity });
    } finally {
      setBulkPending(false);
    }
  };

  const activeColumns = useMemo<ColumnDef<ActiveConnection, unknown>[]>(
    () => [
      {
        accessorKey: 'host',
        header: '主机 / 进程',
        cell: ({ row }) => {
          const c = row.original;
          const host = c.host || `${c.dst_ip}:${c.dst_port}`;
          const tunnel = detectOuterTunnel(c);
          return (
            <div className="min-w-[160px] max-w-[280px]">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="font-mono text-text cjk-truncate" title={host}>
                  {host}
                </span>
                {tunnel.isOuterTunnel && (
                  <Badge
                    tone={tunnel.hasCompatible ? 'warn' : 'neutral'}
                    size="xs"
                    title={tunnel.reason}
                    className="px-1 h-auto py-0"
                  >
                    {tunnel.hasCompatible ? '旧连接残留' : '外层隧道'}
                    {tunnel.hasCompatible && (
                      <HelpTip
                        text={GLOSSARY.compatible.summary}
                        label="旧连接残留（建议关闭重连）"
                      />
                    )}
                  </Badge>
                )}
              </div>
              {c.process && (
                <div className="text-micro text-text-3 cjk-truncate">{c.process}</div>
              )}
            </div>
          );
        },
      },
      {
        accessorKey: 'network',
        header: '协议',
        cell: ({ row }) => (
          <Badge tone="neutral" size="xs" mono>
            {row.original.network}
          </Badge>
        ),
      },
      {
        accessorKey: 'duration_ms',
        header: '持续',
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text whitespace-nowrap">
            {formatDuration(row.original.duration_ms + elapsedMs)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_ms',
        header: '静默',
        meta: { align: 'right' },
        cell: ({ row }) => {
          const liveIdle = row.original.idle_ms + elapsedMs;
          const danger = liveIdle >= 55_000 && liveIdle <= 66_000;
          const warn = liveIdle >= 45_000;
          return (
            <span
              className={cn(
                'font-mono tabular-nums whitespace-nowrap',
                danger ? 'text-drift font-medium' : warn ? 'text-warn' : 'text-text-3',
              )}
            >
              {formatDuration(liveIdle)}
            </span>
          );
        },
      },
      {
        id: 'chain',
        header: '代理链路',
        enableSorting: false,
        cell: ({ row }) => {
          const direct = isDirectChain(row.original.chain);
          return direct ? (
            <Badge tone="neutral" size="xs" mono className="text-text-faint">
              DIRECT
            </Badge>
          ) : (
            <div className="min-w-[180px] max-w-[280px]">
              <ChainBreadcrumb chain={row.original.chain} />
            </div>
          );
        },
      },
      {
        id: 'traffic',
        header: '流量 (↑/↓)',
        accessorFn: (c) => c.up_bytes + c.down_bytes,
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
      {
        id: 'actions',
        header: '操作',
        enableSorting: false,
        meta: { align: 'right' },
        cell: ({ row }) => (
          <Button
            variant="secondary"
            size="xs"
            disabled={closingId === row.original.id}
            onClick={(e) => {
              e.stopPropagation();
              void handleCloseOne(row.original.id);
            }}
            title="中断此连接"
            className="hover:border-err-border hover:bg-err-soft hover:text-err"
          >
            <XCircle className="h-3 w-3" />
            关闭
          </Button>
        ),
      },
    ],
    [elapsedMs, closingId, handleCloseOne],
  );

  const sessionColumns = useMemo<ColumnDef<ConnSession, unknown>[]>(
    () => [
      {
        accessorKey: 'close_ts',
        header: '关闭时间',
        cell: ({ row }) => (
          <span className="font-mono text-text-3 whitespace-nowrap tabular-nums">
            {formatDateTimeShort(row.original.close_ts)}
          </span>
        ),
      },
      {
        accessorKey: 'host',
        header: '主机 / 进程',
        cell: ({ row }) => {
          const s = row.original;
          const host = s.host || `${s.dst_ip}:${s.dst_port}`;
          const tunnel = detectOuterTunnel(s);
          return (
            <div className="min-w-[150px] max-w-[260px]">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="font-mono text-text cjk-truncate" title={host}>
                  {host}
                </span>
                {tunnel.isOuterTunnel && (
                  <Badge
                    tone={tunnel.hasCompatible ? 'warn' : 'neutral'}
                    size="xs"
                    title={tunnel.reason}
                    className="px-1 h-auto py-0"
                  >
                    {tunnel.hasCompatible ? '旧连接残留' : '外层隧道'}
                    {tunnel.hasCompatible && (
                      <HelpTip
                        text={GLOSSARY.compatible.summary}
                        label="旧连接残留（建议关闭重连）"
                      />
                    )}
                  </Badge>
                )}
              </div>
              {s.process && (
                <div className="text-micro text-text-3 cjk-truncate">{s.process}</div>
              )}
            </div>
          );
        },
      },
      {
        accessorKey: 'cliff_bucket',
        header: '状态',
        cell: ({ row }) => {
          const s = row.original;
          const reason = resolveCloseReason(s);
          const subtitle = formatCloseReasonSubtitle(reason, s);
          if (reason === 'anomaly_drop') {
            return (
              <Badge
                tone="err"
                size="xs"
                className="gap-1.5 rounded-full px-2"
                title={subtitle}
              >
                <span className="fail-cross scale-75 text-err" aria-hidden="true" />
                异常中断
              </Badge>
            );
          }
          if (reason === 'idle_recycle') {
            return (
              <Badge
                tone="neutral"
                size="xs"
                className="rounded-full px-2"
                title={subtitle}
              >
                空闲回收
              </Badge>
            );
          }
          return <span className="text-micro text-text-faint">正常关闭</span>;
        },
      },
      {
        accessorKey: 'duration_ms',
        header: '持续',
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span
            className={cn(
              'font-mono tabular-nums whitespace-nowrap',
              resolveCloseReason(row.original) === 'anomaly_drop'
                ? 'text-drift font-medium'
                : 'text-text',
            )}
          >
            {formatDuration(row.original.duration_ms)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_before_close_ms',
        header: '断前静默',
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text-2 whitespace-nowrap">
            {formatDuration(row.original.idle_before_close_ms)}
          </span>
        ),
      },
      {
        id: 'chain',
        header: '代理链路',
        enableSorting: false,
        cell: ({ row }) => (
          <div className="min-w-[170px] max-w-[260px]">
            <ChainBreadcrumb chain={row.original.chain} />
          </div>
        ),
      },
      {
        id: 'traffic',
        header: '流量 (↑/↓)',
        accessorFn: (s) => s.up_bytes + s.down_bytes,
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
    [],
  );

  return (
    <div className="space-y-4 min-w-0">
      {/* Toolbar */}
      <Panel
        padding="sm"
        className="h-auto flex-row flex-wrap items-center justify-between gap-3"
      >
        <div className="flex flex-wrap items-center gap-2.5">
          <SegmentedSwitch<ConnTab>
            value={tab}
            onChange={setTab}
            ariaLabel="连接视图"
            options={[
              { value: 'active', label: '活跃连接', badge: activeConns.length },
              {
                value: 'sessions',
                label: '历史会话',
                badge: sessionsTotalCount ?? (sessions.length > 0 ? sessions.length : undefined),
              },
            ]}
          />

          {tab === 'active' && (
            <SegmentedSwitch<RouteScope>
              value={routeScope}
              onChange={setRouteScope}
              size="sm"
              ariaLabel="路由类型筛选"
              options={[
                { value: 'proxied', label: '代理', badge: activeCounts.proxied },
                { value: 'all', label: '全部', badge: activeCounts.all },
                { value: 'direct', label: '直连', badge: activeCounts.direct },
              ]}
            />
          )}

          <div className="relative w-56 sm:w-64">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={
                tab === 'active'
                  ? '搜索主机、进程或链路…'
                  : '过滤 host，例如 api.example.com'
              }
              className="h-8 w-full rounded-md border border-line bg-sunken pl-8 pr-2.5 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
            />
          </div>

          {tab === 'sessions' && (
            <Button
              variant={cliffOnly ? 'danger' : 'secondary'}
              size="sm"
              aria-pressed={cliffOnly}
              onClick={() => setCliffOnly((v) => !v)}
            >
              {cliffOnly && <span className="fail-cross scale-75 text-err" aria-hidden="true" />}
              仅看异常中断
            </Button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {tab === 'active' && (
            <>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => void openBulkConfirm('host')}
                disabled={!query.trim()}
                className="border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
              >
                按搜索关闭
              </Button>
              <Button
                variant="danger"
                size="sm"
                onClick={() => void openBulkConfirm('all')}
                disabled={activeConns.length === 0}
              >
                <Trash2 className="h-3.5 w-3.5" />
                关闭全部
              </Button>
            </>
          )}
          <Button
            variant="secondary"
            size="sm"
            onClick={onRefresh}
            className="w-8 px-0"
            aria-label="刷新连接"
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </Panel>

      {/* Tables */}
      {tab === 'active' ? (
        <DataTable<ActiveConnection>
          data={filteredActive}
          columns={activeColumns}
          getRowId={(r) => r.id}
          initialSorting={[{ id: 'duration_ms', desc: true }]}
          onRowClick={(r) => navigate(`/routing?conn_id=${encodeURIComponent(r.id)}`)}
          loading={activeLoading}
          error={activeError}
          onRetry={onRefresh}
          emptyTitle="当前暂无匹配的活跃连接"
          emptyHint="流量建立后将按 1s 轮询更新持续与静默时长。"
          maxHeightClass="max-h-[640px]"
        />
      ) : (
        <DataTable<ConnSession>
          data={sessions}
          columns={sessionColumns}
          getRowId={(s) => `${s.id}-${s.close_ts}`}
          initialSorting={[{ id: 'close_ts', desc: true }]}
          onRowClick={(s) => navigate(`/routing?conn_id=${encodeURIComponent(s.conn_id || s.id)}`)}
          loading={sessionsLoading}
          error={sessionsError}
          onRetry={onRefresh}
          emptyTitle="当前筛选条件下暂无历史会话"
          emptyHint={`时间窗口：${windowRange} · 连接关闭后自动落盘 SQLite。`}
          rowClassName={(s) =>
            resolveCloseReason(s) === 'anomaly_drop'
              ? 'bg-drift-soft/35 hover:bg-drift-soft/60'
              : undefined
          }
          maxHeightClass="max-h-[640px]"
        />
      )}

      {/* Scoped Bulk Close ConfirmAction with dry_run count */}
      <ConfirmAction
        open={bulkOpen}
        onOpenChange={setBulkOpen}
        title={bulkScope === 'all' ? '关闭全部活跃连接' : `批量关闭匹配连接（${bulkScope}）`}
        tone={bulkScope === 'all' ? 'danger' : 'warn'}
        confirmWord={bulkScope === 'all' ? 'close_all' : undefined}
        confirmLabel={bulkScope === 'all' ? '确认全部关闭' : '确认关闭'}
        pending={bulkPending}
        error={bulkError}
        description={
          bulkLoadingPreview ? (
            <span>正在执行 dry_run 预演统计影响范围…</span>
          ) : (
            <span>
              预演命中{' '}
              <span className="font-mono font-semibold text-text tabular-nums">
                {bulkPreviewCount ?? '—'}
              </span>{' '}
              条活跃连接
              {bulkScope !== 'all' ? (
                <>
                  （条件：<span className="font-mono text-accent">{query.trim()}</span>）
                </>
              ) : null}
              。
            </span>
          )
        }
        impact={
          bulkScope === 'all'
            ? '所有进行中的长连接（含 AI 流式请求与下载）将被立即中断，客户端需自行重连。'
            : '仅关闭命中当前筛选条件的活跃连接，不影响其他会话。'
        }
        onConfirm={executeBulkClose}
      />
    </div>
  );
}
