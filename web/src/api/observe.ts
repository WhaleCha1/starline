import type {
  ActiveResponse,
  DiagScope,
  HealthResponse,
  HistogramResponse,
  LogLevel,
  LogsResponse,
  OverviewResponse,
  ProbesResponse,
  ProxiesResponse,
  QuickProbePreset,
  QuickProbeResponse,
  ReliabilityResponse,
  SessionsResponse,
  StartProbeRequest,
  StartProbeResponse,
  TimeWindow,
  TimelineResponse,
} from '../types';
import { buildQuery, fetchJson, fetchSessionToken } from './client';
import type { AssignmentRule, AssignmentService } from './assignments';

interface ServiceHistory {
  total: number;
  anomaly: number;
  suspected?: number;
  idle: number;
}

export interface ServiceComparison {
  changed_at: string;
  previous_group: string;
  window_seconds: number;
  minimum_samples: number;
  hosts: {
    host: string;
    before: ServiceHistory;
    after: ServiceHistory;
    trend: 'insufficient' | 'lower' | 'higher' | 'unclear';
  }[];
}

export interface ServiceDiagnosis {
  services: AssignmentService[];
  service: string;
  hosts: string[];
  group: string;
  live_available: boolean;
  status: 'unassigned' | AssignmentRule['status'];
  matched_hosts: string[];
  routes: { host: string; chain: string[]; count: number }[];
  history: ServiceHistory | null;
  comparison?: ServiceComparison;
  next_step: 'start_core' | 'reconnect' | 'review_rules' | 'inspect_drops' | 'observe';
}

export const observeApi = {
  /* Session */
  session: () => fetchSessionToken(true),

  /* Core Read Endpoints */
  diagnoseService: (service: string | undefined, signal: AbortSignal) =>
    fetchJson<ServiceDiagnosis>(`/api/diagnostics/service${buildQuery({ service })}`, { signal }),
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
  proxies: (signal?: AbortSignal, compact = false) =>
    fetchJson<ProxiesResponse>(compact ? '/api/proxies?compact=1' : '/api/proxies', { signal }),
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

  /* Logs */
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
};
