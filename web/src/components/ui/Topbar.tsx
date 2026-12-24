import type { ReactNode } from 'react';
import * as Switch from '@radix-ui/react-switch';
import { Loader2, Menu, Search } from 'lucide-react';
import type { ProxyMode, SysProxyStatusResponse } from '../../types';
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

const MODE_OPTIONS: ReadonlyArray<SegmentedOption<ProxyMode>> = [
  { value: 'rule', label: '规则', title: 'Rule 规则分流' },
  { value: 'global', label: '全局', title: 'Global 全局代理' },
  { value: 'direct', label: '直连', title: 'Direct 直连' },
];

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
  const effectiveOwnership: SysProxyOwnership =
    sysProxyOwnership ?? (sysProxyEnabled ? 'self' : 'off');
  const isSelfActive = effectiveOwnership === 'self';
  const isExternalActive = effectiveOwnership === 'external';

  return (
    <header
      className={cn(
        'sticky top-0 z-sticky h-[var(--layout-topbar-h)] border-b border-line-subtle bg-canvas/95 backdrop-blur-sm shrink-0',
        className,
      )}
    >
      <PageShell className="flex h-full items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          {onOpenMobileMenu && (
            <button
              type="button"
              onClick={onOpenMobileMenu}
              aria-label="打开导航菜单"
              className="inline-flex md:hidden h-7 w-7 items-center justify-center rounded-md border border-line-subtle bg-raised text-text-2 hover:text-text hover:bg-hover cursor-pointer shrink-0"
            >
              <Menu className="h-4 w-4" />
            </button>
          )}
          <h1 className="text-title font-semibold text-text cjk-label cjk-truncate">
            {title}
          </h1>
          <StatusPill
            state={status}
            label={statusLabel}
            reserveLabels={['内核运行中', '内核未启动', '外部接管', '控制口断开', '服务离线']}
          />
        </div>

        <div className="flex items-center gap-2 shrink-0">
          {extraRight}

          {onToggleSysProxy && (
            <div
              className={cn(
                'inline-flex items-center gap-2 h-7 rounded-md border px-2 text-xs font-medium transition-colors',
                isSelfActive
                  ? 'border-accent-border bg-accent-soft text-accent'
                  : isExternalActive
                    ? 'border-warn-border bg-warn-soft text-warn'
                    : 'border-line bg-raised text-text-2',
                !sysProxySupported && 'opacity-55',
              )}
              title={
                !sysProxySupported
                  ? '当前环境不支持自动配置系统代理'
                  : isSelfActive
                    ? `系统代理已由 Starline 接管${sysProxyServer ? ` (${sysProxyServer})` : ''}，点击关闭并还原网络`
                    : isExternalActive
                      ? `当前系统代理正指向其他程序${sysProxyServer ? ` (${sysProxyServer})` : ''}，点击开关可切换由 Starline 接管`
                      : '系统代理已关闭，点击开启'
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
                {isExternalActive ? '其他代理' : '系统代理'}
              </span>
              <span className="whitespace-nowrap font-mono text-micro tabular-nums">
                {isSelfActive ? '开' : isExternalActive ? (sysProxyServer ? sysProxyServer.split(':').pop() || '外' : '外') : '关'}
              </span>
              <Switch.Root
                checked={isSelfActive}
                disabled={sysProxyPending || !sysProxySupported}
                onCheckedChange={onToggleSysProxy}
                aria-label={
                  isSelfActive
                    ? '关闭系统代理'
                    : isExternalActive
                      ? '接管系统代理'
                      : '开启系统代理'
                }
                className="relative inline-flex h-6 w-8 shrink-0 cursor-pointer items-center justify-center rounded-sm bg-transparent disabled:cursor-not-allowed"
              >
                <span
                  aria-hidden="true"
                  className={cn(
                    'inline-flex h-4 w-7 items-center rounded-full border transition-colors',
                    isSelfActive
                      ? 'bg-accent border-accent-border'
                      : 'bg-sunken border-line-strong',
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
              title={modeDisabled ? '内核尚未启动，请先导入配置并启动内核' : undefined}
            >
              <SegmentedSwitch<ProxyMode>
                value={mode}
                options={MODE_OPTIONS}
                onChange={onModeChange}
                disabled={modePending || modeDisabled}
                size="sm"
                ariaLabel="运行模式"
              />
            </div>
          )}

          {onOpenCommand && (
            <button
              type="button"
              onClick={onOpenCommand}
              aria-label="打开命令面板 (Ctrl+K)"
              className="inline-flex items-center gap-1.5 h-7 rounded-md border border-line-subtle bg-raised px-2.5 text-micro text-text-2 hover:border-line-strong hover:text-text cursor-pointer whitespace-nowrap"
            >
              <Search className="h-3.5 w-3.5 text-text-3 shrink-0" />
              <span className="hidden lg:inline">命令</span>
              <kbd className="hidden sm:inline rounded-sm bg-sunken border border-line-subtle px-1 py-0 font-mono text-micro text-text-3">
                Ctrl K
              </kbd>
            </button>
          )}
        </div>
      </PageShell>
    </header>
  );
}
