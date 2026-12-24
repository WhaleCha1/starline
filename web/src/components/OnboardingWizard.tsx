import { useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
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
  onPortConflict,
}: OnboardingWizardProps) {
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const contentRef = useRef<HTMLDivElement>(null);
  const urlInputRef = useRef<HTMLInputElement>(null);
  const clashPathInputRef = useRef<HTMLInputElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // Step 1: Import
  const [importMode, setImportMode] = useState<ImportMode>('remote');
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [clashPath, setClashPath] = useState('');
  const [detectingClash, setDetectingClash] = useState(false);
  const [clashCandidates, setClashCandidates] = useState<ClashCandidate[]>([]);
  const [allowSkipScripts, setAllowSkipScripts] = useState(true);
  const [importing, setImporting] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);
  const [createdProfile, setCreatedProfile] = useState<ProfileItem | null>(null);
  const [importWarnings, setImportWarnings] = useState<string[]>([]);

  // Step 2: Check & Preset
  const [preset, setPreset] = useState<OverridePreset>('long_conn');
  const [applyingPreset, setApplyingPreset] = useState(false);
  const [probePending, setProbePending] = useState(false);
  const [probeResult, setProbeResult] = useState<QuickProbeResponse | null>(null);
  const [probeError, setProbeError] = useState<string | null>(null);

  // Step 3: SysProxy / Coexistence parallel trial
  const [enablingProxy, setEnablingProxy] = useState(false);
  const [proxyError, setProxyError] = useState<string | null>(null);
  const [coexistence, setCoexistence] = useState<CoexistenceStatusResponse | null>(null);
  const [coexistenceLoading, setCoexistenceLoading] = useState(false);
  const [parallelStarting, setParallelStarting] = useState(false);
  const [kernelAutoStarted, setKernelAutoStarted] = useState(false);

  useEffect(() => {
    if (open) {
      setImportError(null);
      setProbeError(null);
      setProxyError(null);
      setKernelAutoStarted(false);
    }
  }, [open]);

  useEffect(() => {
    if (!open || (step !== 2 && step !== 3)) return;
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
        if (!silent) toast.success(`已定位 ${list[0].label}`);
      } else if (!silent) {
        setImportError('未在默认目录找到 Clash Verge，可点击「选择本地 YAML 文件」直接导入配置文件');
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

  const handlePickLocalYAML = async (file: File | null) => {
    if (!file) return;
    setImportError(null);
    setImportWarnings([]);
    setImporting(true);
    try {
      const text = await file.text();
      if (!text.trim()) {
        setImportError('所选 YAML 文件内容为空');
        return;
      }
      const derivedName = name.trim() || file.name.replace(/\.(yaml|yml)$/i, '') || '本地配置';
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
        if (!conflictPort) {
          setImportWarnings((prev) => [
            ...prev,
            actErr instanceof Error ? actErr.message : String(actErr),
          ]);
        }
      }
      toast.success(`已导入本地配置：${derivedName}`);
      setStep(2);
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImporting(false);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleImport = async () => {
    setImportError(null);
    setImportWarnings([]);
    if (importMode === 'remote') {
      const trimmedUrl = url.trim();
      if (!trimmedUrl) {
        setImportError('请输入订阅链接（支持 http:// 或 https://）');
        return;
      }
      if (!/^https?:\/\//i.test(trimmedUrl)) {
        setImportError('订阅链接须以 http:// 或 https:// 开头');
        return;
      }
      setImporting(true);
      try {
        const created = await api.createProfile({
          name: name.trim() || '我的订阅',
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
          if (!conflictPort) {
            setImportWarnings((prev) => [
              ...prev,
              actErr instanceof Error ? actErr.message : String(actErr),
            ]);
          }
        }
        toast.success('订阅已导入并设为当前配置');
        setStep(2);
      } catch (err) {
        setImportError(err instanceof Error ? err.message : String(err));
      } finally {
        setImporting(false);
      }
      return;
    }

    const trimmedPath = clashPath.trim();
    if (!trimmedPath) {
      setImportError('请填写 Clash Verge 配置目录或 YAML 文件完整路径');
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
        toast.warning('已导入配置（部分 JS 脚本已安全拦截）');
      } else {
        toast.success('已从 Clash Verge 导入配置');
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

  const handleApplyPresetAndNext = async () => {
    if (!createdProfile) {
      setStep(3);
      return;
    }
    setApplyingPreset(true);
    setProxyError(null);
    try {
      let detected = coexistence;
      if (!detected) {
        try {
          detected = await api.coexistenceStatus();
          setCoexistence(detected);
        } catch {
          // Proceed with exclusive default if coexistence probe is unavailable
        }
      }
      const isConflict = Boolean(detected?.conflict_detected);
      const res = await api.updateProfileOverrides(createdProfile.id, {
        preset,
        patch: {},
        apply: !isConflict,
      });
      if (res.reload_error) {
        toast.warning(`预设已保存，但重载提示：${res.reload_error}`);
      } else {
        toast.success(
          preset === 'long_conn' ? '已启用「长连接稳定」优化预设' : '已启用「均衡」预设',
        );
      }
      if (!isConflict) {
        try {
          await api.kernelStart();
          setKernelAutoStarted(true);
        } catch (startErr) {
          if (extractPortInUse(startErr)) {
            try {
              const latest = await api.coexistenceStatus();
              setCoexistence(latest);
            } catch {
              // Ignore probe failure
            }
          }
        }
      }
      setStep(3);
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        try {
          const latest = await api.coexistenceStatus();
          setCoexistence(latest);
        } catch {
          // Keep existing snapshot
        }
        setStep(3);
        return;
      }
      toast.error(`应用预设失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setApplyingPreset(false);
    }
  };

  const handleStartParallelTrial = async () => {
    const port = coexistence?.suggested_parallel_port;
    if (!port) return;
    setParallelStarting(true);
    setProxyError(null);
    try {
      await api.kernelSwitchPort(port);
      if (createdProfile?.id) {
        await api.activateProfile(createdProfile.id);
      }
      await api.kernelStart();
      toast.success(
        `已在独立端口 ${port} 并行启动（智能避让，未改动现有系统代理；旧客户端退出后可一键切回）`,
      );
      onCompleted();
      onOpenChange(false);
    } catch (err) {
      setProxyError(err instanceof Error ? err.message : String(err));
    } finally {
      setParallelStarting(false);
    }
  };

  const handleFinish = async (enableSysProxy: boolean) => {
    if (!enableSysProxy) {
      onCompleted();
      onOpenChange(false);
      return;
    }
    setEnablingProxy(true);
    setProxyError(null);
    try {
      await api.setSysProxy({ action: 'enable' });
      toast.success('系统代理已开启，Starline 已就绪');
      onCompleted();
      onOpenChange(false);
    } catch (err) {
      setProxyError(err instanceof Error ? err.message : String(err));
    } finally {
      setEnablingProxy(false);
    }
  };

  const hasConflict = Boolean(coexistence?.conflict_detected);
  const parallelPort = coexistence?.suggested_parallel_port ?? 0;
  // Keep optional prop referenced without altering external caller contract
  void onPortConflict;

  const steps = [
    { num: 1, label: '导入订阅' },
    { num: 2, label: '体检与预设' },
    { num: 3, label: '开启代理' },
  ] as const;

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop backdrop-blur-[3px]" />
        <Dialog.Content
          ref={contentRef}
          tabIndex={-1}
          aria-describedby={undefined}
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
          className="fixed left-1/2 top-1/2 z-modal w-[calc(100vw-24px)] max-w-[580px] -translate-x-1/2 -translate-y-1/2 overflow-hidden rounded-xl border border-line-strong bg-overlay shadow-overlay focus:outline-none"
        >
          {/* Header with subtle orbital wash */}
          <div className="starline-hero-card border-b border-line-subtle px-5 py-4">
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-center gap-3 min-w-0">
                <span className="inline-flex h-9 w-9 items-center justify-center rounded-xl border border-accent-border bg-accent-soft text-accent shrink-0">
                  <StarlineMark className="h-6 w-6" />
                </span>
                <div className="min-w-0">
                  <Dialog.Title className="text-base font-semibold text-text cjk-label">
                    欢迎使用 Starline
                  </Dialog.Title>
                  <p className="text-xs text-text-3">
                    3 步完成配置导入、稳定性优化与系统代理接管
                  </p>
                </div>
              </div>
              <Dialog.Close asChild>
                <Button variant="ghost" size="xs" aria-label="关闭向导" className="h-7 w-7 px-0">
                  <X className="h-4 w-4" />
                </Button>
              </Dialog.Close>
            </div>

            {/* Stepper */}
            <div className="mt-4 flex items-center gap-2">
              {steps.map((s, idx) => {
                const done = step > s.num;
                const active = step === s.num;
                return (
                  <div key={s.num} className="flex items-center gap-2 flex-1 min-w-0">
                    <div
                      className={cn(
                        'inline-flex h-6 w-6 items-center justify-center rounded-full border text-micro font-mono font-semibold shrink-0 transition-colors',
                        done && 'border-ok-border bg-ok-soft text-ok',
                        active && 'border-accent-border bg-accent-soft text-accent',
                        !done && !active && 'border-line bg-sunken text-text-faint',
                      )}
                    >
                      {done ? <CheckCircle2 className="h-3.5 w-3.5" /> : s.num}
                    </div>
                    <span
                      className={cn(
                        'text-xs whitespace-nowrap',
                        active ? 'font-medium text-text' : 'text-text-3',
                      )}
                    >
                      {s.label}
                    </span>
                    {idx < steps.length - 1 && (
                      <div className="h-px flex-1 bg-line-subtle min-w-3" aria-hidden="true" />
                    )}
                  </div>
                );
              })}
            </div>
          </div>

          {/* Body */}
          <div className="px-5 py-5 space-y-4">
            {step === 1 && (
              <div className="space-y-4">
                <div className="grid grid-cols-2 gap-2.5">
                  <button
                    type="button"
                    onClick={() => {
                      setImportMode('remote');
                      setImportError(null);
                    }}
                    className={cn(
                      'flex items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors cursor-pointer',
                      importMode === 'remote'
                        ? 'border-accent-border bg-selected text-text'
                        : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                    )}
                  >
                    <Link2 className="h-4 w-4 text-accent shrink-0" />
                    <div className="min-w-0">
                      <div className="text-xs font-medium">粘贴订阅链接</div>
                      <div className="text-micro text-text-3">远程 YAML 自动加密存储</div>
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setImportMode('clash');
                      setImportError(null);
                    }}
                    className={cn(
                      'flex items-center gap-2.5 rounded-lg border px-3 py-2.5 text-left transition-colors cursor-pointer',
                      importMode === 'clash'
                        ? 'border-accent-border bg-selected text-text'
                        : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                    )}
                  >
                    <FolderInput className="h-4 w-4 text-accent shrink-0" />
                    <div className="min-w-0">
                      <div className="text-xs font-medium">从 Clash Verge 导入</div>
                      <div className="text-micro text-text-3">一键定位本机配置或选 YAML</div>
                    </div>
                  </button>
                </div>

                <div className="space-y-3">
                  <label className="block space-y-1">
                    <span className="text-xs font-medium text-text-2">配置名称（可选）</span>
                    <input
                      type="text"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      placeholder={importMode === 'remote' ? '例如：主力订阅' : '留空则沿用原名'}
                      className="h-9 w-full rounded-lg border border-line bg-sunken px-3 text-xs text-text placeholder:text-text-faint hover:border-line-strong"
                    />
                  </label>

                  {importMode === 'remote' ? (
                    <label className="block space-y-1">
                      <span className="text-xs font-medium text-text-2">订阅链接</span>
                      <input
                        ref={urlInputRef}
                        type="url"
                        value={url}
                        onChange={(e) => {
                          setUrl(e.target.value);
                          if (importError) setImportError(null);
                        }}
                        placeholder="https://example.com/subscribe?..."
                        className="h-9 w-full rounded-lg border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
                      />
                    </label>
                  ) : (
                    <div className="space-y-2.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          disabled={detectingClash || importing}
                          onClick={() => void handleDetectClash(false)}
                        >
                          {detectingClash ? (
                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <Search className="h-3.5 w-3.5" />
                          )}
                          重新检测 Clash Verge 目录
                        </Button>
                        <Button
                          type="button"
                          variant="secondary"
                          size="xs"
                          disabled={importing}
                          onClick={() => fileInputRef.current?.click()}
                        >
                          <Upload className="h-3.5 w-3.5" />
                          选择本地 YAML 文件
                        </Button>
                        <input
                          ref={fileInputRef}
                          type="file"
                          accept=".yaml,.yml"
                          className="hidden"
                          onChange={(e) => void handlePickLocalYAML(e.target.files?.[0] ?? null)}
                        />
                      </div>

                      {clashCandidates.length > 1 && (
                        <div className="flex flex-wrap gap-1.5">
                          {clashCandidates.map((c) => (
                            <button
                              key={c.path}
                              type="button"
                              onClick={() => setClashPath(c.path)}
                              className={cn(
                                'rounded-md border px-2 py-1 text-micro transition-colors cursor-pointer',
                                clashPath === c.path
                                  ? 'border-accent-border bg-selected text-text'
                                  : 'border-line bg-sunken text-text-3 hover:border-line-strong',
                              )}
                            >
                              {c.label}
                            </button>
                          ))}
                        </div>
                      )}

                      <label className="block space-y-1">
                        <span className="text-xs font-medium text-text-2">
                          Clash Verge 配置目录或 YAML 文件路径
                        </span>
                        <input
                          ref={clashPathInputRef}
                          type="text"
                          value={clashPath}
                          onChange={(e) => {
                            setClashPath(e.target.value);
                            if (importError) setImportError(null);
                          }}
                          placeholder="点击上方按钮自动填入，或粘贴目录 / YAML 路径"
                          className="h-9 w-full rounded-lg border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
                        />
                        <span className="block text-micro text-text-faint">
                          将自动识别当前生效订阅，跳过应用自身设置文件；也可直接选择任意本地 YAML 导入。
                        </span>
                      </label>

                      <label className="flex items-start gap-2 rounded-lg border border-line-subtle bg-sunken/70 px-3 py-2 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={allowSkipScripts}
                          onChange={(e) => setAllowSkipScripts(e.target.checked)}
                          className="mt-0.5 accent-accent"
                        />
                        <span className="text-micro text-text-2 leading-relaxed">
                          同意读取上述目录配置；若原配置包含 JS 脚本覆写，自动跳过脚本并保留节点与分流规则（可在下一步改用内置预设）
                        </span>
                      </label>
                    </div>
                  )}
                </div>

                {importError && (
                  <div className="rounded-lg border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                    {importError}
                  </div>
                )}
              </div>
            )}

            {step === 2 && (
              <div className="space-y-4">
                {importWarnings.length > 0 && (
                  <div className="flex items-start gap-2 rounded-lg border border-warn-border bg-warn-soft px-3 py-2.5 text-xs text-warn">
                    <AlertTriangle className="h-4 w-4 shrink-0 mt-0.5" />
                    <div className="space-y-1 min-w-0">
                      <div className="font-medium">导入时已安全拦截部分不支持的内容</div>
                      <ul className="list-disc pl-4 space-y-0.5 text-micro">
                        {importWarnings.map((w, i) => (
                          <li key={i}>{w}</li>
                        ))}
                      </ul>
                    </div>
                  </div>
                )}

                <div className="space-y-2">
                  <div className="text-xs font-medium text-text-2">选择推荐优化预设</div>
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
                        <span className="text-xs font-semibold text-text">长连接稳定</span>
                        <Badge tone="accent" size="xs">推荐</Badge>
                      </div>
                      <p className="text-micro text-text-3 leading-relaxed">
                        启用保活心跳、统一测速、关键前置防休眠，减少对话/流式连接意外断连。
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
                        <span className="text-xs font-semibold text-text">均衡日常</span>
                        <Badge tone="neutral" size="xs">轻量</Badge>
                      </div>
                      <p className="text-micro text-text-3 leading-relaxed">
                        并发握手与基础保活，适合日常浏览、下载与多终端办公场景。
                      </p>
                    </button>
                  </div>
                </div>

                <div className="rounded-lg border border-line-subtle bg-sunken p-3 space-y-2.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="text-xs font-medium text-text flex items-center gap-1.5">
                      <Sparkles className="h-3.5 w-3.5 text-accent" />
                      连通性快速体检（可选）
                    </div>
                    <Button
                      variant="secondary"
                      size="xs"
                      disabled={probePending}
                      onClick={() => void handleRunProbe()}
                    >
                      {probePending && <Loader2 className="h-3 w-3 animate-spin" />}
                      {probePending ? '体检中…' : '立即检测'}
                    </Button>
                  </div>
                  {probeError && (
                    <p className="text-micro text-err">{probeError}</p>
                  )}
                  {probeResult && (
                    <div className="flex flex-wrap gap-1.5">
                      {probeResult.results.map((r) => (
                        <Badge key={r.preset} tone={r.ok ? 'ok' : 'err'} size="xs" mono>
                          {r.label} {r.ok ? formatDelay(r.latency_ms) : '不可达'}
                        </Badge>
                      ))}
                    </div>
                  )}
                  {!probeResult && !probeError && (
                    <p className="text-micro text-text-faint">
                      可在导入后直接检测常用目标连通性，也可跳过稍后在首页执行。
                    </p>
                  )}
                </div>

                {hasConflict && (
                  <div className="flex items-start gap-2 rounded-lg border border-warn-border bg-warn-soft/50 px-3 py-2 text-xs text-text-2">
                    <ShieldAlert className="h-4 w-4 text-warn shrink-0 mt-0.5" />
                    <div className="min-w-0 space-y-0.5">
                      <div className="font-medium text-text">检测到外部代理正在运行</div>
                      <p className="text-micro text-text-3 leading-relaxed">
                        {coexistence?.summary} 默认已启用「智能避让」，下一步可在独立端口
                        {parallelPort > 0 ? ` ${parallelPort} ` : ''}并行运行，不撞端口也不影响现有客户端。
                      </p>
                    </div>
                  </div>
                )}
              </div>
            )}

            {step === 3 && (
              <div className="space-y-4 py-1">
                {coexistenceLoading && !coexistence ? (
                  <div className="flex items-center justify-center gap-2 rounded-xl border border-line-subtle bg-sunken px-4 py-8 text-xs text-text-3">
                    <Loader2 className="h-4 w-4 animate-spin" />
                    正在检测本地端口与代理环境…
                  </div>
                ) : hasConflict ? (
                  <div className="space-y-3 rounded-xl border border-warn-border bg-warn-soft/45 p-4">
                    <div className="flex items-start gap-3">
                      <ShieldAlert className="h-5 w-5 text-warn shrink-0 mt-0.5" />
                      <div className="space-y-1.5 min-w-0 flex-1">
                        <div className="text-sm font-semibold text-text">
                          检测到其他代理客户端正在运行
                        </div>
                        <p className="text-xs text-text-2 leading-relaxed">
                          {coexistence?.summary}
                        </p>
                        <div className="flex flex-wrap gap-1.5 pt-0.5">
                          {coexistence?.port_in_use && (
                            <Badge tone="warn" mono size="xs">
                              端口 {coexistence.default_port} 已占用
                            </Badge>
                          )}
                          {coexistence?.external_sysproxy && (
                            <Badge tone="warn" size="xs">
                              外部系统代理
                            </Badge>
                          )}
                          {coexistence?.external_kernels && coexistence.external_kernels.length > 0 && (
                            <Badge tone="neutral" mono size="xs">
                              {coexistence.external_kernels.join(', ')}
                            </Badge>
                          )}
                          {coexistence?.has_wintun_adapter && (
                            <Badge tone="warn" size="xs">
                              检测到 TUN 网卡
                            </Badge>
                          )}
                        </div>
                      </div>
                    </div>

                    <div className="rounded-lg border border-line-subtle bg-raised/75 px-3 py-2.5 text-micro text-text-2 leading-relaxed">
                      在「智能避让」策略下，点击「独立端口并行试用」会在空闲端口{' '}
                      <span className="font-mono font-semibold text-accent tabular-nums">
                        {parallelPort}
                      </span>{' '}
                      并行启动内核，<strong>不会修改现有系统代理或 TUN</strong>，不影响当前运行的客户端；待旧客户端退出后，可在首页或设置页一键切回首选端口{' '}
                      <span className="font-mono font-medium text-text tabular-nums">
                        {coexistence?.default_port ?? 7897}
                      </span>。
                    </div>
                  </div>
                ) : (
                  <div className="flex items-start gap-3.5 rounded-xl border border-ok-border bg-ok-soft/60 p-4">
                    <ShieldCheck className="h-5 w-5 text-ok shrink-0 mt-0.5" />
                    <div className="space-y-1 min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold text-text">配置已准备就绪</span>
                        {kernelAutoStarted && (
                          <Badge tone="ok" size="xs" dot>
                            内核已启动
                          </Badge>
                        )}
                      </div>
                      <p className="text-xs text-text-2 leading-relaxed">
                        开启系统代理后，浏览器和常用桌面应用将自动经由 Starline 分流。若程序异常退出，下次启动会自动检测并协助恢复原始网络设置。
                      </p>
                    </div>
                  </div>
                )}

                {createdProfile && (
                  <div className="flex items-center justify-between gap-2 rounded-lg border border-line-subtle bg-sunken px-3 py-2.5 text-xs">
                    <span className="text-text-3">当前配置</span>
                    <span className="font-medium text-text cjk-truncate">{createdProfile.name}</span>
                  </div>
                )}

                {proxyError && (
                  <div className="rounded-lg border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                    {hasConflict ? `并行试用启动失败：${proxyError}` : `开启系统代理失败：${proxyError}`}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Footer */}
          <div className="flex items-center justify-between gap-2 border-t border-line-subtle bg-sunken/70 px-5 py-3">
            <div>
              {step === 1 ? (
                <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)}>
                  稍后再说
                </Button>
              ) : (
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={parallelStarting || enablingProxy}
                  onClick={() => setStep(step === 3 ? 2 : 1)}
                >
                  <ArrowLeft className="h-3.5 w-3.5" />
                  上一步
                </Button>
              )}
            </div>

            <div className="flex items-center gap-2">
              {step === 1 && (
                <Button
                  variant="primary"
                  size="sm"
                  disabled={importing || (importMode === 'clash' && !allowSkipScripts)}
                  onClick={() => void handleImport()}
                >
                  {importing && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  {importing ? '导入中…' : '导入并继续'}
                  {!importing && <ArrowRight className="h-3.5 w-3.5" />}
                </Button>
              )}

              {step === 2 && (
                <Button
                  variant="primary"
                  size="sm"
                  disabled={applyingPreset}
                  onClick={() => void handleApplyPresetAndNext()}
                >
                  {applyingPreset && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  应用预设并继续
                  {!applyingPreset && <ArrowRight className="h-3.5 w-3.5" />}
                </Button>
              )}

              {step === 3 && hasConflict && (
                <>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={parallelStarting}
                    onClick={() => void handleFinish(false)}
                  >
                    暂不启动，等退出旧客户端后再接管
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={parallelStarting || parallelPort <= 0}
                    onClick={() => void handleStartParallelTrial()}
                  >
                    {parallelStarting ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    ) : (
                      <Sparkles className="h-3.5 w-3.5" />
                    )}
                    独立端口并行试用（推荐，用 {parallelPort}）
                  </Button>
                </>
              )}

              {step === 3 && !hasConflict && (
                <>
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={enablingProxy || (coexistenceLoading && !coexistence)}
                    onClick={() => void handleFinish(false)}
                  >
                    暂不开启
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={enablingProxy || (coexistenceLoading && !coexistence)}
                    onClick={() => void handleFinish(true)}
                  >
                    {enablingProxy ? (
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                    ) : (
                      <Globe className="h-3.5 w-3.5" />
                    )}
                    开启系统代理并完成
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
