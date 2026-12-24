import type { ReactNode } from 'react';
import { NavLink } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tooltip from '@radix-ui/react-tooltip';
import {
  Activity,
  BookOpen,
  FileCode2,
  GitBranch,
  Home,
  Layers,
  ListFilter,
  PanelLeftClose,
  PanelLeftOpen,
  ScrollText,
  Settings,
  Stethoscope,
  X,
} from 'lucide-react';
import { cn } from '../../lib/format';

export type NavBadgeState = 'none' | 'running' | 'warn' | 'error';

export interface NavItemConfig {
  to: string;
  label: string;
  icon: typeof GitBranch;
  section: 'primary' | 'troubleshoot' | 'utility';
  badge?: NavBadgeState;
  badgeTitle?: string;
}

export const DEFAULT_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/', label: '概览', icon: Home, section: 'primary' },
  { to: '/proxies', label: '代理', icon: Layers, section: 'primary' },
  { to: '/routing', label: '路由', icon: GitBranch, section: 'primary' },
  { to: '/rules', label: '规则', icon: ListFilter, section: 'primary' },
  { to: '/connections', label: '连接', icon: Activity, section: 'troubleshoot' },
  { to: '/diagnostics', label: '诊断', icon: Stethoscope, section: 'troubleshoot' },
  { to: '/logs', label: '日志', icon: ScrollText, section: 'troubleshoot' },
  { to: '/config', label: '配置', icon: FileCode2, section: 'utility' },
  { to: '/settings', label: '设置', icon: Settings, section: 'utility' },
  { to: '/guide', label: '使用指南', icon: BookOpen, section: 'utility' },
];

export interface SidebarProps {
  collapsed: boolean;
  onToggleCollapse: () => void;
  mobileOpen?: boolean;
  onMobileOpenChange?: (open: boolean) => void;
  badges?: Partial<Record<string, NavBadgeState>>;
  badgeTitles?: Partial<Record<string, string>>;
  items?: ReadonlyArray<NavItemConfig>;
  brandSlot?: ReactNode;
  className?: string;
}

function StatusDot({ state, title }: { state: NavBadgeState; title?: string }) {
  if (state === 'none') return null;
  if (state === 'error') {
    return (
      <span
        className="h-1.5 w-1.5 rounded-full bg-err shrink-0"
        title={title ?? '异常'}
        aria-label={title ?? '异常'}
      />
    );
  }
  if (state === 'warn') {
    return (
      <span
        className="h-1.5 w-1.5 rounded-full bg-warn shrink-0"
        title={title ?? '警告'}
        aria-label={title ?? '警告'}
      />
    );
  }
  return (
    <span
      className="h-1.5 w-1.5 rounded-full bg-accent dot-pulse shrink-0"
      title={title ?? '运行中'}
      aria-label={title ?? '运行中'}
    />
  );
}

function NavRow({
  item,
  collapsed,
  badge,
  badgeTitle,
  onNavigate,
}: {
  item: NavItemConfig;
  collapsed: boolean;
  badge: NavBadgeState;
  badgeTitle?: string;
  onNavigate?: () => void;
}) {
  const Icon = item.icon;
  const link = (
    <NavLink
      to={item.to}
      end={item.to === '/'}
      onClick={onNavigate}
      aria-label={collapsed ? item.label : undefined}
      className={({ isActive }) =>
        cn(
          'group relative flex items-center h-8 rounded-md text-xs font-medium transition-colors select-none',
          collapsed ? 'justify-center px-0' : 'gap-2.5 px-2.5',
          isActive
            ? 'bg-selected text-text'
            : 'text-text-2 hover:bg-hover/70 hover:text-text',
        )
      }
    >
      {({ isActive }) => (
        <>
          <Icon
            className={cn(
              'h-4 w-4 shrink-0',
              isActive ? 'text-accent' : 'text-text-3 group-hover:text-text-2',
            )}
            strokeWidth={1.75}
          />
          {!collapsed && (
            <>
              <span className="flex-1 min-w-0 cjk-truncate">{item.label}</span>
              <StatusDot state={badge} title={badgeTitle} />
            </>
          )}
          {collapsed && badge !== 'none' && (
            <span className="absolute right-1.5 top-1.5">
              <StatusDot state={badge} title={badgeTitle} />
            </span>
          )}
        </>
      )}
    </NavLink>
  );

  if (!collapsed) return link;

  return (
    <Tooltip.Root delayDuration={180}>
      <Tooltip.Trigger asChild>{link}</Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content
          side="right"
          sideOffset={8}
          className="z-popover rounded-md border border-line bg-overlay px-2 py-1 text-micro font-medium text-text shadow-float"
        >
          {item.label}
          <Tooltip.Arrow className="fill-line" />
        </Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip.Root>
  );
}

function SidebarContent({
  collapsed,
  onToggleCollapse,
  badges,
  badgeTitles,
  items,
  brandSlot,
  onNavigate,
  isMobile = false,
}: {
  collapsed: boolean;
  onToggleCollapse: () => void;
  badges?: Partial<Record<string, NavBadgeState>>;
  badgeTitles?: Partial<Record<string, string>>;
  items: ReadonlyArray<NavItemConfig>;
  brandSlot?: ReactNode;
  onNavigate?: () => void;
  isMobile?: boolean;
}) {
  const primary = items.filter((i) => i.section === 'primary');
  const troubleshoot = items.filter((i) => i.section === 'troubleshoot');
  const utility = items.filter((i) => i.section === 'utility');

  const resolveBadge = (item: NavItemConfig): NavBadgeState =>
    badges?.[item.to] ?? item.badge ?? 'none';

  return (
    <div className="flex h-full min-h-0 flex-col bg-sidebar text-text select-none">
      {/* Brand / Collapse header */}
      <div
        className={cn(
          'flex h-[var(--layout-topbar-h)] items-center border-b border-line-subtle shrink-0',
          collapsed ? 'justify-center px-2' : 'justify-between px-3',
        )}
      >
        {!collapsed && (
          <div className="flex items-center gap-2 min-w-0">
            {brandSlot ?? (
              <>
                <span className="inline-flex h-5 w-5 items-center justify-center rounded-sm bg-accent-soft border border-accent-border text-micro font-mono font-semibold text-accent shrink-0">
                  v
                </span>
                <span className="text-sm font-semibold tracking-tight text-text cjk-truncate">
                  starline
                </span>
              </>
            )}
          </div>
        )}
        {isMobile ? (
          <button
            type="button"
            onClick={onNavigate}
            aria-label="关闭导航菜单"
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        ) : (
          <button
            type="button"
            onClick={onToggleCollapse}
            title={collapsed ? '展开侧栏 (Ctrl+B)' : '收起侧栏 (Ctrl+B)'}
            aria-label={collapsed ? '展开侧栏' : '收起侧栏'}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer shrink-0"
          >
            {collapsed ? (
              <PanelLeftOpen className="h-4 w-4" />
            ) : (
              <PanelLeftClose className="h-4 w-4" />
            )}
          </button>
        )}
      </div>

      {/* Navigation groups */}
      <nav
        aria-label="主导航"
        className="flex flex-1 min-h-0 flex-col overflow-y-auto px-2 py-3 gap-4"
      >
        <div className="space-y-1">
          {!collapsed && (
            <div className="px-2.5 pb-1 text-micro font-medium text-text-faint cjk-label">
              日常使用
            </div>
          )}
          {primary.map((item) => (
            <NavRow
              key={item.to}
              item={item}
              collapsed={collapsed}
              badge={resolveBadge(item)}
              badgeTitle={badgeTitles?.[item.to] ?? item.badgeTitle}
              onNavigate={onNavigate}
            />
          ))}
        </div>

        <div className="space-y-1">
          {!collapsed && (
            <div className="px-2.5 pb-1 text-micro font-medium text-text-faint cjk-label">
              诊断排障
            </div>
          )}
          {troubleshoot.map((item) => (
            <NavRow
              key={item.to}
              item={item}
              collapsed={collapsed}
              badge={resolveBadge(item)}
              badgeTitle={badgeTitles?.[item.to] ?? item.badgeTitle}
              onNavigate={onNavigate}
            />
          ))}
        </div>
      </nav>

      {/* Bottom utility group */}
      <div className="border-t border-line-subtle px-2 py-2.5 space-y-1 shrink-0">
        {utility.map((item) => (
          <NavRow
            key={item.to}
            item={item}
            collapsed={collapsed}
            badge={resolveBadge(item)}
            badgeTitle={badgeTitles?.[item.to] ?? item.badgeTitle}
            onNavigate={onNavigate}
          />
        ))}
      </div>
    </div>
  );
}

export function Sidebar({
  collapsed,
  onToggleCollapse,
  mobileOpen = false,
  onMobileOpenChange,
  badges,
  badgeTitles,
  items = DEFAULT_NAV_ITEMS,
  brandSlot,
  className,
}: SidebarProps) {
  return (
    <Tooltip.Provider delayDuration={180}>
      {/* Desktop rail */}
      <aside
        data-collapsed={collapsed ? 'true' : 'false'}
        className={cn(
          'hidden md:flex flex-col shrink-0 border-r border-line-subtle bg-sidebar transition-[width] duration-150 ease-out overflow-hidden',
          collapsed
            ? 'w-[var(--layout-sidebar-collapsed-w)]'
            : 'w-[var(--layout-sidebar-w)]',
          className,
        )}
      >
        <SidebarContent
          collapsed={collapsed}
          onToggleCollapse={onToggleCollapse}
          badges={badges}
          badgeTitles={badgeTitles}
          items={items}
          brandSlot={brandSlot}
        />
      </aside>

      {/* Mobile drawer (Radix Dialog for accessible focus trap + Esc) */}
      <Dialog.Root open={mobileOpen} onOpenChange={onMobileOpenChange}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop md:hidden" />
          <Dialog.Content
            aria-describedby={undefined}
            className="fixed inset-y-0 left-0 z-drawer w-[var(--layout-sidebar-w)] border-r border-line bg-sidebar shadow-overlay md:hidden focus:outline-none"
          >
            <Dialog.Title className="sr-only">导航菜单</Dialog.Title>
            <SidebarContent
              collapsed={false}
              onToggleCollapse={onToggleCollapse}
              badges={badges}
              badgeTitles={badgeTitles}
              items={items}
              brandSlot={brandSlot}
              isMobile
              onNavigate={() => onMobileOpenChange?.(false)}
            />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </Tooltip.Provider>
  );
}
