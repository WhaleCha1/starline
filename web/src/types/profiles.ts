import type { ProxyMode } from './core';
import type { RuleDiff } from './routing';

export interface ProfileDiscoverResponse {
  profile_loaded: boolean;
  example_available: boolean;
  suggested_default_group: string;
  detected_business_groups: string[];
  detected_business_group_count?: number;
  detected_group_count: number;
  config_hint: string;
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

export type ProfileKind = 'remote' | 'local' | 'clash_import';
export type OverridePreset = 'balanced' | 'long_conn';

export interface ProfileShape {
  kind: 'curated' | 'raw_nodes' | 'minimal';
  proxy_count: number;
  usable_proxy_count: number;
  info_node_count: number;
  group_count: number;
  rule_count: number;
  rule_provider_count: number;
  has_dialer_chain: boolean;
  has_proxy_providers: boolean;
  regions: string[];
  suggest_managed_rules: boolean;
}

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
  has_content?: boolean;
  last_error?: string;
  upload_bytes?: number;
  download_bytes?: number;
  total_bytes?: number;
  expire_at?: string;
  active: boolean;
  warnings?: string[];
  has_unsupported_scripts?: boolean;
  shape?: ProfileShape;
  rule_template?: 'preserve' | 'starline_standard' | string;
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

export interface MigrationSource {
  label: string;
  path: string;
  has_profiles_yaml: boolean;
}

export interface MigrationPreview {
  portable?: boolean;
  profiles: {
    selection: string;
    name: string;
    current: boolean;
    has_scripts: boolean;
    subscription?: boolean;
    update_interval_min?: number;
    matching_profile_id?: string;
    existing_subscription_id?: string;
    has_override?: boolean;
    route_count?: number;
  }[];
  has_unsupported_scripts: boolean;
}

export interface MigrationSelection {
  path: string;
  selection: string;
  subscription?: boolean;
  link_profile_id?: string;
}

export interface MigrationResult {
  portable?: boolean;
  profile: ProfileItem;
  warnings?: string[];
  activated: boolean;
  reload_error?: string;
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
  prepend_rules?: string[];
  filter_target_groups?: string[];
  rule_template?: 'preserve' | 'starline_standard';
  enable_ai?: boolean;
  enable_dev?: boolean;
  enable_streaming?: boolean;
  enable_im?: boolean;
  enable_ads_block?: boolean;
  enable_china_direct?: boolean;
  ruleset_mirror?: 'jsdelivr' | 'github';
}

export interface ProfileOverride {
  profile_id: string;
  preset: OverridePreset;
  patch: ProfileTypedPatch;
  custom_yaml?: string;
  updated_at?: string;
  etag?: string;
}

export interface CompilePreviewRequest {
  preset?: OverridePreset;
  patch_json?: string;
  custom_yaml?: string;
}

export interface CompilePreviewResponse {
  warnings: string[];
  invariants?: ConfigCheckResult;
  filtered_count: number;
  rule_count: number;
  proxy_group_count: number;
  dns_enabled: boolean;
  sniffer_enabled: boolean;
  rules_preview: string[];
}

export interface UpdateProfileOverrideRequest {
  preset: OverridePreset;
  patch?: ProfileTypedPatch;
  custom_yaml?: string;
  apply?: boolean;
}

export type QuickRuleMatchType = 'domain_suffix' | 'domain';

export interface QuickRuleRequest {
  domain: string;
  match_type: QuickRuleMatchType;
  action: string;
  scope?: 'global' | 'profile';
}

export interface QuickRuleResponse {
  ok: boolean;
  rule: string;
  prepend_rules: string[];
  scope?: 'global' | 'profile';
  global_rules?: string[];
  reloaded?: boolean;
  reload_error?: string;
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
  not_modified?: boolean;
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
