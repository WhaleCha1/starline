import type { MouseEvent as ReactMouseEvent, ReactNode } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { Copy, Loader2, Menu, Minus, Search, Square, X } from 'lucide-react';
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

export interface TopbarWindowControls {
  maximized: boolean;
  onMinimize: () => void;
  onToggleMaximize: () => void;
  onClose: () => void;
  onDragMouseDown: (e: ReactMouseEvent<HTMLElement>) => void;
  onDragDoubleClick: (e: ReactMouseEvent<HTMLElement>) => void;
}

export interface TopbarProps {
  title: string;
  status: StatusPillState;
  statusLabel?: string;
  scrolled?: boolean;
  windowControls?: TopbarWindowControls;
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
  scrolled = false,
  windowControls,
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
  const { locale, t } = useI18n();
  const isEn = locale === 'en-US';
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
      onMouseDown={windowControls?.onDragMouseDown}
      onDoubleClick={windowControls?.onDragDoubleClick}
      className={cn(
        'sticky top-0 z-sticky flex h-[var(--layout-topbar-h)] shrink-0 items-center transition-[background-color,border-color,backdrop-filter] duration-200',
        scrolled
          ? 'starline-glass-topbar border-b border-line-subtle'
          : 'bg-transparent border-b border-transparent backdrop-blur-none',
        windowControls && 'select-none',
        className,
      )}
    >
      <PageShell
        className={cn(
          'flex h-full flex-1 items-center justify-between gap-3',
          windowControls && 'pr-1.5 sm:pr-2',
        )}
      >
        <div className="flex items-center gap-2.5 min-w-0">
          {onOpenMobileMenu && (
            <button
              type="button"
              onClick={onOpenMobileMenu}
              aria-label={t('nav.openMenu')}
              className="inline-flex md:hidden h-7 w-7 items-center justify-center rounded-md starline-glass-control starline-glass-control-hover text-text-2 hover:text-text transition-colors cursor-pointer shrink-0"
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

        <div className="flex items-center gap-2 shrink-0">
          {extraRight}

          {onToggleSysProxy && (
            <div
              className={cn(
                'inline-flex items-center gap-2 h-7 rounded-md px-2.5 text-xs font-medium starline-glass-control transition-colors',
                isSelfActive
                  ? 'border-accent-border/45 bg-accent-soft/25 text-accent'
                  : isExternalActive
                    ? 'border-warn-border/40 bg-warn-soft/15 text-warn'
                    : 'text-text-2',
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
                      : 'bg-overlay/45 border-line-strong/55',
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
                variant="glass"
                ariaLabel={t('topbar.mode.aria')}
              />
            </div>
          )}

          {onOpenCommand && (
            <button
              type="button"
              onClick={onOpenCommand}
              aria-label={t('topbar.commandAria')}
              title={t('topbar.commandAria')}
              className="inline-flex items-center gap-1.5 h-7 rounded-md starline-glass-control starline-glass-control-hover px-2 text-micro text-text-2 hover:text-text transition-colors cursor-pointer whitespace-nowrap"
            >
              <Search className="h-3.5 w-3.5 text-text-3 shrink-0" />
              <kbd className="hidden sm:inline rounded-sm bg-canvas/25 border border-line-subtle px-1 py-0 font-mono text-micro leading-4 text-text-3">
                Ctrl K
              </kbd>
            </button>
          )}
        </div>
      </PageShell>

      {windowControls && (
        <div
          className="inline-flex items-center pr-2 shrink-0"
          data-no-drag
        >
          <span
            className="h-3.5 w-px bg-line-subtle mx-1 shrink-0"
            aria-hidden="true"
          />
          <button
            type="button"
            onClick={windowControls.onMinimize}
            aria-label={isEn ? 'Minimize window' : '最小化窗口'}
            title={isEn ? 'Minimize' : '最小化'}
            className="inline-flex h-7 w-8 items-center justify-center rounded-md text-text-2 hover:bg-hover/45 hover:text-text transition-colors cursor-pointer"
          >
            <Minus className="h-3.5 w-3.5" />
          </button>
          <button
            type="button"
            onClick={windowControls.onToggleMaximize}
            aria-label={
              windowControls.maximized
                ? isEn
                  ? 'Restore window'
                  : '还原窗口'
                : isEn
                  ? 'Maximize window'
                  : '最大化窗口'
            }
            title={
              windowControls.maximized
                ? isEn
                  ? 'Restore'
                  : '还原'
                : isEn
                  ? 'Maximize'
                  : '最大化'
            }
            className="inline-flex h-7 w-8 items-center justify-center rounded-md text-text-2 hover:bg-hover/45 hover:text-text transition-colors cursor-pointer"
          >
            {windowControls.maximized ? (
              <Copy className="h-3 w-3" />
            ) : (
              <Square className="h-3 w-3" />
            )}
          </button>
          <button
            type="button"
            onClick={windowControls.onClose}
            aria-label={isEn ? 'Close to system tray' : '关闭至系统托盘'}
            title={isEn ? 'Close to tray' : '关闭至托盘'}
            className="inline-flex h-7 w-8 items-center justify-center rounded-md text-text-2 hover:bg-err-soft/90 hover:text-err transition-colors cursor-pointer"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}
    </header>
  );
}
