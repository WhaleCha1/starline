import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import {
  Activity,
  ArrowRight,
  BookOpen,
  CheckCircle2,
  GitBranch,
  ListFilter,
  Loader2,
  Play,
  Stethoscope,
  Terminal,
  X,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import type {
  HealthResponse,
  OverviewResponse,
  ProxyGroup,
  ProxyMode,
  QuickProbeResponse,
  RuntimeConfigResponse,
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
  BentoGrid,
  Button,
  GLOSSARY,
  HelpTip,
  KpiSlab,
  Panel,
  PanelHeader,
  ShortcutCard,
  StatusBanner,
  type StatusBannerReason,
} from '../components/ui';
import {
  OnboardingCard,
  readOnboardingDismissed,
  writeOnboardingDismissed,
} from '../components/OnboardingCard';
import { ProxyEnvCopy } from '../components/ProxyEnvCopy';

export interface HomePageProps {
  health: HealthResponse | null;
  mihomoConnected: boolean;
  proxyGroups: ProxyGroup[];
  runtimeConfig: RuntimeConfigResponse | null;
  mode: ProxyMode;
  refreshTick: number;
  onboardingOpenOverride?: boolean;
  onOnboardingDismissedChange?: () => void;
}

const HEALTH_COPY: Record<
  'ok' | 'warn' | 'err' | 'offline',
  {
    title: string;
    subtitle: string;
  }
> = {
  ok: {
    title: '网络畅通',
    subtitle: 'Mihomo 连接正常，核心策略组运行稳定。',
  },
  warn: {
    title: '检测到待关注指标',
    subtitle: '点击下方标签可直达对应页面排查：',
  },
  err: {
    title: '部分线路异常',
    subtitle: '检测到较高异常率或节点不可用，建议立即执行连通性检测或切换节点。',
  },
  offline: {
    title: '未连接 Mihomo',
    subtitle: '暂未连上本地控制口，请确认 Clash Verge Rev / Mihomo 已启动。',
  },
};

const QUICK_LINKS = [
  {
    to: '/connections',
    title: '查看实时连接',
    desc: '浏览活跃流量、耗时与代理链路，支持按主机筛选或中断。',
    icon: Activity,
  },
  {
    to: '/diagnostics',
    title: '排查异常中断',
    desc: '区分异常中断与空闲回收、发起静默保活探测与查看节点可靠性。',
    icon: Stethoscope,
  },
  {
    to: '/rules',
    title: '测试域名分流',
    desc: '零 DNS 副作用模拟域名命中哪条规则与最终出口。',
    icon: ListFilter,
  },
  {
    to: '/guide',
    title: '使用指南与快捷键',
    desc: '重新开启新手引导、查阅术语说明与复制终端代理命令。',
    icon: BookOpen,
  },
] as const;

export function HomePage({
  mihomoConnected,
  proxyGroups,
  runtimeConfig,
  mode,
  refreshTick,
  onOnboardingDismissedChange,
}: HomePageProps) {
  const navigate = useNavigate();
  const [overview, setOverview] = useState<OverviewResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [envModalOpen, setEnvModalOpen] = useState(false);
  const [dismissed, setDismissed] = useState<boolean>(() => readOnboardingDismissed());

  useEffect(() => {
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchOverview = async () => {
      try {
        const res = await api.overview('24h', ctrl.signal);
        if (cancelled) return;
        setOverview(res);
      } catch {
        // leave existing snapshot intact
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

  // Sync dismissed flag if reset from GuidePage
  useEffect(() => {
    setDismissed(readOnboardingDismissed());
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

  const handleDismissOnboarding = () => {
    writeOnboardingDismissed(true);
    setDismissed(true);
    onOnboardingDismissedChange?.();
  };

  const mixedProxyUrl =
    runtimeConfig?.mixed_proxy_url ||
    overview?.onboarding?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');

  const quickHealthKey: 'ok' | 'warn' | 'err' | 'offline' = !mihomoConnected
    ? 'offline'
    : overview?.quick_health ?? 'ok';
  const heroCopy = HEALTH_COPY[quickHealthKey];

  const onboarding = overview?.onboarding;
  const needsOnboarding = Boolean(
    !dismissed &&
      (!mihomoConnected ||
        (onboarding &&
          (!onboarding.mihomo_connected ||
            !onboarding.profile_loaded ||
            !onboarding.has_sessions))),
  );

  // Top 6 visible business groups (fallback to all visible groups if none classified as business)
  const businessGroups = useMemo(() => {
    const visible = proxyGroups.filter((g) => !g.hidden);
    const biz = visible.filter((g) => g.tier !== 'infra' && g.tier !== 'pool');
    return (biz.length > 0 ? biz : visible).slice(0, 6);
  }, [proxyGroups]);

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

  const todayUp = overview?.today_up_bytes ?? 0;
  const todayDown = overview?.today_down_bytes ?? 0;
  const todayClosed = overview?.today_closed_count ?? overview?.closed_count ?? 0;
  const todayAnomaly =
    overview?.today_anomaly_drop_count ??
    overview?.today_cliff_drop_count ??
    overview?.anomaly_drop_count ??
    overview?.cliff_drop_count ??
    0;
  const todayIdleRecycle =
    overview?.today_idle_recycle_count ?? overview?.idle_recycle_count ?? 0;
  const profileLoaded = Boolean(
    runtimeConfig?.profile_loaded ?? runtimeConfig?.ui?.profile_loaded ?? onboarding?.profile_loaded,
  );
  const profileName = runtimeConfig?.profile_name || runtimeConfig?.ui?.profile_name || '';
  const modeLabel = mode === 'rule' ? '规则分流' : mode === 'global' ? '全局代理' : '直连模式';

  const attentionReasons = useMemo<StatusBannerReason[]>(() => {
    const out: StatusBannerReason[] = [];
    if (!mihomoConnected) {
      out.push({ label: '控制口未连接（127.0.0.1:9097）', to: '/settings', tone: 'err' });
      return out;
    }
    if (todayAnomaly > 0) {
      out.push({
        label: `今日异常中断 ${todayAnomaly} 次`,
        to: '/diagnostics',
        tone: 'drift',
      });
    }
    let lockedCount = 0;
    let divergedCount = 0;
    let errCount = 0;
    for (const g of proxyGroups) {
      if (g.hidden) continue;
      if (g.fixed && g.fixed.trim() !== '') lockedCount += 1;
      if (g.cache_diverged) divergedCount += 1;
      if (!g.alive || g.delay_health === 'err') errCount += 1;
    }
    if (lockedCount > 0) {
      out.push({
        label: `${lockedCount} 个策略组已手动固定（自动切换暂停）`,
        to: '/proxies',
        tone: 'warn',
      });
    }
    if (divergedCount > 0) {
      out.push({
        label: `${divergedCount} 个策略组偏离默认`,
        to: '/proxies',
        tone: 'warn',
      });
    }
    if (errCount > 0) {
      out.push({
        label: `${errCount} 个策略组探测异常`,
        to: '/proxies',
        tone: 'err',
      });
    }
    return out;
  }, [mihomoConnected, todayAnomaly, proxyGroups]);

  const resolvedSummary =
    quickHealthKey === 'warn' && attentionReasons.length === 0
      ? '服务可正常使用，建议留意近期延迟与连接稳定性。'
      : heroCopy.subtitle;

  return (
    <div className="space-y-4 min-w-0">
      {/* Optional 3-Step Onboarding Card */}
      {needsOnboarding && (
        <OnboardingCard
          onboarding={onboarding}
          mihomoConnected={mihomoConnected}
          quickProbeResult={probeResult}
          quickProbePending={probePending}
          onRunQuickProbe={() => void handleRunQuickProbe()}
          onDismiss={handleDismissOnboarding}
        />
      )}

      {/* Concrete Health StatusBanner & Balanced Quick Actions */}
      <StatusBanner
        tone={quickHealthKey}
        title={heroCopy.title}
        badge={
          <Badge tone="neutral" mono size="xs">
            {modeLabel}
          </Badge>
        }
        summary={
          <>
            {resolvedSummary}
            <span className="ml-1.5 text-text-faint">（顶部栏可切换模式）</span>
          </>
        }
        reasons={attentionReasons}
        actions={
          <>
            <Button
              variant="primary"
              size="md"
              disabled={probePending}
              onClick={() => void handleRunQuickProbe()}
            >
              {probePending ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Play className="h-3.5 w-3.5" />
              )}
              {probePending ? '正在检测…' : '一键连通性检测'}
            </Button>
            <Button
              variant="secondary"
              size="md"
              onClick={() => setEnvModalOpen(true)}
            >
              <Terminal className="h-3.5 w-3.5 text-accent" />
              终端代理命令
            </Button>
          </>
        }
      >
        {(probeError || probeResult) && (
          <div className="space-y-2">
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
                    <span className="font-mono text-micro tabular-nums">
                      {item.ok ? formatDelay(item.latency_ms) : item.error ? '不可达' : '失败'}
                    </span>
                  </Badge>
                ))}
                <span className="ml-auto font-mono text-micro text-text-faint tabular-nums">
                  耗时 {probeResult.elapsed_ms} ms
                </span>
              </div>
            )}
          </div>
        )}
      </StatusBanner>

      {/* 4-cell Today Overview KPI Slab */}
      <KpiSlab
        columns={4}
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
            hint: fastest ? `${fastest.name} · ${fastest.now}` : '暂无已测速可用线路',
            onClick: () => navigate('/proxies'),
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
                <span>今日连接 / 异常中断</span>
                <HelpTip text={GLOSSARY.cliff_drop.summary} label="异常中断与空闲回收的区别" />
              </span>
            ),
            value: overview ? todayClosed : '—',
            unit: overview ? '条' : undefined,
            tone: 'default',
            hint: overview
              ? (
                <span>
                  {todayAnomaly > 0 ? (
                    <span className="text-drift font-medium">异常中断 {todayAnomaly} 次</span>
                  ) : (
                    <span className="text-ok">今日无异常中断</span>
                  )}
                  {todayIdleRecycle > 0 && (
                    <span className="text-text-3"> · 另含 {todayIdleRecycle} 次空闲回收</span>
                  )}
                </span>
              )
              : '等待统计数据',
            onClick: () => navigate('/diagnostics'),
          },
          {
            label: '系统状态',
            value: mihomoConnected ? '在线' : '离线',
            tone: mihomoConnected ? 'ok' : 'err',
            hint: profileLoaded
              ? `已加载 Profile${profileName ? `：${profileName}` : ''}`
              : '通用零配置模式运行中',
            onClick: () => navigate('/settings'),
          },
        ]}
      />

      {/* Equal-height BentoGrid: Business Groups Preview + 2x2 ShortcutCards */}
      <BentoGrid columns="hero-split">
        <Panel className="h-full gap-3" padding="md">
          <PanelHeader
            icon={<GitBranch className="h-4 w-4" />}
            title="常用策略组速览"
            actions={
              <Button
                variant="ghost"
                size="xs"
                onClick={() => navigate('/routing')}
                className="text-accent hover:text-accent-hover"
              >
                查看完整路由拓扑
                <ArrowRight className="h-3 w-3" />
              </Button>
            }
          />

          {businessGroups.length === 0 ? (
            <div className="flex flex-1 flex-col items-center justify-center rounded-lg bg-sunken/70 px-4 py-8 text-center text-xs text-text-3 gap-2">
              <p>当前暂无可展示的业务策略组</p>
              <Button variant="secondary" size="xs" onClick={() => navigate('/proxies')}>
                前往代理页刷新
              </Button>
            </div>
          ) : (
            <ul className="grid grid-cols-[minmax(0,1fr)_auto_auto_auto] gap-x-3 divide-y divide-line-subtle flex-1">
              {businessGroups.map((g) => {
                const health = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
                return (
                  <li key={g.name} className="col-span-4 grid grid-cols-subgrid min-w-0">
                    <button
                      type="button"
                      onClick={() => navigate(`/routing?group=${encodeURIComponent(g.name)}`)}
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
                          <div className="font-mono text-micro text-text-3 cjk-truncate">
                            当前：{g.now || '—'}
                          </div>
                        </div>
                      </div>
                      <div className="flex justify-start">
                        <Badge tone="neutral" mono size="xs" data-role="group-type-badge">
                          {g.type}
                        </Badge>
                      </div>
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
          )}
        </Panel>

        <div className="grid h-full grid-cols-1 sm:grid-cols-2 sm:grid-rows-2 gap-4 min-w-0">
          {QUICK_LINKS.map((item) => (
            <ShortcutCard
              key={item.to}
              to={item.to}
              icon={item.icon}
              title={item.title}
              description={item.desc}
            />
          ))}
        </div>
      </BentoGrid>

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
              当命令行工具（如 <code className="font-mono">git</code>、<code className="font-mono">curl</code>、<code className="font-mono">pnpm</code>）未走系统代理时，复制以下对应终端的命令即可临时接入本地 Mixed 端口。
            </p>
            <ProxyEnvCopy hideHeader proxyUrl={mixedProxyUrl} />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </div>
  );
}
