import { useCallback, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useVirtualizer } from '@tanstack/react-virtual';
import {
  ArrowUpDown,
  ArrowUpRight,
  ChevronDown,
  ChevronRight,
  Database,
  RefreshCw,
  Search,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { refreshRuleProvider } from '../../api';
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

type RulesSortMode = 'default' | 'hits';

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
  const [regexMode, setRegexMode] = useState(false);
  const [sortMode, setSortMode] = useState<RulesSortMode>('default');
  const [providersOpen, setProvidersOpen] = useState(false);
  const [refreshingProviders, setRefreshingProviders] = useState<Record<string, boolean>>({});

  const scrollRef = useRef<HTMLDivElement | null>(null);

  const handleRefreshProvider = useCallback(
    async (name: string) => {
      setRefreshingProviders((prev) => ({ ...prev, [name]: true }));
      try {
        await refreshRuleProvider(name);
        toast.success(
          pick(`已刷新规则集：${name}`, `Refreshed rule provider: ${name}`),
        );
        onReloadRules();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(
          pick(`刷新规则集 ${name} 失败：${msg}`, `Failed to refresh ${name}: ${msg}`),
        );
      } finally {
        setRefreshingProviders((prev) => {
          const next = { ...prev };
          delete next[name];
          return next;
        });
      }
    },
    [onReloadRules, pick],
  );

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

  const getNativeHitCount = useCallback((r: RuleEntry): number | null => {
    return typeof r.native_hit_count === 'number' ? r.native_hit_count : null;
  }, []);

  const hasNativeStats = useMemo(
    () =>
      rules.some(
        (r) =>
          typeof r.native_hit_count === 'number' ||
          typeof r.native_miss_count === 'number',
      ),
    [rules],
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

  const compiledRegex = useMemo<{ re: RegExp | null; error: string | null }>(() => {
    const raw = keyword.trim();
    if (!regexMode || !raw) return { re: null, error: null };
    try {
      return { re: new RegExp(raw, 'i'), error: null };
    } catch (err) {
      return { re: null, error: err instanceof Error ? err.message : String(err) };
    }
  }, [regexMode, keyword]);

  const filteredRules = useMemo(() => {
    const raw = keyword.trim();
    const kw = raw.toLowerCase();
    const list = rules.filter((r) => {
      if (groupFilter && r.proxy !== groupFilter) return false;
      if (typeFilter && r.type !== typeFilter) return false;
      if (layerFilter && (r.source_layer ?? 'profile_base') !== layerFilter) return false;
      if (providerFilter && !ruleMatchesProvider(r, providerFilter)) return false;
      if (onlyActive && getHitCount(r) <= 0) return false;
      if (raw) {
        if (regexMode) {
          if (compiledRegex.re) {
            if (
              !compiledRegex.re.test(r.payload) &&
              !compiledRegex.re.test(r.proxy) &&
              !compiledRegex.re.test(r.type)
            ) {
              return false;
            }
          }
        } else if (
          !(
            r.payload.toLowerCase().includes(kw) ||
            r.proxy.toLowerCase().includes(kw) ||
            r.type.toLowerCase().includes(kw)
          )
        ) {
          return false;
        }
      }
      return true;
    });
    if (sortMode === 'hits') {
      return [...list].sort((a, b) => {
        if (hasNativeStats) {
          const na = getNativeHitCount(a) ?? -1;
          const nb = getNativeHitCount(b) ?? -1;
          if (nb !== na) return nb - na;
        }
        const ha = getHitCount(a);
        const hb = getHitCount(b);
        if (hb !== ha) return hb - ha;
        return a.index - b.index;
      });
    }
    return list;
  }, [
    rules,
    groupFilter,
    typeFilter,
    layerFilter,
    providerFilter,
    onlyActive,
    getHitCount,
    getNativeHitCount,
    hasNativeStats,
    keyword,
    regexMode,
    compiledRegex.re,
    sortMode,
  ]);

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
    ? hasNativeStats
      ? 'grid-cols-[48px_100px_118px_minmax(0,1fr)_96px_152px]'
      : 'grid-cols-[48px_100px_118px_minmax(0,1fr)_58px_152px]'
    : hasNativeStats
      ? 'grid-cols-[52px_124px_minmax(0,1fr)_102px_168px]'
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
                const isRefreshing = Boolean(refreshingProviders[p.name]);
                return (
                  <div
                    key={p.name}
                    className={cn(
                      'flex flex-col gap-1 rounded-md px-2.5 py-2 border transition-colors',
                      active
                        ? 'border-accent-border bg-accent-soft text-accent'
                        : 'border-line-subtle bg-sunken text-text hover:bg-hover/70',
                    )}
                  >
                    <div className="flex items-center justify-between gap-1.5 min-w-0">
                      <button
                        type="button"
                        aria-pressed={active}
                        onClick={() => setProviderFilter(active ? '' : p.name)}
                        title={
                          p.updated_at
                            ? `${p.name} · ${pick('更新于', 'updated')} ${p.updated_at}${p.behavior ? ` · ${p.behavior}` : ''}`
                            : `${p.name}${p.behavior ? ` · ${p.behavior}` : ''}`
                        }
                        className="flex-1 min-w-0 flex items-center justify-between gap-1.5 text-left cursor-pointer"
                      >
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
                      </button>
                      <button
                        type="button"
                        disabled={isRefreshing}
                        aria-label={pick(`刷新规则集 ${p.name}`, `Refresh provider ${p.name}`)}
                        title={pick(`刷新规则集 ${p.name}`, `Refresh provider ${p.name}`)}
                        onClick={() => void handleRefreshProvider(p.name)}
                        className={cn(
                          'inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-sm transition-colors cursor-pointer disabled:opacity-60 disabled:cursor-wait',
                          active
                            ? 'text-accent hover:bg-selected'
                            : 'text-text-3 hover:bg-hover hover:text-text',
                        )}
                      >
                        <RefreshCw className={cn('h-3 w-3', isRefreshing && 'animate-spin')} />
                      </button>
                    </div>
                    <button
                      type="button"
                      aria-pressed={active}
                      onClick={() => setProviderFilter(active ? '' : p.name)}
                      className="flex items-center justify-between gap-1 text-micro text-text-faint font-mono cursor-pointer text-left"
                    >
                      <span className="cjk-truncate">{p.behavior || p.format || '—'}</span>
                      <span className="shrink-0 tabular-nums">
                        {p.updated_at ? formatRelativeTime(p.updated_at) : '—'}
                      </span>
                    </button>
                  </div>
                );
              })}
            </div>
          )}
        </Panel>
      )}

      {/* Virtualized Solid Rules Table (no backdrop-filter on scroll viewport) */}
      <Panel className="h-auto overflow-hidden" padding="none">
        <div className="border-b border-line-subtle px-4 py-3 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            <div className="flex flex-wrap items-center gap-2 flex-1 min-w-0">
              <div className="relative flex-1 min-w-[200px] max-w-[280px]">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
                <input
                  type="text"
                  value={keyword}
                  onChange={(e) => setKeyword(e.target.value)}
                  aria-label={
                    regexMode
                      ? pick('正则匹配，如 ^DOMAIN|google', 'Regex, e.g. ^DOMAIN|google')
                      : t('rules.searchPlaceholder')
                  }
                  placeholder={
                    regexMode
                      ? pick('正则匹配，如 ^DOMAIN|google', 'Regex, e.g. ^DOMAIN|google')
                      : t('rules.searchPlaceholder')
                  }
                  aria-invalid={Boolean(compiledRegex.error)}
                  aria-describedby={compiledRegex.error ? 'rules-live-regex-error' : undefined}
                  className={cn(
                    'h-8 w-full rounded-md border bg-sunken pl-8 pr-10 font-mono text-xs text-text placeholder:text-text-faint',
                    compiledRegex.error ? 'border-err-border focus:outline-err' : 'border-line',
                  )}
                />
                <button
                  type="button"
                  aria-pressed={regexMode}
                  aria-label={pick('切换正则表达式搜索', 'Toggle regex search')}
                  title={pick('切换正则表达式搜索 (.*)', 'Toggle regular expression search (.*)')}
                  onClick={() => setRegexMode((v) => !v)}
                  className={cn(
                    'absolute right-1.5 top-1/2 -translate-y-1/2 inline-flex h-5 items-center justify-center rounded-sm border px-1.5 font-mono text-micro transition-colors cursor-pointer',
                    regexMode
                      ? 'border-accent-border bg-accent-soft text-accent font-semibold'
                      : 'border-transparent text-text-3 hover:bg-hover hover:text-text',
                  )}
                >
                  .*
                </button>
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
            <button
              type="button"
              aria-pressed={sortMode === 'hits'}
              onClick={() => {
                setSortMode((prev) => (prev === 'default' ? 'hits' : 'default'));
                scrollRef.current?.scrollTo({ top: 0 });
              }}
              title={pick('切换规则排序方式', 'Toggle rules sort order')}
              className={cn(
                'inline-flex items-center gap-1.5 h-8 rounded-md border px-2.5 text-xs transition-colors cursor-pointer whitespace-nowrap',
                sortMode === 'hits'
                  ? 'border-accent-border bg-accent-soft text-accent font-medium'
                  : 'border-line bg-sunken text-text-2 hover:bg-hover hover:text-text',
              )}
            >
              <ArrowUpDown className="h-3.5 w-3.5" />
              <span>
                {sortMode === 'hits'
                  ? pick('命中最多', 'Most hits')
                  : pick('默认顺序', 'Default order')}
              </span>
            </button>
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

          {compiledRegex.error && (
            <p id="rules-live-regex-error" role="alert" className="text-micro text-err font-mono">
              {pick(`无效正则：${compiledRegex.error}`, `Invalid regex: ${compiledRegex.error}`)}
            </p>
          )}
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
          <span className="text-right">
            {hasNativeStats ? pick('活跃 / 累计', 'Live / Total') : pick('活跃', 'Hits')}
          </span>
          <span>{t('rules.col.proxy')}</span>
        </div>

        {error ? (
          <div className="px-4 py-10 flex flex-col items-center justify-center gap-3 text-center text-xs text-err">
            <span role="alert">
              {pick(`加载规则失败：${error}`, `Failed to load rules: ${error}`)}
            </span>
            <Button variant="secondary" size="xs" onClick={onReloadRules}>
              {t('common.retry')}
            </Button>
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
                const nativeHits = getNativeHitCount(r);
                const nativeMiss =
                  typeof r.native_miss_count === 'number' ? r.native_miss_count : null;
                const nativeTitleParts: string[] = [];
                if (nativeHits !== null) {
                  nativeTitleParts.push(pick(`累计命中：${nativeHits}`, `Hits: ${nativeHits}`));
                }
                if (nativeMiss !== null) {
                  nativeTitleParts.push(pick(`累计未命中：${nativeMiss}`, `Misses: ${nativeMiss}`));
                }
                if (r.hit_at) {
                  nativeTitleParts.push(pick(`最近命中：${r.hit_at}`, `Last hit: ${r.hit_at}`));
                }
                if (r.miss_at) {
                  nativeTitleParts.push(
                    pick(`最近未命中：${r.miss_at}`, `Last miss: ${r.miss_at}`),
                  );
                }
                const nativeTitle = nativeTitleParts.length > 0 ? nativeTitleParts.join('\n') : undefined;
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
                    <span
                      className="flex items-center justify-end gap-1"
                      title={nativeTitle}
                    >
                      {hits > 0 ? (
                        <Badge tone="ok" size="xs" mono>
                          {hits}
                        </Badge>
                      ) : (
                        <span className="font-mono text-text-faint tabular-nums">0</span>
                      )}
                      {hasNativeStats && (
                        <span className="font-mono text-text-3 tabular-nums">
                          / {nativeHits !== null ? nativeHits : '—'}
                        </span>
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
