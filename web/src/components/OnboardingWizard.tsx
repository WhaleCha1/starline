import { useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import {
  AlertTriangle,
  Globe,
  Loader2,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  X,
} from 'lucide-react';
import { activationConfirmed, checkedEnvironment, kernelConnected, proxyConfirmed } from '../features/profiles/onboarding';
import { KernelSetup } from './KernelSetup';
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
import { Badge, Button, HeroOrbitMotif, StarlineMark } from './ui';

function errorMessage(err: unknown) {
  return err instanceof Error ? err.message : String(err);
}

async function readCoexistence(signal?: AbortSignal) {
  try {
    const status = await api.coexistenceStatus(signal);
    return checkedEnvironment(status);
  } catch {
    return null;
  }
}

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
  const [preset, setPreset] = useState<OverridePreset | null>('long_conn');
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [enablingProxy, setEnablingProxy] = useState(false);
  const [skippingStart, setSkippingStart] = useState(false);
  const [proxyError, setProxyError] = useState<string | null>(null);
  const [coexistence, setCoexistence] = useState<CoexistenceStatusResponse | null>(null);
  const [coexistenceLoading, setCoexistenceLoading] = useState(false);
  const [parallelStarting, setParallelStarting] = useState(false);

  const [kernelReady, setKernelReady] = useState(false);
  const [kernelBusy, setKernelBusy] = useState(false);
  const [activating, setActivating] = useState(false);
  const [checkRevision, setCheckRevision] = useState(0);
  const mutating = importing || activating || parallelStarting || enablingProxy || skippingStart;
  const busy = mutating || kernelBusy;
  const active = createdProfile?.active === true;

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
    if (!nextOpen && busy) return;
    if (!nextOpen) {
      if (createdProfile) onCompleted();
      resetWizardState();
    }
    onOpenChange(nextOpen);
  };

  useEffect(() => {
    if (!open || step !== 2) return;
    contentRef.current?.focus();
    contentRef.current?.scrollTo(0, 0);
  }, [open, step]);

  useEffect(() => {
    if (!open || step !== 2 || activating) return;
    const ctrl = new AbortController();
    setCoexistenceLoading(true);
    void readCoexistence(ctrl.signal).then(result => {
      if (ctrl.signal.aborted) return;
      setCoexistence(result);
      setCoexistenceLoading(false);
    });
    return () => ctrl.abort();
  }, [open, step, activating, checkRevision]);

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

  const finish = () => {
    onCompleted();
    resetWizardState();
    onOpenChange(false);
  };

  const activate = async (profile: ProfileItem) => {
    const result = await api.activateProfile(profile.id);
    if (!activationConfirmed(profile.id, result)) {
      throw new Error(result.reload_error || result.error || l('未能确认配置已加载。', 'Could not verify that the profile was loaded.'));
    }
    setCreatedProfile({ ...profile, active: true });
    setImportWarnings(current => [...new Set([...current, ...(result.warnings ?? [])])]);
  };

  const handleActivate = async (profile: ProfileItem) => {
    setActivating(true);
    setProxyError(null);
    setCoexistence(null);
    try {
      if (profile.has_content === false) {
        const refreshed = await api.refreshProfile(profile.id);
        if (refreshed.profile.id !== profile.id || !refreshed.profile.has_content || refreshed.reload_error) {
          throw new Error(refreshed.reload_error || l('订阅下载失败，请检查链接。', 'Download failed. Check the subscription URL.'));
        }
        profile = { ...refreshed.profile, active: false };
        setCreatedProfile(profile);
        setImportWarnings(refreshed.warnings ?? []);
      }
      await activate(profile);
    } catch (err) {
      const port = extractPortInUse(err);
      setProxyError(port ? l(`端口 ${port} 已占用。`, `Port ${port} is in use.`) : errorMessage(err));
    } finally {
      setActivating(false);
    }
  };

  const savePreset = async (profile: ProfileItem, apply: boolean) => {
    if (preset === null) return;
    const result = await api.updateProfileOverrides(profile.id, { preset, apply });
    if (result.reload_error || (apply && result.applied !== true)) {
      throw new Error(result.reload_error || l('无法确认预设已应用。', 'Could not confirm that the preset was applied.'));
    }
  };

  const handleSkipStart = async () => {
    setSkippingStart(true);
    try {
      if (createdProfile && active) await savePreset(createdProfile, false);
    } catch (err) {
      toast.warning(l('保存预设失败：', 'Could not save preset: ') + errorMessage(err));
    } finally {
      setSkippingStart(false);
      finish();
    }
  };

  const hasConflict = coexistence?.conflict_detected === true;
  const parallelPort = coexistence?.suggested_parallel_port ?? 0;

  const launch = async (parallel: boolean) => {
    if (!createdProfile || busy || !kernelReady || !coexistence || coexistenceLoading) return;
    if (parallel ? !hasConflict || !parallelPort || createdProfile.has_content === false : hasConflict || !active) return;
    const setPending = parallel ? setParallelStarting : setEnablingProxy;
    setPending(true);
    setProxyError(null);
    try {
      const latest = await readCoexistence();
      setCoexistence(latest);
      if (!latest) return;
      if (latest.conflict_detected !== parallel || (parallel && latest.suggested_parallel_port !== parallelPort)) {
        setProxyError(l('代理环境已变化，请重新确认连接方式。', 'The proxy environment changed. Review your options again.'));
        return;
      }

      if (parallel) {
        await savePreset(createdProfile, false);
        const switched = await api.kernelSwitchPort(parallelPort);
        if (!switched.ok || switched.port !== parallelPort) {
          throw new Error(switched.error || l('未能确认端口切换。', 'Could not confirm the port change.'));
        }
        await activate(createdProfile);
      } else {
        await savePreset(createdProfile, true);
      }
      const current = await api.profile(createdProfile.id);
      if (!current.active || current.id !== createdProfile.id) {
        setCreatedProfile({ ...createdProfile, active: false });
        throw new Error(l('当前配置已变化，请重新激活。', 'The active profile changed. Activate this profile again.'));
      }
      const started = await api.kernelStart();
      if (started.ok === false || started.error) throw new Error(started.error || l('内核启动失败。', 'Kernel start failed.'));
      const status = await api.kernelStatus();
      if (!kernelConnected(status, parallel ? parallelPort : undefined)) {
        throw new Error(l('未确认内核已连接，请检查内核状态后重试。', 'Kernel connection unconfirmed. Check its status and retry.'));
      }
      if (parallel) {
        toast.success(l(`已在端口 ${parallelPort} 并行启动`, `Started in parallel on port ${parallelPort}`));
      } else {
        const result = await api.setSysProxy({ action: 'enable' });
        const proxy = await api.sysProxy().catch(() => null);
        if (result.ok !== true || !proxyConfirmed(proxy)) {
          throw new Error(l('内核已连接，但无法确认系统代理已由星轨接管。请先检查系统代理设置。', 'Kernel connected. Check system proxy settings because Starline ownership could not be confirmed.'));
        }
        toast.success(l('内核已连接，系统代理已开启', 'Kernel connected and system proxy enabled'));
      }
      finish();
    } catch (err) {
      setProxyError(errorMessage(err));
      setCoexistence(null);
      setCheckRevision(value => value + 1);
    } finally {
      setPending(false);
    }
  };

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
            <HeroOrbitMotif className="absolute right-0 top-0 -z-10 hidden h-full w-auto sm:block" />
            <Dialog.Close asChild>
              <Button variant="ghost" disabled={busy} aria-label={l('关闭向导', 'Close wizard')} className="absolute right-3 top-3 h-8 w-8 px-0">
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
                : activating
                  ? l('配置已保存，正在激活…', 'Profile saved. Activating…')
                  : active
                    ? l('配置已激活。请选择连接方式，或稍后启动。', 'Profile activated. Choose how to connect or start later.')
                    : l('配置已保存，尚未确认激活。可直接重试，无需重新导入。', 'Profile saved. Retry activation without importing again.')}
            </Dialog.Description>
          </header>

          <div className="shrink-0 space-y-4 px-6 py-6 sm:px-8">
            <KernelSetup onChange={setKernelReady} onBusyChange={setKernelBusy} disabled={mutating} />
            {step === 1 && (
              <ProfileImportForm
                wizard
                activate={false}
                pending={importing || kernelBusy}
                setPending={setImporting}
                onCancel={() => handleDialogOpenChange(false)}
                onImported={(profile, warnings, _conflict, portable) => {
                  const saved = { ...profile, active: false };
                  setPreset(portable ? null : 'long_conn');
                  setCreatedProfile(saved);
                  setImportWarnings(warnings);
                  setStep(2);
                  if (kernelReady && !kernelBusy && saved.has_content !== false) void handleActivate(saved);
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

                {(active || (hasConflict && createdProfile?.has_content !== false)) && (
                  <>
                    {preset === null ? (
                      <p className="rounded-lg bg-sunken p-3 text-sm text-text-2">
                        {l('已保留便携版的配置和分流设置。', 'Your portable profile and routing settings have been preserved.')}
                      </p>
                    ) : (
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
                            disabled={busy}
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
                            disabled={busy}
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
                    )}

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
                          disabled={busy || !active}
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
                  </>
                )}

                {/* Coexistence / Launch status */}
                {!activating && (coexistenceLoading ? (
                  <div className="flex items-center justify-center gap-2 rounded-lg bg-sunken px-4 py-4 text-xs text-text-3">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    {l('正在检测本地端口与代理环境…', 'Checking local ports and active proxies…')}
                  </div>
                ) : !coexistence ? (
                  <div className="flex items-center justify-between gap-2 rounded-lg bg-warn-soft p-3 text-xs text-warn" role="status">
                    {l('无法确认本地代理环境，已暂停启动。', 'Local proxy checks unavailable. Launch paused.')}
                    <Button size="xs" variant="secondary" disabled={busy} onClick={() => setCheckRevision(value => value + 1)}>
                      {l('重新检测', 'Check again')}
                    </Button>
                  </div>
                ) : hasConflict ? (
                  <div className="space-y-2 rounded-lg bg-warn-soft/55 p-3">
                    <div className="flex items-start gap-2.5">
                      <ShieldAlert className="h-4 w-4 text-warn shrink-0 mt-0.5" />
                      <div className="space-y-1 min-w-0 flex-1">
                        <div className="text-xs font-semibold text-text">
                          {l('检测到代理或端口冲突', 'Proxy or port conflict detected')}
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
                        `并行试用将在端口 ${parallelPort} 启动，不请求开启系统代理或 TUN。`,
                        `Parallel trial starts on port ${parallelPort} without requesting system proxy or TUN activation.`,
                      ) : l(
                        '未找到可用的并行端口。可以先跳过启动，稍后在设置中更换端口。',
                        'No parallel port available. Skip launch and change the port in Settings.',
                      )}
                    </p>
                  </div>
                ) : active && kernelReady && !proxyError ? (
                  <div className="flex items-start gap-2.5 rounded-lg bg-ok-soft/60 p-3">
                    <ShieldCheck className="h-4 w-4 text-ok shrink-0 mt-0.5" />
                    <div className="space-y-0.5 min-w-0">
                      <div className="text-xs font-semibold text-text">
                        {l('未检测到代理或端口冲突', 'No proxy or port conflicts detected')}
                      </div>
                      <p className="text-xs text-text-2 leading-relaxed">
                        {l(
                          '开启系统代理后，浏览器和常用桌面应用将自动经由 Starline 分流；异常退出后下次启动会自动协助恢复网络。',
                          'Once enabled, browsers and desktop apps route through Starline automatically, with crash recovery on next launch.',
                        )}
                      </p>
                    </div>
                  </div>
                ) : null)}

                {proxyError && (
                  <div role="alert" className="rounded-lg bg-err-soft px-3 py-2 text-xs text-err break-words">{proxyError}</div>
                )}
              </div>
            )}
          </div>

          {step === 2 && (
            <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 px-6 pb-6 sm:px-8 sm:pb-7">
              <Button variant="secondary" size="sm" loading={skippingStart} disabled={busy} onClick={() => void handleSkipStart()}>
                {l('稍后设置', 'Finish later')}
              </Button>
              {!active && createdProfile && (
                <Button size="sm" variant={hasConflict ? 'secondary' : 'solid'} loading={activating}
                  disabled={busy || !kernelReady} onClick={() => void handleActivate(createdProfile)}>
                  {createdProfile.has_content === false ? l('重试下载并激活', 'Retry download and activate') : l('激活已保存的配置', 'Activate saved profile')}
                </Button>
              )}
              {hasConflict && createdProfile?.has_content !== false ? (
                <Button variant="solid" size="sm" loading={parallelStarting}
                  disabled={busy || !kernelReady || coexistenceLoading || parallelPort <= 0}
                  onClick={() => void launch(true)}>
                  <Sparkles className="h-3.5 w-3.5" />
                  {parallelPort > 0 ? l(`在 ${parallelPort} 并行试用`, `Try on ${parallelPort}`) : l('并行试用', 'Try in parallel')}
                </Button>
              ) : active && (
                <Button variant="solid" size="sm" loading={enablingProxy}
                  disabled={busy || !kernelReady || coexistenceLoading || !coexistence}
                  onClick={() => void launch(false)}>
                  <Globe className="h-3.5 w-3.5" />
                  {l('开启系统代理并完成', 'Enable Proxy & Finish')}
                </Button>
              )}
            </div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
