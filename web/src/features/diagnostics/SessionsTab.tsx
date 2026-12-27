import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ColumnDef } from '@tanstack/react-table';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type { ConnSession, RuleSourceLayer, TimeWindow } from '../../types';
import {
  cn,
  formatBytes,
  formatCloseReasonSubtitle,
  formatDateTimeShort,
  formatDuration,
  resolveCloseReason,
} from '../../lib/format';
import { Badge, ChainBreadcrumb, DataTable } from '../../components/ui';
import { formatRuleDisplay } from './useRuleStackMatcher';
import {
  ConnectionHostCell,
  extractQuickRuleDomain,
  QuickRuleButtons,
  RuleLayerCell,
} from './connectionShared';

export function useSessionsData(
  isSessionsTab: boolean,
  windowRange: TimeWindow,
  query: string,
  cliffOnly: boolean,
  refreshTick: number,
) {
  const [sessions, setSessions] = useState<ConnSession[]>([]);
  const [sessionsTotalCount, setSessionsTotalCount] = useState<number | null>(null);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsError, setSessionsError] = useState<string | null>(null);

  // Eagerly fetch total_count for the History tab badge even before clicking it
  useEffect(() => {
    if (isSessionsTab) return;
    let cancelled = false;
    const ctrl = new AbortController();

    api
      .sessions(
        {
          window: windowRange,
          limit: 1,
        },
        ctrl.signal,
      )
      .then((res) => {
        if (cancelled) return;
        const count =
          typeof res.total_count === 'number'
            ? res.total_count
            : (res.sessions?.length ?? 0);
        setSessionsTotalCount(count);
      })
      .catch(() => {
        // leave previous badge count intact
      });

    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [isSessionsTab, windowRange, refreshTick]);

  useEffect(() => {
    if (!isSessionsTab) return;
    let cancelled = false;
    const ctrl = new AbortController();

    const fetchSessions = async () => {
      setSessionsLoading(true);
      try {
        const res = await api.sessions(
          {
            window: windowRange,
            host: query.trim() || undefined,
            cliff_only: cliffOnly,
            limit: 200,
          },
          ctrl.signal,
        );
        if (cancelled) return;
        setSessions(res.sessions ?? []);
        if (typeof res.total_count === 'number') {
          setSessionsTotalCount(res.total_count);
        } else {
          setSessionsTotalCount((res.sessions ?? []).length);
        }
        setSessionsError(null);
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        setSessionsError(err instanceof Error ? err.message : String(err));
      } finally {
        if (!cancelled) setSessionsLoading(false);
      }
    };

    const timer = window.setTimeout(() => void fetchSessions(), 160);
    return () => {
      cancelled = true;
      ctrl.abort();
      window.clearTimeout(timer);
    };
  }, [isSessionsTab, windowRange, query, cliffOnly, refreshTick]);

  return { sessions, sessionsTotalCount, sessionsLoading, sessionsError };
}

export interface SessionsTabProps {
  sessions: ConnSession[];
  totalCount?: number | null;
  loading: boolean;
  error: string | null;
  windowRange: TimeWindow;
  proxyTarget: string;
  quickRulePendingRow: string | null;
  selectedRowId?: string;
  resolveLayer: (rule: string | undefined | null, rulePayload: string | undefined | null) => RuleSourceLayer | null;
  onAddQuickRule: (rowKey: string, domain: string, action: string) => void;
  onRowClick: (session: ConnSession) => void;
  onRefresh: () => void;
}

export function SessionsTab({
  sessions,
  totalCount = null,
  loading,
  error,
  windowRange,
  proxyTarget,
  quickRulePendingRow,
  selectedRowId,
  resolveLayer,
  onAddQuickRule,
  onRowClick,
  onRefresh,
}: SessionsTabProps) {
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  const columns = useMemo<ColumnDef<ConnSession, unknown>[]>(
    () => [
      {
        accessorKey: 'close_ts',
        header: pick('关闭时间', 'Closed'),
        cell: ({ row }) => (
          <span className="font-mono text-text-3 whitespace-nowrap tabular-nums">
            {formatDateTimeShort(row.original.close_ts)}
          </span>
        ),
      },
      {
        accessorKey: 'host',
        header: t('connections.col.host'),
        cell: ({ row }) => (
          <ConnectionHostCell
            conn={row.original}
            minWidthClass="min-w-[140px]"
            maxWidthClass="max-w-[240px]"
            pick={pick}
          />
        ),
      },
      {
        accessorKey: 'cliff_bucket',
        header: t('common.status'),
        cell: ({ row }) => {
          const s = row.original;
          const reason = resolveCloseReason(s);
          const subtitle = formatCloseReasonSubtitle(reason, s, locale);
          if (reason === 'anomaly_drop') {
            return (
              <Badge
                tone="err"
                size="xs"
                className="gap-1.5 rounded-full px-2"
                title={subtitle}
              >
                <span className="fail-cross scale-75 text-err" aria-hidden="true" />
                {pick('异常中断', 'Anomaly drop')}
              </Badge>
            );
          }
          if (reason === 'idle_recycle' || reason === 'suspected_timeout') {
            return (
              <Badge
                tone="neutral"
                size="xs"
                className="rounded-full px-2"
                title={subtitle}
              >
                {reason === 'suspected_timeout' ? t('diag.kpi.suspectedCount') : t('diag.kpi.recycleCount')}
              </Badge>
            );
          }
          return (
            <span className="text-micro text-text-faint">
              {pick('正常关闭', 'Normal close')}
            </span>
          );
        },
      },
      {
        accessorKey: 'duration_ms',
        header: t('connections.col.duration'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span
            className={cn(
              'font-mono tabular-nums whitespace-nowrap',
              resolveCloseReason(row.original) === 'anomaly_drop'
                ? 'text-drift font-medium'
                : 'text-text',
            )}
          >
            {formatDuration(row.original.duration_ms)}
          </span>
        ),
      },
      {
        accessorKey: 'idle_before_close_ms',
        header: pick('断前静默', 'Pre-close idle'),
        meta: { align: 'right' },
        cell: ({ row }) => (
          <span className="font-mono tabular-nums text-text-2 whitespace-nowrap">
            {formatDuration(row.original.idle_before_close_ms)}
          </span>
        ),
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
        cell: ({ row }) => (
          <div className="min-w-[160px] max-w-[240px]">
            <ChainBreadcrumb chain={row.original.chain} />
          </div>
        ),
      },
      {
        id: 'traffic',
        header: `${t('connections.col.traffic')} (↑/↓)`,
        accessorFn: (s) => s.up_bytes + s.down_bytes,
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
        id: 'quick_rule',
        header: t('connections.col.quickRule'),
        enableSorting: false,
        meta: { align: 'right' },
        cell: ({ row }) => {
          const s = row.original;
          const domain = extractQuickRuleDomain(s.host);
          if (!domain) {
            return (
              <span
                className="text-micro text-text-faint"
                title={t('connections.quickRule.noDomain')}
              >
                —
              </span>
            );
          }
          return (
            <QuickRuleButtons
              rowKey={`session:${s.id}-${s.close_ts}`}
              domain={domain}
              proxyTarget={proxyTarget}
              pendingRow={quickRulePendingRow}
              onAddQuickRule={onAddQuickRule}
            />
          );
        },
      },
    ],
    [locale, onAddQuickRule, pick, proxyTarget, quickRulePendingRow, resolveLayer, t],
  );

  const isTruncated = typeof totalCount === 'number' && totalCount > sessions.length;

  return (
    <div className="space-y-2 min-w-0">
      {isTruncated && (
        <div
          role="status"
          className="rounded-lg border border-info-border bg-info-soft/50 px-3 py-2 text-xs text-info tabular-nums"
        >
          {t('connections.sessions.truncated', {
            shown: sessions.length,
            total: totalCount,
          })}
        </div>
      )}
      <DataTable<ConnSession>
        data={sessions}
        columns={columns}
        getRowId={(s) => `${s.id}-${s.close_ts}`}
        selectedRowId={selectedRowId}
        initialSorting={[{ id: 'close_ts', desc: true }]}
        onRowClick={onRowClick}
        loading={loading}
        error={error}
        onRetry={onRefresh}
        emptyTitle={pick('当前筛选条件下暂无历史会话', 'No history sessions match current filters')}
        emptyHint={pick(
          `时间窗口：${windowRange} · 连接关闭后自动记录至本地历史数据。`,
          `Window: ${windowRange} · Closed connections are recorded locally.`,
        )}
        rowClassName={(s) =>
          resolveCloseReason(s) === 'anomaly_drop'
            ? 'bg-drift-soft/35 hover:bg-drift-soft/60'
            : undefined
        }
        maxHeightClass="max-h-[640px]"
      />
    </div>
  );
}
