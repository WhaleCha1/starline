import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Gauge,
  GitFork,
  Globe,
  Lock,
  Radio,
  Unlock,
} from 'lucide-react';
import { useI18n, type TranslateFn } from '../i18n';
import type {
  ActiveConnection,
  HopNode,
  ProxyGroup,
  RoutingCandidate,
  RoutingResponse,
  SemanticHop,
  TopDomainItem,
} from '../types';
import {
  cn,
  delayHealthTextClass,
  formatDelay,
  formatDuration,
  resolveDelayHealth,
  resolveHonestSurvival,
} from '../lib/format';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { Panel } from './ui/Panel';
import { SegmentedSwitch } from './ui/SegmentedSwitch';
import { HelpTip } from './ui/HelpTip';

export type SelectionMode = 'group' | 'conn';

export interface RoutingFlowCanvasProps {
  selectionMode: SelectionMode;
  onSelectionModeChange: (mode: SelectionMode) => void;
  groups: ProxyGroup[];
  activeConns: ActiveConnection[];
  selectedGroup: string;
  onSelectGroup: (group: string) => void;
  selectedConnId: string;
  onSelectConn: (connId: string) => void;
  routing: RoutingResponse | null;
  loading?: boolean;
  onSwitchCandidate?: (group: string, target: string) => void;
  onUnpinGroup?: (group: string) => void;
  onTestDelay?: (group: string, name?: string) => void;
  delayPendingTarget?: string | null;
  unpinPending?: boolean;
  /** Pass sidebar collapse state to re-measure connectors after width transition */
  layoutKey?: string | boolean;
}

interface ConnectorLine {
  id: string;
  d: string;
  active: boolean;
}

function buildSmoothPath(x1: number, y1: number, x2: number, y2: number): string {
  const dx = Math.max(24, Math.abs(x2 - x1) * 0.52);
  return `M ${x1.toFixed(1)} ${y1.toFixed(1)} C ${(x1 + dx).toFixed(1)} ${y1.toFixed(1)}, ${(x2 - dx).toFixed(1)} ${y2.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
}

function countHopNodes(nodes: HopNode[] | undefined): number {
  if (!nodes || nodes.length === 0) return 0;
  let total = 0;
  for (const n of nodes) {
    total += 1 + countHopNodes(n.children);
  }
  return total;
}

function fallbackSemanticHops(nodes: HopNode[] | undefined, t: TranslateFn): SemanticHop[] {
  if (!nodes || nodes.length === 0) return [];
  const flat: HopNode[] = [];
  let cursor: HopNode[] | undefined = nodes;
  while (cursor && cursor.length > 0) {
    const first: HopNode = cursor[0];
    flat.push(first);
    cursor = first.children;
  }
  if (flat.length === 0) return [];
  const leaf = flat[flat.length - 1];
  if (flat.length === 1) {
    return [
      {
        role: 'egress',
        label: t('flow.hop.egress'),
        name: leaf.name,
        type: leaf.type,
        alive: leaf.alive,
        delay_ms: leaf.delay_ms,
        delay_health: leaf.delay_health,
      },
    ];
  }
  // Pick first meaningful egress group/node and deepest relay leaf
  const egress = flat.find((n) => n !== leaf) ?? flat[0];
  return [
    {
      role: 'egress',
      label: t('flow.hop.landing'),
      name: egress.name,
      type: egress.type,
      alive: egress.alive,
      delay_ms: egress.delay_ms,
      delay_health: egress.delay_health,
    },
    {
      role: 'relay',
      label: t('flow.hop.relay'),
      name: leaf.name,
      type: leaf.type,
      alive: leaf.alive,
      delay_ms: leaf.delay_ms,
      delay_health: leaf.delay_health,
    },
  ];
}

function HopTreeBranch({ nodes, depth = 0 }: { nodes: HopNode[]; depth?: number }) {
  if (!nodes || nodes.length === 0) return null;
  return (
    <ul
      className={cn(
        'space-y-1',
        depth === 0 ? 'mt-2 pt-2 border-t border-line-subtle' : 'mt-1 pl-3 border-l border-line-subtle',
      )}
    >
      {nodes.map((node, idx) => {
        const health = resolveDelayHealth(node.delay_health, node.alive, node.delay_ms);
        return (
          <li key={`${node.name}-${idx}`} className="text-micro min-w-0">
            <div className="flex items-center justify-between gap-2 min-w-0">
              <div className="flex items-center gap-1.5 min-w-0">
                <GitFork className="h-3 w-3 text-text-faint shrink-0" aria-hidden="true" />
                <span
                  className={cn(
                    'h-1.5 w-1.5 rounded-full shrink-0',
                    node.alive === false ? 'bg-err' : node.alive === true ? 'bg-ok' : 'bg-text-faint',
                  )}
                />
                <span className="font-mono text-text-2 cjk-truncate" title={node.name}>
                  {node.name}
                </span>
                {node.type && (
                  <span className="rounded-sm bg-canvas border border-line-subtle px-1 py-0 font-mono text-text-faint shrink-0">
                    {node.type}
                  </span>
                )}
                {node.dialer_proxy && (
                  <span className="text-text-faint shrink-0">→ {node.dialer_proxy}</span>
                )}
              </div>
              {node.delay_ms !== undefined && node.delay_ms > 0 && (
                <span
                  className={cn(
                    'font-mono tabular-nums shrink-0 whitespace-nowrap',
                    delayHealthTextClass(health),
                  )}
                >
                  {formatDelay(node.delay_ms)}
                </span>
              )}
            </div>
            {node.children && node.children.length > 0 && (
              <HopTreeBranch nodes={node.children} depth={depth + 1} />
            )}
          </li>
        );
      })}
    </ul>
  );
}

export function RoutingFlowCanvas({
  selectionMode,
  onSelectionModeChange,
  groups,
  activeConns,
  selectedGroup,
  onSelectGroup,
  selectedConnId,
  onSelectConn,
  routing,
  loading = false,
  onSwitchCandidate,
  onUnpinGroup,
  onTestDelay,
  delayPendingTarget = null,
  unpinPending = false,
  layoutKey,
}: RoutingFlowCanvasProps) {
  const { t } = useI18n();
  const canvasRef = useRef<HTMLDivElement | null>(null);
  const col1ListRef = useRef<HTMLDivElement | null>(null);
  const col3ListRef = useRef<HTMLDivElement | null>(null);
  const col1SelectedRef = useRef<HTMLButtonElement | null>(null);
  const col2RuleRef = useRef<HTMLDivElement | null>(null);
  const col2GroupRef = useRef<HTMLDivElement | null>(null);
  const candRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const [lines, setLines] = useState<ConnectorLine[]>([]);
  const [showInfraGroups, setShowInfraGroups] = useState(false);
  const [expandedHopCand, setExpandedHopCand] = useState<string | null>(null);

  const visibleGroups = useMemo(
    () => groups.filter((g) => !g.hidden),
    [groups],
  );

  // Partition groups strictly by backend `tier`; unknown/missing defaults to 'business' (never hide!)
  const { businessGroups, infraGroups } = useMemo(() => {
    const biz: ProxyGroup[] = [];
    const infra: ProxyGroup[] = [];
    for (const g of visibleGroups) {
      if (g.tier === 'infra' || g.tier === 'pool') infra.push(g);
      else biz.push(g);
    }
    return { businessGroups: biz, infraGroups: infra };
  }, [visibleGroups]);

  const infraContainsSelected = useMemo(
    () => infraGroups.some((g) => g.name === selectedGroup),
    [infraGroups, selectedGroup],
  );
  const effectiveShowInfra = showInfraGroups || infraContainsSelected;

  const visibleConns = useMemo(
    () => activeConns.slice(0, 40),
    [activeConns],
  );

  const candidates = routing?.candidates ?? [];
  const activeCandidateName = useMemo(
    () => candidates.find((c) => c.is_active)?.name ?? routing?.group?.now ?? '',
    [candidates, routing],
  );

  const recomputeConnectors = useCallback(() => {
    const container = canvasRef.current;
    if (!container) return;
    if (container.clientWidth < 860) {
      setLines([]);
      return;
    }

    const baseRect = container.getBoundingClientRect();
    const nextLines: ConnectorLine[] = [];

    const rightCenter = (el: HTMLElement) => {
      const r = el.getBoundingClientRect();
      return { x: r.right - baseRect.left, y: r.top - baseRect.top + r.height / 2, rawY: r.top + r.height / 2 };
    };
    const leftCenter = (el: HTMLElement) => {
      const r = el.getBoundingClientRect();
      return { x: r.left - baseRect.left, y: r.top - baseRect.top + r.height / 2, rawY: r.top + r.height / 2 };
    };

    // Col 1 -> Col 2: target the top-aligned group card first for a crisp horizontal connector.
    const srcEl = col1SelectedRef.current;
    const col1List = col1ListRef.current;
    const targetCol2 = col2GroupRef.current ?? col2RuleRef.current;
    if (srcEl && targetCol2 && col1List) {
      const listRect = col1List.getBoundingClientRect();
      const p1 = rightCenter(srcEl);
      const p2 = leftCenter(targetCol2);
      const insideCol1 = p1.rawY >= listRect.top + 4 && p1.rawY <= listRect.bottom - 4;
      if (insideCol1 && p1.y >= 0 && p1.y <= baseRect.height) {
        nextLines.push({
          id: 'col1-to-col2',
          d: buildSmoothPath(p1.x, p1.y, p2.x, p2.y),
          active: true,
        });
      }
    }

    // Col 2 -> Col 3: strictly hide when candidate row is scrolled outside Col 3 viewport
    const groupEl = col2GroupRef.current;
    const col3List = col3ListRef.current;
    if (groupEl) {
      const p1 = rightCenter(groupEl);
      const col3Rect = col3List?.getBoundingClientRect();
      for (const cand of candidates) {
        const candEl = candRefs.current.get(cand.name);
        if (!candEl) continue;
        const p2 = leftCenter(candEl);
        if (col3Rect && (p2.rawY < col3Rect.top + 4 || p2.rawY > col3Rect.bottom - 4)) {
          continue;
        }
        nextLines.push({
          id: `col2-to-${cand.name}`,
          d: buildSmoothPath(p1.x, p1.y, p2.x, p2.y),
          active: cand.is_active || cand.name === activeCandidateName,
        });
      }
    }

    setLines(nextLines);
  }, [candidates, activeCandidateName]);

  useLayoutEffect(() => {
    const raf = window.requestAnimationFrame(recomputeConnectors);
    return () => window.cancelAnimationFrame(raf);
  }, [
    recomputeConnectors,
    selectedGroup,
    selectedConnId,
    selectionMode,
    routing,
    layoutKey,
    loading,
    effectiveShowInfra,
    expandedHopCand,
  ]);

  useEffect(() => {
    const container = canvasRef.current;
    if (!container) return;

    let rafId = 0;
    const schedule = () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      rafId = window.requestAnimationFrame(() => {
        rafId = 0;
        recomputeConnectors();
      });
    };

    const ro = new ResizeObserver(schedule);
    ro.observe(container);

    const col1List = col1ListRef.current;
    const col3List = col3ListRef.current;
    col1List?.addEventListener('scroll', schedule, { passive: true });
    col3List?.addEventListener('scroll', schedule, { passive: true });

    let cancelled = false;
    if (typeof document !== 'undefined' && document.fonts?.ready) {
      void document.fonts.ready.then(() => {
        if (!cancelled) recomputeConnectors();
      });
    }

    const onTransitionEnd = (e: TransitionEvent) => {
      if (e.propertyName === 'width' || e.propertyName === 'grid-template-columns') {
        schedule();
      }
    };
    window.addEventListener('transitionend', onTransitionEnd);
    window.addEventListener('resize', schedule);

    return () => {
      cancelled = true;
      if (rafId) window.cancelAnimationFrame(rafId);
      ro.disconnect();
      col1List?.removeEventListener('scroll', schedule);
      col3List?.removeEventListener('scroll', schedule);
      window.removeEventListener('transitionend', onTransitionEnd);
      window.removeEventListener('resize', schedule);
    };
  }, [recomputeConnectors, candidates.length]);

  const displayedGroups = useMemo(
    () => (effectiveShowInfra ? [...businessGroups, ...infraGroups] : businessGroups),
    [businessGroups, infraGroups, effectiveShowInfra],
  );

  const handleListboxKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const ids =
      selectionMode === 'group'
        ? displayedGroups.map((g) => g.name)
        : visibleConns.map((c) => c.id);
    if (ids.length === 0) return;
    const current = selectionMode === 'group' ? selectedGroup : selectedConnId;
    const idx = ids.indexOf(current);

    if (e.key === 'ArrowDown') {
      e.preventDefault();
      const next = ids[idx >= 0 ? (idx + 1) % ids.length : 0];
      if (selectionMode === 'group') onSelectGroup(next);
      else onSelectConn(next);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      const prev = ids[idx > 0 ? idx - 1 : ids.length - 1];
      if (selectionMode === 'group') onSelectGroup(prev);
      else onSelectConn(prev);
    } else if (e.key === 'Enter' || e.key === ' ') {
      const target = (e.target as HTMLElement | null)?.dataset?.itemId;
      if (target) {
        e.preventDefault();
        if (selectionMode === 'group') onSelectGroup(target);
        else onSelectConn(target);
      }
    }
  };

  const groupInfo = routing?.group;
  const isFixedLocked = Boolean(groupInfo?.fixed && groupInfo.fixed.trim() !== '');
  const ruleMatch = routing?.rule_match;
  const topDomains: TopDomainItem[] = routing?.top_domains ?? [];
  const groupDelayHealth = resolveDelayHealth(
    groupInfo?.delay_health,
    groupInfo?.alive,
    groupInfo?.delay_ms,
  );

  const setCandidateRef = (name: string) => (el: HTMLDivElement | null) => {
    if (el) candRefs.current.set(name, el);
    else candRefs.current.delete(name);
  };

  const renderGroupItem = (g: ProxyGroup) => {
    const selected = g.name === selectedGroup;
    const pinned = Boolean(g.fixed && g.fixed.trim() !== '');
    const health = resolveDelayHealth(g.delay_health, g.alive, g.delay_ms);
    return (
      <button
        key={g.name}
        ref={selected ? col1SelectedRef : undefined}
        type="button"
        role="option"
        data-item-id={g.name}
        aria-selected={selected}
        onClick={() => onSelectGroup(g.name)}
        className={cn(
          'relative w-full flex flex-col gap-0.5 rounded-md border px-2.5 py-2 text-left transition-colors cursor-pointer min-w-0 overflow-hidden',
          selected
            ? 'bg-selected border-accent-border text-text shadow-inset-highlight'
            : 'bg-transparent border-transparent text-text-2 hover:bg-hover/40 hover:text-text',
        )}
      >
        {selected && (
          <span
            className="absolute left-0 top-1.5 bottom-1.5 w-[3px] rounded-r-full bg-accent"
            aria-hidden="true"
          />
        )}
        <div className="flex items-center justify-between gap-2 min-w-0 w-full pl-0.5">
          <div className="flex items-center gap-1.5 min-w-0 flex-1 overflow-hidden">
            <span
              className={cn(
                'h-1.5 w-1.5 rounded-full shrink-0',
                selected
                  ? g.alive
                    ? 'bg-accent ring-2 ring-accent/25'
                    : 'bg-err ring-2 ring-err/25'
                  : g.alive
                    ? 'bg-ok/80'
                    : 'bg-err',
              )}
            />
            <span
              className={cn(
                'text-xs min-w-0 cjk-truncate',
                selected ? 'font-semibold text-text' : 'font-medium',
              )}
              title={g.name}
            >
              {g.name}
            </span>
            {pinned && (
              <Lock
                className="h-3 w-3 text-warn shrink-0"
                aria-label={t('flow.lockedAria')}
              />
            )}
          </div>
          <span
            className={cn(
              'font-mono text-micro tabular-nums shrink-0 whitespace-nowrap',
              delayHealthTextClass(health),
            )}
          >
            {formatDelay(g.delay_ms)}
          </span>
        </div>
        <div className="flex items-center gap-1 text-micro text-text-3 min-w-0 w-full pl-3 overflow-hidden">
          <span className="font-mono shrink-0">{g.type}</span>
          <ChevronRight className="h-2.5 w-2.5 text-text-faint shrink-0" />
          <span className="font-mono min-w-0 flex-1 cjk-truncate" title={g.now || undefined}>
            {g.now || '—'}
          </span>
        </div>
      </button>
    );
  };

  return (
    <Panel padding="sm" className="h-auto @container overflow-hidden">
      <div
        ref={canvasRef}
        className="relative grid grid-cols-1 @[900px]:grid-cols-[minmax(200px,23%)_minmax(265px,34%)_minmax(290px,43%)] gap-4 @[900px]:gap-6 items-start"
      >
        {/* Clipped SVG smooth connectors (desktop / wide container only — never escapes canvas) */}
        {lines.length > 0 && (
          <svg
            className="pointer-events-none absolute inset-0 h-full w-full overflow-hidden hidden @[900px]:block"
            aria-hidden="true"
          >
            {lines
              .filter((l) => !l.active)
              .map((l) => (
                <path
                  key={l.id}
                  d={l.d}
                  fill="none"
                  stroke="var(--flow-connector)"
                  strokeWidth={1.25}
                  strokeLinecap="round"
                />
              ))}
            {lines
              .filter((l) => l.active)
              .map((l) => (
                <path
                  key={l.id}
                  d={l.d}
                  fill="none"
                  stroke="var(--flow-connector-active)"
                  strokeWidth={2}
                  strokeLinecap="round"
                />
              ))}
          </svg>
        )}

        {/* Col 1: Selector */}
        <div className="relative z-10 flex flex-col gap-2 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <span className="text-micro font-medium text-text-3 cjk-label">{t('flow.entryView')}</span>
            <SegmentedSwitch<SelectionMode>
              value={selectionMode}
              onChange={onSelectionModeChange}
              size="sm"
              ariaLabel={t('flow.modeAria')}
              options={[
                { value: 'group', label: t('flow.mode.group') },
                { value: 'conn', label: t('flow.mode.conn') },
              ]}
            />
          </div>

          <div className="overflow-hidden rounded-lg bg-sunken/85">
          <div
            ref={col1ListRef}
            role="listbox"
            aria-label={selectionMode === 'group' ? t('flow.listAria.group') : t('flow.listAria.conn')}
            onKeyDown={handleListboxKeyDown}
            className="max-h-[272px] @[1280px]:max-h-[348px] overflow-y-auto overscroll-contain p-1.5 space-y-1"
          >
            {selectionMode === 'group' ? (
              visibleGroups.length === 0 ? (
                <div className="py-6 text-center text-xs text-text-3">{t('flow.emptyGroups')}</div>
              ) : (
                <>
                  {businessGroups.map(renderGroupItem)}

                  {infraGroups.length > 0 && effectiveShowInfra && (
                    <div className="pt-1.5 mt-1.5 border-t border-line-subtle space-y-1">
                      <div className="px-2 py-0.5 text-micro font-medium text-text-faint cjk-label">
                        {t('flow.infraHeader', { count: infraGroups.length })}
                      </div>
                      {infraGroups.map(renderGroupItem)}
                    </div>
                  )}
                </>
              )
            ) : visibleConns.length === 0 ? (
              <div className="py-6 text-center text-xs text-text-3">{t('flow.emptyConns')}</div>
            ) : (
              visibleConns.map((c) => {
                const selected = c.id === selectedConnId;
                const host = c.host || `${c.dst_ip}:${c.dst_port}`;
                return (
                  <button
                    key={c.id}
                    ref={selected ? col1SelectedRef : undefined}
                    type="button"
                    role="option"
                    data-item-id={c.id}
                    aria-selected={selected}
                    onClick={() => onSelectConn(c.id)}
                    className={cn(
                      'relative w-full flex flex-col gap-0.5 rounded-md border px-2.5 py-2 text-left transition-colors cursor-pointer min-w-0',
                      selected
                        ? 'bg-selected border-accent-border text-text shadow-inset-highlight'
                        : 'bg-transparent border-transparent text-text-2 hover:bg-hover/40 hover:text-text',
                    )}
                  >
                    {selected && (
                      <span
                        className="absolute left-0 top-1.5 bottom-1.5 w-[3px] rounded-r-full bg-accent"
                        aria-hidden="true"
                      />
                    )}
                    <div className="flex items-center justify-between gap-2 min-w-0 pl-0.5">
                      <span
                        className={cn(
                          'font-mono text-xs cjk-truncate',
                          selected ? 'font-semibold text-text' : 'font-medium',
                        )}
                        title={host}
                      >
                        {host}
                      </span>
                      <span className="font-mono text-micro text-text-3 tabular-nums shrink-0">
                        {formatDuration(c.duration_ms)}
                      </span>
                    </div>
                    <div className="flex items-center justify-between gap-2 text-micro text-text-3 min-w-0 pl-0.5">
                      <span className="cjk-truncate">
                        {c.process || c.network}
                      </span>
                      <span
                        className={cn(
                          'font-mono tabular-nums shrink-0',
                          c.idle_ms >= 50_000
                            ? 'text-drift'
                            : c.idle_ms >= 30_000
                              ? 'text-warn'
                              : 'text-text-faint',
                        )}
                      >
                        {t('flow.idle', { duration: formatDuration(c.idle_ms) })}
                      </span>
                    </div>
                  </button>
                );
              })
            )}
          </div>

          {selectionMode === 'group' && infraGroups.length > 0 && (
            <button
              type="button"
              onClick={() => {
                const next = !effectiveShowInfra;
                setShowInfraGroups(next);
                if (next) {
                  window.requestAnimationFrame(() => {
                    const el = col1ListRef.current;
                    if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
                  });
                }
              }}
              aria-expanded={effectiveShowInfra}
              className="w-full flex items-center justify-between gap-2 border-t border-line-subtle bg-raised/40 px-3 py-1.5 text-micro font-medium text-text-3 hover:text-text hover:bg-hover/45 cursor-pointer transition-colors"
            >
              <span className="inline-flex items-center gap-1 cjk-truncate">
                {effectiveShowInfra ? (
                  <ChevronDown className="h-3 w-3 shrink-0" />
                ) : (
                  <ChevronRight className="h-3 w-3 shrink-0" />
                )}
                {effectiveShowInfra ? t('flow.infraCollapse') : t('flow.infraExpand')}
              </span>
              <span className="font-mono tabular-nums text-text-faint shrink-0">
                {infraGroups.length}
              </span>
            </button>
          )}
          </div>
        </div>

        {/* Col 2: Target Group Card + Top Domains / Rule Match */}
        <div className="relative z-10 flex flex-col gap-2.5 min-w-0">
          <span className="text-micro font-medium text-text-3 cjk-label">
            {selectionMode === 'group' ? t('flow.col2Title.group') : t('flow.col2Title.conn')}
          </span>

          {/* Top card: Target group (horizontally aligned with Col 1 selection & Col 3 active card) */}
          <div
            ref={col2GroupRef}
            className={cn(
              'rounded-lg bg-sunken/85 p-3 space-y-2 min-w-0',
              isFixedLocked
                ? 'border border-warn-border'
                : 'border border-accent-border/70',
            )}
          >
            <div className="flex items-start justify-between gap-2">
              <div className="min-w-0">
                <div className="flex items-center gap-1.5 min-w-0">
                  <Radio
                    className={cn(
                      'h-3.5 w-3.5 shrink-0',
                      groupInfo?.alive === false ? 'text-err' : 'text-accent',
                    )}
                  />
                  <span className="text-sm font-semibold text-text cjk-truncate">
                    {groupInfo?.name ?? (selectedGroup || '—')}
                  </span>
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1.5 text-micro text-text-3">
                  <Badge tone="neutral" mono size="xs">
                    {groupInfo?.type ?? '—'}
                  </Badge>
                  {groupInfo?.store_selected && (
                    <Badge tone="neutral" mono size="xs">
                      store-selected
                      <HelpTip
                        text={t('ui.glossary.store_selected.summary')}
                        label={t('flow.storeSelectedHelp')}
                      />
                    </Badge>
                  )}
                </div>
              </div>
              <span
                className={cn(
                  'font-mono text-xs font-medium tabular-nums shrink-0 whitespace-nowrap',
                  delayHealthTextClass(groupDelayHealth),
                )}
              >
                {formatDelay(groupInfo?.delay_ms)}
              </span>
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-line-subtle pt-2 text-micro min-w-0">
              <span className="text-text-3 shrink-0">{t('flow.currentEgress')}</span>
              <span className="font-mono font-medium text-accent cjk-truncate" title={groupInfo?.now}>
                {groupInfo?.now || '—'}
              </span>
            </div>

            {groupInfo?.cache_diverged && (
              <div className="flex items-start gap-1.5 rounded-md border border-warn-border bg-warn-soft/50 px-2.5 py-2 text-micro text-warn leading-relaxed">
                <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
                <span>
                  {t('flow.cacheDiverged')}
                  {groupInfo.configured_first ? (
                    <>
                      {t('flow.configuredFirst')}
                      <span className="font-mono font-medium">
                        {groupInfo.configured_first}
                      </span>
                      {t('flow.closeParen')}
                    </>
                  ) : null}
                </span>
              </div>
            )}

            {isFixedLocked && groupInfo && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-warn-border bg-warn-soft px-2.5 py-2 text-micro text-warn">
                <span className="inline-flex items-center gap-1.5 font-medium">
                  <Lock className="h-3.5 w-3.5 shrink-0" />
                  {t('flow.fixedLocked')}
                  <HelpTip
                    text={t('ui.glossary.fixed_lock.summary')}
                    label={t('flow.fixedLockHelp')}
                  />
                </span>
                {onUnpinGroup && (
                  <Button
                    variant="secondary"
                    size="xs"
                    disabled={unpinPending}
                    onClick={() => onUnpinGroup(groupInfo.name)}
                    className="border-warn-border bg-raised text-text"
                  >
                    <Unlock className="h-3 w-3" />
                    {t('flow.unlock')}
                  </Button>
                )}
              </div>
            )}
          </div>

          {/* Bottom card: Top domains in group mode, Rule match in conn mode */}
          <div
            ref={col2RuleRef}
            className="rounded-lg bg-sunken/70 p-2.5 space-y-1.5 min-w-0 overflow-hidden"
          >
            {selectionMode === 'group' ? (
              <>
                <div className="flex items-center justify-between gap-2 px-0.5">
                  <span className="inline-flex items-center gap-1.5 text-micro font-medium text-text-3 cjk-label">
                    <Globe className="h-3 w-3 text-text-faint shrink-0" aria-hidden="true" />
                    {t('flow.hitDomains')}
                  </span>
                  <span className="font-mono text-micro text-text-faint tabular-nums">
                    {topDomains.length > 0 ? `Top ${topDomains.length}` : '—'}
                  </span>
                </div>

                {topDomains.length === 0 ? (
                  <p className="text-xs text-text-faint py-1 px-0.5">{t('flow.noHitDomains')}</p>
                ) : (
                  <ul className="divide-y divide-line-subtle/80 min-w-0">
                    {topDomains.slice(0, 5).map((d) => {
                      const isRedundantDomainRule =
                        d.last_rule === 'Domain' &&
                        (d.last_rule_payload ?? '').trim().toLowerCase() ===
                          d.host.trim().toLowerCase();
                      const showRuleMeta =
                        Boolean(d.last_rule || d.last_rule_payload) && !isRedundantDomainRule;
                      return (
                        <li
                          key={d.host}
                          className="flex flex-col gap-0.5 px-1 py-2 min-w-0 overflow-hidden hover:bg-hover/30 rounded-sm transition-colors"
                        >
                          <div className="flex items-center gap-2 min-w-0">
                            <span
                              className="flex-1 min-w-0 font-mono text-micro font-medium text-text cjk-truncate"
                              title={d.host}
                            >
                              {d.host}
                            </span>
                            <div className="flex items-center gap-1 font-mono text-micro tabular-nums shrink-0 whitespace-nowrap">
                              {d.active_count > 0 && (
                                <span className="text-accent px-0.5">
                                  {t('flow.tag.active', { count: d.active_count })}
                                </span>
                              )}
                              {d.cliff_drops > 0 && (
                                <span
                                  className="text-drift font-medium px-0.5"
                                  title={t('flow.tag.anomalyTitle', { count: d.cliff_drops })}
                                >
                                  {t('flow.tag.anomaly', { count: d.cliff_drops })}
                                </span>
                              )}
                              {d.closed_count > 0 && (
                                <span className="text-text-faint px-0.5">
                                  {t('flow.tag.closed', { count: d.closed_count })}
                                </span>
                              )}
                            </div>
                          </div>
                          {showRuleMeta && (
                            <div className="text-micro font-mono text-text-faint cjk-truncate">
                              {d.last_rule}
                              {d.last_rule_payload ? ` · ${d.last_rule_payload}` : ''}
                            </div>
                          )}
                        </li>
                      );
                    })}
                  </ul>
                )}
              </>
            ) : (
              <>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-micro font-medium text-text-3 cjk-label">
                    {t('flow.matchedRule')}
                  </span>
                  {ruleMatch ? (
                    <Badge tone={ruleMatch.exact ? 'ok' : 'warn'} mono size="xs">
                      {ruleMatch.exact ? 'exact' : 'ambiguous'}
                    </Badge>
                  ) : (
                    <span className="text-micro text-text-faint">—</span>
                  )}
                </div>

                {ruleMatch ? (
                  <div className="space-y-1 min-w-0">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <span className="rounded-sm bg-raised border border-line-subtle px-1.5 py-0.5 font-mono text-micro text-accent">
                        {ruleMatch.type}
                      </span>
                      {ruleMatch.index !== undefined && (
                        <span className="font-mono text-micro text-text-faint tabular-nums">
                          #{ruleMatch.index}
                        </span>
                      )}
                    </div>
                    <div
                      className="font-mono text-xs text-text break-all leading-relaxed"
                      title={ruleMatch.payload}
                    >
                      {ruleMatch.payload || t('flow.emptyPayload')}
                    </div>
                    <div className="text-micro text-text-3 font-mono">
                      → {ruleMatch.proxy}
                    </div>
                  </div>
                ) : (
                  <p className="text-xs text-text-faint py-1">{t('flow.waitingRule')}</p>
                )}
              </>
            )}
          </div>
        </div>

        {/* Col 3: Direct Candidates */}
        <div className="relative z-10 flex flex-col gap-2 min-w-0">
          <div className="flex items-center justify-between gap-2">
            <span className="text-micro font-medium text-text-3 cjk-label">
              {t('flow.candidatesTitle', { count: candidates.length })}
            </span>
            {groupInfo && onTestDelay && (
              <Button
                variant="secondary"
                size="xs"
                disabled={delayPendingTarget === groupInfo.name}
                onClick={() => onTestDelay(groupInfo.name)}
              >
                <Gauge className="h-3 w-3" />
                {t('flow.testGroup')}
              </Button>
            )}
          </div>

          {loading && candidates.length === 0 ? (
            <div className="space-y-2">
              {[0, 1, 2].map((i) => (
                <div key={i} className="h-12 rounded-lg bg-sunken border border-line-subtle animate-pulse" />
              ))}
            </div>
          ) : candidates.length === 0 ? (
            <div className="rounded-lg border border-line-subtle bg-sunken px-4 py-8 text-center text-xs text-text-3">
              {t('flow.noCandidates')}
            </div>
          ) : (
            <div
              ref={col3ListRef}
              className="space-y-2 max-h-[304px] @[1280px]:max-h-[384px] overflow-y-auto overscroll-contain pr-0.5"
            >
              {candidates.map((cand: RoutingCandidate) => {
                const isActive = cand.is_active || cand.name === activeCandidateName;
                const candHealth = resolveDelayHealth(cand.delay_health, cand.alive, cand.delay_ms);
                const survival = resolveHonestSurvival(cand);
                const delayBusy = delayPendingTarget === cand.name;

                if (!isActive) {
                  return (
                    <div
                      key={cand.name}
                      ref={setCandidateRef(cand.name)}
                      className="flex items-center justify-between gap-2 rounded-lg bg-sunken/75 px-3 py-2 hover:bg-hover/45 transition-colors min-w-0"
                    >
                      <div className="flex items-center gap-2 min-w-0 flex-1">
                        {cand.alive ? (
                          <span className="h-1.5 w-1.5 rounded-full bg-ok shrink-0" />
                        ) : (
                          <span className="fail-cross text-err" aria-label={t('flow.offlineAria')} />
                        )}
                        <span
                          className="font-mono text-xs text-text-2 cjk-truncate"
                          title={cand.name}
                        >
                          {cand.name}
                        </span>
                      </div>

                      <div className="flex items-center gap-2.5 shrink-0">
                        <div
                          className="hidden @[1120px]:flex items-center gap-1.5"
                          title={survival.tooltip}
                        >
                          <div className="h-[3px] w-10 overflow-hidden rounded-full bg-line-subtle">
                            {survival.sufficient && (
                              <div
                                className={cn('h-full rounded-full', survival.barClass)}
                                style={{ width: `${survival.barPct}%` }}
                              />
                            )}
                          </div>
                          <span
                            className={cn(
                              'font-mono text-micro tabular-nums min-w-12 whitespace-nowrap shrink-0 text-right',
                              survival.textClass,
                            )}
                          >
                            {survival.sufficient ? survival.label : survival.compactLabel}
                          </span>
                        </div>
                        <span
                          className={cn(
                            'font-mono text-micro tabular-nums min-w-14 whitespace-nowrap shrink-0 text-right',
                            delayHealthTextClass(candHealth),
                          )}
                        >
                          {formatDelay(cand.delay_ms)}
                        </span>
                        {groupInfo && onSwitchCandidate && (
                          <Button
                            variant="secondary"
                            size="xs"
                            onClick={() => onSwitchCandidate(groupInfo.name, cand.name)}
                            className="bg-raised hover:border-accent-border"
                          >
                            {t('flow.switch')}
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                }

                const semanticHops =
                  cand.semantic_hops && cand.semantic_hops.length > 0
                    ? cand.semantic_hops
                    : fallbackSemanticHops(cand.hop_tree, t);
                const rawHopCount = countHopNodes(cand.hop_tree);
                const rawExpanded = expandedHopCand === cand.name;

                return (
                  <div
                    key={cand.name}
                    ref={setCandidateRef(cand.name)}
                    className="rounded-lg border border-accent-border bg-selected/55 p-3 min-w-0"
                  >
                    <div className="flex items-start justify-between gap-2 min-w-0">
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5 min-w-0">
                          {cand.alive ? (
                            <span className="h-2 w-2 rounded-full bg-ok shrink-0" />
                          ) : (
                            <span className="fail-cross text-err" aria-label={t('flow.offlineAria')} />
                          )}
                          <span
                            className="font-mono text-xs font-semibold text-text cjk-truncate"
                            title={cand.name}
                          >
                            {cand.name}
                          </span>
                          <Badge tone="accent" size="xs">
                            {t('flow.activeBadge')}
                          </Badge>
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-2 text-micro text-text-3 font-mono tabular-nums">
                          <span>{cand.type}</span>
                          {cand.cliff_drops > 0 && (
                            <span className="inline-flex items-center gap-1 text-drift">
                              <span className="fail-cross scale-75 text-drift" aria-hidden="true" />
                              {t('flow.anomalyDrops', { count: cand.cliff_drops })}
                            </span>
                          )}
                        </div>
                      </div>

                      <div className="flex items-center gap-2 shrink-0">
                        <span
                          className={cn(
                            'font-mono text-xs font-semibold tabular-nums whitespace-nowrap',
                            delayHealthTextClass(candHealth),
                          )}
                        >
                          {formatDelay(cand.delay_ms)}
                        </span>
                        {groupInfo && onTestDelay && (
                          <Button
                            variant="secondary"
                            size="xs"
                            disabled={delayBusy}
                            onClick={() => onTestDelay(groupInfo.name, cand.name)}
                            className="bg-raised"
                          >
                            <Gauge className="h-3 w-3" />
                            {delayBusy ? t('flow.testing') : t('flow.testOne')}
                          </Button>
                        )}
                      </div>
                    </div>

                    {/* Single honest >60s survival bar */}
                    <div className="mt-2 flex items-center gap-2" title={survival.tooltip}>
                      <span className="inline-flex items-center gap-1 text-micro text-text-faint shrink-0">
                        <span>{t('flow.survivalLabel')}</span>
                        <HelpTip
                          text={t('ui.glossary.over_60s_survival.summary')}
                          label={t('flow.survivalHelp')}
                        />
                      </span>
                      <div className="h-1 flex-1 overflow-hidden rounded-full bg-line-subtle">
                        {survival.sufficient && (
                          <div
                            className={cn('h-full rounded-full transition-all', survival.barClass)}
                            style={{ width: `${survival.barPct}%` }}
                          />
                        )}
                      </div>
                      <span
                        className={cn(
                          'font-mono text-micro tabular-nums shrink-0 whitespace-nowrap',
                          survival.textClass,
                        )}
                      >
                        {survival.label}
                      </span>
                    </div>

                    {/* Semantic 2-hop summary + expandable full tree toggle */}
                    {semanticHops.length > 0 && (
                      <div className="mt-2.5 pt-2 border-t border-line-subtle space-y-1.5">
                        {semanticHops.map((hop, idx) => {
                          const hopHealth = resolveDelayHealth(
                            hop.delay_health,
                            hop.alive,
                            hop.delay_ms,
                          );
                          return (
                            <div
                              key={`${hop.role}-${hop.name}-${idx}`}
                              className="flex items-center justify-between gap-2 text-micro min-w-0"
                            >
                              <div className="flex items-center gap-1.5 min-w-0">
                                <span className="rounded-sm bg-canvas border border-line-subtle px-1.5 py-0 text-text-3 font-medium shrink-0">
                                  {hop.label}
                                </span>
                                <span
                                  className="font-mono text-text-2 cjk-truncate"
                                  title={hop.name}
                                >
                                  {hop.name}
                                </span>
                              </div>
                              {hop.delay_ms !== undefined && hop.delay_ms > 0 && (
                                <span
                                  title={hop.delay_inherited ? t('flow.inheritedDelay') : undefined}
                                  className={cn(
                                    'font-mono tabular-nums shrink-0 whitespace-nowrap',
                                    delayHealthTextClass(hopHealth),
                                  )}
                                >
                                  {hop.delay_inherited ? '≈' : ''}
                                  {formatDelay(hop.delay_ms)}
                                </span>
                              )}
                            </div>
                          );
                        })}

                        {rawHopCount > 0 && (
                          <button
                            type="button"
                            onClick={() => setExpandedHopCand(rawExpanded ? null : cand.name)}
                            aria-expanded={rawExpanded}
                            className="inline-flex items-center gap-1 pt-0.5 text-micro text-text-faint hover:text-text-2 cursor-pointer"
                          >
                            {rawExpanded ? (
                              <ChevronDown className="h-3 w-3 shrink-0" />
                            ) : (
                              <ChevronRight className="h-3 w-3 shrink-0" />
                            )}
                            {rawExpanded
                              ? t('flow.collapseChain')
                              : t('flow.expandChain', { count: rawHopCount })}
                          </button>
                        )}
                      </div>
                    )}

                    {/* Raw nested dialer-proxy / sub-group hop tree */}
                    {rawExpanded && cand.hop_tree && cand.hop_tree.length > 0 && (
                      <HopTreeBranch nodes={cand.hop_tree} />
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </Panel>
  );
}
