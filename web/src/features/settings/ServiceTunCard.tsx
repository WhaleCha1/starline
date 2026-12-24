import { useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import {
  AlertTriangle,
  ArrowUpCircle,
  Copy,
  Download,
  Loader2,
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
        toast.success(res.message || '增强服务已安装并连接，可直接开启 TUN 增强模式');
      } else {
        toast.success(res.message || '增强服务已安装，正在等待服务连接，可稍后点击「重新连接服务」');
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
        toast.warning(res.message || '暂未检测到运行中的 starline-svc 服务管道');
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
        (family ? `已为 ${family} 提交回环豁免请求。` : '已提交 UWP 应用回环豁免请求。');
      setUwpResult({ ok: true, text });
      toast.success('UWP 回环豁免已执行');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setUwpResult({ ok: false, text: msg });
      toast.error(`执行 UWP 回环豁免失败：${msg}`, { duration: Infinity });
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
        `已完成验签并升级内核至 ${finalVer}${res.backup_path ? `（旧版本已备份至 ${res.backup_path}）` : ''}。`,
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

  return (
    <>
      <Panel id="service-tun" padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<ShieldCheck className="h-4 w-4" />}
          title="服务与 TUN"
          subtitle="管理 starline-svc 特权服务、TUN 增强模式与 UWP 应用回环豁免。"
          meta={
            <Badge
              tone={serviceAvailable ? (serviceConnected ? 'ok' : 'warn') : 'neutral'}
              size="xs"
              dot
            >
              {serviceAvailable
                ? serviceConnected
                  ? '服务已连接'
                  : '服务未就绪'
                : '未安装服务'}
            </Badge>
          }
        />

        <dl className="grid grid-cols-2 sm:grid-cols-4 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">starline-svc</dt>
            <dd className="mt-0.5 font-mono text-text">
              {serviceAvailable ? serviceStatus?.state || 'installed' : 'unavailable'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">运行模式</dt>
            <dd className="mt-0.5 font-mono text-text">
              {serviceStatus?.mode || (serviceAvailable ? 'service' : 'portable')}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">服务内核版本</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {serviceStatus?.kernel_version || '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">TUN 状态</dt>
            <dd className="mt-0.5 font-mono text-text">
              {serviceAvailable ? (serviceTunEnabled ? 'ON' : 'OFF') : '需服务'}
            </dd>
          </div>
        </dl>

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0">
            <div className="text-sm font-medium text-text">TUN 增强模式</div>
            <div className="text-xs text-text-3">
              {serviceAvailable
                ? '通过 starline-svc 接管系统虚拟网卡流量，免去每次手动 UAC 提权。'
                : canOneClickInstall
                  ? '一键安装增强服务后即可直接开启 TUN 模式，无需重启应用。'
                  : '当前为便携/未安装服务模式，请继续使用系统代理；安装 starline-svc 后可启用 TUN。'}
            </div>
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
            <span className="font-mono text-micro text-text-3 w-12 text-right">
              {!serviceAvailable ? '已禁用' : tunPending ? '切换中' : serviceTunEnabled ? '已开启' : '未开启'}
            </span>
          </div>
        </div>

        {/* One-click Install / Reconnect / Uninstall Control Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line-subtle bg-sunken/70 px-3.5 py-3">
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
            <div className="text-micro text-text-3 leading-relaxed">
              {serviceAvailable
                ? serviceConnected
                  ? '若遇到其他代理/TUN 冲突，请先退出旧客户端再开启 TUN。卸载时将平滑切回普通内核模式。'
                  : '可尝试点击「重新连接服务」主动重探管道；无需重启 Starline。'
                : canOneClickInstall
                  ? '点击后仅触发一次 Windows UAC 确认，自动将服务与内核复制至受保护目录并连接。'
                  : `组件检测：starline-svc.exe ${svcExeFound === false ? '缺失' : '未确认'} · mihomo.exe ${kernelExeFound === false ? '缺失' : '未确认'}。请先补全核心文件或使用下方命令安装。`}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2 shrink-0">
            {!serviceAvailable && canOneClickInstall && (
              <Button
                variant="primary"
                size="sm"
                disabled={installPending || reconnectPending}
                onClick={() => {
                  setInstallError(null);
                  setInstallConfirmOpen(true);
                }}
              >
                {installPending ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Download className="h-3.5 w-3.5" />
                )}
                {installPending ? '正在安装…' : '一键安装增强服务 (UAC)'}
              </Button>
            )}
            {(!serviceAvailable || !serviceConnected) && (
              <Button
                variant="secondary"
                size="sm"
                disabled={reconnectPending || installPending}
                onClick={() => void handleReconnectService()}
              >
                <RefreshCw className={cn('h-3.5 w-3.5', reconnectPending && 'animate-spin')} />
                重新连接服务
              </Button>
            )}
            {serviceAvailable && (
              <Button
                variant="secondary"
                size="sm"
                disabled={uninstallPending || tunPending}
                onClick={() => {
                  setUninstallError(null);
                  setUninstallConfirmOpen(true);
                }}
              >
                {uninstallPending ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Trash2 className="h-3.5 w-3.5" />
                )}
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
              <p className="text-micro text-text-3 leading-relaxed">{installNote}</p>
            )}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
              <div className="flex items-center justify-between gap-2 rounded-lg border border-line-subtle bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-micro text-text-3">安装服务</div>
                  <code className="block font-mono text-micro text-text cjk-truncate">{installCmd}</code>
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
              <div className="flex items-center justify-between gap-2 rounded-lg border border-line-subtle bg-sunken px-3 py-2">
                <div className="min-w-0">
                  <div className="text-micro text-text-3">卸载服务</div>
                  <code className="block font-mono text-micro text-text cjk-truncate">{uninstallCmd}</code>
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

        <div className="flex items-start gap-2.5 rounded-lg border border-warn-border bg-warn-soft/50 px-3.5 py-2.5 text-xs text-text-2 leading-relaxed">
          <AlertTriangle className="h-4 w-4 text-warn shrink-0 mt-0.5" />
          <div>
            <span className="font-semibold text-warn">SmartScreen 未签名阶段提示：</span>
            当前阶段二进制尚未配置商业 EV 代码签名，Windows SmartScreen 首次运行或安装{' '}
            <code className="font-mono">starline-svc</code> 时可能提示未知发布者；请仅从官方发布渠道获取并核对 SHA256 校验值后继续。
          </div>
        </div>

        <div className="space-y-2 border-t border-line-subtle pt-3">
          <div>
            <div className="text-xs font-medium text-text">UWP 应用回环豁免</div>
            <div className="text-micro text-text-3">
              Windows 商店/系统 UWP 应用默认禁止访问本机 <code className="font-mono">127.0.0.1</code> 代理端口，按需通过服务执行 <code className="font-mono">CheckNetIsolation</code> 豁免。
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <input
              type="text"
              value={uwpFamily}
              disabled={!serviceAvailable || uwpBusy}
              onChange={(e) => setUwpFamily(e.target.value)}
              placeholder="可选：PackageFamilyName（留空按默认处理）"
              className="h-8 flex-1 min-w-[220px] rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
            />
            <Button
              variant="secondary"
              size="sm"
              disabled={!serviceAvailable || uwpBusy}
              onClick={() => void handleUwpExempt()}
            >
              {uwpBusy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              执行回环豁免
            </Button>
          </div>
          {uwpResult && (
            <div
              className={cn(
                'rounded-md px-3 py-2 text-micro font-mono break-all',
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
          subtitle="仅支持输入锁定版本号，经服务执行 Ed25519 自签清单验签、SHA256 校验与 *.bak 失败回滚。"
          meta={
            <Badge tone={serviceAvailable ? 'accent' : 'neutral'} size="xs">
              {serviceAvailable ? 'Ed25519 验签' : '需安装服务'}
            </Badge>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <p className="text-xs text-text-3 leading-relaxed flex-1 min-w-[220px]">
            升级流程严格禁止传入自定义 URL 或本地文件路径。预检失败时将自动还原备份的 <code className="font-mono">*.bak</code> 内核二进制。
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
              className="h-8 w-36 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
            />
            <Button
              variant="secondary"
              size="sm"
              disabled={!serviceAvailable || !upgradeVersion.trim() || upgradePending}
              onClick={handleOpenUpgradeConfirm}
            >
              {upgradePending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              验签并升级
            </Button>
          </div>
        </div>

        {!serviceAvailable && (
          <p className="text-micro text-text-faint">
            当前未检测到 <code className="font-mono">starline-svc</code> 服务，升级入口已优雅禁用。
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
        title="一键安装增强服务 (UAC)"
        pending={installPending}
        error={installError}
        confirmLabel="授权并安装"
        description="即将触发一次标准 Windows UAC 提权确认，安装并启动 starline-svc 特权服务。"
        impact="安装器会将服务与内核安全复制至受 SYSTEM/管理员保护的系统目录，完成后自动连接并点亮 TUN 开关，无需重启 Starline。"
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
        description="即将先关闭 TUN 增强模式，再触发一次 Windows UAC 确认卸载 starline-svc 服务并清理系统目录。"
        impact="卸载后将自动平滑切回普通用户态内核，系统代理功能不受影响。"
        onConfirm={handleUninstallService}
      />

      <ConfirmAction
        open={upgradeConfirmOpen}
        onOpenChange={setUpgradeConfirmOpen}
        title={`确认验签升级内核至 ${upgradeVersion.trim()}`}
        tone="warn"
        pending={upgradePending}
        error={upgradeError}
        confirmLabel="确认验签并升级"
        description="将由 starline-svc 拉取官方签名清单，验证 Ed25519 签名与 SHA256 后替换内核二进制。"
        impact="替换前自动备份旧版本为 *.bak；若预检或启动失败将自动回滚。"
        onConfirm={handleConfirmUpgrade}
      />
    </>
  );
}
