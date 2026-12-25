import { useCallback, useEffect, useMemo, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { toast } from 'sonner';
import {
  AlertTriangle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  Bot,
  Code2,
  Globe,
  MessageSquare,
  Plus,
  ShieldBan,
  Sparkles,
  Trash2,
  Tv,
} from 'lucide-react';
import { api } from '../../api';
import { useI18n, type TranslationKey } from '../../i18n';
import type {
  DanglingRule,
  ManagedModuleInfo,
  ProxyGroup,
  RuleStackResponse,
  RuleTemplateConfig,
} from '../../types';
import { cn } from '../../lib/format';
import { parseRuleLine } from '../../lib/rules';
import {
  Badge,
  Button,
  Panel,
  PanelHeader,
  SegmentedSwitch,
  Select,
  StatusBanner,
} from '../../components/ui';
import {
  DEFAULT_TEMPLATE_CONFIG,
  actionBadgeTone,
  templateConfigEqual,
} from './ruleMeta';

type QuickRuleType = 'DOMAIN-SUFFIX' | 'DOMAIN' | 'DOMAIN-KEYWORD' | 'IP-CIDR' | 'PROCESS-NAME';
type ManagedModuleId = 'ai' | 'dev' | 'streaming' | 'im' | 'ads_block' | 'china_direct';

const QUICK_RULE_TYPE_OPTIONS: ReadonlyArray<{ value: QuickRuleType; label: string }> = [
  { value: 'DOMAIN-SUFFIX', label: 'DOMAIN-SUFFIX' },
  { value: 'DOMAIN', label: 'DOMAIN' },
  { value: 'DOMAIN-KEYWORD', label: 'DOMAIN-KEYWORD' },
  { value: 'IP-CIDR', label: 'IP-CIDR' },
  { value: 'PROCESS-NAME', label: 'PROCESS-NAME' },
];

const MANAGED_MODULES_META: ReadonlyArray<{
  id: ManagedModuleId;
  configKey: keyof Omit<RuleTemplateConfig, 'ruleset_mirror'>;
  titleKey: TranslationKey;
  descKey: TranslationKey;
  defaultTarget: string;
  icon: typeof Bot;
}> = [
  {
    id: 'ai',
    configKey: 'enable_ai',
    titleKey: 'rules.module.ai.title',
    descKey: 'rules.module.ai.desc',
    defaultTarget: 'AI Services',
    icon: Bot,
  },
  {
    id: 'dev',
    configKey: 'enable_dev',
    titleKey: 'rules.module.dev.title',
    descKey: 'rules.module.dev.desc',
    defaultTarget: 'Dev & Code',
    icon: Code2,
  },
  {
    id: 'streaming',
    configKey: 'enable_streaming',
    titleKey: 'rules.module.streaming.title',
    descKey: 'rules.module.streaming.desc',
    defaultTarget: 'Streaming',
    icon: Tv,
  },
  {
    id: 'im',
    configKey: 'enable_im',
    titleKey: 'rules.module.im.title',
    descKey: 'rules.module.im.desc',
    defaultTarget: 'Messaging',
    icon: MessageSquare,
  },
  {
    id: 'ads_block',
    configKey: 'enable_ads_block',
    titleKey: 'rules.module.ads_block.title',
    descKey: 'rules.module.ads_block.desc',
    defaultTarget: 'REJECT',
    icon: ShieldBan,
  },
  {
    id: 'china_direct',
    configKey: 'enable_china_direct',
    titleKey: 'rules.module.china_direct.title',
    descKey: 'rules.module.china_direct.desc',
    defaultTarget: 'DIRECT',
    icon: Globe,
  },
];

export interface RulesStackTabProps {
  stack: RuleStackResponse | null;
  stackLoading: boolean;
  stackError: string | null;
  stackRevision: number;
  proxyGroups: ProxyGroup[];
  onStackChange: (nextStack: RuleStackResponse | ((prev: RuleStackResponse | null) => RuleStackResponse | null), syncDraft?: boolean) => void;
  onReloadStack: () => void;
  onReloadRules: () => void;
  onOpenLiveTab: () => void;
  onRefresh?: () => void;
}

export function RulesStackTab({
  stack,
  stackLoading,
  stackError,
  stackRevision,
  proxyGroups,
  onStackChange,
  onReloadStack,
  onReloadRules,
  onOpenLiveTab,
  onRefresh,
}: RulesStackTabProps) {
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  // Global rule quick-add state
  const [newRuleType, setNewRuleType] = useState<QuickRuleType>('DOMAIN-SUFFIX');
  const [newRuleTarget, setNewRuleTarget] = useState('');
  const [newRuleAction, setNewRuleAction] = useState('DIRECT');
  const [globalSaving, setGlobalSaving] = useState(false);
  const [repairingGlobal, setRepairingGlobal] = useState(false);

  // Managed template draft state
  const [draftTemplate, setDraftTemplate] = useState<'preserve' | 'starline_standard'>(
    stack?.rule_template ?? 'preserve',
  );
  const [draftConfig, setDraftConfig] = useState<RuleTemplateConfig>({
    ...DEFAULT_TEMPLATE_CONFIG,
    ...(stack?.template_config ?? {}),
  });
  const [templateSaving, setTemplateSaving] = useState(false);

  const syncDraftFromStack = useCallback((nextStack: RuleStackResponse) => {
    setDraftTemplate(nextStack.rule_template ?? 'preserve');
    setDraftConfig({
      ...DEFAULT_TEMPLATE_CONFIG,
      ...(nextStack.template_config ?? {}),
    });
  }, []);

  useEffect(() => {
    if (stack) {
      syncDraftFromStack(stack);
    }
    // Intentionally sync only when parent bumps stackRevision (fresh server stack response),
    // so global_rules-only fallback updates do not clobber unsaved L2 draft edits.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stackRevision, syncDraftFromStack]);

  const actionOptions = useMemo(() => {
    const visible = proxyGroups.filter((g) => !g.hidden && g.name);
    const business = visible.filter((g) => g.tier === 'business');
    const sourceGroups = business.length > 0 ? business : visible;
    const seen = new Set<string>(['DIRECT', 'REJECT']);
    const opts = [
      { value: 'DIRECT', label: 'DIRECT' },
      { value: 'REJECT', label: 'REJECT' },
    ];
    for (const g of sourceGroups) {
      if (seen.has(g.name)) continue;
      seen.add(g.name);
      opts.push({ value: g.name, label: g.name });
    }
    return opts;
  }, [proxyGroups]);

  const managedModuleMap = useMemo(() => {
    const map = new Map<string, ManagedModuleInfo>();
    for (const m of stack?.managed_modules ?? []) {
      map.set(m.id, m);
    }
    return map;
  }, [stack?.managed_modules]);

  const danglingGlobalRules = useMemo<DanglingRule[]>(
    () => stack?.dangling_global_rules ?? [],
    [stack?.dangling_global_rules],
  );

  const danglingRuleMap = useMemo(() => {
    const map = new Map<number, DanglingRule>();
    for (const item of danglingGlobalRules) {
      map.set(item.index, item);
    }
    return map;
  }, [danglingGlobalRules]);

  const missingGroupsSummary = useMemo(() => {
    const unique: string[] = [];
    const seen = new Set<string>();
    for (const item of danglingGlobalRules) {
      const target = item.missing_target?.trim();
      if (!target || seen.has(target)) continue;
      seen.add(target);
      unique.push(target);
    }
    const shown = unique.slice(0, 3);
    const sep = locale === 'en-US' ? ', ' : '、';
    if (unique.length > 3) {
      return `${shown.join(sep)} ${t('rules.global.danglingMore', { count: unique.length - 3 })}`;
    }
    return shown.join(sep);
  }, [danglingGlobalRules, locale, t]);

  const templateDirty = useMemo(() => {
    if (!stack) return false;
    const baseCfg: RuleTemplateConfig = {
      ...DEFAULT_TEMPLATE_CONFIG,
      ...(stack.template_config ?? {}),
    };
    return draftTemplate !== stack.rule_template || !templateConfigEqual(draftConfig, baseCfg);
  }, [stack, draftTemplate, draftConfig]);

  const mirrorOptions = useMemo(
    () => [
      { value: 'jsdelivr', label: t('rules.managed.mirrorJsdelivr') },
      { value: 'github', label: t('rules.managed.mirrorGithub') },
    ],
    [t],
  );

  const saveGlobalRules = useCallback(
    async (nextRules: string[]) => {
      setGlobalSaving(true);
      try {
        const res = await api.updateGlobalRules({ rules: nextRules, apply: true });
        if (res.stack) {
          onStackChange(res.stack, true);
        } else {
          onStackChange(
            (prev) => (prev ? { ...prev, global_rules: res.global_rules ?? nextRules } : prev),
            false,
          );
        }
        if (res.reload_error) {
          toast.warning(t('rules.global.savedNoReload', { error: res.reload_error }), {
            duration: 6000,
          });
        } else {
          toast.success(t('rules.global.saved'), { duration: 4000 });
        }
        onReloadRules();
        onRefresh?.();
        return true;
      } catch (err) {
        toast.error(
          t('rules.global.saveFailed', { error: err instanceof Error ? err.message : String(err) }),
          { duration: 6000 },
        );
        return false;
      } finally {
        setGlobalSaving(false);
      }
    },
    [onReloadRules, onRefresh, onStackChange, t],
  );

  const handleAddGlobalRule = async () => {
    const target = newRuleTarget.trim();
    if (!target || !stack) return;
    const ruleLine = `${newRuleType},${target},${newRuleAction}`;
    const existing = stack.global_rules ?? [];
    if (existing.includes(ruleLine)) {
      setNewRuleTarget('');
      return;
    }
    const ok = await saveGlobalRules([ruleLine, ...existing]);
    if (ok) setNewRuleTarget('');
  };

  const handleMoveGlobalRule = (index: number, delta: -1 | 1) => {
    if (!stack) return;
    const next = [...(stack.global_rules ?? [])];
    const swapIdx = index + delta;
    if (swapIdx < 0 || swapIdx >= next.length) return;
    [next[index], next[swapIdx]] = [next[swapIdx], next[index]];
    void saveGlobalRules(next);
  };

  const handleRemoveGlobalRule = (index: number) => {
    if (!stack) return;
    const next = (stack.global_rules ?? []).filter((_, idx) => idx !== index);
    void saveGlobalRules(next);
  };

  const handleRepairGlobalRules = useCallback(async () => {
    setRepairingGlobal(true);
    try {
      const res = await api.repairGlobalRules({});
      if (res.stack) {
        onStackChange(res.stack, true);
      } else {
        onReloadStack();
      }
      if (res.repaired_count <= 0) {
        toast.info(t('rules.global.repairedNone'), { duration: 4000 });
      } else if (res.reload_error) {
        toast.warning(
          t('rules.global.repairedNoReload', {
            count: res.repaired_count,
            target: res.target_group,
            error: res.reload_error,
          }),
          { duration: 6000 },
        );
      } else {
        toast.success(
          t('rules.global.repaired', {
            count: res.repaired_count,
            target: res.target_group,
          }),
          { duration: 4500 },
        );
      }
      onReloadRules();
      onRefresh?.();
    } catch (err) {
      toast.error(
        t('rules.global.repairFailed', {
          error: err instanceof Error ? err.message : String(err),
        }),
        { duration: 6000 },
      );
    } finally {
      setRepairingGlobal(false);
    }
  }, [onReloadRules, onReloadStack, onRefresh, onStackChange, t]);

  const saveRuleTemplate = useCallback(
    async (nextTemplate: 'preserve' | 'starline_standard', nextConfig: RuleTemplateConfig) => {
      setTemplateSaving(true);
      try {
        const res = await api.updateRuleTemplate({
          profile_id: stack?.active_profile_id || undefined,
          rule_template: nextTemplate,
          enable_ai: nextConfig.enable_ai,
          enable_dev: nextConfig.enable_dev,
          enable_streaming: nextConfig.enable_streaming,
          enable_im: nextConfig.enable_im,
          enable_ads_block: nextConfig.enable_ads_block,
          enable_china_direct: nextConfig.enable_china_direct,
          ruleset_mirror: nextConfig.ruleset_mirror,
          apply: true,
        });
        if (res.stack) {
          onStackChange(res.stack, true);
        }
        if (res.reload_error) {
          toast.warning(t('rules.managed.savedNoReload', { error: res.reload_error }), {
            duration: 6000,
          });
        } else {
          toast.success(t('rules.managed.saved'), { duration: 4000 });
        }
        onReloadRules();
        onRefresh?.();
      } catch (err) {
        toast.error(
          t('rules.managed.saveFailed', { error: err instanceof Error ? err.message : String(err) }),
          { duration: 6000 },
        );
      } finally {
        setTemplateSaving(false);
      }
    },
    [onReloadRules, onRefresh, onStackChange, stack?.active_profile_id, t],
  );

  const handleRevertTemplate = () => {
    if (stack) syncDraftFromStack(stack);
  };

  const shapeKindLabel = useMemo(() => {
    const kind = stack?.profile_shape?.kind;
    if (kind === 'curated') return t('rules.base.shapeCurated');
    if (kind === 'raw_nodes') return t('rules.base.shapeRaw');
    if (kind === 'minimal') return t('rules.base.shapeMinimal');
    return null;
  }, [stack?.profile_shape?.kind, t]);

  const showSmartHint = Boolean(
    stack?.profile_shape?.suggest_managed_rules && stack.rule_template === 'preserve',
  );

  return (
    <div className="space-y-4 min-w-0">
      {stackError && (
        <StatusBanner
          tone="warn"
          icon={<AlertTriangle className="h-5 w-5" />}
          title={pick('无法加载规则编排栈', 'Unable to load rule stack')}
          summary={stackError}
          actions={
            <Button variant="secondary" size="xs" onClick={onReloadStack}>
              {t('common.retry')}
            </Button>
          }
        />
      )}

      {/* Smart Raw-Node Profile Hint Banner */}
      {showSmartHint && stack?.profile_shape && (
        <StatusBanner
          tone="info"
          icon={<Sparkles className="h-5 w-5" />}
          title={t('rules.stack.hintTitle')}
          summary={t('rules.stack.hintSummary', {
            usable: stack.profile_shape.usable_proxy_count,
            regions: stack.profile_shape.regions?.length ?? 0,
          })}
          actions={
            <Button
              variant="solid"
              size="sm"
              loading={templateSaving}
              onClick={() => void saveRuleTemplate('starline_standard', draftConfig)}
            >
              <Sparkles className="h-3.5 w-3.5" />
              {t('rules.stack.hintAction')}
            </Button>
          }
        />
      )}

      {/* Layer 1: Global User Top Rules */}
      <Panel className="h-auto gap-3.5" padding="md">
        <PanelHeader
          icon={<Badge tone="accent" size="xs" mono>L1</Badge>}
          title={t('rules.global.title')}
          subtitle={t('rules.global.subtitle')}
          meta={
            <Badge tone="neutral" size="xs" mono>
              {stack?.global_rules?.length ?? 0}
            </Badge>
          }
        />

        {danglingGlobalRules.length > 0 && (
          <StatusBanner
            tone="warn"
            icon={<AlertTriangle className="h-5 w-5" />}
            title={t('rules.global.danglingTitle', { count: danglingGlobalRules.length })}
            summary={t('rules.global.danglingSummary', {
              groups: missingGroupsSummary || '—',
            })}
            actions={
              <Button
                variant="secondary"
                size="xs"
                loading={repairingGlobal}
                disabled={globalSaving}
                onClick={() => void handleRepairGlobalRules()}
              >
                {t('rules.global.danglingRepair')}
              </Button>
            }
          />
        )}

        {/* Inline Quick-Add Bar */}
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void handleAddGlobalRule();
          }}
          className="flex flex-wrap items-center gap-2"
        >
          <Select
            value={newRuleType}
            onValueChange={(v) => setNewRuleType(v as QuickRuleType)}
            options={QUICK_RULE_TYPE_OPTIONS}
            ariaLabel={t('rules.col.type')}
            size="md"
            className="min-w-[152px] font-mono"
          />
          <input
            type="text"
            value={newRuleTarget}
            onChange={(e) => setNewRuleTarget(e.target.value)}
            placeholder={t('rules.global.targetPlaceholder')}
            className="h-8 flex-1 min-w-[200px] rounded-md border border-line bg-overlay/25 px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
          />
          <Select
            value={newRuleAction}
            onValueChange={setNewRuleAction}
            options={actionOptions}
            ariaLabel={t('rules.col.proxy')}
            size="md"
            className="min-w-[136px] max-w-[220px]"
          />
          <Button
            type="submit"
            variant="primary"
            size="sm"
            loading={globalSaving}
            disabled={!stack || repairingGlobal || !newRuleTarget.trim()}
          >
            <Plus className="h-3.5 w-3.5" />
            {t('rules.global.addBtn')}
          </Button>
        </form>

        {/* Editable Global Rules List */}
        {stackLoading && !stack ? (
          <div className="space-y-2">
            {[0, 1].map((i) => (
              <div key={i} className="h-10 rounded-lg bg-sunken animate-pulse" />
            ))}
          </div>
        ) : (stack?.global_rules?.length ?? 0) === 0 ? (
          <div className="rounded-lg border border-line-subtle starline-glass-trough px-3.5 py-5 text-center text-xs text-text-3">
            {t('rules.global.empty')}
          </div>
        ) : (
          <ul className="divide-y divide-line-subtle rounded-lg border border-line-subtle starline-glass-trough overflow-hidden">
            {(stack?.global_rules ?? []).map((rawRule, idx) => {
              const parsed = parseRuleLine(rawRule);
              const total = stack?.global_rules?.length ?? 0;
              const dangling = danglingRuleMap.get(idx);
              return (
                <li
                  key={`${rawRule}-${idx}`}
                  className={cn(
                    'flex flex-wrap items-center gap-2 px-3 py-2 text-xs hover:bg-hover/35 transition-colors',
                    dangling && 'bg-warn-soft/20',
                  )}
                >
                  <span className="w-6 shrink-0 font-mono text-micro text-text-faint tabular-nums">
                    {idx + 1}
                  </span>
                  <Badge tone="neutral" size="xs" mono>
                    {parsed.type}
                  </Badge>
                  <span className="flex-1 min-w-[140px] font-mono text-xs text-text break-all">
                    {parsed.target || '—'}
                  </span>
                  {parsed.extra && (
                    <span className="font-mono text-micro text-text-3">{parsed.extra}</span>
                  )}
                  {dangling && (
                    <Badge
                      tone="warn"
                      size="xs"
                      title={t('rules.global.danglingBadgeTitle', {
                        missing: dangling.missing_target,
                        suggested: dangling.suggested_group,
                      })}
                    >
                      <AlertTriangle className="h-3 w-3" />
                      {t('rules.global.danglingBadge')}
                    </Badge>
                  )}
                  {parsed.action && (
                    <Badge tone={dangling ? 'warn' : actionBadgeTone(parsed.action)} size="xs" mono>
                      {parsed.action}
                    </Badge>
                  )}
                  <div className="flex items-center gap-1 shrink-0">
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={globalSaving || repairingGlobal || idx === 0}
                      onClick={() => handleMoveGlobalRule(idx, -1)}
                      aria-label={t('rules.global.moveUp')}
                      title={t('rules.global.moveUp')}
                      className="w-6 px-0"
                    >
                      <ArrowUp className="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={globalSaving || repairingGlobal || idx === total - 1}
                      onClick={() => handleMoveGlobalRule(idx, 1)}
                      aria-label={t('rules.global.moveDown')}
                      title={t('rules.global.moveDown')}
                      className="w-6 px-0"
                    >
                      <ArrowDown className="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="xs"
                      disabled={globalSaving || repairingGlobal}
                      onClick={() => handleRemoveGlobalRule(idx)}
                      aria-label={t('rules.global.remove')}
                      title={t('rules.global.remove')}
                      className="w-6 px-0 hover:text-err"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </li>
              );
            })}
          </ul>
        )}

        {(stack?.profile_prepend_rules?.length ?? 0) > 0 && (
          <p className="text-micro text-text-3">
            {t('rules.global.profilePrependNote', {
              count: stack!.profile_prepend_rules.length,
            })}
          </p>
        )}
      </Panel>

      {/* Layer 2: Starline Managed Rulesets */}
      <Panel className="h-auto gap-4" padding="md">
        <PanelHeader
          icon={<Badge tone="info" size="xs" mono>L2</Badge>}
          title={t('rules.managed.title')}
          subtitle={t('rules.managed.subtitle')}
          actions={
            <SegmentedSwitch<'preserve' | 'starline_standard'>
              value={draftTemplate}
              onChange={setDraftTemplate}
              disabled={!stack || templateSaving}
              ariaLabel={t('rules.managed.title')}
              size="sm"
              options={[
                { value: 'preserve', label: t('rules.managed.modePreserve') },
                { value: 'starline_standard', label: t('rules.managed.modeStandard') },
              ]}
            />
          }
        />

        {draftTemplate === 'preserve' ? (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line-subtle starline-glass-trough px-4 py-3.5">
            <div className="space-y-1 min-w-0 flex-1">
              <div className="text-xs font-semibold text-text">
                {t('rules.managed.preserveTitle')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {t('rules.managed.preserveDesc')}
              </p>
            </div>
            <Button
              variant="secondary"
              size="sm"
              disabled={!stack || templateSaving}
              onClick={() => setDraftTemplate('starline_standard')}
            >
              <Sparkles className="h-3.5 w-3.5 text-accent" />
              {t('rules.managed.previewStandard')}
            </Button>
          </div>
        ) : (
          <div className="space-y-3.5">
            {/* Mirror selector */}
            <div className="flex flex-wrap items-center justify-between gap-2.5">
              <span className="text-xs font-medium text-text-2">
                {t('rules.managed.mirrorLabel')}
              </span>
              <Select
                value={draftConfig.ruleset_mirror}
                onValueChange={(v) =>
                  setDraftConfig((prev) => ({
                    ...prev,
                    ruleset_mirror: v === 'github' ? 'github' : 'jsdelivr',
                  }))
                }
                options={mirrorOptions}
                ariaLabel={t('rules.managed.mirrorLabel')}
                size="sm"
                className="min-w-[196px]"
              />
            </div>

            {/* 2x3 Module Cards Grid */}
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
              {MANAGED_MODULES_META.map((mod) => {
                const Icon = mod.icon;
                const enabled = Boolean(draftConfig[mod.configKey]);
                const info = managedModuleMap.get(mod.id);
                const targetGroup = info?.target_group || mod.defaultTarget;
                const providerCount = info?.providers?.length ?? 0;
                const patchCount = info?.builtin_patch_count ?? 0;
                return (
                  <div
                    key={mod.id}
                    className={cn(
                      'flex flex-col justify-between gap-2.5 rounded-lg border p-3 transition-colors',
                      enabled
                        ? 'border-accent-border/60 bg-accent-soft/20'
                        : 'border-line-subtle starline-glass-trough opacity-80',
                    )}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex items-start gap-2 min-w-0">
                        <span
                          className={cn(
                            'mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md border',
                            enabled
                              ? 'border-accent-border/60 bg-accent-soft/50 text-accent'
                              : 'border-line-subtle bg-overlay/25 text-text-3',
                          )}
                        >
                          <Icon className="h-3.5 w-3.5" />
                        </span>
                        <div className="min-w-0 space-y-0.5">
                          <div className="text-xs font-semibold text-text cjk-truncate">
                            {t(mod.titleKey)}
                          </div>
                          <p className="text-micro text-text-3 leading-relaxed">
                            {t(mod.descKey)}
                          </p>
                        </div>
                      </div>

                      <Switch.Root
                        checked={enabled}
                        disabled={templateSaving}
                        onCheckedChange={(checked) =>
                          setDraftConfig((prev) => ({
                            ...prev,
                            [mod.configKey]: checked,
                          }))
                        }
                        aria-label={t(mod.titleKey)}
                        className={cn(
                          'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                          enabled
                            ? 'bg-accent border-accent-border'
                            : 'bg-hover/35 border-line-strong',
                        )}
                      >
                        <Switch.Thumb
                          className={cn(
                            'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                            enabled ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
                          )}
                        />
                      </Switch.Root>
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-1.5 border-t border-line-subtle/60 pt-2 text-micro text-text-3">
                      <Badge tone={enabled ? 'neutral' : 'neutral'} size="xs" mono>
                        {t('rules.managed.targetGroup', { group: targetGroup })}
                      </Badge>
                      <span className="font-mono tabular-nums text-text-faint">
                        {t('rules.managed.metaCount', {
                          providers: providerCount,
                          patches: patchCount,
                        })}
                      </span>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}

        {/* Local Dirty Save Bar */}
        {templateDirty && (
          <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-lg border border-accent-border/60 bg-accent-soft/25 px-3.5 py-2.5">
            <span className="text-xs font-medium text-text">
              {t('common.unsavedChanges')}
            </span>
            <div className="flex items-center gap-2">
              <Button
                variant="ghost"
                size="xs"
                disabled={templateSaving}
                onClick={handleRevertTemplate}
              >
                {t('rules.managed.revert')}
              </Button>
              <Button
                variant="primary"
                size="xs"
                loading={templateSaving}
                onClick={() => void saveRuleTemplate(draftTemplate, draftConfig)}
              >
                {t('rules.managed.saveApply')}
              </Button>
            </div>
          </div>
        )}
      </Panel>

      {/* Layer 3: Compact Profile Base / Fallback Summary */}
      <Panel className="h-auto gap-2.5" padding="sm">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <Badge tone="neutral" size="xs" mono>L3</Badge>
            <span className="text-xs font-semibold text-text cjk-label">
              {t('rules.base.title')}
            </span>
            {stack?.active_profile_name && (
              <span className="font-mono text-xs text-text-2 cjk-truncate">
                {stack.active_profile_name}
              </span>
            )}
            {shapeKindLabel && (
              <Badge
                tone={stack?.profile_shape?.kind === 'raw_nodes' ? 'warn' : 'ok'}
                size="xs"
              >
                {shapeKindLabel}
              </Badge>
            )}
          </div>

          <Button
            variant="secondary"
            size="xs"
            onClick={onOpenLiveTab}
          >
            {t('rules.base.openLive')}
            <ArrowRight className="h-3 w-3" />
          </Button>
        </div>

        {stack?.profile_shape ? (
          <p className="text-xs text-text-3 font-mono tabular-nums">
            {t('rules.base.stats', {
              proxies: stack.profile_shape.proxy_count,
              usable: stack.profile_shape.usable_proxy_count,
              regions: stack.profile_shape.regions?.length ?? 0,
              groups: stack.profile_shape.group_count,
              rules: stack.profile_shape.rule_count,
            })}
          </p>
        ) : (
          <p className="text-xs text-text-3">{t('rules.base.noProfile')}</p>
        )}
      </Panel>
    </div>
  );
}
