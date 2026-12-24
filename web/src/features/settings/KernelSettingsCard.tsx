import { useEffect, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { ArrowLeftRight, Cpu, Info, Loader2, Play, RefreshCw, RotateCcw, Square } from 'lucide-react';
import { toast } from 'sonner';
import { ApiError, api, extractPortInUse } from '../../api';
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
  sysProxyNeedsRecovery,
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
  sysProxy,
  runtime,
  automation = null,
  automationBusy = false,
  onUpdateAutomation,
  onRefreshGlobal,
  onPortConflict,
}: KernelSettingsCardProps) {
  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [portInput, setPortInput] = useState('');
  const [preferredPortInput, setPreferredPortInput] = useState('');
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);
  const [restoreBusy, setRestoreBusy] = useState(false);

  useEffect(() => {
    if (typeof kernelStatus?.mixed_port === 'number' && kernelStatus.mixed_port > 0 && !portInput) {
      setPortInput(String(kernelStatus.mixed_port));
    }
  }, [kernelStatus?.mixed_port, portInput]);

  useEffect(() => {
    if (typeof automation?.preferred_port === 'number' && automation.preferred_port > 0) {
      setPreferredPortInput(String(automation.preferred_port));
    }
  }, [automation?.preferred_port]);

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

  const handleSwitchPort = async () => {
    const port = Math.trunc(Number(portInput));
    if (!Number.isInteger(port) || port < 1024 || port > 65535) {
      toast.error('请输入 1024–65535 之间的有效端口号');
      return;
    }
    setKernelBusy('port');
    try {
      const res = await api.kernelSwitchPort(port);
      toast.success(
        `端口已切换至 ${res.port ?? port}${res.sysproxy_updated ? '（已同步更新系统代理）' : ''}`,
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
      toast.success('已回滚至最近可用配置并重载');
      setRollbackOpen(false);
      onRefreshGlobal();
    } catch (err) {
      setRollbackError(err instanceof Error ? err.message : String(err));
    } finally {
      setRollbackPending(false);
    }
  };

  const handleRecoverSysProxy = async () => {
    setKernelBusy('recover');
    try {
      await api.setSysProxy({ action: 'recover' });
      toast.success('已恢复原始网络代理设置');
      onRefreshGlobal();
    } catch (err) {
      toast.error(`恢复失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setKernelBusy(null);
    }
  };

  const handleRestorePreferredPort = async () => {
    const targetPort = kernelStatus?.preferred_port ?? automation?.preferred_port ?? 7897;
    setRestoreBusy(true);
    try {
      const res = await api.kernelRestorePreferredPort();
      toast.success(
        `已切回首选端口 ${res.port ?? targetPort}${res.sysproxy_updated ? '（已同步更新系统代理）' : ''}`,
      );
      onRefreshGlobal();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.warning(`首选端口 ${targetPort} 仍被其他程序占用，请先退出占用程序后再切回`);
      } else {
        toast.error(`切回首选端口失败：${err instanceof Error ? err.message : String(err)}`, {
          duration: Infinity,
        });
      }
    } finally {
      setRestoreBusy(false);
    }
  };

  const handleSavePreferredPort = async () => {
    if (!onUpdateAutomation) return;
    const p = Math.trunc(Number(preferredPortInput));
    if (!Number.isInteger(p) || p < 1024 || p > 65535) {
      toast.error('首选端口需为 1024–65535 之间的有效整数');
      return;
    }
    await onUpdateAutomation({ preferred_port: p });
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
  const portAutoShifted = Boolean(kernelStatus?.port_auto_shifted);
  const shiftedPreferredPort = kernelStatus?.preferred_port ?? automation?.preferred_port ?? 7897;
  const currentPort = kernelStatus?.mixed_port ?? runtime?.mixed_port ?? 7898;
  const portStrategy: PortStrategy = automation?.port_strategy ?? kernelStatus?.port_strategy ?? 'auto_fallback';
  const autoStartKernel = automation?.auto_start_kernel ?? true;
  const autoUpdateProfiles = automation?.auto_update_profiles ?? true;
  const defaultIntervalMin = automation?.default_update_interval_min ?? 720;

  return (
    <>
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Cpu className="h-4 w-4" />}
          title="托管内核与网络"
          subtitle="启停本地内核、切换代理端口或一键回滚至最近可用配置。"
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
                    disabled={kernelBusy !== null || kernelStatus?.state === 'running'}
                    onClick={() => void handleKernelAction('start')}
                    className="h-7 px-2.5"
                  >
                    {kernelBusy === 'start' ? (
                      <Loader2 className="h-3 w-3 animate-spin" />
                    ) : (
                      <Play className="h-3 w-3" />
                    )}
                    启动
                  </Button>
                  <Button
                    variant="secondary"
                    size="xs"
                    disabled={kernelBusy !== null || kernelStatus?.state === 'stopped'}
                    onClick={() => void handleKernelAction('stop')}
                    className="h-7 px-2.5"
                  >
                    <Square className="h-3 w-3" />
                    停止
                  </Button>
                  <Button
                    variant="secondary"
                    size="xs"
                    disabled={kernelBusy !== null}
                    onClick={() => void handleKernelAction('restart')}
                    className="h-7 px-2.5"
                  >
                    <RefreshCw className={cn('h-3 w-3', kernelBusy === 'restart' && 'animate-spin')} />
                    重启
                  </Button>
                </>
              )}
              <Button
                variant="secondary"
                size="xs"
                disabled={kernelBusy !== null}
                onClick={() => void handleKernelAction('reload')}
                className="h-7 px-2.5"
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
                className="h-7 px-2.5"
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
            <dt className="text-micro text-text-3">Mixed 代理地址</dt>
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

        {portAutoShifted && (
          <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border border-info-border bg-info-soft/55 px-3.5 py-2.5 text-xs text-text-2">
            <div className="flex items-start gap-2 min-w-0 flex-1">
              <Info className="h-4 w-4 text-info shrink-0 mt-0.5" />
              <span className="leading-relaxed">
                首选端口 <code className="font-mono font-medium text-text">{shiftedPreferredPort}</code> 正被其他程序占用，已自动在{' '}
                <code className="font-mono font-medium text-text">{currentPort}</code> 并行运行（不影响现有代理）。
              </span>
            </div>
            <Button
              variant="secondary"
              size="xs"
              disabled={restoreBusy || kernelBusy !== null}
              onClick={() => void handleRestorePreferredPort()}
            >
              {restoreBusy ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <ArrowLeftRight className="h-3 w-3" />
              )}
              切回 {shiftedPreferredPort}
            </Button>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div>
            <div className="text-xs font-medium text-text">Mixed 代理端口</div>
            <div className="text-micro text-text-3">
              修改前需确认，确认后同步更新配置与系统代理设置（绝不静默漂移）。
            </div>
          </div>
          <div className="flex items-center gap-2">
            <input
              type="number"
              min={1024}
              max={65535}
              value={portInput}
              onChange={(e) => setPortInput(e.target.value)}
              placeholder="7897"
              className="h-8 w-24 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums"
            />
            <Button
              variant="secondary"
              size="sm"
              disabled={!portInput.trim() || kernelBusy !== null}
              onClick={() => setPortConfirmOpen(true)}
            >
              切换端口
            </Button>
          </div>
        </div>

        {/* Automation Policy Block */}
        <div className="space-y-3 border-t border-line-subtle pt-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div className="text-xs font-semibold text-text">端口与启动自动策略</div>
              <div className="text-micro text-text-3">
                控制端口冲突避让行为、应用启动时内核拉起与订阅后台定时刷新。
              </div>
            </div>
            {automationBusy && (
              <span className="inline-flex items-center gap-1 text-micro text-text-3">
                <Loader2 className="h-3 w-3 animate-spin" />
                保存中
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0">
              <div className="text-xs font-medium text-text">端口策略</div>
              <div className="text-micro text-text-3">
                智能避让会在首选端口被占时自动切换空闲端口并行启动，不干扰现有代理。
              </div>
            </div>
            <SegmentedSwitch<PortStrategy>
              value={portStrategy}
              disabled={!onUpdateAutomation || automationBusy}
              onChange={(next) => {
                if (onUpdateAutomation) void onUpdateAutomation({ port_strategy: next });
              }}
              ariaLabel="端口策略"
              options={[
                { value: 'auto_fallback', label: '智能避让（推荐）' },
                { value: 'strict', label: '严格固定' },
              ]}
            />
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0">
              <div className="text-xs font-medium text-text">首选端口</div>
              <div className="text-micro text-text-3">
                内核启动时优先尝试监听该端口，空闲时自动优先使用。
              </div>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <input
                type="number"
                min={1024}
                max={65535}
                value={preferredPortInput}
                disabled={!onUpdateAutomation || automationBusy}
                onChange={(e) => setPreferredPortInput(e.target.value)}
                placeholder="7897"
                className="h-8 w-24 rounded-md border border-line bg-raised px-2.5 font-mono text-xs text-text tabular-nums disabled:opacity-50"
              />
              <Button
                variant="secondary"
                size="xs"
                disabled={!onUpdateAutomation || automationBusy || !preferredPortInput.trim()}
                onClick={() => void handleSavePreferredPort()}
                className="h-8 px-2.5"
              >
                保存
              </Button>
            </div>
          </div>

          <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken/70 px-3 py-2.5">
            <div className="space-y-0.5 min-w-0">
              <div className="text-xs font-medium text-text">启动时自动拉起内核</div>
              <div className="text-micro text-text-3">
                打开 Starline 时若已有激活订阅且非外部接管模式，自动编译并启动托管内核。
              </div>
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
            <div className="space-y-0.5 min-w-0">
              <div className="text-xs font-medium text-text">订阅定时自动更新</div>
              <div className="text-micro text-text-3">
                后台定期按 ETag 检查远程订阅更新；更新失败时保留旧配置不中断网络。
              </div>
            </div>
            <div className="flex items-center gap-3 shrink-0">
              <select
                value={String(defaultIntervalMin)}
                aria-label="默认更新间隔"
                disabled={!onUpdateAutomation || automationBusy || !autoUpdateProfiles}
                onChange={(e) => {
                  const v = Math.trunc(Number(e.target.value));
                  if (onUpdateAutomation && v > 0) {
                    void onUpdateAutomation({ default_update_interval_min: v });
                  }
                }}
                className="h-8 rounded-md border border-line bg-raised px-2.5 text-xs text-text disabled:opacity-50"
              >
                <option value="360">每 6 小时</option>
                <option value="720">每 12 小时</option>
                <option value="1440">每 24 小时</option>
              </select>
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

        {sysProxyNeedsRecovery(sysProxy, Boolean(kernelStatus?.connected)) && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-xs text-warn">
            <span>内核未运行但系统代理仍指向 Starline，可一键还原网络。</span>
            <Button
              variant="secondary"
              size="xs"
              disabled={kernelBusy !== null}
              onClick={() => void handleRecoverSysProxy()}
            >
              一键恢复网络
            </Button>
          </div>
        )}

        {kernelStatus?.last_error && (
          <details className="rounded-lg border border-line-subtle bg-sunken px-3 py-2 text-micro text-text-3">
            <summary className="cursor-pointer font-medium text-text-2 select-none">
              详情（最近内核错误）
            </summary>
            <p className="mt-1.5 font-mono text-err break-all">{kernelStatus.last_error}</p>
          </details>
        )}

        <div className="border-t border-line-subtle pt-3">
          <ProxyEnvCopy compact proxyUrl={proxyUrl} />
        </div>
      </Panel>

      <ConfirmAction
        open={portConfirmOpen}
        onOpenChange={setPortConfirmOpen}
        title={`确认切换 Mixed 端口为 ${portInput}`}
        tone="warn"
        pending={kernelBusy === 'port'}
        confirmLabel="确认切换端口"
        description="切换后将同步更新内核配置、本地 API 代理地址与已开启的系统代理。"
        impact="正在经由旧端口的长连接将短暂中断并自动重连。"
        onConfirm={handleSwitchPort}
      />

      <ConfirmAction
        open={rollbackOpen}
        onOpenChange={setRollbackOpen}
        title="回滚至最近可用配置"
        tone="warn"
        pending={rollbackPending}
        error={rollbackError}
        confirmLabel="确认回滚"
        description="将用备份的 last_good.yaml 覆盖当前 active.yaml 并立即重载内核。"
        impact="仅恢复配置内容，不影响历史统计数据库。"
        onConfirm={handleRollback}
      />
    </>
  );
}
