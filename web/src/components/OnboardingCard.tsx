import { useEffect, useState } from 'react';
import {
  CheckCircle2,
  Circle,
  Copy,
  FileCode2,
  Loader2,
  Play,
  Sparkles,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import type { OnboardingState, ProfileDiscoverResponse, QuickProbeResponse } from '../types';
import { cn } from '../lib/format';
import { Badge, Button, Panel, PanelHeader } from './ui';

export const ONBOARDING_DISMISSED_KEY = 'starline.onboarding.dismissed';

export function readOnboardingDismissed(): boolean {
  try {
    return window.localStorage.getItem(ONBOARDING_DISMISSED_KEY) === '1';
  } catch {
    return false;
  }
}

export function writeOnboardingDismissed(dismissed: boolean): void {
  try {
    if (dismissed) window.localStorage.setItem(ONBOARDING_DISMISSED_KEY, '1');
    else window.localStorage.removeItem(ONBOARDING_DISMISSED_KEY);
  } catch {
    // ignore storage errors
  }
}

export interface OnboardingCardProps {
  onboarding?: OnboardingState;
  mihomoConnected: boolean;
  quickProbeResult: QuickProbeResponse | null;
  quickProbePending: boolean;
  onRunQuickProbe: () => void;
  onDismiss: () => void;
}

export function OnboardingCard({
  onboarding,
  mihomoConnected,
  quickProbeResult,
  quickProbePending,
  onRunQuickProbe,
  onDismiss,
}: OnboardingCardProps) {
  const [discover, setDiscover] = useState<ProfileDiscoverResponse | null>(null);
  const [copiedCmd, setCopiedCmd] = useState(false);

  const profileLoaded = Boolean(onboarding?.profile_loaded);
  const step1Done = mihomoConnected || Boolean(onboarding?.mihomo_connected);
  const step2Done = Boolean(quickProbeResult?.results?.some((r) => r.ok)) || Boolean(onboarding?.has_probes);
  const step3Done = profileLoaded;
  const completedCount = [step1Done, step2Done, step3Done].filter(Boolean).length;

  useEffect(() => {
    if (profileLoaded) return;
    let cancelled = false;
    const ctrl = new AbortController();
    api
      .profileDiscover(ctrl.signal)
      .then((res) => {
        if (!cancelled) setDiscover(res);
      })
      .catch(() => {
        // non-blocking optional discovery hint
      });
    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [profileLoaded]);

  const handleCopyProfileCmd = async () => {
    try {
      await navigator.clipboard.writeText('copy starline.profile.example.yaml starline.profile.yaml');
      setCopiedCmd(true);
      toast.success('已复制 Profile 初始化命令');
      window.setTimeout(() => setCopiedCmd(false), 1600);
    } catch {
      toast.error('剪贴板写入失败，请手动复制');
    }
  };

  return (
    <Panel
      aria-label="首次使用引导"
      className="h-auto gap-4 border-accent-border/70"
      padding="md"
    >
      <PanelHeader
        icon={<Sparkles className="h-4 w-4" />}
        title="欢迎使用 starline · 3 步快速开始"
        subtitle="无需复杂配置即可直接使用通用监控；随时可以跳过，后续可在「使用指南」中重新打开。"
        meta={
          <Badge tone="accent" mono size="xs">
            {completedCount} / 3
          </Badge>
        }
        actions={
          <Button variant="secondary" size="xs" onClick={onDismiss} className="h-7 px-2.5">
            {completedCount === 3 ? (
              <>完成引导</>
            ) : (
              <>
                <X className="h-3 w-3" />
                跳过引导
              </>
            )}
          </Button>
        }
      />

      <div className="grid grid-cols-1 lg:grid-cols-3 gap-3">
        {/* Step 1: Mihomo connection */}
        <div className="flex flex-col justify-between gap-2.5 rounded-lg bg-sunken/80 p-3.5 min-w-0">
          <div className="space-y-1.5">
            <div className="flex items-center gap-2 text-xs font-semibold text-text">
              {step1Done ? (
                <CheckCircle2 className="h-4 w-4 text-ok shrink-0" />
              ) : (
                <Circle className="h-4 w-4 text-warn shrink-0" />
              )}
              <span>1. 连接 Mihomo 内核</span>
            </div>
            <p className="text-micro leading-relaxed text-text-3">
              {step1Done
                ? `已接入控制口 ${onboarding?.controller_url || '127.0.0.1:9097'}，正在实时采样连接与策略组。`
                : '请确认 Clash Verge Rev / Mihomo 已启动并开启外部控制口（默认 127.0.0.1:9097）。'}
            </p>
          </div>
          <span
            className={cn(
              'text-micro font-mono',
              step1Done ? 'text-ok' : 'text-warn',
            )}
          >
            {step1Done ? '已就绪' : '等待连接'}
          </span>
        </div>

        {/* Step 2: Quick connectivity check */}
        <div className="flex flex-col justify-between gap-2.5 rounded-lg bg-sunken/80 p-3.5 min-w-0">
          <div className="space-y-1.5">
            <div className="flex items-center gap-2 text-xs font-semibold text-text">
              {step2Done ? (
                <CheckCircle2 className="h-4 w-4 text-ok shrink-0" />
              ) : (
                <Circle className="h-4 w-4 text-text-faint shrink-0" />
              )}
              <span>2. 一键连通性检测</span>
            </div>
            <p className="text-micro leading-relaxed text-text-3">
              并发检测 Google / Cloudflare / GitHub 端点，3 秒内确认当前代理是否真正畅通。
            </p>
          </div>
          <Button
            variant="primary"
            size="xs"
            disabled={quickProbePending || !step1Done}
            onClick={onRunQuickProbe}
            className="h-7 w-fit px-2.5"
          >
            {quickProbePending ? (
              <Loader2 className="h-3 w-3 animate-spin" />
            ) : (
              <Play className="h-3 w-3" />
            )}
            {quickProbePending ? '检测中…' : step2Done ? '重新检测' : '立即检测'}
          </Button>
        </div>

        {/* Step 3: Optional Profile */}
        <div className="flex flex-col justify-between gap-2.5 rounded-lg bg-sunken/80 p-3.5 min-w-0">
          <div className="space-y-1.5">
            <div className="flex items-center gap-2 text-xs font-semibold text-text">
              {step3Done ? (
                <CheckCircle2 className="h-4 w-4 text-ok shrink-0" />
              ) : (
                <FileCode2 className="h-4 w-4 text-text-3 shrink-0" />
              )}
              <span>3. 个性化 Profile（可选）</span>
            </div>
            <p className="text-micro leading-relaxed text-text-3">
              {step3Done
                ? '已加载本地 Profile，已自动启用默认组、隔离检查与自定义过滤筹码。'
                : discover && discover.detected_group_count > 0
                  ? typeof discover.detected_business_group_count === 'number' &&
                    discover.detected_business_group_count > 0
                    ? `已自动发现 ${discover.detected_business_group_count} 个常用策略组（共 ${discover.detected_group_count} 组）${discover.suggested_default_group ? `，推荐默认：${discover.suggested_default_group}` : ''}。零配置也可正常使用。`
                    : `已自动发现 ${discover.detected_group_count} 个策略组${discover.suggested_default_group ? `（推荐默认：${discover.suggested_default_group}）` : ''}。零配置也可正常使用。`
                  : '如需自定义默认组、隔离策略或校验脚本，可复制示例模板按需编辑。'}
            </p>
          </div>
          {!step3Done && (
            <Button
              variant="secondary"
              size="xs"
              onClick={() => void handleCopyProfileCmd()}
              title="copy starline.profile.example.yaml starline.profile.yaml"
              className="h-7 w-fit max-w-full px-2.5 font-mono"
            >
              <Copy className="h-3 w-3 shrink-0" />
              <span className="truncate">
                {copiedCmd ? '已复制命令' : '复制初始化命令'}
              </span>
            </Button>
          )}
        </div>
      </div>
    </Panel>
  );
}
