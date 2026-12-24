import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Gauge,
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
import type { DelayPreset, ProxyGroup, ProxyTier } from '../types';
import {
  cn,
  delayHealthTextClass,
  formatDelay,
  resolveDelayHealth,
} from '../lib/format';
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
import { Sparkline } from '../components/Sparkline';

export interface ProxiesPageProps {
  groups: ProxyGroup[];
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}

const AUTO_GROUP_TYPES = new Set(['Fallback', 'URLTest', 'LoadBalance']);

type ProxySectionId = ProxyTier | 'reject';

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
  const [pinnedOnly, setPinnedOnly] = useState(false);
  const [preset, setPreset] = useState<DelayPreset>('gstatic_204');
  const [testingGroup, setTestingGroup] = useState<string | null>(null);
  const [testingNodeKey, setTestingNodeKey] = useState<string | null>(null);
  const [nodeDelays, setNodeDelays] = useState<Record<string, NodeDelaySnapshot>>({});
  const [unpinningGroup, setUnpinningGroup] = useState<string | null>(null);
  const [expandedGroup, setExpandedGroup] = useState<string | null>(null);
  const [expandedSections, setExpandedSections] = useState<Record<string, boolean>>({});
  const groupRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const handledGroupParamRef = useRef<string | null>(null);

  const [pendingSwitch, setPendingSwitch] = useState<{
    group: ProxyGroup;
    target: string;
  } | null>(null);
  const [switchPending, setSwitchPending] = useState(false);
  const [switchError, setSwitchError] = useState<string | null>(null);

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
    setExpandedGroup(matched.name);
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
      if (pinnedOnly) {
        const pinnedList = pinnedNodes[g.name] ?? [];
        const memberSet = new Set(g.all ?? []);
        const hasVisiblePinned = pinnedList.some((m) => memberSet.has(m));
        if (!hasVisiblePinned) return false;
      }
      if (!q) return true;
      return (
        g.name.toLowerCase().includes(q) ||
        g.now.toLowerCase().includes(q) ||
        (g.all ?? []).some((m) => m.toLowerCase().includes(q))
      );
    });
  }, [visibleGroups, query, pinnedOnly, pinnedNodes]);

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
        toast.success(
          res.fixed
            ? l(
                `已切换 ${res.group} → ${res.now}（已手动固定，自动切换暂停）`,
                `Switched ${res.group} → ${res.now} (pinned manually; auto-switch paused)`,
              )
            : t('proxies.switchedTo', { group: res.group, node: res.now }),
        );
        setPendingSwitch(null);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setSwitchError(msg);
        toast.error(t('proxies.switchFailed', { error: msg }), { duration: Infinity });
      } finally {
        setSwitchPending(false);
      }
    },
    [onRefresh, isEn, t],
  );

  const handleSelectMember = useCallback(
    (group: ProxyGroup, target: string) => {
      if (target === group.now) return;
      if (AUTO_GROUP_TYPES.has(group.type)) {
        setSwitchError(null);
        setPendingSwitch({ group, target });
        return;
      }
      void executeSwitch(group.name, target);
    },
    [executeSwitch],
  );

  const handleUnpin = useCallback(
    async (groupName: string) => {
      setUnpinningGroup(groupName);
      try {
        await api.unpinProxy(groupName);
        toast.success(
          l(
            `已解除 ${groupName} 的手动固定，恢复自动切换`,
            `Unlocked ${groupName}; automatic switching resumed`,
          ),
        );
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(
          l(`解除锁定失败：${msg}`, `Failed to unlock: ${msg}`),
          { duration: Infinity },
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
        toast.success(
          l(
            `${groupName} 测速完成：${okCount}/${res.results.length} 可用`,
            `${groupName} tested: ${okCount}/${res.results.length} reachable`,
          ),
        );
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('proxies.delayFailed', { error: msg }), { duration: Infinity });
      } finally {
        setTestingGroup(null);
      }
    },
    [preset, onRefresh, isEn, t],
  );

  const handleNodeDelayTest = useCallback(
    async (groupName: string, nodeName: string) => {
      const key = `${groupName}::${nodeName}`;
      setTestingNodeKey(key);
      try {
        const res = await api.testDelay({
          name: nodeName,
          preset,
          timeout_ms: 5000,
        });
        const item = res.results[0];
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
            toast.success(t('proxies.delayOk', { node: nodeName, delay: Math.round(item.delay_ms) }));
          } else {
            toast.warning(`${nodeName} · ${item.error || t('proxies.timeout')}`);
          }
        }
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(t('proxies.delayFailed', { error: msg }), { duration: Infinity });
      } finally {
        setTestingNodeKey(null);
      }
    },
    [preset, onRefresh, t],
  );

  return (
    <div className="space-y-5 min-w-0">
      {/* Lightweight floating toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3 py-0.5">
        <div className="relative flex-1 min-w-[200px] max-w-[360px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t('proxies.searchPlaceholder')}
            className="h-8 w-full rounded-md starline-glass-trough pl-8 pr-3 text-xs text-text placeholder:text-text-faint"
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            aria-pressed={pinnedOnly}
            onClick={() => setPinnedOnly((prev) => !prev)}
            className={cn(
              'inline-flex h-8 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium transition-colors cursor-pointer whitespace-nowrap',
              pinnedOnly
                ? 'border border-warn-border bg-warn-soft/75 text-warn'
                : 'starline-glass-trough text-text-2 hover:text-text',
            )}
          >
            <Star
              className={cn('h-3.5 w-3.5 shrink-0', pinnedOnly && 'fill-current')}
              aria-hidden="true"
            />
            <span>{t('proxies.onlyPinned')}</span>
            {totalPinnedCount > 0 && (
              <span className="font-mono text-xs tabular-nums opacity-85">
                {totalPinnedCount}
              </span>
            )}
          </button>

          <span className="text-xs text-text-3">{l('测速端点', 'Probe URL')}</span>
          <SegmentedSwitch<DelayPreset>
            value={preset}
            onChange={setPreset}
            size="sm"
            ariaLabel={l('测速预设端点', 'Delay test endpoint preset')}
            options={[
              { value: 'gstatic_204', label: 'gstatic_204' },
              { value: 'cloudflare_204', label: 'cloudflare_204' },
            ]}
          />
          <Button variant="secondary" size="sm" onClick={onRefresh}>
            <RefreshCw className="h-3.5 w-3.5" />
            {t('common.refresh')}
          </Button>
        </div>
      </div>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          {l(`无法加载策略组：${error}`, `Failed to load proxy groups: ${error}`)}
        </div>
      )}

      {loading && groups.length === 0 ? (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-3">
          {[0, 1, 2, 3].map((i) => (
            <Panel key={i} className="h-32 animate-pulse" padding="none" />
          ))}
        </div>
      ) : sections.length === 0 ? (
        <Panel className="h-auto py-12 items-center justify-center text-center text-xs text-text-3 gap-2.5" padding="md">
          <EmptyStateGlyph variant="proxies" />
          <p className="max-w-[46ch] leading-relaxed">
            {pinnedOnly && totalPinnedCount === 0
              ? t('proxies.pinnedEmpty')
              : query.trim()
                ? t('proxies.empty')
                : l('暂无可展示的策略组', 'No proxy groups available')}
          </p>
          {pinnedOnly && (
            <Button
              variant="secondary"
              size="xs"
              className="h-7 px-2.5 text-xs"
              onClick={() => setPinnedOnly(false)}
            >
              {l('显示全部策略组', 'Show all groups')}
            </Button>
          )}
        </Panel>
      ) : (
        sections.map((section) => {
          const isCollapsed =
            Boolean(section.collapsible) &&
            !expandedSections[section.id] &&
            !query.trim() &&
            !pinnedOnly;
          return (
            <section key={section.id} className="space-y-3">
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
                      className="inline-flex min-h-6 items-center gap-1.5 text-base font-semibold text-text cjk-label hover:text-accent cursor-pointer"
                    >
                      {isCollapsed ? (
                        <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
                      ) : (
                        <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
                      )}
                      {section.title}
                    </button>
                  ) : (
                    <h2 className="text-base font-semibold text-text cjk-label">
                      {section.title}
                    </h2>
                  )}
                  <Badge tone="neutral" mono size="xs">
                    {section.items.length}
                  </Badge>
                </div>
                <p className="text-xs text-text-3">{section.desc}</p>
              </div>

              {!isCollapsed && (
                <div className="grid grid-cols-1 xl:grid-cols-2 gap-3 items-start">
                  {section.items.map((g) => {
                    const kernelLocked = Boolean(g.fixed && g.fixed.trim() !== '');
                    const rawMembers = g.all ?? [];
                    const groupPinnedList = pinnedNodes[g.name] ?? [];
                    const groupPinnedSet = new Set(groupPinnedList);
                    const pinnedOrder = new Map(groupPinnedList.map((name, idx) => [name, idx]));

                    const sortedMembers = (() => {
                      if (groupPinnedList.length === 0) return rawMembers;
                      const favs = rawMembers
                        .filter((m) => pinnedOrder.has(m))
                        .sort((a, b) => (pinnedOrder.get(a) ?? 0) - (pinnedOrder.get(b) ?? 0));
                      const rest = rawMembers.filter((m) => !pinnedOrder.has(m));
                      return pinnedOnly ? favs : [...favs, ...rest];
                    })();

                    const groupPinnedCount = rawMembers.filter((m) => groupPinnedSet.has(m)).length;
                    const isExpanded = pinnedOnly || expandedGroup === g.name;
                    const isAuto = AUTO_GROUP_TYPES.has(g.type);
                    const delayHealth = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
                    const currentNodeKey = g.now ? `${g.name}::${g.now}` : '';
                    const isTestingCurrent = Boolean(currentNodeKey && testingNodeKey === currentNodeKey);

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
                        className="min-w-0 scroll-mt-20"
                      >
                        <Panel
                          padding="sm"
                          className={cn('gap-3', kernelLocked && 'border-warn-border')}
                        >
                          {/* Header */}
                          <div className="flex items-start justify-between gap-3 min-w-0">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2 min-w-0">
                                {g.alive ? (
                                  <span className="h-2 w-2 rounded-full bg-ok shrink-0" />
                                ) : (
                                  <span className="fail-cross text-err" aria-label={l('异常', 'Error')} />
                                )}
                                <h3 className="text-sm font-semibold text-text cjk-truncate" title={g.name}>
                                  {g.name}
                                </h3>
                                {isAuto && (
                                  <span className="font-mono text-micro text-text-faint whitespace-nowrap">
                                    {g.type}
                                  </span>
                                )}
                                {groupPinnedCount > 0 && (
                                  <span
                                    className="inline-flex items-center gap-1 font-mono text-xs text-text-3 tabular-nums"
                                    title={t('proxies.pinnedCount', { count: groupPinnedCount })}
                                    aria-label={t('proxies.pinnedCount', { count: groupPinnedCount })}
                                  >
                                    <Star
                                      className="h-3 w-3 text-warn fill-current shrink-0"
                                      aria-hidden="true"
                                    />
                                    <span>{groupPinnedCount}</span>
                                  </span>
                                )}
                                {kernelLocked && (
                                  <Badge tone="warn" size="xs">
                                    <Lock className="h-2.5 w-2.5" />
                                    {l('已手动固定（自动切换暂停）', 'Manually locked (auto-switch paused)')}
                                    <HelpTip
                                      text={GLOSSARY.fixed_lock.summary}
                                      label={l('什么是已手动固定？', 'What is a manual lock?')}
                                    />
                                  </Badge>
                                )}
                              </div>
                              <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-3">
                                <span className="tabular-nums">
                                  {t('proxies.membersCount', { count: rawMembers.length })}
                                </span>
                                {g.now && (
                                  <span
                                    className="font-mono text-accent cjk-truncate max-w-[260px]"
                                    title={g.now}
                                  >
                                    {t('proxies.current')}: {g.now}
                                  </span>
                                )}
                              </div>
                            </div>

                            <div className="flex items-center gap-2.5 shrink-0">
                              <span
                                className={cn(
                                  'font-mono text-xs font-medium tabular-nums whitespace-nowrap',
                                  delayHealthTextClass(delayHealth),
                                )}
                              >
                                {formatDelay(g.delay_ms)}
                              </span>
                              <Sparkline points={g.history ?? []} alive={g.alive} width={76} height={20} />
                            </div>
                          </div>

                          {/* Divergence warning */}
                          {g.cache_diverged && (
                            <div className="flex items-center gap-1.5 rounded-md starline-glass-trough px-2.5 py-1.5 text-xs text-warn">
                              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                              <span>
                                {l('已选缓存偏离配置首选', 'Cached selection differs from config default')}
                                {g.configured_first ? ` (${g.configured_first})` : ''}
                              </span>
                            </div>
                          )}

                          {/* Action strip */}
                          <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-2.5">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Button
                                variant="secondary"
                                size="xs"
                                loading={testingGroup === g.name}
                                onClick={() => void handleDelayTest(g.name)}
                                className="h-7 px-2.5 text-xs"
                              >
                                <Gauge className="h-3 w-3" />
                                {l('批量测速', 'Test Group')}
                              </Button>
                              {g.now && (
                                <Button
                                  variant="ghost"
                                  size="xs"
                                  loading={isTestingCurrent}
                                  onClick={() => void handleNodeDelayTest(g.name, g.now)}
                                  title={`${t('proxies.testNode')}: ${g.now}`}
                                  className="h-7 px-2 text-xs text-text-2 hover:text-text"
                                >
                                  <Zap className="h-3 w-3" />
                                  {l('测当前', 'Test Active')}
                                </Button>
                              )}
                              {kernelLocked && (
                                <Button
                                  variant="secondary"
                                  size="xs"
                                  loading={unpinningGroup === g.name}
                                  onClick={() => void handleUnpin(g.name)}
                                  className="h-7 border-warn-border bg-warn-soft px-2.5 text-xs text-warn hover:border-warn hover:bg-hover hover:text-warn"
                                >
                                  <Unlock className="h-3 w-3" />
                                  {l('解除锁定', 'Unlock')}
                                </Button>
                              )}
                            </div>

                            {!pinnedOnly && (
                              <Button
                                variant="ghost"
                                size="xs"
                                onClick={() => setExpandedGroup(isExpanded ? null : g.name)}
                                className="h-7 px-2 text-xs text-accent hover:text-accent-hover"
                              >
                                {isExpanded
                                  ? l('收起成员', 'Collapse')
                                  : l(
                                      `展开成员 (${rawMembers.length})`,
                                      `Members (${rawMembers.length})`,
                                    )}
                              </Button>
                            )}
                          </div>

                          {/* Aligned recessed member grid & borderless translucent pills with pin star + quick single-node test */}
                          {isExpanded && sortedMembers.length > 0 && (
                            <div className="grid grid-cols-1 sm:grid-cols-2 2xl:grid-cols-3 gap-2 rounded-lg starline-glass-trough p-3">
                              {sortedMembers.map((m) => {
                                const selected = m === g.now;
                                const isFav = groupPinnedSet.has(m);
                                const nodeKey = `${g.name}::${m}`;
                                const isTestingNode = testingNodeKey === nodeKey;
                                const nodeSnap = nodeDelays[nodeKey];
                                return (
                                  <div
                                    key={m}
                                    className={cn(
                                      'group/chip flex items-center justify-between h-7 w-full min-w-0 rounded-md border transition-colors',
                                      selected
                                        ? 'border-accent-border/45 bg-selected/75 text-accent shadow-inset-highlight'
                                        : isFav
                                          ? 'border-transparent bg-hover/28 text-text hover:bg-hover/48'
                                          : 'border-transparent bg-hover/18 text-text-2 hover:bg-hover/40 hover:text-text',
                                    )}
                                  >
                                    <button
                                      type="button"
                                      disabled={selected || switchPending}
                                      onClick={() => handleSelectMember(g, m)}
                                      title={
                                        isAuto
                                          ? l(
                                              '自动组切换将设为已手动固定（自动切换暂停）',
                                              'Switching an auto group pins it manually (pauses auto-switch)',
                                            )
                                          : m
                                      }
                                      className={cn(
                                        'flex flex-1 items-center gap-1.5 h-full min-w-0 pl-2 pr-1 font-mono text-xs font-normal text-left',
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
                                      <span className="cjk-truncate min-w-0 flex-1">{m}</span>
                                      {nodeSnap && (
                                        <span
                                          className={cn(
                                            'ml-0.5 text-micro tabular-nums shrink-0',
                                            nodeSnap.alive
                                              ? delayHealthTextClass(
                                                  resolveDelayHealth(undefined, true, nodeSnap.delay_ms),
                                                )
                                              : 'text-err',
                                          )}
                                        >
                                          {nodeSnap.alive
                                            ? `${Math.round(nodeSnap.delay_ms)}ms`
                                            : t('proxies.timeout')}
                                        </span>
                                      )}
                                    </button>

                                    <button
                                      type="button"
                                      disabled={isTestingNode}
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        void handleNodeDelayTest(g.name, m);
                                      }}
                                      aria-label={`${t('proxies.testNode')}: ${m}`}
                                      title={`${t('proxies.testNode')}: ${m}`}
                                      className={cn(
                                        'inline-flex h-6 w-5 items-center justify-center rounded-sm text-text-faint transition-opacity hover:text-accent cursor-pointer shrink-0',
                                        isTestingNode
                                          ? 'opacity-100'
                                          : 'opacity-0 group-hover/chip:opacity-100 group-focus-within/chip:opacity-100 focus-visible:opacity-100',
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
                                          ? `${t('proxies.unpin')}: ${m}`
                                          : `${t('proxies.pin')}: ${m}`
                                      }
                                      title={isFav ? t('proxies.unpin') : t('proxies.pin')}
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        togglePinnedNode(g.name, m);
                                      }}
                                      className={cn(
                                        'inline-flex h-6 w-6 items-center justify-center rounded-r-md transition-opacity cursor-pointer shrink-0',
                                        isFav
                                          ? 'text-warn opacity-100 hover:text-warn'
                                          : 'text-text-faint opacity-0 group-hover/chip:opacity-100 group-focus-within/chip:opacity-100 focus-visible:opacity-100 hover:text-warn',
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

      {/* ConfirmAction for Fallback / URLTest */}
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
              Switch <span className="font-mono font-medium text-text">{pendingSwitch.group.name}</span> (
              <span className="font-mono">{pendingSwitch.group.type}</span>) to{' '}
              <span className="font-mono font-medium text-accent">{pendingSwitch.target}</span>.
            </span>
          ) : (
            <span>
              准备将 <span className="font-mono font-medium text-text">{pendingSwitch.group.name}</span>（
              <span className="font-mono">{pendingSwitch.group.type}</span>）切换至{' '}
              <span className="font-mono font-medium text-accent">{pendingSwitch.target}</span>。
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
