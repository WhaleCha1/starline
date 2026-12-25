import { useCallback, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Database,
  RefreshCw,
  Search,
  X,
} from 'lucide-react';
import { useI18n } from '../../i18n';
import type {
  ActiveConnection,
  RuleEntry,
  RuleProviderInfo,
  RuleSourceLayer,
} from '../../types';
import { cn, formatRelativeTime } from '../../lib/format';
import {
  SOURCE_LAYER_LABEL_KEYS,
  SOURCE_LAYER_TONE,
  isTerminalProxy,
  normalizeRuleType,
} from '../../lib/rules';
import { Badge, Button, Panel, Select } from '../../components/ui';
import {
  REDACTED_ADDR_RE,
  SOURCE_LAYER_ORDER,
  getRuleTypeHint,
  ruleMatchesProvider,
} from './ruleMeta';

export interface RulesLiveTabProps {
  rules: RuleEntry[];
  providers: RuleProviderInfo[];
  loading: boolean;
  error: string | null;
  activeConns?: ActiveConnection[];
  onReloadRules: () => void;
}

export function RulesLiveTab({
  rules,
  providers,
  loading,
  error,
  activeConns,
  onReloadRules,
}: RulesLiveTabProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  const [groupFilter, setGroupFilter] = useState('');
  const [typeFilter, setTypeFilter] = useState('');
  const [layerFilter, setLayerFilter] = useState('');
  const [providerFilter, setProviderFilter] = useState('');
  const [onlyActive, setOnlyActive] = useState(false);
  const [keyword, setKeyword] = useState('');
  const [providersOpen, setProvidersOpen] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);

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

  const liveGridCols = hasSourceLayerData
    ? 'grid-cols-[48px_100px_118px_minmax(0,1fr)_58px_152px]'
    : 'grid-cols-[52px_124px_minmax(0,1fr)_64px_168px]';

  return (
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
              onClick={onReloadRules}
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
                const typeHint = getRuleTypeHint(r.type, locale);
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
  );
}
