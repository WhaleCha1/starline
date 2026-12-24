import { useEffect, useState } from 'react';
import * as Switch from '@radix-ui/react-switch';
import {
  BookOpen,
  ChevronDown,
  ChevronRight,
  ExternalLink,
  Monitor,
  Moon,
  Sparkles,
  Sun,
} from 'lucide-react';
import type {
  AutomationSettingsResponse,
  RuntimeConfigResponse,
  UpdateAutomationSettingsRequest,
} from '../../types';
import type { DensityMode, ThemeMode } from '../../lib/preferences';
import { cn } from '../../lib/format';
import { Button, Panel, PanelHeader, SegmentedSwitch } from '../../components/ui';
import { GuidePage } from '../../pages/GuidePage';

export interface AppearanceCardProps {
  theme: ThemeMode;
  density: DensityMode;
  onThemeChange: (t: ThemeMode) => void;
  onDensityChange: (d: DensityMode) => void;
  proMode?: boolean;
  onProModeChange?: (next: boolean) => void;
  automation?: AutomationSettingsResponse | null;
  automationBusy?: boolean;
  onUpdateAutomation?: (patch: UpdateAutomationSettingsRequest) => Promise<void>;
  zashboardUrl?: string;
  runtime: RuntimeConfigResponse | null;
  onOpenWizard: () => void;
}

export function AppearanceCard({
  theme,
  density,
  onThemeChange,
  onDensityChange,
  proMode = false,
  onProModeChange,
  automation = null,
  automationBusy = false,
  onUpdateAutomation,
  zashboardUrl = 'https://board.zash.run.place/',
  runtime,
  onOpenWizard,
}: AppearanceCardProps) {
  const launchAtLogin = Boolean(automation?.launch_at_login);
  const launchAtLoginSupported = automation?.launch_at_login_supported !== false;
  const [guideOpen, setGuideOpen] = useState(
    () => typeof window !== 'undefined' && window.location.hash === '#guide',
  );

  useEffect(() => {
    const onHashChange = () => {
      if (window.location.hash === '#guide') {
        setGuideOpen(true);
      }
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  return (
    <>
      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Monitor className="h-4 w-4" />}
          title="界面与专业模式"
          actions={
            <Button variant="secondary" size="xs" onClick={onOpenWizard} className="h-7 px-2.5">
              <Sparkles className="h-3 w-3 text-accent" />
              重开首次向导
            </Button>
          }
        />

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">主题</div>
            <div className="text-xs text-text-3">深邃星图暗色 / 晨光纸感亮色双主题。</div>
          </div>
          <SegmentedSwitch<ThemeMode>
            value={theme}
            onChange={onThemeChange}
            ariaLabel="界面主题"
            options={[
              {
                value: 'dark',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Moon className="h-3.5 w-3.5" />
                    暗色
                  </span>
                ),
              },
              {
                value: 'light',
                label: (
                  <span className="inline-flex items-center gap-1.5">
                    <Sun className="h-3.5 w-3.5" />
                    亮色
                  </span>
                ),
              },
            ]}
          />
        </div>

        <div className="flex flex-wrap items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div>
            <div className="text-sm font-medium text-text">信息密度</div>
            <div className="text-xs text-text-3">调整表格行高、卡片内边距与栅格间距。</div>
          </div>
          <SegmentedSwitch<DensityMode>
            value={density}
            onChange={onDensityChange}
            ariaLabel="信息密度"
            options={[
              { value: 'comfortable', label: '舒适' },
              { value: 'compact', label: '紧凑' },
            ]}
          />
        </div>

        <div className="flex items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0">
            <div className="text-sm font-medium text-text">开机静默自启</div>
            <div className="text-xs text-text-3">
              {launchAtLoginSupported
                ? '登录系统后静默启动至托盘，不弹出主窗口，无需管理员权限。'
                : '当前平台不支持开机自启设置。'}
            </div>
          </div>
          <Switch.Root
            checked={launchAtLogin}
            disabled={!launchAtLoginSupported || !onUpdateAutomation || automationBusy}
            onCheckedChange={(checked) => {
              if (onUpdateAutomation) void onUpdateAutomation({ launch_at_login: checked });
            }}
            aria-label="开机静默自启"
            className={cn(
              'relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors',
              launchAtLoginSupported && onUpdateAutomation && !automationBusy
                ? 'cursor-pointer'
                : 'cursor-not-allowed opacity-50',
              launchAtLogin
                ? 'bg-accent border-accent-border'
                : 'bg-sunken border-line-strong',
            )}
          >
            <Switch.Thumb
              className={cn(
                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                launchAtLogin ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
              )}
            />
          </Switch.Root>
        </div>

        <div className="flex items-center justify-between gap-3 py-2 border-t border-line-subtle">
          <div className="space-y-0.5 min-w-0">
            <div className="text-sm font-medium text-text">专业视图模式</div>
            <div className="text-xs text-text-3">
              默认保持简洁 5 页导航；开启后解锁侧栏折叠「专业视图」分组，直达独立 <code className="font-mono">路由 (/routing)</code> 与 <code className="font-mono">规则 (/rules)</code> 页面。
            </div>
          </div>
          <Switch.Root
            checked={proMode}
            onCheckedChange={(checked) => onProModeChange?.(checked)}
            aria-label="专业视图模式"
            className={cn(
              'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
              proMode
                ? 'bg-accent border-accent-border'
                : 'bg-sunken border-line-strong',
            )}
          >
            <Switch.Thumb
              className={cn(
                'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                proMode ? 'translate-x-[18px] bg-on-accent' : 'translate-x-[2px] bg-text-3',
              )}
            />
          </Switch.Root>
        </div>
      </Panel>

      <Panel padding="md" className="h-auto space-y-3">
        <PanelHeader
          icon={<ExternalLink className="h-4 w-4" />}
          title="高级工具与外链"
          subtitle="低频进阶调试入口（也可随时按 Ctrl+K 呼出）"
        />
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line-subtle pt-3 text-xs">
          <div>
            <div className="font-medium text-text">Zashboard 外部控制台</div>
            <div className="text-micro text-text-3">第三方 Web 仪表盘，仅按需新标签打开。</div>
          </div>
          <a
            href={zashboardUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1.5 h-8 rounded-md border border-line bg-sunken px-3 text-xs font-medium text-text-2 hover:border-line-strong hover:text-text"
          >
            <span>打开 Zashboard</span>
            <ExternalLink className="h-3.5 w-3.5 text-text-3" />
          </a>
        </div>
      </Panel>

      <Panel id="guide" padding="md" className="h-auto space-y-3">
        <button
          type="button"
          aria-expanded={guideOpen}
          onClick={() => setGuideOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 text-left cursor-pointer"
        >
          <div className="flex items-center gap-2 min-w-0">
            <BookOpen className="h-4 w-4 text-accent shrink-0" />
            <span className="text-sm font-semibold text-text">使用指南、术语表与快捷键</span>
          </div>
          {guideOpen ? (
            <ChevronDown className="h-4 w-4 text-text-3 shrink-0" />
          ) : (
            <ChevronRight className="h-4 w-4 text-text-3 shrink-0" />
          )}
        </button>

        {guideOpen && (
          <div className="border-t border-line-subtle pt-4">
            <GuidePage runtimeConfig={runtime} onReopenOnboarding={onOpenWizard} />
          </div>
        )}
      </Panel>
    </>
  );
}
