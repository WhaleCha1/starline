import { useEffect, useState, type ReactNode } from 'react';
import { Command } from 'cmdk';
import * as Dialog from '@radix-ui/react-dialog';
import {
  GitBranch,
  Home,
  Layers,
  ListFilter,
  PanelLeft,
  Rss,
  Search,
  Settings,
  Stethoscope,
  SunMoon,
  Terminal,
  ExternalLink,
} from 'lucide-react';
import type { ProxyMode } from '../../types';
import { useI18n, type TranslationKey } from '../../i18n';
import { cn, DEFAULT_ZASHBOARD_URL, safeHttpUrl } from '../../lib/format';
import { copyProxySnippet } from '../ProxyEnvCopy';

export interface CommandExtraAction {
  id: string;
  group: string;
  label: string;
  keywords?: string[];
  icon?: ReactNode;
  shortcut?: string;
  onSelect: () => void;
}

export interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onNavigate: (path: string) => void;
  onModeChange?: (mode: ProxyMode) => void;
  onToggleSidebar?: () => void;
  onToggleTheme?: () => void;
  proxyUrl?: string;
  zashboardUrl?: string;
  /** Additional safe commands (NEVER pass high-risk publish actions!) */
  extraActions?: CommandExtraAction[];
}

const NAV_COMMANDS: ReadonlyArray<{
  path: string;
  labelKey: TranslationKey;
  keywords: readonly string[];
  icon: typeof Home;
}> = [
  { path: '/', labelKey: 'cmd.nav.home', keywords: ['home', 'overview', 'dashboard', 'status', '首页'], icon: Home },
  { path: '/proxies', labelKey: 'cmd.nav.proxies', keywords: ['proxy', 'group', 'node', 'delay', '线路'], icon: Layers },
  { path: '/rules', labelKey: 'cmd.nav.rules', keywords: ['rule', 'stack', 'template', 'match', 'simulate', '规则', '分流'], icon: ListFilter },
  { path: '/profiles', labelKey: 'cmd.nav.profiles', keywords: ['profile', 'subscription', 'sub', 'import', 'override', '订阅'], icon: Rss },
  { path: '/diagnostics', labelKey: 'cmd.nav.diagnostics', keywords: ['diag', 'cliff', 'probe', 'histogram', 'connections', 'logs', '诊断'], icon: Stethoscope },
  { path: '/settings', labelKey: 'cmd.nav.settings', keywords: ['setting', 'theme', 'density', 'config', 'tun', '设置'], icon: Settings },
  { path: '/settings#guide', labelKey: 'settings.anchor.guide', keywords: ['agent', 'guide', 'cli', 'skill', 'starlinectl', '指南'], icon: Terminal },
  { path: '/routing', labelKey: 'cmd.nav.routing', keywords: ['route', 'flow', 'topology', '路由'], icon: GitBranch },
];

export function CommandPalette({
  open,
  onOpenChange,
  onNavigate,
  onModeChange,
  onToggleSidebar,
  onToggleTheme,
  proxyUrl = '',
  zashboardUrl = DEFAULT_ZASHBOARD_URL,
  extraActions = [],
}: CommandPaletteProps) {
  const { t } = useI18n();
  const [search, setSearch] = useState('');
  const safeZashboardUrl = safeHttpUrl(zashboardUrl);

  useEffect(() => {
    if (!open) setSearch('');
  }, [open]);

  const run = (fn: () => void) => {
    onOpenChange(false);
    fn();
  };

  const extraGroups = new Map<string, CommandExtraAction[]>();
  for (const act of extraActions) {
    const arr = extraGroups.get(act.group) ?? [];
    arr.push(act);
    extraGroups.set(act.group, arr);
  }

  const itemClass = cn(
    'flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-xs text-text-2 cursor-pointer select-none transition-colors',
    'data-[selected=true]:bg-selected/75 data-[selected=true]:text-text',
  );

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed left-1/2 top-[18%] z-modal flex max-h-[min(480px,calc(100dvh-18vh-16px))] w-[calc(100vw-24px)] max-w-[540px] -translate-x-1/2 flex-col overflow-hidden rounded-xl border starline-glass-overlay focus:outline-none isolate"
        >
          <Dialog.Title className="sr-only">{t('cmd.title')}</Dialog.Title>
          <Command label={t('cmd.label')} className="flex min-h-0 flex-1 flex-col">
            <div className="flex items-center gap-2 border border-transparent border-b-line-subtle px-3.5 h-11 shrink-0 transition-colors focus-within:border-focus focus-within:ring-1 focus-within:ring-inset focus-within:ring-focus">
              <Search className="h-4 w-4 text-text-3 shrink-0" />
              <Command.Input
                value={search}
                onValueChange={setSearch}
                placeholder={t('cmd.placeholder')}
                className="flex-1 bg-transparent text-sm text-text placeholder:text-text-faint outline-none focus-visible:outline-none"
              />
              <kbd className="rounded-sm bg-overlay/35 border border-line-subtle px-1.5 py-0.5 font-mono text-micro text-text-3">
                Esc
              </kbd>
            </div>

            <Command.List className="min-h-0 flex-1 max-h-[380px] overflow-y-auto overscroll-contain p-2 space-y-2">
              <Command.Empty className="py-8 text-center text-xs text-text-3">
                {t('cmd.empty')}
              </Command.Empty>

              <Command.Group
                heading={t('cmd.group.nav')}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
              >
                {NAV_COMMANDS.map((cmd) => {
                  const Icon = cmd.icon;
                  const label = t(cmd.labelKey);
                  return (
                    <Command.Item
                      key={cmd.path}
                      value={`${label} ${cmd.keywords.join(' ')}`}
                      onSelect={() => run(() => onNavigate(cmd.path))}
                      className={itemClass}
                    >
                      <Icon className="h-4 w-4 text-text-3 shrink-0" />
                      <span className="flex-1 cjk-truncate">{label}</span>
                    </Command.Item>
                  );
                })}
              </Command.Group>

              {onModeChange && (
                <Command.Group
                  heading={t('cmd.group.mode')}
                  className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
                >
                  <Command.Item
                    value={`${t('cmd.mode.rule')} rule 规则`}
                    onSelect={() => run(() => onModeChange('rule'))}
                    className={itemClass}
                  >
                    <span className="flex-1">{t('cmd.mode.rule')}</span>
                    <span className="font-mono text-micro text-text-3">rule</span>
                  </Command.Item>
                  <Command.Item
                    value={`${t('cmd.mode.global')} global 全局`}
                    onSelect={() => run(() => onModeChange('global'))}
                    className={itemClass}
                  >
                    <span className="flex-1">{t('cmd.mode.global')}</span>
                    <span className="font-mono text-micro text-text-3">global</span>
                  </Command.Item>
                  <Command.Item
                    value={`${t('cmd.mode.direct')} direct 直连`}
                    onSelect={() => run(() => onModeChange('direct'))}
                    className={itemClass}
                  >
                    <span className="flex-1">{t('cmd.mode.direct')}</span>
                    <span className="font-mono text-micro text-text-3">direct</span>
                  </Command.Item>
                </Command.Group>
              )}

              {Array.from(extraGroups.entries()).map(([group, acts]) => (
                <Command.Group
                  key={group}
                  heading={group}
                  className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
                >
                  {acts.map((act) => (
                    <Command.Item
                      key={act.id}
                      value={`${act.label} ${(act.keywords ?? []).join(' ')}`}
                      onSelect={() => run(act.onSelect)}
                      className={itemClass}
                    >
                      {act.icon && <span className="shrink-0 text-text-3">{act.icon}</span>}
                      <span className="flex-1 cjk-truncate">{act.label}</span>
                      {act.shortcut && (
                        <kbd className="rounded-sm bg-overlay/35 border border-line-subtle px-1.5 py-0 font-mono text-micro text-text-3">
                          {act.shortcut}
                        </kbd>
                      )}
                    </Command.Item>
                  ))}
                </Command.Group>
              ))}

              <Command.Group
                heading={t('cmd.group.tools')}
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
              >
                <Command.Item
                  value={`${t('cmd.tool.powershell')} powershell env proxy`}
                  disabled={!proxyUrl}
                  onSelect={() => run(() => void copyProxySnippet('powershell', proxyUrl))}
                  className={itemClass}
                >
                  <Terminal className="h-4 w-4 text-text-3 shrink-0" />
                  <span className="flex-1">{t('cmd.tool.powershell')}</span>
                </Command.Item>
                <Command.Item
                  value={`${t('cmd.tool.bash')} bash curl env proxy`}
                  disabled={!proxyUrl}
                  onSelect={() => run(() => void copyProxySnippet('bash', proxyUrl))}
                  className={itemClass}
                >
                  <Terminal className="h-4 w-4 text-text-3 shrink-0" />
                  <span className="flex-1">{t('cmd.tool.bash')}</span>
                </Command.Item>
                {onToggleSidebar && (
                  <Command.Item
                    value={`${t('cmd.tool.sidebar')} sidebar 折叠 展开`}
                    onSelect={() => run(onToggleSidebar)}
                    className={itemClass}
                  >
                    <PanelLeft className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">{t('cmd.tool.sidebar')}</span>
                    <kbd className="rounded-sm bg-overlay/35 border border-line-subtle px-1.5 py-0 font-mono text-micro text-text-3">
                      Ctrl B
                    </kbd>
                  </Command.Item>
                )}
                {onToggleTheme && (
                  <Command.Item
                    value={`${t('cmd.tool.theme')} theme dark light 主题 暗色 亮色`}
                    onSelect={() => run(onToggleTheme)}
                    className={itemClass}
                  >
                    <SunMoon className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">{t('cmd.tool.theme')}</span>
                  </Command.Item>
                )}
                {safeZashboardUrl && (
                  <Command.Item
                    value={`${t('cmd.tool.zashboard')} zashboard`}
                    onSelect={() =>
                      run(() => window.open(safeZashboardUrl, '_blank', 'noopener,noreferrer'))
                    }
                    className={itemClass}
                  >
                    <ExternalLink className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">{t('cmd.tool.zashboard')}</span>
                  </Command.Item>
                )}
              </Command.Group>
            </Command.List>

            <div className="flex items-center justify-between gap-2 border-t border-line-subtle bg-overlay/20 px-3.5 py-2 text-micro text-text-faint">
              <span>{t('cmd.hint')}</span>
              <span className="font-mono">starline</span>
            </div>
          </Command>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
