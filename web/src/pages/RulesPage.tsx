import { useCallback, useEffect, useMemo, useState } from 'react';
import { useLocation, useSearchParams } from 'react-router-dom';
import {
  AlertTriangle,
  Route,
  Layers,
  ListFilter,
  Play,
  RefreshCw,
} from 'lucide-react';
import { api } from '../api';
import { useI18n } from '../i18n';
import type {
  ActiveConnection,
  ProxyGroup,
  RuleDiff,
  RuleEntry,
  RuleProviderInfo,
  RuleStackResponse,
} from '../types';
import { Button, SegmentedSwitch, StatusBanner } from '../components/ui';
import { RulesStackTab } from '../features/rules/RulesStackTab';
import { RulesLiveTab } from '../features/rules/RulesLiveTab';
import { RulesSimulateTab } from '../features/rules/RulesSimulateTab';
import { AssignmentsTab } from '../features/rules/AssignmentsTab';

export interface RulesPageProps {
  hostFilterChips?: string[];
  activeConns?: ActiveConnection[];
  proxyGroups?: ProxyGroup[];
  onRefresh?: () => void;
}

type RulesTab = 'assignments' | 'stack' | 'live' | 'simulate';

const RULES_TABS = new Set<RulesTab>(['assignments', 'stack', 'live', 'simulate']);

export function RulesPage({
  hostFilterChips,
  activeConns,
  proxyGroups = [],
  onRefresh,
}: RulesPageProps = {}) {
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const { locale, t } = useI18n();
  const pick = useCallback((zh: string, en: string) => (locale === 'en-US' ? en : zh), [locale]);

  // Only bind URL ?tab= when rendered directly on /rules so embedded /diagnostics?tab=rules is never clobbered
  const isStandalone = location.pathname === '/rules';
  const rawUrlTab = isStandalone ? (searchParams.get('tab') as RulesTab | null) : null;
  const [localTab, setLocalTab] = useState<RulesTab>('stack');
  const activeTab: RulesTab = rawUrlTab && RULES_TABS.has(rawUrlTab)
    ? rawUrlTab : isStandalone ? 'assignments' : localTab;
  const assignments = activeTab === 'assignments';

  const setActiveTab = useCallback(
    (next: RulesTab) => {
      if (isStandalone) {
        const params = new URLSearchParams(searchParams);
        if (next === 'assignments') params.delete('tab');
        else params.set('tab', next);
        setSearchParams(params, { replace: true });
      } else {
        setLocalTab(next);
      }
    },
    [isStandalone, searchParams, setSearchParams],
  );

  // Stack state
  const [stack, setStack] = useState<RuleStackResponse | null>(null);
  const [stackLoading, setStackLoading] = useState(true);
  const [stackError, setStackError] = useState<string | null>(null);
  const [stackRevision, setStackRevision] = useState(0);

  // Live rules state
  const [rules, setRules] = useState<RuleEntry[]>([]);
  const [providers, setProviders] = useState<RuleProviderInfo[]>([]);
  const [ruleDiffCount, setRuleDiffCount] = useState<number>(0);
  const [ruleDiffObj, setRuleDiffObj] = useState<RuleDiff | null>(null);
  const [simDiffObj, setSimDiffObj] = useState<RuleDiff | null>(null);
  const [simDiffCount, setSimDiffCount] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const handleStackChange = useCallback(
    (
      nextStack:
        | RuleStackResponse
        | ((prev: RuleStackResponse | null) => RuleStackResponse | null),
      syncDraft = false,
    ) => {
      setStack(nextStack);
      if (syncDraft) {
        setStackRevision((r) => r + 1);
      }
    },
    [],
  );

  const loadStack = useCallback(async () => {
    setStackLoading(true);
    try {
      const res = await api.ruleStack();
      setStack(res);
      setStackRevision((r) => r + 1);
      setStackError(null);
    } catch (err) {
      setStackError(err instanceof Error ? err.message : String(err));
    } finally {
      setStackLoading(false);
    }
  }, []);

  const loadRules = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.rules();
      setRules(res.rules ?? []);
      setProviders(res.providers ?? []);
      setRuleDiffCount(res.live_vs_repo_rule_diff ?? 0);
      setRuleDiffObj(res.rule_diff ?? null);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (assignments) return;
    void loadStack();
    void loadRules();
  }, [loadStack, loadRules, assignments]);

  const handleSimDiffUpdate = useCallback((diff: RuleDiff | null, diffCount: number | null) => {
    setSimDiffObj(diff);
    setSimDiffCount(diffCount);
  }, []);

  const activeRuleDiff = simDiffObj ?? ruleDiffObj;
  const displayDiffCount = simDiffCount ?? ruleDiffCount;

  const diffBannerMessage = useMemo(() => {
    if (activeRuleDiff) {
      if (activeRuleDiff.in_sync) return null;
      if (activeRuleDiff.live_count !== activeRuleDiff.repo_count) {
        return pick(
          `检测到 live 运行态 /rules 与本地配置存在规则数量差异（live ${activeRuleDiff.live_count} / 本地 ${activeRuleDiff.repo_count}），模拟默认以 live 为准。`,
          `Live /rules count (${activeRuleDiff.live_count}) differs from local config (${activeRuleDiff.repo_count}); simulation uses live rules.`,
        );
      }
      const diffLen = Math.max(
        activeRuleDiff.only_in_live?.length ?? 0,
        activeRuleDiff.only_in_repo?.length ?? 0,
      );
      if (diffLen > 0) {
        return pick(
          `检测到 live 运行态 /rules 与本地配置存在规则写法差异（${diffLen} 条，数量一致：${activeRuleDiff.live_count} / ${activeRuleDiff.repo_count}），模拟默认以 live 为准。`,
          `Live /rules differs from local config in ${diffLen} rule(s) (${activeRuleDiff.live_count} / ${activeRuleDiff.repo_count}); simulation uses live rules.`,
        );
      }
      return null;
    }
    if (displayDiffCount !== 0) {
      return pick(
        `检测到 live 运行态 /rules 与本地配置存在规则差异（${displayDiffCount} 条），模拟默认以 live 为准。`,
        `Live /rules differs from local config by ${displayDiffCount} rule(s); simulation uses live rules.`,
      );
    }
    return null;
  }, [activeRuleDiff, displayDiffCount, pick]);

  return (
    <div className="space-y-4 min-w-0">
      {/* Top Tab Switcher */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <SegmentedSwitch<RulesTab>
          value={activeTab}
          onChange={setActiveTab}
          ariaLabel={t('rules.title')}
          size="md"
          className="max-w-full overflow-x-auto"
          options={[
            ...(isStandalone ? [{
              value: 'assignments' as const,
              label: pick('定向分流', 'Custom routes'),
              icon: <Route className="h-3.5 w-3.5" />,
            }] : []),
            {
              value: 'stack',
              label: t('rules.tab.stack'),
              icon: <Layers className="h-3.5 w-3.5" />,
              badge: stack?.global_rules?.length ? stack.global_rules.length : undefined,
            },
            {
              value: 'live',
              label: t('rules.tab.live'),
              icon: <ListFilter className="h-3.5 w-3.5" />,
              badge: rules.length > 0 ? rules.length : undefined,
            },
            {
              value: 'simulate',
              label: t('rules.tab.simulate'),
              icon: <Play className="h-3.5 w-3.5" />,
            },
          ]}
        />

        {!assignments && <Button
          variant="secondary"
          size="sm"
          onClick={() => {
            void loadStack();
            void loadRules();
          }}
        >
          <RefreshCw className="h-3.5 w-3.5" />
          {t('common.refresh')}
        </Button>}
      </div>

      {/* Live vs Repo rule diff notice */}
      {diffBannerMessage && !assignments && activeTab !== 'stack' && (
        <StatusBanner
          tone="warn"
          icon={<AlertTriangle className="h-5 w-5" />}
          title={t('rules.diffTitle')}
          summary={diffBannerMessage}
        />
      )}

      {assignments && <AssignmentsTab onRefresh={onRefresh} />}

      {activeTab === 'stack' && (
        <RulesStackTab
          stack={stack}
          stackLoading={stackLoading}
          stackError={stackError}
          stackRevision={stackRevision}
          proxyGroups={proxyGroups}
          onStackChange={handleStackChange}
          onReloadStack={() => void loadStack()}
          onReloadRules={() => void loadRules()}
          onOpenLiveTab={() => setActiveTab('live')}
          onRefresh={onRefresh}
        />
      )}

      {activeTab === 'live' && (
        <RulesLiveTab
          rules={rules}
          providers={providers}
          loading={loading}
          error={error}
          activeConns={activeConns}
          onReloadRules={() => void loadRules()}
        />
      )}

      {activeTab === 'simulate' && (
        <RulesSimulateTab
          hostFilterChips={hostFilterChips}
          onDiffUpdate={handleSimDiffUpdate}
        />
      )}
    </div>
  );
}
