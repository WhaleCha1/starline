import { useCallback, useEffect, useMemo, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import {
  ChevronDown,
  ChevronRight,
  Database,
  FileCode2,
  Monitor,
  Moon,
  Plus,
  RotateCcw,
  Save,
  Shield,
  SlidersHorizontal,
  Sun,
  Trash2,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import type {
  DetectionConfig,
  DetectionPreset,
  DetectionSettingsResponse,
  LogLevel,
  RuntimeConfigResponse,
} from '../types';
import type { DensityMode, ThemeMode } from '../lib/preferences';
import { cn, formatBytes } from '../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  GLOSSARY,
  HelpTip,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../components/ui';
import { ProxyEnvCopy } from '../components/ProxyEnvCopy';

export interface SettingsPageProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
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

interface WindowTagInputProps {
  id: string;
  values: number[];
  onChange: (next: number[]) => void;
  disabled?: boolean;
  placeholder: string;
}

function WindowTagInput({
  id,
  values,
  onChange,
  disabled,
  placeholder,
}: WindowTagInputProps) {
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

export function SettingsPage({
  theme,
  density,
  onThemeChange,
  onDensityChange,
}: SettingsPageProps) {
  const [runtime, setRuntime] = useState<RuntimeConfigResponse | null>(null);
  const [logLevel, setLogLevel] = useState<LogLevel>('info');
  const [syncMihomo, setSyncMihomo] = useState(false);
  const [savingLevel, setSavingLevel] = useState(false);

  const [cleanupOpen, setCleanupOpen] = useState(false);
  const [cleanupPending, setCleanupPending] = useState(false);
  const [cleanupError, setCleanupError] = useState<string | null>(null);

  const [detection, setDetection] = useState<DetectionSettingsResponse | null>(null);
  const [detectionDraft, setDetectionDraft] = useState<DetectionConfig | null>(null);
  const [detectionExpanded, setDetectionExpanded] = useState(false);
  const [detectionSaving, setDetectionSaving] = useState(false);
  const [detectionError, setDetectionError] = useState<string | null>(null);
  const [resetOpen, setResetOpen] = useState(false);
  const [resetPending, setResetPending] = useState(false);
  const [resetError, setResetError] = useState<string | null>(null);

  const loadRuntime = useCallback(async () => {
    try {
      const res = await api.runtimeConfig();
      setRuntime(res);
      if (res.log_level) setLogLevel(res.log_level);
    } catch {
      // leave read-only defaults visible when daemon offline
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
      // leave detection panel disabled when daemon offline
    }
  }, []);

  useEffect(() => {
    void loadRuntime();
    void loadDetection();
  }, [loadRuntime, loadDetection]);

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
      return {
        ...prev,
        preset: 'custom',
        [key]: value,
      };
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

  const fieldOverridden = (keys: Array<keyof DetectionConfig>): boolean => {
    if (!detection || !detectionDraft) return false;
    const base = detection.base ?? detection.defaults;
    return keys.some((k) => {
      const a = detectionDraft[k];
      const b = base[k];
      if (Array.isArray(a) && Array.isArray(b)) {
        return !sameNumList(a, b);
      }
      return a !== b;
    });
  };

  const handleCleanup = async () => {
    setCleanupPending(true);
    setCleanupError(null);
    try {
      const res = await api.cleanupSystem();
      const totalDeleted =
        typeof res.total_deleted === 'number' ? res.total_deleted : 0;
      const sizeNote =
        typeof res.db_size_bytes === 'number'
          ? `，当前库大小 ${formatBytes(res.db_size_bytes)}`
          : '';
      toast.success(
        `已完成过期数据清理（删除 ${totalDeleted} 条记录${sizeNote}）`,
      );
      setCleanupOpen(false);
      await loadRuntime();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setCleanupError(msg);
      toast.error(`清理失败：${msg}`, { duration: Infinity });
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
      toast.success(
        `日志级别已更新为 ${res.level}${res.sync_mihomo ? '（已同步至 Mihomo）' : ''}`,
      );
    } catch (err) {
      setLogLevel(prev);
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(`修改日志级别失败：${msg}`, { duration: Infinity });
    } finally {
      setSavingLevel(false);
    }
  };

  return (
    <div className="space-y-4 max-w-[820px] min-w-0">
      {/* Appearance */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader icon={<Monitor className="h-4 w-4" />} title="界面外观" />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">主题</div>
            <div className="text-xs text-text-3">
              暗色 / 亮色双主题实时切换。
            </div>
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
            <div className="text-xs text-text-3">
              调整表格行高、卡片内边距与栅格间距。
            </div>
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

      {/* Detection & Threshold Preferences (progressive disclosure) */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<SlidersHorizontal className="h-4 w-4" />}
          title="检测与阈值偏好"
          subtitle="决定哪些连接关闭归为「异常中断」，哪些归为正常的「空闲回收」。"
          meta={
            detection ? (
              <Badge
                tone={detection.source === 'ui' ? 'accent' : 'neutral'}
                size="xs"
              >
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

        {/* Progressive disclosure toggle */}
        <div className="border-t border-line-subtle pt-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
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
              高级阈值
              {detection && detection.overridden_keys.length > 0 && (
                <Badge tone="accent" size="xs" mono>
                  {detection.overridden_keys.length} 已覆写
                </Badge>
              )}
            </button>

            {detectionDirty && (
              <Badge tone="warn" size="xs">
                未保存改动
              </Badge>
            )}
          </div>

          {detectionExpanded && detectionDraft && (
            <div className="space-y-3 rounded-lg bg-sunken/70 p-3.5">
              {/* Anomaly windows */}
              <div className="flex flex-col gap-2 pb-3 border-b border-line-subtle">
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor="det-anomaly-input" className="text-xs font-medium text-text">
                    异常断连窗 (s)
                  </label>
                  <Badge
                    tone={fieldOverridden(['anomaly_windows_s']) ? 'accent' : 'neutral'}
                    size="xs"
                  >
                    {fieldOverridden(['anomaly_windows_s']) ? '已覆写' : '默认'}
                  </Badge>
                </div>
                <WindowTagInput
                  id="det-anomaly-input"
                  values={detectionDraft.anomaly_windows_s}
                  disabled={detectionSaving}
                  placeholder="例如 60"
                  onChange={(next) => patchDetectionField('anomaly_windows_s', next)}
                />
              </div>

              {/* Recycle windows */}
              <div className="flex flex-col gap-2 pb-3 border-b border-line-subtle">
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor="det-recycle-input" className="text-xs font-medium text-text">
                    空闲回收窗 (s)
                  </label>
                  <Badge
                    tone={fieldOverridden(['recycle_windows_s']) ? 'accent' : 'neutral'}
                    size="xs"
                  >
                    {fieldOverridden(['recycle_windows_s']) ? '已覆写' : '默认'}
                  </Badge>
                </div>
                <WindowTagInput
                  id="det-recycle-input"
                  values={detectionDraft.recycle_windows_s}
                  disabled={detectionSaving}
                  placeholder="例如 90"
                  onChange={(next) => patchDetectionField('recycle_windows_s', next)}
                />
              </div>

              {/* Correlation window */}
              <div className="flex flex-col gap-2 pb-3 border-b border-line-subtle">
                <div className="flex items-center justify-between gap-2">
                  <label htmlFor="det-corr-input" className="text-xs font-medium text-text">
                    报错关联窗 (±s)
                  </label>
                  <Badge
                    tone={fieldOverridden(['correlation_window_s']) ? 'accent' : 'neutral'}
                    size="xs"
                  >
                    {fieldOverridden(['correlation_window_s']) ? '已覆写' : '默认'}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <p className="text-micro text-text-3">
                    回收窗口前后多少秒内出现客户端报错，即升级为异常中断。
                  </p>
                  <input
                    id="det-corr-input"
                    type="number"
                    min={0}
                    max={60}
                    step={1}
                    disabled={detectionSaving}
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

              {/* Delay health thresholds */}
              <div className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-xs font-medium text-text">延迟健康阈值 (ms)</span>
                  <Badge
                    tone={fieldOverridden(['delay_ok_ms', 'delay_warn_ms']) ? 'accent' : 'neutral'}
                    size="xs"
                  >
                    {fieldOverridden(['delay_ok_ms', 'delay_warn_ms']) ? '已覆写' : '默认'}
                  </Badge>
                </div>
                <div className="flex flex-wrap items-center gap-3 text-xs text-text-2">
                  <label className="inline-flex items-center gap-2">
                    <span className="text-micro text-text-3">良好上限</span>
                    <input
                      type="number"
                      min={1}
                      max={10000}
                      step={10}
                      disabled={detectionSaving}
                      value={detectionDraft.delay_ok_ms}
                      onChange={(e) =>
                        patchDetectionField(
                          'delay_ok_ms',
                          e.target.value === '' ? 0 : Math.trunc(Number(e.target.value)),
                        )
                      }
                      className="h-8 w-24 rounded-md border border-line bg-raised px-2.5 font-mono text-xs text-text tabular-nums"
                    />
                  </label>
                  <label className="inline-flex items-center gap-2">
                    <span className="text-micro text-text-3">偏高上限</span>
                    <input
                      type="number"
                      min={2}
                      max={20000}
                      step={10}
                      disabled={detectionSaving}
                      value={detectionDraft.delay_warn_ms}
                      onChange={(e) =>
                        patchDetectionField(
                          'delay_warn_ms',
                          e.target.value === '' ? 0 : Math.trunc(Number(e.target.value)),
                        )
                      }
                      className="h-8 w-24 rounded-md border border-line bg-raised px-2.5 font-mono text-xs text-text tabular-nums"
                    />
                  </label>
                </div>
              </div>
            </div>
          )}

          {(detectionValidationError || detectionError) && (
            <div className="rounded-md bg-err-soft/70 px-3 py-2 text-xs text-err">
              {detectionValidationError || detectionError}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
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

      {/* Logging Control */}
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader title="日志级别" />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">实时采集 / 输出级别</div>
            <div className="text-xs text-text-3">
              SQLite 仍仅持久化 warn/error，避免日志刷爆磁盘。
            </div>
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
            <div className="text-xs text-text-3">
              开启后将同时调用 <span className="font-mono">PATCH /configs</span>（仅内存生效）。
            </div>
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
                'block h-3.5 w-3.5 rounded-full bg-raised shadow-float transition-transform',
                syncMihomo ? 'translate-x-[18px]' : 'translate-x-[2px]',
              )}
            />
          </Switch.Root>
        </div>
      </Panel>

      {/* Sidebar Indicator Legend */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          title="侧栏状态指示说明"
          actions={
            <Badge tone="warn" size="xs" dot>
              代理页琥珀圆点
            </Badge>
          }
        />
        <p className="text-xs text-text-3 leading-relaxed border-t border-line-subtle pt-2.5">
          当任一策略组满足以下任一状态时，左侧「代理」导航项会显示琥珀色提醒点（悬停可查看实时计数明细）：
          <span className="text-text-2 font-medium"> 已手动固定</span>（自动切换暂停）、
          <span className="text-text-2 font-medium"> 偏离默认</span>（<span className="font-mono">store-selected</span> 缓存偏离配置首选项）或
          <span className="text-text-2 font-medium"> 探测异常</span>（节点不可达 / 延迟超限）。
        </p>
      </Panel>

      {/* Profile Status */}
      <Panel padding="md" className="h-auto space-y-3">
        <PanelHeader icon={<FileCode2 className="h-4 w-4" />} title="Profile 状态" />

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">加载状态</dt>
            <dd className="mt-0.5 flex items-center gap-2 font-mono text-text">
              <span
                className={cn(
                  'h-1.5 w-1.5 rounded-full shrink-0',
                  (runtime?.profile_loaded ?? runtime?.ui?.profile_loaded)
                    ? 'bg-ok'
                    : 'bg-text-faint',
                )}
              />
              {(runtime?.profile_loaded ?? runtime?.ui?.profile_loaded)
                ? '已加载本地 Profile'
                : '通用模式（未加载 Profile）'}
            </dd>
          </div>
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">Profile 名称</dt>
            <dd className="mt-0.5 font-mono text-text">
              {runtime?.profile_name || runtime?.ui?.profile_name || '—'}
            </dd>
          </div>
        </dl>
      </Panel>

      {/* Database & Retention */}
      <Panel padding="md" className="h-auto space-y-3">
        <PanelHeader
          icon={<Database className="h-4 w-4" />}
          title="数据库与保留策略"
          actions={
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setCleanupError(null);
                setCleanupOpen(true);
              }}
              className="border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
            >
              <Trash2 className="h-3.5 w-3.5" />
              立即清理过期数据
            </Button>
          }
        />

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">SQLite 数据库大小</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {typeof runtime?.db_size_bytes === 'number'
                ? formatBytes(runtime.db_size_bytes)
                : '—'}
            </dd>
          </div>
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">保留策略（天）</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {runtime?.retention
                ? `会话 ${runtime.retention.sessions_days} · 探活 ${runtime.retention.health_days} · 日志 ${runtime.retention.logs_days} · 审计 ${runtime.retention.audit_days}`
                : '—'}
            </dd>
          </div>
        </dl>
      </Panel>

      {/* Read-only Ports & Phase 2 Ownership Notes */}
      <Panel padding="md" className="h-auto space-y-3">
        <PanelHeader
          icon={<Shield className="h-4 w-4" />}
          title="端口与内核归属（只读）"
        />

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">starline 监听地址</dt>
            <dd className="mt-0.5 font-mono text-text">127.0.0.1:9099</dd>
          </div>
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">Mihomo 控制口</dt>
            <dd className="mt-0.5 font-mono text-text">
              {runtime?.controller_addr ?? '127.0.0.1:9097'}
            </dd>
          </div>
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">Mixed 代理端口</dt>
            <dd className="mt-0.5 font-mono text-text">
              {runtime?.mixed_port ? `127.0.0.1:${runtime.mixed_port}` : '127.0.0.1:7897'}
            </dd>
          </div>
          <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
            <dt className="inline-flex items-center gap-1 text-micro text-text-3">
              <span>store-selected 状态</span>
              <HelpTip text={GLOSSARY.store_selected.summary} label="什么是 store-selected？" />
            </dt>
            <dd className="mt-0.5 font-mono text-text">
              {runtime?.store_selected === undefined
                ? 'true（沿用 UI 缓存）'
                : String(runtime.store_selected)}
            </dd>
          </div>
        </dl>

        <div className="border-t border-line-subtle pt-3">
          <ProxyEnvCopy
            compact
            proxyUrl={
              runtime?.mixed_proxy_url ||
              (runtime?.mixed_port ? `http://127.0.0.1:${runtime.mixed_port}` : 'http://127.0.0.1:7897')
            }
          />
        </div>

        <div className="rounded-lg border border-info-border bg-info-soft/40 px-3.5 py-2.5 text-xs text-text-2 leading-relaxed">
          <span className="font-semibold text-info">Phase 1 运行边界：</span>
          当前由 <span className="font-mono">ExternalMihomoAdapter</span> 接管宿主机 Clash Verge Rev 内核，
          <span className="font-mono">manage_lifecycle / manage_tun / reload_config</span> 均为{' '}
          <span className="font-mono">false</span>；内核生命周期与 TUN 开关托管计划在 Phase 2 演进。
        </div>
      </Panel>

      <ConfirmAction
        open={cleanupOpen}
        onOpenChange={setCleanupOpen}
        title="清理过期历史数据"
        tone="warn"
        pending={cleanupPending}
        error={cleanupError}
        confirmLabel="确认清理"
        description={
          <span>
            将按当前保留策略
            {runtime?.retention ? (
              <>
                （会话 <span className="font-mono text-text">{runtime.retention.sessions_days}</span> 天、
                探活 <span className="font-mono text-text">{runtime.retention.health_days}</span> 天、
                日志 <span className="font-mono text-text">{runtime.retention.logs_days}</span> 天、
                审计 <span className="font-mono text-text">{runtime.retention.audit_days}</span> 天）
              </>
            ) : null}{' '}
            清理 SQLite 中的过期记录。
          </span>
        }
        impact="清理操作不可逆，正在活跃的连接与窗口内诊断数据不受影响。"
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
        description="将移除界面中保存的自定义检测覆写，回退至当前 Profile 或内置标准（推荐）预设。"
        impact="恢复后诊断统计与时间线分类会立即按默认阈值重新计算。"
        onConfirm={handleResetDetection}
      />
    </div>
  );
}
