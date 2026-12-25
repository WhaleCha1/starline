import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ColumnDef } from '@tanstack/react-table';
import { XCircle } from 'lucide-react';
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

export interface ActiveConnectionsTabProps {
  connections: ActiveConnection[];
  elapsedMs: number;
  loading: boolean;
  error: string | null;
  query: string;
  proxyTarget: string;
  quickRulePendingRow: string | null;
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
            {formatDuration(row.original.duration_ms + elapsedMs)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_ms',
        header: pick('静默', 'Idle'),
        meta: { align: 'right' },
        cell: ({ row }) => {
          const liveIdle = row.original.idle_ms + elapsedMs;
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
                aria-label={t('connections.closeOne')}
                className="h-6 px-1.5 hover:border-err-border hover:bg-err-soft hover:text-err"
              >
                <XCircle className="h-3 w-3" />
              </Button>
            </div>
          );
        },
      },
    ],
    [elapsedMs, closingId, resolveLayer, handleCloseOne, onAddQuickRule, pick, proxyTarget, quickRulePendingRow, t],
  );

  return (
    <>
      <DataTable<ActiveConnection>
        data={connections}
        columns={columns}
        getRowId={(r) => r.id}
        initialSorting={[{ id: 'duration_ms', desc: true }]}
        onRowClick={onRowClick}
        loading={loading}
        error={error}
        onRetry={onRefresh}
        emptyTitle={t('connections.empty')}
        emptyHint={pick(
          '流量建立后将按 1s 轮询更新持续与静默时长。',
          'Duration and idle counters refresh as new connections appear.',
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
    </>
  );
}
