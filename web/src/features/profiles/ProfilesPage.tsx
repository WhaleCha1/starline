import { useState } from 'react';
import { FolderInput, Plus, RefreshCw, Rss } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type { ProfileItem } from '../../types';
import { Badge, Button, ConfirmAction, EmptyStateGlyph, Panel } from '../../components/ui';
import { AddProfileDialog } from './AddProfileDialog';
import { ImportClashDialog } from './ImportClashDialog';
import { OverridesDrawer } from './OverridesDrawer';
import { ProfileCard } from './ProfileCard';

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
  const [importOpen, setImportOpen] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [busyAction, setBusyAction] = useState<'activate' | 'refresh' | 'delete' | 'template' | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ProfileItem | null>(null);
  const [deletePending, setDeletePending] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [overrideTarget, setOverrideTarget] = useState<ProfileItem | null>(null);

  const handleActivate = async (p: ProfileItem) => {
    setBusyId(p.id);
    setBusyAction('activate');
    try {
      const res = await api.activateProfile(p.id);
      if (res.reload_error) {
        toast.warning(
          tr(`「${p.name}」重载提示：${res.reload_error}`, `"${p.name}" reload warning: ${res.reload_error}`),
        );
      } else {
        toast.success(tr(`已切换并激活「${p.name}」`, `Activated "${p.name}"`));
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(tr(`激活失败：${msg}`, `Activation failed: ${msg}`), { duration: 8000 });
    } finally {
      setBusyId(null);
      setBusyAction(null);
    }
  };

  const handleRefreshProfile = async (p: ProfileItem) => {
    setBusyId(p.id);
    setBusyAction('refresh');
    try {
      const res = await api.refreshProfile(p.id);
      if (res.reload_error) {
        toast.warning(
          tr(
            `「${p.name}」已更新，但重载提示：${res.reload_error}`,
            `"${p.name}" updated, reload warning: ${res.reload_error}`,
          ),
        );
      } else {
        toast.success(tr(`已更新「${p.name}」`, `Updated "${p.name}"`));
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(tr(`更新失败：${msg}`, `Update failed: ${msg}`), { duration: 8000 });
    } finally {
      setBusyId(null);
      setBusyAction(null);
    }
  };

  const handleEnableManagedRules = async (p: ProfileItem) => {
    setBusyId(p.id);
    setBusyAction('template');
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
            error: res.reload_error,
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
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(t('profiles.shape.managedEnableFailed', { error: msg }), { duration: 8000 });
    } finally {
      setBusyId(null);
      setBusyAction(null);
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
      setDeleteError(err instanceof Error ? err.message : String(err));
    } finally {
      setDeletePending(false);
    }
  };

  return (
    <div className="space-y-4 min-w-0">
      {/* Toolbar */}
      <Panel
        padding="sm"
        className="h-auto flex-row flex-wrap items-center justify-between gap-3"
      >
        <div className="flex items-center gap-2 min-w-0">
          <Rss className="h-4 w-4 text-accent shrink-0" />
          <span className="text-sm font-semibold text-text">{t('profiles.title')}</span>
          <Badge tone="neutral" mono size="xs">
            {profiles.length}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => setImportOpen(true)}>
            <FolderInput className="h-3.5 w-3.5" />
            {t('profiles.importClash')}
          </Button>
          <Button variant="primary" size="sm" onClick={() => setAddOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            {t('profiles.add')}
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={onRefresh}
            aria-label={tr('刷新订阅列表', 'Refresh profiles')}
          >
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </Panel>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          {tr(`无法读取订阅列表：${error}`, `Failed to load profiles: ${error}`)}
        </div>
      )}

      {/* Profile Cards */}
      {loading && profiles.length === 0 ? (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          {[0, 1].map((i) => (
            <Panel key={i} className="h-44 animate-pulse" padding="none" />
          ))}
        </div>
      ) : profiles.length === 0 ? (
        <Panel padding="md" className="h-auto py-12 items-center text-center gap-3">
          <EmptyStateGlyph variant="profiles" />
          <div className="space-y-1">
            <h2 className="text-base font-semibold text-text">{t('profiles.empty')}</h2>
            <p className="text-xs text-text-3 max-w-[420px]">
              {tr(
                '粘贴你的远程订阅链接，或显式指定本机 Clash Verge 配置路径导入。订阅地址将经本地系统密钥加密存储，绝不出现在日志或诊断包中。',
                'Paste a remote subscription URL, local YAML, or import from Clash Verge. URLs are encrypted locally with OS credentials and never appear in logs or diagnostic bundles.',
              )}
            </p>
          </div>
          <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
            <Button variant="solid" size="sm" onClick={() => setAddOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('profiles.add')}
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setImportOpen(true)}>
              <FolderInput className="h-3.5 w-3.5" />
              {t('profiles.importClash')}
            </Button>
            {onOpenWizard && (
              <Button variant="ghost" size="sm" onClick={onOpenWizard}>
                {t('profiles.wizard')}
              </Button>
            )}
          </div>
        </Panel>
      ) : (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-4 items-stretch">
          {profiles.map((p) => (
            <ProfileCard
              key={p.id}
              profile={p}
              busy={busyId === p.id}
              busyAction={busyId === p.id ? busyAction : null}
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

      <ImportClashDialog
        open={importOpen}
        onOpenChange={setImportOpen}
        isFirstProfile={profiles.length === 0}
        onImported={onRefresh}
      />

      <OverridesDrawer
        profile={overrideTarget}
        onClose={() => setOverrideTarget(null)}
        onSaved={onRefresh}
        onPortConflict={onPortConflict}
      />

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
        confirmLabel={t('common.confirm')}
        cancelLabel={t('common.cancel')}
        description={t('profiles.deleteDesc')}
        impact={tr(
          '该订阅及对应的加密链接与覆写规则将被永久移除。',
          'The subscription, encrypted URL, and associated overrides will be permanently removed.',
        )}
        onConfirm={handleDelete}
      />
    </div>
  );
}
