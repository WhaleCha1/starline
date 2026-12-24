import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { Filter, Search } from 'lucide-react';
import { api, LogStream as SseLogStream, type LogStreamStatus } from '../api';
import { useI18n } from '../i18n';
import type { LogEnvelope, LogLevel } from '../types';
import { Badge, Button, Panel, Select } from '../components/ui';
import { LogStream } from '../components/LogStream';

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
  const [paused, setPaused] = useState(false);
  const pausedRef = useRef(false);
  const pausedQueueRef = useRef<LogEnvelope[]>([]);

  const [sourceFilter, setSourceFilter] = useState('');
  const [levelFilter, setLevelFilter] = useState<'' | LogLevel>('');
  const [keyword, setKeyword] = useState('');
  const [hideRejectNoise, setHideRejectNoise] = useState(true);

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

  // Initial backfill + live SSE subscription
  useEffect(() => {
    let cancelled = false;
    let stream: SseLogStream | null = null;

    const start = async () => {
      let sinceId: number | undefined;
      try {
        const initial = await api.logs({ limit: 300 });
        if (cancelled) return;
        const list = initial.logs ?? [];
        setEntries(list);
        if (typeof initial.dropped_count === 'number') {
          setDroppedCount(initial.dropped_count);
        }
        if (list.length > 0) {
          sinceId = list[list.length - 1].id;
        }
      } catch {
        // SSE will still try to connect and show reconnecting status
      }

      if (cancelled) return;
      stream = new SseLogStream({
        since_id: sinceId,
        onStatus: (st) => {
          if (!cancelled) setStreamStatus(st);
        },
        onDropped: (d) => {
          if (!cancelled) setDroppedCount(d);
        },
        onEntry: (entry) => {
          if (cancelled) return;
          if (pausedRef.current) {
            pausedQueueRef.current.push(entry);
            if (pausedQueueRef.current.length > 500) {
              pausedQueueRef.current.shift();
            }
            return;
          }
          setEntries((prev) => {
            if (prev.length > 0 && prev[prev.length - 1].id === entry.id) return prev;
            const next = [...prev, entry];
            return next.length > MAX_BUFFER ? next.slice(next.length - MAX_BUFFER) : next;
          });
        },
      });
      stream.start();
    };

    void start();
    return () => {
      cancelled = true;
      stream?.close();
    };
  }, []);

  const normalizedNoiseGroups = useMemo(
    () => (noiseGroups ?? []).map((g) => g.trim().toLowerCase()).filter(Boolean),
    [noiseGroups],
  );
  const normalizedNoiseHosts = useMemo(
    () => (noiseHosts ?? []).map((h) => h.trim().toLowerCase()).filter(Boolean),
    [noiseHosts],
  );

  const { filteredEntries, foldedNoiseCount } = useMemo(() => {
    const kw = keyword.trim().toLowerCase();
    const minRank = levelFilter ? LEVEL_RANK[levelFilter] : -1;
    let folded = 0;
    const out: LogEnvelope[] = [];
    for (const e of entries) {
      if (sourceFilter && e.source !== sourceFilter) continue;
      if (minRank >= 0 && (LEVEL_RANK[e.level] ?? 1) < minRank) continue;
      if (
        kw &&
        !(
          e.message.toLowerCase().includes(kw) ||
          e.source.toLowerCase().includes(kw) ||
          (e.group ?? '').toLowerCase().includes(kw)
        )
      ) {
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
    keyword,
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

        <Select
          value={levelFilter}
          onValueChange={(v) => setLevelFilter(v as '' | LogLevel)}
          options={levelOptions}
          ariaLabel={pick('级别筛选', 'Filter by level')}
          size="md"
          className="min-w-[116px] font-mono"
        />

        <div className="relative flex-1 min-w-[200px] max-w-[380px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
          <input
            type="text"
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            placeholder={t('logs.searchPlaceholder')}
            className="h-8 w-full rounded-md border border-line bg-sunken pl-8 pr-2.5 font-mono text-xs text-text placeholder:text-text-faint"
          />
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
      </Panel>

      {/* Solid Virtualized SSE Log Stream (no backdrop-filter) */}
      <LogStream
        entries={filteredEntries}
        streamStatus={streamStatus}
        droppedCount={droppedCount}
        paused={paused}
        onTogglePause={() => setPaused((p) => !p)}
        onClickHost={(host) => navigate(`/connections?q=${encodeURIComponent(host)}`)}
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
        }}
      />
    </div>
  );
}
