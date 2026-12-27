import { useState, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react';
import { Link, useMatch } from 'react-router-dom';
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
import { cn, formatBytes } from '../../lib/format';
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
 * Starline 5+1 first-class navigation.
 * Legacy routes (/connections, /logs) live inside /diagnostics tabs;
 * /guide lives inside /settings; /routing topology is unlocked in the
 * collapsible "Pro Views" group when proMode is enabled (and always reachable
 * via deep link or CommandPalette).
 */
export const DEFAULT_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/', label: '首页', labelKey: 'nav.home', icon: Home, section: 'primary' },
  { to: '/proxies', label: '线路', labelKey: 'nav.proxies', icon: Layers, section: 'primary' },
  { to: '/rules', label: '规则', labelKey: 'nav.rules', icon: ListFilter, section: 'primary' },
  { to: '/profiles', label: '订阅', labelKey: 'nav.profiles', icon: Rss, section: 'primary' },
  { to: '/diagnostics', label: '诊断', labelKey: 'nav.diagnostics', icon: Stethoscope, section: 'troubleshoot' },
  { to: '/settings', label: '设置', labelKey: 'nav.settings', icon: Settings, section: 'utility' },
];

export const PRO_NAV_ITEMS: ReadonlyArray<NavItemConfig> = [
  { to: '/routing', label: '路由', labelKey: 'nav.routing', icon: GitBranch, section: 'pro' },
];

export interface TrafficRateSample {
  up: number;
  down: number;
}

export interface SidebarTrafficRate {
  upBps: number;
  downBps: number;
  samples: ReadonlyArray<TrafficRateSample>;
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
  trafficRate?: SidebarTrafficRate | null;
  onHeaderDragMouseDown?: (e: ReactMouseEvent<HTMLElement>) => void;
  onHeaderDragDoubleClick?: (e: ReactMouseEvent<HTMLElement>) => void;
  className?: string;
}

function buildSparklinePoints(
  samples: ReadonlyArray<TrafficRateSample>,
  key: 'up' | 'down',
  maxVal: number,
  width: number,
  height: number,
): string {
  const padY = 1.5;
  const usableH = Math.max(1, height - padY * 2);
  if (samples.length === 0) {
    const y = (height - padY).toFixed(1);
    return `0,${y} ${width},${y}`;
  }
  if (samples.length === 1) {
    const v = Math.max(0, samples[0][key]);
    const y = (height - padY - (v / maxVal) * usableH).toFixed(1);
    return `0,${y} ${width},${y}`;
  }
  const stepX = width / (samples.length - 1);
  return samples
    .map((s, idx) => {
      const v = Math.max(0, s[key]);
      const x = (idx * stepX).toFixed(1);
      const y = (height - padY - (v / maxVal) * usableH).toFixed(1);
      return `${x},${y}`;
    })
    .join(' ');
}

function TrafficRateStrip({ rate }: { rate: SidebarTrafficRate }) {
  const { t } = useI18n();
  const width = 160;
  const height = 18;
  let peakUp = Math.max(0, rate.upBps);
  let peakDown = Math.max(0, rate.downBps);
  for (const s of rate.samples) {
    if (s.up > peakUp) peakUp = s.up;
    if (s.down > peakDown) peakDown = s.down;
  }
  const maxVal = Math.max(1024, peakUp, peakDown);
  const upPoints = buildSparklinePoints(rate.samples, 'up', maxVal, width, height);
  const downPoints = buildSparklinePoints(rate.samples, 'down', maxVal, width, height);
  const tooltipSummary = t('sidebar.trafficRateTooltip', {
    up: `${formatBytes(rate.upBps)}/s`,
    down: `${formatBytes(rate.downBps)}/s`,
    peakUp: `${formatBytes(peakUp)}/s`,
    peakDown: `${formatBytes(peakDown)}/s`,
    points: Math.max(1, rate.samples.length),
  });

  return (
    <div
      aria-label={t('sidebar.trafficRateAria')}
      title={tooltipSummary}
      className="px-1.5 pt-0.5 pb-1 space-y-1 select-none"
    >
      <div className="flex items-center justify-between gap-2 font-mono text-micro tabular-nums leading-none">
        <span className="text-accent/90 whitespace-nowrap">
          ↑ {formatBytes(rate.upBps)}/s
        </span>
        <span className="text-ok/90 whitespace-nowrap">
          ↓ {formatBytes(rate.downBps)}/s
        </span>
      </div>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        preserveAspectRatio="none"
        aria-hidden="true"
        className="block h-[18px] w-full overflow-hidden"
      >
        <polyline
          points={upPoints}
          fill="none"
          stroke="var(--activity-upload)"
          strokeWidth={1.25}
          strokeLinecap="round"
          strokeLinejoin="round"
          vectorEffect="non-scaling-stroke"
        />
        <polyline
          points={downPoints}
          fill="none"
          stroke="var(--activity-download)"
          strokeWidth={1.25}
          strokeLinecap="round"
          strokeLinejoin="round"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
    </div>
  );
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
  // Radix asChild merges className as a string, so resolve active styles before slotting.
  const isActive = Boolean(useMatch({ path: item.to, end: item.to === '/' }));
  const link = (
    <Link
      to={item.to}
      onClick={onNavigate}
      aria-label={collapsed ? label : undefined}
      aria-current={isActive ? 'page' : undefined}
      className={cn(
        'group relative flex items-center h-9 rounded-lg border text-xs font-medium transition-[background-color,border-color,color,box-shadow] duration-150 select-none',
        collapsed ? 'justify-center px-0' : 'gap-2.5 px-3',
        isActive
          ? 'starline-glass-nav-active text-text'
          : 'border-transparent text-text-2 hover:bg-hover/45 hover:text-text',
      )}
    >
      <Icon
        className={cn(
          'h-4 w-4 shrink-0 transition-colors duration-150',
          isActive ? 'text-accent' : 'text-text-3 group-hover:text-text-2',
        )}
        strokeWidth={isActive ? 1.85 : 1.65}
      />
      {!collapsed && (
        <>
          <span className="flex-1 min-w-0 cjk-truncate">{label}</span>
          <StatusDot state={badge} title={badgeTitle} />
        </>
      )}
      {collapsed && badge !== 'none' && (
        <span className="absolute right-1.5 top-1.5 flex">
          <StatusDot state={badge} title={badgeTitle} />
        </span>
      )}
    </Link>
  );

  if (!collapsed) return link;

  return (
    <Tooltip.Root delayDuration={180}>
      <Tooltip.Trigger asChild>{link}</Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content
          side="right"
          sideOffset={8}
          className="z-tooltip rounded-md border border-line starline-glass-overlay px-2.5 py-1 text-micro font-medium text-text shadow-float"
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
  trafficRate = null,
  onHeaderDragMouseDown,
  onHeaderDragDoubleClick,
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
  trafficRate?: SidebarTrafficRate | null;
  onHeaderDragMouseDown?: (e: ReactMouseEvent<HTMLElement>) => void;
  onHeaderDragDoubleClick?: (e: ReactMouseEvent<HTMLElement>) => void;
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
    <div className="relative flex h-full min-h-0 flex-col text-text select-none">
      {/* Crisp right-edge hairline so frosted sidebar stays distinct in light mode */}
      <span
        aria-hidden="true"
        className="pointer-events-none absolute inset-y-0 right-0 z-base w-px bg-line/75"
      />
      {/* Brand / Collapse header (no bottom hairline so top band merges seamlessly) */}
      <div
        onMouseDown={!isMobile ? onHeaderDragMouseDown : undefined}
        onDoubleClick={!isMobile ? onHeaderDragDoubleClick : undefined}
        className={cn(
          'flex h-[var(--layout-topbar-h)] items-center shrink-0',
          collapsed ? 'justify-center px-2' : 'justify-between px-3.5',
        )}
      >
        {!collapsed && (
          <div className="flex items-center gap-2 min-w-0">
            {brandSlot ?? (
              <>
                <span className="inline-flex h-6 w-6 items-center justify-center rounded-md text-accent shrink-0">
                  <StarlineMark className="h-[22px] w-[22px]" />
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
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover/55 hover:text-text transition-colors cursor-pointer"
          >
            <X className="h-4 w-4" />
          </button>
        ) : (
          <button
            type="button"
            onClick={onToggleCollapse}
            title={collapsed ? t('nav.expandSidebarHint') : t('nav.collapseSidebarHint')}
            aria-label={collapsed ? t('nav.expandSidebar') : t('nav.collapseSidebar')}
            className="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-3 hover:bg-hover/55 hover:text-text transition-colors cursor-pointer shrink-0"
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
        className="flex flex-1 min-h-0 flex-col overflow-y-auto px-2.5 py-2.5"
      >
        <div className="space-y-1">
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
          <>
            <div className="my-2 mx-2.5 h-px bg-line-subtle shrink-0" role="separator" />
            <div className="space-y-1">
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
          </>
        )}

        {proItems.length > 0 && (
          <>
            <div className="my-2 mx-2.5 h-px bg-line-subtle shrink-0" role="separator" />
            <div className="space-y-1">
            {!collapsed && (
              <button
                type="button"
                aria-expanded={proExpanded}
                onClick={() => setProExpanded((v) => !v)}
                className="flex w-full items-center justify-between px-3 pb-1 text-xs font-medium text-text-faint hover:text-text-2 transition-colors cursor-pointer cjk-label"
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
          </>
        )}
      </nav>

      {/* Bottom traffic micro-bar + utility group */}
      {(utility.length > 0 || (!collapsed && trafficRate)) && (
        <div className="border-t border-line/50 px-2.5 py-2.5 space-y-2 shrink-0">
          {!collapsed && trafficRate && <TrafficRateStrip rate={trafficRate} />}
          {utility.length > 0 && (
            <div className="space-y-1">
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
  trafficRate = null,
  onHeaderDragMouseDown,
  onHeaderDragDoubleClick,
  className,
}: SidebarProps) {
  const { t } = useI18n();
  return (
    <>
      {/* Desktop rail */}
      <aside
        data-collapsed={collapsed ? 'true' : 'false'}
        className={cn(
          'hidden md:flex flex-col shrink-0 border-r-0 starline-glass-sidebar transition-[width] duration-150 ease-out overflow-hidden',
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
          trafficRate={trafficRate}
          onHeaderDragMouseDown={onHeaderDragMouseDown}
          onHeaderDragDoubleClick={onHeaderDragDoubleClick}
        />
      </aside>

      {/* Mobile drawer (Radix Dialog for accessible focus trap + Esc) */}
      <Dialog.Root open={mobileOpen} onOpenChange={onMobileOpenChange}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-drawer starline-modal-backdrop md:hidden" />
          <Dialog.Content
            aria-describedby={undefined}
            className="fixed inset-y-0 left-0 z-drawer w-[var(--layout-sidebar-w)] border-r-0 starline-glass-overlay shadow-overlay md:hidden focus:outline-none"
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
              trafficRate={trafficRate}
              isMobile
              onNavigate={() => onMobileOpenChange?.(false)}
            />
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </>
  );
}
