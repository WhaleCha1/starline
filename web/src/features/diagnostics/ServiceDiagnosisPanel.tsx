import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowRight, Check, RefreshCw } from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { api } from '../../api';
import type { ServiceComparison, ServiceDiagnosis } from '../../api/observe';
import { Badge, Button, Panel, SegmentedSwitch } from '../../components/ui';
import { useI18n } from '../../i18n';
import { cn, formatDateTimeShort, formatPct, formatSeconds } from '../../lib/format';

export function ServiceDiagnosisPanel({ refreshTick }: { refreshTick: number }) {
  const { locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const { state } = useLocation();
  const navigate = useNavigate();
  const service = typeof state?.service === 'string' && /^[a-z0-9-]{1,64}$/.test(state.service)
    ? state.service : undefined;
  const { data, dataUpdatedAt, error, isFetching, isPlaceholderData, refetch } = useQuery({
    queryKey: ['service-diagnosis', service, refreshTick],
    queryFn: ({ signal }) => api.diagnoseService(service, signal),
    refetchOnWindowFocus: false,
    gcTime: 0,
    placeholderData: keepPreviousData,
  });

  return (
    <Panel className="@container h-auto gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        {data && (
          <SegmentedSwitch
            className="max-w-full flex-wrap"
            ariaLabel={l('AI 服务', 'AI service')}
            options={data.services.map(item => ({ value: item.id, label: item.name }))}
            value={service ?? data.service}
            onChange={value => navigate('/diagnostics?tab=service', { replace: true, state: { service: value } })}
          />
        )}
        <div className="ml-auto flex flex-wrap items-center gap-3">
          {dataUpdatedAt > 0 && !error && (
            <span className="text-xs tabular-nums text-text-3">
              {l('快照', 'Snapshot')} · {new Date(dataUpdatedAt).toLocaleTimeString(locale)}
            </span>
          )}
          <Button loading={isFetching} onClick={() => void refetch()}>
            <RefreshCw className="h-3.5 w-3.5" />{l('刷新诊断', 'Refresh diagnosis')}
          </Button>
        </div>
      </div>
      {error ? (
        <div role="alert" className="flex flex-wrap gap-3 text-sm">
          <p className="text-err">{l('未能读取诊断数据，请确认星轨正在运行后重试。', 'Could not read diagnostics. Check that Starline is running and retry.')}</p>
          {service && <Link to="/diagnostics?tab=service" replace className="text-accent hover:underline">
            {l('返回默认服务', 'Back to default service')}
          </Link>}
        </div>
      ) : !data || isPlaceholderData ? (
        <p role="status" className="text-sm text-text-3">{l('正在读取本机连接记录…', 'Reading local connection records…')}</p>
      ) : <DiagnosisResult data={data} />}
    </Panel>
  );
}

function DiagnosisResult({ data }: { data: ServiceDiagnosis }) {
  const { locale, t } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const { group, status, hosts, matched_hosts: matched, history, live_available: live } = data;
  const statusText = {
    unassigned: l('未单独分流', 'No service assignment'),
    pending: l('待验证', 'Pending'),
    partial: l('部分命中', 'Partial match'),
    verified: l('新连接已命中', 'Match observed'),
    mismatch: l('有新连接未命中', 'Mismatch observed'),
  };
  const suggestion = {
    start_core: l('暂时读不到活跃连接。请检查内核运行状态后刷新。', 'Live connections unavailable. Check the core and refresh.'),
    reconnect: status === 'partial'
      ? l('只使用网页或 API 时，部分命中很常见。如需验证其余域名，请在对应连接活跃时刷新。', 'Partial matches are common when using only the website or API. To verify other domains, refresh while their connections are active.')
      : l('重新访问下方域名或发起 API 请求，趁连接活跃时刷新诊断。', 'Revisit a listed domain or make an API request, then refresh while connected.'),
    review_rules: l('检查规则优先级和指定的策略组，调整后用新连接验证。', 'Review rule priority and the assigned group. Verify changes with a new connection.'),
    inspect_drops: l('历史记录中有异常断连。可在断连分析中核对时间和线路，确认是否与本次问题相关。', 'Historical drops were detected. Compare times and routes in Drops before attributing them to this issue.'),
    observe: l('若问题再次出现，请在连接活跃时刷新，对比实际出口。', 'If the issue returns, refresh while connected to compare exits.'),
  };
  return (
    <>
      <div className="space-y-2 rounded-lg bg-sunken px-4 py-3" role="status">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="min-w-0 break-all text-sm font-semibold">
            {group ? l('指定策略组', 'Assigned group') + ' · ' + group : l('沿用现有规则', 'Using existing rules')}
          </h2>
          <Badge dot tone={status === 'verified' ? 'ok' : status === 'mismatch' ? 'warn' : status === 'partial' ? 'accent' : 'neutral'}>
            {statusText[status]}{status === 'partial' && ` · ${matched.length}/${hosts.length}`}
          </Badge>
          <Link to="/rules?kind=service" state={{ service: data.service }}
            className="ml-auto inline-flex items-center gap-1 text-xs text-accent hover:underline">
            {group ? l('检查分流', 'Review route') : l('设置分流', 'Assign route')} <ArrowRight className="h-3.5 w-3.5" />
          </Link>
        </div>
        <p className="text-sm leading-relaxed text-text-2">{suggestion[data.next_step]}</p>
      </div>
      <section>
        <div className="flex flex-wrap items-baseline justify-between gap-2 pb-2">
          <h3 className="text-sm font-semibold">{l('活跃连接', 'Live connections')}</h3>
          <span className="text-xs text-text-3">{group
            ? l('含旧连接，仅用新连接验证规则', 'Includes older connections. Only new ones verify rules.')
            : l('仅匹配下列完整域名', 'Exact domains listed below only')}</span>
        </div>
        <div className="divide-y divide-line-subtle border-y border-line-subtle">
          {hosts.map(host => {
            const routes = data.routes.filter(route => route.host === host);
            return (
              <div key={host} className="grid items-baseline gap-x-5 gap-y-1.5 py-3 text-xs @min-[34rem]:grid-cols-[minmax(260px,1fr)_minmax(0,1.5fr)]">
                <span className="inline-flex min-w-0 items-center gap-1.5">
                  <span className="break-all font-mono">{host}</span>
                  {matched.includes(host) && <Check className="h-3.5 w-3.5 shrink-0 text-ok" aria-label={l('已观察到命中', 'Match observed')} />}
                </span>
                <div className="space-y-1.5 text-text-3">
                  {!live ? l('暂不可用', 'Unavailable') : !routes.length ? l('暂无可见线路', 'No route observed')
                    : routes.map(({ chain, count }, index) => (
                      <div key={index} className="flex items-baseline justify-between gap-3">
                        <span className="min-w-0 break-all text-text-2">
                          {chain.length > 1 && chain.slice(0, -1).join(' → ') + ' → '}
                          <strong className="font-medium text-text">{chain.at(-1)}</strong>
                        </span>
                        <span className="shrink-0 font-mono tabular-nums">× {count}</span>
                      </div>
                    ))}
                </div>
              </div>
            );
          })}
        </div>
      </section>
      <section className="flex flex-wrap items-baseline justify-between gap-x-5 gap-y-2">
        <h3 className="text-xs text-text-3">{l('近 24 小时 · 所有配置', 'Last 24 hours · All profiles')}</h3>
        {!history || !history.total ? (
          <span className="text-xs text-text-3">{history
            ? l('暂无已结束的连接', 'No closed connections')
            : l('历史记录暂不可用', 'History unavailable')}</span>
        ) : (
          <dl className="flex flex-wrap gap-x-5 gap-y-1.5">
            {[[l('已结束', 'Closed'), history.total], [t('diag.kpi.anomalyCount'), history.anomaly], [t('diag.kpi.suspectedCount'), history.suspected ?? '—'], [t('diag.kpi.recycleCount'), history.idle]].map(([label, value]) => (
              <div key={label} className="flex items-baseline gap-2">
                <dt className="text-xs text-text-2">{label}</dt>
                <dd className={cn('font-mono text-sm font-semibold', label === t('diag.kpi.anomalyCount') && !!value && 'text-warn')}>{value}</dd>
              </div>
            ))}
          </dl>
        )}
      </section>
      {!!data.comparison?.hosts.length && (
        <GroupComparison comparison={data.comparison} group={group} />
      )}
    </>
  );
}

function GroupComparison({ comparison, group }: { comparison: ServiceComparison; group: string }) {
  const { locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const { changed_at, previous_group, window_seconds, minimum_samples, hosts } = comparison;
  const trendText = {
    lower: l('占比下降', 'Lower rate'),
    higher: l('占比上升', 'Higher rate'),
    unclear: l('变化不明确', 'Inconclusive'),
    insufficient: l('样本不足', 'Too few samples'),
  };
  const duration = formatSeconds(window_seconds);
  return (
    <section className="space-y-2 border-t border-line-subtle pt-4 text-xs">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="text-sm font-semibold">{l('切换前后的异常断连占比', 'Abnormal drop rate before and after the switch')}</h3>
        <span className="tabular-nums text-text-3">
          <time dateTime={changed_at}>{formatDateTimeShort(changed_at)}</time> · {l(`前后各 ${duration}`, `${duration} on each side`)}
        </span>
      </div>
      <p className="break-all text-text-2">{previous_group} → {group}</p>
      <div className="divide-y divide-line-subtle border-y border-line-subtle">
        {hosts.map(({ host, before, after, trend }) => (
          <div key={host} className="grid items-center gap-x-4 gap-y-2 py-2 @min-[46rem]:grid-cols-[minmax(336px,1fr)_minmax(0,1.5fr)]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="break-all font-mono">{host}</span>
              <Badge tone={trend === 'higher' ? 'warn' : trend === 'lower' ? 'ok' : 'neutral'}>{trendText[trend]}</Badge>
            </div>
            <dl className="grid grid-cols-2 gap-x-4">
              {[before, after].map(({ total, anomaly }, i) => (
                <div key={i} className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                  <dt className="text-text-3">{i ? l('切换后', 'After') : l('切换前', 'Before')}</dt>
                  <dd className="flex flex-wrap gap-x-2 font-mono tabular-nums">
                    {total ? <>
                      <span>{formatPct(100 * anomaly / total)}</span>
                      <span className="break-all text-text-3">{anomaly}/{total}</span>
                    </> : <span className="text-text-3">{l('无样本', 'No samples')}</span>}
                  </dd>
                </div>
              ))}
            </dl>
          </div>
        ))}
      </div>
      <p className="leading-relaxed text-text-3">
        {l(
          `统计所有配置中精确命中域名和策略组的完整代理连接。每个域名前后各需至少 ${minimum_samples} 条。空闲回收不算异常，占比变化无法说明原因。`,
          `Only complete proxied sessions matching the exact domain and group count, across all profiles. Each side needs ${minimum_samples} or more per domain. Idle recycling is excluded from drops. Rates alone cannot explain the cause.`,
        )}
      </p>
    </section>
  );
}
