import { useEffect, useMemo, useState } from 'react';
import * as Tooltip from '@radix-ui/react-tooltip';
import { Activity, CheckCircle2, Clock, Play, ShieldAlert } from 'lucide-react';
import type { ProbePhases, ProbeRecord } from '../types';
import {
  cn,
  formatMsOrMissing,
  formatSeconds,
  formatTimeShort,
  sanitizeHint,
} from '../lib/format';
import { Badge, Panel, Select } from './ui';

interface IdleProbeCardProps {
  probes: ProbeRecord[];
  loading: boolean;
  error: string | null;
  onStartProbe: (waitSeconds: number, targetHost: string) => Promise<void>;
  submitting: boolean;
  submitError: string | null;
  nowMs: number;
  probeTargets?: string[];
  activeChainSummary?: string[];
  activeChainGroup?: string;
  mixedProxyUrl?: string;
}

const PRESET_GUIDES = [
  {
    seconds: 75,
    title: '跨过 60s 网关 / NAT 超时',
    note: '最常见首道静默断连点',
  },
  {
    seconds: 135,
    title: '跨过 90s / 120s 连接池回收',
    note: '验证常规中长静默是否保活',
  },
  {
    seconds: 195,
    title: '验证 180s 长流式静默上限',
    note: '排查长推理 / SSE 静默释放',
  },
] as const;

const DEFAULT_PROBE_TARGETS = ['www.gstatic.com', 'cp.cloudflare.com'];
const CUSTOM_TARGET_VALUE = '__custom__';

interface PhaseMeta {
  key: 'tcp' | 'connect' | 'tls' | 'resp' | 'silent';
  label: string;
  shortDesc: string;
  tooltip: (proxyDisplay: string) => string;
  toneClass: string;
}

const PHASE_METAS: PhaseMeta[] = [
  {
    key: 'tcp',
    label: 'tcp_dial_ms',
    shortDesc: '本地建连',
    tooltip: (proxyDisplay) => `仅到本地代理 ${proxyDisplay} 的 TCP 建连耗时`,
    toneClass: 'bg-info',
  },
  {
    key: 'connect',
    label: 'connect_ms',
    shortDesc: '隧道握手',
    tooltip: (proxyDisplay) =>
      `TLSHandshakeStart - ConnectStart（含本地 ${proxyDisplay} HTTP CONNECT 握手往返）`,
    toneClass: 'bg-accent',
  },
  {
    key: 'tls',
    label: 'tls_ms',
    shortDesc: 'TLS 握手',
    tooltip: () => '目标主机 TLS 握手完成耗时',
    toneClass: 'bg-activity-download',
  },
  {
    key: 'resp',
    label: 'first_resp_ms',
    shortDesc: '首字节响应',
    tooltip: () => '首个 HTTP 响应字节耗时（TTFB）',
    toneClass: 'bg-ok',
  },
  {
    key: 'silent',
    label: 'silent',
    shortDesc: '静默保活',
    tooltip: () => '静默 keep-alive 实测 / 目标等待时长',
    toneClass: 'bg-warn',
  },
];

function stripScheme(url: string | undefined): string {
  const raw = (url ?? '').trim();
  if (!raw) return '127.0.0.1:7897';
  return raw.replace(/^https?:\/\//i, '').replace(/\/+$/, '');
}

function StatusBadge({ status }: { status: ProbeRecord['status'] }) {
  switch (status) {
    case 'running':
      return (
        <Badge tone="info" size="xs" className="rounded-full">
          <Activity className="h-3 w-3 dot-pulse" />
          探测中
        </Badge>
      );
    case 'survived':
      return (
        <Badge tone="ok" size="xs" className="rounded-full">
          <CheckCircle2 className="h-3 w-3" />
          存活
        </Badge>
      );
    case 'dropped':
      return (
        <Badge tone="err" size="xs" className="rounded-full gap-1.5">
          <span className="fail-cross text-err" aria-hidden="true" />
          断连
        </Badge>
      );
    default:
      return (
        <Badge tone="warn" size="xs" className="rounded-full">
          <ShieldAlert className="h-3 w-3" />
          异常
        </Badge>
      );
  }
}

const WATERFALL_PHASE_KEYS: ReadonlyArray<Exclude<PhaseMeta['key'], 'silent'>> = [
  'tcp',
  'connect',
  'tls',
  'resp',
];

function isMeasuredMs(v: number | null | undefined): v is number {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0;
}

function ProbePhaseBar({
  phases,
  proxyDisplay,
}: {
  phases: ProbePhases | null | undefined;
  proxyDisplay: string;
}) {
  if (!phases) return null;

  const rawByKey: Record<Exclude<PhaseMeta['key'], 'silent'>, number | null | undefined> = {
    tcp: phases.tcp_dial_ms,
    connect: phases.connect_ms,
    tls: phases.tls_ms,
    resp: phases.first_resp_ms,
  };

  let totalMs = 0;
  let measuredCount = 0;
  let bottleneckKey: Exclude<PhaseMeta['key'], 'silent'> | null = null;
  let maxMs = 0;

  for (const key of WATERFALL_PHASE_KEYS) {
    const val = rawByKey[key];
    if (isMeasuredMs(val)) {
      totalMs += val;
      measuredCount += 1;
      if (val > maxMs) {
        maxMs = val;
        bottleneckKey = key;
      }
    }
  }

  const showBottleneck = measuredCount >= 2 && maxMs > 0;
  let cumulativeMs = 0;

  const rows = WATERFALL_PHASE_KEYS.map((key) => {
    const meta = PHASE_METAS.find((m) => m.key === key)!;
    const raw = rawByKey[key];
    const measured = isMeasuredMs(raw);
    const startMs = cumulativeMs;
    if (measured) cumulativeMs += raw;

    const leftPct = measured && totalMs > 0 ? (startMs / totalMs) * 100 : 0;
    const widthPct = measured && totalMs > 0 ? (raw / totalMs) * 100 : 0;
    const sharePct = measured && totalMs > 0 ? Math.round((raw / totalMs) * 100) : 0;

    return {
      meta,
      raw,
      measured,
      leftPct,
      widthPct,
      sharePct,
      isBottleneck: showBottleneck && key === bottleneckKey,
    };
  });

  const silentMeasured =
    typeof phases.silent_elapsed_s === 'number' &&
    Number.isFinite(phases.silent_elapsed_s) &&
    phases.silent_elapsed_s >= 0;
  const silentTarget =
    typeof phases.silent_target_s === 'number' &&
    Number.isFinite(phases.silent_target_s) &&
    phases.silent_target_s > 0
      ? phases.silent_target_s
      : null;
  const silentPct =
    silentMeasured && silentTarget
      ? Math.min(100, (phases.silent_elapsed_s! / silentTarget) * 100)
      : 0;
  const silentMeta = PHASE_METAS.find((m) => m.key === 'silent')!;

  return (
    <div className="mt-2 space-y-2 rounded-md border border-line-subtle bg-canvas/70 px-2.5 py-2">
      {/* Header with total scale readout */}
      <div className="flex flex-wrap items-center justify-between gap-2 text-micro">
        <span className="text-text-3 cjk-label">分阶段耗时瀑布图</span>
        <span className="font-mono tabular-nums text-text-2">
          总计{' '}
          <span className={measuredCount > 0 ? 'font-medium text-text' : 'text-text-faint'}>
            {measuredCount > 0 ? formatMsOrMissing(totalMs) : '未采集'}
          </span>
        </span>
      </div>

      {/* Shared-scale horizontal waterfall rows */}
      <div className="space-y-1.5">
        {rows.map(({ meta, raw, measured, leftPct, widthPct, sharePct, isBottleneck }) => (
          <Tooltip.Root key={meta.key} delayDuration={120}>
            <Tooltip.Trigger asChild>
              <div className="grid grid-cols-[minmax(108px,132px)_1fr_auto] items-center gap-2 text-micro cursor-help">
                {/* Phase label */}
                <div className="flex items-center gap-1.5 min-w-0">
                  <span
                    className={cn(
                      'h-1.5 w-1.5 rounded-full shrink-0',
                      measured ? meta.toneClass : 'bg-line-strong',
                    )}
                  />
                  <span className="font-mono text-text-2 cjk-truncate" title={meta.label}>
                    {meta.shortDesc}
                  </span>
                  {isBottleneck && (
                    <span className="rounded-sm bg-warn-soft px-1 text-micro font-medium text-warn shrink-0">
                      慢
                    </span>
                  )}
                </div>

                {/* Proportional waterfall track */}
                <div className="relative h-2.5 w-full overflow-hidden rounded-sm bg-line-subtle/60">
                  {/* Subtle 50% scale guide line */}
                  <span
                    aria-hidden="true"
                    className="pointer-events-none absolute inset-y-0 left-1/2 w-px bg-line/70"
                  />
                  {measured ? (
                    raw! > 0 && totalMs > 0 ? (
                      <div
                        className={cn(
                          'absolute inset-y-0.5 rounded-sm transition-all duration-300',
                          meta.toneClass,
                          isBottleneck ? 'opacity-100' : 'opacity-85',
                        )}
                        style={{
                          left: `${Math.min(leftPct, 99)}%`,
                          width: `${Math.max(widthPct, 1)}%`,
                          minWidth: '3px',
                        }}
                      />
                    ) : (
                      <div
                        className={cn(
                          'absolute inset-y-0.5 w-0.5 rounded-full opacity-70',
                          meta.toneClass,
                        )}
                        style={{ left: `${Math.min(leftPct, 99)}%` }}
                      />
                    )
                  ) : (
                    <div className="absolute inset-0 border border-dashed border-line-strong/60 rounded-sm" />
                  )}
                </div>

                {/* Exact tabular-nums value & share */}
                <div className="flex items-center justify-end gap-1.5 font-mono tabular-nums whitespace-nowrap min-w-[78px]">
                  <span className={measured ? (isBottleneck ? 'text-text font-medium' : 'text-text-2') : 'text-text-faint'}>
                    {formatMsOrMissing(raw)}
                  </span>
                  {measured && totalMs > 0 && (
                    <span className="w-[30px] text-right text-text-faint">{sharePct}%</span>
                  )}
                </div>
              </div>
            </Tooltip.Trigger>
            <Tooltip.Portal>
              <Tooltip.Content
                sideOffset={4}
                className="z-popover max-w-[300px] rounded-md border border-line bg-overlay px-2.5 py-1.5 text-micro text-text shadow-float"
              >
                <div className="font-mono font-medium text-text">
                  {meta.label} · {formatMsOrMissing(raw)}
                  {measured && totalMs > 0 ? ` (${sharePct}%)` : ''}
                </div>
                <div className="mt-0.5 text-text-2">{meta.tooltip(proxyDisplay)}</div>
                <Tooltip.Arrow className="fill-line" />
              </Tooltip.Content>
            </Tooltip.Portal>
          </Tooltip.Root>
        ))}

        {/* Shared scale axis ticks */}
        {measuredCount > 0 && totalMs > 0 && (
          <div className="grid grid-cols-[minmax(108px,132px)_1fr_auto] items-center gap-2 text-micro font-mono tabular-nums text-text-faint">
            <span />
            <div className="flex items-center justify-between">
              <span>0 ms</span>
              <span>{Math.round(totalMs / 2)} ms</span>
              <span>{Math.round(totalMs)} ms</span>
            </div>
            <span className="min-w-[78px]" />
          </div>
        )}
      </div>

      {/* Silent keep-alive duration kept separate (seconds scale) */}
      <Tooltip.Root delayDuration={120}>
        <Tooltip.Trigger asChild>
          <div className="grid grid-cols-[minmax(108px,132px)_1fr_auto] items-center gap-2 border-t border-line-subtle pt-1.5 text-micro cursor-help">
            <div className="flex items-center gap-1.5 min-w-0">
              <span
                className={cn(
                  'h-1.5 w-1.5 rounded-full shrink-0',
                  silentMeasured ? silentMeta.toneClass : 'bg-line-strong',
                )}
              />
              <span className="font-mono text-text-3 cjk-truncate">{silentMeta.shortDesc}</span>
            </div>
            <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-line-subtle/60">
              {silentMeasured && silentTarget && (
                <div
                  className={cn('h-full rounded-full transition-all duration-300', silentMeta.toneClass)}
                  style={{ width: `${silentPct}%` }}
                />
              )}
            </div>
            <span
              className={cn(
                'font-mono tabular-nums whitespace-nowrap min-w-[78px] text-right',
                silentMeasured ? 'text-text-2' : 'text-text-faint',
              )}
            >
              {silentMeasured && silentTarget
                ? `${formatSeconds(phases.silent_elapsed_s)}/${silentTarget}s`
                : silentMeasured
                  ? formatSeconds(phases.silent_elapsed_s)
                  : '未采集'}
            </span>
          </div>
        </Tooltip.Trigger>
        <Tooltip.Portal>
          <Tooltip.Content
            sideOffset={4}
            className="z-popover max-w-[280px] rounded-md border border-line bg-overlay px-2 py-1 text-micro text-text shadow-float"
          >
            {silentMeta.tooltip(proxyDisplay)}
            <Tooltip.Arrow className="fill-line" />
          </Tooltip.Content>
        </Tooltip.Portal>
      </Tooltip.Root>
    </div>
  );
}

export function IdleProbeCard({
  probes,
  loading,
  error,
  onStartProbe,
  submitting,
  submitError,
  nowMs,
  probeTargets,
  activeChainSummary,
  activeChainGroup,
  mixedProxyUrl,
}: IdleProbeCardProps) {
  const proxyDisplay = stripScheme(mixedProxyUrl);
  const targetOptions = useMemo(() => {
    const cleaned = Array.from(
      new Set((probeTargets ?? []).map((h) => h.trim()).filter(Boolean)),
    );
    return cleaned.length > 0 ? cleaned : DEFAULT_PROBE_TARGETS;
  }, [probeTargets]);

  const targetSelectOptions = useMemo(
    () => [
      ...targetOptions.map((h) => ({ value: h, label: h })),
      { value: CUSTOM_TARGET_VALUE, label: '自定义主机…' },
    ],
    [targetOptions],
  );

  const [selectedOption, setSelectedOption] = useState<string>(targetOptions[0]);
  const [customHost, setCustomHost] = useState('');
  const [pendingSeconds, setPendingSeconds] = useState<number | null>(null);

  useEffect(() => {
    if (selectedOption === CUSTOM_TARGET_VALUE) return;
    if (!targetOptions.includes(selectedOption)) {
      setSelectedOption(targetOptions[0]);
    }
  }, [targetOptions, selectedOption]);

  const resolvedHost =
    selectedOption === CUSTOM_TARGET_VALUE ? customHost.trim() : selectedOption;

  const runningProbes = probes.filter((p) => p.status === 'running');
  const latestWithPhases = probes.find((p) => p.phases) ?? null;
  const recentProbes = probes.slice(0, 6);

  const handleRun = async (seconds: number) => {
    if (!resolvedHost) return;
    setPendingSeconds(seconds);
    try {
      await onStartProbe(seconds, resolvedHost);
    } finally {
      setPendingSeconds(null);
    }
  };

  return (
    <Panel padding="md" className="min-w-0">
      <div className="space-y-3 mb-3">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <Clock className="h-4 w-4 text-accent shrink-0" />
            <h2 className="text-base font-semibold text-text cjk-label">静默保活探测</h2>
            <Badge tone="neutral" size="xs" mono>
              HTTP/TLS idle
            </Badge>
          </div>
          <p className="mt-1 text-xs text-text-3">
            经 <span className="font-mono text-text-2">{proxyDisplay}</span> 保持静默 HTTPS 连接，定位真实空闲断连阈值。
          </p>
        </div>

        {/* Full-width target selector */}
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <Select
              value={selectedOption}
              onValueChange={setSelectedOption}
              options={targetSelectOptions}
              ariaLabel="探测目标主机"
              size="md"
              className="flex-1 min-w-[200px] font-mono"
            />

            {selectedOption === CUSTOM_TARGET_VALUE && (
              <input
                type="text"
                value={customHost}
                onChange={(e) => setCustomHost(e.target.value)}
                placeholder="如 api.example.com"
                aria-label="自定义探测主机"
                className="h-8 flex-1 min-w-[170px] rounded-lg border border-line bg-sunken px-2.5 text-xs font-mono text-text placeholder:text-text-faint hover:border-line-strong"
              />
            )}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 text-micro text-text-3">
            <div className="flex items-center gap-1.5 min-w-0">
              <span className="shrink-0">当前激活链路</span>
              {activeChainSummary && activeChainSummary.length > 0 ? (
                <span
                  className="font-mono text-text-2 cjk-truncate"
                  title={activeChainSummary.join(' › ')}
                >
                  {activeChainSummary.join(' › ')}
                </span>
              ) : activeChainGroup ? (
                <span className="font-mono text-text-2 cjk-truncate">{activeChainGroup}</span>
              ) : (
                <span className="text-text-faint">按运行时规则自动路由</span>
              )}
            </div>

            {recentProbes.length > 0 && (
              <div className="inline-flex items-center gap-1 rounded-lg seg-track p-0.5 shrink-0">
                {PRESET_GUIDES.map((g) => {
                  const busy = submitting && pendingSeconds === g.seconds;
                  return (
                    <button
                      key={g.seconds}
                      type="button"
                      disabled={submitting || !resolvedHost}
                      onClick={() => void handleRun(g.seconds)}
                      className={cn(
                        'inline-flex items-center gap-1 h-7 rounded-md px-2.5 text-xs font-mono font-medium tabular-nums transition-colors cursor-pointer',
                        'bg-overlay text-text hover:bg-hover hover:text-accent',
                        'disabled:opacity-50 disabled:cursor-not-allowed disabled:hover:bg-overlay disabled:hover:text-text',
                      )}
                    >
                      <Play className="h-2.5 w-2.5" />
                      {busy ? `${g.seconds}s…` : `${g.seconds}s`}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </div>

      {submitError && (
        <div className="mb-3 rounded-lg bg-err-soft px-3 py-2 text-xs text-err">
          启动探测失败：{submitError}
        </div>
      )}

      {runningProbes.length > 0 && (
        <div className="mb-3 space-y-2">
          {runningProbes.map((p) => {
            const startMs = new Date(p.started_at).getTime();
            const liveElapsed = Number.isFinite(startMs)
              ? Math.max(p.elapsed_s || 0, (nowMs - startMs) / 1000)
              : p.elapsed_s || 0;
            const pct = Math.min(100, (liveElapsed / Math.max(p.wait_seconds, 1)) * 100);
            return (
              <div
                key={p.id}
                className="rounded-lg bg-sunken px-3 py-2.5 border-l-2 border-accent"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="h-1.5 w-1.5 rounded-full bg-accent dot-pulse shrink-0" />
                    <span className="font-mono text-text cjk-truncate">{p.target_host}</span>
                    {p.proxy_chain && (
                      <span className="text-micro text-text-3 cjk-truncate max-w-[200px]">
                        · {p.proxy_chain}
                      </span>
                    )}
                  </div>
                  <span className="font-mono text-accent tabular-nums shrink-0">
                    {formatSeconds(liveElapsed)} / {p.wait_seconds}s ({pct.toFixed(0)}%)
                  </span>
                </div>
                <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-line-subtle">
                  <div
                    className="h-full rounded-full bg-accent transition-all duration-300"
                    style={{ width: `${pct}%` }}
                  />
                </div>
                <ProbePhaseBar phases={p.phases} proxyDisplay={proxyDisplay} />
              </div>
            );
          })}
        </div>
      )}

      {runningProbes.length === 0 && latestWithPhases && (
        <div className="mb-3 rounded-lg bg-sunken px-3 py-2">
          <div className="flex items-center justify-between gap-2 text-micro text-text-3">
            <span className="cjk-truncate">
              最近一次分阶段耗时（{latestWithPhases.target_host}）
            </span>
            <StatusBadge status={latestWithPhases.status} />
          </div>
          <ProbePhaseBar phases={latestWithPhases.phases} proxyDisplay={proxyDisplay} />
        </div>
      )}

      {error ? (
        <div className="flex flex-1 items-center justify-center rounded-lg bg-sunken px-3 py-6 text-center text-xs text-err">
          无法获取探测记录：{error}
        </div>
      ) : loading && probes.length === 0 ? (
        <div className="flex-1 space-y-2">
          {[0, 1, 2].map((i) => (
            <div key={i} className="h-8 rounded bg-sunken animate-pulse" />
          ))}
        </div>
      ) : recentProbes.length === 0 ? (
        <div className="flex flex-1 flex-col justify-between gap-3 rounded-lg bg-sunken p-3">
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2 text-micro text-text-3">
              <span className="font-medium text-text-2">档位验证说明（暂无历史记录）</span>
              <span className="text-text-faint">点击即发起探测</span>
            </div>
            <div className="divide-y divide-line-subtle rounded-md bg-canvas/70">
              {PRESET_GUIDES.map((g) => (
                <button
                  key={g.seconds}
                  type="button"
                  disabled={submitting || !resolvedHost}
                  onClick={() => void handleRun(g.seconds)}
                  className="flex w-full items-center justify-between gap-3 px-2.5 py-2 text-left transition-colors hover:bg-hover/60 disabled:opacity-50 disabled:cursor-not-allowed cursor-pointer"
                >
                  <div className="flex items-center gap-2.5 min-w-0">
                    <Badge tone="accent" size="xs" mono className="w-11 justify-center">
                      {g.seconds}s
                    </Badge>
                    <div className="min-w-0">
                      <div className="text-xs font-medium text-text cjk-truncate">
                        {g.title}
                      </div>
                      <div className="text-micro text-text-faint cjk-truncate">
                        {g.note}
                      </div>
                    </div>
                  </div>
                  <Play className="h-3 w-3 text-text-faint shrink-0" />
                </button>
              ))}
            </div>
          </div>

          {/* Compact phase timing legend */}
          <div className="border-t border-line-subtle pt-2.5 space-y-1.5">
            <div className="text-micro text-text-faint">分阶段耗时指标说明（悬停查看详情）</div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-micro font-mono">
              {PHASE_METAS.map((meta) => (
                <Tooltip.Root key={meta.key} delayDuration={120}>
                  <Tooltip.Trigger asChild>
                    <span className="inline-flex items-center gap-1 cursor-help">
                      <span className={cn('h-1.5 w-1.5 rounded-full shrink-0', meta.toneClass)} />
                      <span className="text-text-2">{meta.label}</span>
                      <span className="text-text-faint font-sans">{meta.shortDesc}</span>
                    </span>
                  </Tooltip.Trigger>
                  <Tooltip.Portal>
                    <Tooltip.Content
                      sideOffset={4}
                      className="z-popover max-w-[280px] rounded-md border border-line bg-overlay px-2 py-1 text-micro text-text shadow-float"
                    >
                      {meta.tooltip(proxyDisplay)}
                      <Tooltip.Arrow className="fill-line" />
                    </Tooltip.Content>
                  </Tooltip.Portal>
                </Tooltip.Root>
              ))}
            </div>
          </div>
        </div>
      ) : (
        <div className="flex-1 overflow-auto rounded-lg bg-sunken max-h-[260px]">
          <table className="w-full table-fixed text-left text-xs">
            <thead>
              <tr className="border-b border-line-subtle text-micro text-text-3 cjk-label">
                <th className="w-[74px] px-3 py-2 font-medium whitespace-nowrap">时间</th>
                <th className="w-[74px] px-2 py-2 font-medium whitespace-nowrap">状态</th>
                <th className="px-2 py-2 font-medium">目标 / 链路</th>
                <th className="w-[92px] px-3 py-2 font-medium text-right whitespace-nowrap">实测</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line-subtle">
              {recentProbes.map((p) => (
                <tr key={p.id} className="hover:bg-hover/60 transition-colors">
                  <td
                    className="px-3 py-2 font-mono text-micro text-text-3 whitespace-nowrap tabular-nums"
                    title={p.started_at}
                  >
                    {formatTimeShort(p.started_at)}
                  </td>
                  <td className="px-2 py-2 whitespace-nowrap">
                    <StatusBadge status={p.status} />
                  </td>
                  <td className="px-2 py-2 overflow-hidden">
                    <div className="font-mono text-text cjk-truncate" title={p.target_host}>
                      {p.target_host}
                    </div>
                    <div
                      className="text-micro text-text-3 cjk-truncate"
                      title={`${p.proxy_chain || '—'}${p.detail ? ` · ${sanitizeHint(p.detail)}` : ''}`}
                    >
                      {p.proxy_chain || sanitizeHint(p.detail) || '—'}
                    </div>
                  </td>
                  <td className="px-3 py-2 text-right font-mono text-micro text-text-2 whitespace-nowrap tabular-nums">
                    {formatSeconds(p.elapsed_s)}
                    <span className="text-text-faint">/{p.wait_seconds}s</span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Panel>
  );
}
