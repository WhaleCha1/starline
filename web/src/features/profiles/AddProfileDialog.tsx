import { useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { X } from 'lucide-react';
import { toast } from 'sonner';
import { useI18n } from '../../i18n';
import { Button } from '../../components/ui';
import { ProfileImportForm } from './ProfileImportForm';

export interface AddProfileDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  isFirstProfile: boolean;
  onCreated: () => void;
  onPortConflict?: (port: number) => void;
}

export function AddProfileDialog({
  open, onOpenChange, isFirstProfile, onCreated, onPortConflict,
}: AddProfileDialogProps) {
  const { t, locale } = useI18n();
  const [pending, setPending] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={(next) => { if (!pending) onOpenChange(next); }}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content
          onOpenAutoFocus={(event) => {
            const input = (event.target as HTMLElement).querySelector<HTMLInputElement>('input[type=url]');
            if (input) {
              event.preventDefault();
              input.focus();
            }
          }}
          className="fixed left-1/2 top-1/2 z-modal max-h-[calc(100dvh-24px)] w-[calc(100vw-24px)] max-w-[580px] -translate-x-1/2 -translate-y-1/2 space-y-5 overflow-y-auto rounded-2xl border border-line-strong bg-raised p-6 text-text shadow-overlay focus:outline-none sm:p-8"
        >
          <div className="flex items-center justify-between gap-2">
            <Dialog.Title className="text-heading font-semibold">{t('profiles.addDialog.title')}</Dialog.Title>
            <Dialog.Close asChild>
              <Button variant="ghost" disabled={pending} aria-label={t('common.close')} className="w-8 px-0">
                <X className="h-4 w-4" />
              </Button>
            </Dialog.Close>
          </div>
          <Dialog.Description className="sr-only">{t('profiles.emptyHint')}</Dialog.Description>
          <ProfileImportForm
            activate={isFirstProfile}
            pending={pending}
            setPending={setPending}
            onCancel={() => onOpenChange(false)}
            onImported={(profile, warnings, conflict, _portable, linked) => {
              if (linked) toast.success(locale === 'en-US' ? `Linked “${profile.name}” to its subscription` : `已为「${profile.name}」关联订阅`);
              if (warnings.length) toast.warning(warnings.join('\n'), { duration: 8000 });
              else if (!linked) toast.success(locale === 'en-US' ? `Imported “${profile.name}”` : `已导入「${profile.name}」`);
              onOpenChange(false);
              onCreated();
              if (conflict) onPortConflict?.(conflict);
            }}
          />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
