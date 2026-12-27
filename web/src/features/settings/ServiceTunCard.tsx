import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  ArrowUpCircle,
  Copy,
  Download,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type { ServiceStatusResponse } from '../../types';
import { cn } from '../../lib/format';
import { Badge, Button, ConfirmAction, Panel, PanelHeader, Switch } from '../../components/ui';

export interface ServiceTunCardProps {
  serviceStatus?: ServiceStatusResponse | null;
  serviceStatusFailed?: boolean;
  tunPending?: boolean;
  onToggleTun?: (enabled: boolean) => Promise<void>;
  onRefreshGlobal: () => void;
}

export function ServiceTunCard({
  serviceStatus,
  serviceStatusFailed = false,
  tunPending = false,
  onToggleTun,
  onRefreshGlobal,
}: ServiceTunCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [uwpFamily, setUwpFamily] = useState('');
  const [uwpBusy, setUwpBusy] = useState(false);
  const [uwpResult, setUwpResult] = useState<{ ok: boolean; text: string } | null>(null);

  const [upgradeVersion, setUpgradeVersion] = useState('');
  const [upgradeConfirmOpen, setUpgradeConfirmOpen] = useState(false);
  const [upgradePending, setUpgradePending] = useState(false);
  const [upgradeError, setUpgradeError] = useState<string | null>(null);
  const [upgradeSuccess, setUpgradeSuccess] = useState<string | null>(null);

  const [installConfirmOpen, setInstallConfirmOpen] = useState(false);
  const [installPending, setInstallPending] = useState(false);
  const [installError, setInstallError] = useState<string | null>(null);
  const [autoEnableTunAfterInstall, setAutoEnableTunAfterInstall] = useState(false);

  const [uninstallConfirmOpen, setUninstallConfirmOpen] = useState(false);
  const [uninstallPending, setUninstallPending] = useState(false);
  const [uninstallError, setUninstallError] = useState<string | null>(null);

  const [reconnectPending, setReconnectPending] = useState(false);

  useEffect(() => {
    if (!serviceStatusFailed) return;
    // A recovered service may have different capabilities. Require a fresh confirmation.
    setInstallConfirmOpen(false);
    setUninstallConfirmOpen(false);
    setUpgradeConfirmOpen(false);
  }, [serviceStatusFailed]);

  if (serviceStatusFailed || !serviceStatus) {
    return (
      <Panel id="service-tun" padding="md" className="space-y-4 scroll-mt-16">
        <PanelHeader icon={<ShieldCheck className="h-4 w-4" />} title={t('settings.service.title')} />
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p role="status" className="text-sm text-text-2">
            {serviceStatusFailed ? t('settings.service.statusFailed') : t('common.loading')}
          </p>
          {serviceStatusFailed && (
            <Button variant="secondary" size="sm" onClick={onRefreshGlobal}>
              <RefreshCw className="h-3.5 w-3.5" />
              {t('common.retry')}
            </Button>
          )}
        </div>
      </Panel>
    );
  }

  if (serviceStatus.state === 'portable') {
    return (
      <Panel id="service-tun" padding="md" className="space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<ShieldCheck className="h-4 w-4" />}
          title={t('settings.service.title')}
          meta={<Badge tone="neutral" size="xs">{tr('便携版', 'Portable')}</Badge>}
        />
        <div className="space-y-1.5 border-t border-line-subtle pt-4">
          <p className="text-sm font-medium text-text">{tr('使用 TUN 需要安装版', 'TUN requires the installed edition')}</p>
          <p className="max-w-[68ch] text-sm text-text-2">
            {tr(
              '便携版可以使用系统代理，但不会连接电脑上已有的增强服务。',
              'Portable mode supports the system proxy and leaves existing Windows services untouched.',
            )}
          </p>
          <p className="max-w-[68ch] text-xs text-text-3">
            {tr(
              '两个版本默认分开保存配置。切换后，请在安装版中导入订阅或配置文件，再检查增强服务的连接状态。',
              'The editions store settings separately by default. Import your subscription or profile in the installed app, then check the service connection.',
            )}
          </p>
        </div>
      </Panel>
    );
  }

  const serviceAvailable = Boolean(serviceStatus?.available);
  const serviceConnected = Boolean(serviceStatus?.connected);
  const serviceTunEnabled = Boolean(serviceStatus?.tun_enabled);
  const canOneClickInstall = Boolean(serviceStatus?.can_one_click_install);
  const svcExeFound = serviceStatus?.svc_exe_found;
  const kernelExeFound = serviceStatus?.kernel_exe_found;
  const rawInstallHint = serviceStatus?.install_hint?.trim() || '';
  const hintLooksLikeCmd =
    rawInstallHint !== '' &&
    rawInstallHint.length <= 64 &&
    /^[A-Za-z0-9_.\-\\/ ]+$/.test(rawInstallHint) &&
    rawInstallHint.includes('starline-svc');
  const installCmd = hintLooksLikeCmd ? rawInstallHint : 'starline-svc.exe install';
  const installNote = !hintLooksLikeCmd && rawInstallHint ? rawInstallHint : '';
  const uninstallCmd = 'starline-svc.exe uninstall';

  const handleInstallService = async () => {
    setInstallPending(true);
    setInstallError(null);
    try {
      const res = await api.serviceInstall();
      setInstallConfirmOpen(false);
      if (res.connected) {
        toast.success(res.message || tr('增强服务已安装并连接', 'Privileged service installed and connected'));
        if (autoEnableTunAfterInstall && onToggleTun) {
          try {
            await onToggleTun(true);
          } catch {
            // error toast handled inside onToggleTun
          }
        }
      } else {
        toast.success(
          res.message ||
            (autoEnableTunAfterInstall
              ? tr(
                  '增强服务已安装，连接就绪后可开启 TUN 增强模式',
                  'Service installed. Enable TUN once connection is ready.',
                )
              : tr(
                  '增强服务已安装，正在等待服务连接，可稍后点击「重连服务」',
                  'Service installed. Waiting for pipe connection; you can retry Reconnect later.',
                )),
        );
      }
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setInstallError(msg);
      toast.error(tr(`安装增强服务失败：${msg}`, `Failed to install service: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setInstallPending(false);
    }
  };

  const handleUninstallService = async () => {
    setUninstallPending(true);
    setUninstallError(null);
    try {
      const res = await api.serviceUninstall();
      setUninstallConfirmOpen(false);
      toast.success(
        res.message ||
          tr('已卸载增强服务并平滑切回普通内核模式', 'Service uninstalled; switched back to standard mode'),
      );
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUninstallError(msg);
      toast.error(tr(`卸载增强服务失败：${msg}`, `Failed to uninstall service: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setUninstallPending(false);
    }
  };

  const handleReconnectService = async () => {
    setReconnectPending(true);
    try {
      const res = await api.serviceReconnect();
      if (res.connected) {
        toast.success(res.message || tr('已成功连接增强服务', 'Connected to privileged service'));
      } else {
        toast.warning(
          res.message ||
            tr('暂未检测到运行中的增强服务管道', 'No running service pipe detected yet'),
        );
      }
      onRefreshGlobal();
    } catch (err) {
      toast.error(
        tr(
          `重新连接服务失败：${err instanceof Error ? err.message : String(err)}`,
          `Failed to reconnect service: ${err instanceof Error ? err.message : String(err)}`,
        ),
        { duration: 8000 },
      );
    } finally {
      setReconnectPending(false);
    }
  };

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(cmd);
      toast.success(t('common.copied'));
    } catch {
      toast.error(tr('复制失败，请手动选中复制', 'Copy failed; please copy manually'));
    }
  };

  const handleUwpExempt = async () => {
    setUwpBusy(true);
    setUwpResult(null);
    try {
      const family = uwpFamily.trim();
      const res = await api.uwpExempt(
        family ? { package_family: family, enable: true } : { enable: true },
      );
      const text =
        res.message ||
        (family
          ? tr(`已为 ${family} 提交回环豁免请求。`, `Submitted loopback exemption for ${family}.`)
          : tr('已提交商店应用回环豁免请求。', 'Submitted UWP loopback exemption request.'));
      setUwpResult({ ok: true, text });
      toast.success(tr('回环豁免已执行', 'Loopback exemption applied'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUwpResult({ ok: false, text: msg });
      toast.error(tr(`执行回环豁免失败：${msg}`, `Loopback exemption failed: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setUwpBusy(false);
    }
  };

  const semverValid = /^v?\d+\.\d+\.\d+(?:[-+][A-Za-z0-9.-]+)?$/.test(upgradeVersion.trim());

  const handleOpenUpgradeConfirm = () => {
    if (!semverValid) {
      setUpgradeError(
        tr(
          '请输入合法的锁定版本号（例如 v1.19.35），禁止传入 URL 或文件路径。',
          'Enter a valid pinned semver tag (e.g. v1.19.35). URLs and file paths are rejected.',
        ),
      );
      return;
    }
    setUpgradeError(null);
    setUpgradeSuccess(null);
    setUpgradeConfirmOpen(true);
  };

  const handleConfirmUpgrade = async () => {
    const v = upgradeVersion.trim();
    setUpgradePending(true);
    setUpgradeError(null);
    try {
      const res = await api.upgradeKernel({ version: v, confirm: true });
      const finalVer = res.version || v;
      setUpgradeSuccess(
        tr(
          `已完成签名校验并升级内核至 ${finalVer}${res.backup_path ? '（旧版本已备份，支持自动回滚）' : ''}。`,
          `Verified signature and upgraded kernel to ${finalVer}${res.backup_path ? ' (previous version backed up)' : ''}.`,
        ),
      );
      setUpgradeConfirmOpen(false);
      toast.success(tr(`内核已升级至 ${finalVer}`, `Kernel upgraded to ${finalVer}`));
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUpgradeError(msg);
      toast.error(tr(`内核升级失败：${msg}`, `Kernel upgrade failed: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setUpgradePending(false);
    }
  };

  return (
    <>
      <Panel id="service-tun" padding="md" className="h-auto space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<ShieldCheck className="h-4 w-4" />}
          title={t('settings.service.title')}
          subtitle={t('settings.service.subtitle')}
          meta={
            <div className="flex items-center gap-1.5">
              <Badge
                tone={serviceAvailable ? (serviceConnected ? 'ok' : 'warn') : 'neutral'}
                size="xs"
                dot
              >
                {serviceAvailable
                  ? serviceConnected
                    ? tr('服务已连接', 'Connected')
                    : tr('服务未就绪', 'Disconnected')
                  : tr('服务不可用', 'Service unavailable')}
              </Badge>
              {serviceStatus?.kernel_version && (
                <span className="font-mono text-xs text-text-3 tabular-nums">
                  {serviceStatus.kernel_version}
                </span>
              )}
            </div>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-sm font-medium text-text">{t('settings.service.tunToggle')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {serviceAvailable
                ? tr(
                    '通过增强服务接管系统虚拟网卡流量，免去每次手动授权。',
                    'Routes virtual adapter traffic through the privileged service without repeated prompts.',
                  )
                : canOneClickInstall
                  ? tr(
                      '一键安装增强服务后即可直接开启 TUN 模式，无需重启应用。',
                      'Install the privileged service once to toggle TUN without restarting Starline.',
                    )
                  : tr(
                      '请检查增强服务和内核是否就绪，再尝试连接。',
                      'Check the service and kernel before reconnecting.',
                    )}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <Switch
              checked={serviceAvailable ? serviceTunEnabled : false}
              disabled={!serviceAvailable || tunPending || !onToggleTun}
              onCheckedChange={(checked) => {
                if (onToggleTun) void onToggleTun(checked);
              }}
              ariaLabel={t('settings.service.tunToggle')}
            />
            <span className="font-mono text-xs text-text-3 w-12 text-right">
              {!serviceAvailable
                ? tr('不可用', 'N/A')
                : tunPending
                  ? tr('切换中', '...')
                  : serviceTunEnabled
                    ? t('common.on')
                    : t('common.off')}
            </span>
          </div>
        </div>

        {/* One-click Install / Reconnect / Uninstall Control Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-xs font-medium text-text">
              {serviceAvailable
                ? serviceConnected
                  ? tr('增强服务已就绪', 'Privileged service is ready')
                  : tr('增强服务已安装但未连接', 'Service installed but not connected')
                : canOneClickInstall
                  ? tr('检测到本地服务组件，可一键安装', 'Local service binary detected')
                  : tr('未检测到可一键安装的服务组件', 'Service binary not detected')}
            </div>
            <p className="text-xs text-text-3 leading-relaxed max-w-[68ch]">
              {serviceAvailable
                ? serviceConnected
                  ? tr(
                      '若遇到其他代理或虚拟网卡冲突，请先退出旧客户端再开启 TUN。卸载时将平滑切回普通内核模式。',
                      'Exit other VPN/TUN clients before enabling TUN. Uninstalling falls back cleanly to standard mode.',
                    )
                  : tr(
                      '可尝试点击「重连服务」主动重探管道，无需重启应用。',
                      'Click Reconnect to probe the named pipe without restarting the app.',
                    )
                : canOneClickInstall
                  ? tr(
                      '点击后仅触发一次系统授权确认，自动将服务与内核复制至受保护目录并连接。',
                      'Triggers a single UAC prompt to install the service and kernel into a protected directory.',
                    )
                  : tr(
                      `组件检测：服务程序 ${svcExeFound === false ? '缺失' : '未确认'} · 内核程序 ${kernelExeFound === false ? '缺失' : '未确认'}。请先补全核心文件或使用下方命令安装。`,
                      `Check: service ${svcExeFound === false ? 'missing' : 'unknown'} · kernel ${kernelExeFound === false ? 'missing' : 'unknown'}. Restore binaries or use the CLI below.`,
                    )}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2 shrink-0">
            {!serviceAvailable && canOneClickInstall && (
              <Button
                variant="primary"
                size="sm"
                loading={installPending}
                disabled={reconnectPending}
                onClick={() => {
                  setInstallError(null);
                  setAutoEnableTunAfterInstall(false);
                  setInstallConfirmOpen(true);
                }}
              >
                <Download className="h-3.5 w-3.5" />
                {t('settings.service.install')}
              </Button>
            )}
            {(!serviceAvailable || !serviceConnected) && (
              <Button
                variant="secondary"
                size="sm"
                loading={reconnectPending}
                disabled={installPending}
                onClick={() => void handleReconnectService()}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                {t('settings.service.reconnect')}
              </Button>
            )}
            {serviceAvailable && (
              <Button
                variant="secondary"
                size="sm"
                loading={uninstallPending}
                disabled={tunPending}
                onClick={() => {
                  setUninstallError(null);
                  setUninstallConfirmOpen(true);
                }}
              >
                <Trash2 className="h-3.5 w-3.5" />
                {t('settings.service.uninstall')}
              </Button>
            )}
          </div>
        </div>

        <details
          open={!canOneClickInstall && !serviceAvailable}
          className="space-y-2 border-t border-line-subtle pt-3"
        >
          <summary className="cursor-pointer text-xs font-medium text-text-2 select-none hover:text-text">
            {tr('命令行备选（管理员 PowerShell）', 'CLI fallback (Admin PowerShell)')}
          </summary>
          <div className="mt-2 space-y-2">
            {installNote && (
              <p className="text-xs text-text-3 leading-relaxed max-w-[68ch]">{installNote}</p>
            )}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <div className="flex items-center justify-between gap-2 rounded-lg bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-xs text-text-3">{tr('安装服务', 'Install service')}</div>
                  <code className="block font-mono text-xs text-text cjk-truncate">{installCmd}</code>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label={tr('复制安装命令', 'Copy install command')}
                  onClick={() => void handleCopyCommand(installCmd)}
                  className="h-7 w-7 px-0 shrink-0"
                >
                  <Copy className="h-3.5 w-3.5" />
                </Button>
              </div>
              <div className="flex items-center justify-between gap-2 rounded-lg bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-xs text-text-3">{tr('卸载服务', 'Uninstall service')}</div>
                  <code className="block font-mono text-xs text-text cjk-truncate">{uninstallCmd}</code>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label={tr('复制卸载命令', 'Copy uninstall command')}
                  onClick={() => void handleCopyCommand(uninstallCmd)}
                  className="h-7 w-7 px-0 shrink-0"
                >
                  <Copy className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>
          </div>
        </details>

        <div className="flex items-start gap-2.5 rounded-lg bg-warn-soft/50 px-3.5 py-2.5 text-xs text-text-2 leading-relaxed">
          <AlertTriangle className="h-4 w-4 text-warn shrink-0 mt-0.5" />
          <p className="max-w-[68ch]">
            <span className="font-semibold text-warn">{tr('安全提示：', 'Security note: ')}</span>
            {tr(
              '当前版本尚未配置商业代码签名，Windows 首次运行或安装增强服务时可能提示未知发布者；请仅从官方发布渠道获取并核对发布页提供的校验值后继续。',
              'This build is unsigned; Windows may show an unknown publisher warning on first launch or service install. Always verify SHA-256 checksums from the official release.',
            )}
          </p>
        </div>

        <div className="space-y-2 border-t border-line-subtle pt-3">
          <div>
            <div className="text-xs font-medium text-text">{t('settings.service.uwpExempt')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {tr(
                'Windows 商店等系统应用默认无法访问本机代理端口，按需通过增强服务执行回环豁免。',
                'Microsoft Store and UWP apps block loopback by default; exempt them on demand via the service.',
              )}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={uwpFamily}
              disabled={!serviceAvailable || uwpBusy}
              onChange={(e) => setUwpFamily(e.target.value)}
              placeholder={tr('可选：应用包名（留空按默认处理）', 'Optional package family name')}
              aria-label={tr('应用包名', 'Package family name')}
              className="h-8 flex-1 min-w-[220px] rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={uwpBusy}
              disabled={!serviceAvailable}
              onClick={() => void handleUwpExempt()}
            >
              {t('settings.service.uwpExempt')}
            </Button>
          </div>
          {uwpResult && (
            <div
              className={cn(
                'rounded-md px-3 py-2 text-xs font-mono break-all',
                uwpResult.ok ? 'bg-ok-soft/60 text-ok' : 'bg-err-soft/70 text-err',
              )}
            >
              {uwpResult.text}
            </div>
          )}
        </div>
      </Panel>

      <Panel id="kernel-upgrade" padding="md" className="h-auto space-y-3">
        {(() => {
          const canUpgradeKernel = serviceStatus?.can_upgrade_kernel === true;
          return (
            <>
              <PanelHeader
                icon={<ArrowUpCircle className="h-4 w-4" />}
                title={tr('内核升级', 'Kernel upgrade')}
                subtitle={tr(
                  '仅支持锁定版本号，经增强服务执行签名校验与自动回滚。',
                  'Pinned version tags only; verified via Ed25519 signature with automatic rollback.',
                )}
                meta={
                  <Badge tone={canUpgradeKernel ? 'accent' : 'neutral'} size="xs">
                    {canUpgradeKernel
                      ? tr('签名校验与自动回滚', 'Signed & rollback-safe')
                      : serviceAvailable
                        ? tr('当前构建未启用', 'Not enabled in this build')
                        : tr('安装服务后可用', 'Requires service')}
                  </Badge>
                }
              />

              <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
                <p className="text-xs text-text-3 leading-relaxed flex-1 min-w-[220px] max-w-[68ch]">
                  {canUpgradeKernel
                    ? tr(
                        '不支持传入自定义地址或本地文件路径。预检或启动失败时将自动回滚至升级前版本。',
                        'Custom URLs and local paths are rejected. Failed upgrades roll back automatically.',
                      )
                    : serviceAvailable
                      ? tr(
                          '当前增强服务未配置签名更新清单公钥，在线升级已禁用；请通过新版安装包或手动替换内核升级。',
                          'Online kernel upgrade is disabled because no signed manifest key is configured in this service build. Update via installer release.',
                        )
                      : tr(
                          '安装增强服务并启用签名更新配置后可用。',
                          'Available after installing a privileged service build with signed updates enabled.',
                        )}
                </p>
                <div className="flex items-center gap-2 shrink-0">
                  <input
                    type="text"
                    value={upgradeVersion}
                    disabled={!canUpgradeKernel || upgradePending}
                    onChange={(e) => {
                      setUpgradeVersion(e.target.value);
                      if (upgradeError) setUpgradeError(null);
                    }}
                    placeholder={tr('例如 v1.19.35', 'e.g. v1.19.35')}
                    aria-label={tr('目标内核版本号', 'Target kernel version')}
                    className="h-8 w-36 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
                  />
                  <Button
                    variant="secondary"
                    size="sm"
                    loading={upgradePending}
                    disabled={!canUpgradeKernel || !upgradeVersion.trim()}
                    onClick={handleOpenUpgradeConfirm}
                  >
                    {tr('校验并升级', 'Verify & upgrade')}
                  </Button>
                </div>
              </div>

              {upgradeError && (
                <div role="alert" className="rounded-md bg-err-soft/70 px-3 py-2 text-xs text-err">
                  {upgradeError}
                </div>
              )}
              {upgradeSuccess && (
                <div className="rounded-md bg-ok-soft/60 px-3 py-2 text-xs text-ok">
                  {upgradeSuccess}
                </div>
              )}
            </>
          );
        })()}
      </Panel>

      <ConfirmAction
        open={installConfirmOpen}
        onOpenChange={setInstallConfirmOpen}
        title={t('settings.service.install')}
        pending={installPending}
        error={installError}
        confirmLabel={tr('授权并安装', 'Authorize & install')}
        cancelLabel={t('common.cancel')}
        description={
          <div className="space-y-3">
            <p className="max-w-[68ch]">
              {tr(
                '即将触发一次系统授权确认，安装并启动增强服务。',
                'Triggers a single UAC prompt to install and start the privileged service.',
              )}
            </p>
            <label className="flex items-center gap-2 rounded-lg bg-sunken px-3 py-2 text-xs font-medium text-text cursor-pointer select-none">
              <input
                type="checkbox"
                checked={autoEnableTunAfterInstall}
                disabled={installPending}
                onChange={(e) => setAutoEnableTunAfterInstall(e.target.checked)}
                className="h-4 w-4 rounded border-line bg-raised accent-accent cursor-pointer"
              />
              <span>{tr('安装完成后自动开启 TUN', 'Enable TUN after install')}</span>
            </label>
          </div>
        }
        impact={tr(
          '安装器会将服务与内核复制至受保护的系统目录，完成后自动连接，无需重启应用。',
          'Copies the service and kernel into a protected system folder and connects automatically.',
        )}
        onConfirm={handleInstallService}
      />

      <ConfirmAction
        open={uninstallConfirmOpen}
        onOpenChange={setUninstallConfirmOpen}
        title={t('settings.service.uninstall')}
        tone="warn"
        pending={uninstallPending}
        error={uninstallError}
        confirmLabel={tr('授权并卸载', 'Authorize & uninstall')}
        cancelLabel={t('common.cancel')}
        description={tr(
          '即将先关闭 TUN 增强模式，再触发一次系统授权确认卸载增强服务并清理系统目录。',
          'Disables TUN first, then requests UAC elevation to uninstall the service and clean up.',
        )}
        impact={tr(
          '卸载后将自动平滑切回普通模式，系统代理功能不受影响。',
          'Smoothly falls back to standard mode; system proxy remains functional.',
        )}
        onConfirm={handleUninstallService}
      />

      <ConfirmAction
        open={upgradeConfirmOpen}
        onOpenChange={setUpgradeConfirmOpen}
        title={tr(
          `确认升级内核至 ${upgradeVersion.trim()}`,
          `Upgrade kernel to ${upgradeVersion.trim()}?`,
        )}
        tone="warn"
        pending={upgradePending}
        error={upgradeError}
        confirmLabel={tr('确认校验并升级', 'Verify & upgrade')}
        cancelLabel={t('common.cancel')}
        description={tr(
          '将由增强服务拉取官方签名清单，完成签名校验与自动回滚保护后替换内核。',
          'The service downloads the signed manifest, verifies signatures, and replaces the kernel.',
        )}
        impact={tr(
          '替换前自动备份旧版本；若预检或启动失败将自动回滚。',
          'Backs up the previous binary first and rolls back automatically if startup fails.',
        )}
        onConfirm={handleConfirmUpgrade}
      />
    </>
  );
}
