import { useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import {
  AlertTriangle,
  ArrowLeft,
  Globe,
  Loader2,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  X,
} from 'lucide-react';
import { ProfileImportForm } from '../features/profiles/ProfileImportForm';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../api';
import { useI18n } from '../i18n';
import type {
  CoexistenceStatusResponse,
  OverridePreset,
  ProfileItem,
  QuickProbeResponse,
} from '../types';
import { cn, formatDelay } from '../lib/format';
import { Badge, Button, StarlineMark } from './ui';

export interface OnboardingWizardProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCompleted: () => void;
  onPortConflict?: (port: number) => void;
}

export function OnboardingWizard({
  open,
  onOpenChange,
  onCompleted,
}: OnboardingWizardProps) {
  const { locale, t } = useI18n();
  const isEn = locale === 'en-US';
  const l = (zh: string, en: string) => (isEn ? en : zh);

  const [step, setStep] = useState<1 | 2>(1);
  const contentRef = useRef<HTMLDivElement>(null);
  const [importing, setImporting] = useState(false);
  const [createdProfile, setCreatedProfile] = useState<ProfileItem | null>(null);
  const [importWarnings, setImportWarnings] = useState<string[]>([]);

  // Step 2: Preset, optional probe & start
  const [preset, setPreset] = useState<OverridePreset>('long_conn');
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [enablingProxy, setEnablingProxy] = useState(false);
  const [skippingStart, setSkippingStart] = useState(false);
  const [proxyError, setProxyError] = useState<string | null>(null);
  const [coexistence, setCoexistence] = useState<CoexistenceStatusResponse | null>(null);
  const [coexistenceLoading, setCoexistenceLoading] = useState(false);
  const [parallelStarting, setParallelStarting] = useState(false);

  const resetWizardState = () => {
    setStep(1);
    setCreatedProfile(null);
    setImportWarnings([]);
    setPreset('long_conn');
    setProbeResult(null);
    setProbeError(null);
    setProxyError(null);
    setCoexistence(null);
  };

  const handleDialogOpenChange = (nextOpen: boolean) => {
    if (!nextOpen && importing) return;
    if (!nextOpen) {
      resetWizardState();
    }
    onOpenChange(nextOpen);
  };

  useEffect(() => {
    if (open) {
      setProbeError(null);
      setProxyError(null);
      if (!createdProfile) {
        setStep(1);
      }
    }
  }, [open, createdProfile]);

  useEffect(() => {
    if (!open || step !== 2) return;
    contentRef.current?.focus();
    contentRef.current?.scrollTo(0, 0);
    let cancelled = false;
    const ctrl = new AbortController();
    setCoexistenceLoading(true);
    const loadCoexistence = async () => {
      try {
        const res = await api.coexistenceStatus(ctrl.signal);
        if (!cancelled) setCoexistence(res);
      } catch {
        // Keep last snapshot (or null) so unavailable status never blocks the wizard
      } finally {
        if (!cancelled) setCoexistenceLoading(false);
      }
    };
    void loadCoexistence();
    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [open, step]);

  const handleRunProbe = async () => {
    setProbePending(true);
    setProbeError(null);
    try {
      const res = await api.quickProbe();
      setProbeResult(res);
    } catch (err) {
      setProbeError(err instanceof Error ? err.message : String(err));
    } finally {
      setProbePending(false);
    }
  };

  const savePresetQuietly = async (apply: boolean): Promise<{ conflictPort?: number }> => {
    if (!createdProfile) return {};
    try {
      const res = await api.updateProfileOverrides(createdProfile.id, {
        preset,
        patch: {},
        apply,
      });
      if (res.reload_error) {
        toast.warning(
          l(
            `预设已保存，但重载提示：${res.reload_error}`,
            `Preset saved with reload notice: ${res.reload_error}`,
          ),
        );
      }
      return {};
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) return { conflictPort };
      throw err;
    }
  };

  const handleStartParallelTrial = async () => {
    const port = coexistence?.suggested_parallel_port;
    if (!port) return;
    setParallelStarting(true);
    setProxyError(null);
    try {
      await savePresetQuietly(false);
      await api.kernelSwitchPort(port);
      if (createdProfile?.id) {
        await api.activateProfile(createdProfile.id);
      }
      await api.kernelStart();
      toast.success(
        l(
          `已在端口 ${port} 并行启动，未改动现有系统代理`,
          `Started in parallel on port ${port} without modifying system proxy`,
        ),
      );
      onCompleted();
      resetWizardState();
      onOpenChange(false);
    } catch (err) {
      setProxyError(err instanceof Error ? err.message : String(err));
    } finally {
      setParallelStarting(false);
    }
  };

  const handleSkipStart = async () => {
    setSkippingStart(true);
    setProxyError(null);
    try {
      if (createdProfile) {
        try {
          await savePresetQuietly(false);
        } catch {
          // Best-effort save so closing is never blocked
        }
      }
      onCompleted();
      resetWizardState();
      onOpenChange(false);
    } finally {
      setSkippingStart(false);
    }
  };

  const handleEnableAndFinish = async () => {
    setEnablingProxy(true);
    setProxyError(null);
    try {
      let detected = coexistence;
      if (!detected) {
        try {
          detected = await api.coexistenceStatus();
          setCoexistence(detected);
        } catch {
          // Proceed with exclusive default if probe is unavailable
        }
      }
      if (detected?.conflict_detected) {
        setProxyError(
          l(
            '检测到端口或其他代理冲突，请改用并行试用或先退出其他代理客户端。',
            'Port or proxy conflict detected; use parallel trial or exit the other proxy client first.',
          ),
        );
        return;
      }

      const presetRes = await savePresetQuietly(true);
      if (presetRes.conflictPort) {
        try {
          const latest = await api.coexistenceStatus();
          setCoexistence(latest);
        } catch {
          // Keep snapshot
        }
        setProxyError(
          l(
            `端口 ${presetRes.conflictPort} 正被占用，请改用并行试用`,
            `Port ${presetRes.conflictPort} is in use; use parallel trial instead`,
          ),
        );
        return;
      }

      try {
        await api.kernelStart();
      } catch (startErr) {
        const conflictPort = extractPortInUse(startErr);
        if (conflictPort) {
          try {
            const latest = await api.coexistenceStatus();
            setCoexistence(latest);
          } catch {
            // Keep snapshot
          }
          setProxyError(
            l(
              `端口 ${conflictPort} 正被占用，请改用并行试用`,
              `Port ${conflictPort} is in use; use parallel trial instead`,
            ),
          );
          return;
        }
        setProxyError(startErr instanceof Error ? startErr.message : String(startErr));
        return;
      }

      await api.setSysProxy({ action: 'enable' });
      toast.success(l('系统代理已开启，Starline 已就绪', 'System proxy enabled; Starline is ready'));
      onCompleted();
      resetWizardState();
      onOpenChange(false);
    } catch (err) {
      setProxyError(err instanceof Error ? err.message : String(err));
    } finally {
      setEnablingProxy(false);
    }
  };

  const hasConflict = Boolean(coexistence?.conflict_detected);
  const parallelPort = coexistence?.suggested_parallel_port ?? 0;
  const step2Busy = parallelStarting || enablingProxy || skippingStart;

  return (
    <Dialog.Root open={open} onOpenChange={handleDialogOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content
          ref={contentRef}
          tabIndex={-1}
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            const input = contentRef.current?.querySelector<HTMLInputElement>('input[type=url]');
            (input ?? contentRef.current)?.focus();
          }}
          className="fixed left-1/2 top-1/2 z-modal flex max-h-[calc(100dvh-24px)] w-[calc(100vw-24px)] max-w-[580px] -translate-x-1/2 -translate-y-1/2 flex-col overflow-y-auto rounded-2xl border border-line-strong bg-raised text-text shadow-overlay focus:outline-none"
        >
          <header className="relative isolate shrink-0 overflow-hidden px-6 pt-6 sm:px-8 sm:pt-8">
            <svg
              aria-hidden="true"
              className="pointer-events-none absolute right-0 top-0 -z-10 hidden h-full w-auto text-accent sm:block"
              viewBox="0 0 250 126"
              fill="none"
            >
              <defs>
                <radialGradient id="wizard-aura">
                  <stop stopColor="currentColor" stopOpacity=".14" />
                  <stop offset="1" stopColor="currentColor" stopOpacity="0" />
                </radialGradient>
              </defs>
              <ellipse cx="156" cy="44" rx="120" ry="80" fill="url(#wizard-aura)" />
              <g transform="rotate(-24 160 48)" stroke="currentColor" strokeWidth=".8">
                <ellipse cx="160" cy="48" rx="115" ry="29" opacity=".32" />
                <ellipse cx="160" cy="48" rx="140" ry="46" opacity=".16" strokeDasharray="2 5" />
                <circle cx="91" cy="71.2" r="2.6" fill="currentColor" />
                <circle cx="91" cy="71.2" r="6" opacity=".28" />
              </g>
              <path d="M160 30 Q162 46 178 48 Q162 50 160 66 Q158 50 142 48 Q158 46 160 30Z" fill="currentColor" />
              <path d="M100 22v8m-4-4h8m104 55v6m-3-3h6" stroke="currentColor" opacity=".64" />
            </svg>
            <Dialog.Close asChild>
              <Button variant="ghost" aria-label={l('关闭向导', 'Close wizard')} className="absolute right-3 top-3 h-8 w-8 px-0">
                <X className="h-4 w-4" />
              </Button>
            </Dialog.Close>
            <div className="flex items-center gap-2 text-sm text-text-2">
              <StarlineMark className="h-5 w-5 text-accent" />
              <span className="font-semibold">Starline</span>
              <span aria-hidden="true" className="mx-1 h-3 w-px bg-line-strong" />
              <span className="text-xs tabular-nums">{l(`第 ${step} 步，共 2 步`, `Step ${step} of 2`)}</span>
            </div>
            <Dialog.Title className="mt-4 text-hero font-semibold leading-tight">
              {step === 1 ? l('导入你的配置', 'Import a profile') : l('选择连接方式', 'Set up your connection')}
            </Dialog.Title>
            <Dialog.Description className="mt-2 text-sm leading-relaxed text-text-2">
              {step === 1
                ? t('wizard.subtitle')
                : hasConflict
                  ? l('检测到端口冲突。你可以换一个端口试用，或稍后启动。', 'A port is in use. Try another port or start later.')
                  : l('配置已导入。你可以现在启用系统代理，也可以稍后启动。', 'Profile imported. Enable the system proxy now or start later.')}
            </Dialog.Description>
          </header>

          <div className="shrink-0 space-y-4 px-6 py-6 sm:px-8">
            {step === 1 && (
              <ProfileImportForm
                wizard
                activate
                pending={importing}
                setPending={setImporting}
                onCancel={() => handleDialogOpenChange(false)}
                onImported={(profile, warnings) => {
                  setCreatedProfile(profile);
                  setImportWarnings(warnings);
                  setStep(2);
                }}
              />
            )}

            {step === 2 && (
              <div className="space-y-3.5">
                {importWarnings.length > 0 && (
                  <div className="flex items-start gap-2 rounded-lg bg-warn-soft px-3 py-2.5 text-xs text-warn">
                    <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
                    <div className="space-y-1 min-w-0">
                      <div className="font-medium">
                        {l(
                          '导入提示',
                          'Import notes',
                        )}
                      </div>
                      <ul className="list-disc pl-4 space-y-0.5 text-xs">
                        {importWarnings.map((w, i) => (
                          <li key={i}>{w}</li>
                        ))}
                      </ul>
                    </div>
                  </div>
                )}

                <div className="space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-medium text-text-2">
                      {l('选择推荐优化预设', 'Choose Optimization Preset')}
                    </span>
                    {createdProfile && (
                      <span className="text-xs text-text-3 cjk-truncate max-w-[260px]">
                        {l('当前配置：', 'Profile: ')}
                        <span className="text-text">{createdProfile.name}</span>
                      </span>
                    )}
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    <button
                      type="button"
                      onClick={() => setPreset('long_conn')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'long_conn'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold text-text">
                          {t('profiles.overridesDrawer.presetLongConn')}
                        </span>
                        <Badge tone="accent" size="xs">{l('推荐', 'Recommended')}</Badge>
                      </div>
                      <p className="text-xs text-text-3 leading-relaxed">
                        {l(
                          '启用保活心跳、统一测速、关键前置防休眠，减少流式连接意外断连。',
                          'Enables keep-alive heartbeats, unified delay checks, and active relay guards to prevent unexpected streaming drops.',
                        )}
                      </p>
                    </button>

                    <button
                      type="button"
                      onClick={() => setPreset('balanced')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'balanced'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="text-xs font-semibold text-text">
                          {t('profiles.overridesDrawer.presetBalanced')}
                        </span>
                        <Badge tone="neutral" size="xs">{l('轻量', 'Light')}</Badge>
                      </div>
                      <p className="text-xs text-text-3 leading-relaxed">
                        {l(
                          '并发握手与基础保活，适合日常浏览、下载与多终端办公场景。',
                          'Concurrent handshakes and basic keep-alive tuned for everyday browsing, downloads, and office work.',
                        )}
                      </p>
                    </button>
                  </div>
                </div>

                {/* Optional quick probe */}
                <div className="rounded-lg bg-sunken p-3 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="text-xs font-medium text-text flex items-center gap-1.5">
                      <Sparkles className="h-3.5 w-3.5 text-accent" />
                      {l('连通性快速体检（可选）', 'Quick Connectivity Check (optional)')}
                    </div>
                    <Button
                      variant="secondary"
                      size="xs"
                      loading={probePending}
                      onClick={() => void handleRunProbe()}
                      className="h-7 px-2.5 text-xs"
                    >
                      {l('立即检测', 'Run Check')}
                    </Button>
                  </div>
                  {probeError && <p className="text-xs text-err">{probeError}</p>}
                  {probeResult && (
                    <div className="flex flex-wrap gap-1.5">
                      {probeResult.results.map((r) => (
                        <Badge key={r.preset} tone={r.ok ? 'ok' : 'err'} size="xs" mono>
                          {r.label} {r.ok ? formatDelay(r.latency_ms) : l('不可达', 'Unreachable')}
                        </Badge>
                      ))}
                    </div>
                  )}
                  {!probeResult && !probeError && (
                    <p className="text-xs text-text-faint">
                      {l(
                        '可在导入后快速检测常用目标连通性，也可跳过稍后在首页执行。',
                        'Test reachability now or skip and run it later from the Home page.',
                      )}
                    </p>
                  )}
                </div>

                {/* Coexistence / Launch status */}
                {coexistenceLoading && !coexistence ? (
                  <div className="flex items-center justify-center gap-2 rounded-lg bg-sunken px-4 py-4 text-xs text-text-3">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {l('正在检测本地端口与代理环境…', 'Checking local ports and active proxies…')}
                  </div>
                ) : hasConflict ? (
                  <div className="space-y-2 rounded-lg bg-warn-soft/55 p-3">
                    <div className="flex items-start gap-2.5">
                      <ShieldAlert className="h-4 w-4 text-warn shrink-0 mt-0.5" />
                      <div className="space-y-1 min-w-0 flex-1">
                        <div className="text-xs font-semibold text-text">
                          {l('检测到其他代理客户端正在运行', 'Another proxy client is running')}
                        </div>
                        <p className="text-xs text-text-2 leading-relaxed">
                          {coexistence?.summary}
                        </p>
                        <div className="flex flex-wrap gap-1.5 pt-0.5">
                          {coexistence?.port_in_use && (
                            <Badge tone="warn" mono size="xs">
                              {l(
                                `端口 ${coexistence.default_port} 已占用`,
                                `Port ${coexistence.default_port} in use`,
                              )}
                            </Badge>
                          )}
                          {coexistence?.external_sysproxy && (
                            <Badge tone="warn" size="xs">
                              {l('外部系统代理', 'External system proxy')}
                            </Badge>
                          )}
                          {coexistence?.has_wintun_adapter && (
                            <Badge tone="warn" size="xs">
                              {l('检测到 TUN 网卡', 'TUN adapter detected')}
                            </Badge>
                          )}
                        </div>
                      </div>
                    </div>
                    <p className="text-xs text-text-3 leading-relaxed">
                      {parallelPort > 0 ? l(
                        `点击「在 ${parallelPort} 并行试用」将使用空闲端口并行启动，不修改现有系统代理或 TUN。`,
                        `Click "Try in parallel on ${parallelPort}" to start on an unused port without altering existing system proxy or TUN.`,
                      ) : l(
                        '未找到可用的并行端口。可以先跳过启动，稍后在设置中更换端口。',
                        'No parallel port available. Skip launch and change the port in Settings.',
                      )}
                    </p>
                  </div>
                ) : (
                  <div className="flex items-start gap-2.5 rounded-lg bg-ok-soft/60 p-3">
                    <ShieldCheck className="h-4 w-4 text-ok shrink-0 mt-0.5" />
                    <div className="space-y-0.5 min-w-0">
                      <div className="text-xs font-semibold text-text">
                        {l('配置已准备就绪', 'Ready to launch')}
                      </div>
                      <p className="text-xs text-text-2 leading-relaxed">
                        {l(
                          '开启系统代理后，浏览器和常用桌面应用将自动经由 Starline 分流；异常退出后下次启动会自动协助恢复网络。',
                          'Once enabled, browsers and desktop apps route through Starline automatically, with crash recovery on next launch.',
                        )}
                      </p>
                    </div>
                  </div>
                )}

                {proxyError && (
                  <div className="rounded-lg bg-err-soft px-3 py-2 text-xs text-err">
                    {hasConflict
                      ? l(`并行试用启动失败：${proxyError}`, `Parallel trial failed: ${proxyError}`)
                      : l(
                          `启动或开启系统代理失败：${proxyError}`,
                          `Failed to start kernel or enable system proxy: ${proxyError}`,
                        )}
                  </div>
                )}
              </div>
            )}
          </div>

          {step === 2 && (
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 px-6 pb-6 sm:px-8 sm:pb-7">
              <Button variant="ghost" size="sm" disabled={step2Busy} onClick={() => setStep(1)}>
                <ArrowLeft className="h-3.5 w-3.5" />
                {t('common.back')}
              </Button>
              <div className="flex flex-wrap items-center gap-2">
                {hasConflict ? (
                  <>
                    <Button
                      variant="secondary"
                      size="sm"
                      loading={skippingStart}
                      disabled={parallelStarting}
                      onClick={() => void handleSkipStart()}
                    >
                      {l('暂不启动', 'Skip Launch')}
                    </Button>
                    <Button
                      variant="solid"
                      size="sm"
                      loading={parallelStarting}
                      disabled={skippingStart || parallelPort <= 0}
                      onClick={() => void handleStartParallelTrial()}
                    >
                      <Sparkles className="h-3.5 w-3.5" />
                      {parallelPort > 0 ? l(`在 ${parallelPort} 并行试用`, `Try on ${parallelPort}`) : l('并行试用', 'Try in parallel')}
                    </Button>
                  </>
                ) : (
                  <>
                    <Button
                      variant="secondary"
                      size="sm"
                      loading={skippingStart}
                      disabled={enablingProxy || (coexistenceLoading && !coexistence)}
                      onClick={() => void handleSkipStart()}
                    >
                      {l('暂不启动', 'Skip Launch')}
                    </Button>
                    <Button
                      variant="solid"
                      size="sm"
                      loading={enablingProxy}
                      disabled={skippingStart || (coexistenceLoading && !coexistence)}
                      onClick={() => void handleEnableAndFinish()}
                    >
                      <Globe className="h-3.5 w-3.5" />
                      {l('开启系统代理并完成', 'Enable Proxy & Finish')}
                    </Button>
                  </>
                )}
              </div>
            </div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
