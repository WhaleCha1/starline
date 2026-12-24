import { useEffect, useState } from 'react';
import { Loader2, Play, RefreshCw, RotateCcw, Square, Cpu } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import type {
  KernelStatusResponse,
  RuntimeConfigResponse,
  SysProxyStatusResponse,
} from '../../types';
import { cn } from '../../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  sysProxyNeedsRecovery,
} from '../../components/ui';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';

export interface KernelSettingsCardProps {
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  runtime: RuntimeConfigResponse | null;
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
  onRefreshGlobal,
  onPortConflict,
}: KernelSettingsCardProps) {
  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [portInput, setPortInput] = useState('');
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);

  useEffect(() => {
    if (typeof kernelStatus?.mixed_port === 'number' && kernelStatus.mixed_port > 0 && !portInput) {
      setPortInput(String(kernelStatus.mixed_port));
    }
  }, [kernelStatus?.mixed_port, portInput]);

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
