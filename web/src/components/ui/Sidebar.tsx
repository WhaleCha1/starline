import { useState, type ReactNode } from 'react';
import { NavLink } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tooltip from '@radix-ui/react-tooltip';
import {
  ChevronDown,
  ChevronRight,
  GitBranch,
  Home,
  Layers,
  ListFilter,
  PanelLeftClose,
  PanelLeftOpen,
  Rss,
  Settings,
  Stethoscope,
  X,
} from 'lucide-react';
import { cn } from '../../lib/format';

export type NavBadgeState = 'none' | 'running' | 'warn' | 'error';

export interface NavItemConfig {
  to: string;
  label: string;
  icon: typeof Home;
  section: 'primary' | 'troubleshoot' | 'pro' | 'utility';
  badge?: NavBadgeState;
  badgeTitle?: string;
}

/**
 * Starline MVP 5-page independent VPN navigation.
 * Legacy routes (/connections, /logs) live inside /diagnostics tabs;
 * /guide lives inside /settings; /routing and /rules are unlocked in the
 * collapsible "专业视图" group when proMode is enabled.
 */
export const DEFAULT_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/', label: '首页', icon: Home, section: 'primary' },
  { to: '/proxies', label: '线路', icon: Layers, section: 'primary' },
  { to: '/profiles', label: '订阅', icon: Rss, section: 'primary' },
  { to: '/diagnostics', label: '诊断', icon: Stethoscope, section: 'troubleshoot' },
  { to: '/settings', label: '设置', icon: Settings, section: 'utility' },
];

export const PRO_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/routing', label: '路由', icon: GitBranch, section: 'pro' },
  { to: '/rules', label: '规则', icon: ListFilter, section: 'pro' },
];

/**
 * Minimal geometric Starline brand mark:
 * One primary 4-point star + one unbroken elliptical orbital arc.
 * Uses CSS tokens only (zero hardcoded colors).
 */
export function StarlineMark({ className }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 28 28"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={cn('h-6 w-6 shrink-0', className)}
      aria-hidden="true"
    >
      <ellipse
        cx="14"
        cy="14.5"
        rx="11.2"
        ry="5"
        transform="rotate(-24 14 14.5)"
        stroke="currentColor"
        strokeWidth="1.4"
        strokeOpacity="0.62"
      />
      <path
        d="M14 5.2L15.75 11.75L22.3 13.5L15.75 15.25L14 21.8L12.25 15.25L5.7 13.5L12.25 11.75L14 5.2Z"
        fill="currentColor"
      />
      <circle cx="23.2" cy="10.4" r="1.35" fill="currentColor" fillOpacity="0.82" />
    </svg>
  );
}

export interface SidebarProps {
  collapsed: boolean;
  onToggleCollapse: () => void;
  mobileOpen?: boolean;
  onMobileOpenChange?: (open: boolean) => void;
  badges?: Partial<Record<string, NavBadgeState>>;
  badgeTitles?: Partial<Record<string, string>>;
  items?: ReadonlyArray<NavItemConfig>;
  proMode?: boolean;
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
          'group relative flex items-center h-9 rounded-lg text-xs font-medium transition-colors duration-150 select-none',
          collapsed ? 'justify-center px-0' : 'gap-2.5 px-3',
          isActive
            ? 'bg-selected text-text shadow-inset-highlight'
            : 'text-text-2 hover:bg-hover/70 hover:text-text',
        )
      }
    >
      {({ isActive }) => (
        <>
          {isActive && !collapsed && (
            <span
              className="absolute left-0 top-2 bottom-2 w-0.5 rounded-full bg-accent"
              aria-hidden="true"
            />
          )}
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
          className="z-popover rounded-md border border-line bg-overlay px-2.5 py-1 text-micro font-medium text-text shadow-float"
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
  proMode = false,
  brandSlot,
  onNavigate,
  isMobile = false,
}: {
  collapsed: boolean;
  onToggleCollapse: () => void;
  badges?: Partial<Record<string, NavBadgeState>>;
  badgeTitles?: Partial<Record<string, string>>;
  items: ReadonlyArray<NavItemConfig>;
  proMode?: boolean;
  brandSlot?: ReactNode;
  onNavigate?: () => void;
  isMobile?: boolean;
}) {
  const [proExpanded, setProExpanded] = useState(true);
  const primary = items.filter((i) => i.section === 'primary');
  const troubleshoot = items.filter((i) => i.section === 'troubleshoot');
  const proItems = proMode ? [...items.filter((i) => i.section === 'pro'), ...PRO_NAV_ITEMS.filter((p) => !items.some((i) => i.to === p.to))] : [];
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
                <span className="inline-flex h-7 w-7 items-center justify-center rounded-lg bg-accent-soft border border-accent-border text-accent shrink-0">
                  <StarlineMark className="h-5 w-5" />
                </span>
                <div className="min-w-0 leading-none">
                  <span className="block text-sm font-semibold tracking-tight text-text cjk-truncate">
                    Starline
                  </span>
                </div>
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
        className="flex flex-1 min-h-0 flex-col overflow-y-auto px-2.5 py-3.5 gap-4"
      >
        <div className="space-y-1">
          {!collapsed && (
            <div className="px-3 pb-1 text-micro font-medium text-text-faint cjk-label">
              连接管理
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

        {troubleshoot.length > 0 && (
          <div className="space-y-1">
            {!collapsed && (
              <div className="px-3 pb-1 text-micro font-medium text-text-faint cjk-label">
                观测排障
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
        )}

        {proItems.length > 0 && (
          <div className="space-y-1">
            {!collapsed && (
              <button
                type="button"
                aria-expanded={proExpanded}
                onClick={() => setProExpanded((v) => !v)}
                className="flex w-full items-center justify-between px-3 pb-1 text-micro font-medium text-text-faint hover:text-text-2 transition-colors cursor-pointer cjk-label"
              >
                <span>专业视图</span>
                {proExpanded ? (
                  <ChevronDown className="h-3 w-3 shrink-0" />
                ) : (
                  <ChevronRight className="h-3 w-3 shrink-0" />
                )}
              </button>
            )}
            {(collapsed || proExpanded) &&
              proItems.map((item) => (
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
        )}
      </nav>

      {/* Bottom utility group */}
      {utility.length > 0 && (
        <div className="border-t border-line-subtle px-2.5 py-2.5 space-y-1 shrink-0">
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
      )}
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
  proMode = false,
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
          proMode={proMode}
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
              proMode={proMode}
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
