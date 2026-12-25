import { useNavigate } from 'react-router-dom';
import { BookOpen, Keyboard, RotateCcw, Sparkles, Terminal } from 'lucide-react';
import { toast } from 'sonner';
import type { RuntimeConfigResponse } from '../../types';
import { Button, GLOSSARY, Panel, PanelHeader } from '../../components/ui';
import { writeOnboardingDismissed } from '../../components/OnboardingCard';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';

export interface GuidePageProps {
  runtimeConfig: RuntimeConfigResponse | null;
  onReopenOnboarding?: () => void;
}

const SHORTCUTS = [
  { keys: 'Ctrl + K', action: '打开全局命令面板（跳转页面、切换模式、复制代理命令）' },
  { keys: 'Ctrl + B', action: '折叠 / 展开左侧导航栏' },
  { keys: '↑ / ↓', action: '在命令面板或路由列表选项中上下移动' },
  { keys: 'Enter', action: '确认选中当前命令或列表项' },
  { keys: 'Esc', action: '关闭当前弹窗、抽屉或命令面板' },
] as const;

export function GuidePage({ runtimeConfig, onReopenOnboarding }: GuidePageProps) {
  const navigate = useNavigate();
  const proxyUrl =
    runtimeConfig?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');

  const handleReopen = () => {
    writeOnboardingDismissed(false);
    onReopenOnboarding?.();
    toast.success('已重新开启新手引导');
    navigate('/');
  };

  return (
    <div className="space-y-4 max-w-[920px] min-w-0">
      {/* Onboarding Reopen Slab */}
      <Panel padding="md" className="h-auto">
        <PanelHeader
          icon={<Sparkles className="h-4 w-4" />}
          title="新手引导与快速开始"
          subtitle="如果此前跳过了「概览」顶部的 3 步引导卡片，可随时在此重新开启。"
          actions={
            <Button variant="primary" size="sm" onClick={handleReopen}>
              <RotateCcw className="h-3.5 w-3.5" />
              重新显示新手引导
            </Button>
          }
        />
      </Panel>

      {/* Terminal Proxy Env Snippet */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<Terminal className="h-4 w-4" />}
          title="终端代理环境变量"
          subtitle="一键复制常用终端与 Git 代理配置命令（地址自动同步当前 Mihomo Mixed 端口，绝不包含任何密钥）。"
        />
        <ProxyEnvCopy hideHeader proxyUrl={proxyUrl} />
      </Panel>

      {/* Glossary (compact 2-col desktop grid so shortcuts stay above the fold at 1440x900) */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<BookOpen className="h-4 w-4" />}
          title="常见术语解释"
        />
        <dl className="grid grid-cols-1 md:grid-cols-2 gap-x-6 gap-y-2.5 pt-1">
          {Object.values(GLOSSARY).map((item) => (
            <div key={item.id} className="rounded-lg bg-sunken/70 px-3 py-2.5 space-y-0.5">
              <dt className="text-xs font-semibold text-text">{item.term}</dt>
              <dd className="text-micro text-text-2 leading-relaxed">{item.summary}</dd>
              <dd className="text-micro text-text-faint leading-relaxed">{item.detail}</dd>
            </div>
          ))}
        </dl>
      </Panel>

      {/* Keyboard Shortcuts */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<Keyboard className="h-4 w-4" />}
          title="键盘快捷键速查"
        />
        <ul className="divide-y divide-line-subtle">
          {SHORTCUTS.map((s) => (
            <li
              key={s.keys}
              className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs"
            >
              <span className="text-text-2">{s.action}</span>
              <kbd className="rounded-md border border-line bg-sunken px-2 py-0.5 font-mono text-micro text-text shrink-0">
                {s.keys}
              </kbd>
            </li>
          ))}
        </ul>
      </Panel>
    </div>
  );
}
