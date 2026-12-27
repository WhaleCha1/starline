import type {
  CloseConnectionsScope,
  DelayHealth,
  DelayPreset,
  IsolationStatus,
  ProxyChainHop,
  ProxyMemberMeta,
  ProxyTier,
  TimelineSeverity,
} from './core';
import type { ProfileShape } from './profiles';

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
  scenario?: 'ai' | 'video' | 'daily';
  scenario_ready?: boolean;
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
  resolved_chain?: ProxyChainHop[];
  is_chained?: boolean;
  has_dialer_chain?: boolean;
  member_meta?: Record<string, ProxyMemberMeta>;
}

export interface ProxiesResponse {
  groups: ProxyGroup[];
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

export type RuleMatchConfidence = 'exact' | 'ambiguous' | 'none';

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
  suspected_timeout_count?: number;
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

export type RuleSourceLayer =
  | 'global'
  | 'profile_override'
  | 'managed_patch'
  | 'managed_ruleset'
  | 'profile_base';

export interface RuleEntry {
  index: number;
  type: string;
  payload: string;
  proxy: string;
  size?: number;
  hit_count?: number;
  native_hit_count?: number;
  native_miss_count?: number;
  hit_at?: string;
  miss_at?: string;
  source_layer?: RuleSourceLayer;
}

export interface ManagedModuleInfo {
  id: 'ai' | 'dev' | 'streaming' | 'im' | 'ads_block' | 'china_direct' | string;
  enabled: boolean;
  target_group: string;
  providers: string[];
  builtin_patch_count: number;
}

export interface RuleTemplateConfig {
  enable_ai: boolean;
  enable_dev: boolean;
  enable_streaming: boolean;
  enable_im: boolean;
  enable_ads_block: boolean;
  enable_china_direct: boolean;
  ruleset_mirror: 'jsdelivr' | 'github';
}

export interface DanglingRule {
  index: number;
  rule: string;
  missing_target: string;
  suggested_group: string;
}

export interface RuleStackResponse {
  active_profile_id: string;
  active_profile_name: string;
  rule_template: 'preserve' | 'starline_standard';
  template_config: RuleTemplateConfig;
  profile_shape?: ProfileShape;
  global_rules: string[];
  dangling_global_rules?: DanglingRule[];
  profile_prepend_rules: string[];
  managed_modules: ManagedModuleInfo[];
}

export interface RepairGlobalRulesRequest {
  target_group?: string;
  dry_run?: boolean;
}

export interface RepairGlobalRulesResponse {
  ok: boolean;
  repaired_count: number;
  target_group: string;
  global_rules: string[];
  dangling_before: DanglingRule[];
  stack?: RuleStackResponse;
  reloaded?: boolean;
  reload_error?: string;
}

export interface UpdateGlobalRulesRequest {
  rules: string[];
  apply?: boolean;
}

export interface UpdateGlobalRulesResponse {
  ok: boolean;
  global_rules: string[];
  stack: RuleStackResponse;
  reloaded?: boolean;
  reload_error?: string;
  warnings?: string[];
}

export interface UpdateRuleTemplateRequest {
  profile_id?: string;
  rule_template: 'preserve' | 'starline_standard';
  enable_ai?: boolean;
  enable_dev?: boolean;
  enable_streaming?: boolean;
  enable_im?: boolean;
  enable_ads_block?: boolean;
  enable_china_direct?: boolean;
  ruleset_mirror?: 'jsdelivr' | 'github';
  apply?: boolean;
}

export interface UpdateRuleTemplateResponse {
  ok: boolean;
  stack: RuleStackResponse;
  reloaded?: boolean;
  reload_error?: string;
  warnings?: string[];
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
