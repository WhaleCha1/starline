import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import * as Switch from '@radix-ui/react-switch';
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
  Terminal,
  X,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { ApiError, api } from '../api';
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
  Badge,
  Button,
  GLOSSARY,
  HelpTip,
  KpiSlab,
  Panel,
  PanelHeader,
  resolveSysProxyState,
  sysProxyNeedsRecovery,
} from '../components/ui';
import { ProxyEnvCopy } from '../components/ProxyEnvCopy';

export interface HomePageProps {
  health: HealthResponse | null;
  mihomoConnected: boolean;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  serviceStatus?: ServiceStatusResponse | null;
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
  onStartKernel: () => Promise<void>;
  onOpenPortConflict: (port: number) => void;
}

/** Extremely restrained astronomical orbital arc overlay (token-driven CSS only). */
function HeroOrbitMotif() {
  return (
    <svg
      viewBox="0 0 360 180"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className="pointer-events-none select-none absolute right-0 top-0 h-full w-auto max-w-[52%] opacity-60"
      aria-hidden="true"
    >
      <circle
        cx="312"
        cy="34"
        r="128"
        stroke="var(--accent-orbit-faint)"
        strokeWidth="1"
      />
      <ellipse
        cx="306"
        cy="42"
        rx="168"
        ry="74"
        transform="rotate(-14 306 42)"
        stroke="var(--accent-orbit-line)"
        strokeWidth="1"
      />
      <circle
        cx="306"
        cy="42"
        r="54"
        stroke="var(--accent-orbit-faint)"
        strokeWidth="1"
        strokeDasharray="3 5"
      />
      <circle cx="242" cy="96" r="2.5" fill="var(--accent-primary)" fillOpacity="0.6" />
      <circle cx="312" cy="34" r="3" fill="var(--accent-primary)" fillOpacity="0.38" />
    </svg>
  );
}

export function HomePage({
  mihomoConnected,
  kernelStatus,
  sysProxy,
  serviceStatus,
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
  onStartKernel,
}: HomePageProps) {
  const navigate = useNavigate();
  const [overview, setOverview] = useState<OverviewResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [envModalOpen, setEnvModalOpen] = useState(false);
  const [switchingKey, setSwitchingKey] = useState<string | null>(null);
  const [actionBusy, setActionBusy] = useState(false);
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
      } catch {
        // keep last snapshot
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
        toast.success(`连通性检测通过（${okCount}/${res.results.length} 可达）`);
      } else if (okCount > 0) {
        toast.warning(`部分目标可达（${okCount}/${res.results.length}）`);
      } else {
        toast.error('当前代理目标全部不可达，请检查节点或代理端口', { duration: Infinity });
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setProbeError(msg);
      toast.error(`连通性检测失败：${msg}`, { duration: Infinity });
    } finally {
      setProbePending(false);
    }
  };

  const handleQuickSwitch = async (group: ProxyGroup, target: string) => {
    if (target === group.now) return;
    setSwitchingKey(`${group.name}::${target}`);
    try {
      const res = await api.switchProxy(group.name, { target, close_conns: false });
      toast.success(`已切换 ${res.group} → ${res.now}`);
      onRefresh();
    } catch (err) {
      toast.error(`切换失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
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

  const businessGroups = useMemo(() => {
    const visible = proxyGroups.filter((g) => !g.hidden);
    const biz = visible.filter((g) => g.tier !== 'infra' && g.tier !== 'pool');
    return (biz.length > 0 ? biz : visible).slice(0, 6);
  }, [proxyGroups]);

  const primaryGroup = businessGroups[0] ?? null;
  const showPrimaryQuickCard = Boolean(primaryGroup && (primaryGroup.all ?? []).length > 0);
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

  const modeLabel = mode === 'rule' ? '规则分流' : mode === 'global' ? '全局代理' : '直连模式';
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
        badgeText: '需恢复网络',
        title: '检测到残留的系统代理设置',
        summary: '内核未运行但系统代理仍指向 Starline，建议一键还原网络设置。',
        primaryAction: 'recover' as const,
      };
    }
    if (kernelStatus?.state === 'degraded') {
      return {
        tone: 'err' as const,
        beaconClass: 'bg-err',
        badgeText: '内核已熔断',
        title: '托管内核连续启动失败',
        summary: '已自动暂停重试以保护系统稳定。可查看详情、回滚配置或重新启动。',
        primaryAction: 'start' as const,
      };
    }
    if (!mihomoConnected) {
      return {
        tone: 'offline' as const,
        beaconClass: 'bg-text-faint',
        badgeText: kernelStatus?.state === 'starting' ? '正在启动' : '内核未启动',
        title: profiles.length === 0 ? '欢迎使用 Starline' : '内核尚未启动',
        summary:
          profiles.length === 0
            ? '导入订阅或从 Clash Verge 迁入配置后，即可开启稳定代理与长连接观测。'
            : '启动本地托管内核后，即可连接节点并开启系统代理。',
        primaryAction: (profiles.length === 0 ? 'wizard' : 'start') as 'wizard' | 'start',
      };
    }
    const qh = overview?.quick_health ?? 'ok';
    if (qh === 'err') {
      return {
        tone: 'err' as const,
        beaconClass: 'bg-err',
        badgeText: '部分异常',
        title: '部分线路当前不可达',
        summary: '建议执行连通性检测或切换至备用线路。',
        primaryAction: 'probe' as const,
      };
    }
    if (qh === 'warn' || todayAnomaly > 0) {
      return {
        tone: 'warn' as const,
        beaconClass: 'bg-warn',
        badgeText: '运行中 · 需关注',
        title: '网络运行正常，存在稳定性提醒',
        summary: '可前往诊断页查看异常连接分布与节点可靠性。',
        primaryAction: 'probe' as const,
      };
    }
    return {
      tone: 'ok' as const,
      beaconClass: 'bg-accent starline-beacon',
      badgeText: kernelStatus?.state === 'external' ? '外部内核在线' : '星轨在线',
      title: '网络畅通',
      summary:
        sysProxyInfo.state === 'external'
          ? `当前系统代理正指向其他程序（${sysProxyInfo.actualServer}），可在顶部栏切换接管。`
          : '',
      primaryAction: 'probe' as const,
    };
  }, [sysProxy, sysProxyInfo, kernelStatus, mihomoConnected, profiles.length, overview?.quick_health, todayAnomaly, modeLabel]);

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
      toast.success(
        `已切回首选端口 ${res.port ?? preferredPort}${res.sysproxy_updated ? '（已同步更新系统代理）' : ''}`,
      );
      onRefresh();
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        toast.warning(`首选端口 ${preferredPort} 仍被其他程序占用，请先退出占用程序后再切回`);
      } else {
        toast.error(`切回首选端口失败：${err instanceof Error ? err.message : String(err)}`, {
          duration: Infinity,
        });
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
      toast.success(`已在独立端口 ${port} 启动并行试用（不影响当前运行的 Clash Verge）`);
      onRefresh();
    } catch (err) {
      if (activated) onRefresh();
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(`并行试用启动失败：${msg}`, { duration: Infinity });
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
    if (coexistence.port_in_use) tags.push(`端口 ${coexistence.default_port}`);
    if (coexistence.has_wintun_adapter) tags.push('虚拟网卡 (TUN)');
    if (coexistence.external_sysproxy) tags.push('系统代理');
    if (tags.length === 0 && (coexistence.external_kernels?.length ?? 0) > 0) {
      tags.push('外部代理进程');
    }
    return tags;
  }, [coexistence]);

  const externalTunConflict = Boolean(
    !mihomoConnected && coexistence?.conflict_detected && coexistence.has_wintun_adapter,
  );

  const heroSubtitle = showParallelTrial
    ? '检测到本机正在运行其他代理，建议在独立端口并行试用，不修改系统代理与 TUN，互不干扰。'
    : heroState.summary;

  return (
    <div className="space-y-4 min-w-0">
      {/* Starline Orbital Hero Status Card (banded full-width layout) */}
      <section
        role="status"
        aria-live="polite"
        className={cn(
          'starline-hero-card rounded-xl border bg-raised shadow-card p-5 min-w-0 space-y-4',
          heroState.tone === 'warn' && 'border-warn-border',
          heroState.tone === 'err' && 'border-err-border',
          heroState.tone !== 'warn' && heroState.tone !== 'err' && 'border-line',
        )}
      >
        <HeroOrbitMotif />

        {/* Band 1: Header row (status + title + primary action) */}
        <div className="relative z-base flex flex-wrap items-start justify-between gap-4 min-w-0">
          <div className="space-y-1.5 min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={cn('h-2 w-2 rounded-full shrink-0', heroState.beaconClass)}
                aria-hidden="true"
              />
              {heroState.tone !== 'offline' && (
                <Badge
                  tone={
                    heroState.tone === 'ok'
                      ? 'accent'
                      : heroState.tone === 'warn'
                        ? 'warn'
                        : 'err'
                  }
                  size="xs"
                >
                  {heroState.badgeText}
                </Badge>
              )}
              <Badge tone="neutral" mono size="xs">
                {modeLabel}
              </Badge>
              {activeProfile && (
                <Badge tone="neutral" size="xs">
                  {activeProfile.name}
                </Badge>
              )}
            </div>

            <h2 className="text-heading font-semibold text-text cjk-label">
              {heroState.title}
            </h2>

            {heroSubtitle && (
              <p className="text-xs text-text-2 leading-relaxed max-w-[68ch]">
                {heroSubtitle}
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
                  并行试用 ({coexistence.suggested_parallel_port})
                </Button>
                <Button
                  variant="secondary"
                  size="md"
                  loading={actionBusy}
                  disabled={parallelBusy}
                  onClick={() => void handlePrimaryHeroAction()}
                >
                  <Play className="h-3.5 w-3.5" />
                  直接启动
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
                  ? '开始 2 步配置'
                  : heroState.primaryAction === 'recover'
                    ? '一键恢复网络'
                    : heroState.primaryAction === 'start'
                      ? '启动内核'
                      : '一键连通性检测'}
              </Button>
            )}
          </div>
        </div>

        {/* Band 2: Full-width contextual banners (never squeezed beside CTA buttons) */}
        {portAutoShifted && (
          <div className="relative z-base flex flex-wrap items-center justify-between gap-2.5 rounded-md bg-info-soft/55 px-3 py-2 text-xs text-text-2">
            <div className="flex items-center gap-2 min-w-0 flex-1">
              <Info className="h-4 w-4 text-info shrink-0" />
              <span className="leading-relaxed">
                首选端口{' '}
                <code className="font-mono font-medium text-text tabular-nums">
                  {preferredPort}
                </code>{' '}
                正被其他程序占用，已自动在{' '}
                <code className="font-mono font-medium text-text tabular-nums">
                  {currentMixedPort}
                </code>{' '}
                并行运行（不影响现有代理）。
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
              切回 {preferredPort}
            </Button>
          </div>
        )}

        {showParallelTrial && coexistence && (
          <div className="relative z-base rounded-md bg-warn-soft/45 px-3 py-2.5 text-xs text-text-2 space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <ShieldAlert className="h-4 w-4 text-warn shrink-0" />
                <span className="font-medium text-text">
                  已检测到其他代理占用：{conflictTags.join(' · ')}
                </span>
              </div>
              <span className="font-mono text-xs text-text-3 tabular-nums shrink-0">
                推荐并行端口 {coexistence.suggested_parallel_port}
              </span>
            </div>
            {coexistence.summary && (
              <details className="text-xs text-text-3">
                <summary className="cursor-pointer select-none hover:text-text-2 w-fit">
                  查看检测详情
                </summary>
                <p className="mt-1.5 leading-relaxed text-text-3">
                  {coexistence.summary}
                </p>
              </details>
            )}
          </div>
        )}

        {/* Band 3: Full-width balanced utility footer (TUN status + anomaly alert if >0 + terminal env) */}
        <div className="relative z-base flex flex-wrap items-center justify-between gap-2.5 border-t border-line-subtle pt-3">
          <div className="flex flex-wrap items-center gap-2.5 min-w-0">
            {serviceAvailable ? (
              <div className="inline-flex items-center gap-2 rounded-md bg-sunken px-2.5 py-1">
                <Shield className={cn('h-3.5 w-3.5 shrink-0', tunEnabled ? 'text-accent' : 'text-text-3')} />
                <label
                  htmlFor="home-tun-switch"
                  className={cn(
                    'text-xs font-medium text-text',
                    !tunPending && onToggleTun ? 'cursor-pointer' : 'cursor-not-allowed opacity-70',
                  )}
                >
                  TUN 增强模式
                </label>
                <span className="inline-flex min-h-6 min-w-9 items-center justify-center shrink-0">
                  <Switch.Root
                    id="home-tun-switch"
                    checked={tunEnabled}
                    disabled={tunPending || !onToggleTun}
                    onCheckedChange={(checked) => {
                      if (onToggleTun) void onToggleTun(checked);
                    }}
                    aria-label="TUN 增强模式"
                    className={cn(
                      'relative inline-flex h-4 w-8 shrink-0 cursor-pointer items-center rounded-full border transition-colors after:absolute after:-inset-x-1 after:-inset-y-1.5 after:content-[\'\'] disabled:opacity-50 disabled:cursor-not-allowed',
                      tunEnabled
                        ? 'bg-accent border-accent-border'
                        : 'bg-raised border-line-strong',
                    )}
                  >
                    <Switch.Thumb
                      className={cn(
                        'block h-3 w-3 rounded-full shadow-card transition-transform',
                        tunEnabled ? 'translate-x-[15px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                      )}
                    />
                  </Switch.Root>
                </span>
                <span className="font-mono text-xs text-text-3">
                  {tunPending ? '切换中…' : tunEnabled ? '已开启' : '未开启'}
                </span>
              </div>
            ) : externalTunConflict ? (
              <div className="inline-flex min-h-7 flex-wrap items-center gap-2 rounded-md bg-sunken/70 px-2.5 py-1 text-xs text-text-3">
                <ShieldOff className="h-3.5 w-3.5 shrink-0 text-text-faint" />
                <span>检测到外部 TUN，并行试用暂不接管</span>
                <button
                  type="button"
                  onClick={() => navigate('/settings#service-tun')}
                  className="inline-flex min-h-6 items-center gap-1 font-medium text-text-2 hover:text-accent transition-colors cursor-pointer"
                >
                  <span>服务设置</span>
                  <ArrowRight className="h-3 w-3" />
                </button>
              </div>
            ) : canOneClickInstall ? (
              <button
                type="button"
                onClick={() => navigate('/settings#service-tun')}
                className="inline-flex min-h-7 flex-wrap items-center gap-2 rounded-md bg-accent-soft/65 px-2.5 py-1 text-xs text-text-2 hover:bg-accent-soft transition-colors cursor-pointer"
              >
                <Download className="h-3.5 w-3.5 shrink-0 text-accent" />
                <span className="font-medium text-text">TUN 增强模式</span>
                <span className="inline-flex items-center gap-1 font-medium text-accent">
                  <span>一键安装服务</span>
                  <ArrowRight className="h-3 w-3" />
                </span>
              </button>
            ) : (
              <div className="inline-flex min-h-7 flex-wrap items-center gap-2 rounded-md bg-sunken/70 px-2.5 py-1 text-xs text-text-faint">
                <ShieldOff className="h-3.5 w-3.5 shrink-0 text-text-faint" />
                <span>TUN 增强模式（需安装服务）</span>
                <button
                  type="button"
                  onClick={() => navigate('/settings#service-tun')}
                  className="inline-flex min-h-6 items-center gap-1 font-medium text-text-3 hover:text-accent transition-colors cursor-pointer"
                >
                  <span>设置</span>
                  <ArrowRight className="h-3 w-3" />
                </button>
              </div>
            )}

            {todayAnomaly > 0 && (
              <button
                type="button"
                onClick={() => navigate('/diagnostics?tab=connections')}
                className="inline-flex min-h-7 items-center gap-1.5 rounded-md bg-warn-soft/55 px-2.5 py-1 text-xs text-warn hover:bg-warn-soft transition-colors cursor-pointer"
              >
                <Activity className="h-3.5 w-3.5 shrink-0" />
                <span className="tabular-nums">近 24h 异常中断 {todayAnomaly} 次</span>
                <ArrowRight className="h-3 w-3" />
              </button>
            )}
            {todayAnomaly === 0 && todayIdleRecycle > 0 && (
              <span className="text-xs text-text-faint tabular-nums">
                近 24h 含 {todayIdleRecycle} 次正常空闲回收
              </span>
            )}
          </div>

          <Button
            variant="ghost"
            size="sm"
            onClick={() => setEnvModalOpen(true)}
            className="h-7 px-2.5 text-xs text-text-2 hover:text-text"
          >
            <Terminal className="h-3.5 w-3.5 text-text-3" />
            终端代理命令
          </Button>
        </div>

        {/* Technical details collapsed for calm trust */}
        {kernelStatus?.last_error && (
          <details className="relative z-base rounded-lg bg-sunken px-3 py-2 text-xs text-text-3">
            <summary className="cursor-pointer font-medium text-text-2 select-none">
              详情（内核状态信息）
            </summary>
            <p className="mt-1.5 font-mono text-err break-all">{kernelStatus.last_error}</p>
          </details>
        )}

        {(probeError || probeResult) && (
          <div className="relative z-base border-t border-line-subtle pt-3 space-y-2">
            {probeError && (
              <div className="rounded-lg bg-err-soft/70 px-3 py-2 text-xs text-err">
                检测失败：{probeError}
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
                      {item.ok ? formatDelay(item.latency_ms) : '不可达'}
                    </span>
                  </Badge>
                ))}
                <span className="ml-auto font-mono text-xs text-text-faint tabular-nums">
                  耗时 {probeResult.elapsed_ms} ms
                </span>
              </div>
            )}
          </div>
        )}
      </section>

      {/* 3-cell Telemetry KPI Slab (system proxy lives solely in Topbar) */}
      <KpiSlab
        columns={3}
        loading={loading && !overview}
        items={[
          {
            label: '最快可用线路',
            value: fastest ? Math.round(fastest.delay_ms) : '—',
            unit: fastest ? 'ms' : undefined,
            tone: fastest
              ? resolveDelayHealth(undefined, fastest.alive, fastest.delay_ms) === 'ok'
                ? 'ok'
                : resolveDelayHealth(undefined, fastest.alive, fastest.delay_ms) === 'warn'
                  ? 'warn'
                  : 'err'
              : 'default',
            hint: fastest
              ? `${fastest.name} · ${fastest.now}`
              : mihomoConnected
                ? '暂无已测速线路'
                : '内核启动后自动测速',
            onClick: () =>
              navigate(
                fastest ? `/proxies?group=${encodeURIComponent(fastest.name)}` : '/proxies',
              ),
          },
          {
            label: '今日流量',
            value: overview ? formatBytes(todayUp + todayDown) : '—',
            hint: overview
              ? `↑ ${formatBytes(todayUp)} · ↓ ${formatBytes(todayDown)}`
              : '本地当日 00:00 起统计',
          },
          {
            label: (
              <span className="inline-flex items-center gap-1">
                <span>异常中断 (24h)</span>
                <HelpTip text={GLOSSARY.cliff_drop.summary} label="异常中断与空闲回收的区别" />
              </span>
            ),
            value: overview ? todayAnomaly : '—',
            unit: overview ? '次' : undefined,
            tone: todayAnomaly > 0 ? 'warn' : 'ok',
            hint: todayAnomaly > 0 ? '点击前往诊断页查详情' : '近 24h 长连接保持稳定',
            onClick: () => navigate('/diagnostics?tab=connections'),
          },
        ]}
      />

      {/* Full-width Quick Line Switch */}
      <Panel className="h-auto gap-3" padding="md">
        <PanelHeader
          icon={<GitBranch className="h-4 w-4" />}
          title="常用线路快切"
          actions={
            <Button
              variant="ghost"
              size="xs"
              onClick={() => navigate('/proxies')}
              className="h-7 px-2 text-xs text-accent hover:text-accent-hover"
            >
              全部线路
              <ArrowRight className="h-3 w-3" />
            </Button>
          }
        />

        {/* Quick pills for primary group's first few candidates */}
        {showPrimaryQuickCard && primaryGroup && (
          <div className="space-y-2.5 rounded-lg bg-sunken p-3">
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
                    'h-2 w-2 rounded-full shrink-0',
                    primaryGroup.alive ? 'bg-ok' : 'bg-err',
                  )}
                />
                <span className="font-medium text-text-2 cjk-truncate">
                  {primaryGroup.name}
                </span>
                <Badge tone="neutral" mono size="xs">
                  {primaryGroup.type}
                </Badge>
              </button>
              <span className="font-mono tabular-nums shrink-0">
                {formatDelay(primaryGroup.delay_ms)}
              </span>
            </div>
            <div className="flex flex-wrap gap-1.5">
              {(primaryGroup.all ?? []).slice(0, 6).map((member) => {
                const active = member === primaryGroup.now;
                const busy = switchingKey === `${primaryGroup.name}::${member}`;
                return (
                  <button
                    key={member}
                    type="button"
                    disabled={active || busy}
                    onClick={() => void handleQuickSwitch(primaryGroup, member)}
                    className={cn(
                      'relative inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 font-mono text-xs transition-colors max-w-full',
                      active
                        ? 'bg-selected text-accent cursor-default'
                        : 'bg-raised text-text-2 hover:bg-hover hover:text-text cursor-pointer',
                    )}
                  >
                    <span
                      className={cn(
                        'inline-flex items-center gap-1.5 max-w-full',
                        busy && 'invisible',
                      )}
                    >
                      <span
                        className={cn(
                          'h-1.5 w-1.5 rounded-full shrink-0',
                          active ? 'bg-accent' : 'bg-transparent',
                        )}
                        aria-hidden="true"
                      />
                      <span className="cjk-truncate max-w-[180px]">{member}</span>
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
          <div className="flex flex-col items-center justify-center rounded-md bg-sunken px-4 py-7 text-center text-xs text-text-3 gap-2">
            {profiles.length === 0 ? (
              <>
                <p>尚未导入订阅配置</p>
                <Button
                  variant="secondary"
                  size="xs"
                  className="h-7 px-2.5 text-xs"
                  onClick={() => navigate('/profiles')}
                >
                  前往订阅页导入
                </Button>
              </>
            ) : !mihomoConnected ? (
              <>
                <p>内核启动后将自动加载当前配置的策略组</p>
                <Button
                  variant="ghost"
                  size="xs"
                  className="h-7 px-2.5 text-xs text-text-2 hover:text-text"
                  onClick={() => navigate('/profiles')}
                >
                  管理订阅配置
                </Button>
              </>
            ) : (
              <>
                <p>当前配置暂无可展示的策略组</p>
                <Button
                  variant="secondary"
                  size="xs"
                  className="h-7 px-2.5 text-xs"
                  onClick={() => navigate('/profiles')}
                >
                  检查订阅配置
                </Button>
              </>
            )}
          </div>
        ) : remainingGroups.length > 0 ? (
          <ul className="grid grid-cols-[minmax(0,1fr)_auto_auto_auto] content-start gap-x-3 divide-y divide-line-subtle">
            {remainingGroups.map((g) => {
              const health = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
              return (
                <li key={g.name} className="col-span-4 grid grid-cols-subgrid min-w-0">
                  <button
                    type="button"
                    onClick={() => navigate(`/proxies?group=${encodeURIComponent(g.name)}`)}
                    className="group col-span-4 grid grid-cols-subgrid items-center rounded-md px-2 py-2.5 text-left hover:bg-hover/45 transition-colors cursor-pointer min-w-0"
                  >
                    <div className="flex items-center gap-2.5 min-w-0 overflow-hidden">
                      <span
                        className={cn(
                          'h-2 w-2 rounded-full shrink-0',
                          g.alive ? 'bg-ok' : 'bg-err',
                        )}
                      />
                      <div className="min-w-0 flex-1 overflow-hidden">
                        <div className="text-xs font-medium text-text cjk-truncate">
                          {g.name}
                        </div>
                        <div className="font-mono text-xs text-text-3 cjk-truncate">
                          {g.now || '—'}
                        </div>
                      </div>
                    </div>
                    <Badge tone="neutral" mono size="xs">
                      {g.type}
                    </Badge>
                    <span
                      className={cn(
                        'font-mono text-xs tabular-nums whitespace-nowrap text-right',
                        delayHealthTextClass(health),
                      )}
                    >
                      {formatDelay(g.delay_ms)}
                    </span>
                    <ArrowRight className="h-3.5 w-3.5 text-text-faint group-hover:text-accent transition-colors shrink-0" />
                  </button>
                </li>
              );
            })}
          </ul>
        ) : (
          <div className="mt-auto flex items-center justify-between gap-2 pt-1 text-xs text-text-faint">
            <span>当前仅检测到 1 个常用策略组，点击上方节点即可快速切换。</span>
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
              <span>测速与管理</span>
              <ArrowRight className="h-3 w-3" />
            </button>
          </div>
        )}
      </Panel>

      {/* Terminal Proxy Env Dialog */}
      <Dialog.Root open={envModalOpen} onOpenChange={setEnvModalOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop backdrop-blur-[2px]" />
          <Dialog.Content
            aria-describedby={undefined}
            className="fixed left-1/2 top-[20%] z-modal w-[calc(100vw-24px)] max-w-[640px] -translate-x-1/2 rounded-xl border border-line-strong bg-overlay p-5 shadow-overlay focus:outline-none space-y-4"
          >
            <div className="flex items-center justify-between gap-3">
              <Dialog.Title className="text-base font-semibold text-text">
                复制终端代理环境变量
              </Dialog.Title>
              <Dialog.Close asChild>
                <Button variant="ghost" size="xs" aria-label="关闭对话框" className="h-7 w-7 px-0">
                  <X className="h-4 w-4" />
                </Button>
              </Dialog.Close>
            </div>
            <p className="text-xs text-text-3 leading-relaxed">
              当命令行工具（如 <code className="font-mono">git</code>、<code className="font-mono">curl</code>、<code className="font-mono">pnpm</code>）未走系统代理时，复制以下对应终端的命令即可临时接入本地代理端口。
            </p>
            <ProxyEnvCopy hideHeader proxyUrl={mixedProxyUrl} />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </div>
  );
}
