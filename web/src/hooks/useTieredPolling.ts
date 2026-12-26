import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { EventStream, api, type DomainEvent, type EventStreamStatus } from '../api';
import { fetchResource, pollDemand, type PollDemand } from './pollDemand';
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
} from '../types';

export type PollTier = 'fast' | 'medium' | 'slow' | 'active' | 'proxies' | 'probes';

export interface TrafficRateState {
  upBps: number;
  downBps: number;
  samples: Array<{ up: number; down: number }>;
}

const POLL_INTERVAL_MS: Record<PollTier, number> = {
  fast: 3_000,
  medium: 8_000,
  slow: 25_000,
  active: 3_000,
  proxies: 8_000,
  probes: 25_000,
};

const TRAFFIC_HISTORY_POINTS = 60;
const EMPTY_GROUPS: ProxyGroup[] = [];

const EVENT_DEBOUNCE_MS = 150;

const TIER_ORDER: readonly PollTier[] = ['fast', 'medium', 'slow', 'active', 'proxies', 'probes'];

const EVENT_TIER_MAP: Record<DomainEvent['type'], readonly PollTier[]> = {
  snapshot: TIER_ORDER,
  kernel_state: TIER_ORDER,
  routing_mode: ['medium', 'slow', 'proxies'],
  sysproxy_state: ['medium'],
  service_state: ['slow'],
  profile_changed: ['medium', 'slow', 'proxies'],
  config_reloaded: ['medium', 'slow', 'proxies'],
  proxy_switched: ['fast', 'medium', 'active', 'proxies'],
  recovery: ['fast', 'medium', 'active', 'proxies'],
  probe_finished: ['fast', 'probes'],
  health: ['fast'],
};

const SNAPSHOT_DEDUPE_WINDOW_MS = 1_500;

interface TierPollState {
  timer: number | null;
  eventTimer: number | null;
  inFlight: boolean;
  gen: number;
  ctrl: AbortController | null;
  lastFinishedAt: number;
}

function newTier(): TierPollState {
  return { timer: null, eventTimer: null, inFlight: false, gen: 0, ctrl: null, lastFinishedAt: 0 };
}

export interface TieredPollingState {
  health: HealthResponse | null;
  trafficRate: TrafficRateState | null;
  daemonOffline: string | null;
  lastSyncMs: number;
  eventStreamStatus: EventStreamStatus;
  mode: ProxyMode;
  setMode: Dispatch<SetStateAction<ProxyMode>>;
  runtimeConfig: RuntimeConfigResponse | null;
  runtimeUi: RuntimeUIConfig | undefined;
  kernelStatus: KernelStatusResponse | null;
  serviceStatus: ServiceStatusResponse | null;
  serviceError: string | null;
  setServiceStatus: Dispatch<SetStateAction<ServiceStatusResponse | null>>;
  sysProxy: SysProxyStatusResponse | null;
  setSysProxy: Dispatch<SetStateAction<SysProxyStatusResponse | null>>;
  profiles: ProfileItem[];
  profilesLoaded: boolean;
  profilesLoading: boolean;
  profilesError: string | null;
  proxyGroups: ProxyGroup[];
  proxiesLoading: boolean;
  proxiesError: string | null;
  activeConns: ActiveConnection[];
  activeLoading: boolean;
  activeError: string | null;
  lastActiveFetchMs: number;
  probes: ProbeRecord[];
  probesLoading: boolean;
  probesError: string | null;
  refreshAll: (force?: boolean) => void;
}

function errorMessage(reason: unknown): string {
  return reason instanceof Error ? reason.message : String(reason);
}

/**
 * Poll common data at three cadences. Route-specific resources use independent
 * timers so changing tabs never restarts shared requests or the event stream.
 */
export function useTieredPolling(pathname: string, search: string): TieredPollingState {
  const [lastSyncMs, setLastSyncMs] = useState(0);
  const [eventStreamStatus, setEventStreamStatus] = useState<EventStreamStatus>('connecting');

  // Core shared slices polled quietly across routes
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [trafficRate, setTrafficRate] = useState<TrafficRateState | null>(null);
  const [daemonOffline, setDaemonOffline] = useState<string | null>(null);
  const [mode, setMode] = useState<ProxyMode>('rule');
  const [runtimeConfig, setRuntimeConfig] = useState<RuntimeConfigResponse | null>(null);
  const [runtimeUi, setRuntimeUi] = useState<RuntimeUIConfig | undefined>(undefined);

  // P2-A & P2-B slices
  const [kernelStatus, setKernelStatus] = useState<KernelStatusResponse | null>(null);
  const [serviceStatus, setServiceStatus] = useState<ServiceStatusResponse | null>(null);
  const [serviceError, setServiceError] = useState<string | null>(null);
  const [sysProxy, setSysProxy] = useState<SysProxyStatusResponse | null>(null);
  const [profiles, setProfiles] = useState<ProfileItem[]>([]);
  const [profilesLoaded, setProfilesLoaded] = useState(false);
  const [profilesLoading, setProfilesLoading] = useState(true);
  const [profilesError, setProfilesError] = useState<string | null>(null);

  const [proxySnapshot, setProxySnapshot] = useState<{ groups: ProxyGroup[]; compact: boolean } | null>(null);
  const [proxiesLoading, setProxiesLoading] = useState(true);
  const [proxiesError, setProxiesError] = useState<string | null>(null);

  const [activeConns, setActiveConns] = useState<ActiveConnection[]>([]);
  const [activeLoading, setActiveLoading] = useState(true);
  const [activeError, setActiveError] = useState<string | null>(null);
  const [lastActiveFetchMs, setLastActiveFetchMs] = useState(0);

  const [probes, setProbes] = useState<ProbeRecord[]>([]);
  const [probesLoading, setProbesLoading] = useState(true);
  const [probesError, setProbesError] = useState<string | null>(null);

  const refreshAllRef = useRef<((force: boolean) => void) | null>(null);
  const legacyProbeBadge = health !== null && typeof health.probe_running !== 'boolean';
  const demand = useMemo(() => pollDemand(pathname, search, legacyProbeBadge), [pathname, search, legacyProbeBadge]);
  const demandRef = useRef(demand);
  const onDemandChange = useRef<((previous: PollDemand, next: PollDemand) => void) | null>(null);

  useLayoutEffect(() => {
    const previous = demandRef.current;
    demandRef.current = demand;
    onDemandChange.current?.(previous, demand);
  }, [demand]);

  useEffect(() => {
    let cancelled = false;
    const tiers: Record<PollTier, TierPollState> = {
      fast: newTier(), medium: newTier(), slow: newTier(),
      active: newTier(), proxies: newTier(), probes: newTier(),
    };

    const enabled = (tier: PollTier) =>
      (tier !== 'active' && tier !== 'probes') || demandRef.current[tier];

    const isHidden = () =>
      typeof document !== 'undefined' && document.visibilityState === 'hidden';

    const clearTimers = (tier: PollTier) => {
      const state = tiers[tier];
      if (state.timer !== null) {
        window.clearTimeout(state.timer);
        state.timer = null;
      }
      if (state.eventTimer !== null) {
        window.clearTimeout(state.eventTimer);
        state.eventTimer = null;
      }
    };

    const abortTier = (tier: PollTier) => {
      const state = tiers[tier];
      state.gen += 1;
      clearTimers(tier);
      if (state.ctrl) {
        state.ctrl.abort();
        state.ctrl = null;
      }
      state.inFlight = false;
    };

    const scheduleNext = (tier: PollTier) => {
      if (cancelled || isHidden() || !enabled(tier)) return;
      tiers[tier].timer = window.setTimeout(() => void runTier(tier), POLL_INTERVAL_MS[tier]);
    };

    const fetchFast = (signal: AbortSignal) =>
      fetchResource(signal, api.health(signal), (value) => {
        setHealth(value);
        const upBps = Number.isFinite(value.current_up_bps)
          ? Math.max(0, Number(value.current_up_bps))
          : 0;
        const downBps = Number.isFinite(value.current_down_bps)
          ? Math.max(0, Number(value.current_down_bps))
          : 0;
        setTrafficRate((prev) => {
          const nextSamples = [...(prev?.samples ?? []), { up: upBps, down: downBps }].slice(-TRAFFIC_HISTORY_POINTS);
          return { upBps, downBps, samples: nextSamples };
        });
        setLastSyncMs(Date.now());
      }, setDaemonOffline);

    const fetchMedium = async (signal: AbortSignal, myGen: number) => {
      const [kRes, spRes] = await Promise.allSettled([
        api.kernelStatus(signal),
        api.sysProxy(signal),
      ]);
      if (cancelled || myGen !== tiers.medium.gen) return;

      if (kRes.status === 'fulfilled') {
        setKernelStatus(kRes.value);
      }

      if (spRes.status === 'fulfilled') {
        setSysProxy(spRes.value);
      }
    };

    const fetchSlow = async (signal: AbortSignal, myGen: number) => {
      const [rRes, pfRes, svcRes] = await Promise.allSettled([
        api.runtimeConfig(signal),
        api.profiles(signal),
        api.serviceStatus(signal),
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
        setProfilesError(errorMessage(pfRes.reason));
      }
      setProfilesLoading(false);

      if (svcRes.status === 'fulfilled') {
        setServiceStatus(svcRes.value);
        setServiceError(null);
      } else {
        // A failed poll invalidates all capability flags, including one-click install.
        setServiceStatus(null);
        setServiceError(errorMessage(svcRes.reason));
      }
    };

    const runTier = async (tier: PollTier, force = false) => {
      if (cancelled || isHidden() || !enabled(tier)) return;
      const state = tiers[tier];
      if (state.inFlight && !force) return;
      if (state.ctrl) {
        state.ctrl.abort();
      }
      clearTimers(tier);
      const myGen = ++state.gen;
      const ctrl = new AbortController();
      state.ctrl = ctrl;
      state.inFlight = true;

      try {
        if (tier === 'fast') {
          await fetchFast(ctrl.signal);
        } else if (tier === 'medium') {
          await fetchMedium(ctrl.signal, myGen);
        } else if (tier === 'slow') {
          await fetchSlow(ctrl.signal, myGen);
        } else if (tier === 'active') {
          await fetchResource(ctrl.signal, api.active(ctrl.signal), (value) => {
            setActiveConns(value.connections ?? []);
            setLastActiveFetchMs(Date.now());
          }, setActiveError, setActiveLoading);
        } else if (tier === 'probes') {
          await fetchResource(ctrl.signal, api.probes(ctrl.signal), (value) => {
            setProbes(value.probes ?? []);
          }, setProbesError, setProbesLoading);
        } else {
          const { compact } = demandRef.current;
          await fetchResource(ctrl.signal, api.proxies(ctrl.signal, compact), (value) => {
            setProxySnapshot({ groups: value.groups ?? [], compact });
          }, setProxiesError, setProxiesLoading);
        }
      } finally {
        if (myGen === state.gen) {
          state.inFlight = false;
          state.ctrl = null;
          state.lastFinishedAt = Date.now();
          scheduleNext(tier);
        }
      }
    };

    const runAll = (force: boolean) => {
      for (const tier of TIER_ORDER) {
        void runTier(tier, force);
      }
    };

    refreshAllRef.current = runAll;

    onDemandChange.current = (previous, next) => {
      if (previous.active !== next.active) {
        abortTier('active');
        setActiveConns([]);
        setActiveError(null);
        setLastActiveFetchMs(0);
        setActiveLoading(true);
        if (next.active) void runTier('active');
      }
      if (previous.probes !== next.probes) {
        abortTier('probes');
        setProbes([]);
        setProbesError(null);
        setProbesLoading(true);
        if (next.probes) void runTier('probes');
      }
      // A detailed result also serves compact consumers until the next normal tick.
      if (previous.compact && !next.compact) {
        abortTier('proxies');
        setProxiesLoading(true);
        setProxiesError(null);
        void runTier('proxies');
      }
    };

    const scheduleTierRefresh = (tierList: readonly PollTier[], skipIfFresh = false) => {
      if (cancelled || isHidden()) return;
      const now = Date.now();
      for (const tier of tierList) {
        if (!enabled(tier)) continue;
        const st = tiers[tier];
        if (skipIfFresh) {
          if (st.inFlight || (st.lastFinishedAt > 0 && now - st.lastFinishedAt < SNAPSHOT_DEDUPE_WINDOW_MS)) {
            continue;
          }
        }
        if (st.eventTimer !== null) {
          window.clearTimeout(st.eventTimer);
        }
        st.eventTimer = window.setTimeout(() => {
          st.eventTimer = null;
          if (!cancelled && !isHidden()) {
            void runTier(tier, false);
          }
        }, EVENT_DEBOUNCE_MS);
      }
    };

    const eventStream = new EventStream({
      onStatus: (status) => {
        if (!cancelled) setEventStreamStatus(status);
      },
      onEvent: (ev) => {
        const mapped = EVENT_TIER_MAP[ev.type];
        if (mapped) {
          scheduleTierRefresh(mapped, ev.type === 'snapshot');
        }
      },
      onDropped: () => {
        scheduleTierRefresh(TIER_ORDER, false);
      },
    });

    const onVisibilityChange = () => {
      if (cancelled) return;
      if (isHidden()) {
        eventStream.close();
        for (const tier of TIER_ORDER) {
          abortTier(tier);
        }
      } else {
        // Single-flight catchup refresh + resume live SSE stream on return to foreground
        runAll(false);
        eventStream.start();
      }
    };

    document.addEventListener('visibilitychange', onVisibilityChange);
    runAll(false);
    if (!isHidden()) {
      eventStream.start();
    }

    return () => {
      cancelled = true;
      refreshAllRef.current = null;
      onDemandChange.current = null;
      document.removeEventListener('visibilitychange', onVisibilityChange);
      eventStream.close();
      for (const tier of TIER_ORDER) {
        abortTier(tier);
      }
    };
  }, []);

  const refreshAll = useCallback((force = true) => {
    refreshAllRef.current?.(force);
  }, []);

  return {
    health,
    trafficRate,
    daemonOffline,
    lastSyncMs,
    eventStreamStatus,
    mode,
    setMode,
    runtimeConfig,
    runtimeUi,
    kernelStatus,
    serviceStatus,
    serviceError,
    setServiceStatus,
    sysProxy,
    setSysProxy,
    profiles,
    profilesLoaded,
    profilesLoading,
    profilesError,
    proxyGroups: !demand.compact && proxySnapshot?.compact ? EMPTY_GROUPS : proxySnapshot?.groups ?? EMPTY_GROUPS,
    proxiesLoading,
    proxiesError,
    activeConns,
    activeLoading,
    activeError,
    lastActiveFetchMs,
    probes,
    probesLoading,
    probesError,
    refreshAll,
  };
}
