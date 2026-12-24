import type {
  AssetsStatusResponse,
  AssetsSyncResponse,
  AutomationSettingsResponse,
  CoexistenceStatusResponse,
  DetectionSettingsResponse,
  KernelActionResponse,
  KernelStatusResponse,
  KernelUpgradeRequest,
  KernelUpgradeResponse,
  RestorePreferredPortResponse,
  RollbackResponse,
  RuntimeConfigResponse,
  ServiceInstallResponse,
  ServiceReconnectResponse,
  ServiceStatusResponse,
  ServiceUninstallResponse,
  SetLogLevelRequest,
  SetLogLevelResponse,
  SysProxyActionRequest,
  SysProxyStatusResponse,
  SystemCleanupResponse,
  ThemeAssetItem,
  ThemeCssSaveResponse,
  ThemeStatusResponse,
  TunToggleRequest,
  TunToggleResponse,
  UpdateAutomationSettingsRequest,
  UpdateDetectionRequest,
  UwpExemptRequest,
  UwpExemptResponse,
} from '../types';
import { ApiError, fetchJson, fetchSessionToken } from './client';

export const systemApi = {
  /* Runtime & Log Level */
  runtimeConfig: (signal?: AbortSignal) =>
    fetchJson<RuntimeConfigResponse>('/api/config/runtime', { signal }),
  setLogLevel: (body: SetLogLevelRequest) =>
    fetchJson<SetLogLevelResponse>('/api/system/log-level', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* System Cleanup */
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

  /* Automation Settings */
  automationSettings: (signal?: AbortSignal) =>
    fetchJson<AutomationSettingsResponse>('/api/settings/automation', { signal }),
  updateAutomationSettings: (body: UpdateAutomationSettingsRequest) =>
    fetchJson<AutomationSettingsResponse>('/api/settings/automation', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /* Kernel Lifecycle & Port Control */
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
  kernelRestorePreferredPort: () =>
    fetchJson<RestorePreferredPortResponse>('/api/kernel/restore-preferred-port', {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /* System Proxy */
  sysProxy: (signal?: AbortSignal) =>
    fetchJson<SysProxyStatusResponse>('/api/sysproxy', { signal }),
  setSysProxy: (body: SysProxyActionRequest) =>
    fetchJson<SysProxyStatusResponse>('/api/sysproxy', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /* Rollback & Assets */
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

  /* Privileged Service, Coexistence, TUN, Signed Upgrade & UWP Loopback */
  serviceStatus: (signal?: AbortSignal) =>
    fetchJson<ServiceStatusResponse>('/api/service/status', { signal }),
  serviceInstall: () =>
    fetchJson<ServiceInstallResponse>('/api/service/install', {
      method: 'POST',
      body: JSON.stringify({ confirm: true }),
    }),
  serviceUninstall: () =>
    fetchJson<ServiceUninstallResponse>('/api/service/uninstall', {
      method: 'POST',
      body: JSON.stringify({ confirm: true }),
    }),
  serviceReconnect: () =>
    fetchJson<ServiceReconnectResponse>('/api/service/reconnect', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  coexistenceStatus: (signal?: AbortSignal) =>
    fetchJson<CoexistenceStatusResponse>('/api/coexistence/status', { signal }),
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

  /* Redacted Diagnostic Bundle Export */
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

  /* Custom Theme CSS & Local Assets */
  themeStatus: (signal?: AbortSignal) =>
    fetchJson<ThemeStatusResponse>('/api/theme/status', { signal }),
  getCustomCss: async (signal?: AbortSignal): Promise<string> => {
    const res = await fetch(`/api/theme/custom.css?t=${Date.now()}`, {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'text/css, text/plain, */*' },
      signal,
    });
    if (!res.ok) {
      throw new ApiError(`读取自定义样式失败 (${res.status})`, res.status);
    }
    return await res.text();
  },
  saveCustomCss: (css: string) =>
    fetchJson<ThemeCssSaveResponse>('/api/theme/custom.css', {
      method: 'PUT',
      body: JSON.stringify({ css }),
    }),
  deleteCustomCss: () =>
    fetchJson<{ ok?: boolean }>('/api/theme/custom.css', {
      method: 'DELETE',
    }),
  uploadThemeAsset: (name: string, dataBase64: string) =>
    fetchJson<ThemeAssetItem>('/api/theme/assets', {
      method: 'POST',
      body: JSON.stringify({ name, data_base64: dataBase64 }),
    }),
  deleteThemeAsset: (name: string) =>
    fetchJson<{ ok?: boolean }>(`/api/theme/assets/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),
};
