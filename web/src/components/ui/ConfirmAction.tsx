import { useEffect, useState, type ReactNode } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { AlertTriangle, Loader2, ShieldAlert, X } from 'lucide-react';
import { useI18n } from '../../i18n';
import { cn } from '../../lib/format';

export type ConfirmTone = 'default' | 'warn' | 'danger';

export interface ConfirmActionProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: ReactNode;
  /** Optional extra consequence/scope notice */
  impact?: ReactNode;
  /** If set, user must type this exact word to enable the confirm button */
  confirmWord?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: ConfirmTone;
  pending?: boolean;
  error?: string | null;
  onConfirm: () => void | Promise<void>;
}

const CONFIRM_BTN_STYLE: Record<ConfirmTone, string> = {
  default:
    'bg-accent text-on-accent hover:bg-accent-hover border-transparent',
  warn: 'bg-warn-soft text-warn border-warn-border hover:bg-hover',
  danger: 'bg-err-soft text-err border-err-border hover:bg-drift-soft',
};

export function ConfirmAction({
  open,
  onOpenChange,
  title,
  description,
  impact,
  confirmWord,
  confirmLabel,
  cancelLabel,
  tone = 'default',
  pending = false,
  error = null,
  onConfirm,
}: ConfirmActionProps) {
  const { t } = useI18n();
  const [typed, setTyped] = useState('');
  const resolvedConfirmLabel = confirmLabel ?? t('common.confirmExec');
  const resolvedCancelLabel = cancelLabel ?? t('common.cancel');

  useEffect(() => {
    if (!open) setTyped('');
  }, [open]);

  const wordMatched = !confirmWord || typed.trim() === confirmWord;
  const canConfirm = wordMatched && !pending;

  const handleConfirm = async () => {
    if (!canConfirm) return;
    await onConfirm();
  };

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!pending) onOpenChange(next);
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop" />
        <Dialog.Content
          onEscapeKeyDown={(e) => {
            if (pending) e.preventDefault();
          }}
          onPointerDownOutside={(e) => {
            if (pending) e.preventDefault();
          }}
          className="fixed left-1/2 top-1/2 z-modal w-[calc(100vw-24px)] max-w-[440px] -translate-x-1/2 -translate-y-1/2 rounded-xl border starline-glass-overlay p-5 focus:outline-none"
        >
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-center gap-2 min-w-0">
              {tone === 'danger' ? (
                <ShieldAlert className="h-4 w-4 text-err shrink-0" />
              ) : tone === 'warn' ? (
                <AlertTriangle className="h-4 w-4 text-warn shrink-0" />
              ) : null}
              <Dialog.Title className="text-base font-semibold text-text">
                {title}
              </Dialog.Title>
            </div>
            <Dialog.Close asChild>
              <button
                type="button"
                disabled={pending}
                aria-label={t('common.closeDialog')}
                className="inline-flex h-6 w-6 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer disabled:opacity-40"
              >
                <X className="h-4 w-4" />
              </button>
            </Dialog.Close>
          </div>

          <Dialog.Description asChild>
            <div className="mt-2.5 text-sm leading-relaxed text-text-2">
              {description}
            </div>
          </Dialog.Description>

          {impact && (
            <div
              className={cn(
                'mt-3 rounded-lg border px-3 py-2.5 text-xs leading-relaxed',
                tone === 'danger'
                  ? 'border-err-border bg-err-soft/50 text-err'
                  : tone === 'warn'
                    ? 'border-warn-border bg-warn-soft/50 text-warn'
                    : 'border-line-subtle bg-sunken text-text-2',
              )}
            >
              {impact}
            </div>
          )}

          {confirmWord && (
            <div className="mt-3.5">
              <label
                htmlFor="confirm-word-input"
                className="block text-xs text-text-3 mb-1.5"
              >
                {t('common.typeToConfirm')}{' '}
                <code className="rounded-sm bg-sunken border border-line-subtle px-1.5 py-0.5 font-mono text-text">
                  {confirmWord}
                </code>{' '}
                {t('common.toConfirmSuffix')}
              </label>
              <input
                id="confirm-word-input"
                type="text"
                autoComplete="off"
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.nativeEvent.isComposing && canConfirm) {
                    void handleConfirm();
                  }
                }}
                placeholder={confirmWord}
                className="h-8 w-full rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text placeholder:text-text-faint hover:border-line-strong"
              />
            </div>
          )}

          {error && (
            <div className="mt-3 rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
              {error}
            </div>
          )}

          <div className="mt-5 flex items-center justify-end gap-2">
            <Dialog.Close asChild>
              <button
                type="button"
                disabled={pending}
                className="inline-flex h-8 items-center rounded-md border border-line bg-raised px-3 text-xs font-medium text-text-2 hover:bg-hover hover:text-text cursor-pointer disabled:opacity-50"
              >
                {resolvedCancelLabel}
              </button>
            </Dialog.Close>
            <button
              type="button"
              disabled={!canConfirm}
              onClick={() => void handleConfirm()}
              className={cn(
                'inline-flex h-8 items-center gap-1.5 rounded-md border px-3 text-xs font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed',
                CONFIRM_BTN_STYLE[tone],
              )}
            >
              {pending && <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />}
              <span>{resolvedConfirmLabel}</span>
            </button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
