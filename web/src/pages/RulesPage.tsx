import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { useVirtualizer } from '@tanstack/react-virtual';
import * as Switch from '@radix-ui/react-switch';
import { toast } from 'sonner';
import {
  AlertTriangle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ArrowUpRight,
  Bot,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Code2,
  Database,
  Globe,
  Layers,
  ListFilter,
  MessageSquare,
  Play,
  Plus,
  RefreshCw,
  Search,
  ShieldBan,
  Sparkles,
  Trash2,
  Tv,
  X,
} from 'lucide-react';
import { api } from '../api';
import { useI18n, type TranslationKey } from '../i18n';
import type {
  ActiveConnection,
  DanglingRule,
  ManagedModuleInfo,
  ProxyGroup,
  RuleDiff,
  RuleEntry,
  RuleMatchResult,
  RuleProviderInfo,
  RuleSourceLayer,
  RuleStackResponse,
  RuleTemplateConfig,
} from '../types';
import { cn, formatRelativeTime } from '../lib/format';
import {
  Badge,
  type BadgeTone,
  Button,
  ChainBreadcrumb,
  Panel,
  PanelHeader,
  SegmentedSwitch,
  Select,
  StatusBanner,
} from '../components/ui';

export interface RulesPageProps {
  hostFilterChips?: string[];
  activeConns?: ActiveConnection[];
  proxyGroups?: ProxyGroup[];
  onRefresh?: () => void;
}

type RulesTab = 'stack' | 'live' | 'simulate';
type QuickRuleType = 'DOMAIN-SUFFIX' | 'DOMAIN' | 'DOMAIN-KEYWORD' | 'IP-CIDR' | 'PROCESS-NAME';
type ManagedModuleId = 'ai' | 'dev' | 'streaming' | 'im' | 'ads_block' | 'china_direct';

const RULES_TABS = new Set<RulesTab>(['stack', 'live', 'simulate']);
const REDACTED_ADDR_RE = /\[(?:IP|IPv6|REDACTED)\](?:\/\d+)?/i;
const TERMINAL_PROXIES = new Set(['DIRECT', 'REJECT', 'REJECT-DROP', 'PASS']);
const SIM_NETWORK_OPTIONS = [
  { value: 'tcp', label: 'tcp' },
  { value: 'udp', label: 'udp' },
] as const;

const QUICK_RULE_TYPE_OPTIONS: ReadonlyArray<{ value: QuickRuleType; label: string }> = [
  { value: 'DOMAIN-SUFFIX', label: 'DOMAIN-SUFFIX' },
  { value: 'DOMAIN', label: 'DOMAIN' },
  { value: 'DOMAIN-KEYWORD', label: 'DOMAIN-KEYWORD' },
  { value: 'IP-CIDR', label: 'IP-CIDR' },
  { value: 'PROCESS-NAME', label: 'PROCESS-NAME' },
];

const SOURCE_LAYER_ORDER: ReadonlyArray<RuleSourceLayer> = [
  'global',
  'profile_override',
  'managed_patch',
  'managed_ruleset',
  'profile_base',
];

const SOURCE_LAYER_TONE: Record<RuleSourceLayer, BadgeTone> = {
  global: 'accent',
  profile_override: 'info',
  managed_patch: 'warn',
  managed_ruleset: 'drift',
  profile_base: 'neutral',
};

const SOURCE_LAYER_LABEL_KEYS: Record<RuleSourceLayer, TranslationKey> = {
  global: 'rules.layer.global',
  profile_override: 'rules.layer.profile_override',
  managed_patch: 'rules.layer.managed_patch',
  managed_ruleset: 'rules.layer.managed_ruleset',
  profile_base: 'rules.layer.profile_base',
};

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

const DEFAULT_TEMPLATE_CONFIG: RuleTemplateConfig = {
  enable_ai: true,
  enable_dev: true,
  enable_streaming: true,
  enable_im: true,
  enable_ads_block: true,
  enable_china_direct: true,
  ruleset_mirror: 'jsdelivr',
};

const RULE_TYPE_HINTS: Record<string, { zh: string; en: string }> = {
  Domain: { zh: '精确匹配完整域名', en: 'Exact full domain match' },
  DomainSuffix: { zh: '匹配该域名及其所有子域名', en: 'Matches domain and all subdomains' },
  DomainKeyword: { zh: '匹配域名中包含指定关键词的请求', en: 'Matches domains containing keyword' },
  DomainRegex: { zh: '使用正则表达式匹配域名', en: 'Matches domain with regular expression' },
  RuleSet: { zh: '引用外部规则集（Rule Provider）中的条目', en: 'References an external rule provider' },
  GeoIP: { zh: '按目标 IP 所属国家/地区数据库匹配', en: 'Matches destination IP country/region' },
  GeoSite: { zh: '按域名分类数据库（GeoSite）匹配', en: 'Matches GeoSite domain category' },
  IPCIDR: { zh: '按 IPv4 网段（CIDR）匹配目标地址', en: 'Matches destination IPv4 CIDR' },
  IPCIDR6: { zh: '按 IPv6 网段（CIDR）匹配目标地址', en: 'Matches destination IPv6 CIDR' },
  SrcIPCIDR: { zh: '按来源客户端 IP 网段匹配', en: 'Matches source client IP CIDR' },
  ProcessName: { zh: '按发起连接的本地进程名匹配', en: 'Matches originating local process name' },
  ProcessPath: { zh: '按发起连接的本地进程完整路径匹配', en: 'Matches full local process path' },
  DstPort: { zh: '按目标端口号或端口范围匹配', en: 'Matches destination port or range' },
  SrcPort: { zh: '按来源端口号匹配', en: 'Matches source port' },
  Network: { zh: '按传输层协议（tcp / udp）匹配', en: 'Matches transport protocol (tcp / udp)' },
  InType: { zh: '按入站监听类型匹配', en: 'Matches inbound listener type' },
  AND: { zh: '逻辑与：所有子条件同时满足才命中', en: 'Logical AND: all conditions must match' },
  OR: { zh: '逻辑或：任一子条件满足即命中', en: 'Logical OR: any condition matches' },
  NOT: { zh: '逻辑非：子条件不满足时命中', en: 'Logical NOT: matches when negated' },
  Match: { zh: '兜底规则：前面规则均未命中时生效', en: 'Fallback rule when no prior rule matched' },
};

function isTerminalProxy(name: string | undefined | null): boolean {
  if (!name) return true;
  return TERMINAL_PROXIES.has(name.trim().toUpperCase());
}

function ruleMatchesProvider(r: RuleEntry, providerName: string): boolean {
  const pf = providerName.trim().toLowerCase();
  if (!pf) return true;
  const payloadLower = (r.payload ?? '').toLowerCase();
  const typeLower = (r.type ?? '').trim().replace(/[-_\s]/g, '').toLowerCase();
  if (typeLower === 'ruleset') {
    return payloadLower === pf || payloadLower.startsWith(`${pf},`);
  }
  if (typeLower === 'and' || typeLower === 'or' || typeLower === 'not') {
    return payloadLower.includes(pf);
  }
  return false;
}

function parseRuleLine(raw: string): { type: string; target: string; action: string; extra: string } {
  const parts = raw.split(',').map((p) => p.trim());
  if (parts.length >= 3) {
    return {
      type: parts[0] || 'RULE',
      target: parts[1] || '',
      action: parts[2] || '',
      extra: parts.slice(3).join(','),
    };
  }
  if (parts.length === 2) {
    return { type: parts[0] || 'RULE', target: '', action: parts[1] || '', extra: '' };
  }
  return { type: 'RAW', target: raw, action: '', extra: '' };
}

function templateConfigEqual(a: RuleTemplateConfig, b: RuleTemplateConfig): boolean {
  return (
    a.enable_ai === b.enable_ai &&
    a.enable_dev === b.enable_dev &&
    a.enable_streaming === b.enable_streaming &&
    a.enable_im === b.enable_im &&
    a.enable_ads_block === b.enable_ads_block &&
    a.enable_china_direct === b.enable_china_direct &&
    a.ruleset_mirror === b.ruleset_mirror
  );
}

function actionBadgeTone(action: string): BadgeTone {
  const upper = action.trim().toUpperCase();
  if (upper === 'DIRECT') return 'ok';
  if (upper === 'REJECT' || upper === 'REJECT-DROP') return 'err';
  if (!upper) return 'neutral';
  return 'accent';
}

export function RulesPage({
  hostFilterChips,
  activeConns,
  proxyGroups = [],
  onRefresh,
}: RulesPageProps = {}) {
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  // Only bind URL ?tab= when rendered directly on /rules so embedded /diagnostics?tab=rules is never clobbered
  const isStandalone = location.pathname === '/rules';
  const rawUrlTab = isStandalone ? (searchParams.get('tab') as RulesTab | null) : null;
  const [localTab, setLocalTab] = useState<RulesTab>('stack');
  const activeTab: RulesTab = rawUrlTab && RULES_TABS.has(rawUrlTab) ? rawUrlTab : localTab;

  const setActiveTab = useCallback(
    (next: RulesTab) => {
      if (isStandalone) {
        const params = new URLSearchParams(searchParams);
        if (next === 'stack') params.delete('tab');
        else params.set('tab', next);
        setSearchParams(params, { replace: true });
      } else {
        setLocalTab(next);
      }
    },
    [isStandalone, searchParams, setSearchParams],
  );

  const getRuleTypeHint = useCallback(
    (type: string): string => {
      const exact = RULE_TYPE_HINTS[type];
      if (exact) return locale === 'en-US' ? exact.en : exact.zh;
      const lower = type.toLowerCase();
      for (const [k, v] of Object.entries(RULE_TYPE_HINTS)) {
        if (k.toLowerCase() === lower) return locale === 'en-US' ? v.en : v.zh;
      }
      return pick(`规则类型：${type}`, `Rule type: ${type}`);
    },
    [locale, pick],
  );

  // Stack state
  const [stack, setStack] = useState<RuleStackResponse | null>(null);
  const [stackLoading, setStackLoading] = useState(true);
  const [stackError, setStackError] = useState<string | null>(null);

  // Global rule quick-add state
  const [newRuleType, setNewRuleType] = useState<QuickRuleType>('DOMAIN-SUFFIX');
  const [newRuleTarget, setNewRuleTarget] = useState('');
  const [newRuleAction, setNewRuleAction] = useState('DIRECT');
  const [globalSaving, setGlobalSaving] = useState(false);
  const [repairingGlobal, setRepairingGlobal] = useState(false);

  // Managed template draft state
  const [draftTemplate, setDraftTemplate] = useState<'preserve' | 'starline_standard'>('preserve');
  const [draftConfig, setDraftConfig] = useState<RuleTemplateConfig>(DEFAULT_TEMPLATE_CONFIG);
  const [templateSaving, setTemplateSaving] = useState(false);

  // Live rules state
  const [rules, setRules] = useState<RuleEntry[]>([]);
  const [providers, setProviders] = useState<RuleProviderInfo[]>([]);
  const [ruleDiffCount, setRuleDiffCount] = useState<number>(0);
  const [ruleDiffObj, setRuleDiffObj] = useState<RuleDiff | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [groupFilter, setGroupFilter] = useState('');
  const [typeFilter, setTypeFilter] = useState('');
  const [layerFilter, setLayerFilter] = useState('');
  const [providerFilter, setProviderFilter] = useState('');
  const [onlyActive, setOnlyActive] = useState(false);
  const [keyword, setKeyword] = useState('');
  const [providersOpen, setProvidersOpen] = useState(false);

  // Simulator state
  const [simTarget, setSimTarget] = useState('');
  const [simPort, setSimPort] = useState('443');
  const [simNetwork, setSimNetwork] = useState<'tcp' | 'udp'>('tcp');
  const [simResult, setSimResult] = useState<RuleMatchResult | null>(null);
  const [simPending, setSimPending] = useState(false);
  const [simError, setSimError] = useState<string | null>(null);
  const [skippedOpen, setSkippedOpen] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);

  const syncDraftFromStack = useCallback((nextStack: RuleStackResponse) => {
    setDraftTemplate(nextStack.rule_template ?? 'preserve');
    setDraftConfig({
      ...DEFAULT_TEMPLATE_CONFIG,
      ...(nextStack.template_config ?? {}),
    });
  }, []);

  const loadStack = useCallback(async () => {
    setStackLoading(true);
    try {
      const res = await api.ruleStack();
      setStack(res);
      syncDraftFromStack(res);
      setStackError(null);
    } catch (err) {
      setStackError(err instanceof Error ? err.message : String(err));
    } finally {
      setStackLoading(false);
    }
  }, [syncDraftFromStack]);

  const loadRules = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.rules();
      setRules(res.rules ?? []);
      setProviders(res.providers ?? []);
      setRuleDiffCount(res.live_vs_repo_rule_diff ?? 0);
      setRuleDiffObj(res.rule_diff ?? null);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadStack();
    void loadRules();
  }, [loadStack, loadRules]);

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

  const saveGlobalRules = useCallback(
    async (nextRules: string[]) => {
      setGlobalSaving(true);
      try {
        const res = await api.updateGlobalRules({ rules: nextRules, apply: true });
        if (res.stack) {
          setStack(res.stack);
          syncDraftFromStack(res.stack);
        } else {
          setStack((prev) => (prev ? { ...prev, global_rules: res.global_rules ?? nextRules } : prev));
        }
        if (res.reload_error) {
          toast.warning(t('rules.global.savedNoReload', { error: res.reload_error }), {
            duration: 6000,
          });
        } else {
          toast.success(t('rules.global.saved'), { duration: 4000 });
        }
        void loadRules();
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
    [loadRules, onRefresh, syncDraftFromStack, t],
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
        setStack(res.stack);
        syncDraftFromStack(res.stack);
      } else {
        void loadStack();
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
      void loadRules();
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
  }, [loadRules, loadStack, onRefresh, syncDraftFromStack, t]);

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
          setStack(res.stack);
          syncDraftFromStack(res.stack);
        }
        if (res.reload_error) {
          toast.warning(t('rules.managed.savedNoReload', { error: res.reload_error }), {
            duration: 6000,
          });
        } else {
          toast.success(t('rules.managed.saved'), { duration: 4000 });
        }
        void loadRules();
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
    [loadRules, onRefresh, stack?.active_profile_id, syncDraftFromStack, t],
  );

  const handleRevertTemplate = () => {
    if (stack) syncDraftFromStack(stack);
  };

  const handleSimulate = async (overrideTarget?: string) => {
    const target = (overrideTarget ?? simTarget).trim();
    if (!target) return;
    if (overrideTarget !== undefined) setSimTarget(target);
    setSimPending(true);
    setSimError(null);
    setSkippedOpen(false);
    try {
      const res = await api.matchRule({
        target,
        port: simPort.trim() || undefined,
        network: simNetwork,
      });
      setSimResult(res);
    } catch (err) {
      setSimError(err instanceof Error ? err.message : String(err));
    } finally {
      setSimPending(false);
    }
  };

  const normalizeRuleType = (rt: string | undefined | null): string =>
    (rt ?? '').trim().replace(/[-_\s]/g, '').toLowerCase();

  // Lightweight live hit-count lookup from currently active connections
  const liveHitMap = useMemo(() => {
    const m = new Map<string, number>();
    if (!activeConns || activeConns.length === 0) return m;
    for (const c of activeConns) {
      const key = `${normalizeRuleType(c.rule)}||${(c.rule_payload ?? '').trim().toLowerCase()}`;
      m.set(key, (m.get(key) ?? 0) + 1);
    }
    return m;
  }, [activeConns]);

  const getHitCount = useCallback(
    (r: RuleEntry): number => {
      const payload = (r.payload ?? '').trim();
      if (activeConns && !REDACTED_ADDR_RE.test(payload)) {
        const key = `${normalizeRuleType(r.type)}||${payload.toLowerCase()}`;
        return liveHitMap.get(key) ?? 0;
      }
      return typeof r.hit_count === 'number' ? r.hit_count : 0;
    },
    [activeConns, liveHitMap],
  );

  const quickPickChips = useMemo(
    () =>
      Array.from(
        new Set((hostFilterChips ?? []).map((h) => h.trim()).filter(Boolean)),
      ),
    [hostFilterChips],
  );

  const uniqueGroups = useMemo(() => {
    const s = new Set<string>();
    for (const r of rules) {
      if (r.proxy) s.add(r.proxy);
    }
    return Array.from(s).sort((a, b) => a.localeCompare(b, locale));
  }, [rules, locale]);

  const uniqueTypes = useMemo(() => {
    const s = new Set<string>();
    for (const r of rules) {
      if (r.type) s.add(r.type);
    }
    return Array.from(s).sort();
  }, [rules]);

  const hasSourceLayerData = useMemo(
    () => rules.some((r) => Boolean(r.source_layer)),
    [rules],
  );

  const groupSelectOptions = useMemo(
    () => [
      { value: '', label: pick('全部策略组', 'All groups') },
      ...uniqueGroups.map((g) => ({ value: g, label: g })),
    ],
    [uniqueGroups, pick],
  );

  const typeSelectOptions = useMemo(
    () => [
      { value: '', label: pick('全部类型', 'All types') },
      ...uniqueTypes.map((rt) => ({ value: rt, label: rt })),
    ],
    [uniqueTypes, pick],
  );

  const layerSelectOptions = useMemo(
    () => [
      { value: '', label: t('rules.layer.all') },
      ...SOURCE_LAYER_ORDER.map((layer) => ({
        value: layer,
        label: t(SOURCE_LAYER_LABEL_KEYS[layer]),
      })),
    ],
    [t],
  );

  const mirrorOptions = useMemo(
    () => [
      { value: 'jsdelivr', label: t('rules.managed.mirrorJsdelivr') },
      { value: 'github', label: t('rules.managed.mirrorGithub') },
    ],
    [t],
  );

  const activeRuleCount = useMemo(() => {
    let n = 0;
    for (const r of rules) {
      if (getHitCount(r) > 0) n += 1;
    }
    return n;
  }, [rules, getHitCount]);

  const filteredRules = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    return rules.filter((r) => {
      if (groupFilter && r.proxy !== groupFilter) return false;
      if (typeFilter && r.type !== typeFilter) return false;
      if (layerFilter && (r.source_layer ?? 'profile_base') !== layerFilter) return false;
      if (providerFilter && !ruleMatchesProvider(r, providerFilter)) return false;
      if (onlyActive && getHitCount(r) <= 0) return false;
      if (
        kw &&
        !(
          r.payload.toLowerCase().includes(kw) ||
          r.proxy.toLowerCase().includes(kw) ||
          r.type.toLowerCase().includes(kw)
        )
      ) {
        return false;
      }
      return true;
    });
  }, [rules, groupFilter, typeFilter, layerFilter, providerFilter, onlyActive, getHitCount, keyword]);

  const hasAnyFilter = Boolean(
    groupFilter || typeFilter || layerFilter || providerFilter || onlyActive || keyword.trim(),
  );

  const resetFilters = () => {
    setGroupFilter('');
    setTypeFilter('');
    setLayerFilter('');
    setProviderFilter('');
    setOnlyActive(false);
    setKeyword('');
  };

  const rowVirtualizer = useVirtualizer({
    count: filteredRules.length,
    getScrollElement: () => scrollRef.current,
    getItemKey: (index) => filteredRules[index]?.index ?? index,
    estimateSize: () => 34,
    overscan: 14,
  });

  const activeRuleDiff = simResult?.rule_diff ?? ruleDiffObj;
  const displayDiffCount = simResult?.live_vs_repo_rule_diff ?? ruleDiffCount;

  const diffBannerMessage = useMemo(() => {
    if (activeRuleDiff) {
      if (activeRuleDiff.in_sync) return null;
      if (activeRuleDiff.live_count !== activeRuleDiff.repo_count) {
        return pick(
          `检测到 live 运行态 /rules 与本地配置存在规则数量差异（live ${activeRuleDiff.live_count} / 本地 ${activeRuleDiff.repo_count}），模拟默认以 live 为准。`,
          `Live /rules count (${activeRuleDiff.live_count}) differs from local config (${activeRuleDiff.repo_count}); simulation uses live rules.`,
        );
      }
      const diffLen = Math.max(
        activeRuleDiff.only_in_live?.length ?? 0,
        activeRuleDiff.only_in_repo?.length ?? 0,
      );
      if (diffLen > 0) {
        return pick(
          `检测到 live 运行态 /rules 与本地配置存在规则写法差异（${diffLen} 条，数量一致：${activeRuleDiff.live_count} / ${activeRuleDiff.repo_count}），模拟默认以 live 为准。`,
          `Live /rules differs from local config in ${diffLen} rule(s) (${activeRuleDiff.live_count} / ${activeRuleDiff.repo_count}); simulation uses live rules.`,
        );
      }
      return null;
    }
    if (displayDiffCount !== 0) {
      return pick(
        `检测到 live 运行态 /rules 与本地配置存在规则差异（${displayDiffCount} 条），模拟默认以 live 为准。`,
        `Live /rules differs from local config by ${displayDiffCount} rule(s); simulation uses live rules.`,
      );
    }
    return null;
  }, [activeRuleDiff, displayDiffCount, pick]);

  const exitNode =
    simResult?.chain && simResult.chain.length > 0
      ? simResult.chain[simResult.chain.length - 1]
      : '';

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

  const liveGridCols = hasSourceLayerData
    ? 'grid-cols-[48px_100px_118px_minmax(0,1fr)_58px_152px]'
    : 'grid-cols-[52px_124px_minmax(0,1fr)_64px_168px]';

  return (
    <div className="space-y-4 min-w-0">
      {/* Top Tab Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <SegmentedSwitch<RulesTab>
          value={activeTab}
          onChange={setActiveTab}
          ariaLabel={t('rules.title')}
          size="md"
          options={[
            {
              value: 'stack',
              label: t('rules.tab.stack'),
              icon: <Layers className="h-3.5 w-3.5" />,
              badge: stack?.global_rules?.length ? stack.global_rules.length : undefined,
            },
            {
              value: 'live',
              label: t('rules.tab.live'),
              icon: <ListFilter className="h-3.5 w-3.5" />,
              badge: rules.length > 0 ? rules.length : undefined,
            },
            {
              value: 'simulate',
              label: t('rules.tab.simulate'),
              icon: <Play className="h-3.5 w-3.5" />,
            },
          ]}
        />

        <Button
          variant="secondary"
          size="sm"
          onClick={() => {
            void loadStack();
            void loadRules();
          }}
        >
          <RefreshCw className="h-3.5 w-3.5" />
          {t('common.refresh')}
        </Button>
      </div>

      {/* Live vs Repo rule diff notice */}
      {diffBannerMessage && activeTab !== 'stack' && (
        <StatusBanner
          tone="warn"
          icon={<AlertTriangle className="h-5 w-5" />}
          title={t('rules.diffTitle')}
          summary={diffBannerMessage}
        />
      )}

      {/* ====================================================================
          TAB 1: 规则编排 (3-Tier Rule Stack)
         ==================================================================== */}
      {activeTab === 'stack' && (
        <div className="space-y-4 min-w-0">
          {stackError && (
            <StatusBanner
              tone="warn"
              icon={<AlertTriangle className="h-5 w-5" />}
              title={pick('无法加载规则编排栈', 'Unable to load rule stack')}
              summary={stackError}
              actions={
                <Button variant="secondary" size="xs" onClick={() => void loadStack()}>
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
                onClick={() => setActiveTab('live')}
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
      )}

      {/* ====================================================================
          TAB 2: 生效规则 (Virtualized Live Table + Providers + Layer Filter)
         ==================================================================== */}
      {activeTab === 'live' && (
        <div className="space-y-4 min-w-0">
          {/* Collapsible compact Rule Providers summary bar + grid */}
          {providers.length > 0 && (
            <Panel className="h-auto gap-2.5" padding="sm">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <button
                  type="button"
                  aria-expanded={providersOpen}
                  onClick={() => setProvidersOpen((v) => !v)}
                  className="inline-flex items-center gap-2 text-xs font-semibold text-text hover:text-accent transition-colors cursor-pointer cjk-label"
                >
                  {providersOpen ? (
                    <ChevronDown className="h-3.5 w-3.5 text-text-3" />
                  ) : (
                    <ChevronRight className="h-3.5 w-3.5 text-text-3" />
                  )}
                  <Database className="h-3.5 w-3.5 text-accent" />
                  <span>Rule Providers</span>
                  <Badge tone="neutral" size="xs" mono>
                    {providers.length}
                  </Badge>
                </button>

                <div className="flex flex-wrap items-center gap-2 text-micro text-text-3">
                  {providerFilter && (
                    <button
                      type="button"
                      onClick={() => setProviderFilter('')}
                      className="inline-flex items-center gap-1 rounded-sm border border-accent-border bg-accent-soft px-2 py-0.5 font-mono text-micro text-accent hover:bg-selected cursor-pointer"
                    >
                      <span>{pick(`已选：${providerFilter}`, `Selected: ${providerFilter}`)}</span>
                      <X className="h-3 w-3" />
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => setProvidersOpen((v) => !v)}
                    className="text-micro text-text-3 hover:text-text cursor-pointer"
                  >
                    {providersOpen ? pick('收起列表', 'Collapse') : pick('展开筛选', 'Expand')}
                  </button>
                </div>
              </div>

              {providersOpen && (
                <div className="grid grid-cols-2 md:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5 gap-2 pt-1 border-t border-line-subtle">
                  {providers.map((p) => {
                    const active = providerFilter === p.name;
                    return (
                      <button
                        key={p.name}
                        type="button"
                        aria-pressed={active}
                        onClick={() => setProviderFilter(active ? '' : p.name)}
                        title={
                          p.updated_at
                            ? `${p.name} · ${pick('更新于', 'updated')} ${p.updated_at}${p.behavior ? ` · ${p.behavior}` : ''}`
                            : `${p.name}${p.behavior ? ` · ${p.behavior}` : ''}`
                        }
                        className={cn(
                          'flex flex-col gap-1 rounded-md px-2.5 py-2 text-left transition-colors cursor-pointer border',
                          active
                            ? 'border-accent-border bg-accent-soft text-accent'
                            : 'border-line-subtle bg-sunken text-text hover:bg-hover/70',
                        )}
                      >
                        <div className="flex items-center justify-between gap-1.5 min-w-0">
                          <span className="font-mono text-micro font-medium cjk-truncate">
                            {p.name}
                          </span>
                          {typeof p.rule_count === 'number' && (
                            <Badge
                              tone={active ? 'accent' : 'neutral'}
                              mono
                              size="xs"
                              className="shrink-0"
                            >
                              {p.rule_count}
                            </Badge>
                          )}
                        </div>
                        <div className="flex items-center justify-between gap-1 text-micro text-text-faint font-mono">
                          <span className="cjk-truncate">{p.behavior || p.format || '—'}</span>
                          <span className="shrink-0 tabular-nums">
                            {p.updated_at ? formatRelativeTime(p.updated_at) : '—'}
                          </span>
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </Panel>
          )}

          {/* Virtualized Solid Rules Table (no backdrop-filter on scroll viewport) */}
          <Panel className="h-auto overflow-hidden" padding="none">
            <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line-subtle px-4 py-3">
              <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
                <div className="relative flex-1 min-w-[180px] max-w-[260px]">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
                  <input
                    type="text"
                    value={keyword}
                    onChange={(e) => setKeyword(e.target.value)}
                    placeholder={t('rules.searchPlaceholder')}
                    className="h-8 w-full rounded-md border border-line bg-sunken pl-8 pr-2.5 font-mono text-xs text-text placeholder:text-text-faint"
                  />
                </div>

                {hasSourceLayerData && (
                  <Select
                    value={layerFilter}
                    onValueChange={setLayerFilter}
                    options={layerSelectOptions}
                    ariaLabel={t('rules.layer.filterAria')}
                    size="md"
                    className="min-w-[126px]"
                  />
                )}

                <Select
                  value={typeFilter}
                  onValueChange={setTypeFilter}
                  options={typeSelectOptions}
                  ariaLabel={pick('按规则类型筛选', 'Filter by rule type')}
                  size="md"
                  className="min-w-[128px] font-mono"
                />

                <Select
                  value={groupFilter}
                  onValueChange={setGroupFilter}
                  options={groupSelectOptions}
                  ariaLabel={pick('按策略组筛选', 'Filter by proxy group')}
                  size="md"
                  className="min-w-[136px] max-w-[200px]"
                />

                <button
                  type="button"
                  aria-pressed={onlyActive}
                  onClick={() => setOnlyActive((v) => !v)}
                  className={cn(
                    'inline-flex items-center gap-1.5 h-8 rounded-md border px-2.5 text-xs transition-colors cursor-pointer whitespace-nowrap',
                    onlyActive
                      ? 'border-ok-border bg-ok-soft text-ok font-medium'
                      : 'border-line bg-sunken text-text-2 hover:bg-hover hover:text-text',
                  )}
                >
                  <span>{pick('仅活跃', 'Active only')}</span>
                  <span className="font-mono text-micro tabular-nums">{activeRuleCount}</span>
                </button>

                {providerFilter && (
                  <button
                    type="button"
                    onClick={() => setProviderFilter('')}
                    className="inline-flex items-center gap-1 h-8 rounded-md border border-accent-border bg-accent-soft px-2 font-mono text-micro text-accent hover:bg-selected cursor-pointer"
                  >
                    <span>Provider: {providerFilter}</span>
                    <X className="h-3 w-3" />
                  </button>
                )}

                {hasAnyFilter && (
                  <Button variant="ghost" size="xs" onClick={resetFilters} className="h-8 text-micro">
                    {t('common.reset')}
                  </Button>
                )}
              </div>

              <div className="flex items-center gap-2 shrink-0">
                <span className="font-mono text-micro text-text-3 tabular-nums">
                  {filteredRules.length} / {rules.length}
                </span>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => void loadRules()}
                  aria-label={t('common.refresh')}
                  className="w-8 px-0"
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>

            {/* Header row */}
            <div
              className={cn(
                'grid gap-2 border-b border-line-subtle bg-raised px-3 py-2 text-micro font-medium text-text-3 cjk-label',
                liveGridCols,
              )}
            >
              <span>{t('rules.col.index')}</span>
              {hasSourceLayerData && <span>{t('rules.col.source')}</span>}
              <span>{t('rules.col.type')}</span>
              <span>{t('rules.col.payload')}</span>
              <span className="text-right">{pick('活跃', 'Hits')}</span>
              <span>{t('rules.col.proxy')}</span>
            </div>

            {error ? (
              <div className="px-4 py-10 text-center text-xs text-err">
                {pick(`加载规则失败：${error}`, `Failed to load rules: ${error}`)}
              </div>
            ) : loading && rules.length === 0 ? (
              <div className="p-3 space-y-2">
                {[0, 1, 2, 3, 4].map((i) => (
                  <div key={i} className="h-8 rounded-sm bg-sunken animate-pulse" />
                ))}
              </div>
            ) : filteredRules.length === 0 ? (
              <div className="px-4 py-10 flex flex-col items-center gap-2 text-center text-xs text-text-3">
                <span>{t('rules.empty')}</span>
                {hasAnyFilter && (
                  <Button variant="secondary" size="xs" onClick={resetFilters}>
                    {t('common.reset')}
                  </Button>
                )}
              </div>
            ) : (
              <div
                ref={scrollRef}
                className="h-[460px] overflow-y-auto overscroll-contain bg-sunken"
              >
                <div
                  style={{
                    height: `${rowVirtualizer.getTotalSize()}px`,
                    width: '100%',
                    position: 'relative',
                  }}
                >
                  {rowVirtualizer.getVirtualItems().map((vr) => {
                    const r = filteredRules[vr.index];
                    const hits = getHitCount(r);
                    const terminal = isTerminalProxy(r.proxy);
                    const typeHint = getRuleTypeHint(r.type);
                    const layer: RuleSourceLayer = r.source_layer ?? 'profile_base';
                    return (
                      <div
                        key={r.index}
                        data-index={vr.index}
                        ref={rowVirtualizer.measureElement}
                        style={{
                          position: 'absolute',
                          top: 0,
                          left: 0,
                          width: '100%',
                          transform: `translateY(${vr.start}px)`,
                        }}
                        className={cn(
                          'grid gap-2 items-center border-b border-line-subtle/60 px-3 py-1.5 text-micro hover:bg-hover/60',
                          liveGridCols,
                        )}
                      >
                        <span className="font-mono text-text-faint tabular-nums">{r.index}</span>
                        {hasSourceLayerData && (
                          <span className="min-w-0">
                            <Badge tone={SOURCE_LAYER_TONE[layer]} size="xs">
                              {t(SOURCE_LAYER_LABEL_KEYS[layer])}
                            </Badge>
                          </span>
                        )}
                        <span
                          className="font-mono text-accent cjk-truncate cursor-help"
                          title={typeHint}
                        >
                          {r.type}
                        </span>
                        <span className="font-mono text-text flex items-center gap-1.5 min-w-0">
                          <span className="cjk-truncate" title={r.payload}>
                            {r.payload || '—'}
                          </span>
                          {REDACTED_ADDR_RE.test((r.payload ?? '').trim()) && (
                            <Badge tone="neutral" size="xs">
                              {pick('已脱敏地址', 'Redacted')}
                            </Badge>
                          )}
                        </span>
                        <span className="flex justify-end">
                          {hits > 0 ? (
                            <Badge tone="ok" size="xs" mono>
                              {hits}
                            </Badge>
                          ) : (
                            <span className="font-mono text-text-faint tabular-nums">0</span>
                          )}
                        </span>
                        {!terminal ? (
                          <button
                            type="button"
                            onClick={() => navigate(`/proxies?group=${encodeURIComponent(r.proxy)}`)}
                            title={pick(`跳转至线路页查看 ${r.proxy}`, `Open ${r.proxy} in Proxies`)}
                            className="group/proxy inline-flex items-center gap-1 min-w-0 text-left font-mono text-text-2 hover:text-accent transition-colors cursor-pointer"
                          >
                            <span className="cjk-truncate">{r.proxy}</span>
                            <ArrowUpRight className="h-3 w-3 shrink-0 text-text-faint opacity-0 group-hover/proxy:opacity-100 group-hover/proxy:text-accent transition-opacity" />
                          </button>
                        ) : (
                          <span className="font-mono text-text-3 cjk-truncate" title={r.proxy}>
                            {r.proxy}
                          </span>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </Panel>
        </div>
      )}

      {/* ====================================================================
          TAB 3: 路由模拟 (Dedicated Route Simulator)
         ==================================================================== */}
      {activeTab === 'simulate' && (
        <Panel className="h-auto gap-3" padding="md">
          <PanelHeader
            icon={<ListFilter className="h-4 w-4" />}
            title={pick('域名路由模拟（零 DNS 副作用）', 'Domain route simulator (no DNS side effects)')}
            actions={
              <span className="text-micro text-text-3">
                {pick('前置存在无法离线求值规则时降级为 ', 'Falls back to ')}
                <span className="font-mono text-warn">ambiguous</span>
                {pick('', ' when earlier rules need runtime DNS/IP')}
              </span>
            }
          />

          <form
            onSubmit={(e) => {
              e.preventDefault();
              void handleSimulate();
            }}
            className="flex flex-wrap items-center gap-2"
          >
            <input
              type="text"
              value={simTarget}
              onChange={(e) => setSimTarget(e.target.value)}
              placeholder={t('rules.simPlaceholder')}
              className="h-8 flex-1 min-w-[240px] rounded-md border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
            />
            <input
              type="text"
              value={simPort}
              onChange={(e) => setSimPort(e.target.value)}
              placeholder={pick('端口', 'Port')}
              aria-label={pick('目标端口', 'Destination port')}
              className="h-8 w-20 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text"
            />
            <SegmentedSwitch<'tcp' | 'udp'>
              value={simNetwork}
              onChange={setSimNetwork}
              ariaLabel={pick('协议', 'Protocol')}
              size="sm"
              options={SIM_NETWORK_OPTIONS}
              className="h-8 font-mono"
            />
            <Button
              type="submit"
              variant="primary"
              size="sm"
              disabled={simPending || !simTarget.trim()}
            >
              <Play className="h-3 w-3" />
              {simPending ? pick('模拟中…', 'Simulating…') : t('rules.simBtn')}
            </Button>
          </form>

          {quickPickChips.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-micro text-text-faint shrink-0">
                {pick('快捷测试：', 'Quick test:')}
              </span>
              {quickPickChips.map((chip) => {
                const active = simTarget.trim() === chip;
                return (
                  <button
                    key={chip}
                    type="button"
                    onClick={() => void handleSimulate(chip)}
                    className={cn(
                      'h-6 rounded-sm border px-2 font-mono text-micro transition-colors cursor-pointer whitespace-nowrap max-w-[260px] truncate',
                      active
                        ? 'border-accent-border bg-accent-soft text-accent font-medium'
                        : 'border-line-subtle bg-sunken text-text-2 hover:bg-overlay hover:text-text',
                    )}
                    title={chip}
                  >
                    {chip}
                  </button>
                );
              })}
            </div>
          )}

          {simError && (
            <div className="rounded-md bg-err-soft px-3 py-2 text-xs text-err">
              {pick(`模拟失败：${simError}`, `Simulation failed: ${simError}`)}
            </div>
          )}

          {simResult && (
            <div className="rounded-lg bg-sunken p-3.5 space-y-3 text-xs">
              {/* Status header */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge
                    tone={
                      simResult.exact
                        ? 'ok'
                        : simResult.confidence === 'ambiguous'
                          ? 'warn'
                          : 'neutral'
                    }
                    mono
                    size="xs"
                  >
                    {simResult.exact ? (
                      <CheckCircle2 className="h-3 w-3" />
                    ) : (
                      <AlertTriangle className="h-3 w-3" />
                    )}
                    {simResult.confidence}
                  </Badge>
                  {simResult.rule?.source_layer && (
                    <Badge tone={SOURCE_LAYER_TONE[simResult.rule.source_layer]} size="xs">
                      {t(SOURCE_LAYER_LABEL_KEYS[simResult.rule.source_layer])}
                    </Badge>
                  )}
                  {simResult.explanation && (
                    <span className="text-micro text-text-2">{simResult.explanation}</span>
                  )}
                </div>
                <span className="font-mono text-micro text-text-faint">
                  source: {simResult.source ?? 'live'}
                </span>
              </div>

              {/* 4-step visual match flow */}
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-[minmax(0,1.45fr)_auto_minmax(0,1.5fr)_auto_minmax(0,0.9fr)_auto_minmax(0,0.9fr)] gap-2 items-stretch">
                {/* Step 1: Input Target */}
                <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
                  <div className="text-micro text-text-faint">
                    {pick('1. 输入目标', '1. Target')}
                  </div>
                  <div
                    className={cn(
                      'font-mono text-text cjk-truncate',
                      simResult.target.length > 28 ? 'text-micro' : 'text-xs',
                    )}
                    title={simResult.target}
                  >
                    {simResult.target}
                  </div>
                  <div className="font-mono text-micro text-text-3">
                    {(simResult.network || simNetwork).toUpperCase()} · :{simResult.port || simPort || '443'}
                  </div>
                </div>

                <div className="hidden lg:flex items-center text-text-faint shrink-0">
                  <ArrowRight className="h-3.5 w-3.5" />
                </div>

                {/* Step 2: Matched Rule */}
                <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
                  <div className="flex items-center gap-1.5 text-micro text-text-faint">
                    <span>{`2. ${t('rules.simResult')}`}</span>
                    {simResult.rule && (
                      <span className="font-mono">#{simResult.rule.index}</span>
                    )}
                  </div>
                  {simResult.rule ? (
                    <>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Badge
                          tone="accent"
                          mono
                          size="xs"
                          title={getRuleTypeHint(simResult.rule.type)}
                        >
                          {simResult.rule.type}
                        </Badge>
                      </div>
                      <div
                        className="font-mono text-micro text-text break-all"
                        title={simResult.rule.payload}
                      >
                        {simResult.rule.payload || pick('（兜底匹配）', '(Fallback match)')}
                      </div>
                    </>
                  ) : (
                    <div className="text-micro text-text-faint">{t('rules.simNoMatch')}</div>
                  )}
                </div>

                <div className="hidden lg:flex items-center text-text-faint shrink-0">
                  <ArrowRight className="h-3.5 w-3.5" />
                </div>

                {/* Step 3: Target Group */}
                <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
                  <div className="text-micro text-text-faint">
                    {pick('3. 目标策略组', '3. Target group')}
                  </div>
                  {simResult.rule?.proxy ? (
                    !isTerminalProxy(simResult.rule.proxy) ? (
                      <button
                        type="button"
                        onClick={() =>
                          navigate(`/proxies?group=${encodeURIComponent(simResult.rule!.proxy)}`)
                        }
                        className="group/grp inline-flex items-center gap-1 max-w-full font-mono text-xs font-medium text-accent hover:underline cursor-pointer"
                      >
                        <span className="cjk-truncate">{simResult.rule.proxy}</span>
                        <ArrowUpRight className="h-3 w-3 shrink-0" />
                      </button>
                    ) : (
                      <div className="font-mono text-xs font-medium text-text-2">
                        {simResult.rule.proxy}
                      </div>
                    )
                  ) : (
                    <div className="text-micro text-text-faint">—</div>
                  )}
                  <div className="text-micro text-text-3">
                    {simResult.rule?.proxy && !isTerminalProxy(simResult.rule.proxy)
                      ? pick('点击跳转线路页', 'Open in Proxies')
                      : pick('终端动作', 'Terminal action')}
                  </div>
                </div>

                <div className="hidden lg:flex items-center text-text-faint shrink-0">
                  <ArrowRight className="h-3.5 w-3.5" />
                </div>

                {/* Step 4: Exit Node */}
                <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
                  <div className="text-micro text-text-faint">
                    {pick('4. 当前出口节点', '4. Exit node')}
                  </div>
                  <div
                    className="font-mono text-xs font-medium text-text cjk-truncate"
                    title={exitNode || undefined}
                  >
                    {exitNode || '—'}
                  </div>
                  <div className="text-micro text-text-3">
                    {simResult.chain && simResult.chain.length > 0
                      ? pick(`共 ${simResult.chain.length} 跳`, `${simResult.chain.length} hop(s)`)
                      : pick('暂无实时链路', 'No live chain')}
                  </div>
                </div>
              </div>

              {simResult.chain && simResult.chain.length > 2 && (
                <div className="flex items-center gap-2 pt-0.5">
                  <span className="text-micro text-text-3 shrink-0">
                    {pick('完整链路', 'Full chain')}
                  </span>
                  <ChainBreadcrumb chain={simResult.chain} />
                </div>
              )}

              {simResult.confidence === 'ambiguous' && (
                <div className="rounded-md bg-warn-soft/50 border-l-2 border-warn px-3 py-1.5 text-micro text-text-2">
                  <span className="font-medium text-warn">
                    {pick('为何是 ambiguous：', 'Why ambiguous: ')}
                  </span>
                  {pick(
                    '离线模拟不查 DNS，命中前若有 IP/RuleSet 规则无法断定；下方实网对照可确认真实出口。',
                    'Offline simulation skips DNS lookup. Prior IP/RuleSet rules may match first; check the live match below.',
                  )}
                </div>
              )}

              {simResult.live_connection_match && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-info-soft/50 px-3 py-2 text-micro text-info font-mono">
                  <span className="break-all">
                    {pick('实网活跃连接对照：', 'Live connection match: ')}
                    {simResult.live_connection_match.host} ·{' '}
                    {simResult.live_connection_match.rule} →{' '}
                    {simResult.live_connection_match.chain.join(' › ')}
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      navigate(
                        `/routing?conn_id=${encodeURIComponent(simResult.live_connection_match!.id)}`,
                      )
                    }
                    className="inline-flex items-center gap-1 shrink-0 rounded-sm bg-canvas/80 px-2 py-0.5 text-micro font-sans font-medium text-info hover:text-accent cursor-pointer"
                  >
                    {pick('查看实网链路', 'Inspect live chain')}
                    <ArrowUpRight className="h-3 w-3" />
                  </button>
                </div>
              )}

              {simResult.prior_skipped_rules && simResult.prior_skipped_rules.length > 0 && (
                <div className="border-t border-line-subtle pt-2">
                  <button
                    type="button"
                    aria-expanded={skippedOpen}
                    onClick={() => setSkippedOpen((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-micro font-medium text-warn hover:text-text cursor-pointer"
                  >
                    {skippedOpen ? (
                      <ChevronDown className="h-3.5 w-3.5" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5" />
                    )}
                    <span>
                      {pick(
                        `被跳过的在前置规则（${simResult.prior_skipped_rules.length} 条）`,
                        `Skipped preceding rules (${simResult.prior_skipped_rules.length})`,
                      )}
                    </span>
                  </button>

                  {skippedOpen && (
                    <ul className="mt-2 max-h-40 overflow-y-auto space-y-1 font-mono text-micro text-text-2">
                      {simResult.prior_skipped_rules.map((sr) => (
                        <li
                          key={`${sr.index}-${sr.type}`}
                          className="flex flex-wrap items-center gap-2 rounded-sm bg-canvas px-2 py-1"
                        >
                          <span className="text-text-faint">#{sr.index}</span>
                          <span className="text-warn" title={getRuleTypeHint(sr.type)}>
                            {sr.type}
                          </span>
                          <span className="text-text break-all">{sr.payload || '—'}</span>
                          <span className="text-text-3 ml-auto">{sr.reason}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
            </div>
          )}
        </Panel>
      )}
    </div>
  );
}
