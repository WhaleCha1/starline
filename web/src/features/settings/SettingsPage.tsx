import { useCallback, useEffect, useRef, useState } from 'react';
import { useLocation } from 'react-router-dom';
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

function resolveTabFromHash(hash: string): SettingsSectionId {
  switch (hash) {
    case '#kernel-ports':
      return 'kernel-ports';
    case '#service-tun':
      return 'service-tun';
    case '#detection':
      return 'detection';
    case '#assets':
      return 'assets';
    case '#guide':
    case '#appearance':
    default:
      return 'appearance';
  }
}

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
  serviceStatusFailed?: boolean;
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
  serviceStatusFailed,
  tunPending = false,
  onToggleTun,
  zashboardUrl = DEFAULT_ZASHBOARD_URL,
  onRefreshGlobal,
  onOpenWizard,
  onPortConflict,
}: SettingsPageProps) {
  const { t, locale } = useI18n();
  const location = useLocation();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [runtime, setRuntime] = useState<RuntimeConfigResponse | null>(null);
  const [automation, setAutomation] = useState<AutomationSettingsResponse | null>(null);
  const [automationError, setAutomationError] = useState<string | null>(null);
  const [automationBusy, setAutomationBusy] = useState(false);
  const [activeTab, setActiveTab] = useState<SettingsSectionId>(() =>
    resolveTabFromHash(typeof window !== 'undefined' ? window.location.hash : ''),
  );

  const sections: ReadonlyArray<{ id: SettingsSectionId; label: string }> = [
    { id: 'appearance', label: t('settings.anchor.appearance') },
    { id: 'kernel-ports', label: t('settings.anchor.kernel') },
    { id: 'service-tun', label: t('settings.anchor.service') },
    { id: 'detection', label: t('settings.anchor.detection') },
    { id: 'assets', label: t('settings.anchor.assets') },
  ];

  const selectTab = useCallback((id: SettingsSectionId) => {
    setActiveTab(id);
    if (typeof window !== 'undefined') {
      const nextHash = `#${id}`;
      if (window.location.hash !== nextHash) {
        window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}${nextHash}`);
      }
    }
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
      setAutomationError(null);
    } catch (err) {
      setAutomationError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  const handleUpdateAutomation = useCallback(
    async (patch: UpdateAutomationSettingsRequest) => {
      setAutomationBusy(true);
      try {
        const res = await api.updateAutomationSettings(patch);
        setAutomation(res);
        setAutomationError(null);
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
    if (location.hash) {
      setActiveTab(resolveTabFromHash(location.hash));
    }
  }, [location.hash]);

  const tabRefs = useRef<Partial<Record<SettingsSectionId, HTMLButtonElement | null>>>({});

  return (
    <div className="space-y-4 w-full min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line-subtle pb-2.5">
        <div
          role="tablist"
          aria-label={tr('设置分区', 'Settings sections')}
          className="inline-flex max-w-full flex-wrap items-center gap-1 rounded-lg seg-track p-1"
        >
          {sections.map((sec, idx) => {
            const active = activeTab === sec.id;
            return (
              <button
                key={sec.id}
                ref={(el) => {
                  tabRefs.current[sec.id] = el;
                }}
                id={`settings-tab-${sec.id}`}
                type="button"
                role="tab"
                aria-selected={active}
                aria-controls={`settings-panel-${sec.id}`}
                tabIndex={active ? 0 : -1}
                onClick={() => selectTab(sec.id)}
                onKeyDown={(e) => {
                  let nextIdx = -1;
                  if (e.key === 'ArrowRight') nextIdx = (idx + 1) % sections.length;
                  else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + sections.length) % sections.length;
                  else if (e.key === 'Home') nextIdx = 0;
                  else if (e.key === 'End') nextIdx = sections.length - 1;
                  if (nextIdx >= 0) {
                    e.preventDefault();
                    const nextId = sections[nextIdx].id;
                    selectTab(nextId);
                    tabRefs.current[nextId]?.focus();
                  }
                }}
                className={cn(
                  'h-7 shrink-0 rounded-md px-3 text-xs font-medium whitespace-nowrap transition-colors cursor-pointer',
                  active
                    ? 'seg-thumb text-text'
                    : 'text-text-3 hover:text-text-2',
                )}
              >
                {sec.label}
              </button>
            );
          })}
        </div>
      </div>

      <div
        id={`settings-panel-${activeTab}`}
        role="tabpanel"
        aria-labelledby={`settings-tab-${activeTab}`}
        className="min-w-0"
      >
        {activeTab === 'appearance' && (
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
        )}

        {activeTab === 'kernel-ports' && (
          <KernelSettingsCard
            kernelStatus={kernelStatus}
            sysProxy={sysProxy}
            runtime={runtime}
            automation={automation}
            automationError={automationError}
            automationBusy={automationBusy}
            onRetryAutomation={() => void loadAutomation()}
            onUpdateAutomation={handleUpdateAutomation}
            onRefreshGlobal={onRefreshGlobal}
            onPortConflict={onPortConflict}
          />
        )}

        {activeTab === 'service-tun' && (
          <ServiceTunCard
            serviceStatus={serviceStatus}
            serviceStatusFailed={serviceStatusFailed}
            tunPending={tunPending}
            onToggleTun={onToggleTun}
            onRefreshGlobal={onRefreshGlobal}
          />
        )}

        {activeTab === 'detection' && <DetectionCard />}

        {activeTab === 'assets' && (
          <AssetsCard runtime={runtime} onRuntimeChanged={() => void loadRuntime()} />
        )}
      </div>
    </div>
  );
}
