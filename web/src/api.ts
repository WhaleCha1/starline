export * from './types';

import type {
  ActiveResponse,
  AssetsStatusResponse,
  AssetsSyncResponse,
  CloseConnectionsRequest,
  CloseConnectionsResponse,
  ConfigCheckResult,
  ConfigPublishRequest,
  ConfigPublishResult,
  CreateProfileRequest,
  DelayTestRequest,
  DelayTestResponse,
  DetectClashResponse,
  DetectionSettingsResponse,
  DiagScope,
  HealthResponse,
  HistogramResponse,
  ImportClashRequest,
  ImportClashResponse,
  KernelActionResponse,
  KernelStatusResponse,
  KernelUpgradeRequest,
  KernelUpgradeResponse,
  LogEnvelope,
  LogLevel,
  LogsResponse,
  OverviewResponse,
  ProbesResponse,
  ProfileActivateResult,
  ProfileDiscoverResponse,
  ProfileItem,
  ProfileOverride,
  ProfileOverrideSaveResult,
  ProfileRefreshResult,
  ProfilesListResponse,
  ProxiesResponse,
  QuickProbePreset,
  QuickProbeResponse,
  ReliabilityResponse,
  RollbackResponse,
  RoutingResponse,
  RuleMatchResult,
  RulesResponse,
  RuntimeConfigResponse,
  ServiceStatusResponse,
  SessionResponse,
  SessionsResponse,
  SetLogLevelRequest,
  SetLogLevelResponse,
  SetModeRequest,
  SetModeResponse,
  StartProbeRequest,
  StartProbeResponse,
  SwitchProxyRequest,
  SwitchProxyResponse,
  SysProxyActionRequest,
  SysProxyStatusResponse,
  SystemCleanupResponse,
  TimeWindow,
  TimelineResponse,
  TunToggleRequest,
  TunToggleResponse,
  UnpinProxyResponse,
  UpdateDetectionRequest,
  UpdateProfileOverrideRequest,
  UpdateProfileRequest,
  UwpExemptRequest,
  UwpExemptResponse,
} from './types';

export class ApiError extends Error {
  status: number;
  payload?: unknown;
  constructor(message: string, status: number, payload?: unknown) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.payload = payload;
  }
}

export function extractPortInUse(err: unknown): number | null {
  if (!(err instanceof ApiError)) return null;
  if (err.status !== 409) return null;
  const p = err.payload as { code?: string; port?: number } | undefined;
  if (p && (p.code === 'port_in_use' || typeof p.port === 'number') && typeof p.port === 'number') {
    return p.port;
  }
  return null;
}

let cachedCsrfToken: string | null = null;
let inflightSessionPromise: Promise<string> | null = null;

async function fetchSessionToken(forceRefresh = false): Promise<string> {
  if (cachedCsrfToken && !forceRefresh) {
    return cachedCsrfToken;
  }
  if (inflightSessionPromise && !forceRefresh) {
    return inflightSessionPromise;
  }
  inflightSessionPromise = (async () => {
    const res = await fetch('/api/session', {
      method: 'GET',
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
    });
    if (!res.ok) {
      if (res.status === 401) {
        throw new ApiError(
          '未授权 (401)：会话已失效或缺少访问凭据，请从 Starline 桌面工作台重新打开页面',
          res.status,
        );
      }
      throw new ApiError(`无法获取会话令牌 (${res.status})`, res.status);
    }
    const data = (await res.json()) as SessionResponse;
    if (!data?.csrf_token) {
      throw new ApiError('会话令牌为空', 500);
    }
    cachedCsrfToken = data.csrf_token;
    return cachedCsrfToken;
  })().finally(() => {
    inflightSessionPromise = null;
  });
  return inflightSessionPromise;
}

export function resetCsrfToken(): void {
  cachedCsrfToken = null;
}

const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

async function fetchJson<T>(
  url: string,
  init?: RequestInit,
  _retriedCsrf = false,
): Promise<T> {
  const method = (init?.method ?? 'GET').toUpperCase();
  const isMutating = MUTATING_METHODS.has(method);

  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(init?.headers as Record<string, string> | undefined),
  };

  if (isMutating) {
    headers['Content-Type'] = headers['Content-Type'] ?? 'application/json';
    const token = await fetchSessionToken(false);
    headers['X-Starline-CSRF'] = token;
  } else if (init?.body) {
    headers['Content-Type'] = headers['Content-Type'] ?? 'application/json';
  }

  const res = await fetch(url, {
    ...init,
    method,
    credentials: 'same-origin',
    headers,
  });

  if (res.status === 403 && isMutating && !_retriedCsrf) {
    // Token may have rotated after daemon restart; refresh once and retry.
    cachedCsrfToken = null;
    await fetchSessionToken(true);
    return fetchJson<T>(url, init, true);
  }

  if (!res.ok) {
    if (res.status === 401) {
      cachedCsrfToken = null;
    }
    let detail =
      res.status === 401
        ? '未授权 (401)：会话已失效或缺少访问凭据，请从 Starline 桌面工作台重新打开页面'
        : `${res.status} ${res.statusText}`;
    let payload: unknown;
    try {
      const body = await res.json();
      payload = body;
      if (res.status !== 401) {
        if (body && typeof body.error === 'string' && body.error) {
          detail = body.error;
        } else if (body && typeof body.message === 'string' && body.message) {
          detail = body.message;
        }
      }
    } catch {
      // ignore non-JSON error body
    }
    throw new ApiError(detail, res.status, payload);
  }

  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}

function buildQuery(
  params: Record<string, string | number | boolean | undefined | null>,
): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue;
    q.set(k, String(v));
  }
  const str = q.toString();
  return str ? `?${str}` : '';
}

export const api = {
  /* Session */
  session: () => fetchSessionToken(true),

  /* Existing Read Endpoints */
  health: (signal?: AbortSignal) => fetchJson<HealthResponse>('/api/health', { signal }),
  overview: (window: TimeWindow, signal?: AbortSignal) =>
    fetchJson<OverviewResponse>(`/api/overview${buildQuery({ window })}`, { signal }),
  active: (signal?: AbortSignal) => fetchJson<ActiveResponse>('/api/active', { signal }),
  sessions: (
    params: {
      window: TimeWindow;
      host?: string;
      chain?: string;
      cliff_only?: boolean;
      scope?: DiagScope;
      limit?: number;
    },
    signal?: AbortSignal,
  ) =>
    fetchJson<SessionsResponse>(
      `/api/sessions${buildQuery({
        window: params.window,
        host: params.host,
        chain: params.chain,
        cliff_only: params.cliff_only ? '1' : '0',
        scope: params.scope,
        limit: params.limit ?? 200,
      })}`,
      { signal },
    ),
  histogram: (
    params: { window: TimeWindow; host?: string; scope?: DiagScope },
    signal?: AbortSignal,
  ) =>
    fetchJson<HistogramResponse>(
      `/api/histogram${buildQuery({
        window: params.window,
        host: params.host,
        scope: params.scope,
      })}`,
      { signal },
    ),
  timeline: (
    params: {
      window: TimeWindow;
      host?: string;
      scope?: DiagScope;
      limit?: number;
      process?: string;
      min_s?: number;
      max_s?: number | null;
    },
    signal?: AbortSignal,
  ) =>
    fetchJson<TimelineResponse>(
      `/api/timeline${buildQuery({
        window: params.window,
        host: params.host,
        scope: params.scope,
        limit: params.limit ?? 200,
        process: params.process,
        min_s: params.min_s,
        max_s: params.max_s === null ? undefined : params.max_s,
      })}`,
      { signal },
    ),
  reliability: (window: TimeWindow, signal?: AbortSignal, scope?: DiagScope) =>
    fetchJson<ReliabilityResponse>(
      `/api/reliability${buildQuery({ window, scope })}`,
      { signal },
    ),
  proxies: (signal?: AbortSignal) => fetchJson<ProxiesResponse>('/api/proxies', { signal }),
  probes: (signal?: AbortSignal) => fetchJson<ProbesResponse>('/api/probes', { signal }),
  startProbe: (body: StartProbeRequest) =>
    fetchJson<StartProbeResponse>('/api/probe/idle', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  quickProbe: (presets?: QuickProbePreset[]) =>
    fetchJson<QuickProbeResponse>('/api/probe/quick', {
      method: 'POST',
      body: JSON.stringify(presets && presets.length > 0 ? { presets } : {}),
    }),

  /* Phase 1 Routing Flow */
  routing: (
    params: {
      group?: string;
      conn_id?: string;
      window?: TimeWindow;
      date?: string;
    },
    signal?: AbortSignal,
  ) => fetchJson<RoutingResponse>(`/api/routing${buildQuery(params)}`, { signal }),

  /* Phase 1 Proxy Controls */
  switchProxy: (group: string, body: SwitchProxyRequest) =>
    fetchJson<SwitchProxyResponse>(`/api/proxies/${encodeURIComponent(group)}`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  unpinProxy: (group: string) =>
    fetchJson<UnpinProxyResponse>(`/api/proxies/${encodeURIComponent(group)}/fixed`, {
      method: 'DELETE',
    }),
  testDelay: (body: DelayTestRequest) =>
    fetchJson<DelayTestResponse>('/api/proxies/delay', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Phase 1 Connection Controls */
  closeConnection: (id: string) =>
    fetchJson<{ ok?: boolean; id?: string }>(`/api/connections/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  closeConnections: (body: CloseConnectionsRequest) =>
    fetchJson<CloseConnectionsResponse>('/api/connections/close', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Phase 1 Runtime & Mode */
  runtimeConfig: (signal?: AbortSignal) =>
    fetchJson<RuntimeConfigResponse>('/api/config/runtime', { signal }),
  profileDiscover: (signal?: AbortSignal) =>
    fetchJson<ProfileDiscoverResponse>('/api/profile/discover', { signal }),
  setMode: (body: SetModeRequest) =>
    fetchJson<SetModeResponse>('/api/mode', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* Phase 1 Rules & Simulator */
  rules: (params?: { group?: string; type?: string }, signal?: AbortSignal) =>
    fetchJson<RulesResponse>(`/api/rules${buildQuery(params ?? {})}`, { signal }),
  matchRule: (
    params: { target: string; port?: number | string; network?: string },
    signal?: AbortSignal,
  ) => fetchJson<RuleMatchResult>(`/api/rules/match${buildQuery(params)}`, { signal }),

  /* Phase 1 Logs */
  logs: (
    params?: {
      source?: string;
      level?: LogLevel;
      q?: string;
      conn_id?: string;
      group?: string;
      since_id?: number;
      limit?: number;
    },
    signal?: AbortSignal,
  ) => fetchJson<LogsResponse>(`/api/logs${buildQuery(params ?? {})}`, { signal }),
  setLogLevel: (body: SetLogLevelRequest) =>
    fetchJson<SetLogLevelResponse>('/api/system/log-level', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* Phase 1 System Cleanup */
  cleanupSystem: () =>
    fetchJson<SystemCleanupResponse>('/api/system/cleanup', {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /* Detection Settings */
  detectionSettings: (signal?: AbortSignal) =>
    fetchJson<DetectionSettingsResponse>('/api/settings/detection', { signal }),
  updateDetectionSettings: (body: UpdateDetectionRequest) =>
    fetchJson<DetectionSettingsResponse>('/api/settings/detection', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  resetDetectionSettings: () =>
    fetchJson<DetectionSettingsResponse>('/api/settings/detection', {
      method: 'DELETE',
    }),

  /* Phase 1 Config Check & Publish */
  checkConfig: () =>
    fetchJson<ConfigCheckResult>('/api/config/check', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  publishConfig: (body: ConfigPublishRequest) =>
    fetchJson<ConfigPublishResult>('/api/config/publish', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* P2-A Profiles & Declarative Overrides */
  profiles: (signal?: AbortSignal) =>
    fetchJson<ProfilesListResponse>('/api/profiles', { signal }),
  profile: (id: string, signal?: AbortSignal) =>
    fetchJson<ProfileItem>(`/api/profiles/${encodeURIComponent(id)}`, { signal }),
  createProfile: (body: CreateProfileRequest) =>
    fetchJson<ProfileItem>('/api/profiles', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateProfile: (id: string, body: UpdateProfileRequest) =>
    fetchJson<ProfileItem>(`/api/profiles/${encodeURIComponent(id)}`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  deleteProfile: (id: string) =>
    fetchJson<{ ok: boolean }>(`/api/profiles/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  activateProfile: (id: string) =>
    fetchJson<ProfileActivateResult>(`/api/profiles/${encodeURIComponent(id)}/activate`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  refreshProfile: (id: string) =>
    fetchJson<ProfileRefreshResult>(`/api/profiles/${encodeURIComponent(id)}/refresh`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  detectClashPaths: (signal?: AbortSignal) =>
    fetchJson<DetectClashResponse>('/api/profiles/detect-clash', { signal }),
  importClashProfile: (body: ImportClashRequest) =>
    fetchJson<ImportClashResponse>('/api/profiles/import-clash', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  profileOverrides: (id: string, signal?: AbortSignal) =>
    fetchJson<ProfileOverride>(`/api/profiles/${encodeURIComponent(id)}/overrides`, { signal }),
  updateProfileOverrides: (id: string, body: UpdateProfileOverrideRequest) =>
    fetchJson<ProfileOverrideSaveResult>(`/api/profiles/${encodeURIComponent(id)}/overrides`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* P2-A Kernel Lifecycle & Port Control */
  kernelStatus: (signal?: AbortSignal) =>
    fetchJson<KernelStatusResponse>('/api/kernel/status', { signal }),
  kernelStart: () =>
    fetchJson<KernelActionResponse>('/api/kernel/start', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  kernelStop: () =>
    fetchJson<KernelActionResponse>('/api/kernel/stop', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  kernelRestart: () =>
    fetchJson<KernelActionResponse>('/api/kernel/restart', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  kernelReload: () =>
    fetchJson<KernelActionResponse>('/api/kernel/reload', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  kernelSwitchPort: (port: number) =>
    fetchJson<KernelActionResponse>('/api/kernel/switch-port', {
      method: 'POST',
      body: JSON.stringify({ port, confirm: true }),
    }),

  /* P2-A System Proxy */
  sysProxy: (signal?: AbortSignal) =>
    fetchJson<SysProxyStatusResponse>('/api/sysproxy', { signal }),
  setSysProxy: (body: SysProxyActionRequest) =>
    fetchJson<SysProxyStatusResponse>('/api/sysproxy', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* P2-A Rollback & Assets */
  rollbackConfig: () =>
    fetchJson<RollbackResponse>('/api/rollback', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  assetsStatus: (signal?: AbortSignal) =>
    fetchJson<AssetsStatusResponse>('/api/assets/status', { signal }),
  syncAssets: () =>
    fetchJson<AssetsSyncResponse>('/api/assets/sync', {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /* P2-B Privileged Service, TUN, Signed Upgrade & UWP Loopback */
  serviceStatus: (signal?: AbortSignal) =>
    fetchJson<ServiceStatusResponse>('/api/service/status', { signal }),
  setTun: (body: TunToggleRequest) =>
    fetchJson<TunToggleResponse>('/api/tun', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  upgradeKernel: (body: KernelUpgradeRequest) =>
    fetchJson<KernelUpgradeResponse>('/api/kernel/upgrade', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  uwpExempt: (body: UwpExemptRequest = {}) =>
    fetchJson<UwpExemptResponse>('/api/uwp/exempt', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* P2-A Redacted Diagnostic Bundle Export */
  exportDiagBundle: async (): Promise<{ blob: Blob; filename: string }> => {
    const token = await fetchSessionToken(false);
    const res = await fetch('/api/diag/export', {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        'X-Starline-CSRF': token,
      },
      body: JSON.stringify({}),
    });
    if (!res.ok) {
      let detail = `导出诊断包失败 (${res.status})`;
      try {
        const body = await res.json();
        if (body?.error) detail = body.error;
      } catch {
        // ignore non-json error body
      }
      throw new ApiError(detail, res.status);
    }
    const cd = res.headers.get('Content-Disposition') ?? '';
    const match = cd.match(/filename="?([^";]+)"?/i);
    const filename = match?.[1] || `starline-diag-${new Date().toISOString().slice(0, 10)}.zip`;
    const blob = await res.blob();
    return { blob, filename };
  },
};

/* --------------------------------------------------------------------------
   SSE LogStream Client (with exponential backoff reconnect)
   -------------------------------------------------------------------------- */

export type LogStreamStatus = 'connecting' | 'open' | 'reconnecting' | 'closed';

export interface LogStreamOptions {
  source?: string;
  level?: LogLevel;
  q?: string;
  conn_id?: string;
  group?: string;
  since_id?: number;
  onEntry: (entry: LogEnvelope) => void;
  onStatus?: (status: LogStreamStatus) => void;
  onDropped?: (droppedCount: number) => void;
  onError?: (err: Event) => void;
}

export class LogStream {
  private opts: LogStreamOptions;
  private es: EventSource | null = null;
  private closed = false;
  private attempt = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private lastId: number | undefined;

  constructor(opts: LogStreamOptions) {
    this.opts = opts;
    this.lastId = opts.since_id;
  }

  start(): void {
    this.closed = false;
    this.connect(false);
  }

  close(): void {
    this.closed = true;
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.opts.onStatus?.('closed');
  }

  private connect(isRetry: boolean): void {
    if (this.closed) return;
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.opts.onStatus?.(isRetry ? 'reconnecting' : 'connecting');

    const query = buildQuery({
      source: this.opts.source,
      level: this.opts.level,
      q: this.opts.q,
      conn_id: this.opts.conn_id,
      group: this.opts.group,
      since_id: this.lastId,
    });

    const es = new EventSource(`/api/logs/stream${query}`, { withCredentials: true });
    this.es = es;

    es.onopen = () => {
      this.attempt = 0;
      this.opts.onStatus?.('open');
    };

    const handleMessage = (ev: MessageEvent<string>) => {
      if (!ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as LogEnvelope & { dropped_count?: number };
        if (typeof parsed.dropped_count === 'number' && parsed.dropped_count > 0) {
          this.opts.onDropped?.(parsed.dropped_count);
        }
        if (typeof parsed.id === 'number') {
          this.lastId = parsed.id;
        }
        if (parsed.message !== undefined && parsed.level !== undefined) {
          this.opts.onEntry(parsed);
        }
      } catch {
        // ignore malformed keepalive/event frames
      }
    };

    es.onmessage = handleMessage;
    es.addEventListener('log', handleMessage as EventListener);

    es.onerror = (ev) => {
      this.opts.onError?.(ev);
      if (this.closed) return;
      es.close();
      this.es = null;
      this.scheduleReconnect();
    };
  }

  private scheduleReconnect(): void {
    if (this.closed) return;
    this.opts.onStatus?.('reconnecting');
    const base = Math.min(15_000, 1000 * Math.pow(1.8, this.attempt));
    const jitter = Math.random() * 400;
    this.attempt += 1;
    this.timer = setTimeout(() => {
      this.timer = null;
      this.connect(true);
    }, base + jitter);
  }
}
