import { CheckCircle2, ChevronDown, FileText, FolderInput, RefreshCw, Rss, Sliders, Sparkles, Trash2 } from 'lucide-react';
import type { ProfileItem } from '../../types';
import { useI18n } from '../../i18n';
import { cn, formatBytes, sanitizeHint } from '../../lib/format';
import { Badge, Button, Panel } from '../../components/ui';

export interface ProfileCardProps {
  profile: ProfileItem;
  busy: boolean;
  busyAction?: 'activate' | 'refresh' | 'template' | 'schedule' | null;
  autoUpdates?: boolean;
  onChangeInterval: (profile: ProfileItem, minutes: number) => void;
  onActivate: (profile: ProfileItem) => void;
  onRefresh: (profile: ProfileItem) => void;
  onEditOverrides: (profile: ProfileItem) => void;
  onEnableManagedRules?: (profile: ProfileItem) => void;
  onDelete: (profile: ProfileItem) => void;
}

function profileDate(value: string | undefined, locale: string, withTime = false) {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return date.toLocaleString(locale, { dateStyle: 'medium', timeStyle: withTime ? 'short' : undefined });
}

export function ProfileCard({
  profile,
  busy,
  busyAction = null,
  onActivate,
  autoUpdates,
  onChangeInterval,
  onRefresh,
  onEditOverrides,
  onEnableManagedRules,
  onDelete,
}: ProfileCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const { shape, active } = profile;
  const remote = profile.kind === 'remote';
  const Icon = remote ? Rss : profile.kind === 'local' ? FileText : FolderInput;
  const updated = profileDate(profile.last_updated_at, locale, true);
  const expiry = profileDate(profile.expire_at, locale);
  const interval = profile.update_interval_min ?? 0;
  const frequency = (minutes: number) => minutes % 60 === 0
    ? tr(`每 ${minutes / 60} 小时`, `Every ${minutes / 60}h`)
    : tr(`每 ${minutes} 分钟`, `Every ${minutes} min`);
  const isManagedRules = profile.rule_template === 'starline_standard';
  const suggestManagedRules = Boolean(
    shape?.suggest_managed_rules && !isManagedRules && onEnableManagedRules,
  );
  const regionCount = shape?.regions?.length ?? 0;
  const usableCount = shape ? (shape.usable_proxy_count ?? shape.proxy_count) : 0;
  const infoNodeCount = shape?.info_node_count ?? 0;
  const shapeSummary = shape
    ? shape.has_proxy_providers
      ? t('profiles.shape.summaryWithProviders', { proxies: usableCount })
      : t('profiles.shape.summary', { proxies: usableCount, regions: regionCount })
    : null;
  const shapeTitle = shape
    ? shape.has_proxy_providers
      ? t('profiles.shape.summaryWithProvidersHint', { proxies: usableCount, regions: regionCount })
      : infoNodeCount > 0
        ? t('profiles.shape.infoNodes', { count: infoNodeCount })
        : undefined
    : undefined;

  const used = (profile.upload_bytes ?? 0) + (profile.download_bytes ?? 0);
  const total = profile.total_bytes ?? 0;
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  const hasWarn = Boolean(
    profile.has_unsupported_scripts || (profile.warnings && profile.warnings.length > 0),
  );

  return (
    <Panel
      role="region"
      aria-label={profile.name}
      className={cn('h-auto gap-3', active && 'border-accent-border')}
    >
      <div className="flex flex-wrap items-center justify-between gap-x-5 gap-y-3">
        <div className="flex min-w-0 flex-[1_1_270px] items-start gap-3">
          <span className={cn('grid h-10 w-10 shrink-0 place-items-center rounded-xl',
            active ? 'bg-accent-soft text-accent' : 'bg-sunken text-text-3')}>
            <Icon className="h-4 w-4" />
          </span>
          <div className="min-w-0 space-y-1.5">
            <div className="flex min-w-0 items-center gap-2">
              <h3 className="min-w-0 truncate text-base font-semibold text-text" title={profile.name}>
                {profile.name}
              </h3>
              {active && <Badge tone="ok" size="xs" dot>{t('profiles.active')}</Badge>}
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-3 tabular-nums">
              <span>{remote ? t('profiles.kind.remote') : tr('本地快照', 'Local snapshot')}</span>
              {remote && profile.has_url !== false && (
                <span>{!interval ? tr('手动更新', 'Manual updates')
                  : autoUpdates === false ? tr('自动更新已暂停', 'Auto-update paused')
                  : frequency(interval)}</span>
              )}
              {shapeSummary && (
                <span title={shapeTitle}>{shapeSummary}</span>
              )}
              {updated && <span>{t('profiles.updated', { time: updated })}</span>}
              {expiry && <span>{t('profiles.expire')} {expiry}</span>}
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {!active && (
            <Button variant="primary" loading={busyAction === 'activate'} disabled={busy}
              onClick={() => onActivate(profile)}>
              <CheckCircle2 className="h-3.5 w-3.5" />
              {t('profiles.activate')}
            </Button>
          )}
          {remote && profile.has_url !== false && (
            <Button variant={active ? 'primary' : 'secondary'} loading={busyAction === 'refresh'}
              disabled={busy} onClick={() => onRefresh(profile)}>
              <RefreshCw className="h-3.5 w-3.5" />
              {t('profiles.refresh')}
            </Button>
          )}
          <Button variant="secondary" disabled={busy} onClick={() => onEditOverrides(profile)}>
            <Sliders className="h-3.5 w-3.5" />
            {t('profiles.overrides')}
          </Button>
        </div>
      </div>

      {/* Quota Bar */}
      {total > 0 && (
        <div className="max-w-xl space-y-1.5 sm:ml-[3.25rem]">
          <div className="flex flex-wrap items-center justify-between gap-x-2 text-xs text-text-3 tabular-nums">
            <span>
              {t('profiles.traffic')} {formatBytes(used)} / {formatBytes(total)}
            </span>
            <span>{pct}%</span>
          </div>
          <div
            role="progressbar"
            aria-valuenow={pct}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-label={`${profile.name} ${t('profiles.traffic')}`}
            className="h-1.5 w-full overflow-hidden rounded-full starline-glass-trough"
          >
            <div
              className={cn(
                'h-full rounded-full transition-[width]',
                pct >= 90 ? 'bg-err' : pct >= 75 ? 'bg-warn' : 'bg-accent',
              )}
              style={{ width: `${pct}%` }}
            />
          </div>
        </div>
      )}

      {/* Errors & Script Intercept Warnings */}
      {remote && profile.has_url === false && (
        <p className="text-xs text-warn">{tr('未保存订阅链接。如需更新，请重新导入链接。', 'No subscription URL is saved. Import the link to enable updates.')}</p>
      )}
      {profile.last_error && (
        <div className="break-words rounded-md bg-err-soft px-3 py-2 text-xs text-err">
          {tr('最近错误：', 'Last error: ')}
          {sanitizeHint(profile.last_error)}
        </div>
      )}

      {hasWarn && (
        <details className="rounded-md starline-glass-trough px-3 py-2 text-xs text-warn">
          <summary className="cursor-pointer font-medium select-none">
            {profile.has_unsupported_scripts
              ? t('profiles.scriptWarning')
              : tr(
                  `导入提示（${profile.warnings?.length ?? 0} 项）`,
                  `Import notes (${profile.warnings?.length ?? 0})`,
                )}
          </summary>
          {profile.warnings && profile.warnings.length > 0 && (
            <ul className="mt-1.5 list-disc pl-4 space-y-0.5 text-text-2">
              {profile.warnings.map((w, i) => (
                <li className="break-words" key={i}>{sanitizeHint(w)}</li>
              ))}
            </ul>
          )}
        </details>
      )}

      {suggestManagedRules && (
        <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-md border border-info-border/50 bg-info-soft/35 px-3 py-2">
          <div className="min-w-0 flex-1 space-y-0.5">
            <div className="flex items-center gap-1.5 text-xs font-medium text-info">
              <Sparkles className="h-3.5 w-3.5 shrink-0" />
              <span>{t('profiles.shape.suggestTitle')}</span>
            </div>
            <p className="text-micro text-text-2">{t('profiles.shape.suggestDesc')}</p>
          </div>
          <Button
            variant="secondary"
            size="xs"
            loading={busy && busyAction === 'template'}
            disabled={busy}
            onClick={() => onEnableManagedRules?.(profile)}
            className="h-7 shrink-0 border-accent-border/60 bg-accent-soft/45 px-2.5 text-xs text-accent hover:bg-accent-soft/75"
          >
            <Sparkles className="h-3 w-3" />
            {t('profiles.shape.enableManaged')}
          </Button>
        </div>
      )}

      <details className="group text-xs text-text-3">
        <summary className="flex w-fit max-w-full cursor-pointer list-none items-center gap-1 py-1 hover:text-text focus-visible:text-accent">
          <ChevronDown className="h-3.5 w-3.5 shrink-0 transition-transform group-open:rotate-180" />
          <span className="shrink-0">{tr('配置详情', 'Profile details')}</span>
          {profile.url_host && <span className="ml-2 truncate" title={profile.url_host}>{profile.url_host}</span>}
          {isManagedRules && <span className="ml-2 shrink-0 text-accent">{t('profiles.shape.managedRules')}</span>}
        </summary>
        <div className="mt-2 flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1.5 text-text-2">
            <span className="break-all">{profile.name}</span>
            {shape && <span>{t(`profiles.shape.${shape.kind}`)}</span>}
            {shape && shape.info_node_count > 0 && (
              <span>{t('profiles.shape.infoNodes', { count: shape.info_node_count })}</span>
            )}
            {remote && profile.has_url !== false ? (
              <label className="flex items-center gap-2">
                {tr('更新频率', 'Update schedule')}
                <select value={interval} disabled={busy}
                  onChange={event => onChangeInterval(profile, Number(event.target.value))}
                  className="h-8 rounded-md border border-line bg-sunken px-2 text-xs">
                  <option value={0}>{tr('手动更新', 'Manual updates')}</option>
                  {[...new Set([360, 720, 1440, interval])].filter(n => n > 0).sort((a, b) => a - b)
                    .map(n => <option key={n} value={n}>{frequency(n)}</option>)}
                </select>
              </label>
            ) : !remote && (
              <span>{tr('整份配置不会自动更新。可在「迁移配置」中关联内容相同的原订阅。', 'This snapshot is static. Link a matching subscription under Migrate profiles.')}</span>
            )}
          </div>
          <Button variant="ghost" size="sm" disabled={busy}
            aria-label={`${t('profiles.delete')} ${profile.name}`} onClick={() => onDelete(profile)}
            className="text-text-3 hover:text-err">
            <Trash2 className="h-3.5 w-3.5" />
            {t('profiles.delete')}
          </Button>
        </div>
      </details>
    </Panel>
  );
}
