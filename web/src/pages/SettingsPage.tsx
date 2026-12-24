import { useCallback, useEffect, useMemo, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import {
  BookOpen,
  ChevronDown,
  ChevronRight,
  Cpu,
  Database,
  Download,
  ExternalLink,
  Globe,
  HardDrive,
  Loader2,
  Monitor,
  Moon,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Save,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Square,
  Sun,
  Trash2,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../api';
import type {
  AssetStatusItem,
  DetectionConfig,
  DetectionPreset,
  DetectionSettingsResponse,
  KernelStatusResponse,
  LogLevel,
  RuntimeConfigResponse,
  SysProxyStatusResponse,
} from '../types';
import type { DensityMode, ThemeMode } from '../lib/preferences';
import { cn, formatBytes } from '../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../components/ui';
import { ProxyEnvCopy } from '../components/ProxyEnvCopy';
import { GuidePage } from './GuidePage';

export interface SettingsPageProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
  kernelStatus: KernelStatusResponse | null;
  sysProxy: SysProxyStatusResponse | null;
  zashboardUrl?: string;
  onRefreshGlobal: () => void;
  onOpenWizard: () => void;
  onPortConflict: (port: number) => void;
}

const LOG_LEVEL_OPTIONS: Array<{ value: LogLevel; label: string }> = [
  { value: 'debug', label: 'debug' },
  { value: 'info', label: 'info' },
  { value: 'warn', label: 'warn' },
  { value: 'error', label: 'error' },
];

const DETECTION_PRESETS: Record<'standard' | 'long_conn', DetectionConfig> = {
  standard: {
    preset: 'standard',
    anomaly_windows_s: [60],
    recycle_windows_s: [90, 120, 180],
    window_tolerance_s: 5,
    min_idle_ms: 40000,
    min_idle_long_ms: 45000,
    correlation_window_s: 5,
    delay_ok_ms: 300,
    delay_warn_ms: 600,
    long_conn_min_s: 60,
  },
  long_conn: {
    preset: 'long_conn',
    anomaly_windows_s: [60, 90, 120],
    recycle_windows_s: [180],
    window_tolerance_s: 5,
    min_idle_ms: 40000,
    min_idle_long_ms: 45000,
    correlation_window_s: 10,
    delay_ok_ms: 250,
    delay_warn_ms: 500,
    long_conn_min_s: 60,
  },
};

function sameNumList(a: number[], b: number[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function sameDetectionConfig(a: DetectionConfig, b: DetectionConfig): boolean {
  return (
    a.preset === b.preset &&
    sameNumList(a.anomaly_windows_s, b.anomaly_windows_s) &&
    sameNumList(a.recycle_windows_s, b.recycle_windows_s) &&
    a.window_tolerance_s === b.window_tolerance_s &&
    a.min_idle_ms === b.min_idle_ms &&
    a.min_idle_long_ms === b.min_idle_long_ms &&
    a.correlation_window_s === b.correlation_window_s &&
    a.delay_ok_ms === b.delay_ok_ms &&
    a.delay_warn_ms === b.delay_warn_ms &&
    a.long_conn_min_s === b.long_conn_min_s
  );
}

function cloneConfig(cfg: DetectionConfig): DetectionConfig {
  return {
    ...cfg,
    anomaly_windows_s: [...(cfg.anomaly_windows_s ?? [])],
    recycle_windows_s: [...(cfg.recycle_windows_s ?? [])],
  };
}

function WindowTagInput({
  id,
  values,
  onChange,
  disabled,
  placeholder,
}: {
  id: string;
  values: number[];
  onChange: (next: number[]) => void;
  disabled?: boolean;
  placeholder: string;
}) {
  const [input, setInput] = useState('');
  const [err, setErr] = useState<string | null>(null);

  const handleAdd = () => {
    const raw = input.trim();
    if (!raw) return;
    const num = Number(raw);
    if (!Number.isInteger(num) || num < 10 || num > 3600) {
      setErr('请输入 10–3600 之间的整数秒');
      return;
    }
    if (values.includes(num)) {
      setErr('该窗口已存在');
      return;
    }
    if (values.length >= 10) {
      setErr('最多支持 10 个窗口');
      return;
    }
    setErr(null);
    setInput('');
    onChange([...values, num].sort((a, b) => a - b));
  };

  return (
    <div className="space-y-1.5">
      <div className="flex flex-wrap items-center gap-1.5">
        {values.length === 0 ? (
          <span className="text-micro text-text-faint">未设置窗口</span>
        ) : (
          values.map((v) => (
            <Badge key={v} tone="neutral" mono size="sm" className="gap-1 pr-1">
              <span>{v}s</span>
              <button
                type="button"
                disabled={disabled}
                aria-label={`移除 ${v} 秒`}
                onClick={() => onChange(values.filter((item) => item !== v))}
                className="rounded-sm p-0.5 text-text-faint hover:text-err cursor-pointer disabled:opacity-40"
              >
                <X className="h-3 w-3" />
              </button>
            </Badge>
          ))
        )}
      </div>
      <div className="flex items-center gap-1.5">
        <input
          id={id}
          type="number"
          min={10}
          max={3600}
          step={1}
          disabled={disabled || values.length >= 10}
          value={input}
          onChange={(e) => {
            setInput(e.target.value);
            if (err) setErr(null);
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              handleAdd();
            }
          }}
          placeholder={placeholder}
          className="h-8 w-36 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint disabled:opacity-50"
        />
        <Button
          variant="secondary"
          size="sm"
          disabled={disabled || !input.trim() || values.length >= 10}
          onClick={handleAdd}
        >
          <Plus className="h-3.5 w-3.5" />
          添加
        </Button>
      </div>
      {err && <p className="text-micro text-err">{err}</p>}
    </div>
  );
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

export function SettingsPage({
  theme,
  density,
  onThemeChange,
  onDensityChange,
  kernelStatus,
  sysProxy,
  zashboardUrl = 'https://board.zash.run.place/',
  onRefreshGlobal,
  onOpenWizard,
  onPortConflict,
}: SettingsPageProps) {
  const [runtime, setRuntime] = useState<RuntimeConfigResponse | null>(null);
  const [logLevel, setLogLevel] = useState<LogLevel>('info');
  const [syncMihomo, setSyncMihomo] = useState(false);
  const [savingLevel, setSavingLevel] = useState(false);

  // Kernel & Assets & Export
  const [kernelBusy, setKernelBusy] = useState<string | null>(null);
  const [portInput, setPortInput] = useState('');
  const [portConfirmOpen, setPortConfirmOpen] = useState(false);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [rollbackPending, setRollbackPending] = useState(false);
  const [rollbackError, setRollbackError] = useState<string | null>(null);
  const [exportingDiag, setExportingDiag] = useState(false);

  const [assets, setAssets] = useState<AssetStatusItem[]>([]);
  const [assetsDir, setAssetsDir] = useState('');
  const [assetsSyncing, setAssetsSyncing] = useState(false);

  // Cleanup
  const [cleanupOpen, setCleanupOpen] = useState(false);
  const [cleanupPending, setCleanupPending] = useState(false);
  const [cleanupError, setCleanupError] = useState<string | null>(null);

  // Detection Settings
  const [detection, setDetection] = useState<DetectionSettingsResponse | null>(null);
  const [detectionDraft, setDetectionDraft] = useState<DetectionConfig | null>(null);
  const [detectionExpanded, setDetectionExpanded] = useState(false);
  const [detectionSaving, setDetectionSaving] = useState(false);
  const [detectionError, setDetectionError] = useState<string | null>(null);
  const [resetOpen, setResetOpen] = useState(false);
  const [resetPending, setResetPending] = useState(false);
  const [resetError, setResetError] = useState<string | null>(null);

  // Embedded guide disclosure
  const [guideOpen, setGuideOpen] = useState(false);

  const loadRuntime = useCallback(async () => {
    try {
      const res = await api.runtimeConfig();
      setRuntime(res);
      if (res.log_level) setLogLevel(res.log_level);
    } catch {
      // keep fallback
    }
  }, []);

  const loadAssets = useCallback(async () => {
    try {
      const res = await api.assetsStatus();
      setAssets(res.assets ?? []);
      setAssetsDir(res.dir || res.core_dir || '');
    } catch {
      // ignore when offline
    }
  }, []);

  const loadDetection = useCallback(async () => {
    try {
      const res = await api.detectionSettings();
      setDetection(res);
      setDetectionDraft(cloneConfig(res.effective));
      setDetectionExpanded(res.preset === 'custom');
      setDetectionError(null);
    } catch {
      // offline
    }
  }, []);

  useEffect(() => {
    void loadRuntime();
    void loadAssets();
    void loadDetection();
  }, [loadRuntime, loadAssets, loadDetection]);

  useEffect(() => {
    if (typeof kernelStatus?.mixed_port === 'number' && kernelStatus.mixed_port > 0 && !portInput) {
      setPortInput(String(kernelStatus.mixed_port));
    }
  }, [kernelStatus?.mixed_port, portInput]);

  useEffect(() => {
    if (window.location.hash === '#guide') {
      setGuideOpen(true);
    }
  }, []);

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

  const handleSyncAssets = async () => {
    setAssetsSyncing(true);
    try {
      const res = await api.syncAssets();
      setAssets(res.assets ?? []);
      toast.success('Geo 规则资产已同步更新');
    } catch (err) {
      toast.error(`同步 Geo 资产失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setAssetsSyncing(false);
    }
  };

  const handleExportDiag = async () => {
    setExportingDiag(true);
    try {
      const { blob, filename } = await api.exportDiagBundle();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      toast.success(`已导出脱敏诊断包：${filename}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err), { duration: Infinity });
    } finally {
      setExportingDiag(false);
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

  const detectionDirty = useMemo(() => {
    if (!detection || !detectionDraft) return false;
    return !sameDetectionConfig(detectionDraft, detection.effective);
  }, [detection, detectionDraft]);

  const detectionValidationError = useMemo(() => {
    if (!detectionDraft) return null;
    if (detectionDraft.anomaly_windows_s.length > 10 || detectionDraft.recycle_windows_s.length > 10) {
      return '每个窗口列表最多支持 10 项';
    }
    if (
      !Number.isInteger(detectionDraft.correlation_window_s) ||
      detectionDraft.correlation_window_s < 0 ||
      detectionDraft.correlation_window_s > 60
    ) {
      return '报错关联窗需为 0–60 秒之间的整数';
    }
    if (
      !Number.isFinite(detectionDraft.delay_ok_ms) ||
      !Number.isFinite(detectionDraft.delay_warn_ms) ||
      detectionDraft.delay_ok_ms <= 0 ||
      detectionDraft.delay_ok_ms >= detectionDraft.delay_warn_ms
    ) {
      return '延迟良好阈值须大于 0 且小于偏高阈值';
    }
    return null;
  }, [detectionDraft]);

  const handlePresetChange = (next: DetectionPreset) => {
    if (!detectionDraft) return;
    if (next === 'standard' || next === 'long_conn') {
      setDetectionDraft(cloneConfig(DETECTION_PRESETS[next]));
      setDetectionExpanded(false);
    } else {
      setDetectionDraft({ ...cloneConfig(detectionDraft), preset: 'custom' });
      setDetectionExpanded(true);
    }
    setDetectionError(null);
  };

  const patchDetectionField = <K extends keyof DetectionConfig>(
    key: K,
    value: DetectionConfig[K],
  ) => {
    setDetectionDraft((prev) => {
      if (!prev) return prev;
      return { ...prev, preset: 'custom', [key]: value };
    });
    setDetectionError(null);
  };

  const handleSaveDetection = async () => {
    if (!detectionDraft || detectionValidationError) return;
    setDetectionSaving(true);
    setDetectionError(null);
    try {
      const payload =
        detectionDraft.preset === 'standard' || detectionDraft.preset === 'long_conn'
          ? { preset: detectionDraft.preset }
          : {
              preset: 'custom' as const,
              anomaly_windows_s: detectionDraft.anomaly_windows_s,
              recycle_windows_s: detectionDraft.recycle_windows_s,
              window_tolerance_s: detectionDraft.window_tolerance_s,
              min_idle_ms: detectionDraft.min_idle_ms,
              min_idle_long_ms: detectionDraft.min_idle_long_ms,
              correlation_window_s: detectionDraft.correlation_window_s,
              delay_ok_ms: detectionDraft.delay_ok_ms,
              delay_warn_ms: detectionDraft.delay_warn_ms,
              long_conn_min_s: detectionDraft.long_conn_min_s,
            };
      const res = await api.updateDetectionSettings(payload);
      setDetection(res);
      setDetectionDraft(cloneConfig(res.effective));
      setDetectionExpanded(res.preset === 'custom');
      toast.success('检测与阈值偏好已保存并立即生效');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setDetectionError(msg);
      toast.error(`保存检测设置失败：${msg}`, { duration: Infinity });
    } finally {
      setDetectionSaving(false);
    }
  };

  const handleResetDetection = async () => {
    setResetPending(true);
    setResetError(null);
    try {
      const res = await api.resetDetectionSettings();
      setDetection(res);
      setDetectionDraft(cloneConfig(res.effective));
      setDetectionExpanded(res.preset === 'custom');
      setResetOpen(false);
      toast.success('已恢复默认检测阈值');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setResetError(msg);
      toast.error(`恢复默认失败：${msg}`, { duration: Infinity });
    } finally {
      setResetPending(false);
    }
  };

  const handleCleanup = async () => {
    setCleanupPending(true);
    setCleanupError(null);
    try {
      const res = await api.cleanupSystem();
      const totalDeleted = typeof res.total_deleted === 'number' ? res.total_deleted : 0;
      toast.success(`已完成过期数据清理（删除 ${totalDeleted} 条记录）`);
      setCleanupOpen(false);
      await loadRuntime();
    } catch (err) {
      setCleanupError(err instanceof Error ? err.message : String(err));
    } finally {
      setCleanupPending(false);
    }
  };

  const handleLogLevelChange = async (next: LogLevel) => {
    const prev = logLevel;
    setLogLevel(next);
    setSavingLevel(true);
    try {
      const res = await api.setLogLevel({ level: next, sync_mihomo: syncMihomo });
      setLogLevel(res.level);
      toast.success(`日志级别已更新为 ${res.level}`);
    } catch (err) {
      setLogLevel(prev);
      toast.error(`修改日志级别失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setSavingLevel(false);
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
    <div className="space-y-4 max-w-[920px] min-w-0">
      {/* 1. Kernel Lifecycle, Port & Rollback */}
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

        {/* Mixed Port Switch */}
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

        {/* SysProxy Recovery Row */}
        {sysProxy?.dirty && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft px-3.5 py-2.5 text-xs text-warn">
            <span>检测到异常退出残留的系统代理标记，可一键还原。</span>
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

        {/* Honest P2-B TUN note */}
        <div className="rounded-lg border border-info-border bg-info-soft/45 px-3.5 py-2.5 text-xs text-text-2 leading-relaxed">
          <span className="font-semibold text-info">关于 TUN 虚拟网卡模式：</span>
          当前 P2-A 版本专注零管理员权限的「托管内核 + 系统代理」稳定运行；免 UAC 增强服务与 TUN 模式将在{' '}
          <span className="font-mono">P2-B</span> 桌面安装版提供。
        </div>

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

      {/* 2. Geo Assets & Redacted Diagnostics Bundle */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-stretch">
        <Panel padding="md" className="gap-3">
          <PanelHeader
            icon={<Globe className="h-4 w-4" />}
            title="Geo 规则资产"
            subtitle={assetsDir ? `目录：${assetsDir}` : '用于域名/IP 分流识别'}
            actions={
              <Button
                variant="secondary"
                size="xs"
                disabled={assetsSyncing}
                onClick={() => void handleSyncAssets()}
                className="h-7 px-2.5"
              >
                {assetsSyncing ? (
                  <Loader2 className="h-3 w-3 animate-spin" />
                ) : (
                  <RefreshCw className="h-3 w-3" />
                )}
                {assetsSyncing ? '同步中…' : '同步更新'}
              </Button>
            }
          />

          <ul className="divide-y divide-line-subtle border-t border-line-subtle text-xs flex-1">
            {assets.length === 0 ? (
              <li className="py-4 text-center text-micro text-text-faint">
                暂未读取到资产状态
              </li>
            ) : (
              assets.map((a) => {
                const present = Boolean(a.exists ?? a.installed);
                return (
                  <li key={a.name} className="flex items-center justify-between gap-2 py-2.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <HardDrive className="h-3.5 w-3.5 text-text-3 shrink-0" />
                      <span className="font-mono text-text cjk-truncate">{a.name}</span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      {typeof a.size_bytes === 'number' && a.size_bytes > 0 && (
                        <span className="font-mono text-micro text-text-3 tabular-nums">
                          {formatBytes(a.size_bytes)}
                        </span>
                      )}
                      <Badge tone={present ? 'ok' : 'warn'} size="xs">
                        {present ? '已就绪' : '待下载'}
                      </Badge>
                    </div>
                  </li>
                );
              })
            )}
          </ul>
        </Panel>

        <Panel padding="md" className="gap-3">
          <PanelHeader
            icon={<Shield className="h-4 w-4" />}
            title="脱敏诊断包"
            subtitle="仅打包白名单健康摘要与二次脱敏日志"
          />
          <p className="text-xs text-text-3 leading-relaxed border-t border-line-subtle pt-3">
            生成的 <code className="font-mono">.zip</code> 严格剔除订阅 URL、令牌、原始 YAML 与加密凭据，可放心用于反馈排障。
          </p>
          <div className="mt-auto flex flex-wrap items-center gap-2 pt-2">
            <Button
              variant="primary"
              size="sm"
              disabled={exportingDiag}
              onClick={() => void handleExportDiag()}
            >
              {exportingDiag ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Download className="h-3.5 w-3.5" />
              )}
              {exportingDiag ? '打包中…' : '导出脱敏诊断包'}
            </Button>
          </div>
        </Panel>
      </div>

      {/* 3. Appearance & Onboarding */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Monitor className="h-4 w-4" />}
          title="界面外观"
          actions={
            <Button variant="secondary" size="xs" onClick={onOpenWizard} className="h-7 px-2.5">
              <Sparkles className="h-3 w-3 text-accent" />
              重开首次向导
            </Button>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">主题</div>
            <div className="text-xs text-text-3">深邃星图暗色 / 晨光纸感亮色双主题。</div>
          </div>
          <SegmentedSwitch<ThemeMode>
            value={theme}
            onChange={onThemeChange}
            ariaLabel="界面主题"
            options={[
              {
                value: 'dark',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Moon className="h-3.5 w-3.5" />
                    暗色
                  </span>
                ),
              },
              {
                value: 'light',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Sun className="h-3.5 w-3.5" />
                    亮色
                  </span>
                ),
              },
            ]}
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">信息密度</div>
            <div className="text-xs text-text-3">调整表格行高、卡片内边距与栅格间距。</div>
          </div>
          <SegmentedSwitch<DensityMode>
            value={density}
            onChange={onDensityChange}
            ariaLabel="信息密度"
            options={[
              { value: 'comfortable', label: '舒适' },
              { value: 'compact', label: '紧凑' },
            ]}
          />
        </div>
      </Panel>

      {/* 4. Detection Threshold Overrides */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<SlidersHorizontal className="h-4 w-4" />}
          title="异常中断检测阈值"
          subtitle="决定哪些连接关闭归为「异常中断」，哪些归为正常的「空闲回收」。"
          meta={
            detection ? (
              <Badge tone={detection.source === 'ui' ? 'accent' : 'neutral'} size="xs">
                {detection.source === 'ui'
                  ? '已覆写（UI）'
                  : detection.source === 'profile'
                    ? 'Profile'
                    : '默认'}
              </Badge>
            ) : (
              <Badge tone="neutral" size="xs">
                离线
              </Badge>
            )
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">检测预设</div>
            <div className="text-xs text-text-3">
              标准模式将 90s / 120s / 180s 无报错释放视为正常空闲回收。
            </div>
          </div>
          <SegmentedSwitch<DetectionPreset>
            value={detectionDraft?.preset ?? 'standard'}
            disabled={!detectionDraft || detectionSaving}
            onChange={handlePresetChange}
            ariaLabel="检测预设"
            options={[
              { value: 'standard', label: '标准（推荐）' },
              { value: 'long_conn', label: '长连接敏感' },
              { value: 'custom', label: '自定义' },
            ]}
          />
        </div>

        <div className="border-t border-line-subtle pt-3 space-y-3">
          <button
            type="button"
            aria-expanded={detectionExpanded}
            onClick={() => setDetectionExpanded((v) => !v)}
            className="inline-flex items-center gap-1.5 text-xs font-medium text-text-2 hover:text-text cursor-pointer"
          >
            {detectionExpanded ? (
              <ChevronDown className="h-3.5 w-3.5 text-text-3" />
            ) : (
              <ChevronRight className="h-3.5 w-3.5 text-text-3" />
            )}
            高级阈值参数
          </button>

          {detectionExpanded && detectionDraft && (
            <div className="space-y-3 rounded-lg bg-sunken/70 p-3.5">
              <div className="space-y-1.5 pb-3 border-b border-line-subtle">
                <label htmlFor="det-anomaly-input" className="text-xs font-medium text-text">
                  异常断连窗 (s)
                </label>
                <WindowTagInput
                  id="det-anomaly-input"
                  values={detectionDraft.anomaly_windows_s}
                  disabled={detectionSaving}
                  placeholder="例如 60"
                  onChange={(next) => patchDetectionField('anomaly_windows_s', next)}
                />
              </div>
              <div className="space-y-1.5 pb-3 border-b border-line-subtle">
                <label htmlFor="det-recycle-input" className="text-xs font-medium text-text">
                  空闲回收窗 (s)
                </label>
                <WindowTagInput
                  id="det-recycle-input"
                  values={detectionDraft.recycle_windows_s}
                  disabled={detectionSaving}
                  placeholder="例如 90"
                  onChange={(next) => patchDetectionField('recycle_windows_s', next)}
                />
              </div>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <span className="text-xs font-medium text-text">报错关联窗 (±s)</span>
                <input
                  type="number"
                  min={0}
                  max={60}
                  value={detectionDraft.correlation_window_s}
                  onChange={(e) =>
                    patchDetectionField(
                      'correlation_window_s',
                      e.target.value === '' ? 0 : Math.trunc(Number(e.target.value)),
                    )
                  }
                  className="h-8 w-24 rounded-md border border-line bg-raised px-2.5 font-mono text-xs text-text tabular-nums"
                />
              </div>
            </div>
          )}

          {(detectionValidationError || detectionError) && (
            <div className="rounded-md bg-err-soft/70 px-3 py-2 text-xs text-err">
              {detectionValidationError || detectionError}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={!detection || detectionSaving || detection.source !== 'ui'}
              onClick={() => {
                setResetError(null);
                setResetOpen(true);
              }}
            >
              <RotateCcw className="h-3.5 w-3.5" />
              恢复默认
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={
                !detectionDraft ||
                detectionSaving ||
                !detectionDirty ||
                Boolean(detectionValidationError)
              }
              onClick={() => void handleSaveDetection()}
            >
              <Save className="h-3.5 w-3.5" />
              {detectionSaving ? '保存中…' : '保存并生效'}
            </Button>
          </div>
        </div>
      </Panel>

      {/* 5. Log Level & Storage Cleanup */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Database className="h-4 w-4" />}
          title="日志与本地数据"
          actions={
            <Button
              variant="secondary"
              size="xs"
              onClick={() => {
                setCleanupError(null);
                setCleanupOpen(true);
              }}
              className="h-7 px-2.5 border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
            >
              <Trash2 className="h-3 w-3" />
              清理过期数据
            </Button>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">日志输出级别</div>
            <div className="text-xs text-text-3">仅持久化 warn/error 到本地数据库。</div>
          </div>
          <SegmentedSwitch<LogLevel>
            value={logLevel}
            disabled={savingLevel}
            onChange={(lv) => void handleLogLevelChange(lv)}
            ariaLabel="日志级别"
            options={LOG_LEVEL_OPTIONS}
          />
        </div>

        <div className="flex items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">同步修改 Mihomo 内存级别</div>
            <div className="text-xs text-text-3">仅在当前内核运行时内存中生效。</div>
          </div>
          <Switch.Root
            checked={syncMihomo}
            onCheckedChange={setSyncMihomo}
            aria-label="同步修改 Mihomo 内存级别"
            className={cn(
              'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
              syncMihomo
                ? 'bg-accent border-accent-border'
                : 'bg-sunken border-line-strong',
            )}
          >
            <Switch.Thumb
              className={cn(
                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                syncMihomo ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
              )}
            />
          </Switch.Root>
        </div>

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">SQLite 数据库大小</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {typeof runtime?.db_size_bytes === 'number'
                ? formatBytes(runtime.db_size_bytes)
                : '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">保留策略（天）</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {runtime?.retention
                ? `会话 ${runtime.retention.sessions_days} · 探活 ${runtime.retention.health_days} · 日志 ${runtime.retention.logs_days} · 审计 ${runtime.retention.audit_days}`
                : '—'}
            </dd>
          </div>
        </dl>
      </Panel>

      {/* 6. Advanced External Tools (Zashboard moved out of Topbar!) */}
      <Panel padding="md" className="h-auto space-y-3">
        <PanelHeader
          icon={<ExternalLink className="h-4 w-4" />}
          title="高级工具与外链"
          subtitle="低频进阶调试入口（也可随时按 Ctrl+K 呼出）"
        />
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3 text-xs">
          <div>
            <div className="font-medium text-text">Zashboard 外部控制台</div>
            <div className="text-micro text-text-3">第三方 Web 仪表盘，仅按需新标签打开。</div>
          </div>
          <a
            href={zashboardUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1.5 h-8 rounded-md border border-line bg-sunken px-3 text-xs font-medium text-text-2 hover:border-line-strong hover:text-text"
          >
            <span>打开 Zashboard</span>
            <ExternalLink className="h-3.5 w-3.5 text-text-3" />
          </a>
        </div>
      </Panel>

      {/* 7. Embedded User Guide */}
      <Panel id="guide" padding="md" className="h-auto space-y-3">
        <button
          type="button"
          aria-expanded={guideOpen}
          onClick={() => setGuideOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 text-left cursor-pointer"
        >
          <div className="flex items-center gap-2 min-w-0">
            <BookOpen className="h-4 w-4 text-accent shrink-0" />
            <span className="text-sm font-semibold text-text">使用指南、术语表与快捷键</span>
          </div>
          {guideOpen ? (
            <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
          ) : (
            <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
          )}
        </button>

        {guideOpen && (
          <div className="border-t border-line-subtle pt-4">
            <GuidePage runtimeConfig={runtime} onReopenOnboarding={onOpenWizard} />
          </div>
        )}
      </Panel>

      {/* Confirm Modals */}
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

      <ConfirmAction
        open={cleanupOpen}
        onOpenChange={setCleanupOpen}
        title="清理过期历史数据"
        tone="warn"
        pending={cleanupPending}
        error={cleanupError}
        confirmLabel="确认清理"
        description="将按当前保留策略清理 SQLite 中的过期历史记录。"
        impact="清理操作不可逆，当前活跃连接不受影响。"
        onConfirm={handleCleanup}
      />

      <ConfirmAction
        open={resetOpen}
        onOpenChange={setResetOpen}
        title="恢复默认检测阈值"
        tone="warn"
        pending={resetPending}
        error={resetError}
        confirmLabel="确认恢复默认"
        description="将移除界面中保存的自定义检测覆写，回退至内置标准预设。"
        impact="恢复后诊断统计与时间线分类会立即按默认阈值重新计算。"
        onConfirm={handleResetDetection}
      />
    </div>
  );
}
