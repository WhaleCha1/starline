import { lazy, Suspense, useState } from 'react';
import { usePageQuery } from '../../lib/pageQuery';
import { Plus, RefreshCw } from 'lucide-react';
import { toast } from 'sonner';
import { api, ApiError, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type { ProfileItem } from '../../types';
import { Badge, Button, ConfirmAction, EmptyStateGlyph, Panel } from '../../components/ui';
import { AddProfileDialog } from './AddProfileDialog';
import { ProfileCard } from './ProfileCard';
import { sanitizeHint } from '../../lib/format';

const OverridesDrawer = lazy(() =>
  import('./OverridesDrawer').then(({ OverridesDrawer }) => ({ default: OverridesDrawer })),
);

export interface ProfilesPageProps {
  profiles: ProfileItem[];
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
  onPortConflict?: (port: number) => void;
  onOpenWizard?: () => void;
}

export function ProfilesPage({
  profiles,
  loading,
  error,
  onRefresh,
  onPortConflict,
  onOpenWizard,
}: ProfilesPageProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [addOpen, setAddOpen] = useState(false);
  const [busy, setBusy] = useState<{ id: string; action: 'activate' | 'refresh' | 'template' | 'schedule' } | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ProfileItem | null>(null);
  const [deletePending, setDeletePending] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [overrideTarget, setOverrideTarget] = useState<ProfileItem | null>(null);

  const handleActivate = async (p: ProfileItem) => {
    setBusy({ id: p.id, action: 'activate' });
    try {
      const res = await api.activateProfile(p.id);
      if (res.reload_error) {
        toast.warning(
          tr(`「${p.name}」重载提示：${sanitizeHint(res.reload_error)}`, `"${p.name}" reload warning: ${sanitizeHint(res.reload_error)}`),
        );
      } else {
        toast.success(tr(`已切换并激活「${p.name}」`, `Activated "${p.name}"`));
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort && onPortConflict) {
        onPortConflict(conflictPort);
        return;
      }
      const msg = sanitizeHint(err instanceof Error ? err.message : String(err));
      toast.error(tr(`激活失败：${msg}`, `Activation failed: ${msg}`), { duration: 8000 });
    } finally {
      setBusy(null);
    }
  };

  const automation = usePageQuery({
    queryKey: ['automation'],
    read: api.automationSettings,
    enabled: profiles.some(profile => profile.kind === 'remote'),
    interval: false,
  });

  async function changeInterval(profile: ProfileItem, minutes: number) {
    setBusy({ id: profile.id, action: 'schedule' });
    try {
      await api.updateProfile(profile.id, { update_interval_min: minutes });
      toast.success(tr('已保存更新频率', 'Update schedule saved'));
      onRefresh();
    } catch {
      toast.error(tr('保存失败，更新频率未更改。', 'Could not save the update schedule.'));
    } finally {
      setBusy(null);
    }
  }

  const handleRefreshProfile = async (p: ProfileItem) => {
    setBusy({ id: p.id, action: 'refresh' });
    try {
      const res = await api.refreshProfile(p.id);
      if (res.reload_error) {
        toast.warning(
          tr(
            `「${p.name}」已更新，但重载提示：${sanitizeHint(res.reload_error)}`,
            `"${p.name}" updated, reload warning: ${sanitizeHint(res.reload_error)}`,
          ),
        );
      } else if (res.not_modified) {
        toast.success(tr(`「${p.name}」已是最新`, `“${p.name}” is up to date`));
      } else {
        toast.success(tr(`已更新「${p.name}」`, `Updated "${p.name}"`));
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === 'refresh_in_progress') {
        toast.info(tr('该订阅正在更新，请稍后查看。', 'This profile is already updating. Check back shortly.'));
        return;
      }
      if (err instanceof ApiError && err.code === 'refresh_source_changed') {
        toast.warning(tr('订阅来源已变化，请核对来源后重新更新。', 'The subscription source changed. Check it before retrying.'));
        return;
      }
      const conflictPort = extractPortInUse(err);
      if (conflictPort && onPortConflict) {
        onPortConflict(conflictPort);
        return;
      }
      const msg = sanitizeHint(err instanceof Error ? err.message : String(err));
      toast.error(tr(`更新失败：${msg}`, `Update failed: ${msg}`), { duration: 8000 });
    } finally {
      setBusy(null);
      // A failed refresh can also persist a new last_error.
      onRefresh();
    }
  };

  const handleEnableManagedRules = async (p: ProfileItem) => {
    setBusy({ id: p.id, action: 'template' });
    try {
      const res = await api.updateRuleTemplate({
        profile_id: p.id,
        rule_template: 'starline_standard',
        apply: true,
      });
      if (res.reload_error) {
        toast.warning(
          t('profiles.shape.managedEnabledWarn', {
            name: p.name,
            error: sanitizeHint(res.reload_error),
          }),
        );
      } else if (res.reloaded) {
        toast.success(t('profiles.shape.managedEnabledReloaded', { name: p.name }));
      } else {
        toast.success(t('profiles.shape.managedEnabledSaved', { name: p.name }));
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort && onPortConflict) {
        onPortConflict(conflictPort);
        return;
      }
      const msg = sanitizeHint(err instanceof Error ? err.message : String(err));
      toast.error(t('profiles.shape.managedEnableFailed', { error: msg }), { duration: 8000 });
    } finally {
      setBusy(null);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeletePending(true);
    setDeleteError(null);
    try {
      await api.deleteProfile(deleteTarget.id);
      toast.success(tr(`已删除「${deleteTarget.name}」`, `Deleted "${deleteTarget.name}"`));
      setDeleteTarget(null);
      onRefresh();
    } catch (err) {
      setDeleteError(sanitizeHint(err instanceof Error ? err.message : String(err)));
    } finally {
      setDeletePending(false);
    }
  };

  const active = profiles.find((profile) => profile.active);
  const ordered = active ? [active, ...profiles.filter((profile) => profile !== active)] : profiles;

  return (
    <div className="min-w-0 space-y-4">
      {profiles.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <h2 className="text-base font-semibold text-text">{tr('我的配置', 'My profiles')}</h2>
            <Badge tone="neutral" mono size="xs">{profiles.length}</Badge>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button
              variant="ghost"
              onClick={onRefresh}
              disabled={Boolean(busy) || loading}
              aria-label={tr('刷新订阅列表', 'Refresh profile list')}
              title={tr('刷新订阅列表', 'Refresh profile list')}
            >
              <RefreshCw className="h-3.5 w-3.5" />
            </Button>
            <Button variant="solid" disabled={Boolean(busy)} onClick={() => setAddOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('profiles.add')}
            </Button>
          </div>
        </div>
      )}

      {error && (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          <span className="min-w-0 flex-1 break-words">
            {tr('无法读取订阅列表：', 'Could not load profiles: ')}{sanitizeHint(error)}
          </span>
          <Button variant="secondary" onClick={onRefresh} disabled={loading}>{t('common.retry')}</Button>
        </div>
      )}

      {profiles.length === 0 && !error && loading && (
        <Panel aria-label={t('common.loading')} className="h-28 animate-pulse" padding="none" />
      )}
      {profiles.length === 0 && !error && !loading && (
        <Panel padding="md" className="h-auto py-12 items-center text-center gap-3">
          <EmptyStateGlyph variant="profiles" />
          <div className="space-y-1">
            <h2 className="text-base font-semibold text-text">{t('profiles.empty')}</h2>
            <p className="text-xs text-text-3 max-w-[420px]">
              {t('profiles.emptyHint')}
            </p>
          </div>
          <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
            <Button variant="solid" size="sm" onClick={() => setAddOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('profiles.add')}
            </Button>
            {onOpenWizard && (
              <Button variant="ghost" size="sm" onClick={onOpenWizard}>
                {t('profiles.wizard')}
              </Button>
            )}
          </div>
        </Panel>
      )}
      {profiles.length > 0 && (
        <div className="space-y-3">
          {!active && !error && (
            <p className="text-sm text-text-2">{tr('选择一份配置并启用，即可用于连接。', 'Activate a profile to use it for connections.')}</p>
          )}
          {ordered.map((p) => (
            <ProfileCard
              key={p.id}
              profile={p}
              busy={Boolean(busy)}
              busyAction={busy?.id === p.id ? busy.action : null}
              autoUpdates={automation.data?.auto_update_profiles}
              onChangeInterval={changeInterval}
              onActivate={(item) => void handleActivate(item)}
              onRefresh={(item) => void handleRefreshProfile(item)}
              onEditOverrides={setOverrideTarget}
              onEnableManagedRules={(item) => void handleEnableManagedRules(item)}
              onDelete={(item) => {
                setDeleteError(null);
                setDeleteTarget(item);
              }}
            />
          ))}
        </div>
      )}

      <AddProfileDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        isFirstProfile={profiles.length === 0}
        onCreated={onRefresh}
        onPortConflict={onPortConflict}
      />

      {overrideTarget && (
        <Suspense fallback={<p role="status" className="text-sm text-text-2">{t('common.loading')}</p>}>
          <OverridesDrawer
            profile={overrideTarget}
            onClose={() => setOverrideTarget(null)}
            onSaved={onRefresh}
            onPortConflict={onPortConflict}
          />
        </Suspense>
      )}

      <ConfirmAction
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        title={
          deleteTarget
            ? t('profiles.deleteTitle', { name: deleteTarget.name })
            : t('profiles.delete')
        }
        tone="danger"
        pending={deletePending}
        error={deleteError}
        confirmLabel={t('profiles.delete')}
        cancelLabel={t('common.cancel')}
        description={tr('删除后无法恢复。', 'This action cannot be undone.')}
        impact={tr(
          '配置内容、已保存的链接、覆写和定向分流记录将一并移除。',
          'The saved link, overrides, and targeted routes for this profile will also be removed.',
        )}
        onConfirm={handleDelete}
      />
    </div>
  );
}
