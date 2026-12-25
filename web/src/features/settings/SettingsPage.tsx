import { useCallback, useEffect, useState } from 'react';
import { toast } from 'sonner';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type {
  AutomationSettingsResponse,
  KernelStatusResponse,
  RuntimeConfigResponse,
  ServiceStatusResponse,
  SysProxyStatusResponse,
  UpdateAutomationSettingsRequest,
} from '../../types';
import type { DensityMode, ThemeMode } from '../../lib/preferences';
import { cn, DEFAULT_ZASHBOARD_URL } from '../../lib/format';
import { KernelSettingsCard } from './KernelSettingsCard';
import { ServiceTunCard } from './ServiceTunCard';
import { DetectionCard } from './DetectionCard';
import { AssetsCard } from './AssetsCard';
import { AppearanceCard } from './AppearanceCard';

type SettingsSectionId = 'appearance' | 'kernel-ports' | 'service-tun' | 'detection' | 'assets';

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
  zashboardUrl = DEFAULT_ZASHBOARD_URL,
  onRefreshGlobal,
  onOpenWizard,
  onPortConflict,
}: SettingsPageProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [runtime, setRuntime] = useState<RuntimeConfigResponse | null>(null);
  const [automation, setAutomation] = useState<AutomationSettingsResponse | null>(null);
  const [automationBusy, setAutomationBusy] = useState(false);
  const [activeSection, setActiveSection] = useState<SettingsSectionId>('appearance');

  const sections: ReadonlyArray<{ id: SettingsSectionId; label: string }> = [
    { id: 'appearance', label: t('settings.anchor.appearance') },
    { id: 'kernel-ports', label: t('settings.anchor.kernel') },
    { id: 'service-tun', label: t('settings.anchor.service') },
    { id: 'detection', label: t('settings.anchor.detection') },
    { id: 'assets', label: t('settings.anchor.assets') },
  ];

  const scrollToSection = useCallback((id: SettingsSectionId) => {
    setActiveSection(id);
    document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }, []);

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
        toast.success(tr('自动策略已保存', 'Automation settings saved'));
        if (patch.port_strategy !== undefined || patch.preferred_port !== undefined) {
          onRefreshGlobal();
        }
      } catch (err) {
        toast.error(
          tr(
            `保存自动策略失败：${err instanceof Error ? err.message : String(err)}`,
            `Failed to save automation settings: ${err instanceof Error ? err.message : String(err)}`,
          ),
          { duration: 8000 },
        );
      } finally {
        setAutomationBusy(false);
      }
    },
    [onRefreshGlobal, isEn],
  );

  useEffect(() => {
    void loadRuntime();
    void loadAutomation();
  }, [loadRuntime, loadAutomation]);

  useEffect(() => {
    if (window.location.hash === '#service-tun') {
      setActiveSection('service-tun');
      window.setTimeout(() => {
        document.getElementById('service-tun')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }, 60);
    } else if (window.location.hash === '#guide') {
      setActiveSection('appearance');
    } else if (window.location.hash === '#kernel-ports') {
      setActiveSection('kernel-ports');
    } else if (window.location.hash === '#detection') {
      setActiveSection('detection');
    } else if (window.location.hash === '#assets') {
      setActiveSection('assets');
    }
  }, []);

  return (
    <div className="space-y-4 max-w-[820px] min-w-0">
      <nav
        aria-label={tr('设置分区', 'Settings sections')}
        className="flex flex-wrap items-center gap-1 rounded-lg bg-sunken p-1"
      >
        {sections.map((sec) => {
          const active = activeSection === sec.id;
          return (
            <button
              key={sec.id}
              type="button"
              aria-current={active ? 'location' : undefined}
              onClick={() => scrollToSection(sec.id)}
              className={cn(
                'h-7 rounded-md px-2.5 text-xs font-medium whitespace-nowrap transition-colors cursor-pointer',
                active
                  ? 'bg-raised text-text shadow-card'
                  : 'text-text-2 hover:bg-hover/60 hover:text-text',
              )}
            >
              {sec.label}
            </button>
          );
        })}
      </nav>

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
    </div>
  );
}
