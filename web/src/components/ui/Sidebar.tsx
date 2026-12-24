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
import { useI18n, type TranslationKey } from '../../i18n';
import { cn } from '../../lib/format';
import { StarlineMark } from './StarlineArtwork';

export type NavBadgeState = 'none' | 'running' | 'warn' | 'error';

export interface NavItemConfig {
  to: string;
  label: string;
  labelKey?: TranslationKey;
  icon: typeof Home;
  section: 'primary' | 'troubleshoot' | 'pro' | 'utility';
  badge?: NavBadgeState;
  badgeTitle?: string;
}

/**
 * Starline MVP 5-page independent VPN navigation.
 * Legacy routes (/connections, /logs) live inside /diagnostics tabs;
 * /guide lives inside /settings; /routing and /rules are unlocked in the
 * collapsible "Pro Views" group when proMode is enabled.
 */
export const DEFAULT_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/', label: '首页', labelKey: 'nav.home', icon: Home, section: 'primary' },
  { to: '/proxies', label: '线路', labelKey: 'nav.proxies', icon: Layers, section: 'primary' },
  { to: '/profiles', label: '订阅', labelKey: 'nav.profiles', icon: Rss, section: 'primary' },
  { to: '/diagnostics', label: '诊断', labelKey: 'nav.diagnostics', icon: Stethoscope, section: 'troubleshoot' },
  { to: '/settings', label: '设置', labelKey: 'nav.settings', icon: Settings, section: 'utility' },
];

export const PRO_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/routing', label: '路由', labelKey: 'nav.routing', icon: GitBranch, section: 'pro' },
  { to: '/rules', label: '规则', labelKey: 'nav.rules', icon: ListFilter, section: 'pro' },
];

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
  const { t } = useI18n();
  if (state === 'none') return null;
  if (state === 'error') {
    const label = title ?? t('nav.badge.error');
    return (
      <span
        className="h-1.5 w-1.5 rounded-full bg-err shrink-0"
        title={label}
        aria-label={label}
      />
    );
  }
  if (state === 'warn') {
    const label = title ?? t('nav.badge.warn');
    return (
      <span
        className="h-1.5 w-1.5 rounded-full bg-warn shrink-0"
        title={label}
        aria-label={label}
      />
    );
  }
  const label = title ?? t('nav.badge.running');
  return (
    <span
      className="h-1.5 w-1.5 rounded-full bg-accent dot-pulse shrink-0"
      title={label}
      aria-label={label}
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
  const { t } = useI18n();
  const Icon = item.icon;
  const label = item.labelKey ? t(item.labelKey) : item.label;
  const link = (
    <NavLink
      to={item.to}
      end={item.to === '/'}
      onClick={onNavigate}
      aria-label={collapsed ? label : undefined}
      className={({ isActive }) =>
        cn(
          'group relative flex items-center h-8 rounded-md text-xs font-medium transition-colors duration-150 select-none',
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
              className="absolute left-0.5 top-1.5 bottom-1.5 w-0.5 rounded-full bg-accent"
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
              <span className="flex-1 min-w-0 cjk-truncate">{label}</span>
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
          className="z-popover rounded-md border border-line starline-glass-overlay px-2.5 py-1 text-micro font-medium text-text shadow-float"
        >
          {label}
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
  const { t } = useI18n();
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
                <span className="inline-flex h-7 w-7 items-center justify-center rounded-md bg-accent-soft border border-accent-border shadow-inset-highlight text-accent shrink-0">
                  <StarlineMark className="h-[18px] w-[18px]" />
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
            aria-label={t('nav.closeMenu')}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover hover:text-text cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        ) : (
          <button
            type="button"
            onClick={onToggleCollapse}
            title={collapsed ? t('nav.expandSidebarHint') : t('nav.collapseSidebarHint')}
            aria-label={collapsed ? t('nav.expandSidebar') : t('nav.collapseSidebar')}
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
        aria-label={t('nav.mainAria')}
        className="flex flex-1 min-h-0 flex-col overflow-y-auto px-2.5 py-3.5 gap-4"
      >
        <div className="space-y-1">
          {!collapsed && (
            <div className="px-3 pb-1 text-micro font-medium text-text-faint cjk-label">
              {t('nav.section.primary')}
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
                {t('nav.section.troubleshoot')}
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
                <span>{t('nav.section.pro')}</span>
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
  const { t } = useI18n();
  return (
    <>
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
            className="fixed inset-y-0 left-0 z-drawer w-[var(--layout-sidebar-w)] border-r border-line starline-glass-overlay shadow-overlay md:hidden focus:outline-none"
          >
            <Dialog.Title className="sr-only">{t('nav.menuTitle')}</Dialog.Title>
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
    </>
  );
}
