import type { ReactNode } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { AlertTriangle, CheckCircle2, FileDiff, X } from 'lucide-react';
import type { ConfigCheckResult, ConfigDiffEntry } from '../../types';
import { cn } from '../../lib/format';

export interface ConfigDiffDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title?: string;
  checkResult: ConfigCheckResult | null;
  diffs?: ConfigDiffEntry[];
  /** Dedicated footer slot for the gated publish action */
  footerSlot?: ReactNode;
  children?: ReactNode;
}

const CHANGE_BADGE: Record<
  ConfigDiffEntry['change'],
  { label: string; className: string }
> = {
  added: { label: '新增', className: 'bg-ok-soft text-ok border-ok-border' },
  removed: { label: '移除', className: 'bg-err-soft text-err border-err-border' },
  modified: { label: '变更', className: 'bg-warn-soft text-warn border-warn-border' },
};

export function ConfigDiffDrawer({
  open,
  onOpenChange,
  title = '配置校验与结构差异',
  checkResult,
  diffs,
  footerSlot,
  children,
}: ConfigDiffDrawerProps) {
  const entries = diffs ?? checkResult?.diff_summary ?? [];
  const allGreen = Boolean(
    checkResult &&
      checkResult.mihomo_syntax_ok &&
      checkResult.validator_ok &&
      checkResult.fail_count === 0,
  );

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed inset-y-0 right-0 z-drawer flex w-full max-w-[600px] flex-col border-l border-line bg-overlay shadow-overlay focus:outline-none"
        >
          {/* Header */}
          <div className="flex h-12 items-center justify-between gap-3 border-b border-line px-4 shrink-0">
            <div className="flex items-center gap-2 min-w-0">
              <FileDiff className="h-4 w-4 text-accent shrink-0" />
              <Dialog.Title className="text-sm font-semibold text-text cjk-truncate">
                {title}
              </Dialog.Title>
            </div>
            <Dialog.Close asChild>
              <button
                type="button"
                aria-label="关闭差异抽屉"
                className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </Dialog.Close>
          </div>

          {/* Body */}
          <div className="flex-1 overflow-y-auto overscroll-contain p-4 space-y-4">
            {checkResult ? (
              <div
                className={cn(
                  'flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3.5 py-2.5 text-xs',
                  allGreen
                    ? 'border-ok-border bg-ok-soft/60 text-ok'
                    : 'border-err-border bg-err-soft/60 text-err',
                )}
              >
                <div className="inline-flex items-center gap-1.5 font-medium">
                  {allGreen ? (
                    <CheckCircle2 className="h-4 w-4 shrink-0" />
                  ) : (
                    <AlertTriangle className="h-4 w-4 shrink-0" />
                  )}
                  <span>
                    {allGreen ? '校验全部通过，可审阅后发布' : '存在未通过项，已锁定发布'}
                  </span>
                </div>
                <div className="flex items-center gap-2 font-mono text-micro tabular-nums text-text-2">
                  <span>通过 {checkResult.pass_count}</span>
                  <span>警告 {checkResult.warn_count}</span>
                  <span>失败 {checkResult.fail_count}</span>
                  {typeof checkResult.live_vs_repo_rule_diff === 'number' &&
                    checkResult.live_vs_repo_rule_diff !== 0 && (
                      <span className="text-warn">
                        规则差 {checkResult.live_vs_repo_rule_diff}
                      </span>
                    )}
                </div>
              </div>
            ) : (
              <div className="rounded-lg border border-line-subtle bg-sunken px-3.5 py-3 text-xs text-text-3">
                尚未执行配置校验，发布操作保持锁定状态。
              </div>
            )}

            {/* Structured diff list */}
            <div className="space-y-2">
              <div className="text-micro font-medium text-text-3 cjk-label">
                结构差异摘要（{entries.length}）
              </div>
              {entries.length === 0 ? (
                <div className="rounded-lg border border-line-subtle bg-sunken px-4 py-6 text-center text-xs text-text-3">
                  无结构差异或当前校验未上报变更项。
                </div>
              ) : (
                <ul className="divide-y divide-line-subtle rounded-lg border border-line-subtle bg-sunken overflow-hidden">
                  {entries.map((entry, idx) => {
                    const meta = CHANGE_BADGE[entry.change];
                    return (
                      <li
                        key={`${entry.section}-${entry.key}-${idx}`}
                        className="px-3.5 py-2.5 text-xs space-y-1"
                      >
                        <div className="flex items-center gap-2 min-w-0">
                          <span
                            className={cn(
                              'inline-flex items-center h-4 rounded-sm border px-1.5 text-micro font-medium shrink-0',
                              meta.className,
                            )}
                          >
                            {meta.label}
                          </span>
                          <span className="font-mono text-text-3 shrink-0">
                            {entry.section}
                          </span>
                          <span className="font-mono font-medium text-text cjk-truncate">
                            {entry.key}
                          </span>
                        </div>
                        <p className="text-text-2 leading-relaxed">{entry.summary}</p>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>

            {children}
          </div>

          {/* Footer (gated publish controls live strictly here) */}
          {footerSlot && (
            <div className="border-t border-line bg-raised px-4 py-3 shrink-0">
              {footerSlot}
            </div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
