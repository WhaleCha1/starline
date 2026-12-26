import type { LogEnvelope, LogLevel, SessionResponse } from '../types';

export class ApiError extends Error {
  status: number;
  code?: string;
  payload?: unknown;
  constructor(message: string, status: number, payload?: unknown, code?: string) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.payload = payload;
    const inferredCode =
      code ??
      (payload && typeof payload === 'object' && 'code' in payload && typeof (payload as { code?: unknown }).code === 'string'
        ? (payload as { code: string }).code
        : undefined);
    if (inferredCode) {
      this.code = inferredCode;
    }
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

const UNAUTHORIZED_MSG =
  '未授权 (401)：会话已失效或缺少访问凭据，请从 Starline 桌面工作台重新打开页面';

let cachedCsrfToken: string | null = null;
let csrfGeneration = 0;
let inflightSessionPromise: Promise<string> | null = null;
let inflightSessionGen = -1;

function createAbortError(signal?: AbortSignal | null): Error {
  if (signal?.reason instanceof Error) {
    return signal.reason;
  }
  const err = new Error('The operation was aborted.');
  err.name = 'AbortError';
  return err;
}

function waitWithAbort<T>(promise: Promise<T>, signal?: AbortSignal | null): Promise<T> {
  if (!signal) return promise;
  if (signal.aborted) {
    return Promise.reject(createAbortError(signal));
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => {
      reject(createAbortError(signal));
    };
    signal.addEventListener('abort', onAbort, { once: true });
    promise.then(
      (value) => {
        signal.removeEventListener('abort', onAbort);
        resolve(value);
      },
      (err) => {
        signal.removeEventListener('abort', onAbort);
        reject(err);
      },
    );
  });
}

function startSessionTokenRequest(): Promise<string> {
  const myGen = ++csrfGeneration;
  inflightSessionGen = myGen;
  const req = (async () => {
    const res = await fetch('/api/session', {
      method: 'GET',
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
    });
    if (!res.ok) {
      if (res.status === 401) {
        if (myGen === csrfGeneration) {
          cachedCsrfToken = null;
        }
        throw new ApiError(UNAUTHORIZED_MSG, res.status);
      }
      throw new ApiError(`无法获取会话令牌 (${res.status})`, res.status);
    }
    const data = (await res.json()) as SessionResponse;
    if (!data?.csrf_token) {
      throw new ApiError('会话令牌为空', 500);
    }
    if (myGen === csrfGeneration) {
      cachedCsrfToken = data.csrf_token;
    }
    return data.csrf_token;
  })().finally(() => {
    if (inflightSessionGen === myGen) {
      inflightSessionPromise = null;
    }
  });
  inflightSessionPromise = req;
  return req;
}

export async function fetchSessionToken(forceRefresh = false): Promise<string> {
  if (cachedCsrfToken && !forceRefresh) {
    return cachedCsrfToken;
  }
  if (inflightSessionPromise && !forceRefresh) {
    return inflightSessionPromise;
  }
  if (forceRefresh) {
    cachedCsrfToken = null;
  }
  return startSessionTokenRequest();
}

async function refreshCsrfAfter403(
  staleToken: string | undefined,
  signal?: AbortSignal | null,
): Promise<string> {
  if (signal?.aborted) {
    throw createAbortError(signal);
  }
  // Reuse token if another concurrent 403 already refreshed it.
  if (cachedCsrfToken && cachedCsrfToken !== staleToken) {
    return cachedCsrfToken;
  }
  // Coalesce concurrent 403 refreshes onto one in-flight /api/session call.
  const promise =
    inflightSessionPromise ??
    (() => {
      cachedCsrfToken = null;
      return startSessionTokenRequest();
    })();
  return waitWithAbort(promise, signal);
}

export function resetCsrfToken(): void {
  csrfGeneration += 1;
  cachedCsrfToken = null;
  inflightSessionPromise = null;
  inflightSessionGen = -1;
}

const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

export async function extractApiError(
  res: Response,
  fallbackDetail?: string,
): Promise<ApiError> {
  if (res.status === 401) {
    resetCsrfToken();
  }
  let detail =
    res.status === 401
      ? UNAUTHORIZED_MSG
      : fallbackDetail || `${res.status} ${res.statusText}`;
  let payload: unknown;
  let code: string | undefined;
  try {
    const body = await res.json();
    payload = body;
    if (body && typeof body === 'object') {
      const rec = body as Record<string, unknown>;
      if (typeof rec.code === 'string' && rec.code) {
        code = rec.code;
      }
      if (res.status !== 401) {
        if (typeof rec.error === 'string' && rec.error) {
          detail = rec.error;
        } else if (typeof rec.message === 'string' && rec.message) {
          detail = rec.message;
        } else if (typeof rec.error_summary === 'string' && rec.error_summary) {
          detail = rec.error_summary;
        } else if (typeof rec.reload_error === 'string' && rec.reload_error) {
          detail = rec.reload_error;
        }
      }
    }
  } catch {
    // ignore non-JSON error body
  }
  return new ApiError(detail, res.status, payload, code);
}

export async function fetchWithCsrf(
  url: string,
  init?: RequestInit,
  _retriedCsrf = false,
): Promise<Response> {
  const method = (init?.method ?? 'GET').toUpperCase();
  const isMutating = MUTATING_METHODS.has(method);

  const headers = new Headers(init?.headers);
  if (!headers.has('Accept')) {
    headers.set('Accept', 'application/json');
  }

  let tokenUsed: string | undefined;
  if (isMutating) {
    if (!headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    tokenUsed = await waitWithAbort(fetchSessionToken(false), init?.signal);
    headers.set('X-Starline-CSRF', tokenUsed);
  } else if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const res = await fetch(url, {
    ...init,
    method,
    credentials: 'same-origin',
    headers,
  });

  if (res.status === 403 && isMutating && !_retriedCsrf) {
    if (init?.signal?.aborted) {
      throw createAbortError(init.signal);
    }
    // Token may have rotated after daemon restart; coalesce refresh once and retry.
    await refreshCsrfAfter403(tokenUsed, init?.signal);
    if (init?.signal?.aborted) {
      throw createAbortError(init.signal);
    }
    return fetchWithCsrf(url, init, true);
  }

  if (res.status === 401) {
    resetCsrfToken();
  }

  return res;
}

export interface FetchMetaResult<T> {
  data: T;
  etag?: string;
  headers: Headers;
}

export async function fetchJsonWithMeta<T>(
  url: string,
  init?: RequestInit,
): Promise<FetchMetaResult<T>> {
  const res = await fetchWithCsrf(url, init);
  if (!res.ok) {
    throw await extractApiError(res);
  }
  const etag = res.headers.get('ETag') ?? undefined;
  if (res.status === 204) {
    return { data: undefined as T, etag, headers: res.headers };
  }
  return { data: (await res.json()) as T, etag, headers: res.headers };
}

export async function fetchJson<T>(
  url: string,
  init?: RequestInit,
): Promise<T> {
  return (await fetchJsonWithMeta<T>(url, init)).data;
}

export function buildQuery(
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

/* --------------------------------------------------------------------------
   Shared SSE Dropped-Frame & Status Probe Helpers
   -------------------------------------------------------------------------- */

interface SSEDroppedPayload {
  dropped_count?: number;
  dropped?: number;
  count?: number;
  reason?: string;
  last_id?: number;
  since_id?: number;
}

function isValidEventId(val: unknown): val is number {
  return typeof val === 'number' && Number.isFinite(val) && val >= 0;
}

function parseEventId(rawLastEventId: string | undefined, payloadId: unknown): number | undefined {
  if (isValidEventId(payloadId)) return payloadId;
  if (rawLastEventId) {
    const parsed = Number(rawLastEventId);
    if (isValidEventId(parsed)) return parsed;
  }
  return undefined;
}

type SSEProbeOutcome = 'retry' | 'unsupported' | 'auth_error';

const SSE_PROBE_TIMEOUT_MS = 5_000;

async function probeSSEEndpoint(
  url: string,
  ctrl: AbortController,
): Promise<{ outcome: SSEProbeOutcome; status?: number }> {
  const timeout = setTimeout(() => ctrl.abort(), SSE_PROBE_TIMEOUT_MS);
  try {
    const res = await fetch(url, {
      method: 'GET',
      headers: { Accept: 'text/event-stream' },
      credentials: 'same-origin',
      signal: ctrl.signal,
    });
    const status = res.status;
    void res.body?.cancel().catch(() => {});
    if (status === 401 || status === 403) {
      return { outcome: 'auth_error', status };
    }
    if (status === 404 || status === 405 || status === 501) {
      return { outcome: 'unsupported', status };
    }
    ctrl.abort();
    return { outcome: 'retry', status };
  } catch {
    return { outcome: 'retry' };
  } finally {
    clearTimeout(timeout);
  }
}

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
  onCursorReset?: (lastId: number) => void;
  onStatus?: (status: LogStreamStatus) => void;
  onDropped?: (droppedCount: number) => void;
  onError?: (err: Event) => void;
  onAuthError?: (status: number) => void;
}

export class LogStream {
  private opts: LogStreamOptions;
  private es: EventSource | null = null;
  private probeCtrl: AbortController | null = null;
  private closed = false;
  private halted = false;
  private probing = false;
  private attempt = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private lastId: number | undefined;

  constructor(opts: LogStreamOptions) {
    this.opts = opts;
    this.lastId = opts.since_id;
  }

  start(): void {
    this.closed = false;
    this.halted = false;
    this.connect(false);
  }

  close(): void {
    this.closed = true;
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.probeCtrl) {
      this.probeCtrl.abort();
      this.probeCtrl = null;
    }
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.opts.onStatus?.('closed');
  }

  private connect(isRetry: boolean): void {
    if (this.closed || this.halted) return;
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
      if (this.es !== es) return;
      this.attempt = 0;
      this.opts.onStatus?.('open');
    };

    const handleMessage = (ev: MessageEvent<string>) => {
      if (this.es !== es || !ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as LogEnvelope & SSEDroppedPayload;
        const count = parsed.dropped_count ?? parsed.dropped ?? parsed.count ?? 0;
        if (typeof count === 'number' && count > 0) {
          this.opts.onDropped?.(count);
        }
        const id = parseEventId(ev.lastEventId, parsed.id);
        if (id !== undefined) {
          this.lastId = id;
        }
        if (parsed.message !== undefined && parsed.level !== undefined) {
          this.opts.onEntry(parsed);
        }
      } catch {
        // ignore malformed keepalive/event frames
      }
    };

    const handleDropped = (ev: MessageEvent<string>) => {
      if (this.es !== es || !ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as SSEDroppedPayload;
        const count = parsed.dropped_count ?? parsed.dropped ?? parsed.count ?? 0;
        if (parsed.reason === 'stale_cursor') {
          this.lastId = isValidEventId(parsed.last_id) ? parsed.last_id : undefined;
          if (this.opts.onCursorReset) {
            this.opts.onCursorReset(this.lastId ?? 0);
          } else {
            this.opts.onDropped?.(typeof count === 'number' && count > 0 ? count : 1);
          }
          return;
        }
        if (parsed.reason === 'replay_gap') {
          if (isValidEventId(parsed.last_id)) {
            this.lastId = parsed.last_id;
          }
          this.opts.onDropped?.(typeof count === 'number' && count > 0 ? count : 1);
          return;
        }
        if (typeof count === 'number' && count > 0) {
          this.opts.onDropped?.(count);
        }
      } catch {
        // ignore malformed dropped frame
      }
    };

    es.onmessage = handleMessage;
    es.addEventListener('log', handleMessage as EventListener);
    es.addEventListener('dropped', handleDropped as EventListener);

    es.onerror = (ev) => {
      if (this.es !== es) return;
      this.opts.onError?.(ev);
      if (this.closed || this.halted) return;
      es.close();
      this.es = null;
      if (!this.probing) {
        void this.probeAndReconnect();
      }
    };
  }

  private async probeAndReconnect(): Promise<void> {
    if (this.closed || this.halted) return;
    this.probing = true;
    const ctrl = new AbortController();
    this.probeCtrl = ctrl;
    try {
      const result = await probeSSEEndpoint('/api/logs/stream', ctrl);
      if (this.closed) return;
      if (result.outcome === 'auth_error') {
        if (result.status === 401) {
          resetCsrfToken();
          this.lastId = undefined;
        }
        this.halted = true;
        this.opts.onAuthError?.(result.status ?? 401);
        this.opts.onStatus?.('closed');
        return;
      }
      if (result.outcome === 'unsupported') {
        this.halted = true;
        this.opts.onStatus?.('closed');
        return;
      }
    } finally {
      this.probing = false;
      if (this.probeCtrl === ctrl) {
        this.probeCtrl = null;
      }
    }
    if (!this.closed && !this.halted) {
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect(): void {
    if (this.closed || this.halted) return;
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

/* --------------------------------------------------------------------------
   SSE EventStream Client (GET /api/events with since_id replay & backoff)
   -------------------------------------------------------------------------- */

export const DOMAIN_EVENT_TYPES = [
  'kernel_state',
  'routing_mode',
  'sysproxy_state',
  'service_state',
  'profile_changed',
  'config_reloaded',
  'proxy_switched',
  'recovery',
  'probe_finished',
  'health',
] as const;

export type DomainEventType = (typeof DOMAIN_EVENT_TYPES)[number];

export interface DomainEvent<T = unknown> {
  id?: number;
  type: DomainEventType | 'snapshot';
  ts?: string;
  data?: T;
}

export type EventStreamStatus =
  | 'connecting'
  | 'open'
  | 'reconnecting'
  | 'unsupported'
  | 'closed';

export interface EventStreamOptions {
  since_id?: number;
  onEvent: (event: DomainEvent) => void;
  onSnapshot?: (event: DomainEvent) => void;
  onDropped?: (droppedCount: number) => void;
  onStatus?: (status: EventStreamStatus) => void;
  onError?: (err: Event) => void;
  onAuthError?: (status: number) => void;
}

export class EventStream {
  private opts: EventStreamOptions;
  private es: EventSource | null = null;
  private probeCtrl: AbortController | null = null;
  private closed = false;
  private halted = false;
  private unsupported = false;
  private probing = false;
  private attempt = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private lastId: number | undefined;

  constructor(opts: EventStreamOptions) {
    this.opts = opts;
    this.lastId = opts.since_id;
  }

  start(): void {
    if (this.unsupported) {
      this.opts.onStatus?.('unsupported');
      return;
    }
    this.closed = false;
    this.halted = false;
    this.connect(false);
  }

  close(): void {
    this.closed = true;
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.probeCtrl) {
      this.probeCtrl.abort();
      this.probeCtrl = null;
    }
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.opts.onStatus?.(this.unsupported ? 'unsupported' : 'closed');
  }

  private recordId(
    rawLastEventId: string | undefined,
    payloadId: unknown,
    allowReset = false,
  ): void {
    const id = parseEventId(rawLastEventId, payloadId);
    if (id === undefined) return;
    if (allowReset && (this.lastId === undefined || id < this.lastId)) {
      this.lastId = id;
      return;
    }
    this.lastId = this.lastId !== undefined ? Math.max(this.lastId, id) : id;
  }

  private connect(isRetry: boolean): void {
    if (this.closed || this.halted || this.unsupported) return;
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    this.opts.onStatus?.(isRetry ? 'reconnecting' : 'connecting');

    const query = buildQuery({
      since_id: this.lastId,
    });

    const es = new EventSource(`/api/events${query}`, { withCredentials: true });
    this.es = es;

    es.onopen = () => {
      if (this.es !== es) return;
      this.attempt = 0;
      this.opts.onStatus?.('open');
    };

    const handleSnapshot = (ev: MessageEvent<string>) => {
      if (this.es !== es) return;
      let parsed: Record<string, unknown> | undefined;
      if (ev.data) {
        try {
          parsed = JSON.parse(ev.data) as Record<string, unknown>;
        } catch {
          return;
        }
      }
      // Allow snapshot ID to reset cursor downward after daemon restarts.
      this.recordId(ev.lastEventId, parsed?.id, true);
      const event: DomainEvent = {
        id: typeof parsed?.id === 'number' ? parsed.id : undefined,
        type: 'snapshot',
        ts: typeof parsed?.ts === 'string' ? parsed.ts : undefined,
        data: parsed?.data !== undefined ? parsed.data : parsed,
      };
      this.opts.onSnapshot?.(event);
      this.opts.onEvent(event);
    };

    const handleDropped = (ev: MessageEvent<string>) => {
      if (this.es !== es || !ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as SSEDroppedPayload;
        const count = parsed.dropped_count ?? parsed.dropped ?? parsed.count ?? 0;
        if (parsed.reason === 'stale_cursor') {
          this.lastId = isValidEventId(parsed.last_id) ? parsed.last_id : undefined;
          this.opts.onDropped?.(typeof count === 'number' && count > 0 ? count : 1);
          return;
        }
        if (parsed.reason === 'replay_gap') {
          if (isValidEventId(parsed.last_id)) {
            this.lastId = parsed.last_id;
          }
          this.opts.onDropped?.(typeof count === 'number' && count > 0 ? count : 1);
          return;
        }
        if (typeof count === 'number' && count > 0) {
          this.opts.onDropped?.(count);
        }
      } catch {
        // ignore malformed dropped frame
      }
    };

    const createDomainHandler = (fallbackType: DomainEventType) => (ev: MessageEvent<string>) => {
      if (this.es !== es) return;
      let parsed: Partial<DomainEvent> | undefined;
      if (ev.data) {
        try {
          parsed = JSON.parse(ev.data) as Partial<DomainEvent>;
        } catch {
          return;
        }
      }
      this.recordId(ev.lastEventId, parsed?.id);
      this.opts.onEvent({
        id: typeof parsed?.id === 'number' ? parsed.id : undefined,
        type: parsed?.type ?? fallbackType,
        ts: parsed?.ts,
        data: parsed?.data !== undefined ? parsed.data : parsed,
      });
    };

    es.addEventListener('snapshot', handleSnapshot as EventListener);
    es.addEventListener('dropped', handleDropped as EventListener);
    for (const type of DOMAIN_EVENT_TYPES) {
      es.addEventListener(type, createDomainHandler(type) as EventListener);
    }

    es.onerror = (ev) => {
      if (this.es !== es) return;
      this.opts.onError?.(ev);
      if (this.closed || this.halted || this.unsupported) return;
      es.close();
      this.es = null;
      if (!this.probing) {
        void this.probeSupportAndReconnect();
      }
    };
  }

  private async probeSupportAndReconnect(): Promise<void> {
    if (this.closed || this.halted || this.unsupported) return;
    this.probing = true;
    const ctrl = new AbortController();
    this.probeCtrl = ctrl;
    try {
      const result = await probeSSEEndpoint('/api/events', ctrl);
      if (this.closed) return;
      if (result.outcome === 'unsupported') {
        this.unsupported = true;
        this.opts.onStatus?.('unsupported');
        return;
      }
      if (result.outcome === 'auth_error') {
        if (result.status === 401) {
          resetCsrfToken();
          this.lastId = undefined;
        }
        this.halted = true;
        this.opts.onAuthError?.(result.status ?? 401);
        this.opts.onStatus?.('closed');
        return;
      }
    } finally {
      this.probing = false;
      if (this.probeCtrl === ctrl) {
        this.probeCtrl = null;
      }
    }
    if (!this.closed && !this.halted && !this.unsupported) {
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect(): void {
    if (this.closed || this.halted || this.unsupported) return;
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

/* --------------------------------------------------------------------------
   Additive Runtime Control Helpers (Wave 2/3)
   -------------------------------------------------------------------------- */

export interface RefreshRuleProviderResponse {
  ok: boolean;
  name: string;
}

export type CacheFlushTarget = 'dns' | 'fakeip' | 'all';

export interface FlushCacheResponse {
  ok: boolean;
  target: CacheFlushTarget | string;
  flushed: string[];
  error?: string;
}

export function refreshRuleProvider(name: string): Promise<RefreshRuleProviderResponse> {
  return fetchJson<RefreshRuleProviderResponse>(
    `/api/providers/rules/${encodeURIComponent(name)}/refresh`,
    {
      method: 'POST',
      body: '{}',
    },
  );
}

export function flushCache(target: CacheFlushTarget = 'all'): Promise<FlushCacheResponse> {
  return fetchJson<FlushCacheResponse>('/api/cache/flush', {
    method: 'POST',
    body: JSON.stringify({ target }),
  });
}
