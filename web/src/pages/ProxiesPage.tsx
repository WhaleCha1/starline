import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Gauge,
  Lock,
  RefreshCw,
  Search,
  Unlock,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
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

const SECTION_META: Array<{
  id: ProxySectionId;
  title: string;
  desc: string;
  collapsible?: boolean;
}> = [
  {
    id: 'business',
    title: '业务入口',
    desc: '业务分流策略组（未知或新增组默认归入此处，绝不隐藏）',
  },
  {
    id: 'infra',
    title: '基础与容灾组',
    desc: '被其他组依赖或用于自动故障转移、前置与防环路的基础设施组',
  },
  {
    id: 'reject',
    title: '拦截策略',
    desc: '当前指向 REJECT 的拦截组（默认折叠保持顶部聚焦）',
    collapsible: true,
  },
  {
    id: 'pool',
    title: '节点池',
    desc: '按地区或分组聚合的底层候选节点池（默认折叠保持视图紧凑）',
    collapsible: true,
  },
];

export function ProxiesPage({ groups, loading, error, onRefresh }: ProxiesPageProps) {
  const [searchParams] = useSearchParams();
  const targetGroupParam = searchParams.get('group');
  const [query, setQuery] = useState('');
  const [preset, setPreset] = useState<DelayPreset>('gstatic_204');
  const [testingGroup, setTestingGroup] = useState<string | null>(null);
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

  const filteredGroups = useMemo(() => {
    const q = query.trim().toLowerCase();
    return groups.filter((g) => {
      if (g.hidden) return false;
      if (!q) return true;
      return (
        g.name.toLowerCase().includes(q) ||
        g.now.toLowerCase().includes(q) ||
        (g.all ?? []).some((m) => m.toLowerCase().includes(q))
      );
    });
  }, [groups, query]);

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
    return SECTION_META.map((sec) => ({
      ...sec,
      items: buckets[sec.id],
    })).filter((sec) => sec.items.length > 0);
  }, [filteredGroups]);

  const executeSwitch = useCallback(
    async (groupName: string, target: string) => {
      setSwitchPending(true);
      setSwitchError(null);
      try {
        const res = await api.switchProxy(groupName, { target, close_conns: false });
        toast.success(
          `已切换 ${res.group} → ${res.now}${res.fixed ? '（已手动固定，自动切换暂停）' : ''}`,
        );
        setPendingSwitch(null);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        setSwitchError(msg);
        toast.error(`切换失败：${msg}`, { duration: Infinity });
      } finally {
        setSwitchPending(false);
      }
    },
    [onRefresh],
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
        toast.success(`已解除 ${groupName} 的手动固定，恢复自动切换`);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`解除锁定失败：${msg}`, { duration: Infinity });
      } finally {
        setUnpinningGroup(null);
      }
    },
    [onRefresh],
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
        const okCount = res.results.filter((r) => r.alive).length;
        toast.success(`${groupName} 测速完成：${okCount}/${res.results.length} 可用`);
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(`测速失败：${msg}`, { duration: Infinity });
      } finally {
        setTestingGroup(null);
      }
    },
    [preset, onRefresh],
  );

  return (
    <div className="space-y-5 min-w-0">
      {/* Toolbar */}
      <Panel className="h-auto flex-row flex-wrap items-center justify-between gap-3" padding="sm">
        <div className="relative flex-1 min-w-[200px] max-w-[360px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索策略组或节点名…"
            className="h-8 w-full rounded-md border border-line bg-sunken pl-8 pr-3 text-xs text-text placeholder:text-text-faint hover:border-line-strong"
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-text-3">测速端点</span>
          <SegmentedSwitch<DelayPreset>
            value={preset}
            onChange={setPreset}
            size="sm"
            ariaLabel="测速预设端点"
            options={[
              { value: 'gstatic_204', label: 'gstatic_204' },
              { value: 'cloudflare_204', label: 'cloudflare_204' },
            ]}
          />
          <Button variant="secondary" size="sm" onClick={onRefresh}>
            <RefreshCw className="h-3.5 w-3.5" />
            刷新
          </Button>
        </div>
      </Panel>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          无法加载策略组：{error}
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
          <p>{query.trim() ? '未找到匹配的策略组' : '暂无可展示的策略组'}</p>
        </Panel>
      ) : (
        sections.map((section) => {
          const isCollapsed =
            Boolean(section.collapsible) && !expandedSections[section.id] && !query.trim();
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
            <div className="grid grid-cols-1 xl:grid-cols-2 gap-3">
              {section.items.map((g) => {
                const pinned = Boolean(g.fixed && g.fixed.trim() !== '');
                const isExpanded = expandedGroup === g.name;
                const members = g.all ?? [];
                const isAuto = AUTO_GROUP_TYPES.has(g.type);
                const delayHealth = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);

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
                    className={cn(
                      'gap-3',
                      pinned && 'border-warn-border',
                    )}
                  >
                    {/* Header */}
                    <div className="flex items-start justify-between gap-3 min-w-0">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2 min-w-0">
                          {g.alive ? (
                            <span className="h-2 w-2 rounded-full bg-ok shrink-0" />
                          ) : (
                            <span className="fail-cross text-err" aria-label="异常" />
                          )}
                          <h3 className="text-sm font-semibold text-text cjk-truncate" title={g.name}>
                            {g.name}
                          </h3>
                          <Badge tone="neutral" mono size="xs">
                            {g.type}
                          </Badge>
                          {pinned && (
                            <Badge tone="warn" size="xs">
                              <Lock className="h-2.5 w-2.5" />
                              已手动固定（自动切换暂停）
                              <HelpTip text={GLOSSARY.fixed_lock.summary} label="什么是已手动固定？" />
                            </Badge>
                          )}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-3">
                          <span className="tabular-nums">{members.length} 候选</span>
                          {g.now && (
                            <span className="font-mono text-accent cjk-truncate max-w-[260px]" title={g.now}>
                              当前: {g.now}
                            </span>
                          )}
                        </div>
                      </div>

                      <div className="flex items-center gap-2 shrink-0">
                        <span
                          className={cn(
                            'font-mono text-xs font-medium tabular-nums whitespace-nowrap',
                            delayHealthTextClass(delayHealth),
                          )}
                        >
                          {formatDelay(g.delay_ms)}
                        </span>
                        <Sparkline points={g.history ?? []} alive={g.alive} width={88} height={24} />
                      </div>
                    </div>

                    {/* Divergence / fixed warning */}
                    {g.cache_diverged && (
                      <div className="flex items-center gap-1.5 rounded-md bg-warn-soft/60 px-2.5 py-1.5 text-xs text-warn">
                        <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                        <span>
                          已选缓存偏离配置首选
                          {g.configured_first ? `（${g.configured_first}）` : ''}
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
                          批量测速
                        </Button>
                        {pinned && (
                          <Button
                            variant="secondary"
                            size="xs"
                            loading={unpinningGroup === g.name}
                            onClick={() => void handleUnpin(g.name)}
                            className="h-7 border-warn-border bg-warn-soft px-2.5 text-xs text-warn hover:border-warn hover:bg-hover hover:text-warn"
                          >
                            <Unlock className="h-3 w-3" />
                            解除锁定
                          </Button>
                        )}
                      </div>

                      <Button
                        variant="ghost"
                        size="xs"
                        onClick={() => setExpandedGroup(isExpanded ? null : g.name)}
                        className="h-7 px-2 text-xs text-accent hover:text-accent-hover"
                      >
                        {isExpanded ? '收起成员' : `展开成员 (${members.length})`}
                      </Button>
                    </div>

                    {/* Borderless member well & constant-weight tonal pills (Zero-CLS) */}
                    {isExpanded && members.length > 0 && (
                      <div className="flex flex-wrap gap-1.5 rounded-lg bg-sunken p-2.5">
                        {members.map((m) => {
                          const selected = m === g.now;
                          return (
                            <button
                              key={m}
                              type="button"
                              disabled={selected || switchPending}
                              onClick={() => handleSelectMember(g, m)}
                              title={isAuto ? '自动组切换将设为已手动固定（自动切换暂停）' : m}
                              className={cn(
                                'inline-flex items-center gap-1.5 h-7 max-w-full rounded-md px-2.5 font-mono text-xs font-normal transition-colors',
                                selected
                                  ? 'bg-selected text-accent cursor-default'
                                  : 'bg-raised text-text-2 hover:bg-hover hover:text-text cursor-pointer',
                              )}
                            >
                              <span
                                className={cn(
                                  'h-1.5 w-1.5 rounded-full shrink-0',
                                  selected ? 'bg-accent' : 'bg-transparent',
                                )}
                                aria-hidden="true"
                              />
                              <span className="cjk-truncate max-w-[240px]">{m}</span>
                            </button>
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
        title="切换自动策略组将暂停故障转移"
        tone="warn"
        pending={switchPending}
        error={switchError}
        confirmLabel="确认切换"
        description={
          pendingSwitch && (
            <span>
              准备将 <span className="font-mono font-medium text-text">{pendingSwitch.group.name}</span>（
              <span className="font-mono">{pendingSwitch.group.type}</span>）切换至{' '}
              <span className="font-mono font-medium text-accent">{pendingSwitch.target}</span>。
            </span>
          )
        }
        impact="切换后将设为已手动固定（自动切换暂停）；受 store-selected: true 影响，该选择会保存在内核运行态缓存中。可随时点击「解除锁定」恢复。"
        onConfirm={() => {
          if (pendingSwitch) {
            return executeSwitch(pendingSwitch.group.name, pendingSwitch.target);
          }
        }}
      />
    </div>
  );
}
