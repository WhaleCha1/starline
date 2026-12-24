import { useEffect, useRef, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { Cpu, Play, RefreshCw, RotateCcw, Square } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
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

const KERNEL_STATE_META: Record<
  string,
  { label: string; tone: 'ok' | 'warn' | 'err' | 'neutral' | 'accent' }
> = {
  running: { label: '运行中', tone: 'ok' },
  starting: { label: '启动中', tone: 'accent' },
  stopped: { label: '未启动', tone: 'neutral' },
  degraded: { label: '已熔断', tone: 'err' },
  external: { label: '外部接管', tone: 'accent' },
};

export function KernelSettingsCard({
  kernelStatus,
  runtime,
  automation = null,
  automationBusy = false,
  onUpdateAutomation,
  onRefreshGlobal,
  onPortConflict,
}: KernelSettingsCardProps) {
  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [portInput, setPortInput] = useState('');
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);
  const lastUpstreamPortRef = useRef<number | null>(null);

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
        start: '内核已启动',
        stop: '内核已停止',
        restart: '内核已重启',
        reload: '配置已重载',
      };
      toast.success(labelMap[action]);
      onRefreshGlobal();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict(conflictPort);
        return;
      }
      toast.error(`内核操作失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setKernelBusy(null);
    }
  };

  const handleOpenPortConfirm = () => {
    const port = Math.trunc(Number(portInput));
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error('请输入 1024–65535 之间的有效端口号');
      return;
    }
    setPortConfirmOpen(true);
  };

  const handleSwitchPort = async () => {
    const port = Math.trunc(Number(portInput));
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error('请输入 1024–65535 之间的有效端口号');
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
        `本地代理端口已切换至 ${res.port ?? port}${res.sysproxy_updated ? '（已同步更新系统代理）' : ''}`,
      );
      setPortConfirmOpen(false);
      onRefreshGlobal();
    } catch (err) {
      toast.error(`切换端口失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setKernelBusy(null);
    }
  };

  const handleRollback = async () => {
    setRollbackPending(true);
    setRollbackError(null);
    try {
      await api.rollbackConfig();
      toast.success('已回滚至最近可用备份并重载');
      setRollbackOpen(false);
      onRefreshGlobal();
    } catch (err) {
      setRollbackError(err instanceof Error ? err.message : String(err));
    } finally {
      setRollbackPending(false);
    }
  };

  const kMeta = KERNEL_STATE_META[kernelStatus?.state ?? 'stopped'] ?? {
    label: kernelStatus?.state ?? '未知',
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
  const autoUpdateProfiles = automation?.auto_update_profiles ?? true;
  const defaultIntervalMin = automation?.default_update_interval_min ?? 720;

  return (
    <>
      <Panel id="kernel-ports" padding="md" className="h-auto space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<Cpu className="h-4 w-4" />}
          title="托管内核与网络"
          subtitle="启停本地内核、设置本地代理端口或一键回滚至最近可用备份。"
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
                    启动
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
                    停止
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
                    重启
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
                重载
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
                回滚配置
              </Button>
            </div>
          }
        />

        <dl className="grid grid-cols-1 sm:grid-cols-3 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">内核版本</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.version || '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">本地代理地址</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums cjk-truncate">
              {proxyUrl}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">异常重启计数</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {kernelStatus?.restart_count ?? 0}
            </dd>
          </div>
        </dl>

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-xs font-medium text-text">本地代理端口</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              同时作为首选监听端口与当前代理端口；修改需确认，确认后同步更新当前配置与系统代理。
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
              aria-label="本地代理端口"
              className="h-8 w-24 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums"
            />
            <Button
              variant="secondary"
              size="sm"
              loading={kernelBusy === 'port'}
              disabled={!portInput.trim() || kernelBusy !== null || automationBusy}
              onClick={handleOpenPortConfirm}
            >
              应用端口
            </Button>
          </div>
        </div>

        {/* Automation Policy Block */}
        <div className="space-y-3 border-t border-line-subtle pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="text-xs font-semibold text-text">启动与自动更新</div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                修改后立即保存；控制端口冲突策略、启动拉起与订阅定时检查。
              </p>
            </div>
            {automationBusy && (
              <span className="text-xs text-text-3">保存中…</span>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">端口冲突策略</div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                智能避让会在端口被占时自动选用空闲端口并行启动，不干扰现有代理。
              </p>
            </div>
            <SegmentedSwitch<PortStrategy>
              value={portStrategy}
              disabled={!onUpdateAutomation || automationBusy}
              onChange={(next) => {
                if (onUpdateAutomation) void onUpdateAutomation({ port_strategy: next });
              }}
              ariaLabel="端口冲突策略"
              options={[
                { value: 'auto_fallback', label: '智能避让' },
                { value: 'strict', label: '严格固定' },
              ]}
            />
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">启动时自动拉起内核</div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                打开应用且已有激活订阅时，自动编译并启动本地内核。
              </p>
            </div>
            <Switch.Root
              checked={autoStartKernel}
              disabled={!onUpdateAutomation || automationBusy}
              onCheckedChange={(checked) => {
                if (onUpdateAutomation) void onUpdateAutomation({ auto_start_kernel: checked });
              }}
              aria-label="启动时自动拉起内核"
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

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-xs font-medium text-text">订阅定时自动更新</div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                后台定期自动检查更新；失败时保留当前可用配置，不中断网络。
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
                ariaLabel="默认更新间隔"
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
                aria-label="订阅定时自动更新"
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
              详情（最近内核错误）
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
        title={`确认将本地代理端口设为 ${portInput}`}
        tone="warn"
        pending={kernelBusy === 'port'}
        confirmLabel="确认切换端口"
        description="切换后将同步更新当前配置、首选端口与已开启的系统代理。"
        impact="正在经由旧端口的长连接将短暂中断并自动重连。"
        onConfirm={handleSwitchPort}
      />

      <ConfirmAction
        open={rollbackOpen}
        onOpenChange={setRollbackOpen}
        title="回滚至最近可用备份"
        tone="warn"
        pending={rollbackPending}
        error={rollbackError}
        confirmLabel="确认回滚"
        description="将用最近可用备份覆盖当前配置并立即重载内核。"
        impact="仅恢复配置内容，不影响本地历史数据。"
        onConfirm={handleRollback}
      />
    </>
  );
}
