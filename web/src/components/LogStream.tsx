import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown, ChevronDown, ChevronRight, Copy, Download, Pause, Play, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import type { LogEnvelope, LogLevel } from '../types';
import type { LogStreamStatus } from '../api';
import {
  cn,
  formatInlineDurationTokens,
  formatTimeShort,
  sanitizeHint,
} from '../lib/format';

export interface LogStreamProps {
  entries: LogEnvelope[];
  streamStatus: LogStreamStatus;
  droppedCount?: number;
  paused: boolean;
  onTogglePause: () => void;
  onClear?: () => void;
  onClickHost?: (host: string) => void;
  onClickGroup?: (group: string) => void;
  emptyHint?: string;
  className?: string;
}

const DOMAIN_TOKEN_RE =
  /\b([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+\.[a-z]{2,24})\b/gi;
const SKIP_EXTENSIONS = new Set([
  'yaml',
  'yml',
  'json',
  'jsonl',
  'db',
  'log',
  'txt',
  'exe',
  'ps1',
  'sh',
  'py',
  'go',
  'ts',
  'tsx',
  'js',
  'css',
  'html',
  'md',
]);

function renderInteractiveMessage(
  rawText: string,
  onClickHost?: (host: string) => void,
): ReactNode {
  const formatted = formatInlineDurationTokens(sanitizeHint(rawText));
  if (!onClickHost) return formatted;

  const nodes: ReactNode[] = [];
  let lastIndex = 0;
  DOMAIN_TOKEN_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = DOMAIN_TOKEN_RE.exec(formatted)) !== null) {
    const token = match[1];
    const tld = token.split('.').pop()?.toLowerCase() ?? '';
    if (SKIP_EXTENSIONS.has(tld)) continue;
    if (match.index > lastIndex) {
      nodes.push(formatted.slice(lastIndex, match.index));
    }
    nodes.push(
      <button
        key={`${match.index}-${token}`}
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          onClickHost(token);
        }}
        title={`在连接页筛选 ${token}`}
        className="font-mono text-text underline decoration-line-strong underline-offset-2 hover:text-accent hover:decoration-accent-border cursor-pointer"
      >
        {token}
      </button>,
    );
    lastIndex = match.index + token.length;
  }
  if (lastIndex === 0) return formatted;
  if (lastIndex < formatted.length) nodes.push(formatted.slice(lastIndex));
  return nodes;
}

const LEVEL_BADGE: Record<LogLevel, string> = {
  debug: 'bg-sunken text-text-faint border-line-subtle',
  info: 'bg-info-soft text-info border-info-border',
  warn: 'bg-warn-soft text-warn border-warn-border',
  error: 'bg-err-soft text-err border-err-border',
};

function statusText(status: LogStreamStatus): string {
  switch (status) {
    case 'open':
      return 'SSE 已连接';
    case 'connecting':
      return '连接中…';
    case 'reconnecting':
      return '重连中…';
    case 'closed':
    default:
      return '已断开';
  }
}

export function LogStream({
  entries,
  streamStatus,
  droppedCount = 0,
  paused,
  onTogglePause,
  onClear,
  onClickHost,
  onClickGroup,
  emptyHint = '当前筛选条件下暂无日志输出',
  className,
}: LogStreamProps) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const [pinnedToBottom, setPinnedToBottom] = useState(true);
  const [expandedIds, setExpandedIds] = useState<Set<number>>(() => new Set());

  const toggleExpanded = (id: number) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const rowVirtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollRef.current,
    getItemKey: (index) => entries[index]?.id ?? index,
    estimateSize: () => 30,
    overscan: 16,
  });

  // Never hijack scroll when user scrolled up or paused!
  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    setPinnedToBottom(distanceFromBottom < 48);
  };

  useEffect(() => {
    if (!paused && pinnedToBottom && entries.length > 0) {
      rowVirtualizer.scrollToIndex(entries.length - 1, { align: 'end' });
    }
  }, [entries.length, paused, pinnedToBottom, rowVirtualizer]);

  const jumpToBottom = () => {
    setPinnedToBottom(true);
    if (entries.length > 0) {
      rowVirtualizer.scrollToIndex(entries.length - 1, { align: 'end' });
    }
  };

  const toText = () =>
    entries
      .map(
        (e) =>
          `${e.ts} [${e.source}] [${e.level.toUpperCase()}] ${sanitizeHint(e.message)}`,
      )
      .join('\n');

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(toText());
      toast.success(`已复制 ${entries.length} 条日志`);
    } catch {
      toast.error('复制失败，请检查剪贴板权限');
    }
  };

  const handleExport = () => {
    const content = entries.map((e) => JSON.stringify(e)).join('\n');
    const blob = new Blob([content], { type: 'application/x-ndjson;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `starline-logs-${new Date().toISOString().replace(/[:.]/g, '-')}.jsonl`;
    a.click();
    URL.revokeObjectURL(url);
    toast.success(`已导出 ${entries.length} 条日志`);
  };

  return (
    <div
      className={cn(
        'relative flex flex-col rounded-xl border border-line bg-raised overflow-hidden min-w-0',
        className,
      )}
    >
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line-subtle px-3 py-2 bg-raised">
        <div className="flex flex-wrap items-center gap-2 text-micro">
          <span
            className={cn(
              'inline-flex items-center gap-1.5 h-5 rounded-full border px-2 font-medium',
              streamStatus === 'open'
                ? 'border-ok-border bg-ok-soft text-ok'
                : streamStatus === 'closed'
                  ? 'border-err-border bg-err-soft text-err'
                  : 'border-warn-border bg-warn-soft text-warn',
            )}
          >
            <span
              className={cn(
                'h-1.5 w-1.5 rounded-full',
                streamStatus === 'open'
                  ? 'bg-ok dot-pulse'
                  : streamStatus === 'closed'
                    ? 'bg-err'
                    : 'bg-warn',
              )}
            />
            {statusText(streamStatus)}
          </span>
          <span className="font-mono text-text-3 tabular-nums">
            共 {entries.length} 条
          </span>
          {droppedCount > 0 && (
            <span className="rounded-sm border border-warn-border bg-warn-soft px-1.5 py-0 font-mono text-warn tabular-nums">
              已丢弃 {droppedCount} 条旧帧
            </span>
          )}
          {!pinnedToBottom && !paused && (
            <span className="text-text-faint">已停止自动滚动（上滚保护中）</span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            onClick={onTogglePause}
            className={cn(
              'inline-flex items-center gap-1 h-7 rounded-md border px-2.5 text-micro font-medium cursor-pointer',
              paused
                ? 'border-warn-border bg-warn-soft text-warn'
                : 'border-line bg-sunken text-text-2 hover:text-text hover:border-line-strong',
            )}
          >
            {paused ? <Play className="h-3 w-3" /> : <Pause className="h-3 w-3" />}
            {paused ? '继续跟随' : '暂停'}
          </button>
          <button
            type="button"
            onClick={() => void handleCopy()}
            disabled={entries.length === 0}
            className="inline-flex items-center gap-1 h-7 rounded-md border border-line bg-sunken px-2.5 text-micro text-text-2 hover:text-text cursor-pointer disabled:opacity-45"
          >
            <Copy className="h-3 w-3" />
            复制
          </button>
          <button
            type="button"
            onClick={handleExport}
            disabled={entries.length === 0}
            className="inline-flex items-center gap-1 h-7 rounded-md border border-line bg-sunken px-2.5 text-micro text-text-2 hover:text-text cursor-pointer disabled:opacity-45"
          >
            <Download className="h-3 w-3" />
            导出 JSONL
          </button>
          {onClear && (
            <button
              type="button"
              onClick={onClear}
              disabled={entries.length === 0}
              className="inline-flex items-center gap-1 h-7 rounded-md border border-line bg-sunken px-2 text-micro text-text-2 hover:text-err hover:border-err-border cursor-pointer disabled:opacity-45"
              title="清空当前视图"
            >
              <Trash2 className="h-3 w-3" />
            </button>
          )}
        </div>
      </div>

      {/* Virtualized log viewport */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className="relative min-h-[340px] h-[clamp(360px,calc(100vh-290px),680px)] overflow-y-auto overscroll-contain bg-sunken font-mono text-micro"
      >
        {entries.length === 0 ? (
          <div className="flex h-full items-center justify-center text-xs text-text-3 font-sans">
            {emptyHint}
          </div>
        ) : (
          <div
            style={{
              height: `${rowVirtualizer.getTotalSize()}px`,
              width: '100%',
              position: 'relative',
            }}
          >
            {rowVirtualizer.getVirtualItems().map((virtualRow) => {
              const entry = entries[virtualRow.index];
              const isExpanded = expandedIds.has(entry.id);
              return (
                <div
                  key={entry.id}
                  data-index={virtualRow.index}
                  ref={rowVirtualizer.measureElement}
                  style={{
                    position: 'absolute',
                    top: 0,
                    left: 0,
                    width: '100%',
                    transform: `translateY(${virtualRow.start}px)`,
                  }}
                  className={cn(
                    'border-b border-line-subtle/60 px-3 py-1.5 hover:bg-hover/60',
                    entry.level === 'error' && 'bg-err-soft/25',
                    entry.level === 'warn' && 'bg-warn-soft/15',
                    isExpanded && 'bg-overlay/70',
                  )}
                >
                  <div
                    className="flex items-start gap-2 cursor-pointer"
                    onClick={() => {
                      if (window.getSelection()?.toString()) return;
                      toggleExpanded(entry.id);
                    }}
                  >
                    <button
                      type="button"
                      aria-expanded={isExpanded}
                      aria-label={isExpanded ? '收起日志详情' : '展开日志详情'}
                      onClick={(e) => {
                        e.stopPropagation();
                        toggleExpanded(entry.id);
                      }}
                      className="mt-0.5 shrink-0 text-text-faint hover:text-text cursor-pointer"
                    >
                      {isExpanded ? (
                        <ChevronDown className="h-3 w-3" />
                      ) : (
                        <ChevronRight className="h-3 w-3" />
                      )}
                    </button>
                    <span className="w-[64px] shrink-0 text-text-faint tabular-nums">
                      {formatTimeShort(entry.ts)}
                    </span>
                    <span
                      className={cn(
                        'inline-flex h-4 w-[48px] shrink-0 items-center justify-center rounded-sm border text-micro uppercase',
                        LEVEL_BADGE[entry.level] ?? LEVEL_BADGE.info,
                      )}
                    >
                      {entry.level}
                    </span>
                    <span className="w-[74px] shrink-0 text-text-3 cjk-truncate">
                      {entry.source}
                    </span>
                    <span className="min-w-0 flex-1 break-all text-text-2 leading-relaxed">
                      {renderInteractiveMessage(entry.message, onClickHost)}
                      {entry.group &&
                        (onClickGroup ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              onClickGroup(entry.group!);
                            }}
                            title={`在路由页查看策略组 ${entry.group}`}
                            className="ml-2 text-accent hover:underline underline-offset-2 cursor-pointer"
                          >
                            [{entry.group}]
                          </button>
                        ) : (
                          <span className="ml-2 text-accent">[{entry.group}]</span>
                        ))}
                    </span>
                  </div>
                  {isExpanded && (
                    <div className="mt-1.5 ml-5 rounded-md bg-canvas/80 px-2.5 py-2 space-y-1 text-micro text-text-3">
                      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                        <span className="tabular-nums">时间：{entry.ts}</span>
                        <span>来源：{entry.source}</span>
                        {entry.trace_id && <span>trace_id：{entry.trace_id}</span>}
                        {entry.conn_id && <span>conn_id：{entry.conn_id}</span>}
                        {entry.group && <span>策略组：{entry.group}</span>}
                      </div>
                      {entry.fields && Object.keys(entry.fields).length > 0 && (
                        <pre className="whitespace-pre-wrap break-all font-mono text-text-2 leading-relaxed">
                          {JSON.stringify(entry.fields, null, 2)}
                        </pre>
                      )}
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Floating scroll-to-bottom button */}
      {!pinnedToBottom && entries.length > 0 && (
        <button
          type="button"
          onClick={jumpToBottom}
          className="absolute bottom-4 right-4 z-popover inline-flex items-center gap-1.5 h-8 rounded-full border border-accent-border bg-overlay px-3 text-xs font-medium text-accent shadow-float hover:bg-selected cursor-pointer"
        >
          <ArrowDown className="h-3.5 w-3.5" />
          回到底部
        </button>
      )}
    </div>
  );
}
