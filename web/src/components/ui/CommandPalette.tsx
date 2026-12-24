import { useEffect, useState, type ReactNode } from 'react';
import { Command } from 'cmdk';
import * as Dialog from '@radix-ui/react-dialog';
import {
  Activity,
  BookOpen,
  ExternalLink,
  FileCode2,
  GitBranch,
  Home,
  Layers,
  ListFilter,
  PanelLeft,
  ScrollText,
  Search,
  Settings,
  Stethoscope,
  SunMoon,
  Terminal,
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
  { path: '/', label: '概览 · 今日状态与快捷检测', keywords: ['home', 'overview', 'dashboard', 'status'], icon: Home },
  { path: '/proxies', label: '代理 · 策略组与节点', keywords: ['proxy', 'group', 'node', 'delay'], icon: Layers },
  { path: '/routing', label: '路由 · Live Routing Flow', keywords: ['route', 'flow', 'topology'], icon: GitBranch },
  { path: '/rules', label: '规则 · 路由模拟与列表', keywords: ['rule', 'match', 'simulate'], icon: ListFilter },
  { path: '/connections', label: '连接 · 活跃与历史会话', keywords: ['conn', 'session', 'kill'], icon: Activity },
  { path: '/diagnostics', label: '诊断 · 悬崖与保活探测', keywords: ['diag', 'cliff', 'probe', 'histogram'], icon: Stethoscope },
  { path: '/logs', label: '日志 · SSE 实时日志流', keywords: ['log', 'stream', 'sse'], icon: ScrollText },
  { path: '/config', label: '配置 · 校验与不变量体检', keywords: ['config', 'check', 'validate'], icon: FileCode2 },
  { path: '/settings', label: '设置 · 主题密度与偏好', keywords: ['setting', 'theme', 'density'], icon: Settings },
  { path: '/guide', label: '使用指南 · 引导与术语表', keywords: ['guide', 'help', 'onboarding', 'shortcut'], icon: BookOpen },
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
            <div className="flex items-center gap-2 border-b border-line px-3 h-11">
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

            <Command.List className="max-h-[380px] overflow-y-auto p-2 space-y-2">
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
                    <span className="flex-1">切换暗色 / 亮色主题（Beta）</span>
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
