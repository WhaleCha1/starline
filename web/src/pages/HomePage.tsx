import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import {
  Activity,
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
  ActiveConnection,
  CoexistenceStatusResponse,
  HealthResponse,
  KernelStatusResponse,
  OverviewResponse,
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
  EmptyStateGlyph,
  GLOSSARY,
  HelpTip,
  HeroOrbitMotif,
  KpiSlab,
  Panel,
  PanelHeader,
  resolveSysProxyState,
  Switch,
  sysProxyNeedsRecovery,
} from '../components/ui';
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
  health: HealthResponse | null;
  mihomoConnected: boolean;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  serviceStatus?: ServiceStatusResponse | null;
  serviceStatusFailed?: boolean;
  tunPending?: boolean;
  onToggleTun?: (enabled: boolean) => Promise<void>;
  profiles: ProfileItem[];
  proxyGroups: ProxyGroup[];
  activeConns?: ActiveConnection[];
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

  const [overview, setOverview] = useState<OverviewResponse | null>(null);
  const [overviewError, setOverviewError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [envModalOpen, setEnvModalOpen] = useState(false);
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [takeoverBusy, setTakeoverBusy] = useState(false);
  const [stopBusy, setStopBusy] = useState(false);
  const [coexistence, setCoexistence] = useState<CoexistenceStatusResponse | null>(null);
  const [parallelBusy, setParallelBusy] = useState(false);
  const [restorePortBusy, setRestorePortBusy] = useState(false);

  useEffect(() => {
    if (mihomoConnected || profiles.length === 0) {
      setCoexistence(null);
      return;
    }
    let cancelled = false;
    const ctrl = new AbortController();

    const loadCoexistence = async () => {
      try {
        const res = await api.coexistenceStatus(ctrl.signal);
        if (!cancelled) setCoexistence(res);
      } catch {
        if (!cancelled) setCoexistence(null);
      }
    };

    void loadCoexistence();
    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [mihomoConnected, profiles.length, refreshTick]);

  useEffect(() => {
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchOverview = async () => {
      try {
        const res = await api.overview('24h', ctrl.signal);
        if (cancelled) return;
        setOverview(res);
        setOverviewError(null);
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setOverviewError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    void fetchOverview();
    const timer = window.setInterval(() => void fetchOverview(), 6000);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearInterval(timer);
    };
  }, [refreshTick]);

  const handleRunQuickProbe = async () => {
    setProbePending(true);
    setProbeError(null);
    try {
      const res = await api.quickProbe();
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
      const msg = err instanceof Error ? err.message : String(err);
      setProbeError(msg);
      toast.error(
        l(`连通性检测失败：${msg}`, `Connectivity check failed: ${msg}`),
        { duration: 8000 },
      );
    } finally {
      setProbePending(false);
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

  const mixedProxyUrl =
    kernelStatus?.mixed_proxy_url ||
    kernelStatus?.proxy_url ||
    runtimeConfig?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');

  const todayUp = overview?.today_up_bytes ?? 0;
  const todayDown = overview?.today_down_bytes ?? 0;
  const todayAnomaly =
    overview?.today_anomaly_drop_count ??
    overview?.today_cliff_drop_count ??
    overview?.anomaly_drop_count ??
    overview?.cliff_drop_count ??
    0;
  const todayIdleRecycle =
    overview?.today_idle_recycle_count ?? overview?.idle_recycle_count ?? 0;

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
  const tunEnabled = Boolean(serviceStatus?.tun_enabled);
  const canOneClickInstall = Boolean(serviceStatus?.can_one_click_install);
  const portAutoShifted = Boolean(kernelStatus?.port_auto_shifted);
  const preferredPort = kernelStatus?.preferred_port ?? 7897;
  const currentMixedPort = kernelStatus?.mixed_port ?? runtimeConfig?.mixed_port ?? 7898;

  const fastest = useMemo(() => {
    if (overview?.fastest_business_group?.name) {
      return overview.fastest_business_group;
    }
    const candidates = businessGroups
      .filter((g) => g.alive && g.delay_ms > 0)
      .sort((a, b) => a.delay_ms - b.delay_ms);
    if (candidates.length === 0) return null;
    const f = candidates[0];
    return { name: f.name, now: f.now, delay_ms: f.delay_ms, alive: f.alive };
  }, [overview?.fastest_business_group, businessGroups]);

  const modeLabel =
    mode === 'rule'
      ? l('规则分流', 'Rule Mode')
      : mode === 'global'
        ? l('全局代理', 'Global Mode')
        : l('直连模式', 'Direct Mode');
  const activeProfile = profiles.find((p) => p.active) ?? null;
  const sysProxyInfo = useMemo(
    () => resolveSysProxyState(sysProxy, mixedProxyUrl),
    [sysProxy, mixedProxyUrl],
  );

  // Determine hero status state in plain language
  const heroState = useMemo(() => {
    if (sysProxyNeedsRecovery(sysProxy, mihomoConnected)) {
      return {
        tone: 'warn' as const,
        beaconClass: 'bg-warn',
        badgeText: l('需恢复网络', 'Recovery Needed'),
        title: t('banner.sysproxyResidue.title'),
        summary: t('banner.sysproxyResidue.summary'),
        primaryAction: 'recover' as const,
      };
    }
    if (kernelStatus?.state === 'degraded') {
      return {
        tone: 'err' as const,
        beaconClass: 'bg-err',
        badgeText: l('内核已熔断', 'Kernel Degraded'),
        title: l('托管内核连续启动失败', 'Managed kernel failed repeatedly'),
        summary: l(
          '已自动暂停重试以保护系统稳定。可查看详情、回滚配置或重新启动。',
          'Automatic retries paused for stability. Inspect details, roll back config, or restart.',
        ),
        primaryAction: 'start' as const,
      };
    }
    if (!mihomoConnected) {
      return {
        tone: 'offline' as const,
        beaconClass: 'bg-text-faint',
        badgeText:
          kernelStatus?.state === 'starting'
            ? l('正在启动', 'Starting')
            : l('内核未启动', 'Kernel Stopped'),
        title: profiles.length === 0 ? t('wizard.title') : t('home.hero.stopped'),
        summary:
          profiles.length === 0
            ? l(
                '导入订阅或从 Clash Verge 迁入配置后，即可开启稳定代理与长连接观测。',
                'Import a subscription or migrate from Clash Verge to start reliable proxying and long-connection telemetry.',
              )
            : l(
                '启动本地托管内核后，即可连接节点并开启系统代理。',
                'Start the managed local kernel to connect nodes and enable the system proxy.',
              ),
        primaryAction: (profiles.length === 0 ? 'wizard' : 'start') as 'wizard' | 'start',
      };
    }
    const qh = overview?.quick_health ?? 'ok';
    if (qh === 'err') {
      return {
        tone: 'err' as const,
        beaconClass: 'bg-err',
        badgeText: l('部分异常', 'Degraded'),
        title: l('部分线路当前不可达', 'Some lines are unreachable'),
        summary: l(
          '建议执行连通性检测或切换至备用线路。',
          'Run a connectivity check or switch to a backup line.',
        ),
        primaryAction: 'probe' as const,
      };
    }
    if (qh === 'warn' || todayAnomaly > 0) {
      return {
        tone: 'warn' as const,
        beaconClass: 'bg-warn',
        badgeText: l('运行中 · 需关注', 'Running · Attention'),
        title: l('网络运行正常，存在稳定性提醒', 'Online with stability notices'),
        summary: l(
          '可前往诊断页查看异常连接分布与节点可靠性。',
          'Open Diagnostics to inspect abnormal connection drops and node reliability.',
        ),
        primaryAction: 'probe' as const,
      };
    }
    return {
      tone: 'ok' as const,
      beaconClass: 'bg-accent starline-beacon',
      badgeText:
        kernelStatus?.state === 'external'
          ? t('home.hero.external')
          : l('星轨在线', 'Starline Online'),
      title: t('home.hero.connected'),
      // Avoid repeating the external-proxy notice when the blue port-shift banner is already visible
      summary:
        !portAutoShifted && sysProxyInfo.state === 'external'
          ? t('home.hero.externalProxyHint', { server: sysProxyInfo.actualServer })
          : '',
      primaryAction: 'probe' as const,
    };
  }, [
    sysProxy,
    sysProxyInfo,
    portAutoShifted,
    kernelStatus,
    mihomoConnected,
    profiles.length,
    overview?.quick_health,
    todayAnomaly,
    isEn,
    t,
  ]);

  const handlePrimaryHeroAction = async () => {
    if (heroState.primaryAction === 'wizard') {
      onOpenWizard();
      return;
    }
    if (heroState.primaryAction === 'recover') {
      setActionBusy(true);
      try {
        await onRecoverSysProxy();
      } finally {
        setActionBusy(false);
      }
      return;
    }
    if (heroState.primaryAction === 'start') {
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
    heroState.primaryAction === 'start' &&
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
          'starline-hero-card starline-glass-panel starline-glint-strong rounded-xl border p-4 sm:px-5 sm:py-4 min-w-0 space-y-3',
          heroState.tone === 'warn' && 'border-warn-border',
          heroState.tone === 'err' && 'border-err-border',
        )}
      >
        <HeroOrbitMotif />

        {/* Band 1: Header row (quiet optical metadata + hero title + primary action) */}
        <div className="relative z-base flex flex-wrap items-start justify-between gap-5 min-w-0">
          <div className="space-y-2 min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-3">
              <span
                className={cn('h-1.5 w-1.5 rounded-full shrink-0', heroState.beaconClass)}
                aria-hidden="true"
              />
              <span
                role="status"
                aria-live="polite"
                className={cn(
                  'font-medium',
                  heroState.tone === 'warn'
                    ? 'text-warn'
                    : heroState.tone === 'err'
                      ? 'text-err'
                      : heroState.tone === 'ok'
                        ? 'text-text-2'
                        : 'text-text-3',
                )}
              >
                {heroState.badgeText}
              </span>
              <span className="text-text-faint select-none" aria-hidden="true">
                ·
              </span>
              <span>{modeLabel}</span>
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

            <h2 className="text-hero font-semibold tracking-tight text-text cjk-label">
              {heroState.title}
            </h2>

            {(heroSubtitle || showTakeoverLink) && (
              <p
                className={cn(
                  'text-xs text-text-3 leading-relaxed',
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

          <div className="relative z-base flex flex-wrap items-center gap-2 shrink-0">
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
            ) : (
              <Button
                variant="solid"
                size="md"
                loading={probePending || actionBusy}
                disabled={parallelBusy}
                onClick={() => void handlePrimaryHeroAction()}
              >
                {heroState.primaryAction === 'recover' ? (
                  <RotateCcw className="h-3.5 w-3.5" />
                ) : (
                  <Play className="h-3.5 w-3.5" />
                )}
                {heroState.primaryAction === 'wizard'
                  ? l('开始 2 步配置', 'Start 2-Step Setup')
                  : heroState.primaryAction === 'recover'
                    ? t('home.hero.recoverNetwork')
                    : heroState.primaryAction === 'start'
                      ? t('home.hero.startKernel')
                      : l('一键连通性检测', 'Run Connectivity Check')}
              </Button>
            )}
          </div>
        </div>

        {/* Band 2: Full-width recessed optical glass troughs */}
        {portAutoShifted && (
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

        {/* Band 3: Slim horizontal utility strip (TUN + anomaly notice + terminal env) */}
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
                  {t('home.tun.title')} ({t('home.tun.needService')})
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

            {todayAnomaly > 0 && (
              <>
                <span className="hidden sm:block h-3.5 w-px bg-line-subtle shrink-0" aria-hidden="true" />
                <button
                  type="button"
                  onClick={() => navigate('/diagnostics?tab=connections&cliff=1')}
                  className="inline-flex min-h-7 items-center gap-1.5 text-xs text-warn hover:underline transition-colors cursor-pointer"
                >
                  <Activity className="h-3.5 w-3.5 shrink-0" />
                  <span className="tabular-nums">
                    {l(
                      `近 24h 异常中断 ${todayAnomaly} 次`,
                      `${todayAnomaly} abnormal drops in 24h`,
                    )}
                  </span>
                  <ArrowRight className="h-3 w-3" />
                </button>
              </>
            )}
            {todayAnomaly === 0 && todayIdleRecycle > 0 && (
              <>
                <span className="hidden sm:block h-3.5 w-px bg-line-subtle shrink-0" aria-hidden="true" />
                <span className="text-xs text-text-faint tabular-nums">
                  {l(
                    `近 24h 含 ${todayIdleRecycle} 次正常空闲回收`,
                    `${todayIdleRecycle} normal idle recycles in 24h`,
                  )}
                </span>
              </>
            )}
          </div>

          <div className="flex items-center gap-1 shrink-0">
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
              onClick={() => setEnvModalOpen(true)}
              className="h-7 px-2 text-xs text-text-2 hover:text-text"
            >
              <Terminal className="h-3.5 w-3.5 text-text-3" />
              {t('home.proxyEnv.title')}
            </Button>
          </div>
        </div>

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

      {/* 3-cell Telemetry KPI Slab (system proxy lives solely in Topbar) */}
      <KpiSlab
        columns={3}
        className="[&_.kpi-cell]:py-3.5"
        loading={loading && !overview}
        items={[
          {
            label: l('最快可用线路', 'Fastest Available Line'),
            value: fastest ? Math.round(fastest.delay_ms) : '—',
            unit: fastest ? 'ms' : undefined,
            tone: fastest
              ? resolveDelayHealth(undefined, fastest.alive, fastest.delay_ms) === 'warn'
                ? 'warn'
                : resolveDelayHealth(undefined, fastest.alive, fastest.delay_ms) === 'err'
                  ? 'err'
                  : 'default'
              : 'default',
            hint: fastest
              ? `${parseProxyLabel(fastest.name).cleanName} · ${parseProxyLabel(fastest.now).cleanName}`
              : mihomoConnected
                ? l('暂无已测速线路', 'No tested lines yet')
                : l('内核启动后自动测速', 'Auto-tested after kernel starts'),
            onClick: () =>
              navigate(
                fastest ? `/proxies?group=${encodeURIComponent(fastest.name)}` : '/proxies',
              ),
          },
          {
            label: l('今日流量', "Today's Traffic"),
            value: overview ? formatBytes(todayUp + todayDown) : '—',
            hint: overview
              ? `↑ ${formatBytes(todayUp)} · ↓ ${formatBytes(todayDown)}`
              : l('本地当日 00:00 起统计', 'Counted from local midnight'),
          },
          {
            label: (
              <span className="inline-flex items-center gap-1">
                <span>{t('home.kpi.drops')}</span>
                <HelpTip
                  text={GLOSSARY.cliff_drop.summary}
                  label={l('异常中断与空闲回收的区别', 'Difference between abnormal drops and idle recycles')}
                />
              </span>
            ),
            value: overview ? todayAnomaly : '—',
            unit: overview ? l('次', '') : undefined,
            tone: todayAnomaly > 0 ? 'warn' : 'default',
            hint:
              todayAnomaly > 0
                ? l('点击前往诊断页查详情', 'Click to inspect in Diagnostics')
                : t('home.diag.allCalm'),
            onClick: () => navigate('/diagnostics?tab=connections&cliff=1'),
          },
        ]}
      />

      {/* Full-width Quick Line Switch */}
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

        {businessGroups.length === 0 ? (
          <div className="flex flex-col items-center justify-center px-4 py-8 text-center text-xs text-text-3 gap-2.5">
            {profiles.length === 0 ? (
              <>
                <EmptyStateGlyph variant="profiles" />
                <p>{t('home.hero.noProfile')}</p>
                <Button
                  variant="secondary"
                  size="xs"
                  className="h-7 px-2.5 text-xs"
                  onClick={() => navigate('/profiles')}
                >
                  {l('前往订阅页导入', 'Import in Profiles')}
                </Button>
              </>
            ) : !mihomoConnected ? (
              <>
                <EmptyStateGlyph variant="standby" />
                <p>{l('内核启动后将自动加载当前配置的策略组', 'Proxy groups load automatically once the kernel starts')}</p>
                <Button
                  variant="ghost"
                  size="xs"
                  className="h-7 px-2.5 text-xs text-text-2 hover:text-text"
                  onClick={() => navigate('/profiles')}
                >
                  {t('home.sub.manage')}
                </Button>
              </>
            ) : (
              <>
                <EmptyStateGlyph variant="proxies" />
                <p>{t('home.quickSwitch.empty')}</p>
                <Button
                  variant="secondary"
                  size="xs"
                  className="h-7 px-2.5 text-xs"
                  onClick={() => navigate('/profiles')}
                >
                  {l('检查订阅配置', 'Inspect Profiles')}
                </Button>
              </>
            )}
          </div>
        ) : remainingGroups.length > 0 ? (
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
        ) : (
          <div className="mt-auto flex items-center justify-between gap-2 pt-1 text-xs text-text-faint">
            <span>
              {l(
                '当前仅检测到 1 个常用策略组，点击上方节点即可快速切换。',
                'Only 1 primary group detected; click any node above to switch immediately.',
              )}
            </span>
            <button
              type="button"
              onClick={() =>
                navigate(
                  primaryGroup
                    ? `/proxies?group=${encodeURIComponent(primaryGroup.name)}`
                    : '/proxies',
                )
              }
              className="inline-flex min-h-6 items-center gap-1 shrink-0 font-medium text-text-3 hover:text-accent transition-colors cursor-pointer"
            >
              <span>{l('测速与管理', 'Test & Manage')}</span>
              <ArrowRight className="h-3 w-3" />
            </button>
          </div>
        )}
      </Panel>

      {/* Terminal Proxy Env Dialog */}
      <Dialog.Root open={envModalOpen} onOpenChange={setEnvModalOpen}>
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
            <p className="text-xs text-text-3 leading-relaxed">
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
