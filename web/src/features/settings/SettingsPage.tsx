import { useCallback, useEffect, useState } from 'react';
import { toast } from 'sonner';
import { api } from '../../api';
import type {
  AutomationSettingsResponse,
  KernelStatusResponse,
  RuntimeConfigResponse,
  ServiceStatusResponse,
  SysProxyStatusResponse,
  UpdateAutomationSettingsRequest,
} from '../../types';
import type { DensityMode, ThemeMode } from '../../lib/preferences';
import { KernelSettingsCard } from './KernelSettingsCard';
import { ServiceTunCard } from './ServiceTunCard';
import { DetectionCard } from './DetectionCard';
import { AssetsCard } from './AssetsCard';
import { AppearanceCard } from './AppearanceCard';

export interface SettingsPageProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
  proMode?: boolean;
  onProModeChange?: (next: boolean) => void;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  serviceStatus?: ServiceStatusResponse | null;
  tunPending?: boolean;
  onToggleTun?: (enabled: boolean) => Promise<void>;
  zashboardUrl?: string;
  onRefreshGlobal: () => void;
  onOpenWizard: () => void;
  onPortConflict: (port: number) => void;
}

export function SettingsPage({
  theme,
  density,
  onThemeChange,
  onDensityChange,
  proMode = false,
  onProModeChange,
  kernelStatus,
  sysProxy,
  serviceStatus,
  tunPending = false,
  onToggleTun,
  zashboardUrl = 'https://board.zash.run.place/',
  onRefreshGlobal,
  onOpenWizard,
  onPortConflict,
}: SettingsPageProps) {
  const [runtime, setRuntime] = useState<RuntimeConfigResponse | null>(null);
  const [automation, setAutomation] = useState<AutomationSettingsResponse | null>(null);
  const [automationBusy, setAutomationBusy] = useState(false);

  const loadRuntime = useCallback(async () => {
    try {
      const res = await api.runtimeConfig();
      setRuntime(res);
    } catch {
      // keep fallback
    }
  }, []);

  const loadAutomation = useCallback(async () => {
    try {
      const res = await api.automationSettings();
      setAutomation(res);
    } catch {
      // keep fallback when backend endpoint is not yet ready
    }
  }, []);

  const handleUpdateAutomation = useCallback(
    async (patch: UpdateAutomationSettingsRequest) => {
      setAutomationBusy(true);
      try {
        const res = await api.updateAutomationSettings(patch);
        setAutomation(res);
        toast.success('自动策略已保存');
        if (patch.port_strategy !== undefined || patch.preferred_port !== undefined) {
          onRefreshGlobal();
        }
      } catch (err) {
        toast.error(`保存自动策略失败：${err instanceof Error ? err.message : String(err)}`, {
          duration: Infinity,
        });
      } finally {
        setAutomationBusy(false);
      }
    },
    [onRefreshGlobal],
  );

  useEffect(() => {
    void loadRuntime();
    void loadAutomation();
  }, [loadRuntime, loadAutomation]);

  useEffect(() => {
    if (window.location.hash === '#service-tun') {
      window.setTimeout(() => {
        document.getElementById('service-tun')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }, 60);
    }
  }, []);

  return (
    <div className="space-y-4 max-w-[920px] min-w-0">
      <KernelSettingsCard
        kernelStatus={kernelStatus}
        sysProxy={sysProxy}
        runtime={runtime}
        automation={automation}
        automationBusy={automationBusy}
        onUpdateAutomation={handleUpdateAutomation}
        onRefreshGlobal={onRefreshGlobal}
        onPortConflict={onPortConflict}
      />

      <ServiceTunCard
        serviceStatus={serviceStatus}
        tunPending={tunPending}
        onToggleTun={onToggleTun}
        onRefreshGlobal={onRefreshGlobal}
      />

      <DetectionCard />

      <AssetsCard runtime={runtime} onRuntimeChanged={() => void loadRuntime()} />

      <AppearanceCard
        theme={theme}
        density={density}
        onThemeChange={onThemeChange}
        onDensityChange={onDensityChange}
        proMode={proMode}
        onProModeChange={onProModeChange}
        automation={automation}
        automationBusy={automationBusy}
        onUpdateAutomation={handleUpdateAutomation}
        zashboardUrl={zashboardUrl}
        runtime={runtime}
        onOpenWizard={onOpenWizard}
      />
    </div>
  );
}
