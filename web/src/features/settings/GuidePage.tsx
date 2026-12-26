import { useNavigate } from 'react-router-dom';
import { BookOpen, Keyboard, RotateCcw, Sparkles, Terminal } from 'lucide-react';
import { toast } from 'sonner';
import { useI18n, type TranslationKey } from '../../i18n';
import type { RuntimeConfigResponse } from '../../types';
import { Button, Panel, PanelHeader } from '../../components/ui';
import { writeOnboardingDismissed } from '../../components/OnboardingCard';
import { ProxyEnvCopy } from '../../components/ProxyEnvCopy';

export interface GuidePageProps {
  runtimeConfig: RuntimeConfigResponse | null;
  onReopenOnboarding?: () => void;
}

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

export function GuidePage({ runtimeConfig, onReopenOnboarding }: GuidePageProps) {
  const navigate = useNavigate();
  const { t } = useI18n();
  const proxyUrl =
    runtimeConfig?.mixed_proxy_url ||
    (runtimeConfig?.mixed_port ? `http://127.0.0.1:${runtimeConfig.mixed_port}` : 'http://127.0.0.1:7897');

  const handleReopen = () => {
    writeOnboardingDismissed(false);
    onReopenOnboarding?.();
    toast.success(t('guide.reopenToast'));
    navigate('/');
  };

  return (
    <div className="space-y-4 w-full min-w-0">
      {/* Onboarding Reopen Slab */}
      <Panel padding="md" className="h-auto">
        <PanelHeader
          icon={<Sparkles className="h-4 w-4" />}
          title={t('guide.onboardingTitle')}
          subtitle={t('guide.onboardingSubtitle')}
          actions={
            <Button variant="primary" size="sm" onClick={handleReopen}>
              <RotateCcw className="h-3.5 w-3.5" />
              {t('guide.reopenBtn')}
            </Button>
          }
        />
      </Panel>

      {/* Terminal Proxy Env Snippet */}
      <Panel padding="md" className="h-auto space-y-2.5">
        <PanelHeader
          icon={<Terminal className="h-4 w-4" />}
          title={t('guide.proxyEnvTitle')}
          subtitle={t('guide.proxyEnvSubtitle')}
        />
        <ProxyEnvCopy hideHeader proxyUrl={proxyUrl} />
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
