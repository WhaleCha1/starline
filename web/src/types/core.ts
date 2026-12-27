export type TimeWindow = '1h' | '6h' | '24h' | '7d';
export type DiagScope = 'proxy' | 'all' | 'direct';
export type ProxyMode = 'rule' | 'global' | 'direct';
export type LogLevel = 'debug' | 'info' | 'warn' | 'error';
export type LogSource = 'collector' | 'mihomo' | 'system' | 'probe' | 'agy' | 'audit';
export type IsolationStatus = 'isolated' | 'mixed' | 'direct' | 'unknown';
export type ProxyTier = 'business' | 'infra' | 'pool';
export type ProxyChainHopKind = 'group' | 'relay_exit' | 'leaf' | 'builtin';

export interface ProxyChainHop {
  name: string;
  type: string;
  kind: ProxyChainHopKind;
  delay_ms: number;
  alive: boolean;
  dialer_proxy?: string;
  switchable: boolean;
  clean_name?: string;
  provider_tag?: string;
  region_code?: string;
  protocol?: string;
  multiplier?: string;
  is_info_node?: boolean;
}

export interface ProxyMemberMeta {
  type: string;
  delay_ms: number;
  alive: boolean;
  is_group: boolean;
  dialer_proxy?: string;
  clean_name?: string;
  provider_tag?: string;
  region_code?: string;
  protocol?: string;
  multiplier?: string;
  is_info_node?: boolean;
}
export type DelayHealth = 'ok' | 'warn' | 'err' | 'unknown';
export type DelayPreset = 'gstatic_204' | 'cloudflare_204';
export type CloseConnectionsScope = 'all' | 'host' | 'group' | 'process';
export type CloseReason = 'anomaly_drop' | 'suspected_timeout' | 'idle_recycle' | 'normal';
export type DetectionPreset = 'standard' | 'long_conn' | 'custom';

export interface SessionResponse {
  csrf_token: string;
}

export interface HealthResponse {
  probe_running?: boolean;
  ok: boolean;
  mihomo_connected: boolean;
  db_path: string;
  uptime_s: number;
  sample_count: number;
  version: string;
  current_up_bps?: number;
  current_down_bps?: number;
}

export interface ChainSummary {
  group: string;
  chain: string[];
}

export type QuickHealthStatus = 'ok' | 'warn' | 'err' | 'offline';

export interface OnboardingState {
  mihomo_connected: boolean;
  profile_loaded: boolean;
  has_sessions: boolean;
  has_probes: boolean;
  controller_url?: string;
  mixed_proxy_url?: string;
}

export interface FastestBusinessGroup {
  name: string;
  now: string;
  delay_ms: number;
  alive: boolean;
}

export interface OverviewResponse {
  active_count: number;
  closed_count: number;
  cliff_drop_count: number;
  anomaly_drop_count?: number;
  suspected_timeout_count?: number;
  idle_recycle_count?: number;
  agy_retry_count: number;
  longest_ai_duration_ms: number;
  current_chains: ChainSummary[];
  window: TimeWindow;
  today_transport_up_bytes?: number;
  today_transport_down_bytes?: number;
  today_up_bytes?: number;
  today_down_bytes?: number;
  current_up_bps?: number;
  current_down_bps?: number;
  today_closed_count?: number;
  today_cliff_drop_count?: number;
  today_anomaly_drop_count?: number;
  today_suspected_timeout_count?: number;
  today_idle_recycle_count?: number;
  onboarding?: OnboardingState;
  quick_health?: QuickHealthStatus;
  fastest_business_group?: FastestBusinessGroup | null;
}

export type QuickProbePreset = 'gstatic_204' | 'cloudflare_204' | 'github_204';

export interface QuickProbeResultItem {
  preset: QuickProbePreset | string;
  label: string;
  url: string;
  ok: boolean;
  status_code?: number;
  latency_ms?: number;
  error?: string;
}

export interface QuickProbeResponse {
  checked_at: string;
  proxy_url?: string;
  elapsed_ms: number;
  results: QuickProbeResultItem[];
}

export interface ActiveConnection {
  is_transport?: boolean;
  id: string;
  host: string;
  dst_ip: string;
  dst_port: string | number;
  network: string;
  process: string;
  rule: string;
  rule_payload: string;
  chain: string[];
  open_ts: string;
  duration_ms: number;
  idle_ms: number;
  up_bytes: number;
  down_bytes: number;
}

export interface ActiveResponse {
  connections: ActiveConnection[];
}

export interface ConnSession {
  is_transport?: boolean;
  id: string;
  conn_id?: string;
  host: string;
  dst_ip: string;
  dst_port: string | number;
  network: string;
  process: string;
  rule: string;
  rule_payload: string;
  chain: string[];
  open_ts: string;
  close_ts: string;
  duration_ms: number;
  last_active_ts: string;
  idle_before_close_ms: number;
  up_bytes: number;
  down_bytes: number;
  cliff_bucket: '' | '59s' | '89s' | '119s' | '179s' | string;
  close_reason?: CloseReason;
  correlated_error?: boolean;
  matched_window_s?: number;
}

export interface SessionsResponse {
  sessions: ConnSession[];
  total_count?: number;
  anomaly_drop_count?: number;
  suspected_timeout_count?: number;
  idle_recycle_count?: number;
}

export interface HistogramBucket {
  label: string;
  min_s: number;
  /** `null` for the open-ended `185s+` bucket */
  max_s: number | null;
  count: number;
  cliff_danger: boolean;
  band_kind?: 'anomaly' | 'recycle' | 'normal';
  anomaly_count?: number;
  suspected_timeout_count?: number;
  recycle_count?: number;
}

export interface HistogramResponse {
  buckets: HistogramBucket[];
}

export type TimelineKind = 'conn_drop' | 'agy_retry' | 'proxy_switch';
export type TimelineSeverity = 'info' | 'warn' | 'error';

export interface TimelineEvent {
  id: string | number;
  ts: string;
  kind: TimelineKind;
  severity: TimelineSeverity;
  host: string;
  title: string;
  detail: string;
  conn_id?: string;
  process?: string;
  cliff_bucket?: string;
  close_reason?: CloseReason;
  correlated_error?: boolean;
  matched_window_s?: number;
  rule?: string;
  rule_payload?: string;
  chain?: string[];
  duration_ms?: number;
  idle_ms?: number;
}

export interface TimelineResponse {
  events: TimelineEvent[];
  processes?: string[];
}

export interface NodeReliability {
  name: string;
  chain_head: string;
  conn_count: number;
  over_60s_survival_pct: number;
  survival_sample_count?: number;
  long_conn_sample_count?: number;
  long_conn_survival_pct?: number;
  short_conn_count?: number;
  cliff_drops: number;
  anomaly_drops?: number;
  suspected_timeouts?: number;
  idle_recycles?: number;
  avg_delay_ms: number;
  p95_delay_ms: number;
  delay_health?: DelayHealth;
  up_bytes: number;
  down_bytes: number;
  alive: boolean;
}

export interface ReliabilityResponse {
  nodes: NodeReliability[];
}

export type ProbeStatus = 'running' | 'survived' | 'dropped' | 'error';

export interface ProbePhases {
  tcp_dial_ms: number | null;
  /** Includes HTTP CONNECT handshake RTT against local proxy 127.0.0.1:7897 */
  connect_ms: number | null;
  tls_ms: number | null;
  first_resp_ms: number | null;
  silent_target_s: number | null;
  silent_elapsed_s: number | null;
}

export interface ProbeRecord {
  id: string | number;
  started_at: string;
  finished_at: string;
  wait_seconds: number;
  target_host: string;
  proxy_chain: string;
  status: ProbeStatus;
  elapsed_s: number;
  detail: string;
  phases?: ProbePhases | null;
}

export interface ProbesResponse {
  probes: ProbeRecord[];
}

export interface StartProbeRequest {
  wait_seconds: number;
  target_host?: string;
}

export interface StartProbeResponse {
  id: string | number;
  status: ProbeStatus;
}

export interface LogEnvelope {
  id: number;
  ts: string;
  source: LogSource | string;
  level: LogLevel;
  message: string;
  trace_id?: string;
  conn_id?: string;
  group?: string;
  fields?: Record<string, unknown>;
}

export interface LogsResponse {
  logs: LogEnvelope[];
  dropped_count?: number;
  level?: LogLevel;
}
