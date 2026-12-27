import { useEffect, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link, useLocation } from 'react-router-dom';
import { ArrowRight, Check, Globe2, RefreshCw, Undo2 } from 'lucide-react';
import { toast } from 'sonner';
import { ApiError } from '../../api/client';
import { websitesApi, type WebsiteChange, type WebsitePreview } from '../../api/websites';
import { Badge, Button, Panel, Select } from '../../components/ui';
import { useI18n } from '../../i18n';
import { websiteHost } from '../../lib/websiteHost';

interface Review {
  change: WebsiteChange;
  preview: WebsitePreview;
}

export function WebsitesTab({ onRefresh }: { onRefresh?: () => void }) {
  const { locale, t } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const { data, error, isFetching, refetch } = useQuery({
    queryKey: ['websites'],
    queryFn: ({ signal }) => websitesApi.list(signal),
    refetchOnWindowFocus: false,
    gcTime: 0,
  });
  const { state } = useLocation();
  const [input, setInput] = useState(() => typeof state?.website === 'string' ? websiteHost(state.website) ?? '' : '');
  const [group, setGroup] = useState('');
  const [review, setReview] = useState<Review>();
  const [pending, setPending] = useState<'preview' | 'apply'>();
  const [message, setMessage] = useState('');
  const request = useRef<AbortController | null>(null);
  const editor = useRef<HTMLHeadingElement>(null);
  const hostInput = useRef<HTMLInputElement>(null);
  const groups = data?.groups ?? [];
  const rules = data?.rules ?? [];
  const busy = !!pending || isFetching;
  const fallback = l('按原有规则分流', 'Use existing rules');
  const invalid = l('请输入域名或不含账号密码的 HTTP(S) 网址。', 'Enter a domain or HTTP(S) URL without credentials.');

  useEffect(() => () => request.current?.abort(), []);

  function reset() {
    setReview(undefined);
    setMessage('');
    setInput('');
    setGroup('');
  }

  function refreshStale() {
    reset();
    setMessage(l('配置已变化。请核对最新规则后重新预览。', 'Configuration changed. Check the latest rules and preview again.'));
    void refetch();
  }

  function showError(err: unknown) {
    if (err instanceof ApiError && err.status === 409) return refreshStale();
    setReview(undefined);
    setMessage(err instanceof Error ? err.message : String(err));
  }

  async function inspect(change: WebsiteChange) {
    if (busy || review) return;
    const controller = new AbortController();
    request.current = controller;
    setMessage('');
    setPending('preview');
    editor.current?.scrollIntoView({ block: 'nearest' });
    try {
      const preview = await websitesApi.preview(change, controller.signal);
      if (controller.signal.aborted) return;
      if (data?.profile_id !== preview.profile_id || preview.host !== change.host || !preview.revision) return refreshStale();
      setReview({ change, preview });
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
      const result = await websitesApi.apply(review.change, review.preview.revision);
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
  if (!data) return <p role="status" className="text-sm text-text-3">{l('正在读取网站规则…', 'Loading website rules…')}</p>;
  if (!data.profile_id) return (
    <Panel className="h-auto items-start gap-3">
      <Globe2 className="h-5 w-5 text-accent" />
      <h2 className="text-sm font-semibold">{l('先启用一份配置', 'Activate a profile first')}</h2>
      <p className="text-sm text-text-2">{l('网站分流只对当前配置生效。启用配置后，就能为网站指定线路。', 'Website rules belong to the active profile. Activate one to choose a route for a website.')}</p>
      <Link className="inline-flex items-center gap-1 text-sm text-accent" to="/profiles">
        {l('前往订阅', 'Go to profiles')} <ArrowRight className="h-4 w-4" />
      </Link>
    </Panel>
  );

  return (
    <div className="space-y-5">
      <Panel className="h-auto gap-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="flex scroll-mt-8 items-center gap-2 text-base font-semibold" ref={editor}>
            <Globe2 className="h-4 w-4 text-accent" />
            {review ? l('确认分流变更', 'Review routing change') : l('为网站指定线路', 'Choose a route for a website')}
          </h2>
          <span className="max-w-full truncate text-xs text-text-2" title={data.profile_name}>
            {l('仅当前配置', 'This profile only')} · {data.profile_name}
          </span>
        </div>
        {review ? (
          <div className="space-y-3" aria-live="polite">
            <div className="flex flex-wrap items-center gap-3 rounded-lg border border-accent-border bg-accent-soft/30 px-4 py-3 text-sm">
              <strong className="mr-auto break-all font-mono">{review.preview.host}</strong>
              <span className="break-all text-text-2">{review.preview.previous_group || fallback}</span>
              <ArrowRight className="h-4 w-4 shrink-0 text-text-3" />
              <strong className="break-all text-accent">{review.preview.group || fallback}</strong>
            </div>
            {!review.preview.group && (
              <p className="text-sm text-text-2">
                {l('将移除该网站的专用规则。移除后需手动重新添加。', 'This website rule will be removed. You can add it again manually.')}
              </p>
            )}
            {!!review.preview.warnings?.length && (
              <ul className="max-h-36 space-y-1.5 overflow-y-auto text-xs text-warn">
                {review.preview.warnings.map((warning, i) => <li key={i} className="break-words">{warning}</li>)}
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
          <form className="space-y-2.5" onSubmit={event => {
            event.preventDefault();
            const host = websiteHost(input);
            if (!host) { setMessage(invalid); return; }
            if (!group || !groups.includes(group)) return;
            setInput(host);
            void inspect({ host, group });
          }}>
            <div className="flex flex-wrap items-end gap-3">
              <label className="flex min-w-0 flex-[2_1_260px] flex-col gap-2 text-xs text-text-2">
                <span>{l('网站地址', 'Website address')}</span>
                <input type="text" value={input} ref={hostInput} autoComplete="off" spellCheck={false}
                  disabled={busy} placeholder={l('粘贴网址或输入域名', 'Paste a URL or enter a domain')}
                  className="block h-10 w-full rounded-lg border border-line-strong bg-sunken px-3 text-sm text-text placeholder:text-text-3 hover:border-accent-border"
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
              </label>
              <div className="flex min-w-0 flex-[1_1_180px] flex-col gap-2 text-xs text-text-2">
                <span>{l('策略组', 'Proxy group')}</span>
                <Select ariaLabel={l('策略组', 'Proxy group')} value={group} disabled={busy}
                  onValueChange={value => { setGroup(value); setMessage(''); }}
                  className="flex h-10 w-full min-w-0 rounded-lg bg-sunken text-sm [&>span:first-child]:truncate"
                  options={[{ value: '', label: l('选择策略组', 'Choose a group'), disabled: true }, ...groups.map(value => ({ value, label: value }))]} />
              </div>
              <Button variant="solid" className="h-10 rounded-lg px-4 text-sm" type="submit"
                loading={pending === 'preview'} disabled={busy || !input.trim() || !group}>
                {l('预览变更', 'Preview change')} <ArrowRight className="h-4 w-4" />
              </Button>
            </div>
            <p className="text-xs leading-relaxed text-text-3">
              {l('仅匹配当前域名，不含子域名。网址路径和参数会在本机移除。', 'Matches this exact domain only. Paths and query parameters are removed locally.')}
            </p>
          </form>
        ) : <p className="text-sm text-text-2">{l('当前配置没有可用的策略组。', 'This profile has no available proxy groups.')}</p>}
        {message && <p role="alert" className="break-words text-sm text-err">{message}</p>}
      </Panel>

      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="flex items-center gap-2 text-sm font-semibold">
            {l('网站规则', 'Website rules')} <Badge mono>{rules.length}</Badge>
          </h3>
          <Button disabled={busy || !!review} loading={isFetching} onClick={() => { reset(); void refetch(); }}>
            <RefreshCw className="h-3.5 w-3.5" />{l('刷新验证', 'Refresh status')}
          </Button>
        </div>
        {rules.length ? (
          <>
            <Panel padding="none" className="h-auto divide-y divide-line">
              {rules.map(rule => (
                <div key={rule.host} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3">
                  <div className="flex min-w-0 flex-[1_1_300px] flex-wrap items-center gap-2 text-sm">
                    <span className="break-all font-medium">{rule.host}</span>
                    <ArrowRight className="h-3.5 w-3.5 shrink-0 text-text-3" />
                    <span className="break-all text-text-2">{rule.group}</span>
                  </div>
                  {rule.status === 'verified' ? <Badge tone="ok" dot>{l('新连接已命中', 'Match observed')}</Badge>
                    : rule.status === 'mismatch' ? <Badge tone="warn" dot>{l('新连接未命中', 'Mismatch observed')}</Badge>
                      : <Badge dot>{l('待验证', 'Pending')}</Badge>}
                  <div className="flex flex-wrap gap-1">
                    <Button variant="ghost" disabled={busy || !!review || !groups.length} onClick={() => {
                      setInput(rule.host);
                      setGroup(groups.includes(rule.group) ? rule.group : '');
                      setMessage('');
                      hostInput.current?.focus();
                    }}>{l('编辑', 'Edit')}</Button>
                    {rule.change_id && <Button variant="ghost" disabled={busy || !!review}
                      onClick={() => void inspect({ host: rule.host, group: '', undo_change_id: rule.change_id })}>
                      <Undo2 className="h-3.5 w-3.5" />{l('撤销', 'Undo')}
                    </Button>}
                    <Button variant="ghost" disabled={busy || !!review}
                      onClick={() => void inspect({ host: rule.host, group: '', remove: true })}>{l('移除', 'Remove')}</Button>
                  </div>
                </div>
              ))}
            </Panel>
            <p className="text-xs leading-relaxed text-text-3">
              {l('请重新访问网站，再点「刷新验证」。只检查变更后建立、仍在使用的连接。', 'Revisit the website and refresh. Only active connections opened after the change are checked.')}
            </p>
          </>
        ) : (
          <p className="rounded-xl border border-dashed border-line-strong p-5 text-center text-sm text-text-3">
            {l('尚未添加网站规则。当前流量沿用原有分流设置。', 'No website rules yet. Existing routing settings still apply.')}
          </p>
        )}
      </section>
    </div>
  );
}
