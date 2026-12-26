import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  AlertTriangle,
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
  formatGroupTypeLabel,
  getEffectiveChain,
  isGroupChained,
  isGroupDialerChained,
  parseProxyLabel,
  parseProxyLabelWithMeta,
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
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}

const AUTO_GROUP_TYPES = new Set(['Fallback', 'URLTest', 'LoadBalance']);

type ProxySectionId = ProxyTier | 'reject';
type ProxyViewFilter = 'all' | 'chain' | 'pinned';
type ProxySortMode = 'original' | 'delay' | 'name';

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

interface NodeDelaySnapshot {
  delay_ms: number;
  alive: boolean;
  error?: string;
}

export function ProxiesPage({ groups, loading, error, onRefresh }: ProxiesPageProps) {
  const { locale, t } = useI18n();
  const { pinnedNodes, togglePinnedNode } = usePreferences();
  const isEn = locale === 'en-US';
  const l = (zh: string, en: string) => (isEn ? en : zh);

  const [searchParams] = useSearchParams();
  const targetGroupParam = searchParams.get('group');
  const [query, setQuery] = useState('');
  const [viewFilter, setViewFilter] = useState<ProxyViewFilter>('all');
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
  const [switchPending, setSwitchPending] = useState(false);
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
        title: l('业务入口', 'Business Groups'),
        desc: l('常用业务分流组', 'Primary routing groups'),
      },
      {
        id: 'infra',
        title: l('基础与容灾组', 'Infrastructure & Failover'),
        desc: l('容灾与测速基础组', 'Failover & probe groups'),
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
        desc: l('底层候选节点池', 'Underlying node pools'),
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

  const totalPinnedCount = useMemo(() => {
    if (visibleGroups.length === 0) {
      return Object.values(pinnedNodes).reduce((sum, list) => sum + list.length, 0);
    }
    let count = 0;
    for (const g of visibleGroups) {
      const pinnedList = pinnedNodes[g.name];
      if (!pinnedList || pinnedList.length === 0) continue;
      const memberSet = new Set(g.all ?? []);
      for (const name of pinnedList) {
        if (memberSet.has(name)) count += 1;
      }
    }
    return count;
  }, [visibleGroups, pinnedNodes]);

  const filteredGroups = useMemo(() => {
    const q = query.trim().toLowerCase();
    return visibleGroups.filter((g) => {
      if (viewFilter === 'pinned') {
        const pinnedList = pinnedNodes[g.name] ?? [];
        const memberSet = new Set(g.all ?? []);
        if (!pinnedList.some((m) => memberSet.has(m))) return false;
      } else if (viewFilter === 'chain') {
        if (!isGroupChained(g, groupByName)) return false;
      }
      if (!q) return true;
      const nameClean = parseProxyLabel(g.name).cleanName.toLowerCase();
      const nowClean = g.now ? parseProxyLabel(g.now).cleanName.toLowerCase() : '';
      if (
        g.name.toLowerCase().includes(q) ||
        nameClean.includes(q) ||
        g.now.toLowerCase().includes(q) ||
        nowClean.includes(q)
      ) {
        return true;
      }
      if (
        (g.all ?? []).some(
          (m) =>
            m.toLowerCase().includes(q) ||
            parseProxyLabelWithMeta(m, g.member_meta?.[m]).cleanName.toLowerCase().includes(q),
        )
      ) {
        return true;
      }
      const chain = getEffectiveChain(g, groupByName);
      return chain.some(
        (h) =>
          h.name.toLowerCase().includes(q) ||
          parseProxyLabelWithMeta(h.name, h).cleanName.toLowerCase().includes(q),
      );
    });
  }, [visibleGroups, query, viewFilter, pinnedNodes, groupByName]);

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
      setSwitchPending(true);
      setSwitchError(null);
      try {
        const res = await api.switchProxy(groupName, { target, close_conns: false });
        const grpClean = parseProxyLabel(res.group).cleanName;
        const nodeClean = parseProxyLabel(res.now).cleanName;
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
        setSwitchPending(false);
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
        const okCount = res.results.filter((r) => r.alive).length;
        const grpClean = parseProxyLabel(groupName).cleanName;
        toast.success(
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
        const item = res.results[0];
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
            toast.warning(`${nodeClean} · ${item.error || t('proxies.timeout')}`);
          }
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
          if (res.results.some((r) => r.alive)) {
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

  const isPinnedView = viewFilter === 'pinned';

  return (
    <div className="space-y-4 min-w-0">
      {/* Lightweight floating toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 py-0.5">
        <div className="flex flex-wrap items-center gap-2 min-w-0 flex-1">
          <div className="relative flex-1 min-w-[180px] max-w-[300px]">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label={t('proxies.searchPlaceholder')}
              placeholder={t('proxies.searchPlaceholder')}
              className="h-8 w-full rounded-md starline-glass-trough pl-8 pr-3 text-xs text-text placeholder:text-text-faint"
            />
          </div>

          <SegmentedSwitch<ProxyViewFilter>
            value={viewFilter}
            onChange={setViewFilter}
            size="sm"
            ariaLabel={t('common.filter')}
            options={[
              { value: 'all', label: t('proxies.filter.all') },
              {
                value: 'chain',
                label: t('proxies.filter.chain'),
                badge: chainedGroupCount > 0 ? chainedGroupCount : undefined,
                icon: <Link2 className="h-3 w-3" />,
              },
              {
                value: 'pinned',
                label: t('proxies.filter.pinned'),
                badge: totalPinnedCount > 0 ? totalPinnedCount : undefined,
                icon: <Star className={cn('h-3 w-3', viewFilter === 'pinned' && 'fill-current')} />,
              },
            ]}
          />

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

          <Button
            variant={hideUnavailable ? 'primary' : 'secondary'}
            size="sm"
            aria-pressed={hideUnavailable}
            onClick={() => setHideUnavailable((v) => !v)}
            className="h-8"
          >
            <EyeOff className="h-3.5 w-3.5" />
            {l('隐藏不可用', 'Hide unavailable')}
          </Button>
        </div>

        <div className="flex flex-wrap items-center gap-2 shrink-0">
          <SegmentedSwitch<DelayPreset>
            value={preset}
            onChange={setPreset}
            size="sm"
            ariaLabel={l('测速预设端点', 'Delay test endpoint preset')}
            options={[
              { value: 'gstatic_204', label: 'gstatic' },
              { value: 'cloudflare_204', label: 'cloudflare' },
            ]}
          />
          <Button
            variant="secondary"
            size="sm"
            loading={Boolean(testingAllProgress)}
            disabled={!filteredGroups.some((g) => !shouldSkipGroupBatchDelay(g))}
            onClick={() => void handleTestAllVisible()}
          >
            <Gauge className="h-3.5 w-3.5" />
            {testingAllProgress
              ? t('proxies.testingAll', {
                  done: testingAllProgress.done,
                  total: testingAllProgress.total,
                })
              : t('proxies.testAll')}
          </Button>
          <Button
            variant="ghost"
            size="sm"
            onClick={onRefresh}
            aria-label={t('common.refresh')}
            title={t('common.refresh')}
            className="w-8 px-0"
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          {l(`无法加载策略组：${error}`, `Failed to load proxy groups: ${error}`)}
        </div>
      )}

      {loading && groups.length === 0 ? (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-3">
          {[0, 1, 2, 3].map((i) => (
            <Panel key={i} className="h-24 animate-pulse" padding="none" />
          ))}
        </div>
      ) : sections.length === 0 ? (
        <Panel className="h-auto py-12 items-center justify-center text-center text-xs text-text-3 gap-2.5" padding="md">
          <EmptyStateGlyph variant="proxies" />
          <p className="max-w-[46ch] leading-relaxed">
            {viewFilter === 'pinned' && totalPinnedCount === 0
              ? t('proxies.pinnedEmpty')
              : viewFilter === 'chain'
                ? t('proxies.chainEmpty')
                : query.trim()
                  ? t('proxies.empty')
                  : l('暂无可展示的策略组', 'No proxy groups available')}
          </p>
          {viewFilter !== 'all' && (
            <Button
              variant="secondary"
              size="xs"
              className="h-7 px-2.5 text-xs"
              onClick={() => setViewFilter('all')}
            >
              {t('proxies.showAllGroups')}
            </Button>
          )}
        </Panel>
      ) : (
        sections.map((section) => {
          const isCollapsed =
            Boolean(section.collapsible) &&
            !expandedSections[section.id] &&
            !query.trim() &&
            viewFilter === 'all';
          return (
            <section key={section.id} className="space-y-2.5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  {section.collapsible ? (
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
                <p className="text-xs text-text-faint">{section.desc}</p>
              </div>

              {!isCollapsed && (
                <div className="grid grid-cols-1 xl:grid-cols-2 gap-3 items-start">
                  {section.items.map((g) => {
                    const cardLabel = parseProxyLabel(g.name);
                    const kernelLocked = Boolean(g.fixed && g.fixed.trim() !== '');
                    const rawMembers = g.all ?? [];
                    const groupPinnedList = pinnedNodes[g.name] ?? [];
                    const groupPinnedSet = new Set(groupPinnedList);
                    const groupPinnedCount = rawMembers.filter((m) => groupPinnedSet.has(m)).length;

                    const isExpanded = isPinnedView || expandedGroups.has(g.name);
                    const isAuto = AUTO_GROUP_TYPES.has(g.type);
                    const hasDialerChain = isGroupDialerChained(g, groupByName);
                    const effectiveChain = getEffectiveChain(g, groupByName);
                    const delayHealth = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
                    const hasValidDelay = Number.isFinite(g.delay_ms) && g.delay_ms > 0;
                    const validHistory = (g.history ?? []).filter((p) => Number.isFinite(p.delay));
                    const hasHistory = validHistory.length > 0;
                    const hasFailedHistory =
                      !g.alive &&
                      !hasValidDelay &&
                      validHistory.some((p) => p.delay <= 0);
                    const currentNodeKey = g.now ? `${g.name}::${g.now}` : '';
                    const isTestingCurrent = Boolean(currentNodeKey && testingNodeKey === currentNodeKey);

                    // Resolve which hop group is currently active in the expanded editor
                    const preferredHopName = activeHopByCard[g.name];
                    const preferredHopValid = Boolean(
                      preferredHopName &&
                        groupByName.has(preferredHopName) &&
                        effectiveChain.some(
                          (h) => h.switchable && h.name === preferredHopName,
                        ),
                    );
                    const activeHopGroup = preferredHopValid
                      ? groupByName.get(preferredHopName)!
                      : g;
                    const isEditingSubHop = activeHopGroup.name !== g.name;
                    const activeHopLocked = Boolean(
                      activeHopGroup.fixed && activeHopGroup.fixed.trim() !== '',
                    );
                    const activeHopIsAuto = AUTO_GROUP_TYPES.has(activeHopGroup.type);
                    const activeHopMeta = activeHopGroup.member_meta ?? {};
                    const activeHopPinnedList = pinnedNodes[activeHopGroup.name] ?? [];
                    const activeHopPinnedSet = new Set(activeHopPinnedList);
                    const activeHopPinnedOrder = new Map(
                      activeHopPinnedList.map((name, idx) => [name, idx]),
                    );
                    const activeHopRawMembers = activeHopGroup.all ?? [];
                    const getMemberDelayMs = (rawMember: string): number => {
                      const snap = nodeDelays[`${activeHopGroup.name}::${rawMember}`];
                      if (snap) {
                        return snap.alive && snap.delay_ms > 0 ? snap.delay_ms : 0;
                      }
                      const meta = activeHopMeta[rawMember];
                      return meta && meta.delay_ms > 0 ? meta.delay_ms : 0;
                    };
                    const isMemberUnavailable = (rawMember: string): boolean => {
                      if (rawMember === activeHopGroup.now) return false;
                      if (isBuiltinDelayTarget(rawMember)) return false;
                      const snap = nodeDelays[`${activeHopGroup.name}::${rawMember}`];
                      if (snap) return !snap.alive;
                      const meta = activeHopMeta[rawMember];
                      if (!meta) return false;
                      return meta.alive === false && !meta.is_group;
                    };
                    const compareMembers = (a: string, b: string): number => {
                      if (sortMode === 'delay') {
                        const da = getMemberDelayMs(a);
                        const db = getMemberDelayMs(b);
                        const aValid = da > 0;
                        const bValid = db > 0;
                        if (aValid && bValid && da !== db) return da - db;
                        if (aValid !== bValid) return aValid ? -1 : 1;
                      } else if (sortMode === 'name') {
                        const na = parseProxyLabelWithMeta(a, activeHopMeta[a]).cleanName;
                        const nb = parseProxyLabelWithMeta(b, activeHopMeta[b]).cleanName;
                        return na.localeCompare(nb, undefined, { numeric: true, sensitivity: 'base' });
                      }
                      return 0;
                    };
                    const sortedMembers = (() => {
                      const visiblePool = hideUnavailable
                        ? activeHopRawMembers.filter((m) => !isMemberUnavailable(m))
                        : activeHopRawMembers;
                      const favs = visiblePool
                        .filter((m) => activeHopPinnedOrder.has(m))
                        .sort((a, b) => {
                          if (sortMode !== 'original') {
                            const cmp = compareMembers(a, b);
                            if (cmp !== 0) return cmp;
                          }
                          return (
                            (activeHopPinnedOrder.get(a) ?? 0) -
                            (activeHopPinnedOrder.get(b) ?? 0)
                          );
                        });
                      const rest = visiblePool.filter((m) => !activeHopPinnedOrder.has(m));
                      if (sortMode !== 'original') {
                        rest.sort(compareMembers);
                      }
                      return isPinnedView && !isEditingSubHop ? favs : [...favs, ...rest];
                    })();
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
                          'min-w-0 scroll-mt-20',
                          isExpanded && 'xl:col-span-2',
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
                              aria-expanded={!isPinnedView ? isExpanded : true}
                              onClick={() => {
                                if (!isPinnedView) toggleExpandCard(g.name);
                              }}
                              className={cn(
                                'flex flex-1 flex-col gap-1 min-w-0 text-left rounded-md -m-1 p-1 transition-colors',
                                !isPinnedView && 'hover:bg-hover/25 cursor-pointer',
                              )}
                            >
                              <div className="flex items-center gap-1.5 min-w-0 flex-wrap">
                                {g.alive ? (
                                  <span className="h-1.5 w-1.5 rounded-full bg-ok shrink-0" />
                                ) : (
                                  <span className="fail-cross text-err" aria-label={l('异常', 'Error')} />
                                )}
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
                              {hasHistory && (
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
                                {hasValidDelay
                                  ? formatDelay(g.delay_ms)
                                  : hasFailedHistory
                                    ? t('proxies.timeout')
                                    : t('proxies.untested')}
                              </span>

                              <span
                                className="font-mono text-micro text-text-faint tabular-nums min-w-[18px] text-right"
                                title={t('proxies.memberCountTitle', { count: rawMembers.length })}
                              >
                                {rawMembers.length}
                              </span>

                              {g.now && (
                                <button
                                  type="button"
                                  disabled={isTestingCurrent}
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

                              {!isPinnedView && (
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
                              {effectiveChain.length >= 2 && (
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
                                  ) : switchableHopCount > 1 ? (
                                    <span className="text-text-faint">
                                      {t('proxies.chain.switchHopHint')}
                                    </span>
                                  ) : (
                                    <span className="text-text-faint tabular-nums">
                                      {t('proxies.memberCountTitle', {
                                        count: activeHopRawMembers.length,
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
                                    onClick={() => void handleDelayTest(activeHopGroup.name)}
                                  >
                                    <Gauge className="h-3 w-3" />
                                    {t('proxies.testHop')}
                                  </Button>
                                  {activeHopLocked && (
                                    <Button
                                      variant="secondary"
                                      size="xs"
                                      loading={unpinningGroup === activeHopGroup.name}
                                      onClick={() => void handleUnpin(activeHopGroup.name)}
                                      className="border-warn-border bg-warn-soft text-warn hover:border-warn hover:bg-hover hover:text-warn"
                                    >
                                      <Unlock className="h-3 w-3" />
                                      {t('proxies.hopUnlock')}
                                    </Button>
                                  )}
                                </div>
                              </div>

                              {sortedMembers.length > 0 && (
                                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2">
                                  {sortedMembers.map((rawMember) => {
                                    const selected = rawMember === activeHopGroup.now;
                                    const isFav = activeHopPinnedSet.has(rawMember);
                                    const meta = activeHopMeta[rawMember];
                                    const parsed = parseProxyLabelWithMeta(rawMember, meta);
                                    const nodeKey = `${activeHopGroup.name}::${rawMember}`;
                                    const isTestingNode = testingNodeKey === nodeKey;
                                    const nodeSnap = nodeDelays[nodeKey];
                                    const displayDelayMs = nodeSnap
                                      ? nodeSnap.alive && nodeSnap.delay_ms > 0
                                        ? nodeSnap.delay_ms
                                        : 0
                                      : meta && meta.delay_ms > 0
                                        ? meta.delay_ms
                                        : 0;
                                    const showTimeout = Boolean(nodeSnap && !nodeSnap.alive);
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
                                          'group/chip flex items-center justify-between h-8 w-full min-w-0 rounded-md border transition-colors',
                                          selected
                                            ? 'border-accent-border/45 bg-selected/75 text-accent shadow-inset-highlight'
                                            : isFav
                                              ? 'border-transparent bg-hover/28 text-text hover:bg-hover/48'
                                              : 'border-transparent bg-hover/18 text-text-2 hover:bg-hover/40 hover:text-text',
                                        )}
                                      >
                                        <button
                                          type="button"
                                          aria-pressed={selected}
                                          disabled={selected || switchPending}
                                          onClick={() => handleSelectMember(activeHopGroup, rawMember)}
                                          title={titleParts.join(' ')}
                                          className={cn(
                                            'flex flex-1 items-center gap-1.5 h-full min-w-0 pl-2 pr-1 text-xs font-normal text-left',
                                            selected ? 'cursor-default' : 'cursor-pointer',
                                          )}
                                        >
                                          <span
                                            className={cn(
                                              'h-1.5 w-1.5 rounded-full shrink-0',
                                              selected ? 'bg-accent' : 'bg-transparent',
                                            )}
                                            aria-hidden="true"
                                          />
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
                                          {showTimeout ? (
                                            <span className="font-mono text-micro text-err tabular-nums shrink-0">
                                              {t('proxies.timeout')}
                                            </span>
                                          ) : displayDelayMs > 0 ? (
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

                                        <button
                                          type="button"
                                          disabled={isTestingNode}
                                          onClick={(e) => {
                                            e.stopPropagation();
                                            void handleNodeDelayTest(activeHopGroup.name, rawMember);
                                          }}
                                          aria-label={`${t('proxies.testNode')}: ${rawMember}`}
                                          title={`${t('proxies.testNode')}: ${rawMember}`}
                                          className={cn(
                                            'inline-flex h-6 w-5 items-center justify-center rounded-sm text-text-faint transition-opacity hover:text-accent cursor-pointer shrink-0',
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
                                        </button>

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
                                            'inline-flex h-6 w-6 items-center justify-center rounded-r-md transition-opacity cursor-pointer shrink-0',
                                            isFav
                                              ? 'text-warn opacity-100 hover:text-warn'
                                              : 'text-text-faint opacity-0 group-hover/chip:opacity-100 group-focus-within/chip:opacity-100 focus-visible:opacity-100 [@media(hover:none)]:opacity-100 hover:text-warn',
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
          '切换自动策略组将暂停故障转移',
          'Switching an auto group pauses failover',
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
          '切换后将设为已手动固定（自动切换暂停）；受 store-selected: true 影响，该选择会保存在内核运行态缓存中。可随时点击「解除锁定」恢复。',
          'This pins the node manually and pauses auto-failover. With store-selected: true, the selection persists in kernel cache. Click "Unlock" anytime to resume.',
        )}
        onConfirm={() => {
          if (pendingSwitch) {
            return executeSwitch(pendingSwitch.group.name, pendingSwitch.target);
          }
        }}
      />
    </div>
  );
}
