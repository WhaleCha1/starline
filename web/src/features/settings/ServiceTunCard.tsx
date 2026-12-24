import { useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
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
import type { ServiceStatusResponse } from '../../types';
import { cn } from '../../lib/format';
import { Badge, Button, ConfirmAction, Panel, PanelHeader } from '../../components/ui';

export interface ServiceTunCardProps {
  serviceStatus?: ServiceStatusResponse | null;
  tunPending?: boolean;
  onToggleTun?: (enabled: boolean) => Promise<void>;
  onRefreshGlobal: () => void;
}

export function ServiceTunCard({
  serviceStatus,
  tunPending = false,
  onToggleTun,
  onRefreshGlobal,
}: ServiceTunCardProps) {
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
  const [autoEnableTunAfterInstall, setAutoEnableTunAfterInstall] = useState(true);

  const [uninstallConfirmOpen, setUninstallConfirmOpen] = useState(false);
  const [uninstallPending, setUninstallPending] = useState(false);
  const [uninstallError, setUninstallError] = useState<string | null>(null);

  const [reconnectPending, setReconnectPending] = useState(false);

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
        toast.success(res.message || '增强服务已安装并连接');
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
              ? '增强服务已安装，连接就绪后可开启 TUN 增强模式'
              : '增强服务已安装，正在等待服务连接，可稍后点击「重新连接服务」'),
        );
      }
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setInstallError(msg);
      toast.error(`安装增强服务失败：${msg}`, { duration: Infinity });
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
      toast.success(res.message || '已卸载增强服务并平滑切回普通内核模式');
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUninstallError(msg);
      toast.error(`卸载增强服务失败：${msg}`, { duration: Infinity });
    } finally {
      setUninstallPending(false);
    }
  };

  const handleReconnectService = async () => {
    setReconnectPending(true);
    try {
      const res = await api.serviceReconnect();
      if (res.connected) {
        toast.success(res.message || '已成功连接增强服务');
      } else {
        toast.warning(res.message || '暂未检测到运行中的增强服务管道');
      }
      onRefreshGlobal();
    } catch (err) {
      toast.error(`重新连接服务失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setReconnectPending(false);
    }
  };

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard.writeText(cmd);
      toast.success('已复制命令到剪贴板');
    } catch {
      toast.error('复制失败，请手动选中复制');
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
        (family ? `已为 ${family} 提交回环豁免请求。` : '已提交商店应用回环豁免请求。');
      setUwpResult({ ok: true, text });
      toast.success('回环豁免已执行');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUwpResult({ ok: false, text: msg });
      toast.error(`执行回环豁免失败：${msg}`, { duration: Infinity });
    } finally {
      setUwpBusy(false);
    }
  };

  const semverValid = /^v?\d+\.\d+\.\d+(?:[-+][A-Za-z0-9.-]+)?$/.test(upgradeVersion.trim());

  const handleOpenUpgradeConfirm = () => {
    if (!semverValid) {
      setUpgradeError('请输入合法的锁定版本号（例如 v1.19.35），禁止传入 URL 或文件路径。');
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
        `已完成签名校验并升级内核至 ${finalVer}${res.backup_path ? `（旧版本已备份，支持自动回滚）` : ''}。`,
      );
      setUpgradeConfirmOpen(false);
      toast.success(`内核已升级至 ${finalVer}`);
      onRefreshGlobal();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUpgradeError(msg);
      toast.error(`内核升级失败：${msg}`, { duration: Infinity });
    } finally {
      setUpgradePending(false);
    }
  };

  const modeLabel = serviceAvailable ? '服务模式' : '便携模式';

  return (
    <>
      <Panel id="service-tun" padding="md" className="h-auto space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<ShieldCheck className="h-4 w-4" />}
          title="服务与 TUN"
          subtitle="管理增强服务、TUN 增强模式与应用回环豁免。"
          meta={
            <div className="flex items-center gap-1.5">
              <Badge
                tone={serviceAvailable ? (serviceConnected ? 'ok' : 'warn') : 'neutral'}
                size="xs"
                dot
              >
                {serviceAvailable
                  ? serviceConnected
                    ? '服务已连接'
                    : '服务未就绪'
                  : '未安装'}
              </Badge>
              <Badge tone="neutral" size="xs">
                {modeLabel}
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
            <div className="text-sm font-medium text-text">TUN 增强模式</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {serviceAvailable
                ? '通过增强服务接管系统虚拟网卡流量，免去每次手动授权。'
                : canOneClickInstall
                  ? '一键安装增强服务后即可直接开启 TUN 模式，无需重启应用。'
                  : '当前为便携模式，请继续使用系统代理；安装服务后可用。'}
            </p>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <Switch.Root
              checked={serviceAvailable ? serviceTunEnabled : false}
              disabled={!serviceAvailable || tunPending || !onToggleTun}
              onCheckedChange={(checked) => {
                if (onToggleTun) void onToggleTun(checked);
              }}
              aria-label="TUN 增强模式"
              className={cn(
                'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
                serviceAvailable && !tunPending ? 'cursor-pointer' : 'cursor-not-allowed opacity-50',
                serviceAvailable && serviceTunEnabled
                  ? 'bg-accent border-accent-border'
                  : 'bg-sunken border-line-strong',
              )}
            >
              <Switch.Thumb
                className={cn(
                  'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                  serviceAvailable && serviceTunEnabled
                    ? 'translate-x-[18px] bg-on-accent'
                    : 'translate-x-[2px] bg-text-3',
                )}
              />
            </Switch.Root>
            <span className="font-mono text-xs text-text-3 w-12 text-right">
              {!serviceAvailable ? '未安装' : tunPending ? '切换中' : serviceTunEnabled ? '开' : '关'}
            </span>
          </div>
        </div>

        {/* One-click Install / Reconnect / Uninstall Control Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3.5 py-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-xs font-medium text-text">
              {serviceAvailable
                ? serviceConnected
                  ? '增强服务已就绪'
                  : '增强服务已安装但未连接'
                : canOneClickInstall
                  ? '检测到本地服务组件，可一键安装'
                  : '未检测到可一键安装的服务组件'}
            </div>
            <p className="text-xs text-text-3 leading-relaxed max-w-[68ch]">
              {serviceAvailable
                ? serviceConnected
                  ? '若遇到其他代理或虚拟网卡冲突，请先退出旧客户端再开启 TUN。卸载时将平滑切回普通内核模式。'
                  : '可尝试点击「重新连接服务」主动重探管道，无需重启应用。'
                : canOneClickInstall
                  ? '点击后仅触发一次系统授权确认，自动将服务与内核复制至受保护目录并连接。'
                  : `组件检测：服务程序 ${svcExeFound === false ? '缺失' : '未确认'} · 内核程序 ${kernelExeFound === false ? '缺失' : '未确认'}。请先补全核心文件或使用下方命令安装。`}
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
                  setAutoEnableTunAfterInstall(true);
                  setInstallConfirmOpen(true);
                }}
              >
                <Download className="h-3.5 w-3.5" />
                一键安装增强服务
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
                重新连接服务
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
                卸载增强服务
              </Button>
            )}
          </div>
        </div>

        <details
          open={!canOneClickInstall && !serviceAvailable}
          className="space-y-2 border-t border-line-subtle pt-3"
        >
          <summary className="cursor-pointer text-xs font-medium text-text-2 select-none hover:text-text">
            命令行备选（管理员 PowerShell）
          </summary>
          <div className="mt-2 space-y-2">
            {installNote && (
              <p className="text-xs text-text-3 leading-relaxed max-w-[68ch]">{installNote}</p>
            )}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <div className="flex items-center justify-between gap-2 rounded-lg bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-micro text-text-3">安装服务</div>
                  <code className="block font-mono text-xs text-text cjk-truncate">{installCmd}</code>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label="复制安装命令"
                  onClick={() => void handleCopyCommand(installCmd)}
                  className="h-7 w-7 px-0 shrink-0"
                >
                  <Copy className="h-3.5 w-3.5" />
                </Button>
              </div>
              <div className="flex items-center justify-between gap-2 rounded-lg bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-micro text-text-3">卸载服务</div>
                  <code className="block font-mono text-xs text-text cjk-truncate">{uninstallCmd}</code>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label="复制卸载命令"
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
            <span className="font-semibold text-warn">安全提示：</span>
            当前版本尚未配置商业代码签名，Windows 首次运行或安装增强服务时可能提示未知发布者；请仅从官方发布渠道获取并核对发布页提供的校验值后继续。
          </p>
        </div>

        <div className="space-y-2 border-t border-line-subtle pt-3">
          <div>
            <div className="text-xs font-medium text-text">商店应用回环豁免</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              Windows 商店等系统应用默认无法访问本机代理端口，按需通过增强服务执行回环豁免。
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={uwpFamily}
              disabled={!serviceAvailable || uwpBusy}
              onChange={(e) => setUwpFamily(e.target.value)}
              placeholder="可选：应用包名（留空按默认处理）"
              aria-label="应用包名"
              className="h-8 flex-1 min-w-[220px] rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={uwpBusy}
              disabled={!serviceAvailable}
              onClick={() => void handleUwpExempt()}
            >
              执行回环豁免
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
        <PanelHeader
          icon={<ArrowUpCircle className="h-4 w-4" />}
          title="内核升级"
          subtitle="仅支持锁定版本号，经增强服务执行签名校验与自动回滚。"
          meta={
            <Badge tone={serviceAvailable ? 'accent' : 'neutral'} size="xs">
              {serviceAvailable ? '签名校验与自动回滚' : '安装服务后可用'}
            </Badge>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <p className="text-xs text-text-3 leading-relaxed flex-1 min-w-[220px] max-w-[68ch]">
            不支持传入自定义地址或本地文件路径。预检或启动失败时将自动回滚至升级前版本。
          </p>
          <div className="flex items-center gap-2 shrink-0">
            <input
              type="text"
              value={upgradeVersion}
              disabled={!serviceAvailable || upgradePending}
              onChange={(e) => {
                setUpgradeVersion(e.target.value);
                if (upgradeError) setUpgradeError(null);
              }}
              placeholder="例如 v1.19.35"
              aria-label="目标内核版本号"
              className="h-8 w-36 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={upgradePending}
              disabled={!serviceAvailable || !upgradeVersion.trim()}
              onClick={handleOpenUpgradeConfirm}
            >
              校验并升级
            </Button>
          </div>
        </div>

        {!serviceAvailable && (
          <p className="text-xs text-text-faint max-w-[68ch]">
            安装服务后可用。
          </p>
        )}
        {upgradeError && (
          <div className="rounded-md bg-err-soft/70 px-3 py-2 text-xs text-err">
            {upgradeError}
          </div>
        )}
        {upgradeSuccess && (
          <div className="rounded-md bg-ok-soft/60 px-3 py-2 text-xs text-ok">
            {upgradeSuccess}
          </div>
        )}
      </Panel>

      <ConfirmAction
        open={installConfirmOpen}
        onOpenChange={setInstallConfirmOpen}
        title="一键安装增强服务"
        pending={installPending}
        error={installError}
        confirmLabel="授权并安装"
        description={
          <div className="space-y-3">
            <p className="max-w-[68ch]">
              即将触发一次系统授权确认，安装并启动增强服务。
            </p>
            <label className="flex items-center gap-2 rounded-lg bg-sunken px-3 py-2 text-xs font-medium text-text cursor-pointer select-none">
              <input
                type="checkbox"
                checked={autoEnableTunAfterInstall}
                disabled={installPending}
                onChange={(e) => setAutoEnableTunAfterInstall(e.target.checked)}
                className="h-4 w-4 rounded border-line bg-raised accent-accent cursor-pointer"
              />
              <span>安装完成后自动开启 TUN</span>
            </label>
          </div>
        }
        impact="安装器会将服务与内核复制至受保护的系统目录，完成后自动连接，无需重启应用。"
        onConfirm={handleInstallService}
      />

      <ConfirmAction
        open={uninstallConfirmOpen}
        onOpenChange={setUninstallConfirmOpen}
        title="确认卸载增强服务"
        tone="warn"
        pending={uninstallPending}
        error={uninstallError}
        confirmLabel="授权并卸载"
        description="即将先关闭 TUN 增强模式，再触发一次系统授权确认卸载增强服务并清理系统目录。"
        impact="卸载后将自动平滑切回普通模式，系统代理功能不受影响。"
        onConfirm={handleUninstallService}
      />

      <ConfirmAction
        open={upgradeConfirmOpen}
        onOpenChange={setUpgradeConfirmOpen}
        title={`确认升级内核至 ${upgradeVersion.trim()}`}
        tone="warn"
        pending={upgradePending}
        error={upgradeError}
        confirmLabel="确认校验并升级"
        description="将由增强服务拉取官方签名清单，完成签名校验与自动回滚保护后替换内核。"
        impact="替换前自动备份旧版本；若预检或启动失败将自动回滚。"
        onConfirm={handleConfirmUpgrade}
      />
    </>
  );
}
