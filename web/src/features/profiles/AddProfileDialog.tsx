import { useEffect, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { Link2, X } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type { ProfileKind } from '../../types';
import { Button, SegmentedSwitch } from '../../components/ui';

export interface AddProfileDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  isFirstProfile: boolean;
  onCreated: () => void;
  onPortConflict?: (port: number) => void;
}

export function AddProfileDialog({
  open,
  onOpenChange,
  isFirstProfile,
  onCreated,
  onPortConflict,
}: AddProfileDialogProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const [kind, setKind] = useState<ProfileKind>('remote');
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [yaml, setYaml] = useState('');
  const [interval, setInterval] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setError(null);
    }
  }, [open]);

  const handleCreate = async () => {
    setError(null);
    if (!name.trim()) {
      setError(tr('请填写订阅名称', 'Please enter a profile name'));
      return;
    }
    if (kind === 'remote' && !/^https?:\/\//i.test(url.trim())) {
      setError(
        tr(
          '请输入以 http:// 或 https:// 开头的订阅链接',
          'Please enter a valid URL starting with http:// or https://',
        ),
      );
      return;
    }
    if (kind === 'local' && !yaml.trim()) {
      setError(tr('请粘贴有效的 YAML 配置内容', 'Please paste valid YAML configuration content'));
      return;
    }
    setPending(true);
    try {
      const updateIntervalMin =
        kind === 'remote' && interval.trim() !== ''
          ? Math.max(0, Math.trunc(Number(interval)))
          : undefined;
      const created = await api.createProfile({
        name: name.trim(),
        kind,
        url: kind === 'remote' ? url.trim() : undefined,
        content_yaml: kind === 'local' ? yaml : undefined,
        update_interval_min: updateIntervalMin,
        fetch_now: kind === 'remote',
      });
      if (isFirstProfile) {
        try {
          await api.activateProfile(created.id);
        } catch (actErr) {
          const conflictPort = extractPortInUse(actErr);
          if (conflictPort) {
            onPortConflict?.(conflictPort);
          } else {
            const msg = actErr instanceof Error ? actErr.message : String(actErr);
            toast.warning(
              tr(
                `订阅已添加，但激活失败：${msg}`,
                `Profile added, but activation failed: ${msg}`,
              ),
              { duration: 8000 },
            );
          }
        }
      }
      toast.success(tr('订阅已添加', 'Profile added'));
      onOpenChange(false);
      setName('');
      setUrl('');
      setYaml('');
      setInterval('');
      onCreated();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content
          aria-describedby={undefined}
          className="starline-glass-overlay fixed left-1/2 top-1/2 z-modal w-[calc(100vw-24px)] max-w-[520px] -translate-x-1/2 -translate-y-1/2 rounded-xl border border-line-strong p-5 shadow-overlay focus:outline-none space-y-4"
        >
          <div className="flex items-center justify-between gap-2">
            <Dialog.Title className="text-base font-semibold text-text">
              {t('profiles.addDialog.title')}
            </Dialog.Title>
            <Dialog.Close asChild>
              <Button variant="ghost" size="xs" aria-label={t('common.close')} className="h-7 w-7 px-0">
                <X className="h-4 w-4" />
              </Button>
            </Dialog.Close>
          </div>

          <SegmentedSwitch<ProfileKind>
            value={kind}
            onChange={(k) => {
              setKind(k);
              setError(null);
            }}
            ariaLabel={t('profiles.addDialog.kind')}
            options={[
              { value: 'remote', label: t('profiles.kind.remote') },
              { value: 'local', label: t('profiles.kind.local') },
            ]}
          />

          <form
            onSubmit={(e) => {
              e.preventDefault();
              void handleCreate();
            }}
            className="space-y-4"
          >
            <div className="space-y-3">
              <label className="block space-y-1">
                <span className="text-xs font-medium text-text-2">{t('profiles.addDialog.name')}</span>
                <input
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t('profiles.addDialog.namePlaceholder')}
                  className="h-9 w-full rounded-lg border border-line bg-sunken px-3 text-xs text-text placeholder:text-text-faint"
                />
              </label>

              {kind === 'remote' ? (
                <>
                  <label className="block space-y-1">
                    <span className="text-xs font-medium text-text-2">{t('profiles.addDialog.url')}</span>
                    <div className="flex h-9 items-center gap-2 rounded-lg border border-line bg-sunken px-3 transition-colors focus-within:border-focus focus-within:ring-1 focus-within:ring-focus">
                      <Link2 className="h-3.5 w-3.5 text-text-faint shrink-0" />
                      <input
                        type="url"
                        value={url}
                        onChange={(e) => setUrl(e.target.value)}
                        placeholder={t('profiles.addDialog.urlPlaceholder')}
                        className="h-full flex-1 min-w-0 bg-transparent border-0 font-mono text-xs text-text placeholder:text-text-faint outline-none focus:outline-none focus-visible:outline-none focus:ring-0"
                      />
                    </div>
                  </label>
                  <div className="space-y-1.5">
                    <span className="block text-xs font-medium text-text-2">
                      {tr('自动更新频率', 'Auto-update interval')}
                    </span>
                    <SegmentedSwitch<string>
                      value={interval}
                      onChange={setInterval}
                      ariaLabel={t('profiles.addDialog.interval')}
                      options={[
                        { value: '', label: tr('使用当前默认值', 'Current default') },
                        { value: '360', label: '6h' },
                        { value: '720', label: '12h' },
                        { value: '1440', label: '24h' },
                        { value: '0', label: tr('手动', 'Manual') },
                      ]}
                    />
                  </div>
                </>
              ) : (
                <label className="block space-y-1">
                  <span className="text-xs font-medium text-text-2">{t('profiles.addDialog.yaml')}</span>
                  <textarea
                    rows={8}
                    value={yaml}
                    onChange={(e) => setYaml(e.target.value)}
                    placeholder="proxies:&#10;  - ..."
                    className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                  />
                </label>
              )}
            </div>

            {error && (
              <div role="alert" className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                {error}
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="secondary" size="sm" onClick={() => onOpenChange(false)}>
                {t('common.cancel')}
              </Button>
              <Button
                type="submit"
                variant="solid"
                size="sm"
                loading={pending}
              >
                {t('profiles.addDialog.submit')}
              </Button>
            </div>
          </form>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
