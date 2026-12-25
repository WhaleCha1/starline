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
import { AlertTriangle, ShieldCheck, WifiOff } from 'lucide-react';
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
import { I18nProvider, useI18n, type TranslationKey } from './i18n';
import { usePreferences } from './lib/preferences';
import { formatTimeShort, formatUptime } from './lib/format';
import {
  handleDragDoubleClick,
  handleDragMouseDown,
  useNativeWindow,
  type WindowResizeEdge,
} from './lib/nativeWindow';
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
  type TopbarWindowControls,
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
  const { t } = useI18n();
  return (
    <div
      role="status"
      aria-label={t('common.pageLoading')}
      className="flex min-h-[240px] flex-1 items-center justify-center rounded-xl border border-line-subtle starline-glass-trough"
    >
      <span className="inline-flex items-center gap-2 text-xs text-text-3">
        <span className="h-2 w-2 rounded-full bg-accent animate-pulse" />
        {t('common.pageLoading')}
      </span>
    </div>
  );
}

const DEFAULT_ZASHBOARD_URL = 'https://board.zash.run.place/';
const WIZARD_DISMISSED_KEY = 'starline:wizard-dismissed';
const PRO_MODE_KEY = 'starline:pro-mode';

const ROUTE_TITLE_KEYS: Record<string, TranslationKey> = {
  '/': 'nav.home',
  '/proxies': 'nav.proxies',
  '/profiles': 'nav.profiles',
  '/diagnostics': 'nav.diagnostics',
  '/settings': 'nav.settings',
  '/routing': 'nav.routing',
  '/rules': 'nav.rules',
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

type PollTier = 'fast' | 'medium' | 'slow';

const POLL_INTERVAL_MS: Record<PollTier, number> = {
  fast: 3_000,
  medium: 8_000,
  slow: 25_000,
};

interface TierPollState {
  timer: number | null;
  inFlight: boolean;
  gen: number;
  ctrl: AbortController | null;
}

const RESIZE_HANDLES: ReadonlyArray<{ edge: WindowResizeEdge; className: string }> = [
  { edge: 'n', className: 'top-0 left-[6px] right-[6px] h-[6px] cursor-ns-resize' },
  { edge: 's', className: 'bottom-0 left-[6px] right-[6px] h-[6px] cursor-ns-resize' },
  { edge: 'w', className: 'left-0 top-[6px] bottom-[6px] w-[6px] cursor-ew-resize' },
  { edge: 'e', className: 'right-0 top-[6px] bottom-[6px] w-[6px] cursor-ew-resize' },
  { edge: 'nw', className: 'top-0 left-0 h-[6px] w-[6px] cursor-nwse-resize' },
  { edge: 'ne', className: 'top-0 right-0 h-[6px] w-[6px] cursor-nesw-resize' },
  { edge: 'sw', className: 'bottom-0 left-0 h-[6px] w-[6px] cursor-nesw-resize' },
  { edge: 'se', className: 'bottom-0 right-0 h-[6px] w-[6px] cursor-nwse-resize' },
];

function WorkspaceShell() {
  const location = useLocation();
  const navigate = useNavigate();
  const { t } = useI18n();
  const nativeWindow = useNativeWindow();
  const mainRef = useRef<HTMLElement | null>(null);
  const [topbarScrolled, setTopbarScrolled] = useState(false);
  const {
    theme,
    effectiveTheme,
    density,
    sidebarCollapsed,
    customCssEnabled,
    customCssVersion,
    safeTheme,
    setTheme,
    setDensity,
    toggleSidebar,
    resetAppearance,
  } = usePreferences();

  // Dynamically mount / refresh custom CSS stylesheet (bypassed in ?safe-theme=1)
  useEffect(() => {
    const linkId = 'starline-custom-css';
    const existing = document.getElementById(linkId) as HTMLLinkElement | null;
    if (!customCssEnabled || safeTheme) {
      if (existing) existing.remove();
      return;
    }
    const href = `/api/theme/custom.css?v=${customCssVersion}`;
    if (existing) {
      existing.href = href;
      return;
    }
    const link = document.createElement('link');
    link.id = linkId;
    link.rel = 'stylesheet';
    link.href = href;
    document.head.appendChild(link);
  }, [customCssEnabled, customCssVersion, safeTheme]);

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
  const [trafficRate, setTrafficRate] = useState<{
    upBps: number;
    downBps: number;
    samples: Array<{ up: number; down: number }>;
  } | null>(null);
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
  const refreshAllRef = useRef<(() => void) | null>(null);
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

  // Reset scroll state on route change so Topbar opens transparently at page top
  useEffect(() => {
    if (mainRef.current) {
      mainRef.current.scrollTop = 0;
    }
    setTopbarScrolled(false);
  }, [location.pathname]);

  // Tiered polling with per-tier in-flight guard, generation counter, recursive setTimeout,
  // and visibilityState pause + single-flight catchup on resume.
  useEffect(() => {
    let cancelled = false;
    const tiers: Record<PollTier, TierPollState> = {
      fast: { timer: null, inFlight: false, gen: 0, ctrl: null },
      medium: { timer: null, inFlight: false, gen: 0, ctrl: null },
      slow: { timer: null, inFlight: false, gen: 0, ctrl: null },
    };
    const tierOrder: readonly PollTier[] = ['fast', 'medium', 'slow'];

    const isHidden = () =>
      typeof document !== 'undefined' && document.visibilityState === 'hidden';

    const clearTimer = (tier: PollTier) => {
      const state = tiers[tier];
      if (state.timer !== null) {
        window.clearTimeout(state.timer);
        state.timer = null;
      }
    };

    const scheduleNext = (tier: PollTier) => {
      clearTimer(tier);
      if (cancelled || isHidden()) return;
      tiers[tier].timer = window.setTimeout(() => void runTier(tier), POLL_INTERVAL_MS[tier]);
    };

    const fetchFast = async (signal: AbortSignal, myGen: number) => {
      const [hRes, aRes] = await Promise.allSettled([
        api.health(signal),
        api.active(signal),
      ]);
      if (cancelled || myGen !== tiers.fast.gen) return;

      if (hRes.status === 'fulfilled') {
        setHealth(hRes.value);
        const upBps = Number.isFinite(hRes.value.current_up_bps)
          ? Math.max(0, Number(hRes.value.current_up_bps))
          : 0;
        const downBps = Number.isFinite(hRes.value.current_down_bps)
          ? Math.max(0, Number(hRes.value.current_down_bps))
          : 0;
        setTrafficRate((prev) => {
          const nextSamples = [...(prev?.samples ?? []), { up: upBps, down: downBps }].slice(-20);
          return { upBps, downBps, samples: nextSamples };
        });
        setDaemonOffline(null);
        setLastSyncMs(Date.now());
      } else {
        setDaemonOffline(hRes.reason instanceof Error ? hRes.reason.message : String(hRes.reason));
      }

      if (aRes.status === 'fulfilled') {
        setActiveConns(aRes.value.connections ?? []);
        setActiveError(null);
        setLastActiveFetchMs(Date.now());
      } else {
        setActiveError(aRes.reason instanceof Error ? aRes.reason.message : String(aRes.reason));
      }
      setActiveLoading(false);
    };

    const fetchMedium = async (signal: AbortSignal, myGen: number) => {
      const [kRes, spRes, pRes] = await Promise.allSettled([
        api.kernelStatus(signal),
        api.sysProxy(signal),
        api.proxies(signal),
      ]);
      if (cancelled || myGen !== tiers.medium.gen) return;

      if (kRes.status === 'fulfilled') {
        setKernelStatus(kRes.value);
      }

      if (spRes.status === 'fulfilled') {
        setSysProxy(spRes.value);
      }

      if (pRes.status === 'fulfilled') {
        setProxyGroups(pRes.value.groups ?? []);
        setProxiesError(null);
      } else {
        setProxiesError(pRes.reason instanceof Error ? pRes.reason.message : String(pRes.reason));
      }
      setProxiesLoading(false);
    };

    const fetchSlow = async (signal: AbortSignal, myGen: number) => {
      const [rRes, pfRes, svcRes, prRes] = await Promise.allSettled([
        api.runtimeConfig(signal),
        api.profiles(signal),
        api.serviceStatus(signal),
        api.probes(signal),
      ]);
      if (cancelled || myGen !== tiers.slow.gen) return;

      if (rRes.status === 'fulfilled') {
        setRuntimeConfig(rRes.value);
        if (rRes.value.mode) setMode(rRes.value.mode);
        if (rRes.value.ui) setRuntimeUi(rRes.value.ui);
      }

      if (pfRes.status === 'fulfilled') {
        setProfiles(pfRes.value.profiles ?? []);
        setProfilesError(null);
        setProfilesLoaded(true);
      } else {
        setProfilesError(pfRes.reason instanceof Error ? pfRes.reason.message : String(pfRes.reason));
      }
      setProfilesLoading(false);

      if (svcRes.status === 'fulfilled') {
        setServiceStatus(svcRes.value);
      } else {
        setServiceStatus(null);
      }

      if (prRes.status === 'fulfilled') {
        setProbes(prRes.value.probes ?? []);
        setProbesError(null);
      } else {
        setProbesError(prRes.reason instanceof Error ? prRes.reason.message : String(prRes.reason));
      }
      setProbesLoading(false);
    };

    const runTier = async (tier: PollTier, force = false) => {
      if (cancelled) return;
      const state = tiers[tier];
      if (state.inFlight && !force) return;
      if (state.ctrl) {
        state.ctrl.abort();
      }
      clearTimer(tier);
      const myGen = ++state.gen;
      const ctrl = new AbortController();
      state.ctrl = ctrl;
      state.inFlight = true;

      try {
        if (tier === 'fast') {
          await fetchFast(ctrl.signal, myGen);
        } else if (tier === 'medium') {
          await fetchMedium(ctrl.signal, myGen);
        } else {
          await fetchSlow(ctrl.signal, myGen);
        }
      } finally {
        if (myGen === state.gen) {
          state.inFlight = false;
          state.ctrl = null;
          scheduleNext(tier);
        }
      }
    };

    const refreshAll = (force: boolean) => {
      for (const tier of tierOrder) {
        void runTier(tier, force);
      }
    };

    refreshAllRef.current = () => refreshAll(true);

    const onVisibilityChange = () => {
      if (cancelled) return;
      if (isHidden()) {
        for (const tier of tierOrder) {
          clearTimer(tier);
        }
      } else {
        // Single-flight catchup refresh when returning to foreground
        refreshAll(false);
      }
    };

    document.addEventListener('visibilitychange', onVisibilityChange);
    refreshAll(false);

    return () => {
      cancelled = true;
      refreshAllRef.current = null;
      document.removeEventListener('visibilitychange', onVisibilityChange);
      for (const tier of tierOrder) {
        const state = tiers[tier];
        state.gen += 1;
        clearTimer(tier);
        state.ctrl?.abort();
        state.ctrl = null;
        state.inFlight = false;
      }
    };
  }, []);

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
    refreshAllRef.current?.();
  }, []);

  const handleOpenPortConflict = useCallback((port: number) => {
    setConflictPort(port);
    setSuggestedPort(String(port === 7897 ? 17897 : port + 10));
    setSwitchPortError(null);
  }, []);

  const handleConfirmPortSwitch = useCallback(async () => {
    const nextPort = Math.trunc(Number(suggestedPort));
    if (!Number.isInteger(nextPort) || nextPort < 1024 || nextPort > 65535) {
      setSwitchPortError(t('portConflict.invalidPort'));
      return;
    }
    setSwitchPortPending(true);
    setSwitchPortError(null);
    try {
      const res = await api.kernelSwitchPort(nextPort);
      const portNum = res.port ?? nextPort;
      toast.success(
        res.sysproxy_updated
          ? t('toast.portSwitchedWithSysproxy', { port: portNum })
          : t('toast.portSwitched', { port: portNum }),
      );
      setConflictPort(null);
      handleRefresh();
    } catch (err) {
      setSwitchPortError(err instanceof Error ? err.message : String(err));
    } finally {
      setSwitchPortPending(false);
    }
  }, [suggestedPort, handleRefresh, t]);

  const handleToggleSysProxy = useCallback(
    async (enable: boolean) => {
      if (enable && !mihomoConnected) {
        toast.warning(t('toast.sysproxyNeedKernel'));
        return;
      }
      setSysProxyPending(true);
      try {
        const res = await api.setSysProxy({ action: enable ? 'enable' : 'disable' });
        if (mountedRef.current) setSysProxy(res);
        toast.success(enable ? t('toast.sysproxyOn') : t('toast.sysproxyOff'));
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('toast.sysproxyFail', { error: msg }), {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleToggleSysProxy(enable) },
        });
      } finally {
        if (mountedRef.current) setSysProxyPending(false);
      }
    },
    [mihomoConnected, t],
  );

  const handleRecoverSysProxy = useCallback(async () => {
    setSysProxyPending(true);
    try {
      const res = await api.setSysProxy({ action: 'recover' });
      if (mountedRef.current) setSysProxy(res);
      toast.success(t('toast.sysproxyRecovered'));
      handleRefresh();
    } catch (err) {
      toast.error(
        t('toast.sysproxyRecoverFail', { error: err instanceof Error ? err.message : String(err) }),
        {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleRecoverSysProxy() },
        },
      );
    } finally {
      if (mountedRef.current) setSysProxyPending(false);
    }
  }, [handleRefresh, t]);

  const handleProModeChange = useCallback(
    (next: boolean) => {
      setProMode(next);
      writeProMode(next);
      toast.success(next ? t('toast.proModeOn') : t('toast.proModeOff'));
    },
    [t],
  );

  const handleToggleTun = useCallback(
    async (enabled: boolean) => {
      setTunPending(true);
      try {
        const res = await api.setTun({ enabled });
        const nextEnabled = typeof res.tun_enabled === 'boolean' ? res.tun_enabled : enabled;
        if (mountedRef.current) {
          setServiceStatus((prev) => (prev ? { ...prev, tun_enabled: nextEnabled } : prev));
        }
        toast.success(nextEnabled ? t('toast.tunOn') : t('toast.tunOff'));
        handleRefresh();
      } catch (err) {
        const isTunConflict =
          err instanceof ApiError &&
          err.status === 409 &&
          ((err.payload as { code?: string } | undefined)?.code === 'tun_conflict' ||
            /tun_conflict|已有.*(代理|内核|TUN)/i.test(err.message));
        if (isTunConflict) {
          toast.error(t('toast.tunConflict'), { duration: 8000 });
          return;
        }
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('toast.tunFail', { error: msg }), {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleToggleTun(enabled) },
        });
      } finally {
        if (mountedRef.current) setTunPending(false);
      }
    },
    [handleRefresh, t],
  );

  const handleStartKernel = useCallback(async () => {
    try {
      await api.kernelStart();
      toast.success(t('toast.kernelStarted'));
      handleRefresh();
    } catch (err) {
      const p = extractPortInUse(err);
      if (p) {
        handleOpenPortConflict(p);
        return;
      }
      toast.error(
        t('toast.kernelStartFail', { error: err instanceof Error ? err.message : String(err) }),
        {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleStartKernel() },
        },
      );
    }
  }, [handleRefresh, handleOpenPortConflict, t]);

  const handleStopKernel = useCallback(async () => {
    try {
      await api.kernelStop();
      toast.success(t('toast.kernelStopped'));
      handleRefresh();
    } catch (err) {
      toast.error(
        t('toast.kernelStopFail', { error: err instanceof Error ? err.message : String(err) }),
        {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleStopKernel() },
        },
      );
    }
  }, [handleRefresh, t]);

  const handleModeChange = useCallback(
    async (nextMode: ProxyMode) => {
      if (!mihomoConnected) {
        toast.warning(t('toast.modeNeedKernel'));
        return;
      }
      setModePending(true);
      try {
        const res = await api.setMode({ mode: nextMode });
        if (mountedRef.current) setMode(res.mode);
        toast.success(t('toast.modeSwitched', { mode: res.mode }));
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('toast.modeFail', { error: msg }), {
          duration: 8000,
          action: { label: t('common.retry'), onClick: () => void handleModeChange(nextMode) },
        });
      } finally {
        if (mountedRef.current) setModePending(false);
      }
    },
    [mihomoConnected, t],
  );

  const handleJumpToCliffSessions = useCallback(() => {
    setJumpCliffFlag(true);
    navigate('/diagnostics?tab=connections');
  }, [navigate]);

  const handleExitSafeTheme = useCallback(() => {
    const url = new URL(window.location.href);
    url.searchParams.delete('safe-theme');
    window.location.href = url.toString();
  }, []);

  const handleResetFromSafeTheme = useCallback(() => {
    resetAppearance();
    toast.success(t('toast.appearanceReset'));
  }, [resetAppearance, t]);

  const statusState: StatusPillState = !daemonHealthy
    ? 'offline'
    : mihomoConnected
      ? 'live'
      : 'degraded';

  const statusLabel = !daemonHealthy
    ? t('topbar.status.offline')
    : mihomoConnected
      ? kernelStatus?.state === 'external'
        ? t('topbar.status.external')
        : t('topbar.status.live')
      : kernelStatus?.state === 'stopped'
        ? t('topbar.status.stopped')
        : t('topbar.status.degraded');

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
    if (lockedCount > 0) parts.push(t('nav.badge.lockedCount', { count: lockedCount }));
    if (divergedCount > 0) parts.push(t('nav.badge.divergedCount', { count: divergedCount }));
    if (errCount > 0) parts.push(t('nav.badge.errCount', { count: errCount }));
    return { hasIssue: parts.length > 0, title: parts.join(' · ') };
  }, [proxyGroups, t]);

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
  const pageTitle = t(ROUTE_TITLE_KEYS[location.pathname] ?? 'nav.home');
  const windowControls = useMemo<TopbarWindowControls | undefined>(() => {
    if (!nativeWindow.isNative) return undefined;
    return {
      maximized: nativeWindow.maximized,
      onMinimize: nativeWindow.minimize,
      onToggleMaximize: nativeWindow.toggleMaximize,
      onClose: nativeWindow.closeToTray,
      onDragMouseDown: handleDragMouseDown,
      onDragDoubleClick: handleDragDoubleClick,
    };
  }, [
    nativeWindow.isNative,
    nativeWindow.maximized,
    nativeWindow.minimize,
    nativeWindow.toggleMaximize,
    nativeWindow.closeToTray,
  ]);

  return (
    <div className="relative flex h-screen w-full overflow-hidden starline-ambient-mesh text-text">
      {nativeWindow.isNative && !nativeWindow.maximized && (
        <div className="pointer-events-none fixed inset-0 z-toast" aria-hidden="true">
          {RESIZE_HANDLES.map(({ edge, className }) => (
            <div
              key={edge}
              data-no-drag
              onMouseDown={(e) => {
                if (e.button === 0) {
                  e.preventDefault();
                  nativeWindow.startResize(edge);
                }
              }}
              className={`pointer-events-auto fixed ${className}`}
            />
          ))}
        </div>
      )}

      <Sidebar
        collapsed={sidebarCollapsed}
        onToggleCollapse={toggleSidebar}
        mobileOpen={mobileMenuOpen}
        onMobileOpenChange={setMobileMenuOpen}
        proMode={proMode}
        trafficRate={mihomoConnected ? trafficRate : null}
        onHeaderDragMouseDown={nativeWindow.isNative ? handleDragMouseDown : undefined}
        onHeaderDragDoubleClick={nativeWindow.isNative ? handleDragDoubleClick : undefined}
        badges={navBadges}
        badgeTitles={{
          '/diagnostics': t('nav.badge.probeRunning'),
          '/proxies': proxyBadgeSummary.title || t('nav.badge.proxyIssue'),
          '/profiles': t('nav.badge.profileIssue'),
          '/': t('nav.badge.offline'),
        }}
      />

      <div className="flex flex-1 flex-col min-w-0 min-h-0 overflow-hidden">
        <Topbar
          title={pageTitle}
          status={statusState}
          statusLabel={statusLabel}
          scrolled={topbarScrolled}
          windowControls={windowControls}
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

        <main
          ref={mainRef}
          onScroll={(e) => {
            const next = e.currentTarget.scrollTop > 8;
            setTopbarScrolled((prev) => (prev === next ? prev : next));
          }}
          className="flex flex-1 flex-col min-h-0 overflow-y-auto py-3.5 sm:py-4"
        >
          <PageShell className="flex flex-1 flex-col gap-4">
            {safeTheme && (
              <StatusBanner
                tone="info"
                icon={<ShieldCheck className="h-5 w-5" />}
                title={t('banner.safeTheme.title')}
                summary={t('banner.safeTheme.summary')}
                actions={
                  <div className="flex items-center gap-2">
                    <Button variant="secondary" size="xs" onClick={handleResetFromSafeTheme}>
                      {t('banner.safeTheme.reset')}
                    </Button>
                    <Button variant="primary" size="xs" onClick={handleExitSafeTheme}>
                      {t('banner.safeTheme.exit')}
                    </Button>
                  </div>
                }
              />
            )}

            {daemonOffline && (
              <StatusBanner
                tone="offline"
                icon={<WifiOff className="h-5 w-5" />}
                title={t('banner.offline.title')}
                summary={daemonOffline}
                actions={
                  <Button variant="danger" size="xs" onClick={handleRefresh}>
                    {t('banner.offline.retry')}
                  </Button>
                }
              />
            )}

            {!daemonOffline && sysProxyNeedsRecovery(sysProxy, mihomoConnected) && (
              <StatusBanner
                tone="warn"
                icon={<AlertTriangle className="h-5 w-5" />}
                title={t('banner.sysproxyResidue.title')}
                summary={t('banner.sysproxyResidue.summary')}
                actions={
                  <Button
                    variant="primary"
                    size="xs"
                    disabled={sysProxyPending}
                    onClick={() => void handleRecoverSysProxy()}
                  >
                    {t('banner.sysproxyResidue.action')}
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
                      onTakeoverSysProxy={() => handleToggleSysProxy(true)}
                      onStartKernel={handleStartKernel}
                      onStopKernel={handleStopKernel}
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
                      proxyGroups={proxyGroups}
                      onRefresh={handleRefresh}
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

            <footer className="mt-auto flex flex-wrap items-center justify-between gap-2 pb-1 pt-3 text-micro text-text-faint font-mono tabular-nums">
              <span>
                {t('footer.stats', {
                  version: health?.version ?? '—',
                  samples: health?.sample_count ?? 0,
                  uptime: formatUptime(health?.uptime_s),
                })}
              </span>
              <span>
                {lastSyncMs > 0
                  ? t('footer.synced', { time: formatTimeShort(new Date(lastSyncMs).toISOString()) })
                  : t('footer.waiting')}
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
        title={t('portConflict.title', { port: conflictPort ?? '' })}
        tone="warn"
        pending={switchPortPending}
        error={switchPortError}
        confirmLabel={t('portConflict.confirm')}
        description={
          <div className="space-y-2.5">
            <p>{t('portConflict.description')}</p>
            <label className="inline-flex items-center gap-2 text-xs text-text-2">
              <span>{t('portConflict.targetPort')}</span>
              <input
                type="number"
                min={1024}
                max={65535}
                value={suggestedPort}
                onChange={(e) => setSuggestedPort(e.target.value)}
                className="h-8 w-28 rounded-md border border-line bg-overlay/25 px-2.5 font-mono text-xs text-text tabular-nums"
              />
            </label>
          </div>
        }
        impact={t('portConflict.impact')}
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
        duration={4200}
        visibleToasts={3}
        gap={10}
        offset={{ bottom: 42, right: 18 }}
        closeButton
        toastOptions={{
          className: 'starline-toast',
          style: {
            background: 'var(--surface-glass-overlay)',
            border: '1px solid var(--glass-rim-border)',
            color: 'var(--text-primary)',
          },
        }}
      />
    </div>
  );
}

export default function App() {
  return (
    <I18nProvider>
      <Tooltip.Provider delayDuration={180}>
        <BrowserRouter>
          <WorkspaceShell />
        </BrowserRouter>
      </Tooltip.Provider>
    </I18nProvider>
  );
}
