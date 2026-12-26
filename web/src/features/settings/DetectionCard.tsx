import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ChevronDown,
  ChevronRight,
  Plus,
  RotateCcw,
  Save,
  SlidersHorizontal,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type {
  DetectionConfig,
  DetectionPreset,
  DetectionSettingsResponse,
} from '../../types';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../../components/ui';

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

function countDetectionChanges(a: DetectionConfig, b: DetectionConfig): number {
  let n = 0;
  if (a.preset !== b.preset) n += 1;
  if (!sameNumList(a.anomaly_windows_s, b.anomaly_windows_s)) n += 1;
  if (!sameNumList(a.recycle_windows_s, b.recycle_windows_s)) n += 1;
  if (a.window_tolerance_s !== b.window_tolerance_s) n += 1;
  if (a.min_idle_ms !== b.min_idle_ms) n += 1;
  if (a.min_idle_long_ms !== b.min_idle_long_ms) n += 1;
  if (a.correlation_window_s !== b.correlation_window_s) n += 1;
  if (a.delay_ok_ms !== b.delay_ok_ms) n += 1;
  if (a.delay_warn_ms !== b.delay_warn_ms) n += 1;
  if (a.long_conn_min_s !== b.long_conn_min_s) n += 1;
  return n;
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
  isEn,
}: {
  id: string;
  values: number[];
  onChange: (next: number[]) => void;
  disabled?: boolean;
  placeholder: string;
  isEn: boolean;
}) {
  const tr = (zh: string, en: string) => (isEn ? en : zh);
  const [input, setInput] = useState('');
  const [err, setErr] = useState<string | null>(null);

  const handleAdd = () => {
    const raw = input.trim();
    if (!raw) return;
    const num = Number(raw);
    if (!Number.isInteger(num) || num < 10 || num > 3600) {
      setErr(tr('请输入 10–3600 之间的整数秒', 'Enter an integer between 10 and 3600 seconds'));
      return;
    }
    if (values.includes(num)) {
      setErr(tr('该窗口已存在', 'Window already exists'));
      return;
    }
    if (values.length >= 10) {
      setErr(tr('最多支持 10 个窗口', 'Maximum of 10 windows supported'));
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
          <span className="text-xs text-text-faint">{tr('未设置窗口', 'No windows set')}</span>
        ) : (
          values.map((v) => (
            <Badge key={v} tone="neutral" mono size="sm" className="gap-1 pr-1">
              <span>{v}s</span>
              <button
                type="button"
                disabled={disabled}
                aria-label={tr(`移除 ${v} 秒`, `Remove ${v}s`)}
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
            if (e.key === 'Enter' && !e.nativeEvent.isComposing && e.keyCode !== 229) {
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
          {tr('添加', 'Add')}
        </Button>
      </div>
      {err && <p className="text-xs text-err">{err}</p>}
    </div>
  );
}

export function DetectionCard() {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [detection, setDetection] = useState<DetectionSettingsResponse | null>(null);
  const [detectionDraft, setDetectionDraft] = useState<DetectionConfig | null>(null);
  const [detectionExpanded, setDetectionExpanded] = useState(false);
  const [detectionSaving, setDetectionSaving] = useState(false);
  const [detectionError, setDetectionError] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [resetOpen, setResetOpen] = useState(false);
  const [resetPending, setResetPending] = useState(false);
  const [resetError, setResetError] = useState<string | null>(null);

  const loadDetection = useCallback(async () => {
    try {
      const res = await api.detectionSettings();
      setDetection(res);
      setDetectionDraft(cloneConfig(res.effective));
      setDetectionExpanded(res.preset === 'custom');
      setDetectionError(null);
      setLoadError(null);
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : String(err));
    }
  }, []);

  useEffect(() => {
    void loadDetection();
  }, [loadDetection]);

  const dirtyCount = useMemo(() => {
    if (!detection || !detectionDraft) return 0;
    return countDetectionChanges(detectionDraft, detection.effective);
  }, [detection, detectionDraft]);

  const detectionDirty = dirtyCount > 0;

  const handleDiscardDetection = () => {
    if (!detection) return;
    setDetectionDraft(cloneConfig(detection.effective));
    setDetectionExpanded(detection.preset === 'custom');
    setDetectionError(null);
  };

  const detectionValidationError = useMemo(() => {
    if (!detectionDraft) return null;
    if (detectionDraft.anomaly_windows_s.length > 10 || detectionDraft.recycle_windows_s.length > 10) {
      return tr('每个窗口列表最多支持 10 项', 'Each window list supports up to 10 items');
    }
    if (
      !Number.isInteger(detectionDraft.correlation_window_s) ||
      detectionDraft.correlation_window_s < 0 ||
      detectionDraft.correlation_window_s > 60
    ) {
      return tr(
        '报错关联窗需为 0–60 秒之间的整数',
        'Error correlation window must be an integer between 0 and 60s',
      );
    }
    if (
      !Number.isFinite(detectionDraft.delay_ok_ms) ||
      !Number.isFinite(detectionDraft.delay_warn_ms) ||
      detectionDraft.delay_ok_ms <= 0 ||
      detectionDraft.delay_ok_ms >= detectionDraft.delay_warn_ms
    ) {
      return tr(
        '延迟良好阈值须大于 0 且小于偏高阈值',
        'Good delay threshold must be > 0 and below the warning threshold',
      );
    }
    return null;
  }, [detectionDraft, isEn]);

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
      toast.success(tr('检测与阈值偏好已保存并立即生效', 'Detection thresholds saved and applied'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setDetectionError(msg);
      toast.error(tr(`保存检测设置失败：${msg}`, `Failed to save detection settings: ${msg}`), {
        duration: 8000,
      });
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
      toast.success(tr('已恢复默认检测阈值', 'Restored default detection thresholds'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setResetError(msg);
      toast.error(tr(`恢复默认失败：${msg}`, `Failed to reset defaults: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setResetPending(false);
    }
  };

  return (
    <>
      <Panel id="detection" padding="md" className="h-auto space-y-4 scroll-mt-16">
        <PanelHeader
          icon={<SlidersHorizontal className="h-4 w-4" />}
          title={t('settings.detection.title')}
          subtitle={t('settings.detection.subtitle')}
          meta={
            detection ? (
              <Badge tone={detection.source === 'ui' ? 'accent' : 'neutral'} size="xs">
                {detection.source === 'ui'
                  ? tr('已覆写（UI）', 'UI override')
                  : detection.source === 'profile'
                    ? 'Profile'
                    : tr('默认', 'Default')}
              </Badge>
            ) : (
              <Badge tone="neutral" size="xs">
                {loadError ? tr('加载失败', 'Load failed') : tr('离线', 'Offline')}
              </Badge>
            )
          }
        />

        {loadError && (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-err-border bg-err-soft px-3 py-2 text-xs text-err"
          >
            <span className="min-w-0 break-all">
              {tr(`无法读取检测阈值：${loadError}`, `Failed to load detection thresholds: ${loadError}`)}
            </span>
            <Button variant="secondary" size="xs" onClick={() => void loadDetection()}>
              {t('common.retry')}
            </Button>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0 flex-1">
            <div className="text-sm font-medium text-text">{tr('检测预设', 'Detection preset')}</div>
            <p className="text-xs text-text-3 max-w-[68ch]">
              {tr(
                '标准模式将 90s / 120s / 180s 无报错释放视为正常空闲回收（修改后需在底部保存）。',
                'Standard treats silent closes around 90s/120s/180s as normal idle recycles (save below to apply).',
              )}
            </p>
          </div>
          <SegmentedSwitch<DetectionPreset>
            value={detectionDraft?.preset ?? 'standard'}
            disabled={!detectionDraft || detectionSaving}
            onChange={handlePresetChange}
            ariaLabel={tr('检测预设', 'Detection preset')}
            options={[
              { value: 'standard', label: tr('标准（推荐）', 'Standard') },
              { value: 'long_conn', label: tr('长连接敏感', 'Long-conn') },
              { value: 'custom', label: tr('自定义', 'Custom') },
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
            {tr('高级阈值参数', 'Advanced threshold parameters')}
          </button>

          {detectionExpanded && detectionDraft && (
            <div className="space-y-3 border-t border-line-subtle pt-3">
              <div className="space-y-1.5 pb-3 border-b border-line-subtle">
                <label htmlFor="det-anomaly-input" className="text-xs font-medium text-text">
                  {tr('异常断连窗 (s)', 'Anomaly drop windows (s)')}
                </label>
                <WindowTagInput
                  id="det-anomaly-input"
                  values={detectionDraft.anomaly_windows_s}
                  disabled={detectionSaving}
                  placeholder={tr('例如 60', 'e.g. 60')}
                  isEn={isEn}
                  onChange={(next) => patchDetectionField('anomaly_windows_s', next)}
                />
              </div>
              <div className="space-y-1.5 pb-3 border-b border-line-subtle">
                <label htmlFor="det-recycle-input" className="text-xs font-medium text-text">
                  {tr('空闲回收窗 (s)', 'Idle recycle windows (s)')}
                </label>
                <WindowTagInput
                  id="det-recycle-input"
                  values={detectionDraft.recycle_windows_s}
                  disabled={detectionSaving}
                  placeholder={tr('例如 90', 'e.g. 90')}
                  isEn={isEn}
                  onChange={(next) => patchDetectionField('recycle_windows_s', next)}
                />
              </div>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <span className="text-xs font-medium text-text">
                  {tr('报错关联窗 (±s)', 'Error correlation window (±s)')}
                </span>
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

          {detectionDirty ? (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/50 px-3 py-2">
              <span className="text-xs font-medium text-warn tabular-nums">
                {t('common.unsavedCount', { count: dirtyCount })}
              </span>
              <div className="flex items-center gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={detectionSaving}
                  onClick={handleDiscardDetection}
                >
                  {t('common.discard')}
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  loading={detectionSaving}
                  disabled={!detectionDraft || Boolean(detectionValidationError)}
                  onClick={() => void handleSaveDetection()}
                >
                  <Save className="h-3.5 w-3.5" />
                  {t('common.save')}
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs text-text-3">
                {tr('当前阈值已生效，修改后需点击保存。', 'Active thresholds shown. Save after making changes.')}
              </span>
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
                {t('common.restoreDefault')}
              </Button>
            </div>
          )}
        </div>
      </Panel>

      <ConfirmAction
        open={resetOpen}
        onOpenChange={setResetOpen}
        title={t('common.restoreDefault')}
        tone="warn"
        pending={resetPending}
        error={resetError}
        confirmLabel={t('common.confirm')}
        cancelLabel={t('common.cancel')}
        description={tr(
          '将移除界面中保存的自定义检测覆写，回退至内置标准预设。',
          'Removes custom UI detection overrides and restores the built-in standard preset.',
        )}
        impact={tr(
          '恢复后诊断统计与时间线分类会立即按默认阈值重新计算。',
          'Diagnostics stats and timelines will immediately recalculate with default thresholds.',
        )}
        onConfirm={handleResetDetection}
      />
    </>
  );
}
