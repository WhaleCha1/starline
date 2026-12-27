import type { DetectionPreset, LogLevel, ProxyMode } from './core';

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

export interface SetLogLevelRequest {
  level: LogLevel;
  sync_mihomo?: boolean;
}

export interface SetLogLevelResponse {
  level: LogLevel;
  sync_mihomo?: boolean;
}

export type KernelState = 'stopped' | 'starting' | 'running' | 'degraded' | 'external';
export type PortStrategy = 'auto_fallback' | 'strict';

export interface AutomationSettingsResponse {
  port_strategy: PortStrategy;
  preferred_port: number;
  auto_start_kernel: boolean;
  auto_enable_sysproxy?: boolean;
  auto_enable_tun?: boolean;
  auto_update_profiles: boolean;
  default_update_interval_min: number;
  launch_at_login: boolean;
  launch_at_login_supported?: boolean;
}

export interface UpdateAutomationSettingsRequest {
  port_strategy?: PortStrategy;
  preferred_port?: number;
  auto_start_kernel?: boolean;
  auto_enable_sysproxy?: boolean;
  auto_enable_tun?: boolean;
  auto_update_profiles?: boolean;
  default_update_interval_min?: number;
  launch_at_login?: boolean;
}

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
  preferred_port?: number;
  port_strategy?: PortStrategy;
  port_auto_shifted?: boolean;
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

export interface RestorePreferredPortResponse {
  ok: boolean;
  port?: number;
  mixed_proxy_url?: string;
  sysproxy_updated?: boolean;
  code?: string;
  error?: string;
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
  owned?: boolean;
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

export interface ServiceStatusResponse {
  available: boolean;
  connected: boolean;
  state: string;
  tun_enabled: boolean;
  kernel_version?: string;
  mode: string;
  install_hint?: string;
  svc_exe_found?: boolean;
  kernel_exe_found?: boolean;
  can_one_click_install?: boolean;
  can_upgrade_kernel?: boolean;
  service_version?: string;
  protocol_version?: number;
}

export interface ServiceInstallResponse {
  ok: boolean;
  installed: boolean;
  connected: boolean;
  service_status?: ServiceStatusResponse;
  message?: string;
  error?: string;
  code?: string;
}

export interface ServiceUninstallResponse {
  ok: boolean;
  uninstalled: boolean;
  service_status?: ServiceStatusResponse;
  message?: string;
  error?: string;
  code?: string;
}

export interface ServiceReconnectResponse {
  ok: boolean;
  connected: boolean;
  service_status?: ServiceStatusResponse;
  message?: string;
  error?: string;
  code?: string;
}

export interface TunToggleRequest {
  enabled: boolean;
  force?: boolean;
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

export interface CoexistenceStatusResponse {
  checks_incomplete?: boolean;
  default_port: number;
  port_in_use: boolean;
  suggested_parallel_port: number;
  external_sysproxy: boolean;
  external_sysproxy_server?: string;
  external_kernels?: string[];
  has_wintun_adapter: boolean;
  conflict_detected: boolean;
  recommended_mode: 'exclusive' | 'parallel_trial';
  summary: string;
}

export interface ThemeAssetItem {
  name: string;
  size: number;
  content_type: string;
  url: string;
}

export interface ThemeStatusResponse {
  dir: string;
  has_custom_css: boolean;
  custom_css_bytes: number;
  assets: ThemeAssetItem[];
}

export interface ThemeCssSaveResponse {
  ok?: boolean;
  dir?: string;
  has_custom_css?: boolean;
  custom_css_bytes?: number;
  assets?: ThemeAssetItem[];
}
