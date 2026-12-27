import { BookOpen, Copy, ExternalLink, Keyboard, Sparkles, Terminal } from 'lucide-react';
import { toast } from 'sonner';
import { useI18n, type TranslationKey } from '../../i18n';
import { Button, Panel, PanelHeader } from '../../components/ui';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';
import { safeHttpUrl } from '../../lib/format';
import { copyTextToClipboard } from '../diagnostics/connectionExport';

export interface GuidePageProps {
  proxyUrl: string;
  zashboardUrl: string;
  onReopenOnboarding: () => void;
}

const statusCommand = '.\\starlinectl.exe status --window 24h --json --compact';

const SHORTCUT_KEYS: ReadonlyArray<{ keys: string; actionKey: TranslationKey }> = [
  { keys: 'Ctrl + K', actionKey: 'guide.shortcut.cmdPalette' },
  { keys: 'Ctrl + B', actionKey: 'guide.shortcut.sidebar' },
  { keys: '↑ / ↓', actionKey: 'guide.shortcut.arrows' },
  { keys: 'Enter', actionKey: 'guide.shortcut.enter' },
  { keys: 'Esc', actionKey: 'guide.shortcut.esc' },
];

const GLOSSARY_IDS = [
  'cliff_drop',
  'fixed_lock',
  'store_selected',
  'compatible',
  'over_60s_survival',
] as const;

export function GuidePage({ proxyUrl, zashboardUrl, onReopenOnboarding }: GuidePageProps) {
  const { t, locale } = useI18n();
  const tr = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const consoleUrl = safeHttpUrl(zashboardUrl);

  async function copyCommand() {
    if (await copyTextToClipboard(statusCommand)) {
      toast.success(tr('已复制只读命令', 'Read-only command copied'));
    } else {
      toast.error(tr('请选中命令手动复制。', 'Select and copy the command manually.'));
    }
  }

  return (
    <div id="guide" className="space-y-4 min-w-0">
      <Panel className="h-auto gap-3">
        <PanelHeader
          icon={<Terminal className="h-4 w-4" />}
          title={tr('让 Agent 检查网络', 'Check your network with an agent')}
        />
        <p className="text-sm text-text-2 leading-relaxed">
          {tr('在星轨安装目录打开 PowerShell，或让本地 Agent 在该目录运行以下命令。它只读取状态，不会修改配置。',
            'Open PowerShell in the Starline folder, or ask a local agent to run this command there. It reads status without changing settings.')}
        </p>
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-sunken px-3 py-2">
          <code className="select-text break-all font-mono text-xs text-text">{statusCommand}</code>
          <Button size="sm" variant="secondary" onClick={copyCommand}>
            <Copy className="h-3.5 w-3.5" />{tr('复制命令', 'Copy command')}
          </Button>
        </div>
        <p className="text-xs leading-relaxed text-text-3">
          {tr('支持 Skill 的 Agent 可读取随附的 skills/starline/SKILL.md。命令输出可能含本机信息，分享时建议使用诊断页的汇总摘要。',
            'Agents that support skills can read the bundled skills/starline/SKILL.md. Output can include local details. Use the summary in Diagnostics when sharing results.')}
        </p>
      </Panel>

      <Panel className="h-auto gap-3">
        <PanelHeader icon={<Sparkles className="h-4 w-4" />} title={t('guide.onboardingTitle')} />
        <div className="flex flex-wrap gap-2">
          <Button variant="secondary" size="sm" onClick={onReopenOnboarding}>{t('guide.reopenBtn')}</Button>
          {consoleUrl && (
            <a href={consoleUrl} target="_blank" rel="noopener noreferrer"
              className="inline-flex items-center gap-1.5 px-2 text-xs font-medium text-accent hover:underline">
              {tr('打开 Zashboard', 'Open Zashboard')} <ExternalLink className="h-3.5 w-3.5" />
            </a>
          )}
        </div>
      </Panel>

      <Panel className="h-auto gap-3">
        <PanelHeader icon={<Terminal className="h-4 w-4" />} title={t('guide.proxyEnvTitle')} />
        {proxyUrl ? <ProxyEnvCopy hideHeader proxyUrl={proxyUrl} /> : (
          <p className="text-xs text-text-3">{tr('连接内核并确认代理地址后，可在这里复制终端命令。', 'Terminal commands appear once the kernel is connected and its address is known.')}</p>
        )}
      </Panel>

      {/* Glossary */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<BookOpen className="h-4 w-4" />}
          title={t('guide.glossaryTitle')}
        />
        <dl className="divide-y divide-line-subtle border-t border-line-subtle">
          {GLOSSARY_IDS.map((id) => (
            <div key={id} className="py-2.5 space-y-0.5">
              <dt className="text-xs font-semibold text-text">
                {t(`ui.glossary.${id}.term` as TranslationKey)}
              </dt>
              <dd className="text-xs text-text-2 leading-relaxed">
                {t(`ui.glossary.${id}.summary` as TranslationKey)}
              </dd>
              <dd className="text-xs text-text-faint leading-relaxed">
                {t(`ui.glossary.${id}.detail` as TranslationKey)}
              </dd>
            </div>
          ))}
        </dl>
      </Panel>

      {/* Keyboard Shortcuts */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<Keyboard className="h-4 w-4" />}
          title={t('guide.shortcutsTitle')}
        />
        <ul className="divide-y divide-line-subtle">
          {SHORTCUT_KEYS.map((s) => (
            <li
              key={s.keys}
              className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs"
            >
              <span className="text-text-2">{t(s.actionKey)}</span>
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
