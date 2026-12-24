export type TimeWindow = '1h' | '6h' | '24h' | '7d';
export type DiagScope = 'proxy' | 'all' | 'direct';
export type ProxyMode = 'rule' | 'global' | 'direct';
export type LogLevel = 'debug' | 'info' | 'warn' | 'error';
export type LogSource = 'collector' | 'mihomo' | 'system' | 'probe' | 'agy' | 'audit';
export type IsolationStatus = 'isolated' | 'mixed' | 'direct' | 'unknown';
export type ProxyTier = 'business' | 'infra' | 'pool';
export type DelayHealth = 'ok' | 'warn' | 'err' | 'unknown';
export type DelayPreset = 'gstatic_204' | 'cloudflare_204';
export type CloseConnectionsScope = 'all' | 'host' | 'group' | 'process';
export type CloseReason = 'anomaly_drop' | 'idle_recycle' | 'normal';
export type DetectionPreset = 'standard' | 'long_conn' | 'custom';

export interface DetectionConfig {
  preset: DetectionPreset;
  anomaly_windows_s: number[];
  recycle_windows_s: number[];
  window_tolerance_s: number;
  min_idle_ms: number;
  min_idle_long_ms: number;
  correlation_window_s: number;
  delay_ok_ms: number;
  delay_warn_ms: number;
  long_conn_min_s: number;
}

export interface DetectionSettingsResponse {
  preset: DetectionPreset;
  effective: DetectionConfig;
  defaults: DetectionConfig;
  base: DetectionConfig;
  overridden_keys: string[];
  source: 'default' | 'profile' | 'ui';
}

export interface UpdateDetectionRequest {
  preset?: DetectionPreset;
  anomaly_windows_s?: number[];
  recycle_windows_s?: number[];
  window_tolerance_s?: number;
  min_idle_ms?: number;
  min_idle_long_ms?: number;
  correlation_window_s?: number;
  delay_ok_ms?: number;
  delay_warn_ms?: number;
  long_conn_min_s?: number;
}

/* --------------------------------------------------------------------------
   Existing Read-Only Endpoints (backward compatible)
   -------------------------------------------------------------------------- */

export interface HealthResponse {
  ok: boolean;
  mihomo_connected: boolean;
  db_path: string;
  uptime_s: number;
  sample_count: number;
  version: string;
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
  idle_recycle_count?: number;
  agy_retry_count: number;
  longest_ai_duration_ms: number;
  current_chains: ChainSummary[];
  window: TimeWindow;
  today_up_bytes?: number;
  today_down_bytes?: number;
  today_closed_count?: number;
  today_cliff_drop_count?: number;
  today_anomaly_drop_count?: number;
  today_idle_recycle_count?: number;
  onboarding?: OnboardingState;
  quick_health?: QuickHealthStatus;
  fastest_business_group?: FastestBusinessGroup | null;
}

export interface ProfileDiscoverResponse {
  profile_loaded: boolean;
  example_available: boolean;
  suggested_default_group: string;
  detected_business_groups: string[];
  detected_business_group_count?: number;
  detected_group_count: number;
  config_hint: string;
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

export interface ProxyHistoryPoint {
  time: string;
  delay: number;
}

export interface ProxyGroup {
  name: string;
  type: string;
  now: string;
  all: string[];
  alive: boolean;
  delay_ms: number;
  delay_health?: DelayHealth;
  tier?: ProxyTier;
  history: ProxyHistoryPoint[];
  dialer_proxy?: string;
  fixed?: string;
  hidden?: boolean;
  provider_name?: string;
  test_url?: string;
  configured_first?: string;
  cache_diverged?: boolean;
  store_selected?: boolean;
  attention_reasons?: string[];
}

export interface ProxiesResponse {
  groups: ProxyGroup[];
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

/* --------------------------------------------------------------------------
   Phase 1 Control-Plane & Observability Endpoints
   -------------------------------------------------------------------------- */

export interface SessionResponse {
  csrf_token: string;
}

export interface HopNode {
  name: string;
  type: string;
  alive?: boolean;
  delay_ms?: number;
  delay_health?: DelayHealth;
  dialer_proxy?: string;
  children?: HopNode[];
}

export interface SemanticHop {
  role: 'egress' | 'relay' | 'direct' | 'group' | string;
  label: string;
  name: string;
  type: string;
  alive?: boolean;
  delay_ms?: number;
  delay_health?: DelayHealth;
  delay_inherited?: boolean;
}

export interface TopDomainItem {
  host: string;
  active_count: number;
  closed_count: number;
  cliff_drops: number;
  last_rule?: string;
  last_rule_payload?: string;
}

export interface RoutingRuleMatch {
  index?: number;
  type: string;
  payload: string;
  proxy: string;
  exact: boolean;
  confidence?: RuleMatchConfidence;
}

export interface RoutingGroupInfo {
  name: string;
  type: string;
  now: string;
  fixed: string;
  configured_first?: string;
  cache_diverged: boolean;
  store_selected: boolean;
  delay_ms: number;
  delay_health?: DelayHealth;
  tier?: ProxyTier;
  alive: boolean;
}

export interface RoutingCandidate {
  name: string;
  type: string;
  is_active: boolean;
  alive: boolean;
  delay_ms: number;
  delay_health?: DelayHealth;
  over_60s_survival_pct: number;
  survival_sample_count?: number;
  long_conn_sample_count?: number;
  long_conn_survival_pct?: number;
  short_conn_count?: number;
  cliff_drops: number;
  semantic_hops?: SemanticHop[];
  hop_tree?: HopNode[];
}

export interface RoutingKpis {
  current_delay_ms: number;
  delay_health?: DelayHealth;
  avg_delay_diff_ms?: number | null;
  median_delay_ms?: number | null;
  delay_sample_count?: number;
  median_delay_diff_ms?: number | null;
  active_count: number;
  max_idle_ms: number;
  drop_count: number;
  cliff_count: number;
  closed_count?: number;
  cliff_drop_count?: number;
  anomaly_drop_count?: number;
  idle_recycle_count?: number;
}

export type ActivityState = 'upload' | 'download' | 'idle' | 'drop';

export interface ActivitySegment {
  ts: string;
  state: ActivityState;
  up_delta: number;
  down_delta: number;
  idle_ms: number;
  cliff_bucket?: string;
  tail_node?: string;
  drop_count?: number;
  cliff_count?: number;
}

export interface ActivityData {
  scope: 'group' | 'conn';
  resolution_s: number;
  bucketed: boolean;
  active_count?: number;
  drop_count?: number;
  cliff_count?: number;
  max_idle_ms: number;
  window_start: string;
  window_end: string;
  segments: ActivitySegment[];
}

export interface ScrubberMark {
  ts: string;
  kind: 'conn_drop' | 'proxy_switch' | 'agy_retry';
  label: string;
  severity?: TimelineSeverity;
}

export interface RoutingResponse {
  rationale: string;
  isolation_status: IsolationStatus;
  rule_match?: RoutingRuleMatch | null;
  group?: RoutingGroupInfo | null;
  top_domains?: TopDomainItem[];
  candidates: RoutingCandidate[];
  kpis: RoutingKpis;
  activity: ActivityData;
  scrubber_marks: ScrubberMark[];
}

export interface SwitchProxyRequest {
  target: string;
  close_conns?: boolean;
}

export interface SwitchProxyResponse {
  group: string;
  now: string;
  previous: string;
  fixed: string;
  store_selected: boolean;
  closed_conns: number;
  elapsed_ms: number;
}

export interface UnpinProxyResponse {
  group: string;
  now?: string;
  fixed: string;
  elapsed_ms?: number;
}

export interface DelayTestRequest {
  group?: string;
  name?: string;
  preset?: DelayPreset;
  timeout_ms?: number;
}

export interface DelayTestItem {
  name: string;
  delay_ms: number;
  alive: boolean;
  error?: string;
}

export interface DelayTestResponse {
  results: DelayTestItem[];
  elapsed_ms: number;
}

export interface CloseConnectionsRequest {
  scope: CloseConnectionsScope;
  value?: string;
  dry_run?: boolean;
  confirm?: 'close_all';
}

export interface CloseConnectionsResponse {
  matched_count: number;
  closed_count?: number;
  dry_run?: boolean;
  preview?: Array<{
    id: string;
    host: string;
    process?: string;
    chain?: string[];
  }>;
}

export interface RuntimeUIConfig {
  default_group: string;
  probe_targets: string[];
  host_filter_chips: string[];
  zashboard_url: string;
  noise_groups: string[];
  noise_hosts: string[];
  has_validate_script: boolean;
  has_deploy_script: boolean;
  profile_name: string;
  profile_loaded: boolean;
}

export interface RetentionPolicy {
  sessions_days: number;
  health_days: number;
  logs_days: number;
  audit_days: number;
}

export interface RuntimeConfigResponse {
  mode: ProxyMode;
  mixed_port?: number;
  mixed_proxy_url?: string;
  controller_addr?: string;
  tun_enabled?: boolean;
  log_level?: LogLevel;
  store_selected?: boolean;
  db_size_bytes?: number;
  profile_name?: string;
  profile_loaded?: boolean;
  retention?: RetentionPolicy;
  capabilities?: {
    manage_lifecycle: boolean;
    manage_tun: boolean;
    reload_config: boolean;
  };
  ui?: RuntimeUIConfig;
}

export interface SystemCleanupResponse {
  ok?: boolean;
  deleted?: Record<string, number>;
  total_deleted?: number;
  db_size_bytes?: number;
  elapsed_ms?: number;
  audit_id?: number | string;
}

export interface SetModeRequest {
  mode: ProxyMode;
}

export interface SetModeResponse {
  mode: ProxyMode;
  previous?: ProxyMode;
}

export interface RuleEntry {
  index: number;
  type: string;
  payload: string;
  proxy: string;
  size?: number;
  hit_count?: number;
}

export interface RuleProviderInfo {
  name: string;
  type?: string;
  behavior?: string;
  format?: string;
  vehicle_type?: string;
  rule_count?: number;
  updated_at?: string;
  path?: string;
}

export interface RuleDiff {
  live_count: number;
  repo_count: number;
  in_sync: boolean;
  only_in_live?: string[];
  only_in_repo?: string[];
}

export interface RulesResponse {
  rules: RuleEntry[];
  providers?: RuleProviderInfo[];
  live_vs_repo_rule_diff?: number;
  rule_diff?: RuleDiff;
}

export type RuleMatchConfidence = 'exact' | 'ambiguous' | 'none';

export interface SkippedRule {
  index: number;
  type: string;
  payload: string;
  proxy: string;
  reason: string;
}

export interface RuleMatchResult {
  target: string;
  port?: number | string;
  network?: string;
  matched: boolean;
  exact: boolean;
  confidence: RuleMatchConfidence;
  rule?: RuleEntry | null;
  chain?: string[];
  prior_skipped_rules: SkippedRule[];
  live_connection_match?: {
    id: string;
    host: string;
    rule: string;
    chain: string[];
  } | null;
  live_vs_repo_rule_diff?: number;
  rule_diff?: RuleDiff;
  source?: 'live' | 'repo';
  explanation?: string;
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

export interface SetLogLevelRequest {
  level: LogLevel;
  sync_mihomo?: boolean;
}

export interface SetLogLevelResponse {
  level: LogLevel;
  sync_mihomo?: boolean;
}

export interface InvariantResult {
  id: string;
  name: string;
  status: 'pass' | 'warn' | 'fail';
  detail: string;
}

export interface ConfigDiffEntry {
  section: string;
  key: string;
  change: 'added' | 'removed' | 'modified';
  summary: string;
}

export interface ConfigCheckResult {
  mihomo_syntax_ok: boolean;
  validator_ok: boolean;
  pass_count: number;
  warn_count: number;
  fail_count: number;
  invariants: InvariantResult[];
  live_vs_repo_rule_diff?: number;
  rule_diff?: RuleDiff;
  diff_summary?: ConfigDiffEntry[];
  checked_at?: string;
  cooldown_s?: number;
}

export interface ConfigPublishRequest {
  confirm: 'publish';
  skip_fetch?: boolean;
}

export interface ConfigPublishResult {
  ok: boolean;
  http_status: number;
  bytes: number;
  rule_count: number;
  audit_id?: number | string;
}

/* --------------------------------------------------------------------------
   P2-A Independent Client Endpoints: Profiles, Overrides, Kernel, SysProxy
   -------------------------------------------------------------------------- */

export type ProfileKind = 'remote' | 'local' | 'clash_import';
export type OverridePreset = 'balanced' | 'long_conn';

export interface ProfileItem {
  id: string;
  name: string;
  kind: ProfileKind;
  has_url?: boolean;
  url_host?: string;
  user_agent?: string;
  update_interval_min?: number;
  etag?: string;
  last_updated_at?: string;
  last_error?: string;
  upload_bytes?: number;
  download_bytes?: number;
  total_bytes?: number;
  expire_at?: string;
  active: boolean;
  warnings?: string[];
  has_unsupported_scripts?: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface ProfilesListResponse {
  profiles: ProfileItem[];
}

export interface CreateProfileRequest {
  name: string;
  kind: ProfileKind;
  url?: string;
  content_yaml?: string;
  user_agent?: string;
  update_interval_min?: number;
  fetch_now?: boolean;
}

export interface UpdateProfileRequest {
  name?: string;
  url?: string;
  content_yaml?: string;
  user_agent?: string;
  update_interval_min?: number;
}

export interface ImportClashRequest {
  path: string;
  name?: string;
  activate?: boolean;
}

export interface ImportClashResponse {
  profile: ProfileItem;
  imported_count?: number;
  warnings?: string[];
  has_unsupported_scripts?: boolean;
}

export interface ClashCandidate {
  label: string;
  path: string;
  has_profiles_yaml: boolean;
}

export interface DetectClashResponse {
  candidates: ClashCandidate[];
}

export interface ProfileTypedPatch {
  mixed_port?: number;
  allow_lan?: boolean;
  mode?: ProxyMode;
  log_level?: string;
  ipv6?: boolean;
  tcp_concurrent?: boolean;
  unified_delay?: boolean;
  keep_alive_idle?: number;
  keep_alive_interval?: number;
  exclude_high_rate?: boolean;
  exclude_low_rate?: boolean;
  exclude_regions?: string[];
  exclude_protocols?: string[];
  extra_exclude?: string[];
  disable_default_info_exclude?: boolean;
}

export interface ProfileOverride {
  profile_id: string;
  preset: OverridePreset;
  patch: ProfileTypedPatch;
  custom_yaml?: string;
  updated_at?: string;
}

export interface UpdateProfileOverrideRequest {
  preset: OverridePreset;
  patch: ProfileTypedPatch;
  custom_yaml?: string;
  apply?: boolean;
}

export interface ProfileActivateResult {
  ok: boolean;
  profile_id?: string;
  active_config_path?: string;
  warnings?: string[];
  invariants?: ConfigCheckResult;
  filtered_count?: number;
  reloaded?: boolean;
  reload_error?: string;
  error?: string;
}

export interface ProfileRefreshResult {
  profile: ProfileItem;
  warnings?: string[];
  reloaded?: boolean;
  reload_error?: string;
}

export interface ProfileOverrideSaveResult {
  override: ProfileOverride;
  applied?: boolean;
  warnings?: string[];
  invariants?: ConfigCheckResult;
  filtered_count?: number;
  reload_error?: string;
}

export type KernelState = 'stopped' | 'starting' | 'running' | 'degraded' | 'external';

export interface KernelStatusResponse {
  state: KernelState;
  mode?: string;
  connected?: boolean;
  version?: string;
  meta?: boolean;
  url?: string;
  mixed_port?: number;
  mixed_proxy_url?: string;
  controller_addr?: string;
  proxy_url?: string;
  restart_count?: number;
  last_error?: string;
  error?: string;
  active_config_path?: string;
  last_good_path?: string;
  has_last_good?: boolean;
  binary_available?: boolean;
  pid?: number;
  capabilities?: {
    manage_lifecycle: boolean;
    manage_tun: boolean;
    reload_config: boolean;
  };
}

export interface KernelActionResponse {
  ok: boolean;
  status?: KernelStatusResponse;
  port?: number;
  mixed_port?: number;
  mixed_proxy_url?: string;
  proxy_url?: string;
  sysproxy_updated?: boolean;
  port_in_use?: number;
  code?: string;
  error?: string;
  rolled_back?: boolean;
}

export interface SysProxyStatusResponse {
  enabled: boolean;
  server?: string;
  bypass?: string;
  expected_server?: string;
  dirty?: boolean;
  recovered?: boolean;
  recovered_at?: string;
  supported: boolean;
  ok?: boolean;
  action?: string;
  error?: string;
}

export interface SysProxyActionRequest {
  action: 'enable' | 'disable' | 'recover';
  server?: string;
  bypass?: string;
}

export interface AssetStatusItem {
  name: string;
  path?: string;
  exists?: boolean;
  installed?: boolean;
  size_bytes?: number;
  updated_at?: string;
  sha256_ok?: boolean;
  error?: string;
}

export interface AssetsStatusResponse {
  assets: AssetStatusItem[];
  dir?: string;
  core_dir?: string;
}

export interface AssetsSyncResponse {
  ok: boolean;
  assets: AssetStatusItem[];
  error?: string;
}

export interface RollbackResponse {
  ok: boolean;
  active_config_path?: string;
  last_good_path?: string;
  restored_from?: string;
  status?: KernelStatusResponse;
  error?: string;
}

/* --------------------------------------------------------------------------
   P2-B Privileged Service, TUN Mode, Signed Upgrade & UWP Exemption
   -------------------------------------------------------------------------- */

export interface ServiceStatusResponse {
  available: boolean;
  connected: boolean;
  state: string;
  tun_enabled: boolean;
  kernel_version?: string;
  mode: string;
  install_hint?: string;
}

export interface TunToggleRequest {
  enabled: boolean;
}

export interface TunToggleResponse {
  ok: boolean;
  tun_enabled: boolean;
  error?: string;
  code?: string;
}

export interface KernelUpgradeRequest {
  version: string;
  confirm: true;
}

export interface KernelUpgradeResponse {
  ok: boolean;
  version: string;
  backup_path?: string;
  error?: string;
  code?: string;
}

export interface UwpExemptRequest {
  package_family?: string;
  enable?: boolean;
}

export interface UwpExemptResponse {
  ok: boolean;
  message?: string;
  error?: string;
  code?: string;
}
