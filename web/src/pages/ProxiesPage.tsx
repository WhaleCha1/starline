import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import {
  AlertTriangle,
  ArrowRight,
  Check,
  SlidersHorizontal,
  X,
  ChevronDown,
  ChevronRight,
  EyeOff,
  Gauge,
  Link2,
  Loader2,
  Lock,
  RefreshCw,
  Search,
  Star,
  Unlock,
  Zap,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import { useI18n } from '../i18n';
import { usePreferences } from '../lib/preferences';
import type { DelayPreset, ProxyChainHop, ProxyGroup, ProxyTier } from '../types';
import {
  cn,
  delayHealthTextClass,
  formatDelay,
  resolveDelayHealth,
} from '../lib/format';
import {
  buildProxyMemberRows,
  formatGroupTypeLabel,
  getEffectiveChain,
  isGroupChained,
  isGroupDialerChained,
  parseProxyLabel,
  parseProxyLabelWithMeta,
  type NodeDelaySnapshot,
  type ProxySortMode,
} from '../lib/proxyDisplay';
import {
  Badge,
  Button,
  ConfirmAction,
  EmptyStateGlyph,
  GLOSSARY,
  HelpTip,
  Panel,
  SegmentedSwitch,
} from '../components/ui';
import { ChainPathStrip } from '../components/ChainPathStrip';
import { Sparkline } from '../components/Sparkline';

export interface ProxiesPageProps {
  groups: ProxyGroup[];
  mihomoConnected: boolean;
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}

const AUTO_GROUP_TYPES = new Set(['Fallback', 'URLTest', 'LoadBalance']);

type ProxySectionId = ProxyTier | 'reject';
type Scenario = NonNullable<ProxyGroup['scenario']>;
type ProxyViewFilter = 'all' | 'chain' | 'pinned' | Scenario;
const SCENARIOS: Scenario[] = ['ai', 'video', 'daily'];

const BUILTIN_SKIP_DELAY = new Set(['REJECT', 'REJECT-DROP', 'DIRECT', 'PASS', 'COMPATIBLE']);

function isBuiltinDelayTarget(name: string): boolean {
  return BUILTIN_SKIP_DELAY.has(name.trim().toUpperCase());
}

function shouldSkipGroupBatchDelay(g: ProxyGroup): boolean {
  if (classifySection(g) === 'reject') return true;
  if (isBuiltinDelayTarget(g.name)) return true;
  const nowUpper = (g.now ?? '').trim().toUpperCase();
  if (nowUpper && isBuiltinDelayTarget(nowUpper)) return true;
  const members = g.all ?? [];
  if (members.length > 0 && members.every((m) => isBuiltinDelayTarget(m))) return true;
  return false;
}

function classifySection(g: ProxyGroup): ProxySectionId {
  if ((g.now ?? '').trim().toUpperCase() === 'REJECT') {
    return 'reject';
  }
  if (g.tier === 'business' || g.tier === 'infra' || g.tier === 'pool') {
    return g.tier;
  }
  return 'business';
}

export function ProxiesPage({ groups, loading, error, onRefresh, mihomoConnected }: ProxiesPageProps) {
  const { locale, t } = useI18n();
  const { pinnedNodes, togglePinnedNode } = usePreferences();
  const isEn = locale === 'en-US';
  const l = (zh: string, en: string) => (isEn ? en : zh);

  const [searchParams] = useSearchParams();
  const targetGroupParam = searchParams.get('group');
  const [query, setQuery] = useState('');
  const searchInput = useRef<HTMLInputElement>(null);
  const search = query.trim().toLowerCase();
  const [optionsOpen, setOptionsOpen] = useState(false);
  const [selectedFilter, setViewFilter] = useState<ProxyViewFilter>('all');
  const [sortMode, setSortMode] = useState<ProxySortMode>('original');
  const [hideUnavailable, setHideUnavailable] = useState(false);
  const [preset, setPreset] = useState<DelayPreset>('gstatic_204');
  const [testingGroup, setTestingGroup] = useState<string | null>(null);
  const [testingNodeKey, setTestingNodeKey] = useState<string | null>(null);
  const [testingAllProgress, setTestingAllProgress] = useState<{
    done: number;
    total: number;
  } | null>(null);
  const [nodeDelays, setNodeDelays] = useState<Record<string, NodeDelaySnapshot>>({});
  const [unpinningGroup, setUnpinningGroup] = useState<string | null>(null);
  const [expandedGroups, setExpandedGroups] = useState<Set<string>>(() => new Set());
  const [activeHopByCard, setActiveHopByCard] = useState<Record<string, string>>({});
  const [expandedSections, setExpandedSections] = useState<Record<string, boolean>>({});
  const groupRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const handledGroupParamRef = useRef<string | null>(null);
  const userToggledExpandRef = useRef(false);

  const [pendingSwitch, setPendingSwitch] = useState<{
    group: ProxyGroup;
    target: string;
  } | null>(null);
  const [switching, setSwitching] = useState<{ group: string; target: string } | null>(null);
  const switchPending = switching !== null;
  const [switchError, setSwitchError] = useState<string | null>(null);

  const groupByName = useMemo(
    () => new Map(groups.map((g) => [g.name, g])),
    [groups],
  );

  const sectionMeta = useMemo<
    Array<{ id: ProxySectionId; title: string; desc: string; collapsible?: boolean }>
  >(
    () => [
      {
        id: 'business',
        title: l('常用策略组', 'Routing groups'),
        desc: '',
      },
      {
        id: 'infra',
        title: l('基础与容灾组', 'Infrastructure & Failover'),
        desc: '',
      },
      {
        id: 'reject',
        title: l('拦截策略', 'Block Rules'),
        desc: l('当前拦截的规则组', 'Groups routed to REJECT'),
        collapsible: true,
      },
      {
        id: 'pool',
        title: l('节点池', 'Node Pools'),
        desc: '',
        collapsible: true,
      },
    ],
    [isEn],
  );

  useEffect(() => {
    if (!targetGroupParam) {
      handledGroupParamRef.current = null;
      return;
    }
    if (handledGroupParamRef.current === targetGroupParam) return;
    const matched = groups.find((g) => !g.hidden && g.name === targetGroupParam);
    if (!matched) return;

    handledGroupParamRef.current = targetGroupParam;
    setQuery('');
    setViewFilter('all');
    const sectionId = classifySection(matched);
    setExpandedGroups((prev) => {
      if (prev.has(matched.name)) return prev;
      const next = new Set(prev);
      next.add(matched.name);
      return next;
    });
    if (sectionId === 'reject' || sectionId === 'pool') {
      setExpandedSections((prev) => ({ ...prev, [sectionId]: true }));
    }

    const scrollBehavior: ScrollBehavior = window.matchMedia?.(
      '(prefers-reduced-motion: reduce)',
    ).matches
      ? 'auto'
      : 'smooth';

    window.requestAnimationFrame(() => {
      window.requestAnimationFrame(() => {
        const el = groupRefs.current.get(matched.name);
        el?.scrollIntoView({ behavior: scrollBehavior, block: 'center' });
      });
    });
  }, [targetGroupParam, groups]);

  const visibleGroups = useMemo(() => groups.filter((g) => !g.hidden), [groups]);
  const scenarios = useMemo(
    () => SCENARIOS.filter((key) => visibleGroups.some((g) => g.scenario === key)),
    [visibleGroups],
  );
  const scenario = scenarios.find((key) => key === selectedFilter);
  const viewFilter = selectedFilter === 'chain' || selectedFilter === 'pinned' ? selectedFilter : scenario ?? 'all';

  const businessGroups = useMemo(
    () => visibleGroups.filter((g) => classifySection(g) === 'business'),
    [visibleGroups],
  );

  // Auto-expand the first business group for sparse subscriptions (1–4 groups)
  // unless the user manually toggled expansion or navigated via ?group=.
  useEffect(() => {
    if (targetGroupParam) return;
    if (userToggledExpandRef.current) return;
    if (expandedGroups.size > 0) return;
    if (businessGroups.length > 0 && businessGroups.length <= 4) {
      setExpandedGroups(new Set([businessGroups[0].name]));
    }
  }, [businessGroups, expandedGroups.size, targetGroupParam]);

  const chainedGroupCount = useMemo(
    () => visibleGroups.filter((g) => isGroupChained(g, groupByName)).length,
    [visibleGroups, groupByName],
  );

  const pinnedCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const group of visibleGroups) {
      const pinned = pinnedNodes[group.name];
      if (!pinned?.length) continue;
      const members = new Set(group.all);
      counts.set(group.name, pinned.filter(name => members.has(name)).length);
    }
    return counts;
  }, [visibleGroups, pinnedNodes]);
  const totalPinnedCount = Array.from(pinnedCounts.values()).reduce((sum, count) => sum + count, 0);
  const isPinnedView = viewFilter === 'pinned';

  // Keep the full group for chain editing and tests. Only narrow the displayed choices.
  const { filteredGroups, memberMatches } = useMemo(() => {
    const memberMatches = new Map<string, string[]>();
    const filteredGroups = visibleGroups.filter((g) => {
      if (scenario && g.scenario !== scenario) return false;
      if (isPinnedView && !pinnedCounts.get(g.name)) return false;
      if (viewFilter === 'chain' && !isGroupChained(g, groupByName)) return false;
      if (!search || g.name.toLowerCase().includes(search) ||
          parseProxyLabel(g.name).cleanName.toLowerCase().includes(search)) return true;

      const pinned = isPinnedView ? new Set(pinnedNodes[g.name]) : null;
      const matches = (g.all ?? []).filter(name =>
        (!pinned || pinned.has(name)) && (name.toLowerCase().includes(search) ||
          parseProxyLabelWithMeta(name, g.member_meta?.[name]).cleanName.toLowerCase().includes(search)),
      );
      if (matches.length) {
        memberMatches.set(g.name, matches);
        return true;
      }
      return !isPinnedView && getEffectiveChain(g, groupByName).some(h =>
        h.name.toLowerCase().includes(search) ||
          parseProxyLabelWithMeta(h.name, h).cleanName.toLowerCase().includes(search),
      );
    });
    return { filteredGroups, memberMatches };
  }, [visibleGroups, search, viewFilter, scenario, pinnedNodes, pinnedCounts, isPinnedView, groupByName]);

  const sections = useMemo(() => {
    const buckets: Record<ProxySectionId, ProxyGroup[]> = {
      business: [],
      infra: [],
      reject: [],
      pool: [],
    };
    for (const g of filteredGroups) {
      buckets[classifySection(g)].push(g);
    }
    return sectionMeta
      .map((sec) => ({
        ...sec,
        items: buckets[sec.id],
      }))
      .filter((sec) => sec.items.length > 0);
  }, [filteredGroups, sectionMeta]);

  const executeSwitch = useCallback(
    async (groupName: string, target: string) => {
      setSwitching({ group: groupName, target });
      setSwitchError(null);
      try {
        const res = await api.switchProxy(groupName, { target, close_conns: false });
        const grpClean = parseProxyLabel(res.group).cleanName;
        const nodeClean = parseProxyLabel(res.now).cleanName;
        if (res.group !== groupName || res.now !== target) {
          const warning = l(
            `未确认切换，内核返回的当前线路为 ${nodeClean || '—'}。`,
            `Switch not confirmed. The kernel reports ${nodeClean || '—'}.`,
          );
          setSwitchError(warning);
          toast.warning(warning);
          onRefresh();
          return;
        }
        toast.success(
          res.fixed
            ? l(
                `已切换 ${grpClean} → ${nodeClean}（已手动固定，自动切换暂停）`,
                `Switched ${grpClean} → ${nodeClean} (pinned manually; auto-switch paused)`,
              )
            : t('proxies.switchedTo', { group: grpClean, node: nodeClean }),
        );
        setPendingSwitch(null);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setSwitchError(msg);
        toast.error(t('proxies.switchFailed', { error: msg }), { duration: 8000 });
      } finally {
        setSwitching(null);
      }
    },
    [onRefresh, isEn, t],
  );

  const handleSelectMember = useCallback(
    (targetGroup: ProxyGroup, rawTarget: string) => {
      if (rawTarget === targetGroup.now) return;
      if (AUTO_GROUP_TYPES.has(targetGroup.type)) {
        setSwitchError(null);
        setPendingSwitch({ group: targetGroup, target: rawTarget });
        return;
      }
      void executeSwitch(targetGroup.name, rawTarget);
    },
    [executeSwitch],
  );

  const handleUnpin = useCallback(
    async (groupName: string) => {
      setUnpinningGroup(groupName);
      try {
        await api.unpinProxy(groupName);
        const grpClean = parseProxyLabel(groupName).cleanName;
        toast.success(
          l(
            `已解除 ${grpClean} 的手动固定，恢复自动切换`,
            `Unlocked ${grpClean}; automatic switching resumed`,
          ),
        );
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(
          l(`解除锁定失败：${msg}`, `Failed to unlock: ${msg}`),
          { duration: 8000 },
        );
      } finally {
        setUnpinningGroup(null);
      }
    },
    [onRefresh, isEn],
  );

  const handleDelayTest = useCallback(
    async (groupName: string) => {
      setTestingGroup(groupName);
      try {
        const res = await api.testDelay({
          group: groupName,
          preset,
          timeout_ms: 5000,
        });
        if (!res.results.length) {
          toast.warning(l('该组没有可测速的节点。', 'No testable nodes in this group.'));
          return;
        }
        setNodeDelays((prev) => {
          const next = { ...prev };
          for (const item of res.results) {
            next[`${groupName}::${item.name}`] = {
              delay_ms: item.delay_ms,
              alive: item.alive,
              error: item.error,
            };
          }
          return next;
        });
        const okCount = res.results.filter((r) => r.alive && r.delay_ms > 0).length;
        const grpClean = parseProxyLabel(groupName).cleanName;
        const notify = okCount === 0 ? toast.error : okCount === res.results.length ? toast.success : toast.warning;
        notify(
          l(
            `${grpClean} 测速完成：${okCount}/${res.results.length} 可用`,
            `${grpClean} tested: ${okCount}/${res.results.length} reachable`,
          ),
        );
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('proxies.delayFailed', { error: msg }), { duration: 8000 });
      } finally {
        setTestingGroup(null);
      }
    },
    [preset, onRefresh, isEn, t],
  );

  const handleNodeDelayTest = useCallback(
    async (groupName: string, rawNodeName: string) => {
      const key = `${groupName}::${rawNodeName}`;
      setTestingNodeKey(key);
      try {
        const res = await api.testDelay({
          name: rawNodeName,
          preset,
          timeout_ms: 5000,
        });
        const item = res.results.find(result => result.name === rawNodeName);
        const nodeClean = parseProxyLabel(rawNodeName).cleanName;
        if (item) {
          setNodeDelays((prev) => ({
            ...prev,
            [key]: {
              delay_ms: item.delay_ms,
              alive: item.alive,
              error: item.error,
            },
          }));
          if (item.alive && item.delay_ms > 0) {
            toast.success(t('proxies.delayOk', { node: nodeClean, delay: Math.round(item.delay_ms) }));
          } else {
            toast.warning(`${nodeClean} · ${item.error || l('测速失败', 'Test failed')}`);
          }
        } else {
          toast.warning(l('没有收到该节点的测速结果。', 'No test result for this node.'));
        }
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('proxies.delayFailed', { error: msg }), { duration: 8000 });
      } finally {
        setTestingNodeKey(null);
      }
    },
    [preset, onRefresh, t],
  );

  const handleTestAllVisible = useCallback(async () => {
    const targets = filteredGroups.filter((g) => !shouldSkipGroupBatchDelay(g));
    if (targets.length === 0 || testingAllProgress) return;

    setTestingAllProgress({ done: 0, total: targets.length });
    let cursor = 0;
    let done = 0;
    let okGroups = 0;
    let failedGroups = 0;
    const concurrency = Math.min(3, targets.length);
    const updates: Record<string, NodeDelaySnapshot> = {};

    const worker = async () => {
      while (cursor < targets.length) {
        const idx = cursor;
        cursor += 1;
        const g = targets[idx];
        try {
          const res = await api.testDelay({
            group: g.name,
            preset,
            timeout_ms: 5000,
          });
          for (const item of res.results) {
            updates[`${g.name}::${item.name}`] = {
              delay_ms: item.delay_ms,
              alive: item.alive,
              error: item.error,
            };
          }
          if (res.results.some((r) => r.alive && r.delay_ms > 0)) {
            okGroups += 1;
          }
        } catch {
          failedGroups += 1;
        } finally {
          done += 1;
          setTestingAllProgress({ done, total: targets.length });
        }
      }
    };

    await Promise.all(Array.from({ length: concurrency }, () => worker()));
    if (Object.keys(updates).length > 0) {
      setNodeDelays((prev) => ({ ...prev, ...updates }));
    }
    setTestingAllProgress(null);
    const summary = t('proxies.testAllDone', { ok: okGroups, total: targets.length });
    if (okGroups === 0) {
      toast.error(summary, { duration: 8000 });
    } else if (failedGroups > 0 || okGroups < targets.length) {
      toast.warning(summary, { duration: 6000 });
    } else {
      toast.success(summary);
    }
    onRefresh();
  }, [filteredGroups, testingAllProgress, preset, onRefresh, t]);

  const toggleExpandCard = useCallback((groupName: string) => {
    userToggledExpandRef.current = true;
    setExpandedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(groupName)) {
        next.delete(groupName);
      } else {
        next.add(groupName);
      }
      return next;
    });
  }, []);

  const handleSelectChainHop = useCallback(
    (cardGroupName: string, hop: ProxyChainHop) => {
      if (!hop.switchable || !groupByName.has(hop.name)) return;
      setActiveHopByCard((prev) => ({ ...prev, [cardGroupName]: hop.name }));
    },
    [groupByName],
  );

  const testing = Boolean(testingAllProgress || testingNodeKey || testingGroup);
  const customOptions = hideUnavailable || sortMode !== 'original' || preset !== 'gstatic_204';
  const filtersActive = Boolean(search) || viewFilter !== 'all';

  function clearFilters() {
    setViewFilter('all');
    setQuery('');
    setHideUnavailable(false);
    searchInput.current?.focus();
  }

  useEffect(() => {
    if (!mihomoConnected) {
      setPendingSwitch(null);
      setNodeDelays({});
    }
  }, [mihomoConnected]);

  if (!mihomoConnected || !visibleGroups.length) {
    const pending = loading && mihomoConnected && !error;
    return (
      <Panel className="h-auto items-center gap-3 py-12 text-center text-sm" padding="md">
        {pending ? <Loader2 className="h-5 w-5 animate-spin text-accent" /> : <EmptyStateGlyph variant="proxies" />}
        <h2 role="status" className="font-semibold text-text">
          {!mihomoConnected ? l('内核未连接', 'Kernel disconnected')
            : pending ? t('common.loading')
              : error ? l('无法加载策略组', 'Could not load proxy groups')
                : l('当前配置没有可用的策略组', 'No groups in this profile')}
        </h2>
        {!pending && (
          <>
            <p className="max-w-[52ch] break-words text-xs leading-relaxed text-text-3">
              {!mihomoConnected ? l('在首页启动内核后，即可选择线路和测速。', 'Start the kernel from Home to select and test routes.')
                : error || l('检查订阅中的策略组，或刷新线路列表。', 'Check the groups in your profile or refresh the list.')}
            </p>
            <div className="flex items-center gap-3">
              <Link to={mihomoConnected ? '/profiles' : '/'} className="inline-flex items-center gap-1 text-xs font-medium text-accent hover:underline">
                {mihomoConnected ? t('nav.profiles') : t('nav.home')} <ArrowRight className="h-3 w-3" />
              </Link>
              <Button size="sm" onClick={onRefresh}>{t('common.refresh')}</Button>
            </div>
          </>
        )}
      </Panel>
    );
  }

  return (
    <div className="space-y-4 min-w-0">
      <div className="@container space-y-3">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs leading-5 text-text-3">
          <span>{l('切换线路会影响经过该策略组的所有新连接。', 'Changing a route affects all new connections through that group.')}</span>
          <Link to="/rules" className="inline-flex items-center gap-1 font-medium text-accent hover:underline">
            {l('单独为服务、网站或应用分流', 'Route a service, website or app')} <ArrowRight className="h-3 w-3" />
          </Link>
        </div>
        <div className="flex flex-wrap items-center gap-2.5">
          <div className="relative min-w-[180px] max-w-[360px] flex-1">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-3" />
            <input
              ref={searchInput}
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape' && !e.nativeEvent.isComposing && query) {
                  e.stopPropagation();
                  setQuery('');
                }
              }}
              aria-label={t('proxies.searchPlaceholder')}
              placeholder={t('proxies.searchPlaceholder')}
              className="h-8 w-full rounded-lg border border-line bg-sunken pl-9 pr-8 text-xs text-text placeholder:text-text-3"
            />
            {query && (
              <button type="button" aria-label={l('清空搜索', 'Clear search')}
                className="absolute right-0 top-0 inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-lg text-text-3 hover:text-text"
                onClick={() => { setQuery(''); searchInput.current?.focus(); }}>
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <SegmentedSwitch<ProxyViewFilter>
            value={viewFilter}
            onChange={setViewFilter}
            ariaLabel={t('common.filter')}
            className={cn('max-w-full flex-wrap', scenarios.length > 0 && '@max-[46rem]:order-last')}
            options={[
              { value: 'all', label: t('proxies.filter.all') },
              ...scenarios.map((value) => ({ value, label: t(`proxies.scenario.${value}`) })),
              {
                value: 'pinned',
                label: t('proxies.filter.pinned'),
                badge: totalPinnedCount || undefined,
                icon: <Star className={cn('h-3 w-3', isPinnedView && 'fill-current')} />,
              },
              {
                value: 'chain',
                label: t('proxies.filter.chain'),
                badge: chainedGroupCount || undefined,
                icon: <Link2 className="h-3 w-3" />,
              },
            ]}
          />
          <div className="ml-auto flex flex-wrap items-center gap-2">
            <Button variant={optionsOpen || customOptions ? 'primary' : 'secondary'}
              aria-expanded={optionsOpen} aria-controls="route-options" onClick={() => setOptionsOpen(!optionsOpen)}>
              <SlidersHorizontal className="h-3.5 w-3.5" />
              {l('选项', 'Options')}
              {customOptions && <span className="h-1.5 w-1.5 rounded-full bg-accent" aria-label={l('已调整', 'Customized')} />}
            </Button>
            <Button
              variant="primary"
              title={l('测试列表中各组的所有可测速节点', 'Test all eligible nodes in the listed groups')}
              aria-busy={Boolean(testingAllProgress)}
              disabled={testing || !filteredGroups.some((g) => !shouldSkipGroupBatchDelay(g))}
              onClick={() => void handleTestAllVisible()}
            >
              {testingAllProgress ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Gauge className="h-3.5 w-3.5" />}
              {testingAllProgress
                ? t('proxies.testingAll', testingAllProgress)
                : filtersActive ? l('匹配组测速', 'Test groups') : t('proxies.testAll')}
            </Button>
            <Button variant="ghost" size="sm" onClick={onRefresh} aria-label={t('common.refresh')}
              title={t('common.refresh')} className="w-8 px-0">
              <RefreshCw className="h-3.5 w-3.5" />
            </Button>
          </div>
        </div>
        {scenario && (
          <p role="status" className="flex flex-wrap items-center gap-x-2 text-xs leading-5 text-text-2">
            {t(`proxies.scenario.${scenario}.hint`)}
            {scenario === 'ai' && (
              <Link to="/diagnostics?tab=service" className="inline-flex items-center gap-1 font-medium text-accent hover:underline">
                {l('核对实际出口', 'Check live routes')} <ArrowRight className="h-3 w-3" />
              </Link>
            )}
          </p>
        )}
        <div id="route-options" hidden={!optionsOpen}>
          <div className="flex flex-wrap items-center gap-x-5 gap-y-3 rounded-xl border border-line-subtle bg-raised px-4 py-3 text-xs text-text-3">
            <div className="flex flex-wrap items-center gap-2">
              {l('排序', 'Sort')}
              <SegmentedSwitch<ProxySortMode>
                value={sortMode}
                onChange={setSortMode}
                size="sm"
                ariaLabel={l('节点排序方式', 'Node sort order')}
                options={[
                  { value: 'original', label: l('原序', 'Default') },
                  { value: 'delay', label: l('延迟', 'Delay') },
                  { value: 'name', label: l('名称', 'Name') },
                ]}
              />
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {l('测速目标', 'Test endpoint')}
              <SegmentedSwitch<DelayPreset>
                value={preset}
                onChange={value => { setPreset(value); setNodeDelays({}); }}
                disabled={testing}
                size="sm"
                ariaLabel={l('测速预设端点', 'Delay test endpoint preset')}
                options={[
                  { value: 'gstatic_204', label: 'gstatic' },
                  { value: 'cloudflare_204', label: 'Cloudflare' },
                ]}
              />
            </div>
            <Button variant={hideUnavailable ? 'primary' : 'secondary'} size="sm"
              aria-pressed={hideUnavailable} onClick={() => setHideUnavailable(!hideUnavailable)}>
              <EyeOff className="h-3.5 w-3.5" />
              {l('隐藏不可用', 'Hide unavailable')}
            </Button>
          </div>
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          {l(`无法加载策略组：${error}`, `Failed to load proxy groups: ${error}`)}
        </div>
      )}

      {sections.length === 0 ? (
        <Panel className="h-auto items-center gap-3 py-12 text-center text-xs text-text-3" padding="md">
          <EmptyStateGlyph variant="proxies" />
          <p role="status" className="max-w-[46ch] leading-relaxed">
            {search ? l('没有找到匹配的策略组或节点。', 'No groups or nodes match your search.')
              : isPinnedView ? l('点击节点旁的星标，即可在这里快速找到它。', 'Use the star next to a node to find it here.')
                : t('proxies.chainEmpty')}
          </p>
          <Button variant="secondary" onClick={clearFilters}>{t('proxies.showAllGroups')}</Button>
        </Panel>
      ) : (
        sections.map((section) => {
          const collapsible = section.collapsible && !filtersActive;
          const isCollapsed = collapsible && !expandedSections[section.id];
          return (
            <section key={section.id} className="space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  {collapsible ? (
                    <button
                      type="button"
                      onClick={() =>
                        setExpandedSections((prev) => ({
                          ...prev,
                          [section.id]: !prev[section.id],
                        }))
                      }
                      aria-expanded={!isCollapsed}
                      className="inline-flex min-h-6 items-center gap-1.5 text-sm font-semibold text-text cjk-label hover:text-accent cursor-pointer"
                    >
                      {isCollapsed ? (
                        <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
                      ) : (
                        <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
                      )}
                      {section.title}
                    </button>
                  ) : (
                    <h2 className="text-sm font-semibold text-text cjk-label">
                      {section.title}
                    </h2>
                  )}
                  <span className="font-mono text-micro text-text-faint tabular-nums">
                    {section.items.length}
                  </span>
                </div>
                {section.desc && <p className="text-xs text-text-faint">{section.desc}</p>}
              </div>

              {!isCollapsed && (
                <div className="flex flex-wrap items-start gap-3">
                  {section.items.map((g) => {
                    const cardLabel = parseProxyLabel(g.name);
                    const kernelLocked = Boolean(g.fixed && g.fixed.trim() !== '');
                    const rawMembers = g.all ?? [];
                    const groupPinnedCount = pinnedCounts.get(g.name) ?? 0;
                    const matches = memberMatches.get(g.name);
                    const showSearchMatch = Boolean(matches && filteredGroups.length === 1);
                    const isExpanded = isPinnedView || showSearchMatch || expandedGroups.has(g.name);
                    const isAuto = AUTO_GROUP_TYPES.has(g.type);
                    const hasDialerChain = isGroupDialerChained(g, groupByName);
                    const effectiveChain = getEffectiveChain(g, groupByName);
                    const currentNodeKey = g.now ? `${g.name}::${g.now}` : '';
                    const currentTest = nodeDelays[currentNodeKey];
                    const delay = currentTest?.delay_ms ?? g.delay_ms;
                    const alive = currentTest?.alive ?? g.alive;
                    const delayHealth = resolveDelayHealth(currentTest ? undefined : g.delay_health, alive, delay);
                    const testableCurrent = Boolean(g.now && !isBuiltinDelayTarget(g.now));
                    const hasValidDelay = testableCurrent && alive && Number.isFinite(delay) && delay > 0;
                    const validHistory = (g.history ?? []).filter((p) => Number.isFinite(p.delay));
                    const hasHistory = validHistory.length > 0;
                    const hasFailedHistory = testableCurrent && !alive && (Boolean(currentTest) || validHistory.some(p => p.delay <= 0));
                    const isTestingCurrent = Boolean(currentNodeKey && testingNodeKey === currentNodeKey);

                    // Resolve which hop group is currently active in the expanded editor
                    const preferredHopName = matches || isPinnedView ? undefined : activeHopByCard[g.name];
                    const preferredHopValid = Boolean(
                      preferredHopName &&
                        groupByName.has(preferredHopName) &&
                        effectiveChain.some(
                          (h) => h.switchable && h.name === preferredHopName,
                        ),
                    );
                    const activeHopGroup = preferredHopName && preferredHopValid
                      ? groupByName.get(preferredHopName)!
                      : g;
                    const isEditingSubHop = activeHopGroup.name !== g.name;
                    const activeHopLocked = Boolean(
                      activeHopGroup.fixed && activeHopGroup.fixed.trim() !== '',
                    );
                    const activeHopIsAuto = AUTO_GROUP_TYPES.has(activeHopGroup.type);
                    const sortedMembers = isExpanded
                      ? buildProxyMemberRows(matches ? { ...activeHopGroup, all: matches } : activeHopGroup, {
                          pinned: pinnedNodes[activeHopGroup.name] ?? [],
                          pinnedOnly: isPinnedView && !isEditingSubHop,
                          hideUnavailable,
                          sortMode,
                          nodeDelays,
                        })
                      : [];
                    const switchableHopCount = effectiveChain.filter(
                      (h) => h.switchable && groupByName.has(h.name),
                    ).length;

                    return (
                      <div
                        key={g.name}
                        ref={(node) => {
                          if (node) {
                            groupRefs.current.set(g.name, node);
                          } else {
                            groupRefs.current.delete(g.name);
                          }
                        }}
                        className={cn(
                          'min-w-0 scroll-mt-20 grow basis-full',
                          !isExpanded && 'xl:basis-[calc(50%-0.375rem)]',
                        )}
                      >
                        <Panel
                          padding="sm"
                          className={cn(
                            'gap-2.5 starline-glass-card',
                            kernelLocked && 'border-warn-border',
                            isExpanded && !kernelLocked && 'border-accent-border/50',
                          )}
                        >
                          {/* Compact single-row clickable header (zero duplicate counts / zero heavy button bars) */}
                          <div className="flex items-center justify-between gap-2 min-w-0">
                            <button
                              type="button"
                              aria-expanded={isExpanded}
                              disabled={isPinnedView || showSearchMatch}
                              onClick={() => {
                                if (!isPinnedView) toggleExpandCard(g.name);
                              }}
                              className={cn(
                                'flex flex-1 flex-col gap-1 min-w-0 text-left rounded-md -m-1 p-1 transition-colors',
                                !isPinnedView && !showSearchMatch && 'hover:bg-hover/25 cursor-pointer',
                              )}
                            >
                              <div className="flex items-center gap-1.5 min-w-0 flex-wrap">
                                <span aria-hidden="true" className={cn('h-1.5 w-1.5 shrink-0 rounded-full',
                                  hasValidDelay ? 'bg-ok' : hasFailedHistory ? 'bg-err' : 'bg-text-faint')} />
                                <h3
                                  className="text-sm font-semibold text-text cjk-truncate min-w-0"
                                  title={g.name}
                                >
                                  {cardLabel.cleanName}
                                </h3>
                                {cardLabel.providerTag && (
                                  <span className="text-micro text-text-faint shrink-0 whitespace-nowrap">
                                    {cardLabel.providerTag}
                                  </span>
                                )}
                                {isAuto && (
                                  <span className="text-micro text-text-faint shrink-0 whitespace-nowrap">
                                    {formatGroupTypeLabel(g.type, locale)}
                                  </span>
                                )}
                                {scenario && !g.scenario_ready && (
                                  <Badge tone="warn" size="xs">{t('proxies.scenario.check')}</Badge>
                                )}
                                {hasDialerChain && (
                                  <Badge tone="accent" size="xs">
                                    <Link2 className="h-2.5 w-2.5" aria-hidden="true" />
                                    {t('proxies.filter.chain')}
                                  </Badge>
                                )}
                                {groupPinnedCount > 0 && (
                                  <span
                                    className="inline-flex items-center gap-0.5 font-mono text-micro text-text-3 tabular-nums shrink-0"
                                    title={t('proxies.pinnedCount', { count: groupPinnedCount })}
                                    aria-label={t('proxies.pinnedCount', { count: groupPinnedCount })}
                                  >
                                    <Star
                                      className="h-2.5 w-2.5 text-warn fill-current shrink-0"
                                      aria-hidden="true"
                                    />
                                    <span>{groupPinnedCount}</span>
                                  </span>
                                )}
                                {kernelLocked && (
                                  <Badge tone="warn" size="xs">
                                    <Lock className="h-2.5 w-2.5" aria-hidden="true" />
                                    {t('proxies.lockedShort')}
                                  </Badge>
                                )}
                              </div>

                              <ChainPathStrip
                                group={g}
                                groupByName={groupByName}
                                variant="compact"
                              />
                            </button>

                            <div className="flex items-center gap-1.5 shrink-0">
                              {hasHistory && testableCurrent && (
                                <Sparkline
                                  points={g.history ?? []}
                                  alive={g.alive}
                                  width={56}
                                  height={18}
                                />
                              )}

                              <span
                                className={cn(
                                  'font-mono text-xs tabular-nums whitespace-nowrap min-w-[44px] text-right',
                                  hasValidDelay
                                    ? delayHealthTextClass(delayHealth)
                                    : hasFailedHistory
                                      ? 'text-micro text-err'
                                      : 'text-micro text-text-faint',
                                )}
                              >
                                {!testableCurrent ? '—' : hasValidDelay
                                  ? formatDelay(delay)
                                  : hasFailedHistory
                                    ? l('失败', 'Failed')
                                    : t('proxies.untested')}
                              </span>

                              {!isExpanded && <span
                                className="font-mono text-micro text-text-faint tabular-nums min-w-[18px] text-right"
                                title={t('proxies.memberCountTitle', { count: matches?.length ?? rawMembers.length })}
                              >
                                {matches?.length ?? rawMembers.length}
                              </span>}

                              {testableCurrent && (
                                <button
                                  type="button"
                                  disabled={testing}
                                  onClick={() => void handleNodeDelayTest(g.name, g.now)}
                                  aria-label={`${t('proxies.testActive')}: ${g.now}`}
                                  title={`${t('proxies.testActive')}: ${g.now}`}
                                  className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-faint hover:bg-hover/45 hover:text-accent transition-colors cursor-pointer disabled:cursor-wait shrink-0"
                                >
                                  {isTestingCurrent ? (
                                    <Loader2 className="h-3.5 w-3.5 animate-spin text-accent" />
                                  ) : (
                                    <Zap className="h-3.5 w-3.5" />
                                  )}
                                </button>
                              )}

                              {!isPinnedView && !showSearchMatch && (
                                <button
                                  type="button"
                                  aria-label={
                                    isExpanded
                                      ? t('proxies.collapseMembers')
                                      : t('proxies.expandMembers')
                                  }
                                  onClick={() => toggleExpandCard(g.name)}
                                  className="inline-flex h-6 w-6 items-center justify-center rounded-md text-text-faint hover:bg-hover/40 hover:text-text transition-colors cursor-pointer shrink-0"
                                >
                                  {isExpanded ? (
                                    <ChevronDown className="h-3.5 w-3.5" />
                                  ) : (
                                    <ChevronRight className="h-3.5 w-3.5" />
                                  )}
                                </button>
                              )}
                            </div>
                          </div>

                          {/* Divergence warning */}
                          {g.cache_diverged && (
                            <div className="flex items-center gap-1.5 rounded-md bg-warn-soft/50 px-2.5 py-1.5 text-xs text-warn">
                              <AlertTriangle className="h-3 w-3 shrink-0" />
                              <span className="cjk-truncate">
                                {t('proxies.cacheDiverged')}
                                {g.configured_first
                                  ? ` (${parseProxyLabelWithMeta(g.configured_first, g.member_meta?.[g.configured_first]).cleanName})`
                                  : ''}
                              </span>
                            </div>
                          )}

                          {/* Expanded area: interactive chain hop strip + focused hop toolbar + structured member grid */}
                          {isExpanded && (
                            <div className="space-y-2.5 border-t border-line-subtle pt-2.5">
                              {!matches && !isPinnedView && (switchableHopCount > 1 || hasDialerChain) && (
                                <div className="rounded-lg starline-glass-trough px-2.5 py-2">
                                  <ChainPathStrip
                                    group={g}
                                    groupByName={groupByName}
                                    variant="interactive"
                                    activeHopName={activeHopGroup.name}
                                    onSelectHop={(hop) => handleSelectChainHop(g.name, hop)}
                                  />
                                </div>
                              )}

                              <div className="flex flex-wrap items-center justify-between gap-2 min-w-0">
                                <div className="flex flex-wrap items-center gap-1.5 min-w-0 text-xs text-text-3">
                                  {isEditingSubHop ? (
                                    <>
                                      <span className="font-medium text-accent cjk-truncate max-w-[200px]" title={activeHopGroup.name}>
                                        {t('proxies.chain.editingHop', {
                                          group: parseProxyLabel(activeHopGroup.name).cleanName,
                                        })}
                                      </span>
                                      <span className="text-text-faint shrink-0">
                                        {formatGroupTypeLabel(activeHopGroup.type, locale)}
                                      </span>
                                    </>
                                  ) : matches ? (
                                    <span>{l(`匹配 ${sortedMembers.length} 个节点`, `${sortedMembers.length} matching nodes`)}</span>
                                  ) : !isPinnedView && switchableHopCount > 1 ? (
                                    <span className="text-text-faint">
                                      {t('proxies.chain.switchHopHint')}
                                    </span>
                                  ) : (
                                    <span className="text-text-faint tabular-nums">
                                      {t('proxies.memberCountTitle', {
                                        count: sortedMembers.length,
                                      })}
                                    </span>
                                  )}

                                  {activeHopLocked && (
                                    <Badge tone="warn" size="xs">
                                      <Lock className="h-2.5 w-2.5" aria-hidden="true" />
                                      {t('proxies.groupLockHint')}
                                      <HelpTip
                                        text={GLOSSARY.fixed_lock.summary}
                                        label={l('什么是已手动固定？', 'What is a manual lock?')}
                                      />
                                    </Badge>
                                  )}
                                </div>

                                <div className="flex items-center gap-1.5 shrink-0">
                                  <Button
                                    variant="secondary"
                                    size="xs"
                                    loading={testingGroup === activeHopGroup.name}
                                    disabled={testing || !(activeHopGroup.all ?? []).some(name => !isBuiltinDelayTarget(name))}
                                    onClick={() => void handleDelayTest(activeHopGroup.name)}
                                  >
                                    <Gauge className="h-3 w-3" />
                                    {isEditingSubHop ? t('proxies.testHop') : l('整组测速', 'Test group')}
                                  </Button>
                                  {activeHopLocked && (
                                    <Button
                                      variant="secondary"
                                      size="xs"
                                      loading={unpinningGroup === activeHopGroup.name}
                                      disabled={switchPending || Boolean(unpinningGroup)}
                                      onClick={() => void handleUnpin(activeHopGroup.name)}
                                      className="border-warn-border bg-warn-soft text-warn hover:border-warn hover:bg-hover hover:text-warn"
                                    >
                                      <Unlock className="h-3 w-3" />
                                      {t('proxies.hopUnlock')}
                                    </Button>
                                  )}
                                </div>
                              </div>

                              {sortedMembers.length === 0 && (
                                <div className="flex flex-wrap items-center gap-2 py-2 text-xs text-text-3">
                                  {l('没有可显示的节点。', 'No nodes to display.')}
                                  {hideUnavailable && (
                                    <Button size="xs" onClick={() => setHideUnavailable(false)}>
                                      {l('显示不可用节点', 'Show unavailable nodes')}
                                    </Button>
                                  )}
                                </div>
                              )}
                              {sortedMembers.length > 0 && (
                                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                                  {sortedMembers.map((row) => {
                                    const { rawMember, nodeKey, isFav, meta, parsed, displayDelayMs, showTimeout } = row;
                                    const selected = rawMember === activeHopGroup.now;
                                    const isTestingNode = testingNodeKey === nodeKey;
                                    const isSwitching = switching?.group === activeHopGroup.name && switching.target === rawMember;
                                    const builtin = isBuiltinDelayTarget(rawMember);
                                    const hasMemberRelay = Boolean(meta?.dialer_proxy?.trim());

                                    const titleParts = [rawMember];
                                    if (meta?.dialer_proxy) {
                                      titleParts.push(
                                        `(${t('proxies.relayBound', { target: meta.dialer_proxy })})`,
                                      );
                                    }
                                    if (activeHopIsAuto) {
                                      titleParts.push(
                                        l(
                                          '· 切换后将手动固定该自动组',
                                          '· Switching pins this auto group manually',
                                        ),
                                      );
                                    }

                                    return (
                                      <div
                                        key={rawMember}
                                        className={cn(
                                          'group/chip flex items-center justify-between h-10 w-full min-w-0 rounded-lg border transition-colors',
                                          selected
                                            ? 'border-accent-border bg-selected text-accent shadow-inset-highlight'
                                            : isFav
                                              ? 'border-transparent bg-hover/28 text-text hover:bg-hover/48'
                                              : 'border-line-subtle bg-sunken/50 text-text-2 hover:bg-hover/40 hover:text-text',
                                        )}
                                      >
                                        <button
                                          type="button"
                                          aria-pressed={selected}
                                          aria-busy={isSwitching}
                                          disabled={selected || switchPending || Boolean(unpinningGroup)}
                                          onClick={() => handleSelectMember(activeHopGroup, rawMember)}
                                          title={titleParts.join(' ')}
                                          className={cn(
                                            'flex flex-1 items-center gap-1.5 h-full min-w-0 pl-2 pr-1 text-xs font-normal text-left',
                                            selected ? 'cursor-default' : 'cursor-pointer',
                                          )}
                                        >
                                          {isSwitching ? <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-accent" />
                                            : selected && <Check className="h-3.5 w-3.5 shrink-0 text-accent" aria-hidden="true" />}
                                          {hasMemberRelay && (
                                            <Link2
                                              className={cn(
                                                'h-3 w-3 shrink-0',
                                                selected ? 'text-accent' : 'text-accent/75',
                                              )}
                                              aria-hidden="true"
                                            />
                                          )}
                                          <span className="cjk-truncate min-w-0 flex-1">
                                            {parsed.cleanName}
                                          </span>
                                          {parsed.protocol && (
                                            <span className="font-mono text-micro text-text-faint shrink-0">
                                              {parsed.protocol}
                                            </span>
                                          )}
                                          {parsed.multiplier && (
                                            <span className="font-mono text-micro text-text-faint shrink-0">
                                              {parsed.multiplier}
                                            </span>
                                          )}
                                          {builtin ? null : showTimeout ? (
                                            <span className="font-mono text-micro text-err tabular-nums shrink-0">
                                              {l('失败', 'Failed')}
                                            </span>
                                          ) : displayDelayMs > 0 && (nodeDelays[nodeKey]?.alive ?? meta?.alive) ? (
                                            <span
                                              className={cn(
                                                'font-mono text-micro tabular-nums shrink-0',
                                                delayHealthTextClass(
                                                  resolveDelayHealth(undefined, true, displayDelayMs),
                                                ),
                                              )}
                                            >
                                              {Math.round(displayDelayMs)}ms
                                            </span>
                                          ) : null}
                                        </button>

                                        {!builtin && <button
                                          type="button"
                                          disabled={testing}
                                          onClick={(e) => {
                                            e.stopPropagation();
                                            void handleNodeDelayTest(activeHopGroup.name, rawMember);
                                          }}
                                          aria-label={`${t('proxies.testNode')}: ${rawMember}`}
                                          title={`${t('proxies.testNode')}: ${rawMember}`}
                                          className={cn(
                                            'inline-flex h-7 w-6 items-center justify-center rounded-sm text-text-3 transition-opacity hover:text-accent cursor-pointer shrink-0',
                                            isTestingNode
                                              ? 'opacity-100'
                                              : 'opacity-0 group-hover/chip:opacity-100 group-focus-within/chip:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100',
                                          )}
                                        >
                                          {isTestingNode ? (
                                            <Loader2 className="h-3 w-3 animate-spin text-accent" />
                                          ) : (
                                            <Zap className="h-3 w-3" />
                                          )}
                                        </button>}

                                        <button
                                          type="button"
                                          aria-pressed={isFav}
                                          aria-label={
                                            isFav
                                              ? `${t('proxies.unpin')}: ${rawMember}`
                                              : `${t('proxies.pin')}: ${rawMember}`
                                          }
                                          title={isFav ? t('proxies.unpin') : t('proxies.pin')}
                                          onClick={(e) => {
                                            e.stopPropagation();
                                            togglePinnedNode(activeHopGroup.name, rawMember);
                                          }}
                                          className={cn(
                                            'inline-flex h-7 w-7 items-center justify-center rounded-r-md transition-colors cursor-pointer shrink-0',
                                            isFav
                                              ? 'text-warn opacity-100 hover:text-warn'
                                              : 'text-text-faint hover:text-warn',
                                          )}
                                        >
                                          <Star
                                            className={cn('h-3 w-3', isFav && 'fill-current')}
                                            aria-hidden="true"
                                          />
                                        </button>
                                      </div>
                                    );
                                  })}
                                </div>
                              )}
                            </div>
                          )}
                        </Panel>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          );
        })
      )}

      {/* ConfirmAction for Fallback / URLTest / LoadBalance */}
      <ConfirmAction
        open={Boolean(pendingSwitch)}
        onOpenChange={(open) => {
          if (!open) setPendingSwitch(null);
        }}
        title={l(
          '手动选择将暂停自动切换',
          'Manual selection pauses automatic switching',
        )}
        tone="warn"
        pending={switchPending}
        error={switchError}
        confirmLabel={l('确认切换', 'Confirm Switch')}
        description={
          pendingSwitch &&
          (isEn ? (
            <span>
              Switch{' '}
              <span className="font-mono font-medium text-text" title={pendingSwitch.group.name}>
                {parseProxyLabel(pendingSwitch.group.name).cleanName}
              </span>{' '}
              (<span className="font-mono">{formatGroupTypeLabel(pendingSwitch.group.type, locale)}</span>) to{' '}
              <span className="font-mono font-medium text-accent" title={pendingSwitch.target}>
                {parseProxyLabel(pendingSwitch.target).cleanName}
              </span>
              .
            </span>
          ) : (
            <span>
              准备将{' '}
              <span className="font-mono font-medium text-text" title={pendingSwitch.group.name}>
                {parseProxyLabel(pendingSwitch.group.name).cleanName}
              </span>
              （<span className="font-mono">{formatGroupTypeLabel(pendingSwitch.group.type, locale)}</span>）切换至{' '}
              <span className="font-mono font-medium text-accent" title={pendingSwitch.target}>
                {parseProxyLabel(pendingSwitch.target).cleanName}
              </span>
              。
            </span>
          ))
        }
        impact={l(
          '经过该组的新连接将使用所选线路。点击「解除锁定」可恢复自动切换。',
          'New connections through this group will use the selected route. Choose Unlock to resume automatic switching.',
        )}
        onConfirm={() => {
          if (pendingSwitch) {
            const current = groupByName.get(pendingSwitch.group.name);
            if (!current || current.type !== pendingSwitch.group.type || !current.all?.includes(pendingSwitch.target)) {
              setPendingSwitch(null);
              toast.warning(l('策略组已变化，请重新选择线路。', 'The group changed. Choose a route again.'));
              return;
            }
            return executeSwitch(current.name, pendingSwitch.target);
          }
        }}
      />
    </div>
  );
}
