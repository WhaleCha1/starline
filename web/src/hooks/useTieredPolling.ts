import { useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { EventStream, api, type DomainEvent, type EventStreamStatus } from '../api';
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

export type PollTier = 'fast' | 'medium' | 'slow';

export interface TrafficRateState {
  upBps: number;
  downBps: number;
  samples: Array<{ up: number; down: number }>;
}

const POLL_INTERVAL_MS: Record<PollTier, number> = {
  fast: 3_000,
  medium: 8_000,
  slow: 25_000,
};

const TRAFFIC_HISTORY_POINTS = 60;

const EVENT_DEBOUNCE_MS = 150;

const EVENT_TIER_MAP: Record<DomainEvent['type'], readonly PollTier[]> = {
  snapshot: ['fast', 'medium', 'slow'],
  kernel_state: ['fast', 'medium', 'slow'],
  routing_mode: ['medium', 'slow'],
  sysproxy_state: ['medium'],
  service_state: ['slow'],
  profile_changed: ['medium', 'slow'],
  config_reloaded: ['medium', 'slow'],
  proxy_switched: ['fast', 'medium'],
  recovery: ['fast', 'medium'],
  probe_finished: ['slow'],
  health: ['fast'],
};

const TIER_ORDER: readonly PollTier[] = ['fast', 'medium', 'slow'];

const SNAPSHOT_DEDUPE_WINDOW_MS = 1_500;

interface TierPollState {
  timer: number | null;
  inFlight: boolean;
  gen: number;
  ctrl: AbortController | null;
  lastFinishedAt: number;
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
 * Wave A 3-tier polling hook with per-tier in-flight guards, generation counters,
 * AbortController cancellation, recursive setTimeout scheduling, and
 * document.visibilityState pause + single-flight catchup on resume.
 */
export function useTieredPolling(): TieredPollingState {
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

  const refreshAllRef = useRef<((force: boolean) => void) | null>(null);

  useEffect(() => {
    let cancelled = false;
    const tiers: Record<PollTier, TierPollState> = {
      fast: { timer: null, inFlight: false, gen: 0, ctrl: null, lastFinishedAt: 0 },
      medium: { timer: null, inFlight: false, gen: 0, ctrl: null, lastFinishedAt: 0 },
      slow: { timer: null, inFlight: false, gen: 0, ctrl: null, lastFinishedAt: 0 },
    };

    const isHidden = () =>
      typeof document !== 'undefined' && document.visibilityState === 'hidden';

    const clearTimer = (tier: PollTier) => {
      const state = tiers[tier];
      if (state.timer !== null) {
        window.clearTimeout(state.timer);
        state.timer = null;
      }
    };

    const abortTier = (tier: PollTier) => {
      const state = tiers[tier];
      state.gen += 1;
      clearTimer(tier);
      if (state.ctrl) {
        state.ctrl.abort();
        state.ctrl = null;
      }
      state.inFlight = false;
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
          const nextSamples = [...(prev?.samples ?? []), { up: upBps, down: downBps }].slice(-TRAFFIC_HISTORY_POINTS);
          return { upBps, downBps, samples: nextSamples };
        });
        setDaemonOffline(null);
        setLastSyncMs(Date.now());
      } else {
        setDaemonOffline(errorMessage(hRes.reason));
      }

      if (aRes.status === 'fulfilled') {
        setActiveConns(aRes.value.connections ?? []);
        setActiveError(null);
        setLastActiveFetchMs(Date.now());
      } else {
        setActiveError(errorMessage(aRes.reason));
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
        setProxiesError(errorMessage(pRes.reason));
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

      if (prRes.status === 'fulfilled') {
        setProbes(prRes.value.probes ?? []);
        setProbesError(null);
      } else {
        setProbesError(errorMessage(prRes.reason));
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

    const eventDebounceTimers: Record<PollTier, number | null> = {
      fast: null,
      medium: null,
      slow: null,
    };

    const clearEventTimers = () => {
      for (const tier of TIER_ORDER) {
        if (eventDebounceTimers[tier] !== null) {
          window.clearTimeout(eventDebounceTimers[tier]!);
          eventDebounceTimers[tier] = null;
        }
      }
    };

    const scheduleTierRefresh = (tierList: readonly PollTier[], skipIfFresh = false) => {
      if (cancelled || isHidden()) return;
      const now = Date.now();
      for (const tier of tierList) {
        if (skipIfFresh) {
          const st = tiers[tier];
          if (st.inFlight || (st.lastFinishedAt > 0 && now - st.lastFinishedAt < SNAPSHOT_DEDUPE_WINDOW_MS)) {
            continue;
          }
        }
        if (eventDebounceTimers[tier] !== null) {
          window.clearTimeout(eventDebounceTimers[tier]!);
        }
        eventDebounceTimers[tier] = window.setTimeout(() => {
          eventDebounceTimers[tier] = null;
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
        clearEventTimers();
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
      document.removeEventListener('visibilitychange', onVisibilityChange);
      clearEventTimers();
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
    proxyGroups,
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
