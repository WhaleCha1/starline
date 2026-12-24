import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react';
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
import { ApiError, api, extractPortInUse } from './api';
import type {
  ActiveConnection,
  HealthResponse,
  KernelStatusResponse,
  ProbeRecord,
  ProfileItem,
  ProxyGroup,
  ProxyMode,
  RuntimeConfigResponse,
  RuntimeUIConfig,
  ServiceStatusResponse,
  SysProxyStatusResponse,
  TimeWindow,
} from './types';
import { usePreferences } from './lib/preferences';
import { formatTimeShort, formatUptime } from './lib/format';
import {
  Button,
  CommandPalette,
  ConfirmAction,
  PageShell,
  Sidebar,
  StatusBanner,
  Topbar,
  resolveSysProxyState,
  sysProxyNeedsRecovery,
  type NavBadgeState,
  type StatusPillState,
} from './components/ui';
import { OnboardingWizard } from './components/OnboardingWizard';
import { HomePage } from './pages/HomePage';
import { ProxiesPage } from './pages/ProxiesPage';

const ProfilesPage = lazy(() =>
  import('./pages/ProfilesPage').then((m) => ({ default: m.ProfilesPage })),
);
const DiagnosticsPage = lazy(() =>
  import('./pages/DiagnosticsPage').then((m) => ({ default: m.DiagnosticsPage })),
);
const SettingsPage = lazy(() =>
  import('./pages/SettingsPage').then((m) => ({ default: m.SettingsPage })),
);
const RoutingPage = lazy(() =>
  import('./pages/RoutingPage').then((m) => ({ default: m.RoutingPage })),
);
const RulesPage = lazy(() =>
  import('./pages/RulesPage').then((m) => ({ default: m.RulesPage })),
);

function RouteFallback() {
  return (
    <div
      role="status"
      aria-label="页面加载中"
      className="flex min-h-[240px] flex-1 items-center justify-center rounded-xl border border-line-subtle bg-raised/50"
    >
      <span className="inline-flex items-center gap-2 text-xs text-text-3">
        <span className="h-2 w-2 rounded-full bg-accent animate-pulse" />
        页面加载中…
      </span>
    </div>
  );
}

const DEFAULT_ZASHBOARD_URL = 'https://board.zash.run.place/';
const WIZARD_DISMISSED_KEY = 'starline:wizard-dismissed';
const PRO_MODE_KEY = 'starline:pro-mode';

const ROUTE_TITLES: Record<string, string> = {
  '/': '首页',
  '/proxies': '线路',
  '/profiles': '订阅',
  '/diagnostics': '诊断',
  '/settings': '设置',
  '/routing': '路由',
  '/rules': '规则',
};

function readProMode(): boolean {
  try {
    return window.localStorage.getItem(PRO_MODE_KEY) === '1';
  } catch {
    return false;
  }
}

function writeProMode(val: boolean): void {
  try {
    window.localStorage.setItem(PRO_MODE_KEY, val ? '1' : '0');
  } catch {
    // ignore storage errors
  }
}

function readWizardDismissed(): boolean {
  try {
    return window.localStorage.getItem(WIZARD_DISMISSED_KEY) === '1';
  } catch {
    return false;
  }
}

function writeWizardDismissed(val: boolean): void {
  try {
    if (val) window.localStorage.setItem(WIZARD_DISMISSED_KEY, '1');
    else window.localStorage.removeItem(WIZARD_DISMISSED_KEY);
  } catch {
    // ignore storage errors
  }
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
    effectiveTheme,
    density,
    sidebarCollapsed,
    setTheme,
    setDensity,
    toggleSidebar,
  } = usePreferences();

  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const [proMode, setProMode] = useState<boolean>(() =>
    typeof window === 'undefined' ? false : readProMode(),
  );
  const [cmdOpen, setCmdOpen] = useState(false);
  const [wizardOpen, setWizardOpen] = useState(false);
  const [wizardAutoChecked, setWizardAutoChecked] = useState(false);
  const [windowRange, setWindowRange] = useState<TimeWindow>('24h');
  const [refreshTick, setRefreshTick] = useState(0);
  const [jumpCliffFlag, setJumpCliffFlag] = useState(false);
  const [lastSyncMs, setLastSyncMs] = useState(0);

  // Port conflict confirmation dialog
  const [conflictPort, setConflictPort] = useState<number | null>(null);
  const [suggestedPort, setSuggestedPort] = useState<string>('17897');
  const [switchPortPending, setSwitchPortPending] = useState(false);
  const [switchPortError, setSwitchPortError] = useState<string | null>(null);

  // Core shared slices polled quietly across routes
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [daemonOffline, setDaemonOffline] = useState<string | null>(null);
  const [mode, setMode] = useState<ProxyMode>('rule');
  const [modePending, setModePending] = useState(false);
  const [runtimeConfig, setRuntimeConfig] = useState<RuntimeConfigResponse | null>(null);
  const [runtimeUi, setRuntimeUi] = useState<RuntimeUIConfig | undefined>(undefined);

  // P2-A & P2-B slices
  const [kernelStatus, setKernelStatus] = useState<KernelStatusResponse | null>(null);
  const [serviceStatus, setServiceStatus] = useState<ServiceStatusResponse | null>(null);
  const [tunPending, setTunPending] = useState(false);
  const [sysProxy, setSysProxy] = useState<SysProxyStatusResponse | null>(null);
  const [sysProxyPending, setSysProxyPending] = useState(false);
  const [profiles, setProfiles] = useState<ProfileItem[]>([]);
  const [profilesLoaded, setProfilesLoaded] = useState(false);
  const [profilesLoading, setProfilesLoading] = useState(true);
  const [profilesError, setProfilesError] = useState<string | null>(null);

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
      if (e.isComposing || e.keyCode === 229) return;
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

  // Clear one-shot cliff jump flag when leaving /diagnostics
  useEffect(() => {
    if (location.pathname !== '/diagnostics' && jumpCliffFlag) {
      setJumpCliffFlag(false);
    }
  }, [location.pathname, jumpCliffFlag]);

  // Poll health, runtime, kernel, sysproxy, profiles, active conns, proxies, and probes
  useEffect(() => {
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchCore = async () => {
      const [hRes, rRes, kRes, svcRes, spRes, pfRes, aRes, pRes, prRes] = await Promise.allSettled([
        api.health(ctrl.signal),
        api.runtimeConfig(ctrl.signal),
        api.kernelStatus(ctrl.signal),
        api.serviceStatus(ctrl.signal),
        api.sysProxy(ctrl.signal),
        api.profiles(ctrl.signal),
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

      if (kRes.status === 'fulfilled') {
        setKernelStatus(kRes.value);
      }

      if (svcRes.status === 'fulfilled') {
        setServiceStatus(svcRes.value);
      } else {
        setServiceStatus(null);
      }

      if (spRes.status === 'fulfilled') {
        setSysProxy(spRes.value);
      }

      if (pfRes.status === 'fulfilled') {
        setProfiles(pfRes.value.profiles ?? []);
        setProfilesError(null);
        setProfilesLoaded(true);
      } else {
        setProfilesError(pfRes.reason instanceof Error ? pfRes.reason.message : String(pfRes.reason));
      }
      setProfilesLoading(false);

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

  const daemonHealthy = Boolean(health?.ok && !daemonOffline);
  const mihomoConnected = Boolean(
    daemonHealthy && (health?.mihomo_connected || kernelStatus?.connected),
  );

  // Auto-open 3-step onboarding wizard ONLY when profiles.length === 0 AND no active external Mihomo
  useEffect(() => {
    if (wizardAutoChecked || !daemonHealthy || !profilesLoaded) return;
    setWizardAutoChecked(true);
    if (profiles.length === 0 && !mihomoConnected && !readWizardDismissed()) {
      setWizardOpen(true);
    }
  }, [wizardAutoChecked, daemonHealthy, profilesLoaded, profiles.length, mihomoConnected]);

  const handleRefresh = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  const handleOpenPortConflict = useCallback((port: number) => {
    setConflictPort(port);
    setSuggestedPort(String(port === 7897 ? 17897 : port + 10));
    setSwitchPortError(null);
  }, []);

  const handleConfirmPortSwitch = useCallback(async () => {
    const nextPort = Math.trunc(Number(suggestedPort));
    if (!Number.isInteger(nextPort) || nextPort < 1024 || nextPort > 65535) {
      setSwitchPortError('请输入 1024–65535 之间的有效端口号');
      return;
    }
    setSwitchPortPending(true);
    setSwitchPortError(null);
    try {
      const res = await api.kernelSwitchPort(nextPort);
      toast.success(
        `代理端口已切换为 ${res.port ?? nextPort}${res.sysproxy_updated ? '（已同步系统代理）' : ''}`,
      );
      setConflictPort(null);
      handleRefresh();
    } catch (err) {
      setSwitchPortError(err instanceof Error ? err.message : String(err));
    } finally {
      setSwitchPortPending(false);
    }
  }, [suggestedPort, handleRefresh]);

  const handleToggleSysProxy = useCallback(
    async (enable: boolean) => {
      if (enable && !mihomoConnected) {
        toast.warning('内核尚未启动，请先导入订阅并启动内核后再开启系统代理');
        return;
      }
      setSysProxyPending(true);
      try {
        const res = await api.setSysProxy({ action: enable ? 'enable' : 'disable' });
        if (mountedRef.current) setSysProxy(res);
        toast.success(enable ? '系统代理已开启' : '系统代理已关闭并还原网络');
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`切换系统代理失败：${msg}`, {
          duration: Infinity,
          action: { label: '重试', onClick: () => void handleToggleSysProxy(enable) },
        });
      } finally {
        if (mountedRef.current) setSysProxyPending(false);
      }
    },
    [mihomoConnected],
  );

  const handleRecoverSysProxy = useCallback(async () => {
    setSysProxyPending(true);
    try {
      const res = await api.setSysProxy({ action: 'recover' });
      if (mountedRef.current) setSysProxy(res);
      toast.success('已一键恢复原始网络代理设置');
      handleRefresh();
    } catch (err) {
      toast.error(`恢复网络失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
        action: { label: '重试', onClick: () => void handleRecoverSysProxy() },
      });
    } finally {
      if (mountedRef.current) setSysProxyPending(false);
    }
  }, [handleRefresh]);

  const handleProModeChange = useCallback((next: boolean) => {
    setProMode(next);
    writeProMode(next);
    toast.success(next ? '已开启专业视图模式，侧栏已解锁「路由」与「规则」' : '已切换回简洁 5 页导航');
  }, []);

  const handleToggleTun = useCallback(
    async (enabled: boolean) => {
      setTunPending(true);
      try {
        const res = await api.setTun({ enabled });
        const nextEnabled = typeof res.tun_enabled === 'boolean' ? res.tun_enabled : enabled;
        if (mountedRef.current) {
          setServiceStatus((prev) => (prev ? { ...prev, tun_enabled: nextEnabled } : prev));
        }
        toast.success(nextEnabled ? 'TUN 增强模式已开启' : 'TUN 增强模式已关闭');
        handleRefresh();
      } catch (err) {
        const isTunConflict =
          err instanceof ApiError &&
          err.status === 409 &&
          ((err.payload as { code?: string } | undefined)?.code === 'tun_conflict' ||
            /tun_conflict|已有.*(代理|内核|TUN)/i.test(err.message));
        if (isTunConflict) {
          toast.error(
            '检测到宿主机已有其他代理内核/TUN 运行，请先退出旧客户端后再开启',
            { duration: Infinity },
          );
          return;
        }
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`切换 TUN 模式失败：${msg}`, {
          duration: Infinity,
          action: { label: '重试', onClick: () => void handleToggleTun(enabled) },
        });
      } finally {
        if (mountedRef.current) setTunPending(false);
      }
    },
    [handleRefresh],
  );

  const handleStartKernel = useCallback(async () => {
    try {
      await api.kernelStart();
      toast.success('托管内核已启动');
      handleRefresh();
    } catch (err) {
      const p = extractPortInUse(err);
      if (p) {
        handleOpenPortConflict(p);
        return;
      }
      toast.error(`启动内核失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
        action: { label: '重试', onClick: () => void handleStartKernel() },
      });
    }
  }, [handleRefresh, handleOpenPortConflict]);

  const handleModeChange = useCallback(
    async (nextMode: ProxyMode) => {
      if (!mihomoConnected) {
        toast.warning('内核尚未启动，请先导入订阅并启动内核后再切换运行模式');
        return;
      }
      setModePending(true);
      try {
        const res = await api.setMode({ mode: nextMode });
        if (mountedRef.current) setMode(res.mode);
        toast.success(`运行模式已切换为 ${res.mode}`);
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`切换模式失败：${msg}`, {
          duration: Infinity,
          action: { label: '重试', onClick: () => void handleModeChange(nextMode) },
        });
      } finally {
        if (mountedRef.current) setModePending(false);
      }
    },
    [mihomoConnected],
  );

  const handleJumpToCliffSessions = useCallback(() => {
    setJumpCliffFlag(true);
    navigate('/diagnostics?tab=connections');
  }, [navigate]);

  const statusState: StatusPillState = !daemonHealthy
    ? 'offline'
    : mihomoConnected
      ? 'live'
      : 'degraded';

  const statusLabel = !daemonHealthy
    ? '服务离线'
    : mihomoConnected
      ? kernelStatus?.state === 'external'
        ? '外部接管'
        : '内核运行中'
      : kernelStatus?.state === 'stopped'
        ? '内核未启动'
        : '控制口断开';

  const proxyBadgeSummary = useMemo(() => {
    let lockedCount = 0;
    let divergedCount = 0;
    let errCount = 0;
    for (const g of proxyGroups) {
      if (g.hidden) continue;
      if (g.fixed && g.fixed.trim() !== '') lockedCount += 1;
      if (g.cache_diverged) divergedCount += 1;
      if (!g.alive || g.delay_health === 'err') errCount += 1;
    }
    const parts: string[] = [];
    if (lockedCount > 0) parts.push(`锁定 ${lockedCount} 组`);
    if (divergedCount > 0) parts.push(`偏离默认 ${divergedCount} 组`);
    if (errCount > 0) parts.push(`异常 ${errCount} 组`);
    return { hasIssue: parts.length > 0, title: parts.join(' · ') };
  }, [proxyGroups]);

  const navBadges = useMemo<Partial<Record<string, NavBadgeState>>>(() => {
    const out: Partial<Record<string, NavBadgeState>> = {};
    if (probes.some((p) => p.status === 'running')) out['/diagnostics'] = 'running';
    if (proxyBadgeSummary.hasIssue) out['/proxies'] = 'warn';
    if (profiles.some((p) => p.has_unsupported_scripts || p.last_error)) out['/profiles'] = 'warn';
    if (statusState === 'offline') out['/'] = 'error';
    return out;
  }, [probes, proxyBadgeSummary.hasIssue, profiles, statusState]);

  const zashboardUrl = runtimeUi?.zashboard_url || DEFAULT_ZASHBOARD_URL;
  const mixedProxyUrl =
    kernelStatus?.mixed_proxy_url ||
    kernelStatus?.proxy_url ||
    runtimeConfig?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');
  const sysProxyInfo = useMemo(
    () => resolveSysProxyState(sysProxy, mixedProxyUrl),
    [sysProxy, mixedProxyUrl],
  );
  const pageTitle = ROUTE_TITLES[location.pathname] ?? '首页';

  return (
    <div className="flex h-screen w-full overflow-hidden bg-canvas text-text">
      <Sidebar
        collapsed={sidebarCollapsed}
        onToggleCollapse={toggleSidebar}
        mobileOpen={mobileMenuOpen}
        onMobileOpenChange={setMobileMenuOpen}
        proMode={proMode}
        badges={navBadges}
        badgeTitles={{
          '/diagnostics': '静默探测运行中',
          '/proxies': proxyBadgeSummary.title || '策略组存在需关注项',
          '/profiles': '部分订阅含警告或更新错误',
          '/': '服务离线',
        }}
      />

      <div className="flex flex-1 flex-col min-w-0 overflow-y-auto">
        <Topbar
          title={pageTitle}
          status={statusState}
          statusLabel={statusLabel}
          sysProxyEnabled={sysProxyInfo.state === 'self'}
          sysProxyOwnership={sysProxyInfo.state}
          sysProxyServer={sysProxyInfo.actualServer}
          sysProxySupported={sysProxy?.supported ?? true}
          sysProxyPending={sysProxyPending}
          onToggleSysProxy={(next) => void handleToggleSysProxy(next)}
          mode={mode}
          modePending={modePending}
          modeDisabled={!mihomoConnected}
          onModeChange={(m) => void handleModeChange(m)}
          onOpenCommand={() => setCmdOpen(true)}
          onOpenMobileMenu={() => setMobileMenuOpen(true)}
        />

        <main className="flex flex-1 flex-col py-3 sm:py-4">
          <PageShell className="flex flex-1 flex-col gap-4">
            {daemonOffline && (
              <StatusBanner
                tone="offline"
                icon={<WifiOff className="h-5 w-5" />}
                title="无法连接 Starline 本地服务"
                summary={daemonOffline}
                actions={
                  <Button variant="danger" size="xs" onClick={handleRefresh}>
                    重试连接
                  </Button>
                }
              />
            )}

            {!daemonOffline && sysProxyNeedsRecovery(sysProxy, mihomoConnected) && (
              <StatusBanner
                tone="warn"
                icon={<AlertTriangle className="h-5 w-5" />}
                title="检测到残留的系统代理设置"
                summary="内核未运行但系统代理仍指向 Starline，建议立即还原网络。"
                actions={
                  <Button
                    variant="primary"
                    size="xs"
                    disabled={sysProxyPending}
                    onClick={() => void handleRecoverSysProxy()}
                  >
                    一键恢复网络
                  </Button>
                }
              />
            )}

            <Suspense fallback={<RouteFallback />}>
              <Routes>
                <Route
                  path="/"
                  element={
                    <HomePage
                      health={health}
                      mihomoConnected={mihomoConnected}
                      kernelStatus={kernelStatus}
                      sysProxy={sysProxy}
                      serviceStatus={serviceStatus}
                      tunPending={tunPending}
                      onToggleTun={handleToggleTun}
                      profiles={profiles}
                      proxyGroups={proxyGroups}
                      activeConns={activeConns}
                      runtimeConfig={runtimeConfig}
                      mode={mode}
                      refreshTick={refreshTick}
                      onRefresh={handleRefresh}
                      onOpenWizard={() => {
                        writeWizardDismissed(false);
                        setWizardOpen(true);
                      }}
                      onRecoverSysProxy={handleRecoverSysProxy}
                      onStartKernel={handleStartKernel}
                      onOpenPortConflict={handleOpenPortConflict}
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
                  path="/profiles"
                  element={
                    <ProfilesPage
                      profiles={profiles}
                      loading={profilesLoading}
                      error={profilesError}
                      onRefresh={handleRefresh}
                      onPortConflict={handleOpenPortConflict}
                      onOpenWizard={() => {
                        writeWizardDismissed(false);
                        setWizardOpen(true);
                      }}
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
                      activeConns={activeConns}
                      activeLoading={activeLoading}
                      activeError={activeError}
                      lastActiveFetchMs={lastActiveFetchMs}
                      noiseGroups={runtimeUi?.noise_groups}
                      noiseHosts={runtimeUi?.noise_hosts}
                      initialCliffOnly={jumpCliffFlag}
                    />
                  }
                />
                <Route
                  path="/settings"
                  element={
                    <SettingsPage
                      theme={theme}
                      density={density}
                      onThemeChange={setTheme}
                      onDensityChange={setDensity}
                      proMode={proMode}
                      onProModeChange={handleProModeChange}
                      kernelStatus={kernelStatus}
                      sysProxy={sysProxy}
                      serviceStatus={serviceStatus}
                      tunPending={tunPending}
                      onToggleTun={handleToggleTun}
                      zashboardUrl={zashboardUrl}
                      onRefreshGlobal={handleRefresh}
                      onOpenWizard={() => {
                        writeWizardDismissed(false);
                        setWizardOpen(true);
                      }}
                      onPortConflict={handleOpenPortConflict}
                    />
                  }
                />

                {/* Pro-mode standalone routes (unlocked in collapsible Sidebar group) */}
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
                  path="/rules"
                  element={
                    <RulesPage
                      hostFilterChips={runtimeUi?.host_filter_chips}
                      activeConns={activeConns}
                    />
                  }
                />

                {/* Legacy route redirects into Diagnostics tabs & Settings */}
                <Route path="/connections" element={<Navigate to="/diagnostics?tab=connections" replace />} />
                <Route path="/logs" element={<Navigate to="/diagnostics?tab=logs" replace />} />
                <Route path="/config" element={<Navigate to="/profiles" replace />} />
                <Route path="/guide" element={<Navigate to="/settings#guide" replace />} />
                <Route path="*" element={<Navigate to="/" replace />} />
              </Routes>
            </Suspense>

            <footer className="mt-auto flex flex-wrap items-center justify-between gap-2 pb-2 pt-4 text-micro text-text-faint font-mono tabular-nums">
              <span>
                Starline {health?.version ?? '—'} · 采样 {health?.sample_count ?? 0} · 运行{' '}
                {formatUptime(health?.uptime_s)}
              </span>
              <span>
                {lastSyncMs > 0
                  ? `同步 ${formatTimeShort(new Date(lastSyncMs).toISOString())}`
                  : '等待同步'}
              </span>
            </footer>
          </PageShell>
        </main>
      </div>

      {/* 3-Step First-Run Onboarding Wizard */}
      <OnboardingWizard
        open={wizardOpen}
        onOpenChange={(open) => {
          setWizardOpen(open);
          if (!open) writeWizardDismissed(true);
        }}
        onCompleted={() => {
          writeWizardDismissed(true);
          handleRefresh();
        }}
        onPortConflict={handleOpenPortConflict}
      />

      {/* Mixed-port Conflict Confirmation Dialog */}
      <ConfirmAction
        open={conflictPort !== null}
        onOpenChange={(open) => {
          if (!open) setConflictPort(null);
        }}
        title={`端口 ${conflictPort ?? ''} 已被其他程序占用`}
        tone="warn"
        pending={switchPortPending}
        error={switchPortError}
        confirmLabel="确认切换端口"
        description={
          <div className="space-y-2.5">
            <p>
              可能已有其他代理软件正在监听该端口。为避免冲突，你可以退出占用程序，或确认将 Starline 切换至以下空闲端口：
            </p>
            <label className="inline-flex items-center gap-2 text-xs text-text-2">
              <span>目标端口</span>
              <input
                type="number"
                min={1024}
                max={65535}
                value={suggestedPort}
                onChange={(e) => setSuggestedPort(e.target.value)}
                className="h-8 w-28 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums"
              />
            </label>
          </div>
        }
        impact="确认后将同步更新配置、本地代理地址及已开启的系统代理。"
        onConfirm={handleConfirmPortSwitch}
      />

      {/* Command Palette (strictly excludes high-risk publish actions) */}
      <CommandPalette
        open={cmdOpen}
        onOpenChange={setCmdOpen}
        onNavigate={(path) => navigate(path)}
        onModeChange={(m) => void handleModeChange(m)}
        onToggleSidebar={toggleSidebar}
        onToggleTheme={() => setTheme(effectiveTheme === 'dark' ? 'light' : 'dark')}
        proxyUrl={mixedProxyUrl}
        zashboardUrl={zashboardUrl}
      />

      {/* Sonner Toasts */}
      <Toaster
        position="bottom-right"
        theme={effectiveTheme}
        closeButton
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
