import { useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  LockKeyhole,
  FolderInput,
  Globe,
  Link2,
  Loader2,
  Search,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Upload,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../api';
import { useI18n } from '../i18n';
import type {
  ClashCandidate,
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

type ImportMode = 'remote' | 'clash';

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
  const urlInputRef = useRef<HTMLInputElement>(null);
  const clashPathInputRef = useRef<HTMLInputElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // Step 1: Import
  const [importMode, setImportMode] = useState<ImportMode>('remote');
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [clashPath, setClashPath] = useState('');
  const [localFile, setLocalFile] = useState<File | null>(null);
  const [detectingClash, setDetectingClash] = useState(false);
  const [clashCandidates, setClashCandidates] = useState<ClashCandidate[]>([]);
  const [importing, setImporting] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);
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
    setImportMode('remote');
    setName('');
    setUrl('');
    setClashPath('');
    setLocalFile(null);
    setClashCandidates([]);
    setImportError(null);
    setCreatedProfile(null);
    setImportWarnings([]);
    setPreset('long_conn');
    setProbeResult(null);
    setProbeError(null);
    setProxyError(null);
    setCoexistence(null);
  };

  const handleDialogOpenChange = (nextOpen: boolean) => {
    if (!nextOpen) {
      resetWizardState();
    }
    onOpenChange(nextOpen);
  };

  useEffect(() => {
    if (open) {
      setImportError(null);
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

  const handleDetectClash = async (silent = false) => {
    setDetectingClash(true);
    setImportError(null);
    try {
      const res = await api.detectClashPaths();
      const list = res.candidates ?? [];
      setClashCandidates(list);
      if (list.length > 0) {
        setClashPath((prev) => prev.trim() || list[0].path);
        if (!silent) toast.success(l(`已定位 ${list[0].label}`, `Found ${list[0].label}`));
      } else if (!silent) {
        setImportError(
          l(
            '未在默认目录找到 Clash Verge，可点击「选择本地配置文件」直接导入',
            'Clash Verge was not found in default paths; pick a local YAML file instead',
          ),
        );
      }
    } catch (err) {
      if (!silent) setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setDetectingClash(false);
    }
  };

  useEffect(() => {
    if (open && step === 1 && importMode === 'clash' && !clashPath && clashCandidates.length === 0) {
      void handleDetectClash(true);
    }
  }, [open, step, importMode]);

  const importLocalConfig = async (file: File) => {
    setImportError(null);
    setImportWarnings([]);
    setImporting(true);
    try {
      const text = await file.text();
      if (!text.trim()) {
        setImportError(l('所选配置文件内容为空', 'Selected config file is empty'));
        return;
      }
      const derivedName =
        name.trim() || file.name.replace(/\.(yaml|yml)$/i, '') || l('本地配置', 'Local Profile');
      const created = await api.createProfile({
        name: derivedName,
        kind: 'local',
        content_yaml: text,
      });
      setCreatedProfile(created);
      if (created.warnings && created.warnings.length > 0) setImportWarnings(created.warnings);
      try {
        const act = await api.activateProfile(created.id);
        if (act.warnings && act.warnings.length > 0) setImportWarnings(act.warnings);
      } catch (actErr) {
        const conflictPort = extractPortInUse(actErr);
        if (conflictPort) {
          setImportWarnings((prev) => [
            ...prev,
            l(
              `端口 ${conflictPort} 正被占用，请在下一步改用并行试用或先退出其他代理。`,
              `Port ${conflictPort} is currently in use; choose parallel trial in Step 2 or stop the other proxy.`,
            ),
          ]);
        } else {
          setImportWarnings((prev) => [
            ...prev,
            actErr instanceof Error ? actErr.message : String(actErr),
          ]);
        }
      }
      toast.success(l(`已导入本地配置：${derivedName}`, `Imported local profile: ${derivedName}`));
      setStep(2);
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImporting(false);
    }
  };

  const handleImport = async () => {
    setImportError(null);
    setImportWarnings([]);
    if (importMode === 'remote') {
      const trimmedUrl = url.trim();
      if (!trimmedUrl) {
        setImportError(
          l('请输入订阅链接（支持 http:// 或 https://）', 'Enter a subscription URL (http:// or https://)'),
        );
        return;
      }
      if (!/^https?:\/\//i.test(trimmedUrl)) {
        setImportError(
          l('订阅链接须以 http:// 或 https:// 开头', 'Subscription URL must start with http:// or https://'),
        );
        return;
      }
      setImporting(true);
      try {
        const created = await api.createProfile({
          name: name.trim() || l('我的订阅', 'My Subscription'),
          kind: 'remote',
          url: trimmedUrl,
          fetch_now: true,
        });
        setCreatedProfile(created);
        if (created.warnings && created.warnings.length > 0) setImportWarnings(created.warnings);
        try {
          const act = await api.activateProfile(created.id);
          if (act.warnings && act.warnings.length > 0) setImportWarnings(act.warnings);
        } catch (actErr) {
          const conflictPort = extractPortInUse(actErr);
          if (conflictPort) {
            setImportWarnings((prev) => [
              ...prev,
              l(
                `端口 ${conflictPort} 正被占用，请在下一步改用并行试用或先退出其他代理。`,
                `Port ${conflictPort} is currently in use; choose parallel trial in Step 2 or stop the other proxy.`,
              ),
            ]);
          } else {
            setImportWarnings((prev) => [
              ...prev,
              actErr instanceof Error ? actErr.message : String(actErr),
            ]);
          }
        }
        toast.success(l('订阅已导入', 'Subscription imported'));
        setStep(2);
      } catch (err) {
        setImportError(err instanceof Error ? err.message : String(err));
      } finally {
        setImporting(false);
      }
      return;
    }

    if (localFile) return importLocalConfig(localFile);

    const trimmedPath = clashPath.trim();
    if (!trimmedPath) {
      setImportError(
        l(
          '请填写 Clash Verge 配置目录或本地配置文件完整路径',
          'Enter the Clash Verge config directory or full YAML file path',
        ),
      );
      return;
    }
    setImporting(true);
    try {
      const res = await api.importClashProfile({
        path: trimmedPath,
        name: name.trim() || undefined,
        activate: true,
      });
      setCreatedProfile(res.profile);
      setImportWarnings(res.warnings ?? []);
      if (res.has_unsupported_scripts || (res.warnings?.length ?? 0) > 0) {
        toast.warning(
          l(
            '已导入配置，自动化脚本已自动跳过',
            'Profile imported; unsupported scripts were skipped safely',
          ),
        );
      } else {
        toast.success(l('已从 Clash Verge 导入配置', 'Imported profile from Clash Verge'));
      }
      setStep(2);
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImporting(false);
    }
  };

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

  const sources = [
    { mode: 'remote', icon: Link2, label: t('wizard.mode.remote') },
    { mode: 'clash', icon: FolderInput, label: t('wizard.mode.clash') },
  ] as const;

  return (
    <Dialog.Root open={open} onOpenChange={handleDialogOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content
          ref={contentRef}
          tabIndex={-1}
          onOpenAutoFocus={(e) => {
            e.preventDefault();
            if (step === 1 && importMode === 'remote' && urlInputRef.current) {
              urlInputRef.current.focus();
            } else if (step === 1 && importMode === 'clash' && clashPathInputRef.current) {
              clashPathInputRef.current.focus();
            } else {
              contentRef.current?.focus();
            }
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
              <form
                id="wizard-import"
                noValidate
                onSubmit={(event) => {
                  event.preventDefault();
                  if (!importing) void handleImport();
                }}
                className="space-y-5"
              >
                <div className="flex gap-5 border-b border-line" role="group" aria-label={l('导入方式', 'Import source')}>
                  {sources.map(({ mode, icon: Icon, label }) => (
                    <button
                      key={mode}
                      type="button"
                      aria-pressed={mode === importMode}
                      disabled={importing}
                      onClick={() => {
                        setImportMode(mode);
                        setImportError(null);
                      }}
                      className={cn(
                        '-mb-px flex min-h-10 cursor-pointer items-center gap-2 border-b-2 pb-2 text-sm font-medium',
                        mode === importMode ? 'border-accent text-accent' : 'border-transparent text-text-2 hover:text-text',
                      )}
                    >
                      <Icon className="h-4 w-4 shrink-0" />
                      {label}
                    </button>
                  ))}
                </div>
                <div className="space-y-4">
                  {importMode === 'remote' ? (
                    <label className="block space-y-1">
                      <span className="sr-only">
                        {t('profiles.addDialog.url')}
                      </span>
                      <input
                        ref={urlInputRef}
                        type="url"
                        value={url}
                        onChange={(e) => {
                          setUrl(e.target.value);
                          if (importError) setImportError(null);
                        }}
                        autoComplete="off"
                        spellCheck={false}
                        disabled={importing}
                        placeholder={l('在此粘贴订阅链接', 'Paste your subscription URL')}
                        className="h-11 w-full rounded-lg border border-line-strong bg-sunken px-3.5 text-base text-text placeholder:text-text-3 hover:border-accent-border"
                      />
                      <span className="flex items-center gap-1.5 pt-2 text-xs text-text-3">
                        <LockKeyhole className="h-3.5 w-3.5" />
                        {l('链接在本机加密保存', 'Stored encrypted on this device')}
                      </span>
                    </label>
                  ) : (
                    <div className="space-y-2.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          type="button"
                          variant="secondary"
                          size="sm"
                          loading={detectingClash}
                          disabled={importing || !!localFile}
                          onClick={() => void handleDetectClash(false)}
                          className="h-9 px-3 text-sm"
                        >
                          <Search className="h-3.5 w-3.5" />
                          {l('重新检测 Clash Verge 目录', 'Re-detect Clash Verge')}
                        </Button>
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          disabled={importing}
                          onClick={() => fileInputRef.current?.click()}
                          className="h-9 px-3 text-sm"
                        >
                          <Upload className="h-3.5 w-3.5" />
                          {l('选择本地配置文件', 'Choose Local YAML')}
                        </Button>
                        <input
                          ref={fileInputRef}
                          type="file"
                          accept=".yaml,.yml"
                          className="hidden"
                          onChange={(event) => {
                            const file = event.currentTarget.files?.[0];
                            if (file) {
                              setLocalFile(file);
                              setImportError(null);
                            }
                            event.currentTarget.value = '';
                          }}
                        />
                      </div>

                      {localFile ? (
                        <div className="flex items-center gap-2 rounded-lg border border-line bg-sunken px-3 py-2">
                          <span className="min-w-0 flex-1 truncate text-sm" title={localFile.name}>{localFile.name}</span>
                          <Button
                            variant="ghost"
                            disabled={importing}
                            onClick={() => {
                              setLocalFile(null);
                              setImportError(null);
                            }}
                          >
                            {l('移除', 'Remove')}
                          </Button>
                        </div>
                      ) : (
                        <>
                          {clashCandidates.length > 1 && (
                            <div className="flex flex-wrap gap-1.5">
                              {clashCandidates.map((c) => (
                                <button
                                  key={c.path}
                                  type="button"
                                  onClick={() => setClashPath(c.path)}
                                  className={cn(
                                    'rounded-md px-2.5 py-1 text-xs transition-colors cursor-pointer',
                                    clashPath === c.path
                                      ? 'bg-selected text-accent'
                                      : 'bg-sunken text-text-3 hover:bg-hover hover:text-text',
                                  )}
                                >
                                  {c.label}
                                </button>
                              ))}
                            </div>
                          )}

                          <label className="block space-y-2">
                            <span className="text-sm font-medium text-text-2">
                              {l(
                                'Clash Verge 配置目录或本地配置文件路径',
                                'Clash Verge Directory or YAML File Path',
                              )}
                            </span>
                            <input
                              ref={clashPathInputRef}
                              disabled={importing}
                              type="text"
                              value={clashPath}
                              onChange={(e) => {
                                setClashPath(e.target.value);
                                if (importError) setImportError(null);
                              }}
                              placeholder={l('粘贴目录或文件路径', 'Paste a folder or file path')}
                              className="h-9 w-full rounded-lg border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
                            />
                            <span className="block text-xs text-text-faint leading-relaxed">
                              {l(
                                '将自动识别当前生效配置；若包含自动化脚本，导入时将自动跳过并提示，同时保留节点与分流规则。',
                                'Active config is detected automatically. Unsupported scripts are skipped safely while preserving nodes and rules.',
                              )}
                            </span>
                          </label>
                        </>
                      )}
                    </div>
                  )}
                  <label className="block space-y-2">
                    <span className="text-sm font-medium text-text-2">
                      {l('配置名称', 'Profile name')}
                      <span className="ml-2 text-xs font-normal text-text-3">{l('可选', 'Optional')}</span>
                    </span>
                    <input
                      type="text"
                      value={name}
                      disabled={importing}
                      onChange={(e) => setName(e.target.value)}
                      placeholder={importMode === 'remote' ? t('profiles.addDialog.namePlaceholder') : l('留空则沿用原名', 'Keep original name')}
                      className="h-10 w-full rounded-lg border border-line bg-sunken px-3.5 text-base text-text placeholder:text-text-3 hover:border-line-strong"
                    />
                  </label>
                </div>

                {importError && (
                  <div role="alert" className="break-words rounded-lg bg-err-soft px-3 py-2 text-sm text-err">
                    {importError}
                  </div>
                )}
              </form>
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
                      {l(
                        `点击「在 ${parallelPort} 并行试用」将使用空闲端口并行启动，不修改现有系统代理或 TUN。`,
                        `Click "Try in parallel on ${parallelPort}" to start on an unused port without altering existing system proxy or TUN.`,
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

          {/* Footer */}
          <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 px-6 pb-6 sm:px-8 sm:pb-7">
            <div>
              {step === 1 ? (
                <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
                  {t('wizard.skip')}
                </Button>
              ) : (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={step2Busy}
                  onClick={() => setStep(1)}
                >
                  <ArrowLeft className="h-3.5 w-3.5" />
                  {t('common.back')}
                </Button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {step === 1 && (
                <Button
                  variant="solid"
                  size="md"
                  type="submit"
                  form="wizard-import"
                  className="h-10 rounded-lg px-5 text-sm"
                  loading={importing}
                >
                  {t('wizard.next')}
                  <ArrowRight className="h-3.5 w-3.5" />
                </Button>
              )}

              {step === 2 && hasConflict && (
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
                    {l(`在 ${parallelPort} 并行试用`, `Try on ${parallelPort}`)}
                  </Button>
                </>
              )}

              {step === 2 && !hasConflict && (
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
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
