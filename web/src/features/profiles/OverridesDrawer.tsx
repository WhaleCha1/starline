import { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import * as Switch from '@radix-ui/react-switch';
import {
  ArrowRight,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Layers,
  Loader2,
  Plus,
  Save,
  Trash2,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type { LogLevel, OverridePreset, ProfileItem, ProfileTypedPatch } from '../../types';
import { cn } from '../../lib/format';
import { Badge, Button, Select } from '../../components/ui';

export interface OverridesDrawerProps {
  profile: ProfileItem | null;
  onClose: () => void;
  onSaved: () => void;
  onPortConflict?: (port: number) => void;
}

const REGION_CHIPS = [
  { id: 'HK', zh: '香港 HK', en: 'Hong Kong HK' },
  { id: 'TW', zh: '台湾 TW', en: 'Taiwan TW' },
  { id: 'SG', zh: '新加坡 SG', en: 'Singapore SG' },
  { id: 'JP', zh: '日本 JP', en: 'Japan JP' },
  { id: 'US', zh: '美国 US', en: 'United States US' },
  { id: 'KR', zh: '韩国 KR', en: 'South Korea KR' },
  { id: 'GB', zh: '英国 GB', en: 'United Kingdom GB' },
  { id: 'DE', zh: '德国 DE', en: 'Germany DE' },
] as const;

const PROTOCOL_CHIPS = [
  { id: 'ss', label: 'SS' },
  { id: 'ssr', label: 'SSR' },
  { id: 'vmess', label: 'VMess' },
  { id: 'vless', label: 'VLESS' },
  { id: 'trojan', label: 'Trojan' },
  { id: 'hysteria2', label: 'Hy2' },
  { id: 'tuic', label: 'TUIC' },
  { id: 'anytls', label: 'AnyTLS' },
] as const;

interface ExtendedTypedPatch extends ProfileTypedPatch {
  filter_target_groups?: string[];
}

interface OverrideSnapshot {
  preset: OverridePreset;
  patch: ExtendedTypedPatch;
  prependRules: string[];
  customYaml: string;
}

function clonePatch(patch: ExtendedTypedPatch): ExtendedTypedPatch {
  return {
    ...patch,
    exclude_regions: patch.exclude_regions ? [...patch.exclude_regions] : undefined,
    exclude_protocols: patch.exclude_protocols ? [...patch.exclude_protocols] : undefined,
    extra_exclude: patch.extra_exclude ? [...patch.extra_exclude] : undefined,
    filter_target_groups: patch.filter_target_groups
      ? [...patch.filter_target_groups]
      : undefined,
  };
}

function sameSortedList(a: string[] | undefined, b: string[] | undefined): boolean {
  const sa = [...(a ?? [])].sort();
  const sb = [...(b ?? [])].sort();
  if (sa.length !== sb.length) return false;
  for (let i = 0; i < sa.length; i += 1) {
    if (sa[i] !== sb[i]) return false;
  }
  return true;
}

function sameOrderedList(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function countOverrideChanges(curr: OverrideSnapshot, base: OverrideSnapshot): number {
  let n = 0;
  if (curr.preset !== base.preset) n += 1;
  if (Boolean(curr.patch.exclude_high_rate) !== Boolean(base.patch.exclude_high_rate)) n += 1;
  if (Boolean(curr.patch.exclude_low_rate) !== Boolean(base.patch.exclude_low_rate)) n += 1;
  if (!sameSortedList(curr.patch.exclude_regions, base.patch.exclude_regions)) n += 1;
  if (!sameSortedList(curr.patch.exclude_protocols, base.patch.exclude_protocols)) n += 1;
  if (!sameSortedList(curr.patch.extra_exclude, base.patch.extra_exclude)) n += 1;
  if (!sameSortedList(curr.patch.filter_target_groups, base.patch.filter_target_groups)) n += 1;
  if (
    Boolean(curr.patch.disable_default_info_exclude) !==
    Boolean(base.patch.disable_default_info_exclude)
  ) {
    n += 1;
  }
  if ((curr.patch.mixed_port ?? undefined) !== (base.patch.mixed_port ?? undefined)) n += 1;
  if ((curr.patch.log_level || undefined) !== (base.patch.log_level || undefined)) n += 1;
  if (Boolean(curr.patch.allow_lan) !== Boolean(base.patch.allow_lan)) n += 1;
  if (Boolean(curr.patch.ipv6) !== Boolean(base.patch.ipv6)) n += 1;
  if (!sameOrderedList(curr.prependRules, base.prependRules)) n += 1;
  if (curr.customYaml !== base.customYaml) n += 1;
  return n;
}

function toggleInList(list: string[] | undefined, value: string): string[] {
  const cur = list ?? [];
  return cur.includes(value) ? cur.filter((x) => x !== value) : [...cur, value];
}

export function OverridesDrawer({
  profile,
  onClose,
  onSaved,
  onPortConflict,
}: OverridesDrawerProps) {
  const navigate = useNavigate();
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [savingAction, setSavingAction] = useState<'save' | 'apply' | null>(null);
  const saving = savingAction !== null;
  const [error, setError] = useState<string | null>(null);
  const [preset, setPreset] = useState<OverridePreset>('balanced');
  const [patch, setPatch] = useState<ExtendedTypedPatch>({});
  const [prependRules, setPrependRules] = useState<string[]>([]);
  const [newRuleInput, setNewRuleInput] = useState('');
  const [newRuleError, setNewRuleError] = useState<string | null>(null);
  const [newExtraExcludeInput, setNewExtraExcludeInput] = useState('');
  const [newTargetGroupInput, setNewTargetGroupInput] = useState('');
  const [advancedFilterExpanded, setAdvancedFilterExpanded] = useState(false);
  const [customYaml, setCustomYaml] = useState('');
  const [baseline, setBaseline] = useState<OverrideSnapshot | null>(null);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const [yamlExpanded, setYamlExpanded] = useState(false);

  const logLevelOptions = useMemo(
    () => [
      { value: '', label: tr('沿用预设', 'Use preset') },
      { value: 'debug', label: tr('详细', 'Debug') },
      { value: 'info', label: tr('常规', 'Info') },
      { value: 'warn', label: tr('警告', 'Warn') },
      { value: 'error', label: tr('仅错误', 'Error') },
    ],
    [isEn],
  );

  const profileId = profile?.id ?? null;

  useEffect(() => {
    if (!profileId) {
      setBaseline(null);
      setConfirmDiscardOpen(false);
      setNewRuleInput('');
      setNewRuleError(null);
      setNewExtraExcludeInput('');
      setNewTargetGroupInput('');
      return;
    }
    let cancelled = false;
    const ctrl = new AbortController();

    setLoading(true);
    setLoadError(null);
    setError(null);
    setConfirmDiscardOpen(false);
    setYamlExpanded(false);
    setAdvancedFilterExpanded(false);
    setNewRuleInput('');
    setNewRuleError(null);
    setNewExtraExcludeInput('');
    setNewTargetGroupInput('');

    const load = async () => {
      try {
        const res = await api.profileOverrides(profileId, ctrl.signal);
        if (cancelled) return;
        const nextPreset: OverridePreset = res.preset || 'balanced';
        const nextPatch = (res.patch ?? {}) as ExtendedTypedPatch;
        const nextPrepend = Array.isArray(nextPatch.prepend_rules)
          ? [...nextPatch.prepend_rules]
          : [];
        const nextYaml = res.custom_yaml ?? '';
        setPreset(nextPreset);
        setPatch(clonePatch(nextPatch));
        setPrependRules(nextPrepend);
        setCustomYaml(nextYaml);
        setBaseline({
          preset: nextPreset,
          patch: clonePatch(nextPatch),
          prependRules: [...nextPrepend],
          customYaml: nextYaml,
        });
        if (
          (nextPatch.extra_exclude?.length ?? 0) > 0 ||
          (nextPatch.filter_target_groups?.length ?? 0) > 0 ||
          Boolean(nextPatch.disable_default_info_exclude)
        ) {
          setAdvancedFilterExpanded(true);
        }
        if (nextYaml.trim() !== '') {
          setYamlExpanded(true);
        }
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        const msg = err instanceof Error ? err.message : String(err);
        setLoadError(
          tr(
            `无法读取当前覆写配置：${msg}（为防止覆盖原有设置，已暂停保存）`,
            `Failed to load overrides: ${msg} (saving paused to avoid overwriting existing settings)`,
          ),
        );
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    void load();
    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [profileId]);

  const dirtyCount = useMemo(() => {
    if (!baseline || loading || loadError) return 0;
    return countOverrideChanges({ preset, patch, prependRules, customYaml }, baseline);
  }, [baseline, loading, loadError, preset, patch, prependRules, customYaml]);

  const isDirty = dirtyCount > 0;

  useEffect(() => {
    if (!isDirty && confirmDiscardOpen) {
      setConfirmDiscardOpen(false);
    }
  }, [isDirty, confirmDiscardOpen]);

  const handleDiscardDraft = () => {
    if (!baseline) return;
    setPreset(baseline.preset);
    setPatch(clonePatch(baseline.patch));
    setPrependRules([...baseline.prependRules]);
    setCustomYaml(baseline.customYaml);
    setNewRuleInput('');
    setNewRuleError(null);
    setNewExtraExcludeInput('');
    setNewTargetGroupInput('');
    setError(null);
    setConfirmDiscardOpen(false);
  };

  const handleAddPrependRule = () => {
    const trimmed = newRuleInput.trim();
    if (!trimmed) return;
    if (/[\r\n\0]/.test(trimmed)) {
      setNewRuleError(tr('规则不能包含换行或控制字符', 'Rule must not contain newlines or control characters'));
      return;
    }
    if (trimmed.split(',').length < 2) {
      setNewRuleError(
        tr(
          '请输入有效规则格式，例如 DOMAIN-SUFFIX,example.com,DIRECT',
          'Use a valid Mihomo rule format, e.g. DOMAIN-SUFFIX,example.com,DIRECT',
        ),
      );
      return;
    }
    if (prependRules.includes(trimmed)) {
      setNewRuleError(tr('该规则已存在', 'This rule already exists'));
      return;
    }
    setPrependRules((prev) => [trimmed, ...prev]);
    setNewRuleInput('');
    setNewRuleError(null);
  };

  const handleRemovePrependRule = (index: number) => {
    setPrependRules((prev) => prev.filter((_, i) => i !== index));
  };

  const handleMovePrependRule = (index: number, direction: -1 | 1) => {
    setPrependRules((prev) => {
      const target = index + direction;
      if (target < 0 || target >= prev.length) return prev;
      const next = [...prev];
      const item = next[index];
      next[index] = next[target];
      next[target] = item;
      return next;
    });
  };

  const handleAddPatchListItem = (
    field: 'extra_exclude' | 'filter_target_groups',
    rawValue: string,
    clear: () => void,
  ) => {
    const trimmed = rawValue.trim();
    if (!trimmed) return;
    setPatch((prev) => {
      const cur = prev[field] ?? [];
      if (cur.includes(trimmed)) return prev;
      return { ...prev, [field]: [...cur, trimmed] };
    });
    clear();
  };

  const handleRemovePatchListItem = (
    field: 'extra_exclude' | 'filter_target_groups',
    value: string,
  ) => {
    setPatch((prev) => ({
      ...prev,
      [field]: (prev[field] ?? []).filter((item) => item !== value),
    }));
  };

  const advancedFilterCount =
    (patch.extra_exclude?.length ?? 0) +
    (patch.filter_target_groups?.length ?? 0) +
    (patch.disable_default_info_exclude ? 1 : 0);

  const requestClose = () => {
    if (saving) return;
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  const handleSave = async (applyNow: boolean) => {
    if (!profile) return;
    setSavingAction(applyNow ? 'apply' : 'save');
    setError(null);
    try {
      const templateFields: Partial<ProfileTypedPatch> = {};
      const src = patch;
      if (src.rule_template !== undefined) templateFields.rule_template = src.rule_template;
      if (src.enable_ai !== undefined) templateFields.enable_ai = src.enable_ai;
      if (src.enable_dev !== undefined) templateFields.enable_dev = src.enable_dev;
      if (src.enable_streaming !== undefined) templateFields.enable_streaming = src.enable_streaming;
      if (src.enable_im !== undefined) templateFields.enable_im = src.enable_im;
      if (src.enable_ads_block !== undefined) templateFields.enable_ads_block = src.enable_ads_block;
      if (src.enable_china_direct !== undefined) {
        templateFields.enable_china_direct = src.enable_china_direct;
      }
      if (src.ruleset_mirror !== undefined) templateFields.ruleset_mirror = src.ruleset_mirror;

      const nextPatch: ExtendedTypedPatch = {
        ...baseline?.patch,
        ...patch,
        ...templateFields,
        prepend_rules: prependRules,
      };
      const res = await api.updateProfileOverrides(profile.id, {
        preset,
        patch: nextPatch as ProfileTypedPatch,
        custom_yaml: customYaml,
        apply: applyNow,
      });
      if (res.reload_error) {
        toast.warning(
          tr(`覆写已保存，但重载提示：${res.reload_error}`, `Overrides saved, reload warning: ${res.reload_error}`),
        );
      } else {
        toast.success(
          applyNow
            ? tr('覆写已保存并重新编译生效', 'Overrides saved and applied')
            : tr('覆写规则已保存', 'Overrides saved'),
        );
      }
      setConfirmDiscardOpen(false);
      setBaseline(null);
      onClose();
      onSaved();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSavingAction(null);
    }
  };

  return (
    <Dialog.Root
      open={Boolean(profile)}
      onOpenChange={(open) => {
        if (!open) requestClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop backdrop-blur-[2px]" />
        <Dialog.Content
          aria-describedby={undefined}
          onEscapeKeyDown={(e) => {
            if (saving || isDirty) {
              e.preventDefault();
              if (!saving) setConfirmDiscardOpen(true);
            }
          }}
          onPointerDownOutside={(e) => {
            if (saving || isDirty) {
              e.preventDefault();
              if (!saving) setConfirmDiscardOpen(true);
            }
          }}
          className="starline-glass-overlay fixed inset-y-0 right-0 z-drawer flex w-full max-w-[540px] flex-col border-l border-line-strong shadow-overlay focus:outline-none"
        >
          <div className="flex items-center justify-between gap-3 border-b border-line-subtle px-5 py-4 shrink-0">
            <div className="min-w-0">
              <Dialog.Title className="text-base font-semibold text-text cjk-truncate">
                {t('profiles.overridesDrawer.title')} · {profile?.name}
              </Dialog.Title>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {t('profiles.overridesDrawer.subtitle')}
              </p>
            </div>
            <Button
              variant="ghost"
              size="xs"
              aria-label={t('common.closeDrawer')}
              disabled={saving}
              onClick={requestClose}
              className="h-7 w-7 px-0"
            >
              <X className="h-4 w-4" />
            </Button>
          </div>

          <div className="flex-1 overflow-y-auto overscroll-contain px-5 py-4 space-y-5">
            {loading ? (
              <div className="flex items-center justify-center py-12 text-xs text-text-3 gap-2">
                <Loader2 className="h-4 w-4 animate-spin" />
                {t('common.loading')}
              </div>
            ) : loadError ? (
              <div className="rounded-md bg-err-soft px-3 py-3 text-xs text-err">
                {loadError}
              </div>
            ) : (
              <>
                {/* Cross-profile Rule Stack shortcut */}
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line-subtle bg-sunken/70 px-3 py-2">
                  <div className="flex items-center gap-2 min-w-0 text-xs text-text-2">
                    <Layers className="h-3.5 w-3.5 shrink-0 text-accent" />
                    <span className="min-w-0">{t('profiles.overridesDrawer.globalBanner')}</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      onClose();
                      navigate('/rules?tab=stack');
                    }}
                    className="inline-flex items-center gap-1 shrink-0 rounded-md px-2 py-1 text-xs font-medium text-accent hover:bg-accent-soft/50 transition-colors cursor-pointer whitespace-nowrap"
                  >
                    <span>{t('profiles.overridesDrawer.globalBannerLink')}</span>
                    <ArrowRight className="h-3 w-3" />
                  </button>
                </div>

                {/* Preset */}
                <section className="space-y-2">
                  <div className="text-xs font-semibold text-text">
                    {t('profiles.overridesDrawer.preset')}
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    <button
                      type="button"
                      aria-pressed={preset === 'balanced'}
                      onClick={() => setPreset('balanced')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'balanced'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="text-xs font-semibold text-text">
                        {t('profiles.overridesDrawer.presetBalanced')}
                      </div>
                      <p className="text-xs text-text-3">
                        {tr(
                          '并发握手、统一测速、基础保活与私网嗅探豁免。',
                          'Concurrent handshake, unified delay, basic keep-alive, and LAN sniffing bypass.',
                        )}
                      </p>
                    </button>
                    <button
                      type="button"
                      aria-pressed={preset === 'long_conn'}
                      onClick={() => setPreset('long_conn')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'long_conn'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="flex items-center justify-between gap-1">
                        <span className="text-xs font-semibold text-text">
                          {t('profiles.overridesDrawer.presetLongConn')}
                        </span>
                        <Badge tone="accent" size="xs">{tr('推荐', 'Recommended')}</Badge>
                      </div>
                      <p className="text-xs text-text-3">
                        {tr(
                          '补充 gRPC 心跳与更严格的 DNS/前置防休眠策略。',
                          'Adds gRPC keep-alive and stricter DNS/proxy anti-idle tuning.',
                        )}
                      </p>
                    </button>
                  </div>
                </section>

                {/* Prepend Custom Routing Rules */}
                <section className="space-y-2.5 border-t border-line-subtle pt-4">
                  <div className="flex items-center justify-between gap-2">
                    <div className="text-xs font-semibold text-text">
                      {t('profiles.overridesDrawer.prependRules')}
                    </div>
                    <Badge tone="neutral" mono size="xs">
                      {prependRules.length}
                    </Badge>
                  </div>
                  <p className="text-xs text-text-3 max-w-[68ch]">
                    {t('profiles.overridesDrawer.prependRulesHint')}
                  </p>

                  <div className="flex items-center gap-2">
                    <input
                      type="text"
                      value={newRuleInput}
                      onChange={(e) => {
                        setNewRuleInput(e.target.value);
                        if (newRuleError) setNewRuleError(null);
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                          e.preventDefault();
                          handleAddPrependRule();
                        }
                      }}
                      placeholder={t('profiles.overridesDrawer.prependRulesPlaceholder')}
                      aria-label={t('profiles.overridesDrawer.prependRules')}
                      className="h-8 flex-1 min-w-0 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint"
                    />
                    <Button
                      type="button"
                      variant="secondary"
                      size="sm"
                      disabled={!newRuleInput.trim()}
                      onClick={handleAddPrependRule}
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t('profiles.overridesDrawer.addRule')}
                    </Button>
                  </div>
                  {newRuleError && <p className="text-micro text-err">{newRuleError}</p>}

                  {prependRules.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-line bg-sunken/50 px-3 py-3 text-xs text-text-faint">
                      {t('profiles.overridesDrawer.prependRulesEmpty')}
                    </div>
                  ) : (
                    <ul className="divide-y divide-line-subtle rounded-lg border border-line bg-sunken/60 max-h-52 overflow-y-auto">
                      {prependRules.map((rule, idx) => (
                        <li
                          key={`${rule}-${idx}`}
                          className="flex items-center justify-between gap-2 px-3 py-2"
                        >
                          <span className="font-mono text-micro text-text-faint tabular-nums shrink-0 w-5">
                            {idx + 1}
                          </span>
                          <code className="font-mono text-xs text-text break-all min-w-0 flex-1">
                            {rule}
                          </code>
                          <div className="flex items-center gap-0.5 shrink-0">
                            <button
                              type="button"
                              disabled={idx === 0}
                              aria-label={tr('上移规则', 'Move rule up')}
                              title={tr('上移', 'Move up')}
                              onClick={() => handleMovePrependRule(idx, -1)}
                              className="inline-flex h-6 w-6 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text transition-colors cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed disabled:hover:bg-transparent disabled:hover:text-text-3"
                            >
                              <ChevronUp className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              disabled={idx === prependRules.length - 1}
                              aria-label={tr('下移规则', 'Move rule down')}
                              title={tr('下移', 'Move down')}
                              onClick={() => handleMovePrependRule(idx, 1)}
                              className="inline-flex h-6 w-6 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text transition-colors cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed disabled:hover:bg-transparent disabled:hover:text-text-3"
                            >
                              <ChevronDown className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              aria-label={t('profiles.overridesDrawer.removeRule')}
                              title={t('profiles.overridesDrawer.removeRule')}
                              onClick={() => handleRemovePrependRule(idx)}
                              className="inline-flex h-6 w-6 items-center justify-center rounded-md text-text-3 hover:bg-err-soft/70 hover:text-err transition-colors cursor-pointer"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </li>
                      ))}
                    </ul>
                  )}
                </section>

                {/* Node Filter Chips */}
                <section className="space-y-3 border-t border-line-subtle pt-4">
                  <div className="text-xs font-semibold text-text">
                    {tr('节点过滤（排除不需要的节点）', 'Node filters (exclude unwanted nodes)')}
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <button
                      type="button"
                      aria-pressed={Boolean(patch.exclude_high_rate)}
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_high_rate: !p.exclude_high_rate }))
                      }
                      className={cn(
                        'h-7 rounded-md border px-3 text-xs font-medium transition-colors cursor-pointer',
                        patch.exclude_high_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      {tr('排除高倍率（≥2x）', 'Exclude high rate (≥2x)')}
                    </button>
                    <button
                      type="button"
                      aria-pressed={Boolean(patch.exclude_low_rate)}
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_low_rate: !p.exclude_low_rate }))
                      }
                      className={cn(
                        'h-7 rounded-md border px-3 text-xs font-medium transition-colors cursor-pointer',
                        patch.exclude_low_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      {tr('排除低倍率（0.x）', 'Exclude low rate (0.x)')}
                    </button>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-xs text-text-3">{tr('排除地区', 'Exclude regions')}</div>
                    <div className="flex flex-wrap gap-1.5">
                      {REGION_CHIPS.map((r) => {
                        const active = (patch.exclude_regions ?? []).includes(r.id);
                        return (
                          <button
                            key={r.id}
                            type="button"
                            aria-pressed={active}
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_regions: toggleInList(p.exclude_regions, r.id),
                              }))
                            }
                            className={cn(
                              'h-7 rounded-md border px-2.5 text-xs transition-colors cursor-pointer',
                              active
                                ? 'border-accent-border bg-selected text-accent font-medium'
                                : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                            )}
                          >
                            {isEn ? r.en : r.zh}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-xs text-text-3">{tr('排除协议', 'Exclude protocols')}</div>
                    <div className="flex flex-wrap gap-1.5">
                      {PROTOCOL_CHIPS.map((pr) => {
                        const active = (patch.exclude_protocols ?? []).includes(pr.id);
                        return (
                          <button
                            key={pr.id}
                            type="button"
                            aria-pressed={active}
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_protocols: toggleInList(p.exclude_protocols, pr.id),
                              }))
                            }
                            className={cn(
                              'h-7 rounded-md border px-2.5 font-mono text-xs transition-colors cursor-pointer',
                              active
                                ? 'border-accent-border bg-selected text-accent font-medium'
                                : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                            )}
                          >
                            {pr.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  {/* Collapsible Advanced Node Filter */}
                  <div className="rounded-lg border border-line-subtle bg-sunken/40 p-3 space-y-3">
                    <button
                      type="button"
                      aria-expanded={advancedFilterExpanded}
                      onClick={() => setAdvancedFilterExpanded((v) => !v)}
                      className="flex w-full items-center justify-between gap-2 text-xs font-semibold text-text-2 hover:text-text cursor-pointer"
                    >
                      <span className="inline-flex items-center gap-1.5">
                        {advancedFilterExpanded ? (
                          <ChevronDown className="h-3.5 w-3.5 text-text-3" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-text-3" />
                        )}
                        {tr('高级节点过滤', 'Advanced node filters')}
                      </span>
                      {advancedFilterCount > 0 && (
                        <Badge tone="accent" mono size="xs">
                          {advancedFilterCount}
                        </Badge>
                      )}
                    </button>

                    {advancedFilterExpanded && (
                      <div className="space-y-3 pt-1 border-t border-line-subtle">
                        {/* extra_exclude */}
                        <div className="space-y-1.5">
                          <div className="text-xs font-medium text-text">
                            {tr('额外排除关键词', 'Extra exclude keywords')}
                          </div>
                          <p className="text-micro text-text-faint">
                            {tr(
                              '按字面关键词匹配节点名称（非正则），命中即从策略组排除。',
                              'Literal substring match against node names (not regex).',
                            )}
                          </p>
                          <div className="flex items-center gap-2">
                            <input
                              type="text"
                              value={newExtraExcludeInput}
                              onChange={(e) => setNewExtraExcludeInput(e.target.value)}
                              onKeyDown={(e) => {
                                if (
                                  e.key === 'Enter' &&
                                  !e.nativeEvent.isComposing &&
                                  e.keyCode !== 229
                                ) {
                                  e.preventDefault();
                                  handleAddPatchListItem(
                                    'extra_exclude',
                                    newExtraExcludeInput,
                                    () => setNewExtraExcludeInput(''),
                                  );
                                }
                              }}
                              placeholder={tr('例如：测试、备用、剩余', 'e.g. trial, backup, quota')}
                              aria-label={tr('额外排除关键词', 'Extra exclude keywords')}
                              className="h-8 flex-1 min-w-0 rounded-md border border-line bg-sunken px-2.5 text-xs text-text placeholder:text-text-faint"
                            />
                            <Button
                              type="button"
                              variant="secondary"
                              size="sm"
                              disabled={!newExtraExcludeInput.trim()}
                              onClick={() =>
                                handleAddPatchListItem(
                                  'extra_exclude',
                                  newExtraExcludeInput,
                                  () => setNewExtraExcludeInput(''),
                                )
                              }
                            >
                              <Plus className="h-3.5 w-3.5" />
                              {tr('添加', 'Add')}
                            </Button>
                          </div>
                          {(patch.extra_exclude?.length ?? 0) > 0 && (
                            <div className="flex flex-wrap gap-1.5">
                              {(patch.extra_exclude ?? []).map((kw) => (
                                <span
                                  key={kw}
                                  className="inline-flex items-center gap-1 rounded-md border border-line bg-raised px-2 py-0.5 font-mono text-micro text-text"
                                >
                                  <span>{kw}</span>
                                  <button
                                    type="button"
                                    aria-label={tr(`移除 ${kw}`, `Remove ${kw}`)}
                                    onClick={() => handleRemovePatchListItem('extra_exclude', kw)}
                                    className="text-text-3 hover:text-err cursor-pointer"
                                  >
                                    <X className="h-3 w-3" />
                                  </button>
                                </span>
                              ))}
                            </div>
                          )}
                        </div>

                        {/* filter_target_groups */}
                        <div className="space-y-1.5">
                          <div className="text-xs font-medium text-text">
                            {tr('限定生效策略组', 'Target proxy groups')}
                          </div>
                          <p className="text-micro text-text-faint">
                            {tr(
                              '留空时默认仅作用于自动测速类策略组；填写后仅过滤指定名称的策略组。',
                              'Leave blank to apply to auto groups only; add names to restrict filtering to specific groups.',
                            )}
                          </p>
                          <div className="flex items-center gap-2">
                            <input
                              type="text"
                              value={newTargetGroupInput}
                              onChange={(e) => setNewTargetGroupInput(e.target.value)}
                              onKeyDown={(e) => {
                                if (
                                  e.key === 'Enter' &&
                                  !e.nativeEvent.isComposing &&
                                  e.keyCode !== 229
                                ) {
                                  e.preventDefault();
                                  handleAddPatchListItem(
                                    'filter_target_groups',
                                    newTargetGroupInput,
                                    () => setNewTargetGroupInput(''),
                                  );
                                }
                              }}
                              placeholder={tr('输入策略组精确名称，如 Auto', 'Exact group name, e.g. Auto')}
                              aria-label={tr('限定生效策略组', 'Target proxy groups')}
                              className="h-8 flex-1 min-w-0 rounded-md border border-line bg-sunken px-2.5 text-xs text-text placeholder:text-text-faint"
                            />
                            <Button
                              type="button"
                              variant="secondary"
                              size="sm"
                              disabled={!newTargetGroupInput.trim()}
                              onClick={() =>
                                handleAddPatchListItem(
                                  'filter_target_groups',
                                  newTargetGroupInput,
                                  () => setNewTargetGroupInput(''),
                                )
                              }
                            >
                              <Plus className="h-3.5 w-3.5" />
                              {tr('添加', 'Add')}
                            </Button>
                          </div>
                          {(patch.filter_target_groups?.length ?? 0) > 0 && (
                            <div className="flex flex-wrap gap-1.5">
                              {(patch.filter_target_groups ?? []).map((group) => (
                                <span
                                  key={group}
                                  className="inline-flex items-center gap-1 rounded-md border border-accent-border bg-accent-soft px-2 py-0.5 font-mono text-micro text-accent"
                                >
                                  <span>{group}</span>
                                  <button
                                    type="button"
                                    aria-label={tr(`移除策略组 ${group}`, `Remove group ${group}`)}
                                    onClick={() =>
                                      handleRemovePatchListItem('filter_target_groups', group)
                                    }
                                    className="text-accent/80 hover:text-err cursor-pointer"
                                  >
                                    <X className="h-3 w-3" />
                                  </button>
                                </span>
                              ))}
                            </div>
                          )}
                        </div>

                        {/* disable_default_info_exclude */}
                        <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                          <div>
                            <div className="text-xs font-medium text-text">
                              {tr('保留默认信息节点', 'Keep default info nodes')}
                            </div>
                            <div className="text-micro text-text-faint">
                              {tr(
                                '开启后不再自动排除剩余流量、到期时间、官网等提示类占位节点。',
                                'Disables automatic exclusion of quota, expiry, and banner placeholder nodes.',
                              )}
                            </div>
                          </div>
                          <Switch.Root
                            checked={Boolean(patch.disable_default_info_exclude)}
                            onCheckedChange={(v) =>
                              setPatch((p) => ({ ...p, disable_default_info_exclude: v }))
                            }
                            aria-label={tr('保留默认信息节点', 'Keep default info nodes')}
                            className={cn(
                              'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                              patch.disable_default_info_exclude
                                ? 'bg-accent border-accent-border'
                                : 'bg-raised border-line-strong',
                            )}
                          >
                            <Switch.Thumb
                              className={cn(
                                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                                patch.disable_default_info_exclude
                                  ? 'translate-x-[18px] bg-on-accent'
                                  : 'translate-x-[2px] bg-text-3',
                              )}
                            />
                          </Switch.Root>
                        </div>
                      </div>
                    )}
                  </div>
                </section>

                {/* Form-level Typed Patch */}
                <section className="space-y-3 border-t border-line-subtle pt-4">
                  <div className="text-xs font-semibold text-text">
                    {tr('表单级参数覆写', 'Typed parameter overrides')}
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <label className="space-y-1">
                      <span className="text-xs text-text-3">
                        {tr('本地代理端口', 'Local proxy port')}
                      </span>
                      <input
                        type="number"
                        min={1024}
                        max={65535}
                        placeholder={tr('留空沿用默认', 'Leave blank for default')}
                        value={patch.mixed_port ?? ''}
                        onChange={(e) =>
                          setPatch((p) => ({
                            ...p,
                            mixed_port: e.target.value ? Math.trunc(Number(e.target.value)) : undefined,
                          }))
                        }
                        className="h-8 w-full rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums placeholder:text-text-faint"
                      />
                    </label>
                    <div className="space-y-1">
                      <span className="block text-xs text-text-3">
                        {tr('内核日志级别', 'Kernel log level')}
                      </span>
                      <Select
                        value={patch.log_level ?? ''}
                        onValueChange={(val) =>
                          setPatch((p) => ({
                            ...p,
                            log_level: val ? (val as LogLevel) : undefined,
                          }))
                        }
                        options={logLevelOptions}
                        size="sm"
                        ariaLabel={tr('内核日志级别', 'Kernel log level')}
                        placeholder={tr('沿用预设', 'Use preset')}
                      />
                    </div>
                  </div>

                  <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                    <div>
                      <div className="text-xs font-medium text-text">
                        {tr('允许局域网连接', 'Allow LAN connections')}
                      </div>
                      <div className="text-xs text-text-faint">
                        {tr(
                          '开启后同局域网设备可接入本地代理端口',
                          'Allows devices on the same LAN to connect to the local proxy port',
                        )}
                      </div>
                    </div>
                    <Switch.Root
                      checked={Boolean(patch.allow_lan)}
                      onCheckedChange={(v) => setPatch((p) => ({ ...p, allow_lan: v }))}
                      aria-label={tr('允许局域网连接', 'Allow LAN connections')}
                      className={cn(
                        'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                        patch.allow_lan
                          ? 'bg-accent border-accent-border'
                          : 'bg-raised border-line-strong',
                      )}
                    >
                      <Switch.Thumb
                        className={cn(
                          'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                          patch.allow_lan
                            ? 'translate-x-[18px] bg-on-accent'
                            : 'translate-x-[2px] bg-text-3',
                        )}
                      />
                    </Switch.Root>
                  </div>

                  <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                    <div>
                      <div className="text-xs font-medium text-text">
                        {tr('启用 IPv6 路由', 'Enable IPv6 routing')}
                      </div>
                      <div className="text-xs text-text-faint">
                        {tr(
                          '如遇双栈泄漏或连接异常建议保持关闭',
                          'Keep disabled if you see dual-stack leaks or connectivity drops',
                        )}
                      </div>
                    </div>
                    <Switch.Root
                      checked={Boolean(patch.ipv6)}
                      onCheckedChange={(v) => setPatch((p) => ({ ...p, ipv6: v }))}
                      aria-label={tr('启用 IPv6 路由', 'Enable IPv6 routing')}
                      className={cn(
                        'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                        patch.ipv6
                          ? 'bg-accent border-accent-border'
                          : 'bg-raised border-line-strong',
                      )}
                    >
                      <Switch.Thumb
                        className={cn(
                          'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                          patch.ipv6
                            ? 'translate-x-[18px] bg-on-accent'
                            : 'translate-x-[2px] bg-text-3',
                        )}
                      />
                    </Switch.Root>
                  </div>
                </section>

                {/* Raw YAML Merge folded under Advanced */}
                <section className="border-t border-line-subtle pt-4 space-y-2.5">
                  <button
                    type="button"
                    aria-expanded={yamlExpanded}
                    onClick={() => setYamlExpanded((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-xs font-semibold text-text-2 hover:text-text cursor-pointer"
                  >
                    {yamlExpanded ? (
                      <ChevronDown className="h-3.5 w-3.5 text-text-3" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 text-text-3" />
                    )}
                    {t('profiles.overridesDrawer.customYaml')}
                  </button>
                  {yamlExpanded && (
                    <div className="space-y-1.5">
                      <p className="text-xs text-text-faint max-w-[68ch]">
                        {tr(
                          '按 name 深度合并至基础配置；保存时将执行安全不变量校验，失败会自动回滚。',
                          'Deep-merged by name into the base profile. Safety invariants are checked on save with automatic rollback.',
                        )}
                      </p>
                      <textarea
                        rows={8}
                        value={customYaml}
                        onChange={(e) => setCustomYaml(e.target.value)}
                        placeholder={tr(
                          '# 使用 prepend-rules / append-rules 增补规则（勿直接用 rules: 覆盖整表）\nprepend-rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n# append-rules:\n#   - DOMAIN-SUFFIX,internal.local,DIRECT',
                          '# Use prepend-rules / append-rules (avoid rules:, which replaces the entire stack)\nprepend-rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n# append-rules:\n#   - DOMAIN-SUFFIX,internal.local,DIRECT',
                        )}
                        className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                      />
                    </div>
                  )}
                </section>

                {error && (
                  <div className="rounded-md bg-err-soft px-3 py-2 text-xs text-err">
                    {error}
                  </div>
                )}
              </>
            )}
          </div>

          <div className="border-t border-line-subtle bg-sunken/70 px-5 py-3 shrink-0 space-y-2.5">
            {confirmDiscardOpen ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/60 px-3 py-2">
                <span className="text-xs font-medium text-warn tabular-nums">
                  {t('profiles.overridesDrawer.unsavedTitle')} ({dirtyCount})
                </span>
                <div className="flex items-center gap-2">
                  <Button
                    variant="secondary"
                    size="xs"
                    onClick={() => setConfirmDiscardOpen(false)}
                    className="h-7 px-2.5 text-xs"
                  >
                    {tr('继续编辑', 'Keep editing')}
                  </Button>
                  <Button
                    variant="danger"
                    size="xs"
                    onClick={() => {
                      setConfirmDiscardOpen(false);
                      onClose();
                    }}
                    className="h-7 px-2.5 text-xs"
                  >
                    {t('common.discard')}
                  </Button>
                </div>
              </div>
            ) : isDirty ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/45 px-3 py-1.5">
                <span className="text-xs font-medium text-warn tabular-nums">
                  {t('common.unsavedCount', { count: dirtyCount })}
                </span>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={saving}
                  onClick={handleDiscardDraft}
                  className="h-7 px-2.5 text-xs text-text-2 hover:text-text"
                >
                  {t('common.discard')}
                </Button>
              </div>
            ) : null}

            <div className="flex items-center justify-end gap-2">
              <Button variant="ghost" size="sm" disabled={saving} onClick={requestClose}>
                {t('common.cancel')}
              </Button>
              <Button
                variant="secondary"
                size="sm"
                loading={savingAction === 'save'}
                disabled={saving || loading || Boolean(loadError)}
                onClick={() => void handleSave(false)}
              >
                {t('common.saveOnly')}
              </Button>
              <Button
                variant="solid"
                size="sm"
                loading={savingAction === 'apply'}
                disabled={saving || loading || Boolean(loadError)}
                onClick={() => void handleSave(true)}
              >
                <Save className="h-3.5 w-3.5" />
                {t('common.applyNow')}
              </Button>
            </div>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
