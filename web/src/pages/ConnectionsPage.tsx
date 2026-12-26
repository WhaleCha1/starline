import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { RefreshCw, Search, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import { useI18n } from '../i18n';
import type {
  ActiveConnection,
  CloseConnectionsScope,
  ConnSession,
  ProxyGroup,
  TimeWindow,
} from '../types';
import { isDirectChain } from '../lib/format';
import { Button, Panel, SegmentedSwitch, Select } from '../components/ui';
import {
  resolveQuickRuleProxyOptions,
  type ConnTab,
  type GroupedBy,
  type RouteScope,
} from '../features/diagnostics/connectionShared';
import {
  ConnectionDetailDrawer,
  type ConnectionDetailSelection,
} from '../features/diagnostics/ConnectionDetailDrawer';
import { useRuleStackMatcher } from '../features/diagnostics/useRuleStackMatcher';
import { ActiveConnectionsTab } from '../features/diagnostics/ActiveConnectionsTab';
import {
  aggregateConnections,
  GroupedConnectionsTab,
} from '../features/diagnostics/GroupedConnectionsTab';
import { SessionsTab, useSessionsData } from '../features/diagnostics/SessionsTab';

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
  proxyGroups?: ProxyGroup[];
  defaultGroup?: string;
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
  proxyGroups,
  defaultGroup,
}: ConnectionsPageProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);
  const [searchParams] = useSearchParams();
  const initialQuery = searchParams.get('q')?.trim() ?? '';

  const [tab, setTab] = useState<ConnTab>(defaultTab);
  const [groupBy, setGroupBy] = useState<GroupedBy>('process');
  const [routeScope, setRouteScope] = useState<RouteScope>('proxied');
  const [query, setQuery] = useState(initialQuery);
  const [cliffOnly, setCliffOnly] = useState(initialCliffOnly);
  const [quickRulePendingRow, setQuickRulePendingRow] = useState<string | null>(null);
  const [bulkScope, setBulkScope] = useState<CloseConnectionsScope>('host');
  const [bulkOpen, setBulkOpen] = useState(false);
  const [selectedRef, setSelectedRef] = useState<
    | { kind: 'active'; id: string; snapshot: ActiveConnection }
    | { kind: 'session'; id: string; snapshot: ConnSession }
    | null
  >(null);
  const [drawerClosing, setDrawerClosing] = useState(false);
  const latestActiveSnapshotRef = useRef<ActiveConnection | null>(null);

  const { resolveLayer, refreshRuleStack } = useRuleStackMatcher();
  const { sessions, sessionsTotalCount, sessionsLoading, sessionsError } = useSessionsData(
    tab === 'sessions',
    windowRange,
    query,
    cliffOnly,
    refreshTick,
  );

  const { options: proxyTargetOptions, defaultTarget: defaultProxyTarget } = useMemo(
    () => resolveQuickRuleProxyOptions(proxyGroups, defaultGroup),
    [proxyGroups, defaultGroup],
  );
  const [selectedProxyTarget, setSelectedProxyTarget] = useState<string>(defaultProxyTarget);

  useEffect(() => {
    if (!proxyTargetOptions.includes(selectedProxyTarget)) {
      setSelectedProxyTarget(defaultProxyTarget);
    }
  }, [proxyTargetOptions, selectedProxyTarget, defaultProxyTarget]);

  const effectiveProxyTarget = proxyTargetOptions.includes(selectedProxyTarget)
    ? selectedProxyTarget
    : defaultProxyTarget;

  useEffect(() => {
    const qParam = searchParams.get('q')?.trim();
    if (qParam !== undefined && qParam !== '') {
      setQuery(qParam);
    }
  }, [searchParams]);

  const urlCliffOnly = searchParams.get('cliff') === '1';

  useEffect(() => {
    if (initialCliffOnly || urlCliffOnly) {
      setTab('sessions');
      setCliffOnly(true);
    }
  }, [initialCliffOnly, urlCliffOnly]);

  const handleManualRefresh = useCallback(() => {
    refreshRuleStack();
    onRefresh();
  }, [onRefresh, refreshRuleStack]);

  const drawerSelection = useMemo<ConnectionDetailSelection | null>(() => {
    if (!selectedRef) return null;
    if (selectedRef.kind === 'session') {
      return { kind: 'session', session: selectedRef.snapshot };
    }
    const live = activeConns.find((c) => c.id === selectedRef.id);
    if (live) {
      return { kind: 'active', conn: live, closedSnapshot: false };
    }
    const fallback =
      latestActiveSnapshotRef.current?.id === selectedRef.id
        ? latestActiveSnapshotRef.current
        : selectedRef.snapshot;
    return { kind: 'active', conn: fallback, closedSnapshot: true };
  }, [activeConns, selectedRef]);

  useEffect(() => {
    if (drawerSelection?.kind === 'active' && !drawerSelection.closedSnapshot) {
      latestActiveSnapshotRef.current = drawerSelection.conn;
    } else if (!selectedRef) {
      latestActiveSnapshotRef.current = null;
    }
  }, [drawerSelection, selectedRef]);

  const handleCloseFromDrawer = useCallback(
    async (connId: string) => {
      setDrawerClosing(true);
      try {
        await api.closeConnection(connId);
        toast.success(pick('已中断该连接', 'Connection closed'));
        setSelectedRef(null);
        handleManualRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(pick(`中断失败：${msg}`, `Failed to close: ${msg}`), {
          duration: 8000,
        });
      } finally {
        setDrawerClosing(false);
      }
    },
    [handleManualRefresh, pick],
  );

  const handleOpenInRouting = useCallback(
    (connId: string) => {
      setSelectedRef(null);
      navigate(`/routing?conn_id=${encodeURIComponent(connId)}`);
    },
    [navigate],
  );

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
        (c.rule ?? '').toLowerCase().includes(q) ||
        (c.rule_payload ?? '').toLowerCase().includes(q) ||
        (c.chain ?? []).some((h) => h.toLowerCase().includes(q))
      );
    });
  }, [activeConns, query, routeScope]);

  const aggregatedGroups = useMemo(
    () =>
      aggregateConnections(
        filteredActive,
        groupBy,
        elapsedMs,
        t('connections.grouped.unknownProcess'),
        resolveLayer,
      ),
    [filteredActive, groupBy, elapsedMs, resolveLayer, t],
  );

  const handleAddQuickRule = useCallback(
    async (rowKey: string, domain: string, action: string) => {
      if (quickRulePendingRow !== null) return;
      setQuickRulePendingRow(rowKey);
      try {
        const res = await api.addQuickRule({
          domain,
          match_type: 'domain_suffix',
          action,
          scope: 'global',
        });
        const baseMsg = t('connections.quickRule.added', { rule: res.rule });
        if (res.reloaded) {
          toast.success(`${baseMsg}${t('connections.quickRule.reloaded')}`);
        } else if (res.reload_error) {
          toast.warning(
            `${baseMsg}${t('connections.quickRule.reloadWarn', { error: res.reload_error })}`,
          );
        } else {
          toast.success(`${baseMsg}${t('connections.quickRule.savedPending')}`);
        }
        refreshRuleStack();
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('connections.quickRule.failed', { error: msg }), {
          duration: 8000,
        });
      } finally {
        setQuickRulePendingRow(null);
      }
    },
    [onRefresh, quickRulePendingRow, refreshRuleStack, t],
  );

  const openBulkConfirm = (scope: CloseConnectionsScope) => {
    if (scope !== 'all' && !query.trim()) {
      toast.warning(
        pick(
          '请先在搜索框输入匹配值（主机/组名/进程）',
          'Enter a host, group, or process filter first',
        ),
      );
      return;
    }
    setBulkScope(scope);
    setBulkOpen(true);
  };

  const proxyTargetSelectOptions = useMemo(
    () => proxyTargetOptions.map((name) => ({ value: name, label: name })),
    [proxyTargetOptions],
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
            ariaLabel={pick('连接视图', 'Connection view')}
            options={[
              {
                value: 'active',
                label: t('connections.tab.active'),
                badge: activeConns.length,
              },
              {
                value: 'grouped',
                label: t('connections.tab.grouped'),
                badge: aggregatedGroups.length > 0 ? aggregatedGroups.length : undefined,
              },
              {
                value: 'sessions',
                label: t('connections.tab.sessions'),
                badge: sessionsTotalCount ?? (sessions.length > 0 ? sessions.length : undefined),
              },
            ]}
          />

          {(tab === 'active' || tab === 'grouped') && (
            <SegmentedSwitch<RouteScope>
              value={routeScope}
              onChange={setRouteScope}
              size="sm"
              ariaLabel={pick('路由类型筛选', 'Route filter')}
              options={[
                { value: 'proxied', label: pick('代理', 'Proxied'), badge: activeCounts.proxied },
                { value: 'all', label: t('common.all'), badge: activeCounts.all },
                { value: 'direct', label: pick('直连', 'Direct'), badge: activeCounts.direct },
              ]}
            />
          )}

          {tab === 'grouped' && (
            <SegmentedSwitch<GroupedBy>
              value={groupBy}
              onChange={setGroupBy}
              size="sm"
              ariaLabel={pick('聚合维度', 'Group dimension')}
              options={[
                { value: 'process', label: t('connections.grouped.byProcess') },
                { value: 'host', label: t('connections.grouped.byHost') },
              ]}
            />
          )}

          <div className="relative w-52 sm:w-60">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label={
                tab === 'sessions'
                  ? pick('过滤 host，例如 api.example.com', 'Filter host, e.g. api.example.com')
                  : t('connections.searchPlaceholder')
              }
              placeholder={
                tab === 'sessions'
                  ? pick('过滤 host，例如 api.example.com', 'Filter host, e.g. api.example.com')
                  : t('connections.searchPlaceholder')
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
              {t('connections.cliffOnly')}
            </Button>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {proxyTargetOptions.length > 1 && (
            <div className="inline-flex items-center gap-1.5">
              <span className="hidden xl:inline text-micro text-text-3 whitespace-nowrap">
                {pick('代理目标', 'Proxy target')}
              </span>
              <Select
                value={effectiveProxyTarget}
                onValueChange={setSelectedProxyTarget}
                options={proxyTargetSelectOptions}
                size="sm"
                ariaLabel={pick('快捷分流默认代理组', 'Default proxy group for quick rules')}
                className="min-w-[108px] max-w-[180px]"
              />
            </div>
          )}

          {tab === 'active' && (
            <>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => openBulkConfirm('host')}
                disabled={!query.trim()}
                className="border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
              >
                {pick('按搜索关闭', 'Close matched')}
              </Button>
              <Button
                variant="danger"
                size="sm"
                onClick={() => openBulkConfirm('all')}
                disabled={activeConns.length === 0}
              >
                <Trash2 className="h-3.5 w-3.5" />
                {t('connections.closeAll')}
              </Button>
            </>
          )}
          <Button
            variant="secondary"
            size="sm"
            onClick={handleManualRefresh}
            className="w-8 px-0"
            aria-label={t('common.refresh')}
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </Panel>

      {/* Solid high-performance views (no backdrop-filter on scroll area) */}
      {tab === 'active' ? (
        <ActiveConnectionsTab
          connections={filteredActive}
          elapsedMs={elapsedMs}
          loading={activeLoading}
          error={activeError}
          query={query}
          proxyTarget={effectiveProxyTarget}
          quickRulePendingRow={quickRulePendingRow}
          selectedRowId={selectedRef?.kind === 'active' ? selectedRef.id : undefined}
          resolveLayer={resolveLayer}
          onAddQuickRule={(k, d, a) => void handleAddQuickRule(k, d, a)}
          onRowClick={(r) => {
            latestActiveSnapshotRef.current = r;
            setSelectedRef({ kind: 'active', id: r.id, snapshot: r });
          }}
          onRefresh={handleManualRefresh}
          bulkScope={bulkScope}
          bulkOpen={bulkOpen}
          onBulkOpenChange={setBulkOpen}
        />
      ) : tab === 'grouped' ? (
        <GroupedConnectionsTab
          groups={aggregatedGroups}
          groupBy={groupBy}
          loading={activeLoading}
          error={activeError}
          onRetry={handleManualRefresh}
          proxyTarget={effectiveProxyTarget}
          quickRulePendingRow={quickRulePendingRow}
          onAddQuickRule={(k, d, a) => void handleAddQuickRule(k, d, a)}
          onViewDetails={(targetQuery) => {
            setQuery(targetQuery);
            setTab('active');
          }}
        />
      ) : (
        <SessionsTab
          sessions={sessions}
          totalCount={sessionsTotalCount}
          loading={sessionsLoading}
          error={sessionsError}
          windowRange={windowRange}
          proxyTarget={effectiveProxyTarget}
          quickRulePendingRow={quickRulePendingRow}
          selectedRowId={selectedRef?.kind === 'session' ? selectedRef.id : undefined}
          resolveLayer={resolveLayer}
          onAddQuickRule={(k, d, a) => void handleAddQuickRule(k, d, a)}
          onRowClick={(s) =>
            setSelectedRef({ kind: 'session', id: `${s.id}-${s.close_ts}`, snapshot: s })
          }
          onRefresh={handleManualRefresh}
        />
      )}

      <ConnectionDetailDrawer
        open={selectedRef !== null}
        onOpenChange={(open) => {
          if (!open) setSelectedRef(null);
        }}
        selection={drawerSelection}
        elapsedMs={elapsedMs}
        closing={drawerClosing}
        proxyTarget={effectiveProxyTarget}
        quickRulePendingRow={quickRulePendingRow}
        resolveLayer={resolveLayer}
        onAddQuickRule={(k, d, a) => void handleAddQuickRule(k, d, a)}
        onCloseConnection={(connId) => void handleCloseFromDrawer(connId)}
        onOpenInRouting={handleOpenInRouting}
      />
    </div>
  );
}
