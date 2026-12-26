import { useCallback, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import {
  AlertTriangle,
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ListFilter,
  Play,
} from 'lucide-react';
import { api } from '../../api';
import { useI18n } from '../../i18n';
import type { RuleDiff, RuleMatchResult } from '../../types';
import { cn } from '../../lib/format';
import {
  SOURCE_LAYER_LABEL_KEYS,
  SOURCE_LAYER_TONE,
  isTerminalProxy,
} from '../../lib/rules';
import {
  Badge,
  Button,
  ChainBreadcrumb,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../../components/ui';
import { getRuleTypeHint } from './ruleMeta';

const SIM_NETWORK_OPTIONS = [
  { value: 'tcp', label: 'tcp' },
  { value: 'udp', label: 'udp' },
] as const;

export interface RulesSimulateTabProps {
  hostFilterChips?: string[];
  onDiffUpdate?: (ruleDiff: RuleDiff | null, diffCount: number | null) => void;
}

export function RulesSimulateTab({
  hostFilterChips,
  onDiffUpdate,
}: RulesSimulateTabProps) {
  const navigate = useNavigate();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  const [simTarget, setSimTarget] = useState('');
  const [simPort, setSimPort] = useState('443');
  const [simNetwork, setSimNetwork] = useState<'tcp' | 'udp'>('tcp');
  const [simResult, setSimResult] = useState<RuleMatchResult | null>(null);
  const [simPending, setSimPending] = useState(false);
  const [simError, setSimError] = useState<string | null>(null);
  const [skippedOpen, setSkippedOpen] = useState(false);

  const quickPickChips = useMemo(
    () =>
      Array.from(
        new Set((hostFilterChips ?? []).map((h) => h.trim()).filter(Boolean)),
      ),
    [hostFilterChips],
  );

  const handleSimulate = async (overrideTarget?: string) => {
    const target = (overrideTarget ?? simTarget).trim();
    if (!target) return;
    if (overrideTarget !== undefined) setSimTarget(target);
    setSimPending(true);
    setSimError(null);
    setSkippedOpen(false);
    try {
      const res = await api.matchRule({
        target,
        port: simPort.trim() || undefined,
        network: simNetwork,
      });
      setSimResult(res);
      onDiffUpdate?.(
        res.rule_diff ?? null,
        typeof res.live_vs_repo_rule_diff === 'number' ? res.live_vs_repo_rule_diff : null,
      );
    } catch (err) {
      setSimError(err instanceof Error ? err.message : String(err));
    } finally {
      setSimPending(false);
    }
  };

  const exitNode =
    simResult?.chain && simResult.chain.length > 0
      ? simResult.chain[simResult.chain.length - 1]
      : '';

  return (
    <Panel className="h-auto gap-3" padding="md">
      <PanelHeader
        icon={<ListFilter className="h-4 w-4" />}
        title={pick('域名路由模拟（零 DNS 副作用）', 'Domain route simulator (no DNS side effects)')}
        actions={
          <span className="text-micro text-text-3">
            {pick('前置规则需运行时 DNS/IP 时降级为 ', 'Falls back to ')}
            <span className="font-mono text-warn">ambiguous</span>
            {pick('（无法离线确定）', ' when earlier rules need runtime DNS/IP')}
          </span>
        }
      />

      <form
        onSubmit={(e) => {
          e.preventDefault();
          void handleSimulate();
        }}
        className="flex flex-wrap items-center gap-2"
      >
        <input
          type="text"
          value={simTarget}
          onChange={(e) => setSimTarget(e.target.value)}
          placeholder={t('rules.simPlaceholder')}
          className="h-8 flex-1 min-w-[240px] rounded-md border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
        />
        <input
          type="text"
          value={simPort}
          onChange={(e) => setSimPort(e.target.value)}
          placeholder={pick('端口', 'Port')}
          aria-label={pick('目标端口', 'Destination port')}
          className="h-8 w-20 rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text"
        />
        <SegmentedSwitch<'tcp' | 'udp'>
          value={simNetwork}
          onChange={setSimNetwork}
          ariaLabel={pick('协议', 'Protocol')}
          size="sm"
          options={SIM_NETWORK_OPTIONS}
          className="h-8 font-mono"
        />
        <Button
          type="submit"
          variant="primary"
          size="sm"
          disabled={simPending || !simTarget.trim()}
        >
          <Play className="h-3 w-3" />
          {simPending ? pick('模拟中…', 'Simulating…') : t('rules.simBtn')}
        </Button>
      </form>

      {quickPickChips.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-micro text-text-faint shrink-0">
            {pick('快捷测试：', 'Quick test:')}
          </span>
          {quickPickChips.map((chip) => {
            const active = simTarget.trim() === chip;
            return (
              <button
                key={chip}
                type="button"
                onClick={() => void handleSimulate(chip)}
                className={cn(
                  'h-6 rounded-sm border px-2 font-mono text-micro transition-colors cursor-pointer whitespace-nowrap max-w-[260px] truncate',
                  active
                    ? 'border-accent-border bg-accent-soft text-accent font-medium'
                    : 'border-line-subtle bg-sunken text-text-2 hover:bg-overlay hover:text-text',
                )}
                title={chip}
              >
                {chip}
              </button>
            );
          })}
        </div>
      )}

      {simError && (
        <div className="rounded-md bg-err-soft px-3 py-2 text-xs text-err">
          {pick(`模拟失败：${simError}`, `Simulation failed: ${simError}`)}
        </div>
      )}

      {simResult && (
        <div className="rounded-lg bg-sunken p-3.5 space-y-3 text-xs">
          {/* Status header */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <Badge
                tone={
                  simResult.exact
                    ? 'ok'
                    : simResult.confidence === 'ambiguous'
                      ? 'warn'
                      : 'neutral'
                }
                mono
                size="xs"
              >
                {simResult.exact ? (
                  <CheckCircle2 className="h-3 w-3" />
                ) : (
                  <AlertTriangle className="h-3 w-3" />
                )}
                {simResult.confidence}
              </Badge>
              {simResult.rule?.source_layer && (
                <Badge tone={SOURCE_LAYER_TONE[simResult.rule.source_layer]} size="xs">
                  {t(SOURCE_LAYER_LABEL_KEYS[simResult.rule.source_layer])}
                </Badge>
              )}
              {simResult.explanation && (
                <span className="text-micro text-text-2">{simResult.explanation}</span>
              )}
            </div>
            <span className="font-mono text-micro text-text-faint">
              source: {simResult.source ?? 'live'}
            </span>
          </div>

          {/* 4-step visual match flow */}
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-[minmax(0,1.45fr)_auto_minmax(0,1.5fr)_auto_minmax(0,0.9fr)_auto_minmax(0,0.9fr)] gap-2 items-stretch">
            {/* Step 1: Input Target */}
            <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
              <div className="text-micro text-text-faint">
                {pick('1. 输入目标', '1. Target')}
              </div>
              <div
                className={cn(
                  'font-mono text-text cjk-truncate',
                  simResult.target.length > 28 ? 'text-micro' : 'text-xs',
                )}
                title={simResult.target}
              >
                {simResult.target}
              </div>
              <div className="font-mono text-micro text-text-3">
                {(simResult.network || simNetwork).toUpperCase()} · :{simResult.port || simPort || '443'}
              </div>
            </div>

            <div className="hidden lg:flex items-center text-text-faint shrink-0">
              <ArrowRight className="h-3.5 w-3.5" />
            </div>

            {/* Step 2: Matched Rule */}
            <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
              <div className="flex items-center gap-1.5 text-micro text-text-faint">
                <span>{`2. ${t('rules.simResult')}`}</span>
                {simResult.rule && (
                  <span className="font-mono">#{simResult.rule.index}</span>
                )}
              </div>
              {simResult.rule ? (
                <>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <Badge
                      tone="accent"
                      mono
                      size="xs"
                      title={getRuleTypeHint(simResult.rule.type, locale)}
                    >
                      {simResult.rule.type}
                    </Badge>
                  </div>
                  <div
                    className="font-mono text-micro text-text break-all"
                    title={simResult.rule.payload}
                  >
                    {simResult.rule.payload || pick('（兜底匹配）', '(Fallback match)')}
                  </div>
                </>
              ) : (
                <div className="text-micro text-text-faint">{t('rules.simNoMatch')}</div>
              )}
            </div>

            <div className="hidden lg:flex items-center text-text-faint shrink-0">
              <ArrowRight className="h-3.5 w-3.5" />
            </div>

            {/* Step 3: Target Group */}
            <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
              <div className="text-micro text-text-faint">
                {pick('3. 目标策略组', '3. Target group')}
              </div>
              {simResult.rule?.proxy ? (
                !isTerminalProxy(simResult.rule.proxy) ? (
                  <button
                    type="button"
                    onClick={() =>
                      navigate(`/proxies?group=${encodeURIComponent(simResult.rule!.proxy)}`)
                    }
                    className="group/grp inline-flex items-center gap-1 max-w-full font-mono text-xs font-medium text-accent hover:underline cursor-pointer"
                  >
                    <span className="cjk-truncate">{simResult.rule.proxy}</span>
                    <ArrowUpRight className="h-3 w-3 shrink-0" />
                  </button>
                ) : (
                  <div className="font-mono text-xs font-medium text-text-2">
                    {simResult.rule.proxy}
                  </div>
                )
              ) : (
                <div className="text-micro text-text-faint">—</div>
              )}
              <div className="text-micro text-text-3">
                {simResult.rule?.proxy && !isTerminalProxy(simResult.rule.proxy)
                  ? pick('点击跳转线路页', 'Open in Proxies')
                  : pick('终端动作', 'Terminal action')}
              </div>
            </div>

            <div className="hidden lg:flex items-center text-text-faint shrink-0">
              <ArrowRight className="h-3.5 w-3.5" />
            </div>

            {/* Step 4: Exit Node */}
            <div className="min-w-0 rounded-md bg-canvas/80 px-3 py-2 space-y-0.5">
              <div className="text-micro text-text-faint">
                {pick('4. 当前出口节点', '4. Exit node')}
              </div>
              <div
                className="font-mono text-xs font-medium text-text cjk-truncate"
                title={exitNode || undefined}
              >
                {exitNode || '—'}
              </div>
              <div className="text-micro text-text-3">
                {simResult.chain && simResult.chain.length > 0
                  ? pick(`共 ${simResult.chain.length} 跳`, `${simResult.chain.length} hop(s)`)
                  : pick('暂无实时链路', 'No live chain')}
              </div>
            </div>
          </div>

          {simResult.chain && simResult.chain.length > 2 && (
            <div className="flex items-center gap-2 pt-0.5">
              <span className="text-micro text-text-3 shrink-0">
                {pick('完整链路', 'Full chain')}
              </span>
              <ChainBreadcrumb chain={simResult.chain} />
            </div>
          )}

          {simResult.confidence === 'ambiguous' && (
            <div className="rounded-md bg-warn-soft/50 border-l-2 border-warn px-3 py-1.5 text-micro text-text-2">
              <span className="font-medium text-warn">
                {pick('为何是 ambiguous：', 'Why ambiguous: ')}
              </span>
              {pick(
                '离线模拟不查 DNS，命中前若有 IP/RuleSet 规则无法断定；下方实网对照可确认真实出口。',
                'Offline simulation skips DNS lookup. Prior IP/RuleSet rules may match first; check the live match below.',
              )}
            </div>
          )}

          {simResult.live_connection_match && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-info-soft/50 px-3 py-2 text-micro text-info font-mono">
              <span className="break-all">
                {pick('实网活跃连接对照：', 'Live connection match: ')}
                {simResult.live_connection_match.host} ·{' '}
                {simResult.live_connection_match.rule} →{' '}
                {simResult.live_connection_match.chain.join(' › ')}
              </span>
              <button
                type="button"
                onClick={() =>
                  navigate(
                    `/routing?conn_id=${encodeURIComponent(simResult.live_connection_match!.id)}`,
                  )
                }
                className="inline-flex items-center gap-1 shrink-0 rounded-sm bg-canvas/80 px-2 py-0.5 text-micro font-sans font-medium text-info hover:text-accent cursor-pointer"
              >
                {pick('查看实网链路', 'Inspect live chain')}
                <ArrowUpRight className="h-3 w-3" />
              </button>
            </div>
          )}

          {simResult.prior_skipped_rules && simResult.prior_skipped_rules.length > 0 && (
            <div className="border-t border-line-subtle pt-2">
              <button
                type="button"
                aria-expanded={skippedOpen}
                onClick={() => setSkippedOpen((v) => !v)}
                className="inline-flex items-center gap-1.5 text-micro font-medium text-warn hover:text-text cursor-pointer"
              >
                {skippedOpen ? (
                  <ChevronDown className="h-3.5 w-3.5" />
                ) : (
                  <ChevronRight className="h-3.5 w-3.5" />
                )}
                <span>
                  {pick(
                    `被跳过的在前置规则（${simResult.prior_skipped_rules.length} 条）`,
                    `Skipped preceding rules (${simResult.prior_skipped_rules.length})`,
                  )}
                </span>
              </button>

              {skippedOpen && (
                <ul className="mt-2 max-h-40 overflow-y-auto space-y-1 font-mono text-micro text-text-2">
                  {simResult.prior_skipped_rules.map((sr) => (
                    <li
                      key={`${sr.index}-${sr.type}`}
                      className="flex flex-wrap items-center gap-2 rounded-sm bg-canvas px-2 py-1"
                    >
                      <span className="text-text-faint">#{sr.index}</span>
                      <span className="text-warn" title={getRuleTypeHint(sr.type, locale)}>
                        {sr.type}
                      </span>
                      <span className="text-text break-all">{sr.payload || '—'}</span>
                      <span className="text-text-3 ml-auto">{sr.reason}</span>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </div>
      )}
    </Panel>
  );
}
