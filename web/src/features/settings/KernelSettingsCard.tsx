import { useState } from 'react';
import { Cpu, Play, RefreshCw, RotateCcw, Square } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type {
  AutomationSettingsResponse,
  KernelStatusResponse,
  PortStrategy,
  SysProxyStatusResponse,
  UpdateAutomationSettingsRequest,
} from '../../types';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  SegmentedSwitch,
  SettingRow,
  Switch,
} from '../../components/ui';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';
import { KernelSetup } from '../../components/KernelSetup';

export interface KernelSettingsCardProps {
  portable: boolean;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  proxyUrl: string;
  onPortChanged: () => void;
  automation?: AutomationSettingsResponse | null;
  automationError?: string | null;
  automationBusy?: boolean;
  automationLoading: boolean;
  onRetryAutomation?: () => void;
  onUpdateAutomation?: (patch: UpdateAutomationSettingsRequest) => Promise<void>;
  onRefreshGlobal: () => void;
  onPortConflict: (port: number) => void;
}

export function KernelSettingsCard({
  portable,
  kernelStatus,
  proxyUrl,
  onPortChanged,
  automation = null,
  automationError = null,
  automationBusy = false,
  automationLoading,
  onRetryAutomation,
  onUpdateAutomation,
  onRefreshGlobal,
  onPortConflict,
}: KernelSettingsCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [kernelReady, setKernelReady] = useState(false);
  const [portDraft, setPortDraft] = useState<string | null>(null);
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);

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

  const portInput = portDraft ?? String(upstreamPort ?? '');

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
        { duration: 8000 },
      );
    } finally {
      setKernelBusy(null);
    }
  };

  const handleOpenPortConfirm = () => {
    const port = /^\d+$/.test(portInput) ? Number(portInput) : NaN;
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error(t('portConflict.invalidPort'));
      return;
    }
    setPortConfirmOpen(true);
  };

  const handleSwitchPort = async () => {
    const port = /^\d+$/.test(portInput) ? Number(portInput) : NaN;
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error(t('portConflict.invalidPort'));
      return;
    }
    setKernelBusy('port');
    try {
      const res = await api.kernelSwitchPort(port);
      // The switch endpoint already persists the preferred port and syncs owned system proxies.
      onPortChanged();
      setPortDraft(null);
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
        { duration: 8000 },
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

  const kMeta = stateMeta[kernelStatus?.state ?? 'unknown'] ?? {
    label: kernelStatus?.state ?? t('common.unknown'),
    tone: 'neutral' as const,
  };
  const canManageLifecycle = Boolean(kernelStatus?.capabilities?.manage_lifecycle);
  const launchAtLogin = Boolean(automation?.launch_at_login);
  const launchAtLoginSupported = automation?.launch_at_login_supported !== false;
  const automationDisabled = automationBusy || automationLoading || kernelBusy !== null;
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
          className="[&>div:first-child]:basis-72 [&>div:last-child]:max-w-full"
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
                    size="sm"
                    loading={kernelBusy === 'start'}
                    disabled={!kernelReady || kernelBusy !== null || kernelStatus?.state === 'running' || kernelStatus?.state === 'starting'}
                    onClick={() => void handleKernelAction('start')}
                  >
                    <Play className="h-3.5 w-3.5" />
                    {t('settings.kernel.start')}
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    loading={kernelBusy === 'stop'}
                    disabled={kernelBusy !== null || kernelStatus?.state === 'stopped'}
                    onClick={() => void handleKernelAction('stop')}
                  >
                    <Square className="h-3.5 w-3.5" />
                    {t('settings.kernel.stop')}
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    loading={kernelBusy === 'restart'}
                    disabled={!kernelReady || kernelBusy !== null}
                    onClick={() => void handleKernelAction('restart')}
                  >
                    <RefreshCw className="h-3.5 w-3.5" />
                    {t('settings.kernel.restart')}
                  </Button>
                </>
              )}
              <Button
                variant="secondary"
                size="sm"
                loading={kernelBusy === 'reload'}
                disabled={kernelBusy !== null}
                onClick={() => void handleKernelAction('reload')}
              >
                {t('settings.kernel.reload')}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={kernelBusy !== null}
                onClick={() => {
                  setRollbackError(null);
                  setRollbackOpen(true);
                }}
              >
                <RotateCcw className="h-3.5 w-3.5" />
                {t('settings.kernel.rollback')}
              </Button>
            </div>
          }
        />

        <KernelSetup onChange={setKernelReady} onInstalled={onRefreshGlobal} disabled={kernelBusy !== null} />

        <dl className="grid grid-cols-1 sm:grid-cols-3 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-xs text-text-3">{tr('内核版本', 'Kernel version')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.version || '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-xs text-text-3">{tr('本地代理地址', 'Local proxy URL')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums cjk-truncate">
              {proxyUrl || '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-xs text-text-3">{tr('异常重启计数', 'Restart count')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.restart_count ?? '—'}
            </dd>
          </div>
        </dl>

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-xs font-medium text-text">{tr('本地代理端口', 'Local proxy port')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {tr(
                '确认后将切换当前端口并设为首选。仅同步由星轨接管的系统代理。',
                'Changes the current and preferred port. Only a system proxy managed by Starline is updated.',
              )}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <input
              type="number"
              min={1024}
              max={65535}
              value={portInput}
              onChange={(e) => setPortDraft(e.target.value)}
              placeholder="1024–65535"
              aria-label={tr('本地代理端口', 'Local proxy port')}
              className="h-8 w-24 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={kernelBusy === 'port'}
              disabled={!portInput.trim() || automationDisabled ||
                (Number(portInput) === kernelStatus?.mixed_port && Number(portInput) === upstreamPort)}
              onClick={handleOpenPortConfirm}
            >
              {t('common.apply')}
            </Button>
          </div>
        </div>

        {/* Automation Policy Block */}
        <div className="border-t border-line-subtle pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2 pb-2">
            <div>
              <div className="text-sm font-medium text-text">
                {tr('启动与自动更新', 'Startup & auto-update')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '以下设置修改后自动保存。',
                  'Changes below are saved automatically.',
                )}
              </p>
            </div>
            {automationBusy && <span className="text-xs text-text-3">{t('common.saving')}</span>}
          </div>

          {automationError && (
            <div
              role="alert"
              className="mb-2 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-err-border bg-err-soft px-3 py-2 text-xs text-err"
            >
              <span className="min-w-0 break-all">
                {tr(
                  `无法读取启动与更新设置：${automationError}`,
                  `Could not load automation settings: ${automationError}`,
                )}
              </span>
              {onRetryAutomation && (
                <Button variant="secondary" size="xs" onClick={onRetryAutomation}>
                  {t('common.retry')}
                </Button>
              )}
            </div>
          )}

          {!automation && !automationError && <p role="status" className="text-xs text-text-3">{t('common.loading')}</p>}
          {automation && (
            <>
              <SettingRow
                title={tr('端口冲突策略', 'Port conflict strategy')}
                description={tr(
                  '智能避让会在端口被占时自动选用空闲端口并行启动，不干扰现有代理。',
                  'Auto fallback picks a free port when busy so Starline runs cleanly alongside existing proxies.',
                )}
                control={
                  <SegmentedSwitch<PortStrategy>
                    value={portStrategy}
                    disabled={!onUpdateAutomation || automationDisabled}
                    onChange={(next) => {
                      if (onUpdateAutomation) void onUpdateAutomation({ port_strategy: next });
                    }}
                    ariaLabel={tr('端口冲突策略', 'Port conflict strategy')}
                    options={[
                      { value: 'auto_fallback', label: tr('智能避让', 'Auto fallback') },
                      { value: 'strict', label: tr('严格固定', 'Strict') },
                    ]}
                  />
                }
              />

              {/* Launch at Login */}
              <SettingRow
                title={tr('开机静默自启', 'Launch at login')}
                description={
                  launchAtLoginSupported
                    ? tr(
                        '登录系统后静默启动至托盘，无需管理员权限。',
                        'Starts minimized to the system tray on login without elevation.',
                      )
                    : tr(
                        '当前平台不支持开机自启设置。',
                        'Launch at login is not supported on this platform.',
                      )
                }
                control={
                  <Switch
                    checked={launchAtLogin}
                    disabled={!launchAtLoginSupported || !onUpdateAutomation || automationDisabled}
                    onCheckedChange={(checked) => {
                      if (onUpdateAutomation) void onUpdateAutomation({ launch_at_login: checked });
                    }}
                    ariaLabel={tr('开机静默自启', 'Launch at login')}
                  />
                }
              />

              <SettingRow
                title={tr('启动时自动拉起内核', 'Auto-start kernel on launch')}
                description={tr(
                  '打开应用且已有激活订阅时，自动编译并启动本地内核。',
                  'Automatically compiles and starts the managed kernel when an active profile exists.',
                )}
                control={
                  <Switch
                    checked={autoStartKernel}
                    disabled={!onUpdateAutomation || automationDisabled}
                    onCheckedChange={(checked) => {
                      if (onUpdateAutomation) void onUpdateAutomation({ auto_start_kernel: checked });
                    }}
                    ariaLabel={tr('启动时自动拉起内核', 'Auto-start kernel on launch')}
                  />
                }
              />

              <SettingRow
                title={t('settings.kernel.autoSysProxyTitle')}
                description={t('settings.kernel.autoSysProxyDesc')}
                control={
                  <Switch
                    checked={autoEnableSysProxy}
                    disabled={!onUpdateAutomation || automationDisabled}
                    onCheckedChange={(checked) => {
                      if (onUpdateAutomation) void onUpdateAutomation({ auto_enable_sysproxy: checked });
                    }}
                    ariaLabel={t('settings.kernel.autoSysProxyTitle')}
                  />
                }
              />

              {!portable && (
                <SettingRow
                  title={t('settings.kernel.autoTunTitle')}
                  description={t('settings.kernel.autoTunDesc')}
                  control={
                    <Switch
                      checked={autoEnableTun}
                      disabled={!onUpdateAutomation || automationDisabled}
                      onCheckedChange={(checked) => {
                        if (onUpdateAutomation) void onUpdateAutomation({ auto_enable_tun: checked });
                      }}
                      ariaLabel={t('settings.kernel.autoTunTitle')}
                    />
                  }
                />
              )}

              <SettingRow
                title={tr('订阅定时自动更新', 'Scheduled profile updates')}
                description={tr(
                  '开关控制所有订阅的定时更新。默认间隔仅用于新建订阅，已有订阅保留各自的间隔。',
                  'The switch controls scheduled updates for all profiles. The default interval applies only to new profiles. Existing profiles keep their own intervals.',
                )}
                control={
                  <div className="flex items-center gap-3 shrink-0">
                    <SegmentedSwitch<string>
                      value={String(defaultIntervalMin)}
                      size="sm"
                      disabled={!onUpdateAutomation || automationDisabled || !autoUpdateProfiles}
                      onChange={(val) => {
                        const v = Math.trunc(Number(val));
                        if (onUpdateAutomation && v > 0) {
                          void onUpdateAutomation({ default_update_interval_min: v });
                        }
                      }}
                      ariaLabel={tr('新建订阅的默认更新间隔', 'Default update interval for new profiles')}
                      options={[
                        { value: '360', label: '6h' },
                        { value: '720', label: '12h' },
                        { value: '1440', label: '24h' },
                      ]}
                    />
                    <Switch
                      checked={autoUpdateProfiles}
                      disabled={!onUpdateAutomation || automationDisabled}
                      onCheckedChange={(checked) => {
                        if (onUpdateAutomation) void onUpdateAutomation({ auto_update_profiles: checked });
                      }}
                      ariaLabel={tr('订阅定时自动更新', 'Scheduled profile updates')}
                    />
                  </div>
                }
              />
            </>
          )}
        </div>

        {kernelStatus?.last_error && (
          <details className="rounded-lg bg-sunken px-3 py-2 text-xs text-text-3">
            <summary className="cursor-pointer font-medium text-text-2 select-none">
              {tr('详情（最近内核错误）', 'Details (last kernel error)')}
            </summary>
            <p className="mt-1.5 font-mono text-err break-all max-w-[68ch]">{kernelStatus.last_error}</p>
          </details>
        )}

        {proxyUrl && (
          <div className="border-t border-line-subtle pt-3">
            <ProxyEnvCopy compact proxyUrl={proxyUrl} />
          </div>
        )}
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
        description={tr(
          '仅当系统代理由星轨管理时，才会同步它的端口。',
          'The system proxy port changes only if Starline manages it.',
        )}
        impact={tr(
          '使用旧端口的连接可能中断，手动设置的终端代理需要重新配置。',
          'Connections using the old port may drop. Update any manually configured terminal proxies.',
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
