import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ColumnDef } from '@tanstack/react-table';
import { Download, Pause, Play, XCircle } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type { ActiveConnection, CloseConnectionsScope, RuleSourceLayer } from '../../types';
import { cn, formatBytes, formatDuration, isDirectChain } from '../../lib/format';
import { Badge, Button, ChainBreadcrumb, ConfirmAction, DataTable } from '../../components/ui';
import { formatRuleDisplay } from './useRuleStackMatcher';
import {
  ConnectionHostCell,
  extractQuickRuleDomain,
  QuickRuleButtons,
  RuleLayerCell,
} from './connectionShared';
import { exportConnections } from './connectionExport';

export interface ActiveConnectionsTabProps {
  connections: ActiveConnection[];
  elapsedMs: number;
  loading: boolean;
  error: string | null;
  query: string;
  proxyTarget: string;
  quickRulePendingRow: string | null;
  selectedRowId?: string;
  resolveLayer: (rule: string | undefined | null, rulePayload: string | undefined | null) => RuleSourceLayer | null;
  onAddQuickRule: (rowKey: string, domain: string, action: string) => void;
  onRowClick: (conn: ActiveConnection) => void;
  onRefresh: () => void;
  bulkScope: CloseConnectionsScope;
  bulkOpen: boolean;
  onBulkOpenChange: (open: boolean) => void;
}

export function ActiveConnectionsTab({
  connections,
  elapsedMs,
  loading,
  error,
  query,
  proxyTarget,
  quickRulePendingRow,
  selectedRowId,
  resolveLayer,
  onAddQuickRule,
  onRowClick,
  onRefresh,
  bulkScope,
  bulkOpen,
  onBulkOpenChange,
}: ActiveConnectionsTabProps) {
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  const [closingId, setClosingId] = useState<string | null>(null);
  const [bulkPreviewCount, setBulkPreviewCount] = useState<number | null>(null);
  const [bulkLoadingPreview, setBulkLoadingPreview] = useState(false);
  const [bulkPending, setBulkPending] = useState(false);
  const [bulkError, setBulkError] = useState<string | null>(null);
  const [frozenSnapshot, setFrozenSnapshot] = useState<{
    connections: ActiveConnection[];
    elapsedMs: number;
    capturedCount: number;
  } | null>(null);

  const isPaused = frozenSnapshot !== null;
  const displayedConnections = isPaused ? frozenSnapshot.connections : connections;
  const displayedElapsedMs = isPaused ? frozenSnapshot.elapsedMs : elapsedMs;
  const pendingDiffCount = useMemo(() => {
    if (!frozenSnapshot) return 0;
    const prevIds = new Set(frozenSnapshot.connections.map((c) => c.id));
    const liveIds = new Set(connections.map((c) => c.id));
    let changed = 0;
    for (const c of connections) {
      if (!prevIds.has(c.id)) changed += 1;
    }
    for (const c of frozenSnapshot.connections) {
      if (!liveIds.has(c.id)) changed += 1;
    }
    return changed;
  }, [frozenSnapshot, connections]);

  const togglePause = useCallback(() => {
    setFrozenSnapshot((prev) => {
      if (prev) return null;
      return {
        connections,
        elapsedMs,
        capturedCount: connections.length,
      };
    });
  }, [connections, elapsedMs]);

  // Run dry_run preview whenever the bulk close dialog opens
  useEffect(() => {
    if (!bulkOpen) return;
    let cancelled = false;
    const val = bulkScope === 'all' ? undefined : query.trim();

    setBulkError(null);
    setBulkPreviewCount(null);
    setBulkLoadingPreview(true);

    api
      .closeConnections({
        scope: bulkScope,
        value: val,
        dry_run: true,
      })
      .then((preview) => {
        if (!cancelled) setBulkPreviewCount(preview.matched_count);
      })
      .catch((err) => {
        if (!cancelled) setBulkError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        if (!cancelled) setBulkLoadingPreview(false);
      });

    return () => {
      cancelled = true;
    };
  }, [bulkOpen, bulkScope, query]);

  const handleCloseOne = useCallback(
    async (id: string) => {
      setClosingId(id);
      try {
        await api.closeConnection(id);
        setFrozenSnapshot((prev) =>
          prev
            ? {
                ...prev,
                connections: prev.connections.filter((c) => c.id !== id),
              }
            : null,
        );
        toast.success(pick('已中断该连接', 'Connection closed'));
        onRefresh();
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(pick(`中断失败：${msg}`, `Failed to close: ${msg}`), {
          duration: 8000,
        });
      } finally {
        setClosingId(null);
      }
    },
    [onRefresh, pick],
  );

  const executeBulkClose = async () => {
    setBulkPending(true);
    setBulkError(null);
    try {
      const res = await api.closeConnections({
        scope: bulkScope,
        value: bulkScope === 'all' ? undefined : query.trim(),
        confirm: bulkScope === 'all' ? 'close_all' : undefined,
      });
      const closed = res.closed_count ?? res.matched_count;
      toast.success(pick(`已关闭 ${closed} 条连接`, `Closed ${closed} connection(s)`));
      onBulkOpenChange(false);
      onRefresh();
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setBulkError(msg);
      toast.error(pick(`批量关闭失败：${msg}`, `Bulk close failed: ${msg}`), {
        duration: 8000,
      });
    } finally {
      setBulkPending(false);
    }
  };

  const handleExport = useCallback(
    (format: 'csv' | 'json') => {
      if (displayedConnections.length === 0) return;
      try {
        const count = exportConnections(displayedConnections, displayedElapsedMs, format);
        toast.success(
          pick(
            `已导出 ${count} 条可见连接（${format.toUpperCase()}）`,
            `Exported ${count} visible connection(s) as ${format.toUpperCase()}`,
          ),
        );
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        toast.error(pick(`导出失败：${msg}`, `Export failed: ${msg}`));
      }
    },
    [displayedConnections, displayedElapsedMs, pick],
  );

  const columns = useMemo<ColumnDef<ActiveConnection, unknown>[]>(
    () => [
      {
        accessorKey: 'host',
        header: t('connections.col.host'),
        cell: ({ row }) => (
          <ConnectionHostCell
            conn={row.original}
            minWidthClass="min-w-[150px]"
            maxWidthClass="max-w-[260px]"
            pick={pick}
          />
        ),
      },
      {
        accessorKey: 'network',
        header: t('connections.col.network'),
        cell: ({ row }) => (
          <Badge tone="neutral" size="xs" mono>
            {row.original.network}
          </Badge>
        ),
      },
      {
        accessorKey: 'duration_ms',
        header: t('connections.col.duration'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text whitespace-nowrap">
            {formatDuration(row.original.duration_ms + displayedElapsedMs)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_ms',
        header: pick('静默', 'Idle'),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const liveIdle = row.original.idle_ms + displayedElapsedMs;
          const danger = liveIdle >= 55_000 && liveIdle <= 66_000;
          const warn = liveIdle >= 45_000;
          return (
            <span
              className={cn(
                'font-mono tabular-nums whitespace-nowrap',
                danger ? 'text-drift font-medium' : warn ? 'text-warn' : 'text-text-3',
              )}
            >
              {formatDuration(liveIdle)}
            </span>
          );
        },
      },
      {
        id: 'rule',
        header: t('connections.col.rule'),
        accessorFn: (c) => formatRuleDisplay(c.rule, c.rule_payload),
        cell: ({ row }) => {
          const c = row.original;
          return (
            <RuleLayerCell
              rule={c.rule}
              rulePayload={c.rule_payload}
              layer={resolveLayer(c.rule, c.rule_payload)}
            />
          );
        },
      },
      {
        id: 'chain',
        header: t('connections.col.chains'),
        enableSorting: false,
        cell: ({ row }) => {
          const direct = isDirectChain(row.original.chain);
          return direct ? (
            <Badge tone="neutral" size="xs" mono className="text-text-faint">
              DIRECT
            </Badge>
          ) : (
            <div className="min-w-[160px] max-w-[260px]">
              <ChainBreadcrumb chain={row.original.chain} />
            </div>
          );
        },
      },
      {
        id: 'traffic',
        header: `${t('connections.col.traffic')} (↑/↓)`,
        accessorFn: (c) => c.up_bytes + c.down_bytes,
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono text-text-2 tabular-nums whitespace-nowrap">
            <span className="text-text-faint">↑</span>
            {formatBytes(row.original.up_bytes)}{' '}
            <span className="text-text-faint">/ ↓</span>
            {formatBytes(row.original.down_bytes)}
          </span>
        ),
      },
      {
        id: 'actions',
        header: t('connections.col.quickRule'),
        enableSorting: false,
        meta: { align: 'right' },
        cell: ({ row }) => {
          const c = row.original;
          const domain = extractQuickRuleDomain(c.host);
          return (
            <div className="inline-flex items-center justify-end gap-1.5">
              {domain && (
                <QuickRuleButtons
                  rowKey={`active:${c.id}`}
                  domain={domain}
                  proxyTarget={proxyTarget}
                  pendingRow={quickRulePendingRow}
                  onAddQuickRule={onAddQuickRule}
                />
              )}
              <Button
                variant="secondary"
                size="xs"
                disabled={closingId === c.id}
                onClick={(e) => {
                  e.stopPropagation();
                  void handleCloseOne(c.id);
                }}
                title={pick('中断此连接', 'Close this connection')}
                aria-label={`${t('connections.closeOne')}: ${c.host || `${c.dst_ip}:${c.dst_port}`}`}
                className="h-6 px-1.5 hover:border-err-border hover:bg-err-soft hover:text-err"
              >
                <XCircle className="h-3 w-3" />
              </Button>
            </div>
          );
        },
      },
    ],
    [displayedElapsedMs, closingId, resolveLayer, handleCloseOne, onAddQuickRule, pick, proxyTarget, quickRulePendingRow, t],
  );

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 text-xs text-text-3">
          <Button
            variant={isPaused ? 'primary' : 'secondary'}
            size="xs"
            aria-pressed={isPaused}
            onClick={togglePause}
            className="h-7 px-2.5"
          >
            {isPaused ? (
              <>
                <Play className="h-3 w-3" />
                {pick('恢复刷新', 'Resume')}
              </>
            ) : (
              <>
                <Pause className="h-3 w-3" />
                {pick('暂停快照', 'Pause')}
              </>
            )}
          </Button>
          {isPaused ? (
            <Badge tone="warn" size="xs" mono>
              {pendingDiffCount > 0
                ? pick(
                    `已冻结 ${displayedConnections.length} 条 · ${pendingDiffCount} 项待更新`,
                    `Frozen ${displayedConnections.length} · ${pendingDiffCount} pending`,
                  )
                : pick(
                    `已冻结 ${displayedConnections.length} 条 · 等待新变化`,
                    `Frozen ${displayedConnections.length} · No changes yet`,
                  )}
            </Badge>
          ) : (
            <span className="text-micro text-text-faint tabular-nums">
              {pick('实时事件与 3s 轮询自动更新', 'Live events & 3s polling')}
            </span>
          )}
        </div>

        <div
          className="inline-flex items-center gap-1 shrink-0"
          role="group"
          aria-label={pick('导出当前可见连接', 'Export visible connections')}
        >
          <Button
            variant="secondary"
            size="xs"
            disabled={displayedConnections.length === 0}
            onClick={() => handleExport('csv')}
            title={pick(
              `导出当前筛选结果（${displayedConnections.length} 条）为 CSV（已转义公式注入）`,
              `Export ${displayedConnections.length} visible row(s) to CSV (formula-safe)`,
            )}
            className="h-7 px-2"
          >
            <Download className="h-3 w-3" />
            <span>{pick('导出 CSV', 'CSV')}</span>
          </Button>
          <Button
            variant="secondary"
            size="xs"
            disabled={displayedConnections.length === 0}
            onClick={() => handleExport('json')}
            title={pick(
              `导出当前筛选结果（${displayedConnections.length} 条）为 JSON`,
              `Export ${displayedConnections.length} visible row(s) to JSON`,
            )}
            className="h-7 px-2"
          >
            <Download className="h-3 w-3" />
            <span>{pick('导出 JSON', 'JSON')}</span>
          </Button>
        </div>
      </div>

      <DataTable<ActiveConnection>
        data={displayedConnections}
        columns={columns}
        getRowId={(r) => r.id}
        selectedRowId={selectedRowId}
        initialSorting={[{ id: 'duration_ms', desc: true }]}
        onRowClick={onRowClick}
        loading={loading}
        error={error}
        onRetry={onRefresh}
        emptyTitle={t('connections.empty')}
        emptyHint={pick(
          '流量建立后将随实时事件与 3s 轮询自动更新持续与静默时长。',
          'Duration and idle counters refresh via live events and 3s polling as connections appear.',
        )}
        maxHeightClass="max-h-[640px]"
      />

      {/* Scoped Bulk Close ConfirmAction with dry_run count */}
      <ConfirmAction
        open={bulkOpen}
        onOpenChange={onBulkOpenChange}
        title={
          bulkScope === 'all'
            ? pick('关闭全部活跃连接', 'Close all active connections')
            : pick(`批量关闭匹配连接（${bulkScope}）`, `Close matched connections (${bulkScope})`)
        }
        tone={bulkScope === 'all' ? 'danger' : 'warn'}
        confirmWord={bulkScope === 'all' ? 'close_all' : undefined}
        confirmLabel={
          bulkScope === 'all'
            ? pick('确认全部关闭', 'Close all')
            : pick('确认关闭', 'Confirm close')
        }
        pending={bulkPending}
        error={bulkError}
        description={
          bulkLoadingPreview ? (
            <span>
              {pick('正在执行 dry_run 预演统计影响范围…', 'Running dry-run preview…')}
            </span>
          ) : (
            <span>
              {pick('预演命中 ', 'Preview matched ')}
              <span className="font-mono font-semibold text-text tabular-nums">
                {bulkPreviewCount ?? '—'}
              </span>
              {pick(' 条活跃连接', ' active connection(s)')}
              {bulkScope !== 'all' ? (
                <>
                  {pick('（条件：', ' (filter: ')}
                  <span className="font-mono text-accent">{query.trim()}</span>
                  {pick('）', ')')}
                </>
              ) : null}
              {pick('。', '.')}
            </span>
          )
        }
        impact={
          bulkScope === 'all'
            ? pick(
                '所有进行中的长连接（含 AI 流式请求与下载）将被立即中断，客户端需自行重连。',
                'All active long connections (including streaming requests and downloads) will be terminated immediately.',
              )
            : pick(
                '仅关闭命中当前筛选条件的活跃连接，不影响其他会话。',
                'Only active connections matching the current filter will be closed.',
              )
        }
        onConfirm={executeBulkClose}
      />
    </div>
  );
}
