import { useState } from 'react';
import { Check, Copy, Terminal } from 'lucide-react';
import { toast } from 'sonner';
import { cn } from '../lib/format';
import { Badge } from './ui/Badge';
import { Button } from './ui/Button';
import { SegmentedSwitch } from './ui/SegmentedSwitch';

export type ShellKind = 'powershell' | 'cmd' | 'bash' | 'git' | 'unset';

export interface ProxyEnvCopyProps {
  proxyUrl?: string;
  compact?: boolean;
  hideHeader?: boolean;
  className?: string;
}

export function buildProxySnippet(shell: ShellKind, rawProxyUrl: string): string {
  const url = (rawProxyUrl || 'http://127.0.0.1:7897').trim().replace(/\/+$/, '');
  switch (shell) {
    case 'powershell':
      return `$env:HTTP_PROXY="${url}"; $env:HTTPS_PROXY="${url}"; $env:ALL_PROXY="${url}"`;
    case 'cmd':
      return `set HTTP_PROXY=${url} && set HTTPS_PROXY=${url} && set ALL_PROXY=${url}`;
    case 'bash':
      return `export http_proxy="${url}" https_proxy="${url}" all_proxy="${url}"`;
    case 'git':
      return `git config --global http.proxy ${url} && git config --global https.proxy ${url}`;
    case 'unset':
      return `Remove-Item Env:HTTP_PROXY,Env:HTTPS_PROXY,Env:ALL_PROXY -ErrorAction SilentlyContinue`;
  }
}

export async function copyProxySnippet(shell: ShellKind, rawProxyUrl: string): Promise<boolean> {
  const snippet = buildProxySnippet(shell, rawProxyUrl);
  try {
    await navigator.clipboard.writeText(snippet);
    const labelMap: Record<ShellKind, string> = {
      powershell: 'PowerShell',
      cmd: 'CMD',
      bash: 'Bash / curl',
      git: 'Git',
      unset: '取消代理',
    };
    toast.success(`已复制 ${labelMap[shell]} 代理命令`);
    return true;
  } catch {
    toast.error('剪贴板写入失败，请手动选中复制');
    return false;
  }
}

const SHELL_OPTIONS: Array<{ value: ShellKind; label: string }> = [
  { value: 'powershell', label: 'PowerShell' },
  { value: 'cmd', label: 'CMD' },
  { value: 'bash', label: 'Bash / curl' },
  { value: 'git', label: 'Git' },
  { value: 'unset', label: '取消代理' },
];

export function ProxyEnvCopy({
  proxyUrl = 'http://127.0.0.1:7897',
  compact = false,
  hideHeader = false,
  className,
}: ProxyEnvCopyProps) {
  const [shell, setShell] = useState<ShellKind>('powershell');
  const [copied, setCopied] = useState(false);

  const snippet = buildProxySnippet(shell, proxyUrl);

  const handleCopy = async () => {
    const ok = await copyProxySnippet(shell, proxyUrl);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    }
  };

  return (
    <div className={cn('space-y-2.5 min-w-0', className)}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        {hideHeader ? (
          <Badge tone="neutral" mono size="xs">
            {proxyUrl}
          </Badge>
        ) : (
          <div className="inline-flex items-center gap-1.5 text-xs font-medium text-text-2">
            <Terminal className="h-3.5 w-3.5 text-accent shrink-0" />
            <span>终端代理环境变量</span>
            <Badge tone="neutral" mono size="xs">
              {proxyUrl}
            </Badge>
          </div>
        )}
        <SegmentedSwitch<ShellKind>
          value={shell}
          onChange={setShell}
          size="sm"
          ariaLabel="选择终端类型"
          options={SHELL_OPTIONS}
        />
      </div>

      <div
        className={cn(
          'flex items-start justify-between gap-2.5 rounded-lg bg-sunken px-3 py-2.5 min-w-0',
          !compact && 'border border-line-subtle',
        )}
      >
        <pre className="m-0 flex-1 min-w-0 whitespace-pre-wrap break-all font-mono text-micro leading-relaxed text-text select-all">
          {snippet}
        </pre>
        <Button
          variant="secondary"
          size="xs"
          onClick={() => void handleCopy()}
          className={cn(
            'h-7 px-2.5 shrink-0',
            copied && 'border-ok-border bg-ok-soft text-ok hover:border-ok hover:bg-ok-soft hover:text-ok',
          )}
        >
          {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
          {copied ? '已复制' : '复制'}
        </Button>
      </div>

      {shell === 'unset' && (
        <p className="text-micro text-text-faint">
          以上为 PowerShell 清除语法；Bash 请执行 <code className="font-mono">unset http_proxy https_proxy all_proxy</code>，Git 请执行 <code className="font-mono">git config --global --unset http.proxy</code>。
        </p>
      )}
    </div>
  );
}
