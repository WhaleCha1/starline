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
import { cn } from '../../lib/format';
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

const NAV_COMMANDS = [
  { path: '/', label: '首页 · 运行状态与常用线路', keywords: ['home', 'overview', 'dashboard', 'status'], icon: Home },
  { path: '/proxies', label: '线路 · 策略组与节点切换', keywords: ['proxy', 'group', 'node', 'delay'], icon: Layers },
  { path: '/profiles', label: '订阅 · 多源订阅与覆写', keywords: ['profile', 'subscription', 'sub', 'import', 'override'], icon: Rss },
  { path: '/diagnostics', label: '诊断 · 断连、连接、规则与日志', keywords: ['diag', 'cliff', 'probe', 'histogram', 'connections', 'logs', 'rules'], icon: Stethoscope },
  { path: '/settings', label: '设置 · 内核、TUN、阈值与外观', keywords: ['setting', 'theme', 'density', 'guide', 'config', 'tun'], icon: Settings },
  { path: '/routing', label: '路由 · 实时流向拓扑（专业视图）', keywords: ['route', 'flow', 'topology'], icon: GitBranch },
  { path: '/rules', label: '规则 · 独立规则模拟与列表（专业视图）', keywords: ['rule', 'match', 'simulate'], icon: ListFilter },
] as const;

export function CommandPalette({
  open,
  onOpenChange,
  onNavigate,
  onModeChange,
  onToggleSidebar,
  onToggleTheme,
  proxyUrl = 'http://127.0.0.1:7897',
  zashboardUrl = 'https://board.zash.run.place/',
  extraActions = [],
}: CommandPaletteProps) {
  const [search, setSearch] = useState('');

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
    'flex items-center gap-2.5 rounded-md px-2.5 py-2 text-xs text-text-2 cursor-pointer select-none',
    'data-[selected=true]:bg-selected data-[selected=true]:text-text',
  );

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop backdrop-blur-[2px]" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed left-1/2 top-[18%] z-modal w-[calc(100vw-24px)] max-w-[540px] -translate-x-1/2 overflow-hidden rounded-xl border border-line-strong bg-overlay shadow-overlay focus:outline-none isolate"
        >
          <Dialog.Title className="sr-only">命令面板</Dialog.Title>
          <Command label="全局命令面板" className="flex flex-col">
            <div className="flex items-center gap-2 border border-transparent border-b-line px-3 h-11 transition-colors focus-within:border-focus focus-within:ring-1 focus-within:ring-inset focus-within:ring-focus">
              <Search className="h-4 w-4 text-text-3 shrink-0" />
              <Command.Input
                value={search}
                onValueChange={setSearch}
                placeholder="跳转页面、切换模式或执行安全操作…"
                className="flex-1 bg-transparent text-sm text-text placeholder:text-text-faint outline-none focus-visible:outline-none"
              />
              <kbd className="rounded-sm bg-sunken border border-line-subtle px-1.5 py-0.5 font-mono text-micro text-text-3">
                Esc
              </kbd>
            </div>

            <Command.List className="max-h-[380px] overflow-y-auto overscroll-contain p-2 space-y-2">
              <Command.Empty className="py-8 text-center text-xs text-text-3">
                未找到匹配的命令
              </Command.Empty>

              <Command.Group
                heading="导航"
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
              >
                {NAV_COMMANDS.map((cmd) => {
                  const Icon = cmd.icon;
                  return (
                    <Command.Item
                      key={cmd.path}
                      value={`${cmd.label} ${cmd.keywords.join(' ')}`}
                      onSelect={() => run(() => onNavigate(cmd.path))}
                      className={itemClass}
                    >
                      <Icon className="h-4 w-4 text-text-3 shrink-0" />
                      <span className="flex-1 cjk-truncate">{cmd.label}</span>
                    </Command.Item>
                  );
                })}
              </Command.Group>

              {onModeChange && (
                <Command.Group
                  heading="运行模式"
                  className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
                >
                  <Command.Item
                    value="模式 rule 规则分流"
                    onSelect={() => run(() => onModeChange('rule'))}
                    className={itemClass}
                  >
                    <span className="flex-1">切换到 Rule 规则模式</span>
                    <span className="font-mono text-micro text-text-3">rule</span>
                  </Command.Item>
                  <Command.Item
                    value="模式 global 全局代理"
                    onSelect={() => run(() => onModeChange('global'))}
                    className={itemClass}
                  >
                    <span className="flex-1">切换到 Global 全局模式</span>
                    <span className="font-mono text-micro text-text-3">global</span>
                  </Command.Item>
                  <Command.Item
                    value="模式 direct 直连"
                    onSelect={() => run(() => onModeChange('direct'))}
                    className={itemClass}
                  >
                    <span className="flex-1">切换到 Direct 直连模式</span>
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
                        <kbd className="rounded-sm bg-sunken border border-line-subtle px-1.5 py-0 font-mono text-micro text-text-3">
                          {act.shortcut}
                        </kbd>
                      )}
                    </Command.Item>
                  ))}
                </Command.Group>
              ))}

              <Command.Group
                heading="快捷工具与界面"
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1 [&_[cmdk-group-heading]]:text-micro [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-text-faint"
              >
                <Command.Item
                  value="复制 PowerShell 代理命令 env proxy"
                  onSelect={() => run(() => void copyProxySnippet('powershell', proxyUrl))}
                  className={itemClass}
                >
                  <Terminal className="h-4 w-4 text-text-3 shrink-0" />
                  <span className="flex-1">复制 PowerShell 代理命令</span>
                </Command.Item>
                <Command.Item
                  value="复制 Bash curl 代理命令 env proxy"
                  onSelect={() => run(() => void copyProxySnippet('bash', proxyUrl))}
                  className={itemClass}
                >
                  <Terminal className="h-4 w-4 text-text-3 shrink-0" />
                  <span className="flex-1">复制 Bash / curl 代理命令</span>
                </Command.Item>
                {onToggleSidebar && (
                  <Command.Item
                    value="折叠 展开 侧栏 sidebar"
                    onSelect={() => run(onToggleSidebar)}
                    className={itemClass}
                  >
                    <PanelLeft className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">折叠 / 展开侧栏</span>
                    <kbd className="rounded-sm bg-sunken border border-line-subtle px-1.5 py-0 font-mono text-micro text-text-3">
                      Ctrl B
                    </kbd>
                  </Command.Item>
                )}
                {onToggleTheme && (
                  <Command.Item
                    value="切换 主题 暗色 亮色 theme"
                    onSelect={() => run(onToggleTheme)}
                    className={itemClass}
                  >
                    <SunMoon className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">切换暗色 / 亮色主题</span>
                  </Command.Item>
                )}
                {zashboardUrl && (
                  <Command.Item
                    value="打开 Zashboard 外部控制台"
                    onSelect={() =>
                      run(() => window.open(zashboardUrl, '_blank', 'noopener,noreferrer'))
                    }
                    className={itemClass}
                  >
                    <ExternalLink className="h-4 w-4 text-text-3 shrink-0" />
                    <span className="flex-1">打开 Zashboard 外部控制台</span>
                  </Command.Item>
                )}
              </Command.Group>
            </Command.List>

            <div className="flex items-center justify-between gap-2 border-t border-line-subtle bg-sunken/70 px-3 py-1.5 text-micro text-text-faint">
              <span>↑↓ 移动 · Enter 执行 · Esc 关闭</span>
              <span className="font-mono">starline</span>
            </div>
          </Command>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
