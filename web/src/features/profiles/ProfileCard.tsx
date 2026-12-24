import { AlertTriangle, CheckCircle2, RefreshCw, Sliders, Trash2 } from 'lucide-react';
import type { ProfileItem, ProfileKind } from '../../types';
import { useI18n } from '../../i18n';
import { cn, formatBytes, formatTimeShort } from '../../lib/format';
import { Badge, Button, Panel } from '../../components/ui';

export interface ProfileCardProps {
  profile: ProfileItem;
  busy: boolean;
  busyAction?: 'activate' | 'refresh' | 'delete' | null;
  onActivate: (profile: ProfileItem) => void;
  onRefresh: (profile: ProfileItem) => void;
  onEditOverrides: (profile: ProfileItem) => void;
  onDelete: (profile: ProfileItem) => void;
}

function formatExpire(expireAt: string, locale: string): string {
  const d = new Date(expireAt);
  if (Number.isNaN(d.getTime())) return expireAt;
  return d.toLocaleDateString(locale, { year: 'numeric', month: '2-digit', day: '2-digit' });
}

export function ProfileCard({
  profile,
  busy,
  busyAction = null,
  onActivate,
  onRefresh,
  onEditOverrides,
  onDelete,
}: ProfileCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const kindLabel = (kind: ProfileKind): string => {
    if (kind === 'remote') return t('profiles.kind.remote');
    if (kind === 'local') return t('profiles.kind.local');
    if (kind === 'clash_import') return t('profiles.kind.clash_import');
    return kind;
  };

  const used = (profile.upload_bytes ?? 0) + (profile.download_bytes ?? 0);
  const total = profile.total_bytes ?? 0;
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  const hasWarn = Boolean(
    profile.has_unsupported_scripts || (profile.warnings && profile.warnings.length > 0),
  );
  const hasExpire = Boolean(profile.expire_at && profile.expire_at.trim());

  return (
    <Panel
      padding="md"
      className={cn(
        'gap-3.5',
        profile.active && 'border-accent-border',
      )}
    >
      <div className="flex items-start justify-between gap-3 min-w-0">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-2 min-w-0">
            <h3 className="text-sm font-semibold text-text cjk-truncate" title={profile.name}>
              {profile.name}
            </h3>
            <Badge tone="neutral" size="xs">
              {kindLabel(profile.kind)}
            </Badge>
            {profile.active && (
              <Badge tone="ok" size="xs" dot>
                {t('profiles.active')}
              </Badge>
            )}
            {hasWarn && (
              <Badge tone="warn" size="xs">
                <AlertTriangle className="h-3 w-3" />
                {tr('含已拦截项', 'Blocked items')}
              </Badge>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-text-3 font-mono tabular-nums">
            {profile.url_host && <span>{profile.url_host}</span>}
            <span>
              {t('profiles.updated', {
                time: profile.last_updated_at ? formatTimeShort(profile.last_updated_at) : '—',
              })}
            </span>
            {hasExpire && (
              <span>
                {t('profiles.expire')}: {formatExpire(profile.expire_at!, locale)}
              </span>
            )}
          </div>
        </div>
      </div>

      {/* Quota Bar */}
      {total > 0 && (
        <div className="space-y-1.5">
          <div className="flex items-center justify-between text-xs text-text-3 font-mono tabular-nums">
            <span>
              {t('profiles.traffic')} {formatBytes(used)} / {formatBytes(total)}
            </span>
            <span>{pct}%</span>
          </div>
          <div className="h-1.5 w-full overflow-hidden rounded-full starline-glass-trough">
            <div
              className={cn(
                'h-full rounded-full transition-all',
                pct >= 90 ? 'bg-err' : pct >= 75 ? 'bg-warn' : 'bg-accent',
              )}
              style={{ width: `${pct}%` }}
            />
          </div>
        </div>
      )}

      {/* Errors & Script Intercept Warnings */}
      {profile.last_error && (
        <div className="rounded-md starline-glass-trough px-3 py-2 text-xs text-err">
          {tr('最近错误：', 'Last error: ')}
          {profile.last_error}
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
                <li key={i}>{w}</li>
              ))}
            </ul>
          )}
        </details>
      )}

      {/* Footer Actions */}
      <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-3">
        <div className="flex flex-wrap items-center gap-1.5">
          {!profile.active && (
            <Button
              variant="primary"
              size="sm"
              loading={busy && busyAction === 'activate'}
              disabled={busy}
              onClick={() => onActivate(profile)}
            >
              <CheckCircle2 className="h-3.5 w-3.5" />
              {t('profiles.activate')}
            </Button>
          )}
          {profile.kind === 'remote' && (
            <Button
              variant="secondary"
              size="sm"
              loading={busy && busyAction === 'refresh'}
              disabled={busy}
              onClick={() => onRefresh(profile)}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              {t('common.refresh')}
            </Button>
          )}
          <Button
            variant="secondary"
            size="sm"
            onClick={() => onEditOverrides(profile)}
          >
            <Sliders className="h-3.5 w-3.5" />
            {t('profiles.overrides')}
          </Button>
        </div>

        <Button
          variant="ghost"
          size="sm"
          loading={busy && busyAction === 'delete'}
          disabled={busy}
          aria-label={`${t('profiles.delete')} ${profile.name}`}
          onClick={() => onDelete(profile)}
          className="text-text-3 hover:text-err"
        >
          <Trash2 className="h-3.5 w-3.5" />
        </Button>
      </div>
    </Panel>
  );
}
