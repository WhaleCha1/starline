import type { ReactNode } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { Loader2, Menu, Search } from 'lucide-react';
import type { ProxyMode, SysProxyStatusResponse } from '../../types';
import { useI18n } from '../../i18n';
import { cn } from '../../lib/format';
import { PageShell } from './PageShell';
import { SegmentedSwitch, type SegmentedOption } from './SegmentedSwitch';
import { StatusPill, type StatusPillState } from './StatusPill';

export type SysProxyOwnership = 'off' | 'self' | 'external';

function normalizeProxyEndpoint(raw?: string): string {
  if (!raw) return '';
  return raw.trim().replace(/^https?:\/\//i, '').replace(/\/+$/, '').toLowerCase();
}

export function resolveSysProxyState(
  sysProxy: SysProxyStatusResponse | null | undefined,
  fallbackExpected?: string,
): {
  state: SysProxyOwnership;
  actualServer: string;
  expectedServer: string;
} {
  const actualRaw = (sysProxy?.server ?? '').trim();
  const expectedRaw = (sysProxy?.expected_server || fallbackExpected || '').trim();
  const actual = normalizeProxyEndpoint(actualRaw);
  const expected = normalizeProxyEndpoint(expectedRaw);

  if (!sysProxy?.enabled) {
    return {
      state: 'off',
      actualServer: actual || actualRaw,
      expectedServer: expected || expectedRaw,
    };
  }
  // If Starline has NOT marked sysproxy as owned (dirty=false), an active OS proxy
  // belongs to another application (e.g. Clash Verge Rev) even if it shares port 7897.
  if (!sysProxy.dirty || (actual && expected && actual !== expected)) {
    return {
      state: 'external',
      actualServer: actual || actualRaw,
      expectedServer: expected || expectedRaw,
    };
  }
  return {
    state: 'self',
    actualServer: actual || expected,
    expectedServer: expected || actual,
  };
}

export function sysProxyNeedsRecovery(
  sysProxy: SysProxyStatusResponse | null | undefined,
  kernelConnected: boolean,
): boolean {
  if (!sysProxy?.dirty) return false;
  // Normal runtime: Starline enabled sysproxy AND kernel is running -> healthy, not crash residue.
  if (sysProxy.enabled && kernelConnected) return false;
  return true;
}

export interface TopbarProps {
  title: string;
  status: StatusPillState;
  statusLabel?: string;
  sysProxyEnabled?: boolean;
  sysProxyOwnership?: SysProxyOwnership;
  sysProxyServer?: string;
  sysProxySupported?: boolean;
  sysProxyPending?: boolean;
  onToggleSysProxy?: (next: boolean) => void;
  mode?: ProxyMode;
  modePending?: boolean;
  modeDisabled?: boolean;
  onModeChange?: (mode: ProxyMode) => void;
  onOpenCommand?: () => void;
  onOpenMobileMenu?: () => void;
  extraRight?: ReactNode;
  className?: string;
}

export function Topbar({
  title,
  status,
  statusLabel,
  sysProxyEnabled = false,
  sysProxyOwnership,
  sysProxyServer,
  sysProxySupported = true,
  sysProxyPending = false,
  onToggleSysProxy,
  mode,
  modePending = false,
  modeDisabled = false,
  onModeChange,
  onOpenCommand,
  onOpenMobileMenu,
  extraRight,
  className,
}: TopbarProps) {
  const { t } = useI18n();
  const effectiveOwnership: SysProxyOwnership =
    sysProxyOwnership ?? (sysProxyEnabled ? 'self' : 'off');
  const isSelfActive = effectiveOwnership === 'self';
  const isExternalActive = effectiveOwnership === 'external';
  const modeOptions: ReadonlyArray<SegmentedOption<ProxyMode>> = [
    { value: 'rule', label: t('topbar.mode.rule'), title: t('topbar.mode.ruleTitle') },
    { value: 'global', label: t('topbar.mode.global'), title: t('topbar.mode.globalTitle') },
    { value: 'direct', label: t('topbar.mode.direct'), title: t('topbar.mode.directTitle') },
  ];
  const serverSuffix = sysProxyServer ? ` (${sysProxyServer})` : '';

  return (
    <header
      className={cn(
        'sticky top-0 z-sticky h-[var(--layout-topbar-h)] border-b border-line-subtle starline-glass-topbar shrink-0',
        className,
      )}
    >
      <PageShell className="flex h-full items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          {onOpenMobileMenu && (
            <button
              type="button"
              onClick={onOpenMobileMenu}
              aria-label={t('nav.openMenu')}
              className="inline-flex md:hidden h-7 w-7 items-center justify-center rounded-md border border-line-subtle bg-overlay/25 shadow-inset-highlight text-text-2 hover:text-text hover:border-line-strong hover:bg-hover/45 transition-colors cursor-pointer shrink-0"
            >
              <Menu className="h-4 w-4" />
            </button>
          )}
          <h1 className="text-title font-semibold tracking-tight text-text cjk-label cjk-truncate">
            {title}
          </h1>
          <StatusPill
            state={status}
            label={statusLabel}
            reserveLabels={[
              t('topbar.status.live'),
              t('topbar.status.stopped'),
              t('topbar.status.external'),
              t('topbar.status.degraded'),
              t('topbar.status.offline'),
            ]}
          />
        </div>

        <div className="flex items-center gap-2.5 shrink-0">
          {extraRight}

          {onToggleSysProxy && (
            <div
              className={cn(
                'inline-flex items-center gap-2 h-7 rounded-md border px-2.5 text-xs font-medium shadow-inset-highlight transition-colors',
                isSelfActive
                  ? 'border-accent-border/65 bg-accent-soft/45 text-accent'
                  : isExternalActive
                    ? 'border-warn-border/35 bg-warn-soft/20 text-warn'
                    : 'border-line-subtle bg-overlay/25 text-text-2',
                !sysProxySupported && 'opacity-55',
              )}
              title={
                !sysProxySupported
                  ? t('topbar.sysproxy.unsupported')
                  : isSelfActive
                    ? t('topbar.sysproxy.titleSelf', { server: serverSuffix })
                    : isExternalActive
                      ? t('topbar.sysproxy.titleExternal', { server: serverSuffix })
                      : t('topbar.sysproxy.titleOff')
              }
            >
              {sysProxyPending ? (
                <Loader2 className="h-3 w-3 animate-spin shrink-0" />
              ) : (
                <span
                  className={cn(
                    'h-1.5 w-1.5 rounded-full shrink-0',
                    isSelfActive
                      ? 'bg-accent starline-beacon'
                      : isExternalActive
                        ? 'bg-warn'
                        : 'bg-text-faint',
                  )}
                  aria-hidden="true"
                />
              )}
              <span className="whitespace-nowrap hidden sm:inline">
                {isExternalActive ? t('topbar.sysproxy.external') : t('topbar.sysproxy')}
              </span>
              <span className="whitespace-nowrap font-mono text-micro tabular-nums">
                {isSelfActive
                  ? t('common.on')
                  : isExternalActive
                    ? sysProxyServer
                      ? sysProxyServer.split(':').pop() || t('common.external')
                      : t('common.external')
                    : t('common.off')}
              </span>
              <Switch.Root
                checked={isSelfActive}
                disabled={sysProxyPending || !sysProxySupported}
                onCheckedChange={onToggleSysProxy}
                aria-label={
                  isSelfActive
                    ? t('topbar.sysproxy.ariaDisable')
                    : isExternalActive
                      ? t('topbar.sysproxy.ariaTakeover')
                      : t('topbar.sysproxy.ariaEnable')
                }
                className="relative inline-flex h-6 w-8 shrink-0 cursor-pointer items-center justify-center rounded-sm bg-transparent disabled:cursor-not-allowed"
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'inline-flex h-4 w-7 items-center rounded-full border transition-colors',
                    isSelfActive
                      ? 'bg-accent border-accent-border'
                      : 'bg-overlay/45 border-line-strong/60',
                  )}
                >
                  <Switch.Thumb
                    className={cn(
                      'block h-2.5 w-2.5 rounded-full shadow-card transition-transform',
                      isSelfActive
                        ? 'translate-x-[14px] bg-on-accent'
                        : 'translate-x-[2px] bg-text-3',
                    )}
                  />
                </span>
              </Switch.Root>
            </div>
          )}

          {mode && onModeChange && (
            <div
              className="hidden sm:inline-flex items-center"
              title={modeDisabled ? t('topbar.mode.disabled') : undefined}
            >
              <SegmentedSwitch<ProxyMode>
                value={mode}
                options={modeOptions}
                onChange={onModeChange}
                disabled={modePending || modeDisabled}
                size="sm"
                ariaLabel={t('topbar.mode.aria')}
              />
            </div>
          )}

          {onOpenCommand && (
            <button
              type="button"
              onClick={onOpenCommand}
              aria-label={t('topbar.commandAria')}
              className="inline-flex items-center gap-1.5 h-7 rounded-md border border-line-subtle bg-overlay/25 shadow-inset-highlight px-2.5 text-micro text-text-2 hover:border-line-strong hover:bg-hover/45 hover:text-text transition-colors cursor-pointer whitespace-nowrap"
            >
              <Search className="h-3.5 w-3.5 text-text-3 shrink-0" />
              <span className="hidden lg:inline">{t('topbar.command')}</span>
              <kbd className="hidden sm:inline rounded-sm bg-canvas/30 border border-line-subtle px-1 py-0 font-mono text-micro text-text-3">
                Ctrl K
              </kbd>
            </button>
          )}
        </div>
      </PageShell>
    </header>
  );
}
