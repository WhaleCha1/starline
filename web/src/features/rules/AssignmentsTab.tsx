import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { ArrowRight, Check, Globe2, Monitor, RefreshCw, Route, Sparkles, Undo2 } from 'lucide-react';
import { toast } from 'sonner';
import { ApiError } from '../../api/client';
import {
  assignmentsApi, type AssignmentChange, type AssignmentKind, type AssignmentPreview, type AssignmentRule,
} from '../../api/assignments';
import { Badge, Button, Panel, Select } from '../../components/ui';
import { useI18n } from '../../i18n';
import { cn } from '../../lib/format';
import { websiteHost } from '../../lib/websiteHost';
import { processName } from './processName';

interface Review {
  change: AssignmentChange;
  preview: AssignmentPreview;
}

const icons = { service: Sparkles, website: Globe2, process: Monitor };
const select = 'flex h-10 w-full min-w-0 rounded-lg bg-sunken text-sm [&>span:first-child]:truncate';
const textInput = 'block h-10 w-full rounded-lg border border-line-strong bg-sunken px-3 text-sm text-text placeholder:text-text-3 hover:border-accent-border';

function HostScope({ hosts, label, matched }: { hosts: string[]; label: string; matched?: string[] }) {
  return (
    <div className="flex flex-wrap items-center gap-1.5 text-xs text-text-3">
      <span className="mr-1">{label}</span>
      {hosts.map(host => (
        <span key={host} className="inline-flex min-w-0 items-center gap-1 rounded-md bg-sunken px-2 py-1 font-mono text-text-2">
          {matched?.includes(host) && <Check aria-hidden className="h-3 w-3 shrink-0 text-ok" />}
          <span className="break-all">{host}</span>
        </span>
      ))}
    </div>
  );
}

export function AssignmentsTab({ onRefresh }: { onRefresh?: () => void }) {
  const { locale, t } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const { data, error, isFetching, refetch } = useQuery({
    queryKey: ['assignments'],
    queryFn: ({ signal }) => assignmentsApi.list(signal),
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  const { state, search } = useLocation();
  const navigate = useNavigate();
  const requested = new URLSearchParams(search).get('kind');
  const website = typeof state?.website === 'string' ? websiteHost(state.website) : '';
  const application = typeof state?.application === 'string' ? processName(state.application) : '';
  const [kind, setKind] = useState<AssignmentKind>(
    website ? 'website' : application ? 'process'
      : requested === 'website' || requested === 'process' ? requested : 'service',
  );
  const [input, setInput] = useState(website || application ||
    (kind === 'service' && typeof state?.service === 'string' ? state.service : ''));
  const [manual, setManual] = useState(!!application);
  const [group, setGroup] = useState('');
  const [review, setReview] = useState<Review>();
  const [pending, setPending] = useState<'preview' | 'apply'>();
  const [message, setMessage] = useState('');
  const request = useRef<AbortController | null>(null);
  const editor = useRef<HTMLDivElement>(null);
  const groups = data?.groups ?? [];
  const rules = data?.rules ?? [];
  const services = data?.services ?? [];
  const processes = data?.processes ?? [];
  const hasMismatch = rules.some(rule => rule.status === 'mismatch');
  const needsEvidence = rules.some(rule => rule.status === 'pending' || rule.status === 'partial');
  const service = services.find(item => item.id === input) ?? (input ? undefined : services[0]);
  const target = kind === 'service' ? service?.id ?? '' : input.trim();
  const busy = !!pending || isFetching;
  const kinds = {
    service: l('AI 服务', 'AI service'),
    website: l('网站', 'Website'),
    process: l('应用', 'App'),
  };
  const fallback = l('按原有规则分流', 'Use existing rules');
  const invalid = l('请输入域名或不含账号密码的 HTTP(S) 网址。', 'Enter a domain or HTTP(S) URL without credentials.');
  const exact = l('仅匹配以下域名', 'Only these exact domains');
  const processNote = l('匹配所有同名进程。网站和 AI 服务的精确域名规则优先。', 'Matches all processes with this name. Exact website and AI service rules take priority.');
  const display = (type: AssignmentKind, value: string) => type === 'service'
    ? services.find(item => item.id === value)?.name ?? value : value;
  const preview = review?.preview;
  const previousHosts = preview?.previous_hosts ?? [];
  const removedHosts = previousHosts.filter(host => !preview?.hosts?.includes(host));
  const warnings = (preview?.warnings ?? [])
    .filter(item => !preview?.shared_process || !item.startsWith('Shared executable:'))
    .map(item => {
      const earlier = /^earlier rule #(\d+) may take precedence over (website|process) routing/.exec(item);
      return earlier && locale !== 'en-US'
        ? `第 ${earlier[1]} 条规则可能优先匹配${earlier[2] === 'website' ? '网站' : '应用'}流量。应用后请用新连接验证。`
        : item;
    });

  useEffect(() => () => request.current?.abort(), []);

  function reset() {
    setReview(undefined);
    setMessage('');
    setInput('');
    setManual(false);
    setGroup('');
  }

  function edit(rule: AssignmentRule) {
    setKind(rule.kind);
    setInput(rule.target);
    setManual(rule.kind === 'process' && !processes.includes(rule.target));
    setGroup(groups.includes(rule.group) ? rule.group : '');
    setMessage('');
    editor.current?.scrollIntoView({ block: 'nearest' });
    editor.current?.focus({ preventScroll: true });
  }

  function refreshStale() {
    reset();
    setMessage(l('配置已变化。请核对最新规则后重新预览。', 'Configuration changed. Check the latest rules and preview again.'));
    void refetch();
  }

  function showError(err: unknown) {
    if (err instanceof ApiError && err.status === 409) return refreshStale();
    setReview(undefined);
    if (err instanceof ApiError && err.status === 422) {
      const overlap = /overlapping website and service rules for ([a-z0-9.-]+);/i.exec(err.message);
      if (overlap) {
        setMessage(l(`${overlap[1]} 已有分流规则。请先检查网站和 AI 服务的匹配范围，移除重复规则后再试。`, err.message));
        return;
      }
      if (err.message.includes('already uses this group')) {
        setMessage(l('当前已使用这个策略组。请选择其他策略组。', 'This group is already assigned. Choose another group.'));
        return;
      }
      if (err.message.includes('find-process-mode')) {
        setMessage(l('当前配置已关闭进程识别。可改用网站分流，或检查配置中的 find-process-mode。', 'Process detection is disabled. Choose Website or review find-process-mode in this profile.'));
        return;
      }
      if (/group.*missing|missing.*group|group.*not found/i.test(err.message)) {
        setMessage(l('策略组已失效。请刷新列表并重新选择策略组。', 'The group is no longer available. Refresh and choose another group.'));
        return;
      }
    }
    setMessage(err instanceof Error ? err.message : String(err));
  }

  async function inspect(change: AssignmentChange) {
    if (busy || review) return;
    const controller = new AbortController();
    request.current = controller;
    setMessage('');
    setPending('preview');
    editor.current?.scrollIntoView({ block: 'nearest' });
    try {
      const result = await assignmentsApi.preview(change, controller.signal);
      if (controller.signal.aborted) return;
      if (data?.profile_id !== result.profile_id || result.kind !== change.kind ||
          result.target !== change.target || !result.revision) return refreshStale();
      setReview({ change, preview: result });
    } catch (err) {
      if (!controller.signal.aborted) showError(err);
    } finally {
      if (!controller.signal.aborted) setPending(undefined);
    }
  }

  async function apply() {
    if (!review || busy) return;
    setPending('apply');
    try {
      const result = await assignmentsApi.apply(review.change, review.preview.revision);
      toast.success(result.reloaded
        ? l('已保存并重载，请用新连接验证。', 'Saved and reloaded. Verify with a new connection.')
        : l('已保存，尚未确认内核加载。', 'Saved. Kernel reload remains unconfirmed.'));
      reset();
      await refetch();
      onRefresh?.();
    } catch (err) {
      showError(err);
    } finally {
      setPending(undefined);
    }
  }

  if (error) return (
    <Panel className="h-auto items-start gap-3">
      <p className="break-words text-sm text-err" role="alert">{error.message}</p>
      <Button onClick={() => void refetch()} loading={isFetching}>{t('common.refresh')}</Button>
    </Panel>
  );
  if (!data) return <p role="status" className="text-sm text-text-3">{l('正在读取分流规则…', 'Loading routes…')}</p>;
  if (!data.profile_id) return (
    <Panel className="h-auto items-start gap-3">
      <Route className="h-5 w-5 text-accent" />
      <h2 className="text-sm font-semibold">{l('先启用一份配置', 'Activate a profile first')}</h2>
      <p className="text-sm text-text-2">{l('启用配置后，就能为 AI 服务、网站或应用指定线路。', 'Activate a profile to choose routes for AI services, websites and apps.')}</p>
      <Link className="inline-flex items-center gap-1 text-sm text-accent" to="/profiles">
        {l('前往订阅', 'Go to profiles')} <ArrowRight className="h-4 w-4" />
      </Link>
    </Panel>
  );

  return (
    <div className="space-y-5">
      <Panel className="@container h-auto gap-4">
        <div className="flex scroll-mt-8 flex-wrap items-center justify-between gap-x-5 gap-y-2 border-b border-line outline-none"
          ref={editor} tabIndex={-1} role="group" aria-label={l('指定线路', 'Choose a route')}>
          {review ? (
            <h2 className="pb-3 text-base font-semibold">{l('确认分流变更', 'Review routing change')}</h2>
          ) : (
            <fieldset className="flex min-w-0 flex-wrap gap-x-5 gap-y-2" disabled={busy}>
              <legend className="sr-only">{l('分流对象', 'Route type')}</legend>
              {(['service', 'website', 'process'] as const).map(value => {
                const Icon = icons[value];
                return (
                  <label key={value} className={cn(
                    'relative -mb-px flex min-h-9 items-center gap-2 border-b-2 pb-3 text-sm font-medium has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-focus',
                    busy ? 'cursor-wait' : 'cursor-pointer',
                    value === kind ? 'border-accent text-accent' : 'border-transparent text-text-2 hover:text-text',
                  )}>
                    <input type="radio" name="assignment-kind" value={value} className="absolute inset-0 h-full w-full cursor-pointer opacity-0" checked={kind === value}
                      onChange={() => { reset(); setKind(value); }} />
                    <Icon className="h-4 w-4 shrink-0" />{kinds[value]}
                  </label>
                );
              })}
            </fieldset>
          )}
          <span className="min-w-0 max-w-full truncate pb-3 text-xs text-text-2 @max-[30rem]:order-first @max-[30rem]:w-full @max-[30rem]:pb-1" title={data.profile_name}>
            {l('仅当前配置', 'This profile only')} · {data.profile_name}
          </span>
        </div>
        {review && preview ? (
          <div className="space-y-3" aria-live="polite">
            <div className="flex flex-wrap items-center gap-3 rounded-lg border border-accent-border bg-accent-soft/30 px-4 py-3 text-sm">
              <strong className="mr-auto break-all">{display(preview.kind, preview.target)}</strong>
              <span className="break-all text-text-2">{preview.previous_group || fallback}</span>
              <ArrowRight className="h-4 w-4 shrink-0 text-text-3" />
              <strong className="break-all text-accent">{preview.group || fallback}</strong>
            </div>
            {preview.kind === 'service' && !!preview.hosts?.length && <HostScope hosts={preview.hosts} label={exact} />}
            {preview.kind === 'service' && !!removedHosts.length && <HostScope hosts={removedHosts} label={l('不再匹配', 'No longer included')} />}
            {preview.kind === 'process' && (
              <div className="space-y-1 text-xs leading-relaxed text-text-2">
                <p>{processNote}</p>
                {preview.shared_process && !!preview.group && <p className="text-warn">{l('这是共享进程，其他标签页或程序也可能受影响。如只想调整单个网站，请改用「网站」。', 'This shared process may affect other tabs or programs. For a single site, choose Website instead.')}</p>}
              </div>
            )}
            {!preview.group && (
              <p className="text-sm text-text-2">
                {l('将移除此规则，后续连接按原有规则分流。', 'This rule will be removed. New connections will follow existing rules.')}
              </p>
            )}
            {!!warnings.length && (
              <ul className="max-h-36 space-y-1.5 overflow-y-auto text-xs text-warn">
                {warnings.map((warning, i) => <li key={i} className="break-words">{warning}</li>)}
              </ul>
            )}
            <div className="flex flex-wrap items-center justify-end gap-2">
              <Button variant="ghost" disabled={busy} onClick={() => setReview(undefined)}>{t('common.cancel')}</Button>
              <Button variant={review.change.remove ? 'danger' : 'solid'} disabled={busy} loading={pending === 'apply'} onClick={() => void apply()}>
                <Check className="h-4 w-4" />
                {review.change.remove ? l('确认移除', 'Remove rule') : review.change.undo_change_id
                  ? l('确认撤销', 'Confirm undo') : l('应用变更', 'Apply change')}
              </Button>
            </div>
          </div>
        ) : groups.length ? (
          <form className="space-y-3.5" onSubmit={event => {
            event.preventDefault();
            if (!group || !groups.includes(group)) return;
            const value = kind === 'website' ? websiteHost(input) : kind === 'process' ? processName(input) : target;
            if (!value) {
              setMessage(kind === 'website' ? invalid : l('请输入 .exe 进程名，不含路径或参数。', 'Enter an .exe filename without a path or arguments.'));
              return;
            }
            setInput(value);
            void inspect({ kind, target: value, group });
          }}>
            <div className="grid min-w-0 grid-cols-1 gap-3 @min-[30rem]:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)_auto]">
              <div className="min-w-0">
                {kind === 'service' ? (
                  <Select ariaLabel={kinds.service} value={target} disabled={busy || !services.length}
                    onValueChange={value => { setInput(value); setMessage(''); }}
                    className={select} options={services.map(item => ({ value: item.id, label: item.name }))} />
                ) : kind === 'process' ? (
                  <>
                    {manual || !processes.length ? (
                      <input type="text" value={input} autoComplete="off" spellCheck={false} disabled={busy}
                        aria-label={l('进程名', 'Process name')} placeholder={l('例如 Code.exe', 'For example, Code.exe')}
                        className={textInput} onChange={event => { setInput(event.target.value); setMessage(''); }} />
                    ) : (
                      <Select ariaLabel={l('活跃进程', 'Active process')} value={input} disabled={busy} className={select}
                        onValueChange={value => { setInput(value); setMessage(''); }}
                        options={[{ value: '', label: l('选择进程', 'Choose a process'), disabled: true },
                          ...processes.map(value => ({ value, label: value }))]} />
                    )}
                  </>
                ) : (
                    <input type="text" value={input} autoComplete="off" spellCheck={false}
                      aria-label={l('网站地址', 'Website address')} disabled={busy} placeholder={l('粘贴网址或输入域名', 'Paste a URL or enter a domain')}
                      className={textInput}
                      onChange={event => { setInput(event.target.value); setMessage(''); }}
                      onPaste={event => {
                        const value = event.clipboardData.getData('text').trim();
                        if (!/[/?#@]/.test(value)) return;
                        event.preventDefault();
                        const host = websiteHost(value);
                        setInput(host ?? '');
                        setMessage(host ? '' : invalid);
                      }}
                    />
                )}
              </div>
              <div className="min-w-0">
                <Select ariaLabel={l('策略组', 'Proxy group')} value={group} disabled={busy}
                  onValueChange={value => { setGroup(value); setMessage(''); }}
                  className={select}
                  options={[{ value: '', label: l('选择策略组', 'Choose a group'), disabled: true }, ...groups.map(value => ({ value, label: value }))]} />
              </div>
              <Button variant="solid" className="h-10 rounded-lg px-4 text-sm" type="submit"
                loading={pending === 'preview'} disabled={busy || !target || !group || (kind === 'service' && !service)}>
                {l('预览变更', 'Preview change')} <ArrowRight className="h-4 w-4" />
              </Button>
            </div>
            {kind === 'service' && service && <HostScope hosts={service.hosts} label={exact} />}
            {kind === 'process' && (
              <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs leading-relaxed">
                {!!processes.length && <button type="button" className="cursor-pointer text-accent hover:underline" disabled={busy}
                  onClick={() => { setInput(''); setManual(!manual); setMessage(''); }}>
                  {manual ? l('从连接中选择', 'Choose from connections') : l('手动输入', 'Enter manually')}
                </button>}
                <p className="text-text-3">
                  {!processes.length && l('未发现带进程名的活跃连接，可手动输入。', 'No active process names available. Enter one manually. ')}
                  {processNote}
                </p>
              </div>
            )}
            {kind === 'website' && <p className="text-xs leading-relaxed text-text-3">
              {l('仅匹配当前域名，不含子域名。网址路径和参数会在本机移除。', 'Matches this exact domain only. Paths and query parameters are removed locally.')}
            </p>}
          </form>
        ) : <p className="text-sm text-text-2">{l('当前配置没有可用的策略组。', 'This profile has no available proxy groups.')}</p>}
        {message && <p role="alert" className="break-words text-sm text-err">{message}</p>}
      </Panel>

      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            {l('分流规则', 'Assigned routes')} <Badge mono>{rules.length}</Badge>
          </h3>
          <Button disabled={busy || !!review} loading={isFetching} onClick={() => void refetch()}>
            <RefreshCw className="h-3.5 w-3.5" />{l('刷新验证', 'Refresh status')}
          </Button>
        </div>
        {rules.length ? (
          <>
            <Panel padding="none" className="h-auto divide-y divide-line">
              {rules.map(rule => {
                const Icon = icons[rule.kind];
                const change = { kind: rule.kind, target: rule.target, group: '' };
                const disabled = busy || !!review;
                return (
                  <div key={rule.kind + ':' + rule.target} className="space-y-1.5 px-4 py-3">
                    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                      <div className="flex min-w-0 flex-[1_1_260px] flex-wrap items-center gap-2 text-sm">
                        <Icon className="h-4 w-4 shrink-0 text-text-3" />
                        <span className="break-all font-medium">{display(rule.kind, rule.target)}</span>
                        <ArrowRight className="h-3.5 w-3.5 shrink-0 text-text-3" />
                        <span className="break-all text-text-2">{rule.group}</span>
                      </div>
                      {rule.status === 'verified' ? <Badge tone="ok" dot>{l('新连接已命中', 'Match observed')}</Badge>
                        : rule.status === 'mismatch' ? <Badge tone="warn" dot>{l('新连接未命中', 'Mismatch observed')}</Badge>
                          : rule.status === 'partial' ? <Badge tone="accent" dot>{l('部分命中', 'Partial match')} · {rule.matched_hosts.length}/{rule.hosts.length}</Badge>
                            : <Badge dot>{l('待验证', 'Pending')}</Badge>}
                      <div className="flex flex-wrap gap-1">
                        {rule.kind === 'service' && services.some(item => item.id === rule.target) && (
                          <Button variant="ghost" disabled={disabled}
                            onClick={() => navigate('/diagnostics?tab=service', { state: { service: rule.target } })}>
                            {l('诊断', 'Diagnose')}
                          </Button>
                        )}
                        <Button variant="ghost" disabled={disabled || !groups.length} onClick={() => edit(rule)}>{l('编辑', 'Edit')}</Button>
                        {rule.change_id && <Button variant="ghost" disabled={disabled}
                          onClick={() => void inspect({ ...change, undo_change_id: rule.change_id })}>
                          <Undo2 className="h-3.5 w-3.5" />{l('撤销', 'Undo')}
                        </Button>}
                        {(!rule.change_id || rule.previous_group) && <Button variant="ghost" disabled={disabled}
                          onClick={() => void inspect({ ...change, remove: true })}>{l('移除', 'Remove')}</Button>}
                      </div>
                    </div>
                    {rule.kind === 'service' && <details className="pl-6 text-xs text-text-3">
                      <summary className="cursor-pointer hover:text-text">{l('查看匹配域名', 'View included domains')} · {rule.hosts.length}</summary>
                      <div className="pt-2">
                        <HostScope hosts={rule.hosts} label={exact} matched={rule.matched_hosts} />
                      </div>
                    </details>}
                  </div>
                );
              })}
            </Panel>
            <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs leading-relaxed text-text-3" role="status">
              {hasMismatch ? (
                <>
                  <span>{l('有新连接未命中指定规则或策略组，请检查连接详情。', 'Some new connections missed the selected rule or group. Check their details.')}</span>
                  <Link to="/diagnostics?tab=connections" className="inline-flex items-center gap-1 text-accent hover:underline">
                    {l('查看连接', 'View connections')} <ArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </>
              ) : needsEvidence
                ? l('请重新访问网站或在应用中发起请求，趁连接仍活跃时刷新验证。', 'Revisit the site or start a request in the app, then refresh while the connection is active.')
                : l('已观察到匹配的新连接。验证结果仅反映当前活跃的连接。', 'Matching new connections observed. Verification reflects currently active connections only.')}
            </div>
          </>
        ) : (
          <p className="rounded-xl border border-dashed border-line-strong p-5 text-center text-sm text-text-3">
            {l('尚未添加定向分流。当前流量沿用原有规则。', 'No custom routes yet. Existing routing settings still apply.')}
          </p>
        )}
      </section>
    </div>
  );
}
