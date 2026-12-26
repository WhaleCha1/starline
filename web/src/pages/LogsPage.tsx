import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Filter, Search } from 'lucide-react';
import { api, LogStream as SseLogStream, type LogStreamStatus } from '../api';
import { useI18n } from '../i18n';
import type { LogEnvelope, LogLevel } from '../types';
import { Badge, Button, Panel, Select } from '../components/ui';
import { LogStream } from '../components/LogStream';
import { cn } from '../lib/format';

const REJECT_NOISE_RE = /\[REJECT\]|\bREJECT\b/i;

function isRejectNoise(
  entry: LogEnvelope,
  noiseGroups: string[],
  noiseHosts: string[],
): boolean {
  if (entry.level === 'warn' || entry.level === 'error') return false;
  if (REJECT_NOISE_RE.test(entry.message)) return true;
  const grp = (entry.group ?? '').toLowerCase();
  const msg = entry.message.toLowerCase();
  for (const ng of noiseGroups) {
    if (grp && (grp === ng || grp.includes(ng))) return true;
    if (msg.includes(ng)) return true;
  }
  for (const nh of noiseHosts) {
    if (msg.includes(nh)) return true;
  }
  return false;
}

export interface LogsPageProps {
  noiseGroups?: string[];
  noiseHosts?: string[];
}

const MAX_BUFFER = 2000;

const LEVEL_RANK: Record<LogLevel, number> = {
  debug: 0,
  info: 1,
  warn: 2,
  error: 3,
};

export function LogsPage({ noiseGroups, noiseHosts }: LogsPageProps = {}) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  const sourceOptions = useMemo(
    () => [
      { value: '', label: pick('全部来源', 'All sources') },
      { value: 'mihomo', label: 'mihomo' },
      { value: 'collector', label: 'collector' },
      { value: 'system', label: 'system' },
      { value: 'probe', label: 'probe' },
      { value: 'agy', label: 'agy' },
      { value: 'audit', label: 'audit' },
    ],
    [pick],
  );

  const levelOptions = useMemo<Array<{ value: '' | LogLevel; label: string }>>(
    () => [
      { value: '', label: t('logs.level.all') },
      { value: 'debug', label: 'debug' },
      { value: 'info', label: 'info' },
      { value: 'warn', label: 'warn' },
      { value: 'error', label: 'error' },
    ],
    [t],
  );

  const [entries, setEntries] = useState<LogEnvelope[]>([]);
  const [streamStatus, setStreamStatus] = useState<LogStreamStatus>('connecting');
  const [droppedCount, setDroppedCount] = useState(0);
  const [pausedOverflowCount, setPausedOverflowCount] = useState(0);
  const [paused, setPaused] = useState(false);
  const pausedRef = useRef(false);
  const pausedQueueRef = useRef<LogEnvelope[]>([]);
  const seenIdsRef = useRef<Set<number>>(new Set());
  const seenOrderRef = useRef<number[]>([]);
  const lastSeenIdRef = useRef<number | undefined>(undefined);

  const [sourceFilter, setSourceFilter] = useState('');
  const [levelFilter, setLevelFilter] = useState<'' | LogLevel>('');
  const [levelMatchMode, setLevelMatchMode] = useState<'gte' | 'exact'>('gte');
  const [keyword, setKeyword] = useState('');
  const [useRegex, setUseRegex] = useState(false);
  const [hideRejectNoise, setHideRejectNoise] = useState(true);

  const recordSeenId = useCallback((id: number): boolean => {
    if (seenIdsRef.current.has(id)) return false;
    seenIdsRef.current.add(id);
    seenOrderRef.current.push(id);
    if (seenOrderRef.current.length > MAX_BUFFER * 2) {
      const oldest = seenOrderRef.current.shift();
      if (oldest !== undefined) seenIdsRef.current.delete(oldest);
    }
    if (lastSeenIdRef.current === undefined || id > lastSeenIdRef.current) {
      lastSeenIdRef.current = id;
    }
    return true;
  }, []);

  useEffect(() => {
    pausedRef.current = paused;
    if (!paused && pausedQueueRef.current.length > 0) {
      const queued = pausedQueueRef.current;
      pausedQueueRef.current = [];
      setEntries((prev) => {
        const merged = [...prev, ...queued];
        return merged.length > MAX_BUFFER ? merged.slice(merged.length - MAX_BUFFER) : merged;
      });
    }
  }, [paused]);

  // Initial backfill + live SSE subscription with visibilitychange pause/resume
  useEffect(() => {
    let cancelled = false;
    let stream: SseLogStream | null = null;

    const closeStream = () => {
      stream?.close();
      stream = null;
    };

    const connectStream = () => {
      if (cancelled || document.hidden || stream) return;
      stream = new SseLogStream({
        since_id: lastSeenIdRef.current,
        onStatus: (st) => {
          if (!cancelled) setStreamStatus(st);
        },
        onDropped: (d) => {
          if (!cancelled) setDroppedCount(d);
        },
        onEntry: (entry) => {
          if (cancelled) return;
          if (!recordSeenId(entry.id)) return;
          if (pausedRef.current) {
            pausedQueueRef.current.push(entry);
            if (pausedQueueRef.current.length > 500) {
              pausedQueueRef.current.shift();
              setPausedOverflowCount((n) => n + 1);
            }
            return;
          }
          setEntries((prev) => {
            const next = [...prev, entry];
            return next.length > MAX_BUFFER ? next.slice(next.length - MAX_BUFFER) : next;
          });
        },
      });
      stream.start();
    };

    const onVisibilityChange = () => {
      if (cancelled) return;
      if (document.hidden) {
        closeStream();
      } else {
        connectStream();
      }
    };

    const start = async () => {
      try {
        const initial = await api.logs({ limit: 300 });
        if (cancelled) return;
        const deduped: LogEnvelope[] = [];
        for (const item of initial.logs ?? []) {
          if (recordSeenId(item.id)) deduped.push(item);
        }
        setEntries(deduped);
        if (typeof initial.dropped_count === 'number') {
          setDroppedCount(initial.dropped_count);
        }
      } catch {
        // SSE will still try to connect and show reconnecting status
      }

      if (cancelled) return;
      document.addEventListener('visibilitychange', onVisibilityChange);
      connectStream();
    };

    void start();
    return () => {
      cancelled = true;
      document.removeEventListener('visibilitychange', onVisibilityChange);
      closeStream();
    };
  }, [recordSeenId]);

  const normalizedNoiseGroups = useMemo(
    () => (noiseGroups ?? []).map((g) => g.trim().toLowerCase()).filter(Boolean),
    [noiseGroups],
  );
  const normalizedNoiseHosts = useMemo(
    () => (noiseHosts ?? []).map((h) => h.trim().toLowerCase()).filter(Boolean),
    [noiseHosts],
  );

  const { searchMatcher, regexError } = useMemo(() => {
    const raw = keyword.trim();
    if (!raw) return { searchMatcher: null as ((e: LogEnvelope) => boolean) | null, regexError: null as string | null };
    if (!useRegex) {
      const kw = raw.toLowerCase();
      return {
        searchMatcher: (e: LogEnvelope) =>
          e.message.toLowerCase().includes(kw) ||
          e.source.toLowerCase().includes(kw) ||
          (e.group ?? '').toLowerCase().includes(kw),
        regexError: null as string | null,
      };
    }
    try {
      const re = new RegExp(raw, 'i');
      return {
        searchMatcher: (e: LogEnvelope) =>
          re.test(e.message) || re.test(e.source) || re.test(e.group ?? ''),
        regexError: null as string | null,
      };
    } catch (err) {
      return {
        searchMatcher: null as ((e: LogEnvelope) => boolean) | null,
        regexError: err instanceof Error ? err.message : String(err),
      };
    }
  }, [keyword, useRegex]);

  const { filteredEntries, foldedNoiseCount } = useMemo(() => {
    const minRank = levelFilter ? LEVEL_RANK[levelFilter] : -1;
    let folded = 0;
    const out: LogEnvelope[] = [];
    for (const e of entries) {
      if (sourceFilter && e.source !== sourceFilter) continue;
      if (levelFilter) {
        if (levelMatchMode === 'exact') {
          if (e.level !== levelFilter) continue;
        } else if (minRank >= 0 && (LEVEL_RANK[e.level] ?? 1) < minRank) {
          continue;
        }
      }
      if (searchMatcher && !searchMatcher(e)) {
        continue;
      }
      if (
        hideRejectNoise &&
        isRejectNoise(e, normalizedNoiseGroups, normalizedNoiseHosts)
      ) {
        folded += 1;
        continue;
      }
      out.push(e);
    }
    return { filteredEntries: out, foldedNoiseCount: folded };
  }, [
    entries,
    sourceFilter,
    levelFilter,
    levelMatchMode,
    searchMatcher,
    hideRejectNoise,
    normalizedNoiseGroups,
    normalizedNoiseHosts,
  ]);

  return (
    <div className="space-y-4 min-w-0">
      {/* Filter Bar */}
      <Panel
        padding="sm"
        className="h-auto flex-row flex-wrap items-center gap-2.5"
      >
        <Select
          value={sourceFilter}
          onValueChange={setSourceFilter}
          options={sourceOptions}
          ariaLabel={pick('来源筛选', 'Filter by source')}
          size="md"
          className="min-w-[120px] font-mono"
        />

        <div className="inline-flex items-center gap-1">
          <Select
            value={levelFilter}
            onValueChange={(v) => setLevelFilter(v as '' | LogLevel)}
            options={levelOptions}
            ariaLabel={pick('级别筛选', 'Filter by level')}
            size="md"
            className="min-w-[116px] font-mono"
          />
          <button
            type="button"
            onClick={() => setLevelMatchMode((m) => (m === 'gte' ? 'exact' : 'gte'))}
            aria-pressed={levelMatchMode === 'exact'}
            aria-label={
              levelMatchMode === 'exact'
                ? t('logs.levelMode.exactHint')
                : t('logs.levelMode.gteHint')
            }
            title={
              levelMatchMode === 'exact'
                ? t('logs.levelMode.exactHint')
                : t('logs.levelMode.gteHint')
            }
            className={cn(
              'inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border font-mono text-xs font-medium transition-colors cursor-pointer',
              levelMatchMode === 'exact'
                ? 'border-accent-border bg-selected text-accent'
                : 'border-line bg-sunken text-text-2 hover:text-text hover:border-line-strong',
              !levelFilter && 'opacity-65',
            )}
          >
            {levelMatchMode === 'exact'
              ? t('logs.levelMode.exact')
              : t('logs.levelMode.gte')}
          </button>
        </div>

        <div className="relative flex-1 min-w-[200px] max-w-[380px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
          <input
            type="text"
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            placeholder={t('logs.searchPlaceholder')}
            aria-label={t('logs.searchPlaceholder')}
            aria-invalid={Boolean(regexError)}
            aria-describedby={regexError ? 'logs-regex-error' : undefined}
            className={cn(
              'h-8 w-full rounded-md border bg-sunken pl-8 pr-10 font-mono text-xs text-text placeholder:text-text-faint',
              regexError ? 'border-err-border focus:border-err' : 'border-line',
            )}
          />
          <button
            type="button"
            onClick={() => setUseRegex((v) => !v)}
            aria-pressed={useRegex}
            aria-label={t('logs.regexToggle')}
            title={t('logs.regexToggleHint')}
            className={cn(
              'absolute right-1 top-1/2 -translate-y-1/2 inline-flex h-6 items-center justify-center rounded px-1.5 font-mono text-micro font-medium border transition-colors cursor-pointer',
              useRegex
                ? 'border-accent-border bg-selected text-accent'
                : 'border-transparent text-text-3 hover:text-text hover:bg-hover/60',
            )}
          >
            .*
          </button>
        </div>

        <Button
          variant={hideRejectNoise ? 'primary' : 'secondary'}
          size="sm"
          onClick={() => setHideRejectNoise((v) => !v)}
          aria-pressed={hideRejectNoise}
          className="ml-auto"
        >
          <Filter className="h-3.5 w-3.5 shrink-0" />
          {pick('折叠拦截噪声', 'Fold reject noise')}
          {hideRejectNoise && foldedNoiseCount > 0 && (
            <Badge tone="accent" size="xs" mono className="h-4 bg-raised">
              {pick(`已折叠 ${foldedNoiseCount} 条`, `${foldedNoiseCount} folded`)}
            </Badge>
          )}
        </Button>

        {regexError && (
          <div id="logs-regex-error" role="alert" className="w-full text-micro font-mono text-err leading-snug">
            {t('logs.regexInvalid', { error: regexError })}
          </div>
        )}
      </Panel>

      {/* Solid Virtualized SSE Log Stream (no backdrop-filter) */}
      <LogStream
        entries={filteredEntries}
        streamStatus={streamStatus}
        droppedCount={droppedCount + pausedOverflowCount}
        paused={paused}
        onTogglePause={() => setPaused((p) => !p)}
        onClickHost={(host) => navigate(`/diagnostics?tab=connections&q=${encodeURIComponent(host)}`)}
        onClickGroup={(group) => navigate(`/routing?group=${encodeURIComponent(group)}`)}
        emptyHint={
          hideRejectNoise && foldedNoiseCount > 0
            ? pick(
                `已折叠 ${foldedNoiseCount} 条 REJECT / 噪声日志；关闭右上角「折叠拦截噪声」可查看原始记录`,
                `${foldedNoiseCount} REJECT/noise log(s) folded; toggle "Fold reject noise" to inspect raw entries`,
              )
            : t('logs.empty')
        }
        onClear={() => {
          setEntries([]);
          pausedQueueRef.current = [];
          seenIdsRef.current.clear();
          seenOrderRef.current = [];
          setPausedOverflowCount(0);
        }}
      />
    </div>
  );
}
