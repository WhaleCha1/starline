import { AlertTriangle, CheckCircle2, Loader2, RefreshCw, Sliders, Trash2 } from 'lucide-react';
import type { ProfileItem, ProfileKind } from '../../types';
import { cn, formatBytes, formatTimeShort } from '../../lib/format';
import { Badge, Button, Panel } from '../../components/ui';

export interface ProfileCardProps {
  profile: ProfileItem;
  busy: boolean;
  onActivate: (profile: ProfileItem) => void;
  onRefresh: (profile: ProfileItem) => void;
  onEditOverrides: (profile: ProfileItem) => void;
  onDelete: (profile: ProfileItem) => void;
}

const KIND_LABELS: Record<ProfileKind, string> = {
  remote: '远程订阅',
  local: '本地 YAML',
  clash_import: 'Clash Verge 导入',
};

function formatExpire(expireAt?: string): string {
  if (!expireAt) return '未提供到期时间';
  const d = new Date(expireAt);
  if (Number.isNaN(d.getTime())) return expireAt;
  return d.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' });
}

export function ProfileCard({
  profile,
  busy,
  onActivate,
  onRefresh,
  onEditOverrides,
  onDelete,
}: ProfileCardProps) {
  const used = (profile.upload_bytes ?? 0) + (profile.download_bytes ?? 0);
  const total = profile.total_bytes ?? 0;
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  const hasWarn = Boolean(
    profile.has_unsupported_scripts || (profile.warnings && profile.warnings.length > 0),
  );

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
              {KIND_LABELS[profile.kind] ?? profile.kind}
            </Badge>
            {profile.active && (
              <Badge tone="ok" size="xs" dot>
                当前生效
              </Badge>
            )}
            {hasWarn && (
              <Badge tone="warn" size="xs">
                <AlertTriangle className="h-3 w-3" />
                含已拦截项
              </Badge>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-micro text-text-3 font-mono tabular-nums">
            {profile.url_host && <span>{profile.url_host}</span>}
            <span>
              更新：{profile.last_updated_at ? formatTimeShort(profile.last_updated_at) : '—'}
            </span>
            <span>到期：{formatExpire(profile.expire_at)}</span>
          </div>
        </div>
      </div>

      {/* Quota Bar */}
      {total > 0 && (
        <div className="space-y-1.5">
          <div className="flex items-center justify-between text-micro text-text-3 font-mono tabular-nums">
            <span>
              已用 {formatBytes(used)} / {formatBytes(total)}
            </span>
            <span>{pct}%</span>
          </div>
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-sunken">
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
        <div className="rounded-md border border-err-border bg-err-soft/70 px-2.5 py-2 text-micro text-err">
          最近错误：{profile.last_error}
        </div>
      )}

      {hasWarn && (
        <details className="rounded-md border border-warn-border bg-warn-soft/55 px-2.5 py-2 text-micro text-warn">
          <summary className="cursor-pointer font-medium select-none">
            {profile.has_unsupported_scripts
              ? '检测到 JS 脚本覆写（已安全拦截，未执行）'
              : `导入提示（${profile.warnings?.length ?? 0} 项）`}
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
              size="xs"
              disabled={busy}
              onClick={() => onActivate(profile)}
              className="h-7 px-2.5"
            >
              {busy ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <CheckCircle2 className="h-3 w-3" />
              )}
              启用
            </Button>
          )}
          {profile.kind === 'remote' && (
            <Button
              variant="secondary"
              size="xs"
              disabled={busy}
              onClick={() => onRefresh(profile)}
              className="h-7 px-2.5"
            >
              <RefreshCw className={cn('h-3 w-3', busy && 'animate-spin')} />
              更新
            </Button>
          )}
          <Button
            variant="secondary"
            size="xs"
            onClick={() => onEditOverrides(profile)}
            className="h-7 px-2.5"
          >
            <Sliders className="h-3 w-3" />
            覆写与优化
          </Button>
        </div>

        <Button
          variant="ghost"
          size="xs"
          disabled={busy}
          aria-label={`删除 ${profile.name}`}
          onClick={() => onDelete(profile)}
          className="h-7 text-text-3 hover:text-err"
        >
          <Trash2 className="h-3.5 w-3.5" />
        </Button>
      </div>
    </Panel>
  );
}
