import type { ReactNode } from 'react';
import { ExternalLink, Menu, Search } from 'lucide-react';
import type { ProxyMode } from '../../types';
import { cn } from '../../lib/format';
import { PageShell } from './PageShell';
import { SegmentedSwitch, type SegmentedOption } from './SegmentedSwitch';
import { StatusPill, type StatusPillState } from './StatusPill';

const MODE_OPTIONS: ReadonlyArray<SegmentedOption<ProxyMode>> = [
  { value: 'rule', label: '规则', title: 'Rule 规则分流' },
  { value: 'global', label: '全局', title: 'Global 全局代理' },
  { value: 'direct', label: '直连', title: 'Direct 直连' },
];

export interface TopbarProps {
  title: string;
  status: StatusPillState;
  statusLabel?: string;
  mode?: ProxyMode;
  modePending?: boolean;
  onModeChange?: (mode: ProxyMode) => void;
  onOpenCommand?: () => void;
  onOpenMobileMenu?: () => void;
  zashboardUrl?: string;
  extraRight?: ReactNode;
  className?: string;
}

export function Topbar({
  title,
  status,
  statusLabel,
  mode,
  modePending = false,
  onModeChange,
  onOpenCommand,
  onOpenMobileMenu,
  zashboardUrl = 'https://board.zash.run.place/',
  extraRight,
  className,
}: TopbarProps) {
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
        <StatusPill state={status} label={statusLabel} />
      </div>

      <div className="flex items-center gap-2 shrink-0">
        {extraRight}

        {mode && onModeChange && (
          <div className="hidden sm:inline-flex items-center">
            <SegmentedSwitch<ProxyMode>
              value={mode}
              options={MODE_OPTIONS}
              onChange={onModeChange}
              disabled={modePending}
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

        {zashboardUrl && (
          <a
            href={zashboardUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 h-7 rounded-md border border-line-subtle bg-raised px-2.5 text-micro font-medium text-text-2 hover:border-line-strong hover:text-text whitespace-nowrap"
          >
            <span>Zashboard</span>
            <ExternalLink className="h-3 w-3 text-text-3 shrink-0" />
          </a>
        )}
      </div>
      </PageShell>
    </header>
  );
}
