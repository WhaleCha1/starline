import { useEffect, useRef, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { Cpu, Play, RefreshCw, RotateCcw, Square } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type {
  AutomationSettingsResponse,
  KernelStatusResponse,
  PortStrategy,
  RuntimeConfigResponse,
  SysProxyStatusResponse,
  UpdateAutomationSettingsRequest,
} from '../../types';
import { cn } from '../../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../../components/ui';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';

export interface KernelSettingsCardProps {
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  runtime: RuntimeConfigResponse | null;
  automation?: AutomationSettingsResponse | null;
  automationBusy?: boolean;
  onUpdateAutomation?: (patch: UpdateAutomationSettingsRequest) => Promise<void>;
  onRefreshGlobal: () => void;
  onPortConflict: (port: number) => void;
}

export function KernelSettingsCard({
  kernelStatus,
  runtime,
  automation = null,
  automationBusy = false,
  onUpdateAutomation,
  onRefreshGlobal,
  onPortConflict,
}: KernelSettingsCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [portInput, setPortInput] = useState('');
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);
  const lastUpstreamPortRef = useRef<number | null>(null);

  const stateMeta: Record<
    string,
    { label: string; tone: 'ok' | 'warn' | 'err' | 'neutral' | 'accent' }
  > = {
    running: { label: t('nav.badge.running'), tone: 'ok' },
    starting: { label: tr('启动中', 'Starting'), tone: 'accent' },
    stopped: { label: tr('未启动', 'Stopped'), tone: 'neutral' },
    degraded: { label: tr('已熔断', 'Degraded'), tone: 'err' },
    external: { label: t('topbar.status.external'), tone: 'accent' },
  };

  const upstreamPort =
    typeof automation?.preferred_port === 'number' && automation.preferred_port > 0
      ? automation.preferred_port
      : typeof kernelStatus?.mixed_port === 'number' && kernelStatus.mixed_port > 0
        ? kernelStatus.mixed_port
        : null;

  useEffect(() => {
    if (upstreamPort !== null && lastUpstreamPortRef.current !== upstreamPort && !portConfirmOpen) {
      setPortInput(String(upstreamPort));
      lastUpstreamPortRef.current = upstreamPort;
    }
  }, [upstreamPort, portConfirmOpen]);

  const handleKernelAction = async (action: 'start' | 'stop' | 'restart' | 'reload') => {
    setKernelBusy(action);
    try {
      if (action === 'start') await api.kernelStart();
      else if (action === 'stop') await api.kernelStop();
      else if (action === 'restart') await api.kernelRestart();
      else await api.kernelReload();
      const labelMap = {
        start: t('toast.kernelStarted'),
        stop: tr('内核已停止', 'Kernel stopped'),
        restart: tr('内核已重启', 'Kernel restarted'),
        reload: tr('配置已重载', 'Config reloaded'),
      };
      toast.success(labelMap[action]);
      onRefreshGlobal();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict(conflictPort);
        return;
      }
      toast.error(
        tr(
          `内核操作失败：${err instanceof Error ? err.message : String(err)}`,
          `Kernel action failed: ${err instanceof Error ? err.message : String(err)}`,
        ),
        { duration: Infinity },
      );
    } finally {
      setKernelBusy(null);
    }
  };

  const handleOpenPortConfirm = () => {
    const port = Math.trunc(Number(portInput));
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error(t('portConflict.invalidPort'));
      return;
    }
    setPortConfirmOpen(true);
  };

  const handleSwitchPort = async () => {
    const port = Math.trunc(Number(portInput));
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error(t('portConflict.invalidPort'));
      return;
    }
    setKernelBusy('port');
    try {
      const res = await api.kernelSwitchPort(port);
      if (onUpdateAutomation && automation?.preferred_port !== port) {
        await onUpdateAutomation({ preferred_port: port });
      }
      lastUpstreamPortRef.current = res.port ?? port;
      setPortInput(String(res.port ?? port));
      toast.success(
        res.sysproxy_updated
          ? t('toast.portSwitchedWithSysproxy', { port: res.port ?? port })
          : t('toast.portSwitched', { port: res.port ?? port }),
      );
      setPortConfirmOpen(false);
      onRefreshGlobal();
    } catch (err) {
      toast.error(
        tr(
          `切换端口失败：${err instanceof Error ? err.message : String(err)}`,
          `Failed to switch port: ${err instanceof Error ? err.message : String(err)}`,
        ),
        { duration: Infinity },
      );
    } finally {
      setKernelBusy(null);
    }
  };

  const handleRollback = async () => {
    setRollbackPending(true);
    setRollbackError(null);
    try {
      await api.rollbackConfig();
      toast.success(tr('已回滚至最近可用备份并重载', 'Rolled back to last known good config and reloaded'));
      setRollbackOpen(false);
      onRefreshGlobal();
    } catch (err) {
      setRollbackError(err instanceof Error ? err.message : String(err));
    } finally {
      setRollbackPending(false);
    }
  };

  const kMeta = stateMeta[kernelStatus?.state ?? 'stopped'] ?? {
    label: kernelStatus?.state ?? t('common.unknown'),
    tone: 'neutral' as const,
  };
  const canManageLifecycle = Boolean(kernelStatus?.capabilities?.manage_lifecycle);
  const proxyUrl =
    kernelStatus?.mixed_proxy_url ||
    kernelStatus?.proxy_url ||
    runtime?.mixed_proxy_url ||
    (runtime?.mixed_port ? `http://127.0.0.1:${runtime.mixed_port}` : 'http://127.0.0.1:7897');
  const portStrategy: PortStrategy = automation?.port_strategy ?? kernelStatus?.port_strategy ?? 'auto_fallback';
  const autoStartKernel = automation?.auto_start_kernel ?? true;
  const autoEnableSysProxy = automation?.auto_enable_sysproxy ?? false;
  const autoEnableTun = automation?.auto_enable_tun ?? false;
  const autoUpdateProfiles = automation?.auto_update_profiles ?? true;
  const defaultIntervalMin = automation?.default_update_interval_min ?? 720;

  return (
    <>
      <Panel id="kernel-ports" padding="md" className="h-auto space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<Cpu className="h-4 w-4" />}
          title={t('settings.kernel.title')}
          subtitle={t('settings.kernel.subtitle')}
          meta={
            <Badge tone={kMeta.tone} size="xs" dot>
              {kMeta.label}
            </Badge>
          }
          actions={
            <div className="flex flex-wrap items-center gap-1.5">
              {canManageLifecycle && (
                <>
                  <Button
                    variant="primary"
                    size="xs"
                    loading={kernelBusy === 'start'}
                    disabled={kernelBusy !== null || kernelStatus?.state === 'running'}
                    onClick={() => void handleKernelAction('start')}
                    className="h-7 px-2.5 text-xs"
                  >
                    <Play className="h-3 w-3" />
                    {t('settings.kernel.start')}
                  </Button>
                  <Button
                    variant="secondary"
                    size="xs"
                    loading={kernelBusy === 'stop'}
                    disabled={kernelBusy !== null || kernelStatus?.state === 'stopped'}
                    onClick={() => void handleKernelAction('stop')}
                    className="h-7 px-2.5 text-xs"
                  >
                    <Square className="h-3 w-3" />
                    {t('settings.kernel.stop')}
                  </Button>
                  <Button
                    variant="secondary"
                    size="xs"
                    loading={kernelBusy === 'restart'}
                    disabled={kernelBusy !== null}
                    onClick={() => void handleKernelAction('restart')}
                    className="h-7 px-2.5 text-xs"
                  >
                    <RefreshCw className="h-3 w-3" />
                    {t('settings.kernel.restart')}
                  </Button>
                </>
              )}
              <Button
                variant="secondary"
                size="xs"
                loading={kernelBusy === 'reload'}
                disabled={kernelBusy !== null}
                onClick={() => void handleKernelAction('reload')}
                className="h-7 px-2.5 text-xs"
              >
                {t('settings.kernel.reload')}
              </Button>
              <Button
                variant="secondary"
                size="xs"
                disabled={kernelBusy !== null}
                onClick={() => {
                  setRollbackError(null);
                  setRollbackOpen(true);
                }}
                className="h-7 px-2.5 text-xs"
              >
                <RotateCcw className="h-3 w-3" />
                {t('settings.kernel.rollback')}
              </Button>
            </div>
          }
        />

        <dl className="grid grid-cols-1 sm:grid-cols-3 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">{tr('内核版本', 'Kernel version')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.version || '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">{tr('本地代理地址', 'Local proxy URL')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums cjk-truncate">
              {proxyUrl}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">{tr('异常重启计数', 'Restart count')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.restart_count ?? 0}
            </dd>
          </div>
        </dl>

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-xs font-medium text-text">{tr('本地代理端口', 'Local proxy port')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {tr(
                '同时作为首选监听端口与当前代理端口；修改需确认，确认后同步更新当前配置与系统代理。',
                'Used as both preferred and active proxy port. Updating requires confirmation and syncs the system proxy.',
              )}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <input
              type="number"
              min={1024}
              max={65535}
              value={portInput}
              onChange={(e) => setPortInput(e.target.value)}
              placeholder="7897"
              aria-label={tr('本地代理端口', 'Local proxy port')}
              className="h-8 w-24 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={kernelBusy === 'port'}
              disabled={!portInput.trim() || kernelBusy !== null || automationBusy}
              onClick={handleOpenPortConfirm}
            >
              {t('common.apply')}
            </Button>
          </div>
        </div>

        {/* Automation Policy Block */}
        <div className="space-y-3 border-t border-line-subtle pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="text-xs font-semibold text-text">
                {tr('启动与自动更新', 'Startup & auto-update')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '修改后立即保存；控制端口冲突策略、启动拉起与订阅定时检查。',
                  'Changes save immediately. Controls port conflict strategy, auto-start, and profile sync.',
                )}
              </p>
            </div>
            {automationBusy && <span className="text-xs text-text-3">{t('common.saving')}</span>}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">
                {tr('端口冲突策略', 'Port conflict strategy')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '智能避让会在端口被占时自动选用空闲端口并行启动，不干扰现有代理。',
                  'Auto fallback picks a free port when busy so Starline runs cleanly alongside existing proxies.',
                )}
              </p>
            </div>
            <SegmentedSwitch<PortStrategy>
              value={portStrategy}
              disabled={!onUpdateAutomation || automationBusy}
              onChange={(next) => {
                if (onUpdateAutomation) void onUpdateAutomation({ port_strategy: next });
              }}
              ariaLabel={tr('端口冲突策略', 'Port conflict strategy')}
              options={[
                { value: 'auto_fallback', label: tr('智能避让', 'Auto fallback') },
                { value: 'strict', label: tr('严格固定', 'Strict') },
              ]}
            />
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">
                {tr('启动时自动拉起内核', 'Auto-start kernel on launch')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '打开应用且已有激活订阅时，自动编译并启动本地内核。',
                  'Automatically compiles and starts the managed kernel when an active profile exists.',
                )}
              </p>
            </div>
            <Switch.Root
              checked={autoStartKernel}
              disabled={!onUpdateAutomation || automationBusy}
              onCheckedChange={(checked) => {
                if (onUpdateAutomation) void onUpdateAutomation({ auto_start_kernel: checked });
              }}
              aria-label={tr('启动时自动拉起内核', 'Auto-start kernel on launch')}
              className={cn(
                'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
                onUpdateAutomation && !automationBusy ? 'cursor-pointer' : 'cursor-not-allowed opacity-50',
                autoStartKernel ? 'bg-accent border-accent-border' : 'bg-raised border-line-strong',
              )}
            >
              <Switch.Thumb
                className={cn(
                  'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                  autoStartKernel ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                )}
              />
            </Switch.Root>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">
                {t('settings.kernel.autoSysProxyTitle')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {t('settings.kernel.autoSysProxyDesc')}
              </p>
            </div>
            <Switch.Root
              checked={autoEnableSysProxy}
              disabled={!onUpdateAutomation || automationBusy}
              onCheckedChange={(checked) => {
                if (onUpdateAutomation) void onUpdateAutomation({ auto_enable_sysproxy: checked });
              }}
              aria-label={t('settings.kernel.autoSysProxyTitle')}
              className={cn(
                'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
                onUpdateAutomation && !automationBusy ? 'cursor-pointer' : 'cursor-not-allowed opacity-50',
                autoEnableSysProxy ? 'bg-accent border-accent-border' : 'bg-raised border-line-strong',
              )}
            >
              <Switch.Thumb
                className={cn(
                  'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                  autoEnableSysProxy ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                )}
              />
            </Switch.Root>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">
                {t('settings.kernel.autoTunTitle')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {t('settings.kernel.autoTunDesc')}
              </p>
            </div>
            <Switch.Root
              checked={autoEnableTun}
              disabled={!onUpdateAutomation || automationBusy}
              onCheckedChange={(checked) => {
                if (onUpdateAutomation) void onUpdateAutomation({ auto_enable_tun: checked });
              }}
              aria-label={t('settings.kernel.autoTunTitle')}
              className={cn(
                'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
                onUpdateAutomation && !automationBusy ? 'cursor-pointer' : 'cursor-not-allowed opacity-50',
                autoEnableTun ? 'bg-accent border-accent-border' : 'bg-raised border-line-strong',
              )}
            >
              <Switch.Thumb
                className={cn(
                  'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                  autoEnableTun ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                )}
              />
            </Switch.Root>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">
                {tr('订阅定时自动更新', 'Scheduled profile updates')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '后台定期自动检查更新；失败时保留当前可用配置，不中断网络。',
                  'Periodically checks for updates in the background and keeps the active config on failure.',
                )}
              </p>
            </div>
            <div className="flex items-center gap-3 shrink-0">
              <SegmentedSwitch<string>
                value={String(defaultIntervalMin)}
                size="sm"
                disabled={!onUpdateAutomation || automationBusy || !autoUpdateProfiles}
                onChange={(val) => {
                  const v = Math.trunc(Number(val));
                  if (onUpdateAutomation && v > 0) {
                    void onUpdateAutomation({ default_update_interval_min: v });
                  }
                }}
                ariaLabel={tr('默认更新间隔', 'Default update interval')}
                options={[
                  { value: '360', label: '6h' },
                  { value: '720', label: '12h' },
                  { value: '1440', label: '24h' },
                ]}
              />
              <Switch.Root
                checked={autoUpdateProfiles}
                disabled={!onUpdateAutomation || automationBusy}
                onCheckedChange={(checked) => {
                  if (onUpdateAutomation) void onUpdateAutomation({ auto_update_profiles: checked });
                }}
                aria-label={tr('订阅定时自动更新', 'Scheduled profile updates')}
                className={cn(
                  'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
                  onUpdateAutomation && !automationBusy ? 'cursor-pointer' : 'cursor-not-allowed opacity-50',
                  autoUpdateProfiles ? 'bg-accent border-accent-border' : 'bg-raised border-line-strong',
                )}
              >
                <Switch.Thumb
                  className={cn(
                    'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                    autoUpdateProfiles ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                  )}
                />
              </Switch.Root>
            </div>
          </div>
        </div>

        {kernelStatus?.last_error && (
          <details className="rounded-lg bg-sunken px-3 py-2 text-xs text-text-3">
            <summary className="cursor-pointer font-medium text-text-2 select-none">
              {tr('详情（最近内核错误）', 'Details (last kernel error)')}
            </summary>
            <p className="mt-1.5 font-mono text-err break-all max-w-[68ch]">{kernelStatus.last_error}</p>
          </details>
        )}

        <div className="border-t border-line-subtle pt-3">
          <ProxyEnvCopy compact proxyUrl={proxyUrl} />
        </div>
      </Panel>

      <ConfirmAction
        open={portConfirmOpen}
        onOpenChange={setPortConfirmOpen}
        title={tr(
          `确认将本地代理端口设为 ${portInput}`,
          `Set local proxy port to ${portInput}?`,
        )}
        tone="warn"
        pending={kernelBusy === 'port'}
        confirmLabel={t('portConflict.confirm')}
        cancelLabel={t('common.cancel')}
        description={t('portConflict.impact')}
        impact={tr(
          '正在经由旧端口的长连接将短暂中断并自动重连。',
          'Long-lived connections on the previous port will briefly disconnect and reconnect.',
        )}
        onConfirm={handleSwitchPort}
      />

      <ConfirmAction
        open={rollbackOpen}
        onOpenChange={setRollbackOpen}
        title={t('settings.kernel.rollback')}
        tone="warn"
        pending={rollbackPending}
        error={rollbackError}
        confirmLabel={t('common.confirm')}
        cancelLabel={t('common.cancel')}
        description={tr(
          '将用最近可用备份覆盖当前配置并立即重载内核。',
          'Overwrites the active config with the last known good backup and reloads the kernel.',
        )}
        impact={tr(
          '仅恢复配置内容，不影响本地历史数据。',
          'Only restores config content; local historical data is unaffected.',
        )}
        onConfirm={handleRollback}
      />
    </>
  );
}
