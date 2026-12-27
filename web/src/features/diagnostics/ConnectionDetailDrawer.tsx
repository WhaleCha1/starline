import { useCallback, useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import {
  ArrowDown,
  ArrowUp,
  Check,
  Copy,
  ExternalLink,
  Network,
  X,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { Link } from 'react-router-dom';
import { websiteHost } from '../../lib/websiteHost';
import { processName } from '../rules/processName';
import { useI18n } from '../../i18n';
import type { ActiveConnection, ConnSession, RuleSourceLayer } from '../../types';
import {
  cn,
  detectOuterTunnel,
  formatBytes,
  formatCloseReasonSubtitle,
  formatDateTimeShort,
  formatDuration,
  isDirectChain,
  resolveCloseReason,
} from '../../lib/format';
import { SOURCE_LAYER_LABEL_KEYS, SOURCE_LAYER_TONE } from '../../lib/rules';
import { Badge, Button, GLOSSARY, HelpTip } from '../../components/ui';
import { formatRuleDisplay } from './useRuleStackMatcher';
import { extractQuickRuleDomain, QuickRuleButtons } from './connectionShared';
import { copyTextToClipboard } from './connectionExport';

export type ConnectionDetailSelection =
  | { kind: 'active'; conn: ActiveConnection; closedSnapshot?: boolean }
  | { kind: 'session'; session: ConnSession };

export interface ConnectionDetailDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  selection: ConnectionDetailSelection | null;
  elapsedMs: number;
  closing: boolean;
  proxyTarget: string;
  quickRulePendingRow: string | null;
  resolveLayer: (
    rule: string | undefined | null,
    rulePayload: string | undefined | null,
  ) => RuleSourceLayer | null;
  onAddQuickRule: (rowKey: string, domain: string, action: string) => void;
  onCloseConnection: (connId: string) => void;
  onOpenInRouting: (connId: string) => void;
}

type CopyField = 'host' | 'chain' | 'rule' | 'id';

function CopyMiniButton({
  copied,
  label,
  copiedText,
  copyText,
  onClick,
}: {
  copied: boolean;
  label: string;
  copiedText: string;
  copyText: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-label={label}
      title={label}
      className={cn(
        'inline-flex h-6 items-center gap-1 rounded-sm border px-1.5 text-micro font-medium transition-colors cursor-pointer shrink-0',
        copied
          ? 'border-ok-border bg-ok-soft/60 text-ok'
          : 'border-line-subtle bg-raised text-text-3 hover:border-line-strong hover:bg-hover hover:text-text',
      )}
    >
      {copied ? <Check className="h-3 w-3 shrink-0" /> : <Copy className="h-3 w-3 shrink-0" />}
      <span>{copied ? copiedText : copyText}</span>
    </button>
  );
}

export function ConnectionDetailDrawer({
  open,
  onOpenChange,
  selection,
  elapsedMs,
  closing,
  proxyTarget,
  quickRulePendingRow,
  resolveLayer,
  onAddQuickRule,
  onCloseConnection,
  onOpenInRouting,
}: ConnectionDetailDrawerProps) {
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);
  const [copiedField, setCopiedField] = useState<CopyField | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    setCopiedField(null);
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, [selection]);

  const handleCopy = useCallback(
    async (field: CopyField, value: string, label: string) => {
      const ok = await copyTextToClipboard(value);
      if (ok) {
        setCopiedField(field);
        if (copyTimerRef.current !== null) {
          window.clearTimeout(copyTimerRef.current);
        }
        copyTimerRef.current = window.setTimeout(() => setCopiedField(null), 1500);
        toast.success(pick(`已复制${label}`, `Copied ${label}`));
      } else {
        toast.error(pick(`复制${label}失败`, `Failed to copy ${label}`));
      }
    },
    [pick],
  );

  const isActive = selection?.kind === 'active';
  const activeClosed = selection?.kind === 'active' && Boolean(selection.closedSnapshot);
  const conn =
    selection?.kind === 'active'
      ? selection.conn
      : selection?.kind === 'session'
        ? selection.session
        : null;

  const hostDisplay = conn ? conn.host || `${conn.dst_ip}:${conn.dst_port}` : '';
  const chain = conn?.chain ?? [];
  const chainCopyText = chain.join(' › ');
  const isDirect = isDirectChain(chain);
  const tunnel = conn ? detectOuterTunnel(conn) : null;

  const routingConnId =
    selection?.kind === 'active'
      ? selection.conn.id
      : selection?.kind === 'session'
        ? selection.session.conn_id || selection.session.id
        : '';

  const liveDurationMs =
    selection?.kind === 'active'
      ? selection.conn.duration_ms + (activeClosed ? 0 : elapsedMs)
      : selection?.kind === 'session'
        ? selection.session.duration_ms
        : 0;

  const liveIdleMs =
    selection?.kind === 'active'
      ? selection.conn.idle_ms + (activeClosed ? 0 : elapsedMs)
      : selection?.kind === 'session'
        ? selection.session.idle_before_close_ms
        : 0;

  const idleDanger = isActive && !activeClosed && liveIdleMs >= 55_000 && liveIdleMs <= 66_000;
  const idleWarn = isActive && !activeClosed && liveIdleMs >= 45_000;

  const upBytes = conn?.up_bytes ?? 0;
  const downBytes = conn?.down_bytes ?? 0;
  const totalBytes = upBytes + downBytes;

  const ruleText = conn ? formatRuleDisplay(conn.rule, conn.rule_payload) : '—';
  const ruleLayer = conn ? resolveLayer(conn.rule, conn.rule_payload) : null;
  const quickRuleDomain = conn ? extractQuickRuleDomain(conn.host) : null;
  const website = websiteHost(conn?.host ?? '');
  const application = processName(conn?.process ?? '');
  const closeReason = selection?.kind === 'session' ? resolveCloseReason(selection.session) : null;
  const closeSubtitle =
    selection?.kind === 'session' && closeReason
      ? formatCloseReasonSubtitle(closeReason, selection.session)
      : '';

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed inset-y-0 right-0 z-drawer flex w-full max-w-[520px] flex-col border-l border-line starline-glass-overlay focus:outline-none"
        >
          {/* Header */}
          <div className="flex min-h-14 items-start justify-between gap-3 border-b border-line px-4 py-3 shrink-0">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-1.5">
                <Network className="h-4 w-4 text-accent shrink-0" aria-hidden="true" />
                <Dialog.Title
                  className="font-mono text-sm font-semibold text-text break-all leading-snug"
                  title={hostDisplay}
                >
                  {hostDisplay || pick('连接详情', 'Connection detail')}
                </Dialog.Title>
                {conn && (
                  <CopyMiniButton
                    copied={copiedField === 'host'}
                    label={pick('复制主机名', 'Copy host')}
                    copiedText={pick('已复制', 'Copied')}
                    copyText={pick('复制', 'Copy')}
                    onClick={() => void handleCopy('host', hostDisplay, pick('主机名', 'host'))}
                  />
                )}
              </div>

              {conn && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <Badge tone="neutral" size="xs" mono>
                    {conn.network}
                  </Badge>
                  {isActive ? (
                    activeClosed ? (
                      <Badge tone="neutral" size="xs" dot>
                        {pick('连接已关闭', 'Closed')}
                      </Badge>
                    ) : (
                      <Badge tone="ok" size="xs" dot>
                        {pick('活跃', 'Active')}
                      </Badge>
                    )
                  ) : closeReason === 'anomaly_drop' ? (
                    <Badge tone="err" size="xs" title={closeSubtitle} className="gap-1.5">
                      <span className="fail-cross scale-75 text-err" aria-hidden="true" />
                      {pick('异常中断', 'Anomaly drop')}
                    </Badge>
                  ) : closeReason === 'idle_recycle' ? (
                    <Badge tone="neutral" size="xs" title={closeSubtitle}>
                      {pick('空闲回收', 'Idle recycle')}
                    </Badge>
                  ) : (
                    <Badge tone="neutral" size="xs">
                      {pick('正常关闭', 'Normal close')}
                    </Badge>
                  )}

                  {tunnel?.isOuterTunnel && (
                    <Badge
                      tone={tunnel.hasCompatible ? 'warn' : 'neutral'}
                      size="xs"
                      title={tunnel.reason}
                    >
                      {tunnel.hasCompatible
                        ? pick('旧连接残留', 'Stale conn')
                        : pick('外层隧道', 'Outer tunnel')}
                      {tunnel.hasCompatible && (
                        <HelpTip
                          text={GLOSSARY.compatible.summary}
                          label={pick('旧连接残留（建议关闭重连）', 'Stale connection')}
                        />
                      )}
                    </Badge>
                  )}
                </div>
              )}
            </div>

            <Dialog.Close asChild>
              <button
                type="button"
                aria-label={pick('关闭详情面板', 'Close connection detail')}
                className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer shrink-0"
              >
                <X className="h-4 w-4" />
              </button>
            </Dialog.Close>
          </div>

          {/* Body */}
          {conn && (
            <div className="flex-1 overflow-y-auto overscroll-contain p-4 space-y-4">
              {/* Primary metrics */}
              <div className="grid grid-cols-2 gap-2.5">
                <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
                  <div className="text-micro text-text-3 cjk-label">
                    {t('connections.col.duration')}
                  </div>
                  <div
                    className={cn(
                      'mt-1 font-mono text-base font-semibold tabular-nums',
                      closeReason === 'anomaly_drop' ? 'text-drift' : 'text-text',
                    )}
                  >
                    {formatDuration(liveDurationMs)}
                  </div>
                </div>

                <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
                  <div className="text-micro text-text-3 cjk-label">
                    {isActive ? pick('静默时长', 'Idle') : pick('断前静默', 'Pre-close idle')}
                  </div>
                  <div
                    className={cn(
                      'mt-1 font-mono text-base font-semibold tabular-nums',
                      idleDanger ? 'text-drift' : idleWarn ? 'text-warn' : 'text-text',
                    )}
                  >
                    {formatDuration(liveIdleMs)}
                  </div>
                </div>

                <div className="col-span-2 rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
                  <div className="flex items-center justify-between gap-2 text-micro text-text-3 cjk-label">
                    <span>{pick('流量总计', 'Traffic total')}</span>
                    <span className="font-mono text-text-2 tabular-nums">
                      {formatBytes(totalBytes)}
                    </span>
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-4 font-mono text-sm tabular-nums">
                    <span className="inline-flex items-center gap-1 text-text">
                      <ArrowUp className="h-3.5 w-3.5 text-activity-upload shrink-0" />
                      <span className="text-text-3 text-micro">{pick('上传', 'Up')}</span>
                      <span>{formatBytes(upBytes)}</span>
                    </span>
                    <span className="inline-flex items-center gap-1 text-text">
                      <ArrowDown className="h-3.5 w-3.5 text-activity-download shrink-0" />
                      <span className="text-text-3 text-micro">{pick('下载', 'Down')}</span>
                      <span>{formatBytes(downBytes)}</span>
                    </span>
                  </div>
                </div>
              </div>

              {/* Endpoint / Process / Timestamps */}
              <div className="space-y-1.5">
                <div className="text-micro font-medium text-text-3 cjk-label">
                  {pick('连接信息', 'Connection metadata')}
                </div>
                <dl className="divide-y divide-line-subtle rounded-lg border border-line-subtle bg-sunken text-xs">
                  <div className="flex items-start justify-between gap-3 px-3 py-2">
                    <dt className="text-text-3 shrink-0">{pick('进程', 'Process')}</dt>
                    <dd className="font-mono text-text text-right break-all">
                      {conn.process || t('connections.grouped.unknownProcess')}
                    </dd>
                  </div>
                  <div className="flex items-start justify-between gap-3 px-3 py-2">
                    <dt className="text-text-3 shrink-0">{pick('主机', 'Host')}</dt>
                    <dd className="font-mono text-text text-right break-all">
                      {conn.host || '—'}
                    </dd>
                  </div>
                  <div className="flex items-start justify-between gap-3 px-3 py-2">
                    <dt className="text-text-3 shrink-0">{pick('目标地址', 'Destination')}</dt>
                    <dd className="font-mono text-text-2 text-right break-all tabular-nums">
                      {conn.dst_ip || '—'}
                      {conn.dst_port !== undefined && conn.dst_port !== '' ? `:${conn.dst_port}` : ''}
                    </dd>
                  </div>
                  <div className="flex items-start justify-between gap-3 px-3 py-2">
                    <dt className="text-text-3 shrink-0">{pick('建立时间', 'Opened')}</dt>
                    <dd
                      className="font-mono text-text-2 text-right tabular-nums"
                      title={conn.open_ts}
                    >
                      {formatDateTimeShort(conn.open_ts)}
                    </dd>
                  </div>
                  {selection?.kind === 'session' && (
                    <div className="flex items-start justify-between gap-3 px-3 py-2">
                      <dt className="text-text-3 shrink-0">{pick('关闭时间', 'Closed')}</dt>
                      <dd
                        className="font-mono text-text-2 text-right tabular-nums"
                        title={selection.session.close_ts}
                      >
                        {formatDateTimeShort(selection.session.close_ts)}
                      </dd>
                    </div>
                  )}
                  <div className="flex items-center justify-between gap-3 px-3 py-2">
                    <dt className="text-text-3 shrink-0">{pick('连接 ID', 'Conn ID')}</dt>
                    <dd className="inline-flex items-center gap-1.5 min-w-0">
                      <span
                        className="font-mono text-micro text-text-2 cjk-truncate max-w-[230px]"
                        title={routingConnId}
                      >
                        {routingConnId}
                      </span>
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopy('id', routingConnId, pick('连接 ID', 'connection ID'))
                        }
                        aria-label={pick('复制连接 ID', 'Copy connection ID')}
                        className="inline-flex h-5 w-5 items-center justify-center rounded-sm text-text-3 hover:bg-hover hover:text-text cursor-pointer shrink-0"
                      >
                        {copiedField === 'id' ? (
                          <Check className="h-3 w-3 text-ok" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                      </button>
                    </dd>
                  </div>
                </dl>
              </div>

              {/* Rule & Payload */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-micro font-medium text-text-3 cjk-label">
                    {pick('命中规则 / Payload', 'Matched rule / payload')}
                  </span>
                  <div className="flex items-center gap-1.5">
                    {ruleLayer && (
                      <Badge tone={SOURCE_LAYER_TONE[ruleLayer]} size="xs">
                        {t(SOURCE_LAYER_LABEL_KEYS[ruleLayer])}
                      </Badge>
                    )}
                    {ruleText !== '—' && (
                      <CopyMiniButton
                        copied={copiedField === 'rule'}
                        label={pick('复制规则', 'Copy rule')}
                        copiedText={pick('已复制', 'Copied')}
                        copyText={pick('复制', 'Copy')}
                        onClick={() => void handleCopy('rule', ruleText, pick('规则', 'rule'))}
                      />
                    )}
                  </div>
                </div>
                <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5 space-y-1.5">
                  <div className="font-mono text-xs text-text break-all">{ruleText}</div>
                  {conn.rule && (
                    <div className="flex flex-wrap gap-x-4 gap-y-1 text-micro text-text-3 font-mono">
                      <span>
                        type: <span className="text-text-2">{conn.rule}</span>
                      </span>
                      {conn.rule_payload && (
                        <span className="break-all">
                          payload: <span className="text-text-2">{conn.rule_payload}</span>
                        </span>
                      )}
                    </div>
                  )}
                  {(website || application) && (
                    <div className="flex flex-wrap gap-x-4 gap-y-2">
                      {website && (
                        <Link to="/rules" state={{ website }} className="inline-flex items-center gap-1 text-xs text-accent hover:underline">
                          {pick('为此网站指定线路', 'Choose a route for this website')}
                          <ExternalLink className="h-3 w-3" />
                        </Link>
                      )}
                      {application && (
                        <Link to="/rules" state={{ application }} className="inline-flex items-center gap-1 text-xs text-accent hover:underline">
                          {pick('为此应用指定线路', 'Choose a route for this app')}
                          <ExternalLink className="h-3 w-3" />
                        </Link>
                      )}
                    </div>
                  )}
                  {quickRuleDomain && (
                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-2">
                      <span className="text-micro text-text-3">
                        {pick('全局快捷规则（含子域名）', 'Global rules including subdomains')}
                      </span>
                      <QuickRuleButtons
                        rowKey={`drawer:${routingConnId}`}
                        domain={quickRuleDomain}
                        proxyTarget={proxyTarget}
                        pendingRow={quickRulePendingRow}
                        onAddQuickRule={onAddQuickRule}
                      />
                    </div>
                  )}
                </div>
              </div>

              {/* Full uncollapsed proxy chain */}
              <div className="space-y-1.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-micro font-medium text-text-3 cjk-label">
                    {pick(`完整代理链（${chain.length} 跳）`, `Full proxy chain (${chain.length} hops)`)}
                  </span>
                  {chain.length > 0 && (
                    <CopyMiniButton
                      copied={copiedField === 'chain'}
                      label={pick('复制代理链', 'Copy chain')}
                      copiedText={pick('已复制', 'Copied')}
                      copyText={pick('复制', 'Copy')}
                      onClick={() =>
                        void handleCopy('chain', chainCopyText, pick('代理链', 'chain'))
                      }
                    />
                  )}
                </div>

                <div className="rounded-lg border border-line-subtle bg-sunken px-3 py-2.5">
                  {chain.length === 0 ? (
                    <span className="text-xs text-text-faint">—</span>
                  ) : isDirect ? (
                    <Badge tone="neutral" size="sm" mono className="text-text-2">
                      DIRECT
                    </Badge>
                  ) : (
                    <ol className="space-y-1.5">
                      {chain.map((hop, idx) => {
                        const isTail = idx === chain.length - 1;
                        return (
                          <li
                            key={`${hop}-${idx}`}
                            className="flex items-start gap-2.5 text-xs min-w-0"
                          >
                            <span
                              className={cn(
                                'mt-0.5 inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-sm border font-mono text-micro tabular-nums',
                                isTail
                                  ? 'border-accent-border bg-accent-soft/60 text-accent font-semibold'
                                  : 'border-line-subtle bg-raised text-text-3',
                              )}
                            >
                              {idx + 1}
                            </span>
                            <div className="min-w-0 flex-1">
                              <span
                                className={cn(
                                  'font-mono break-all',
                                  isTail ? 'font-medium text-accent' : 'text-text-2',
                                )}
                              >
                                {hop}
                              </span>
                              {idx === 0 && chain.length > 1 && (
                                <span className="ml-2 text-micro text-text-faint">
                                  {pick('入口策略', 'Entry')}
                                </span>
                              )}
                              {isTail && (
                                <span className="ml-2 text-micro text-text-faint">
                                  {pick('最终出口', 'Egress')}
                                </span>
                              )}
                            </div>
                          </li>
                        );
                      })}
                    </ol>
                  )}
                </div>
              </div>
            </div>
          )}

          {/* Footer actions */}
          {conn && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line bg-raised px-4 py-3 shrink-0">
              {isActive ? (
                <Button
                  variant="danger"
                  size="sm"
                  loading={closing}
                  disabled={activeClosed}
                  onClick={() => onCloseConnection(conn.id)}
                >
                  <XCircle className="h-3.5 w-3.5" />
                  {activeClosed
                    ? pick('连接已关闭', 'Already closed')
                    : pick('中断此连接', 'Close connection')}
                </Button>
              ) : (
                <span className="text-micro text-text-faint">
                  {closeSubtitle || pick('历史会话记录（已关闭）', 'Historical closed session')}
                </span>
              )}

              <Button
                variant="secondary"
                size="sm"
                onClick={() => onOpenInRouting(routingConnId)}
              >
                <span>{pick('在完整路由视图打开', 'Open in full routing view')}</span>
                <ExternalLink className="h-3.5 w-3.5" />
              </Button>
            </div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
