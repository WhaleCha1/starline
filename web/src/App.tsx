import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  BrowserRouter,
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from 'react-router-dom';
import { Toaster, toast } from 'sonner';
import * as Tooltip from '@radix-ui/react-tooltip';
import { AlertTriangle, WifiOff } from 'lucide-react';
import { api } from './api';
import type {
  ActiveConnection,
  HealthResponse,
  ProbeRecord,
  ProxyGroup,
  ProxyMode,
  RuntimeConfigResponse,
  RuntimeUIConfig,
  TimeWindow,
} from './types';
import { usePreferences } from './lib/preferences';
import { formatTimeShort, formatUptime } from './lib/format';
import {
  Badge,
  Button,
  CommandPalette,
  PageShell,
  Sidebar,
  StatusBanner,
  Topbar,
  type NavBadgeState,
  type StatusPillState,
} from './components/ui';
import { HomePage } from './pages/HomePage';
import { RoutingPage } from './pages/RoutingPage';
import { ProxiesPage } from './pages/ProxiesPage';
import { ConnectionsPage } from './pages/ConnectionsPage';
import { DiagnosticsPage } from './pages/DiagnosticsPage';
import { RulesPage } from './pages/RulesPage';
import { LogsPage } from './pages/LogsPage';
import { ConfigPage } from './pages/ConfigPage';
import { SettingsPage } from './pages/SettingsPage';
import { GuidePage } from './pages/GuidePage';

const DEFAULT_ZASHBOARD_URL = 'https://board.zash.run.place/';

const ROUTE_TITLES: Record<string, string> = {
  '/': '概览',
  '/proxies': '代理',
  '/routing': '路由',
  '/rules': '规则',
  '/connections': '连接',
  '/diagnostics': '诊断',
  '/logs': '日志',
  '/config': '配置',
  '/settings': '设置',
  '/guide': '使用指南',
};

function HomeOrRoutingRedirect(props: {
  health: HealthResponse | null;
  mihomoConnected: boolean;
  proxyGroups: ProxyGroup[];
  runtimeConfig: RuntimeConfigResponse | null;
  mode: ProxyMode;
  refreshTick: number;
  onRefresh: () => void;
}) {
  const location = useLocation();
  const params = new URLSearchParams(location.search);
  if (params.get('conn_id') || params.get('group')) {
    return <Navigate to={`/routing${location.search}`} replace />;
  }
  return (
    <HomePage
      health={props.health}
      mihomoConnected={props.mihomoConnected}
      proxyGroups={props.proxyGroups}
      runtimeConfig={props.runtimeConfig}
      mode={props.mode}
      refreshTick={props.refreshTick}
      onOnboardingDismissedChange={props.onRefresh}
    />
  );
}

function useNowTicker(intervalMs = 1000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(t);
  }, [intervalMs]);
  return now;
}

function WorkspaceShell() {
  const location = useLocation();
  const navigate = useNavigate();
  const nowMs = useNowTicker(1000);
  const {
    theme,
    density,
    sidebarCollapsed,
    setTheme,
    setDensity,
    toggleSidebar,
  } = usePreferences();

  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [cmdOpen, setCmdOpen] = useState(false);
  const [windowRange, setWindowRange] = useState<TimeWindow>('24h');
  const [refreshTick, setRefreshTick] = useState(0);
  const [jumpCliffFlag, setJumpCliffFlag] = useState(false);
  const [lastSyncMs, setLastSyncMs] = useState(0);

  // Core shared slices polled quietly across routes
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [daemonOffline, setDaemonOffline] = useState<string | null>(null);
  const [mode, setMode] = useState<ProxyMode>('rule');
  const [modePending, setModePending] = useState(false);
  const [runtimeConfig, setRuntimeConfig] = useState<RuntimeConfigResponse | null>(null);
  const [runtimeUi, setRuntimeUi] = useState<RuntimeUIConfig | undefined>(undefined);

  const [proxyGroups, setProxyGroups] = useState<ProxyGroup[]>([]);
  const [proxiesLoading, setProxiesLoading] = useState(true);
  const [proxiesError, setProxiesError] = useState<string | null>(null);

  const [activeConns, setActiveConns] = useState<ActiveConnection[]>([]);
  const [activeLoading, setActiveLoading] = useState(true);
  const [activeError, setActiveError] = useState<string | null>(null);
  const [lastActiveFetchMs, setLastActiveFetchMs] = useState(0);

  const [probes, setProbes] = useState<ProbeRecord[]>([]);
  const [probesLoading, setProbesLoading] = useState(true);
  const [probesError, setProbesError] = useState<string | null>(null);

  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // Global keyboard shortcuts: Ctrl/Cmd+K command palette, Ctrl/Cmd+B sidebar toggle
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.isComposing) return;
      const mod = e.ctrlKey || e.metaKey;
      if (mod && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setCmdOpen((v) => !v);
      } else if (mod && e.key.toLowerCase() === 'b') {
        e.preventDefault();
        toggleSidebar();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [toggleSidebar]);

  // Clear one-shot cliff jump flag when leaving /connections
  useEffect(() => {
    if (location.pathname !== '/connections' && jumpCliffFlag) {
      setJumpCliffFlag(false);
    }
  }, [location.pathname, jumpCliffFlag]);

  // Poll health, runtime mode, active connections, proxies, and probes every 3s
  useEffect(() => {
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchCore = async () => {
      const [hRes, rRes, aRes, pRes, prRes] = await Promise.allSettled([
        api.health(ctrl.signal),
        api.runtimeConfig(ctrl.signal),
        api.active(ctrl.signal),
        api.proxies(ctrl.signal),
        api.probes(ctrl.signal),
      ]);
      if (cancelled) return;

      if (hRes.status === 'fulfilled') {
        setHealth(hRes.value);
        setDaemonOffline(null);
        setLastSyncMs(Date.now());
      } else {
        setDaemonOffline(hRes.reason instanceof Error ? hRes.reason.message : String(hRes.reason));
      }

      if (rRes.status === 'fulfilled') {
        setRuntimeConfig(rRes.value);
        if (rRes.value.mode) setMode(rRes.value.mode);
        if (rRes.value.ui) setRuntimeUi(rRes.value.ui);
      }

      if (aRes.status === 'fulfilled') {
        setActiveConns(aRes.value.connections ?? []);
        setActiveError(null);
        setLastActiveFetchMs(Date.now());
      } else {
        setActiveError(aRes.reason instanceof Error ? aRes.reason.message : String(aRes.reason));
      }
      setActiveLoading(false);

      if (pRes.status === 'fulfilled') {
        setProxyGroups(pRes.value.groups ?? []);
        setProxiesError(null);
      } else {
        setProxiesError(pRes.reason instanceof Error ? pRes.reason.message : String(pRes.reason));
      }
      setProxiesLoading(false);

      if (prRes.status === 'fulfilled') {
        setProbes(prRes.value.probes ?? []);
        setProbesError(null);
      } else {
        setProbesError(prRes.reason instanceof Error ? prRes.reason.message : String(prRes.reason));
      }
      setProbesLoading(false);
    };

    void fetchCore();
    const timer = window.setInterval(() => void fetchCore(), 3000);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearInterval(timer);
    };
  }, [refreshTick]);

  const handleRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  // Wait for authoritative backend readback (no fake optimistic switch!)
  const handleModeChange = useCallback(async (nextMode: ProxyMode) => {
    setModePending(true);
    try {
      const res = await api.setMode({ mode: nextMode });
      if (mountedRef.current) setMode(res.mode);
      toast.success(`运行模式已切换为 ${res.mode}`);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(`切换模式失败：${msg}`, { duration: Infinity });
    } finally {
      if (mountedRef.current) setModePending(false);
    }
  }, []);

  const handleJumpToCliffSessions = useCallback(() => {
    setJumpCliffFlag(true);
    navigate('/connections');
  }, [navigate]);

  const daemonHealthy = Boolean(health?.ok && !daemonOffline);
  const mihomoConnected = Boolean(daemonHealthy && health?.mihomo_connected);
  const statusState: StatusPillState = !daemonHealthy
    ? 'offline'
    : mihomoConnected
      ? 'live'
      : 'degraded';

  // Dynamic proxy badge reasons aligned with backend attention_reasons (fallback to local flags)
  const proxyBadgeSummary = useMemo(() => {
    const detailed: string[] = [];
    let lockedCount = 0;
    let divergedCount = 0;
    let errCount = 0;
    for (const g of proxyGroups) {
      if (g.hidden) continue;
      if (g.attention_reasons && g.attention_reasons.length > 0) {
        detailed.push(`${g.name}: ${g.attention_reasons.join('、')}`);
        continue;
      }
      if (g.fixed && g.fixed.trim() !== '') lockedCount += 1;
      if (g.cache_diverged) divergedCount += 1;
      if (!g.alive || g.delay_health === 'err') errCount += 1;
    }
    const reasons: string[] = [...detailed];
    if (lockedCount > 0) reasons.push(`锁定 ${lockedCount} 组`);
    if (divergedCount > 0) reasons.push(`偏离默认 ${divergedCount} 组`);
    if (errCount > 0) reasons.push(`探测异常 ${errCount} 组`);
    return {
      hasIssue: reasons.length > 0,
      title: reasons.slice(0, 6).join(' · ') + (reasons.length > 6 ? ` 等 ${reasons.length} 项` : ''),
    };
  }, [proxyGroups]);

  // Only show sidebar status dots on active running/warn/error conditions
  const navBadges = useMemo<Partial<Record<string, NavBadgeState>>>(() => {
    const out: Partial<Record<string, NavBadgeState>> = {};
    if (probes.some((p) => p.status === 'running')) {
      out['/diagnostics'] = 'running';
    }
    if (proxyBadgeSummary.hasIssue) {
      out['/proxies'] = 'warn';
    }
    if (statusState === 'offline') {
      out['/'] = 'error';
    }
    return out;
  }, [probes, proxyBadgeSummary.hasIssue, statusState]);

  const zashboardUrl = runtimeUi?.zashboard_url || DEFAULT_ZASHBOARD_URL;
  const mixedProxyUrl =
    runtimeConfig?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');
  const pageTitle = ROUTE_TITLES[location.pathname] ?? '概览';

  return (
    <div className="flex h-screen w-full overflow-hidden bg-canvas text-text">
      <Sidebar
        collapsed={sidebarCollapsed}
        onToggleCollapse={toggleSidebar}
        mobileOpen={mobileMenuOpen}
        onMobileOpenChange={setMobileMenuOpen}
        badges={navBadges}
        badgeTitles={{
          '/diagnostics': '静默探测运行中',
          '/proxies': proxyBadgeSummary.title || '策略组存在异常状态',
          '/': '守护进程离线',
        }}
      />

      <div className="flex flex-1 flex-col min-w-0 overflow-y-auto">
        <Topbar
          title={pageTitle}
          status={statusState}
          mode={mode}
          modePending={modePending}
          onModeChange={(m) => void handleModeChange(m)}
          onOpenCommand={() => setCmdOpen(true)}
          onOpenMobileMenu={() => setMobileMenuOpen(true)}
          zashboardUrl={zashboardUrl}
        />

        <main className="flex flex-1 flex-col py-3 sm:py-4">
          <PageShell className="flex flex-1 flex-col gap-4">
            {daemonOffline && (
              <StatusBanner
                tone="offline"
                icon={<WifiOff className="h-5 w-5" />}
                title="无法连接守护进程"
                badge={<Badge tone="err" mono size="xs">127.0.0.1:9099</Badge>}
                summary={daemonOffline}
                actions={
                  <Button variant="danger" size="xs" onClick={handleRefresh}>
                    重试连接
                  </Button>
                }
              />
            )}

            {!daemonOffline && health && !health.mihomo_connected && (
              <StatusBanner
                tone="warn"
                icon={<AlertTriangle className="h-5 w-5" />}
                title="暂未连接 Mihomo 控制口"
                badge={<Badge tone="warn" mono size="xs">127.0.0.1:9097</Badge>}
                summary="守护进程正常，当前保留最近可用快照。"
              />
            )}

            <Routes>
              <Route
                path="/"
                element={
                  <HomeOrRoutingRedirect
                    health={health}
                    mihomoConnected={mihomoConnected}
                    proxyGroups={proxyGroups}
                    runtimeConfig={runtimeConfig}
                    mode={mode}
                    refreshTick={refreshTick}
                    onRefresh={handleRefresh}
                  />
                }
              />
              <Route
                path="/routing"
                element={
                  <RoutingPage
                    groups={proxyGroups}
                    activeConns={activeConns}
                    windowRange={windowRange}
                    onRefreshGlobal={handleRefresh}
                    sidebarCollapsed={sidebarCollapsed}
                    defaultGroup={runtimeUi?.default_group}
                  />
                }
              />
              <Route
                path="/proxies"
                element={
                  <ProxiesPage
                    groups={proxyGroups}
                    loading={proxiesLoading}
                    error={proxiesError}
                    onRefresh={handleRefresh}
                  />
                }
              />
              <Route
                path="/connections"
                element={
                  <ConnectionsPage
                    activeConns={activeConns}
                    activeLoading={activeLoading}
                    activeError={activeError}
                    lastActiveFetchMs={lastActiveFetchMs}
                    nowMs={nowMs}
                    windowRange={windowRange}
                    refreshTick={refreshTick}
                    onRefresh={handleRefresh}
                    initialCliffOnly={jumpCliffFlag}
                  />
                }
              />
              <Route
                path="/diagnostics"
                element={
                  <DiagnosticsPage
                    windowRange={windowRange}
                    onWindowRangeChange={setWindowRange}
                    probes={probes}
                    probesLoading={probesLoading}
                    probesError={probesError}
                    nowMs={nowMs}
                    refreshTick={refreshTick}
                    onRefresh={handleRefresh}
                    onJumpToCliffSessions={handleJumpToCliffSessions}
                    hostFilterChips={runtimeUi?.host_filter_chips}
                    probeTargets={runtimeUi?.probe_targets}
                    proxyGroups={proxyGroups}
                    defaultGroup={runtimeUi?.default_group}
                    mixedProxyUrl={mixedProxyUrl}
                  />
                }
              />
              <Route
                path="/rules"
                element={
                  <RulesPage
                    hostFilterChips={runtimeUi?.host_filter_chips}
                    activeConns={activeConns}
                  />
                }
              />
              <Route
                path="/logs"
                element={
                  <LogsPage
                    noiseGroups={runtimeUi?.noise_groups}
                    noiseHosts={runtimeUi?.noise_hosts}
                  />
                }
              />
              <Route path="/config" element={<ConfigPage runtimeUi={runtimeUi} />} />
              <Route
                path="/settings"
                element={
                  <SettingsPage
                    theme={theme}
                    density={density}
                    onThemeChange={setTheme}
                    onDensityChange={setDensity}
                  />
                }
              />
              <Route
                path="/guide"
                element={
                  <GuidePage
                    runtimeConfig={runtimeConfig}
                    onReopenOnboarding={handleRefresh}
                  />
                }
              />
              <Route path="*" element={<Navigate to="/" replace />} />
            </Routes>

            <footer className="mt-auto flex flex-wrap items-center justify-between gap-2 pb-2 pt-4 text-micro text-text-faint font-mono tabular-nums">
              <span>
                starline {health?.version ?? '—'} · 采样 {health?.sample_count ?? 0} · 运行{' '}
                {formatUptime(health?.uptime_s)}
              </span>
              <span>
                {lastSyncMs > 0
                  ? `上次同步 ${formatTimeShort(new Date(lastSyncMs).toISOString())}`
                  : '127.0.0.1:9099'}
              </span>
            </footer>
          </PageShell>
        </main>
      </div>

      {/* Command Palette (strictly excludes high-risk config publish) */}
      <CommandPalette
        open={cmdOpen}
        onOpenChange={setCmdOpen}
        onNavigate={(path) => navigate(path)}
        onModeChange={(m) => void handleModeChange(m)}
        onToggleSidebar={toggleSidebar}
        onToggleTheme={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
        proxyUrl={mixedProxyUrl}
        zashboardUrl={zashboardUrl}
      />

      {/* Sonner Toasts — errors persist with Infinity duration by call-site */}
      <Toaster
        position="bottom-right"
        theme={theme}
        toastOptions={{
          style: {
            background: 'var(--toast-bg)',
            border: '1px solid var(--toast-border)',
            color: 'var(--text-primary)',
          },
        }}
      />
    </div>
  );
}

export default function App() {
  return (
    <Tooltip.Provider delayDuration={180}>
      <BrowserRouter>
        <WorkspaceShell />
      </BrowserRouter>
    </Tooltip.Provider>
  );
}
