import { useEffect, useRef, useMemo, useState } from 'react';
import { usePageQuery } from '../lib/pageQuery';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import {
  Activity,
  Globe,
  AppWindow,
  Sparkles,
  ArrowLeftRight,
  ArrowRight,
  CheckCircle2,
  Download,
  GitBranch,
  Info,
  Layers,
  Loader2,
  Play,
  RotateCcw,
  Shield,
  ShieldAlert,
  ShieldOff,
  Square,
  Star,
  Terminal,
  X,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { ApiError, api } from '../api';
import { useI18n } from '../i18n';
import { usePreferences } from '../lib/preferences';
import type {
  KernelStatusResponse,
  ProfileItem,
  ProxyGroup,
  ProxyMode,
  QuickProbeResponse,
  RuntimeConfigResponse,
  ServiceStatusResponse,
  SysProxyStatusResponse,
} from '../types';
import {
  cn,
  delayHealthTextClass,
  formatBytes,
  formatDelay,
  resolveDelayHealth,
} from '../lib/format';
import {
  formatGroupTypeLabel,
  parseProxyLabel,
} from '../lib/proxyDisplay';
import {
  Badge,
  Button,
  GLOSSARY,
  HelpTip,
  HeroOrbitMotif,
  KpiSlab,
  Panel,
  PanelHeader,
  type resolveSysProxyState,
  Switch,
  sysProxyNeedsRecovery,
} from '../components/ui';
import { NetworkRecovery } from '../components/NetworkRecovery';
import { ChainPathStrip } from '../components/ChainPathStrip';
import { ProxyEnvCopy } from '../components/ProxyEnvCopy';

const AUTO_GROUP_TYPES = new Set(['Fallback', 'URLTest', 'LoadBalance']);

export function resolveFinalHop(
  groupName: string,
  groupByName: ReadonlyMap<string, ProxyGroup>,
): string | null {
  const visited = new Set<string>();
  let current = groupName;
  let lastNode = '';
  for (let hops = 0; hops < 8; hops += 1) {
    if (!current || visited.has(current)) break;
    visited.add(current);
    const group = groupByName.get(current);
    if (!group || !group.now) break;
    lastNode = group.now;
    if (!groupByName.has(group.now)) {
      return group.now;
    }
    current = group.now;
  }
  return lastNode || null;
}

export interface HomePageProps {
  mixedProxyUrl: string;
  sysProxyInfo: ReturnType<typeof resolveSysProxyState>;
  onOpenDrops: () => void;
  daemonHealthy: boolean;
  profilesLoaded: boolean;
  profilesFailed: boolean;
  mihomoConnected: boolean;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  serviceStatus?: ServiceStatusResponse | null;
  serviceStatusFailed?: boolean;
  tunPending?: boolean;
  onToggleTun?: (enabled: boolean) => Promise<void>;
  profiles: ProfileItem[];
  proxyGroups: ProxyGroup[];
  runtimeConfig: RuntimeConfigResponse | null;
  mode: ProxyMode;
  refreshTick: number;
  onRefresh: () => void;
  onOpenWizard: () => void;
  onRecoverSysProxy: () => Promise<void>;
  onTakeoverSysProxy?: () => Promise<void>;
  onStartKernel: () => Promise<void>;
  onStopKernel?: () => Promise<void>;
  onOpenPortConflict: (port: number) => void;
}

export function HomePage({
  mixedProxyUrl,
  sysProxyInfo,
  onOpenDrops,
  daemonHealthy,
  profilesLoaded,
  profilesFailed,
  mihomoConnected,
  kernelStatus,
  sysProxy,
  serviceStatus,
  serviceStatusFailed = false,
  tunPending = false,
  onToggleTun,
  profiles,
  proxyGroups,
  runtimeConfig,
  mode,
  refreshTick,
  onRefresh,
  onOpenWizard,
  onRecoverSysProxy,
  onTakeoverSysProxy,
  onStartKernel,
  onStopKernel,
}: HomePageProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const { pinnedNodes } = usePreferences();
  const isEn = locale === 'en-US';
  const l = (zh: string, en: string) => (isEn ? en : zh);

  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [envModalOpen, setEnvModalOpen] = useState(false);
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [takeoverBusy, setTakeoverBusy] = useState(false);
  const [stopBusy, setStopBusy] = useState(false);
  const [parallelBusy, setParallelBusy] = useState(false);
  const [restorePortBusy, setRestorePortBusy] = useState(false);

  const overviewQuery = usePageQuery({
    queryKey: ['overview', '24h'],
    read: (signal) => api.overview('24h', signal),
    interval: 6_000,
    refreshTick,
  });
  const overview = overviewQuery.isError || !daemonHealthy ? undefined : overviewQuery.data;
  const overviewError = overviewQuery.error?.message;
  const loading = overviewQuery.isPending;

  const activeProfile = profiles.find((profile) => profile.active);
  const checkCoexistence = daemonHealthy && !mihomoConnected && Boolean(activeProfile);
  const coexistenceQuery = usePageQuery({
    queryKey: ['coexistence', profiles.length],
    read: (signal) => api.coexistenceStatus(signal),
    interval: false,
    enabled: checkCoexistence,
    refreshTick,
  });
  const coexistence = checkCoexistence && !coexistenceQuery.isError ? coexistenceQuery.data : null;

  const probeGeneration = useRef(0);
  useEffect(() => {
    setProbeResult(null);
    setProbeError(null);
    setProbePending(false);
    return () => { probeGeneration.current++; };
  }, [activeProfile?.id, mihomoConnected, kernelStatus?.pid, kernelStatus?.mixed_port, mode]);

  const handleRunQuickProbe = async () => {
    const generation = probeGeneration.current;
    setProbeResult(null);
    setProbePending(true);
    setProbeError(null);
    try {
      const res = await api.quickProbe();
      if (generation !== probeGeneration.current) return;
      if (!res.results?.length) {
        setProbeError(l('没有可用的检测结果，请稍后重试。', 'No probe results. Try again later.'));
        return;
      }
      setProbeResult(res);
      const okCount = res.results.filter((r) => r.ok).length;
      if (okCount === res.results.length) {
        toast.success(
          l(
            `连通性检测通过（${okCount}/${res.results.length} 可达）`,
            `Connectivity check passed (${okCount}/${res.results.length} reachable)`,
          ),
        );
      } else if (okCount > 0) {
        toast.warning(
          l(
            `部分目标可达（${okCount}/${res.results.length}）`,
            `Partially reachable (${okCount}/${res.results.length})`,
          ),
        );
      } else {
        toast.error(
          l(
            '当前代理目标全部不可达，请检查节点或代理端口',
            'All probe targets are unreachable; check active nodes or proxy port',
          ),
          { duration: 8000 },
        );
      }
    } catch (err) {
      if (generation !== probeGeneration.current) return;
      const msg = err instanceof Error ? err.message : String(err);
      setProbeError(msg);
      toast.error(
        l(`连通性检测失败：${msg}`, `Connectivity check failed: ${msg}`),
        { duration: 8000 },
      );
    } finally {
      if (generation === probeGeneration.current) setProbePending(false);
    }
  };

  const handleQuickSwitch = async (group: ProxyGroup, target: string) => {
    if (target === group.now) return;
    setSwitchingKey(`${group.name}::${target}`);
    try {
      const res = await api.switchProxy(group.name, { target, close_conns: false });
      toast.success(
        t('proxies.switchedTo', {
          group: parseProxyLabel(res.group).cleanName,
          node: parseProxyLabel(res.now).cleanName,
        }),
      );
      onRefresh();
    } catch (err) {
      toast.error(
        t('proxies.switchFailed', { error: err instanceof Error ? err.message : String(err) }),
        { duration: 8000 },
      );
    } finally {
      setSwitchingKey(null);
    }
  };

  const currentMixedPort = kernelStatus?.mixed_port || runtimeConfig?.mixed_port;
  const todayUp = overview?.today_up_bytes;
  const todayDown = overview?.today_down_bytes;
  const hasTraffic = todayUp != null && todayDown != null;
  const transportBytes = (overview?.today_transport_up_bytes ?? 0) + (overview?.today_transport_down_bytes ?? 0);
  const suspected = overview?.suspected_timeout_count ?? 0;
  const drops = overview?.anomaly_drop_count ?? overview?.cliff_drop_count;
  const hasSamples = (overview?.closed_count ?? 0) > 0;
  const showMetrics = daemonHealthy && (mihomoConnected || hasSamples || (hasTraffic && todayUp + todayDown > 0));

  const groupByName = useMemo(
    () => new Map(proxyGroups.map((g) => [g.name, g])),
    [proxyGroups],
  );

  const businessGroups = useMemo(() => {
    const visible = proxyGroups.filter((g) => !g.hidden);
    const biz = visible.filter((g) => g.tier !== 'infra' && g.tier !== 'pool');
    return (biz.length > 0 ? biz : visible).slice(0, 6);
  }, [proxyGroups]);

  // Prefer the first business group that already has a measured latency > 0
  const primaryGroup = useMemo(() => {
    if (businessGroups.length === 0) return null;
    return businessGroups.find((g) => g.delay_ms > 0) ?? businessGroups[0];
  }, [businessGroups]);

  const primaryPinnedList = useMemo(
    () => (primaryGroup ? (pinnedNodes[primaryGroup.name] ?? []) : []),
    [pinnedNodes, primaryGroup],
  );
  const primaryPinnedSet = useMemo(() => new Set(primaryPinnedList), [primaryPinnedList]);

  const primaryMembers = useMemo(() => {
    const members = primaryGroup?.all ?? [];
    if (primaryPinnedList.length === 0) return members;
    const order = new Map(primaryPinnedList.map((name, idx) => [name, idx]));
    const pinned = members
      .filter((m) => order.has(m))
      .sort((a, b) => (order.get(a) ?? 0) - (order.get(b) ?? 0));
    const rest = members.filter((m) => !order.has(m));
    return [...pinned, ...rest];
  }, [primaryGroup, primaryPinnedList]);

  const showPrimaryQuickCard = Boolean(primaryGroup && primaryMembers.length > 0);
  const remainingGroups = useMemo(
    () =>
      showPrimaryQuickCard && primaryGroup
        ? businessGroups.filter((g) => g.name !== primaryGroup.name)
        : businessGroups,
    [businessGroups, primaryGroup, showPrimaryQuickCard],
  );

  const serviceAvailable = Boolean(serviceStatus?.available);
  const tunEnabled = !serviceStatusFailed && Boolean(serviceStatus?.tun_enabled);
  const canOneClickInstall = Boolean(serviceStatus?.can_one_click_install);
  const canRelease = daemonHealthy && (tunEnabled || serviceStatusFailed || sysProxyInfo.state === 'self' || sysProxy?.dirty);
  const portAutoShifted = Boolean(kernelStatus?.port_auto_shifted);
  const preferredPort = kernelStatus?.preferred_port ?? 7897;
  const modeLabel =
    mode === 'rule'
      ? l('规则分流', 'Rule Mode')
      : mode === 'global'
        ? l('全局代理', 'Global Mode')
        : l('直连模式', 'Direct Mode');
  const heroState = ((): {
    title: string;
    summary: string;
    action: 'wait' | 'recover' | 'settings' | 'retry' | 'wizard' | 'profiles' | 'start' | 'probe';
    tone?: string;
  } => {
    if (!daemonHealthy) return { title: l('正在连接本地服务', 'Connecting to local service'), summary: '', action: 'wait' };
    if (sysProxyNeedsRecovery(sysProxy, mihomoConnected)) {
      return { title: t('banner.sysproxyResidue.title'), summary: t('banner.sysproxyResidue.summary'), action: 'recover', tone: 'warn' };
    }
    if (!mihomoConnected) {
      if (kernelStatus?.state === 'starting') {
        return { title: l('正在启动内核', 'Starting the kernel'), summary: '', action: 'wait' };
      }
      if (kernelStatus?.state === 'degraded' || kernelStatus?.binary_available === false ||
          kernelStatus?.state === 'external' || kernelStatus?.state === 'running') {
        return {
          title: kernelStatus.binary_available === false && kernelStatus.mode !== 'external'
            ? l('找不到内核文件', 'Kernel binary unavailable')
            : kernelStatus.state === 'degraded'
              ? l('内核连续启动失败', 'Repeated kernel startup failures')
              : l('无法连接内核控制端口', 'Kernel control port unreachable'),
          summary: l('检查内核和端口设置后重试。', 'Check kernel and port settings before retrying.'),
          action: 'settings', tone: 'err',
        };
      }
      if (profilesFailed) return { title: l('无法读取配置', 'Could not load profiles'), summary: '', action: 'retry', tone: 'warn' };
      if (!profilesLoaded) return { title: t('common.loading'), summary: '', action: 'wait' };
      if (!profiles.length) return {
        title: t('wizard.title'),
        summary: l('添加订阅链接或本地配置，即可开始连接。', 'Add a subscription URL or a local profile to get started.'),
        action: 'wizard',
      };
      if (!activeProfile) return {
        title: l('选择要使用的配置', 'Choose a profile'),
        summary: l('在订阅页启用一份配置，再启动内核。', 'Activate a profile before starting the kernel.'),
        action: 'profiles',
      };
      return {
        title: l('配置已就绪', 'Profile ready'),
        summary: l('启动内核后，可以检测线路连通性或开启系统代理。', 'Start the kernel to test connectivity or enable the system proxy.'),
        action: 'start',
      };
    }

    const title = mode === 'direct'
      ? l('当前使用直连模式', 'Direct mode is active')
      : tunEnabled
        ? l('TUN 已开启', 'TUN is enabled')
        : !sysProxy
          ? l('系统代理状态未知', 'System proxy status unknown')
          : sysProxyInfo.state === 'self'
            ? l('星轨已接管系统代理', 'Starline controls the system proxy')
            : sysProxyInfo.state === 'external'
              ? l('系统代理由其他程序管理', 'Another app controls the system proxy')
              : l('系统代理未开启', 'System proxy is off');
    const summary = overview?.quick_health === 'err'
      ? l('当前没有可用的业务线路，请检测连通性或切换线路。', 'No business routes are available. Test connectivity or change routes.')
      : overview?.quick_health === 'warn'
        ? l('线路或近期连接有异常，建议检测连通性并查看诊断。', 'Recent connections or routes need attention. Test connectivity and review Diagnostics.')
        : mode === 'direct'
          ? l('流经内核的请求将直连。切换到规则模式可使用定向分流。', 'Requests through the kernel go direct. Switch to Rule mode for targeted routing.')
          : sysProxyInfo.state === 'external'
            ? t('home.hero.externalProxyHint', { server: sysProxyInfo.actualServer })
            : !tunEnabled && sysProxy && sysProxyInfo.state === 'off'
              ? l('可在顶部开启系统代理，也可以单独为终端配置代理。', 'Enable the system proxy above, or configure a terminal separately.')
              : l('检测当前线路到常用站点的连通性。', 'Test whether common destinations are reachable on this route.');
    return { title, summary, action: 'probe', tone: overview?.quick_health };
  })();
  const primaryLabel = {
    wizard: l('开始配置', 'Start setup'),
    recover: t('home.hero.recoverNetwork'),
    start: t('home.hero.startKernel'),
    profiles: t('nav.profiles'),
    settings: t('settings.anchor.kernel'),
    retry: t('common.retry'),
    probe: l('检测连通性', 'Test connectivity'),
    wait: '',
  }[heroState.action];

  const handlePrimaryHeroAction = async () => {
    if (heroState.action === 'profiles') return navigate('/profiles');
    if (heroState.action === 'settings') return navigate('/settings#kernel-ports');
    if (heroState.action === 'retry') return onRefresh();
    if (heroState.action === 'wait') return;
    if (heroState.action === 'wizard') {
      onOpenWizard();
      return;
    }
    if (heroState.action === 'recover') {
      setActionBusy(true);
      try {
        await onRecoverSysProxy();
      } finally {
        setActionBusy(false);
      }
      return;
    }
    if (heroState.action === 'start') {
      setActionBusy(true);
      try {
        await onStartKernel();
      } finally {
        setActionBusy(false);
      }
      return;
    }
    await handleRunQuickProbe();
  };

  const handleRestorePreferredPort = async () => {
    setRestorePortBusy(true);
    try {
      const res = await api.kernelRestorePreferredPort();
      const port = res.port ?? preferredPort;
      toast.success(
        res.sysproxy_updated
          ? t('toast.portSwitchedWithSysproxy', { port })
          : t('toast.portSwitched', { port }),
      );
      onRefresh();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.warning(
          l(
            `首选端口 ${preferredPort} 仍被其他程序占用，请先退出占用程序后再切回`,
            `Preferred port ${preferredPort} is still in use; close the occupying app before switching back`,
          ),
        );
      } else {
        toast.error(
          l(
            `切回首选端口失败：${err instanceof Error ? err.message : String(err)}`,
            `Failed to restore preferred port: ${err instanceof Error ? err.message : String(err)}`,
          ),
          { duration: 8000 },
        );
      }
    } finally {
      setRestorePortBusy(false);
    }
  };

  const handleStartParallelTrial = async () => {
    const port = coexistence?.suggested_parallel_port;
    if (!port) return;
    setParallelBusy(true);
    let activated = false;
    try {
      await api.kernelSwitchPort(port);
      if (!profiles.some((p) => p.active) && profiles.length > 0) {
        await api.activateProfile(profiles[0].id);
        activated = true;
      }
      await api.kernelStart();
      toast.success(
        l(
          `已在独立端口 ${port} 启动并行试用（不影响当前运行的其他代理）`,
          `Parallel trial started on port ${port} without changing your existing proxy`,
        ),
      );
      onRefresh();
    } catch (err) {
      if (activated) onRefresh();
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(
        l(`并行试用启动失败：${msg}`, `Failed to start parallel trial: ${msg}`),
        { duration: 8000 },
      );
    } finally {
      setParallelBusy(false);
    }
  };

  const showParallelTrial =
    !mihomoConnected &&
    profiles.length > 0 &&
    heroState.action === 'start' &&
    Boolean(coexistence?.conflict_detected && coexistence.suggested_parallel_port > 0);

  const conflictTags = useMemo(() => {
    if (!coexistence?.conflict_detected) return [];
    const tags: string[] = [];
    if (coexistence.port_in_use) tags.push(l(`端口 ${coexistence.default_port}`, `Port ${coexistence.default_port}`));
    if (coexistence.has_wintun_adapter) tags.push(l('虚拟网卡 (TUN)', 'Virtual NIC (TUN)'));
    if (coexistence.external_sysproxy) tags.push(t('topbar.sysproxy'));
    if (tags.length === 0 && (coexistence.external_kernels?.length ?? 0) > 0) {
      tags.push(l('外部代理进程', 'External proxy process'));
    }
    return tags;
  }, [coexistence, isEn, t]);

  const externalTunConflict = Boolean(
    !mihomoConnected && coexistence?.conflict_detected && coexistence.has_wintun_adapter,
  );

  const heroSubtitle = showParallelTrial
    ? l(
        '检测到本机正在运行其他代理，建议在独立端口并行试用，不修改系统代理与 TUN，互不干扰。',
        'Another proxy is running on this machine. Start a parallel trial on a dedicated port without altering system proxy or TUN.',
      )
    : heroState.summary;

  const showTakeoverLink = Boolean(
    mihomoConnected && sysProxyInfo.state === 'external' && onTakeoverSysProxy,
  );
  const showStopKernelBtn = Boolean(
    mihomoConnected &&
      kernelStatus?.mode !== 'external' &&
      kernelStatus?.state !== 'external' &&
      onStopKernel,
  );

  return (
    <div className="space-y-3.5 min-w-0">
      {/* Starline Orbital Hero Status Card (optical glass surface, graceful solid fallback) */}
      <section
        className={cn(
          'starline-hero-card starline-glass-panel rounded-2xl border p-5 sm:px-7 sm:py-6 min-w-0 space-y-3',
          heroState.tone === 'warn' && 'border-warn-border',
          heroState.tone === 'err' && 'border-err-border',
        )}
      >
        <HeroOrbitMotif className="absolute right-0 top-0 hidden w-[38%] max-w-[400px] lg:block" />

        <div className="relative z-base flex flex-col items-start gap-4 min-w-0 lg:w-[65%]">
          <div className="space-y-2 min-w-0 w-full">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-3">
              <span aria-hidden="true" className={cn('h-1.5 w-1.5 rounded-full shrink-0',
                heroState.tone === 'err' ? 'bg-err' : heroState.tone === 'warn' ? 'bg-warn' :
                  mihomoConnected ? 'bg-accent starline-beacon' : 'bg-text-faint')} />
              <span>{mihomoConnected ? (kernelStatus?.state === 'external' ? t('home.hero.external') : modeLabel) : l('当前配置', 'Current profile')}</span>
              {activeProfile && (
                <>
                  <span className="text-text-faint select-none" aria-hidden="true">
                    ·
                  </span>
                  <span className="cjk-truncate max-w-[260px]" title={activeProfile.name}>
                    {activeProfile.name}
                  </span>
                </>
              )}
            </div>

            <h2 role="status" className="text-hero font-semibold tracking-tight text-text cjk-label">
              {heroState.title}
            </h2>

            {(heroSubtitle || showTakeoverLink) && (
              <p
                className={cn(
                  'text-sm text-text-2 leading-relaxed',
                  !showTakeoverLink && 'max-w-[68ch]',
                )}
              >
                {heroSubtitle}
                {showTakeoverLink && onTakeoverSysProxy && (
                  <>
                    {heroSubtitle ? ' ' : null}
                    <button
                      type="button"
                      disabled={takeoverBusy || actionBusy}
                      onClick={() => {
                        setTakeoverBusy(true);
                        void onTakeoverSysProxy().finally(() => setTakeoverBusy(false));
                      }}
                      className="inline-flex items-center whitespace-nowrap font-medium text-accent hover:underline disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer"
                    >
                      {t('home.hero.takeoverSysProxy')}
                    </button>
                  </>
                )}
              </p>
            )}
          </div>

          <div className="relative z-base flex flex-wrap items-center gap-2 shrink-0 empty:hidden">
            {showParallelTrial && coexistence ? (
              <>
                <Button
                  variant="solid"
                  size="md"
                  loading={parallelBusy}
                  disabled={probePending || actionBusy}
                  onClick={() => void handleStartParallelTrial()}
                >
                  <Layers className="h-3.5 w-3.5" />
                  {l(
                    `并行试用 (${coexistence.suggested_parallel_port})`,
                    `Parallel Trial (${coexistence.suggested_parallel_port})`,
                  )}
                </Button>
                <Button
                  variant="secondary"
                  size="md"
                  loading={actionBusy}
                  disabled={parallelBusy}
                  onClick={() => void handlePrimaryHeroAction()}
                >
                  <Play className="h-3.5 w-3.5" />
                  {l('直接启动', 'Start Directly')}
                </Button>
              </>
            ) : heroState.action !== 'wait' && (
              <Button
                variant="solid"
                size="md"
                loading={probePending || actionBusy}
                disabled={parallelBusy}
                onClick={() => void handlePrimaryHeroAction()}
              >
                {heroState.action === 'recover' ? <RotateCcw className="h-3.5 w-3.5" /> :
                  heroState.action === 'probe' ? <Activity className="h-3.5 w-3.5" /> :
                  heroState.action === 'start' ? <Play className="h-3.5 w-3.5" /> : <ArrowRight className="h-3.5 w-3.5" />}
                {primaryLabel}
              </Button>
            )}
          </div>
        </div>

        {mihomoConnected && portAutoShifted && currentMixedPort && (
          <div className="relative z-base flex flex-wrap items-center justify-between gap-3 rounded-lg starline-glass-trough px-3.5 py-2.5 text-xs text-text-2">
            <div className="flex items-center gap-2 min-w-0 flex-1">
              <Info className="h-3.5 w-3.5 text-text-3 shrink-0" />
              <span className="leading-relaxed">
                {t('home.hero.portShifted', {
                  preferred: preferredPort,
                  current: currentMixedPort,
                })}
              </span>
            </div>
            <Button
              variant="secondary"
              size="xs"
              loading={restorePortBusy}
              onClick={() => void handleRestorePreferredPort()}
              className="h-7 shrink-0 px-2.5 text-xs"
            >
              <ArrowLeftRight className="h-3 w-3" />
              {t('home.hero.restorePreferredPort', { port: preferredPort })}
            </Button>
          </div>
        )}

        {showParallelTrial && coexistence && (
          <div className="relative z-base rounded-lg starline-glass-trough px-3.5 py-2.5 text-xs text-text-2 space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <ShieldAlert className="h-3.5 w-3.5 text-warn shrink-0" />
                <span className="font-medium text-text">
                  {l(
                    `已检测到其他代理占用：${conflictTags.join(' · ')}`,
                    `Other proxy detected: ${conflictTags.join(' · ')}`,
                  )}
                </span>
              </div>
              <span className="font-mono text-xs text-text-3 tabular-nums shrink-0">
                {l(
                  `推荐并行端口 ${coexistence.suggested_parallel_port}`,
                  `Suggested port ${coexistence.suggested_parallel_port}`,
                )}
              </span>
            </div>
            {coexistence.summary && (
              <details className="text-xs text-text-3">
                <summary className="cursor-pointer select-none hover:text-text-2 w-fit">
                  {l('查看检测详情', 'View detection details')}
                </summary>
                <p className="mt-1.5 leading-relaxed text-text-3">
                  {coexistence.summary}
                </p>
              </details>
            )}
          </div>
        )}

        {(mihomoConnected || externalTunConflict || canRelease) && (
          <div className="relative z-base flex flex-wrap items-center justify-between gap-2.5 border-t border-line-subtle pt-2.5">
            <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2 min-w-0">
              {serviceStatusFailed || !serviceStatus ? (
                <div className="inline-flex min-h-7 flex-wrap items-center gap-2 text-xs text-text-3">
                  <Shield className="h-3.5 w-3.5 shrink-0" />
                  <span role="status">
                    {serviceStatusFailed ? t('settings.service.statusFailed') : t('common.loading')}
                  </span>
                  {serviceStatusFailed && (
                    <Button variant="ghost" size="xs" onClick={onRefresh}>{t('common.retry')}</Button>
                  )}
                </div>
              ) : serviceAvailable ? (
                <div className="inline-flex min-h-7 items-center gap-2 text-xs">
                  <Shield
                    className={cn(
                      'h-3.5 w-3.5 shrink-0',
                      tunEnabled ? 'text-accent' : 'text-text-3',
                    )}
                  />
                  <label
                    htmlFor="home-tun-switch"
                    className={cn(
                      'font-medium text-text-2',
                      !tunPending && onToggleTun ? 'cursor-pointer hover:text-text' : 'cursor-not-allowed opacity-70',
                    )}
                  >
                    {t('home.tun.title')}
                  </label>
                  <span className="inline-flex min-h-6 min-w-9 items-center justify-center shrink-0">
                    <Switch
                      id="home-tun-switch"
                      checked={tunEnabled}
                      disabled={tunPending || !onToggleTun}
                      onCheckedChange={(checked) => {
                        if (onToggleTun) void onToggleTun(checked);
                      }}
                      ariaLabel={t('home.tun.title')}
                      size="sm"
                      className="after:absolute after:-inset-x-1 after:-inset-y-1.5 after:content-['']"
                    />
                  </span>
                  <span className="font-mono text-xs text-text-faint">
                    {tunPending
                      ? l('切换中…', 'Switching…')
                      : tunEnabled
                        ? t('common.enabled')
                        : t('common.disabled')}
                  </span>
                </div>
              ) : externalTunConflict ? (
                <div className="inline-flex min-h-7 flex-wrap items-center gap-2 text-xs text-text-3">
                  <ShieldOff className="h-3.5 w-3.5 shrink-0 text-text-faint" />
                  <span>
                    {l(
                      '检测到外部 TUN，并行试用暂不接管',
                      'External TUN detected; parallel trial keeps it untouched',
                    )}
                  </span>
                  <span className="text-text-faint select-none" aria-hidden="true">
                    ·
                  </span>
                  <button
                    type="button"
                    onClick={() => navigate('/settings#service-tun')}
                    className="inline-flex min-h-6 items-center gap-1 font-medium text-text-2 hover:text-accent transition-colors cursor-pointer"
                  >
                    <span>{l('服务设置', 'Service Settings')}</span>
                    <ArrowRight className="h-3 w-3" />
                  </button>
                </div>
              ) : canOneClickInstall ? (
                <button
                  type="button"
                  onClick={() => navigate('/settings#service-tun')}
                  className="group inline-flex min-h-7 flex-wrap items-center gap-2 text-xs text-text-2 hover:text-text transition-colors cursor-pointer"
                >
                  <Download className="h-3.5 w-3.5 shrink-0 text-text-3 group-hover:text-accent transition-colors" />
                  <span className="font-medium">{t('home.tun.title')}</span>
                  <span className="text-text-faint select-none" aria-hidden="true">
                    ·
                  </span>
                  <span className="inline-flex items-center gap-1 text-accent group-hover:text-accent-hover transition-colors">
                    <span>{t('settings.service.install')}</span>
                    <ArrowRight className="h-3 w-3" />
                  </span>
                </button>
              ) : (
                <div className="inline-flex min-h-7 flex-wrap items-center gap-2 text-xs text-text-3">
                  <ShieldOff className="h-3.5 w-3.5 shrink-0 text-text-faint" />
                  <span>
                    {serviceStatus.state === 'portable'
                      ? l('TUN 需使用安装版', 'TUN requires the installed edition')
                      : `${t('home.tun.title')} (${t('home.tun.needService')})`}
                  </span>
                  <span className="text-text-faint select-none" aria-hidden="true">
                    ·
                  </span>
                  <button
                    type="button"
                    onClick={() => navigate('/settings#service-tun')}
                    className="inline-flex min-h-6 items-center gap-1 font-medium text-text-2 hover:text-accent transition-colors cursor-pointer"
                  >
                    <span>{t('nav.settings')}</span>
                    <ArrowRight className="h-3 w-3" />
                  </button>
                </div>
              )}

            </div>

            <div className="flex items-center gap-1 shrink-0">
              {canRelease && (
                <NetworkRecovery disabled={tunPending || actionBusy || stopBusy} onRefresh={onRefresh} />
              )}
              {showStopKernelBtn && onStopKernel && (
                <Button
                  variant="ghost"
                  size="sm"
                  loading={stopBusy}
                  onClick={() => {
                    setStopBusy(true);
                    void onStopKernel().finally(() => setStopBusy(false));
                  }}
                  className="h-7 px-2 text-xs text-text-2 hover:text-text"
                >
                  <Square className="h-3 w-3 text-text-3" />
                  {t('home.hero.stopKernel')}
                </Button>
              )}
              <Button
                variant="ghost"
                size="sm"
                disabled={!mihomoConnected || !mixedProxyUrl}
                onClick={() => setEnvModalOpen(true)}
                className="h-7 px-2 text-xs text-text-2 hover:text-text"
              >
                <Terminal className="h-3.5 w-3.5 text-text-3" />
                {t('home.proxyEnv.title')}
              </Button>
            </div>
          </div>
        )}

        {/* Technical details collapsed for calm trust */}
        {kernelStatus?.last_error && (
          <details className="relative z-base rounded-lg starline-glass-trough px-3.5 py-2 text-xs text-text-3">
            <summary className="cursor-pointer font-medium text-text-2 select-none">
              {l('详情（内核状态信息）', 'Details (kernel status)')}
            </summary>
            <p className="mt-1.5 font-mono text-err break-all">{kernelStatus.last_error}</p>
          </details>
        )}

        {(probeError || probeResult) && (
          <div className="relative z-base border-t border-line-subtle pt-3 space-y-2">
            {probeError && (
              <div className="rounded-lg bg-err-soft/55 px-3 py-2 text-xs text-err">
                {l(`检测失败：${probeError}`, `Probe failed: ${probeError}`)}
              </div>
            )}
            {probeResult && (
              <div className="flex flex-wrap items-center gap-2">
                {probeResult.results.map((item) => (
                  <Badge
                    key={item.preset}
                    tone={item.ok ? 'ok' : 'err'}
                    size="sm"
                    title={item.error ? item.error : `${item.url} · HTTP ${item.status_code ?? '—'}`}
                  >
                    {item.ok ? (
                      <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                    ) : (
                      <XCircle className="h-3.5 w-3.5 shrink-0" />
                    )}
                    <span className="font-medium text-text">{item.label}</span>
                    <span className="font-mono text-xs tabular-nums">
                      {item.ok ? formatDelay(item.latency_ms) : l('不可达', 'Unreachable')}
                    </span>
                  </Badge>
                ))}
                <span className="ml-auto font-mono text-xs text-text-faint tabular-nums">
                  {l(`耗时 ${probeResult.elapsed_ms} ms`, `Elapsed ${probeResult.elapsed_ms} ms`)}
                </span>
              </div>
            )}
          </div>
        )}
      </section>

      {overviewError && (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/50 px-3.5 py-2 text-xs text-warn"
        >
          <span className="min-w-0 break-all">
            {overview
              ? l(
                  `统计数据刷新失败（当前显示上次快照）：${overviewError}`,
                  `Overview refresh failed (showing last snapshot): ${overviewError}`,
                )
              : l(
                  `无法加载统计概览：${overviewError}`,
                  `Failed to load overview telemetry: ${overviewError}`,
                )}
          </span>
          <Button variant="secondary" size="xs" onClick={onRefresh}>
            {t('common.retry')}
          </Button>
        </div>
      )}

      {daemonHealthy && activeProfile && (
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2 rounded-xl border border-line-subtle bg-raised px-5 py-3">
          <div className="mr-auto">
            <h3 className="text-sm font-semibold text-text">{l('定向分流', 'Targeted routing')}</h3>
            <p className="mt-1 text-xs text-text-3">{l('为指定服务、网站或应用选择线路。', 'Choose a route for a service, website or app.')}</p>
          </div>
          <div className="flex flex-wrap gap-2">
            {([
              ['service', Sparkles, l('AI 服务', 'AI service')],
              ['website', Globe, l('网站', 'Website')],
              ['process', AppWindow, l('应用', 'App')],
            ] as const).map(([kind, Icon, label]) => (
              <Button key={kind} variant="secondary" size="sm" onClick={() => navigate(`/rules?kind=${kind}`)}>
                <Icon className="h-3.5 w-3.5 text-accent" />{label}
              </Button>
            ))}
          </div>
        </div>
      )}

      {showMetrics && !overviewError && (
        <KpiSlab
          columns={3}
          className="[&_.kpi-cell]:py-3.5"
          loading={loading && !overview}
          items={[
            {
              label: l('活跃连接', 'Active connections'),
              value: mihomoConnected ? overview?.active_count ?? '—' : '—',
              hint: mihomoConnected ? l('查看实时连接', 'View connections') : l('内核未连接', 'Kernel disconnected'),
              onClick: mihomoConnected ? () => navigate('/diagnostics?tab=connections') : undefined,
            },
            {
              label: (
                <span className="inline-flex items-center gap-1">
                  {l('今日流量', "Today's traffic")}
                  {transportBytes > 0 && (
                    <HelpTip
                      text={l(`已单独统计内部传输 ${formatBytes(transportBytes)}，不计入此处的流量。`,
                        `${formatBytes(transportBytes)} of internal transport is counted separately and excluded here.`)}
                      label={t('connections.transport')}
                    />
                  )}
                </span>
              ),
              value: hasTraffic ? formatBytes(todayUp + todayDown) : '—',
              hint: hasTraffic
                ? `↑ ${formatBytes(todayUp)} · ↓ ${formatBytes(todayDown)}`
                : l('等待采样', 'Awaiting samples'),
            },
            {
              label: (
                <span className="inline-flex items-center gap-1">
                  <span>{t('home.kpi.drops')}</span>
                  <HelpTip
                    text={GLOSSARY.cliff_drop.summary}
                    label={t('routing.kpi.anomalyHelpLabel')}
                  />
                </span>
              ),
              value: hasSamples ? drops ?? '—' : '—',
              unit: hasSamples && drops != null ? l('次', '') : undefined,
              tone: hasSamples && drops ? 'warn' : 'default',
              hint: !hasSamples || drops == null
                ? l('等待连接结束', 'Awaiting closed connections')
                : suspected > 0 ? t('diag.suspectedTotal', { count: suspected })
                  : drops > 0 ? l('查看中断详情', 'Inspect drops') : t('home.diag.allCalm'),
              onClick: onOpenDrops,
            },
          ]}
        />
      )}

      {mihomoConnected && businessGroups.length > 0 && (
        <Panel className="starline-glint-soft h-auto gap-2.5" padding="md">
          <PanelHeader
            icon={<GitBranch className="h-4 w-4" />}
            title={t('home.quickSwitch.title')}
            actions={
              <Button
                variant="ghost"
                size="xs"
                onClick={() => navigate('/proxies')}
                className="h-7 px-2 text-xs text-accent hover:text-accent-hover"
              >
                {t('home.quickSwitch.viewAll')}
                <ArrowRight className="h-3 w-3" />
              </Button>
            }
          />

          {/* Quick pills for primary measured business group (pinned nodes first) */}
          {showPrimaryQuickCard && primaryGroup && (
            <div
              className={cn(
                'space-y-2.5',
                remainingGroups.length > 0 && 'border-b border-line-subtle pb-3',
              )}
            >
              <div className="flex items-center justify-between gap-2 text-xs text-text-3">
                <button
                  type="button"
                  onClick={() =>
                    navigate(`/proxies?group=${encodeURIComponent(primaryGroup.name)}`)
                  }
                  className="flex min-h-6 items-center gap-2 min-w-0 hover:text-accent transition-colors cursor-pointer"
                >
                  <span
                    className={cn(
                      'h-1.5 w-1.5 rounded-full shrink-0',
                      primaryGroup.alive ? 'bg-ok' : 'bg-err',
                    )}
                  />
                  <span className="font-medium text-text-2 cjk-truncate" title={primaryGroup.name}>
                    {parseProxyLabel(primaryGroup.name).cleanName}
                  </span>
                  {AUTO_GROUP_TYPES.has(primaryGroup.type) && (
                    <span className="text-micro text-text-faint shrink-0">
                      {formatGroupTypeLabel(primaryGroup.type, locale)}
                    </span>
                  )}
                </button>
                <span
                  className={cn(
                    'font-mono tabular-nums shrink-0',
                    primaryGroup.delay_ms > 0
                      ? delayHealthTextClass(
                          resolveDelayHealth(primaryGroup.delay_health, primaryGroup.alive, primaryGroup.delay_ms),
                        )
                      : 'text-micro text-text-faint',
                  )}
                >
                  {primaryGroup.delay_ms > 0 ? formatDelay(primaryGroup.delay_ms) : t('proxies.untested')}
                </span>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {primaryMembers.slice(0, 6).map((member) => {
                  const active = member === primaryGroup.now;
                  const busy = switchingKey === `${primaryGroup.name}::${member}`;
                  const isPinned = primaryPinnedSet.has(member);
                  const parsedMember = parseProxyLabel(
                    member,
                    primaryGroup.member_meta?.[member]?.type,
                  );
                  return (
                    <button
                      key={member}
                      type="button"
                      disabled={active || busy}
                      title={member}
                      onClick={() => void handleQuickSwitch(primaryGroup, member)}
                      className={cn(
                        'relative inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs transition-colors max-w-full',
                        active
                          ? 'border-accent-border/45 bg-selected/75 text-accent shadow-inset-highlight cursor-default'
                          : 'border-transparent bg-hover/20 text-text-2 hover:bg-hover/42 hover:text-text cursor-pointer',
                      )}
                    >
                      <span
                        className={cn(
                          'inline-flex items-center gap-1.5 max-w-full',
                          busy && 'invisible',
                        )}
                      >
                        {isPinned ? (
                          <Star
                            className="h-3 w-3 shrink-0 text-warn fill-current"
                            aria-label={t('home.quickSwitch.pinned')}
                          />
                        ) : (
                          <span
                            className={cn(
                              'h-1.5 w-1.5 rounded-full shrink-0',
                              active ? 'bg-accent' : 'bg-transparent',
                            )}
                            aria-hidden="true"
                          />
                        )}
                        <span className="cjk-truncate max-w-[180px]">{parsedMember.cleanName}</span>
                      </span>
                      {busy && (
                        <span className="absolute inset-0 inline-flex items-center justify-center">
                          <Loader2 className="h-3.5 w-3.5 animate-spin text-accent" />
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {remainingGroups.length > 0 && (
            <ul className="grid grid-cols-[minmax(0,1fr)_auto_auto_auto] content-start gap-x-3 divide-y divide-line-subtle">
              {remainingGroups.map((g) => {
                const health = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
                const isAuto = AUTO_GROUP_TYPES.has(g.type);
                const pinnedList = pinnedNodes[g.name] ?? [];
                const hasPinned = pinnedList.length > 0;
                const groupLabel = parseProxyLabel(g.name);
                const hasValidDelay = Number.isFinite(g.delay_ms) && g.delay_ms > 0;
                return (
                  <li key={g.name} className="col-span-4 grid grid-cols-subgrid min-w-0">
                    <button
                      type="button"
                      onClick={() => navigate(`/proxies?group=${encodeURIComponent(g.name)}`)}
                      className="group col-span-4 grid grid-cols-subgrid items-center rounded-md px-2.5 py-2 text-left hover:bg-hover/35 transition-colors cursor-pointer min-w-0"
                    >
                      <div className="flex items-center gap-2.5 min-w-0 overflow-hidden">
                        <span
                          className={cn(
                            'h-1.5 w-1.5 rounded-full shrink-0',
                            g.alive ? 'bg-ok' : 'bg-err',
                          )}
                        />
                        <div className="min-w-0 flex-1 overflow-hidden">
                          <div className="flex items-center gap-1.5 min-w-0">
                            <span className="text-xs font-medium text-text cjk-truncate" title={g.name}>
                              {groupLabel.cleanName}
                            </span>
                            {hasPinned && (
                              <Star
                                className="h-3 w-3 shrink-0 text-warn fill-current"
                                aria-label={t('home.quickSwitch.pinned')}
                              />
                            )}
                          </div>
                          <ChainPathStrip
                            group={g}
                            groupByName={groupByName}
                            variant="compact"
                          />
                        </div>
                      </div>
                      {isAuto ? (
                        <span className="text-micro text-text-faint whitespace-nowrap">
                          {formatGroupTypeLabel(g.type, locale)}
                        </span>
                      ) : (
                        <span aria-hidden="true" />
                      )}
                      <span
                        className={cn(
                          'font-mono text-xs tabular-nums whitespace-nowrap text-right',
                          !hasValidDelay
                            ? 'text-micro text-text-faint'
                            : health === 'ok'
                              ? 'text-text-2'
                              : delayHealthTextClass(health),
                        )}
                      >
                        {hasValidDelay ? formatDelay(g.delay_ms) : t('proxies.untested')}
                      </span>
                      <ArrowRight className="h-3.5 w-3.5 text-text-faint opacity-40 group-hover:opacity-100 group-hover:text-accent transition-all shrink-0" />
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
        </Panel>
      )}

      {/* Terminal Proxy Env Dialog */}
      <Dialog.Root open={envModalOpen && mihomoConnected && Boolean(mixedProxyUrl)} onOpenChange={setEnvModalOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
          <Dialog.Content
            aria-describedby={undefined}
            className="starline-glass-overlay fixed left-1/2 top-[20%] z-modal w-[calc(100vw-24px)] max-w-[640px] -translate-x-1/2 rounded-xl border p-5 focus:outline-none space-y-4"
          >
            <div className="flex items-center justify-between gap-3">
              <Dialog.Title className="text-base font-semibold text-text">
                {t('home.proxyEnv.title')}
              </Dialog.Title>
              <Dialog.Close asChild>
                <Button variant="ghost" size="xs" aria-label={t('common.closeDialog')} className="h-7 w-7 px-0">
                  <X className="h-4 w-4" />
                </Button>
              </Dialog.Close>
            </div>
            <p className="text-sm text-text-2 leading-relaxed">
              {isEn ? (
                <>
                  When CLI tools (<code className="font-mono">git</code>,{' '}
                  <code className="font-mono">curl</code>,{' '}
                  <code className="font-mono">pnpm</code>) bypass the system proxy, copy the snippet below to route your terminal through the local proxy port.
                </>
              ) : (
                <>
                  当命令行工具（如 <code className="font-mono">git</code>、
                  <code className="font-mono">curl</code>、
                  <code className="font-mono">pnpm</code>）未走系统代理时，复制以下对应终端的命令即可临时接入本地代理端口。
                </>
              )}
            </p>
            <ProxyEnvCopy hideHeader proxyUrl={mixedProxyUrl} />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </div>
  );
}
