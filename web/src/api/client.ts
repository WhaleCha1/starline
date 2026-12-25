import type { LogEnvelope, LogLevel, SessionResponse } from '../types';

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

export async function fetchSessionToken(forceRefresh = false): Promise<string> {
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

export async function fetchJson<T>(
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

    const handleDropped = (ev: MessageEvent<string>) => {
      if (!ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as { dropped_count?: number };
        if (typeof parsed.dropped_count === 'number' && parsed.dropped_count > 0) {
          this.opts.onDropped?.(parsed.dropped_count);
        }
      } catch {
        // ignore malformed dropped frame
      }
    };

    es.onmessage = handleMessage;
    es.addEventListener('log', handleMessage as EventListener);
    es.addEventListener('dropped', handleDropped as EventListener);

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
}

export class EventStream {
  private opts: EventStreamOptions;
  private es: EventSource | null = null;
  private probeCtrl: AbortController | null = null;
  private closed = false;
  private openedOnce = false;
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

  private recordId(rawLastEventId: string | undefined, payloadId: unknown): void {
    if (typeof payloadId === 'number' && Number.isFinite(payloadId) && payloadId >= 0) {
      this.lastId = this.lastId !== undefined ? Math.max(this.lastId, payloadId) : payloadId;
      return;
    }
    if (rawLastEventId) {
      const parsed = Number(rawLastEventId);
      if (Number.isFinite(parsed) && parsed >= 0) {
        this.lastId = this.lastId !== undefined ? Math.max(this.lastId, parsed) : parsed;
      }
    }
  }

  private connect(isRetry: boolean): void {
    if (this.closed || this.unsupported) return;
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
      this.openedOnce = true;
      this.attempt = 0;
      this.opts.onStatus?.('open');
    };

    const handleSnapshot = (ev: MessageEvent<string>) => {
      let parsed: Record<string, unknown> | undefined;
      if (ev.data) {
        try {
          parsed = JSON.parse(ev.data) as Record<string, unknown>;
        } catch {
          return;
        }
      }
      this.recordId(ev.lastEventId, parsed?.id);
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
      if (!ev.data) return;
      try {
        const parsed = JSON.parse(ev.data) as {
          dropped_count?: number;
          dropped?: number;
          count?: number;
        };
        const count = parsed.dropped_count ?? parsed.dropped ?? parsed.count ?? 0;
        if (typeof count === 'number' && count > 0) {
          this.opts.onDropped?.(count);
        }
      } catch {
        // ignore malformed dropped frame
      }
    };

    const createDomainHandler = (fallbackType: DomainEventType) => (ev: MessageEvent<string>) => {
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
      this.opts.onError?.(ev);
      if (this.closed) return;
      es.close();
      this.es = null;
      if (!this.openedOnce && !this.probing) {
        void this.probeSupportAndReconnect();
        return;
      }
      this.scheduleReconnect();
    };
  }

  private async probeSupportAndReconnect(): Promise<void> {
    if (this.closed || this.unsupported) return;
    this.probing = true;
    const ctrl = new AbortController();
    this.probeCtrl = ctrl;
    try {
      const res = await fetch('/api/events', {
        method: 'GET',
        headers: { Accept: 'text/event-stream' },
        credentials: 'same-origin',
        signal: ctrl.signal,
      });
      if (res.status === 404 || res.status === 405 || res.status === 501) {
        this.unsupported = true;
        this.opts.onStatus?.('unsupported');
        return;
      }
      ctrl.abort();
    } catch {
      // network error or aborted probe; fall back to backoff reconnect
    } finally {
      this.probing = false;
      if (this.probeCtrl === ctrl) {
        this.probeCtrl = null;
      }
    }
    if (!this.closed && !this.unsupported) {
      this.scheduleReconnect();
    }
  }

  private scheduleReconnect(): void {
    if (this.closed || this.unsupported) return;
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
