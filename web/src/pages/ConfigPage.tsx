import { useCallback, useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  FileDiff,
  Info,
  Loader2,
  Rocket,
  ShieldCheck,
  XCircle,
} from 'lucide-react';
import { toast } from 'sonner';
import { ApiError, api } from '../api';
import type {
  ConfigCheckResult,
  ConfigPublishResult,
  InvariantResult,
  RuntimeUIConfig,
} from '../types';
import { formatTimeShort } from '../lib/format';
import {
  Badge,
  BentoGrid,
  Button,
  ConfigDiffDrawer,
  ConfirmAction,
  Panel,
  PanelHeader,
  StatusBanner,
} from '../components/ui';

export interface ConfigPageProps {
  runtimeUi?: RuntimeUIConfig;
}

function StatusBadge({ status }: { status?: InvariantResult['status'] }) {
  if (status === 'pass') {
    return (
      <Badge tone="ok" size="xs">
        <CheckCircle2 className="h-3 w-3" />
        通过
      </Badge>
    );
  }
  if (status === 'warn') {
    return (
      <Badge tone="warn" size="xs">
        <AlertTriangle className="h-3 w-3" />
        警告
      </Badge>
    );
  }
  if (status === 'fail') {
    return (
      <Badge tone="err" size="xs">
        <XCircle className="h-3 w-3" />
        失败
      </Badge>
    );
  }
  return (
    <Badge tone="neutral" size="xs" className="text-text-faint">
      待校验
    </Badge>
  );
}

export function ConfigPage({ runtimeUi }: ConfigPageProps = {}) {
  const hasValidateScript = runtimeUi?.has_validate_script;
  const hasDeployScript = runtimeUi?.has_deploy_script;
  const [checkResult, setCheckResult] = useState<ConfigCheckResult | null>(null);
  const [checking, setChecking] = useState(false);
  const [cooldownLeft, setCooldownLeft] = useState(0);
  const [checkError, setCheckError] = useState<string | null>(null);

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [publishConfirmOpen, setPublishConfirmOpen] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [publishError, setPublishError] = useState<string | null>(null);
  const [lastPublish, setLastPublish] = useState<ConfigPublishResult | null>(null);

  useEffect(() => {
    if (cooldownLeft <= 0) return;
    const t = window.setInterval(() => {
      setCooldownLeft((c) => Math.max(0, c - 1));
    }, 1000);
    return () => window.clearInterval(t);
  }, [cooldownLeft]);

  const handleRunCheck = useCallback(async () => {
    setChecking(true);
    setCheckError(null);
    try {
      const res = await api.checkConfig();
      setCheckResult(res);
      if (typeof res.cooldown_s === 'number' && res.cooldown_s > 0) {
        setCooldownLeft(Math.ceil(res.cooldown_s));
      } else {
        setCooldownLeft(5);
      }
      if (res.mihomo_syntax_ok && res.validator_ok && res.fail_count === 0) {
        toast.success(`校验通过（PASS ${res.pass_count} / WARN ${res.warn_count}）`);
      } else {
        toast.warning(`校验存在异常（FAIL ${res.fail_count} / WARN ${res.warn_count}）`);
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 429) {
        setCooldownLeft(5);
        const msg = '校验触发 5s 冷却保护，请稍后重试。';
        setCheckError(msg);
        toast.info(msg);
      } else {
        const msg = err instanceof Error ? err.message : String(err);
        setCheckError(msg);
        toast.error(`校验失败：${msg}`, { duration: Infinity });
      }
    } finally {
      setChecking(false);
    }
  }, []);

  const allGreen = Boolean(
    checkResult &&
      checkResult.mihomo_syntax_ok &&
      checkResult.validator_ok &&
      checkResult.fail_count === 0,
  );

  const handlePublish = async () => {
    setPublishing(true);
    setPublishError(null);
    try {
      const res = await api.publishConfig({ confirm: 'publish', skip_fetch: true });
      setLastPublish(res);
      setPublishConfirmOpen(false);
      toast.success(
        `发布成功 -> HTTP ${res.http_status}, ${res.bytes} bytes, ${res.rule_count} rules`,
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setPublishError(msg);
      toast.error(`发布失败：${msg}`, { duration: Infinity });
    } finally {
      setPublishing(false);
    }
  };

  const invariants = checkResult?.invariants ?? [];

  return (
    <div className="space-y-4 min-w-0">
      {/* Header action slab */}
      <Panel padding="md" className="h-auto">
        <PanelHeader
          icon={<ShieldCheck className="h-4 w-4" />}
          title="配置校验与受控发布"
          subtitle="保持本地配置文件为单一真源，不提供在线直改 YAML 面板。"
          meta={
            runtimeUi?.profile_loaded && runtimeUi.profile_name ? (
              <Badge tone="accent" size="xs" mono>
                {runtimeUi.profile_name}
              </Badge>
            ) : undefined
          }
          actions={
            <>
              <Button
                variant="primary"
                size="sm"
                disabled={checking || cooldownLeft > 0}
                onClick={() => void handleRunCheck()}
              >
                {checking ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <ShieldCheck className="h-3.5 w-3.5" />
                )}
                {checking
                  ? '校验中…'
                  : cooldownLeft > 0
                    ? `冷却中 (${cooldownLeft}s)`
                    : '运行配置校验'}
              </Button>

              <Button
                variant="secondary"
                size="sm"
                onClick={() => setDrawerOpen(true)}
              >
                <FileDiff className="h-3.5 w-3.5 text-accent" />
                差异与发布抽屉
              </Button>
            </>
          }
        />
      </Panel>

      {hasValidateScript === false && (
        <Panel
          padding="sm"
          className="h-auto flex-row items-center gap-2 border-info-border bg-info-soft/40 shadow-none text-xs text-info"
        >
          <Info className="h-4 w-4 shrink-0" />
          <span>
            未配置外部校验脚本（<span className="font-mono">validate_script</span>），将仅运行内置通用不变量体检（及可选 Profile 隔离规则）。
          </span>
        </Panel>
      )}

      {checkError && (
        <Panel
          padding="sm"
          className="h-auto border-warn-border bg-warn-soft/60 shadow-none text-xs text-warn"
        >
          {checkError}
        </Panel>
      )}

      {/* Check Summary */}
      {checkResult && (
        <StatusBanner
          tone={allGreen ? 'ok' : 'err'}
          title={allGreen ? '全部校验通过' : '校验未通过，发布已锁定'}
          badge={
            <Badge tone={allGreen ? 'ok' : 'err'} size="xs" mono>
              PASS {checkResult.pass_count} · WARN {checkResult.warn_count} · FAIL{' '}
              {checkResult.fail_count}
            </Badge>
          }
          summary={
            <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1 font-mono text-text-2">
              <span>syntax: {checkResult.mihomo_syntax_ok ? 'OK' : 'FAIL'}</span>
              <span>validator: {checkResult.validator_ok ? 'OK' : 'FAIL'}</span>
            </span>
          }
          actions={
            checkResult.checked_at ? (
              <span className="font-mono text-micro text-text-faint tabular-nums">
                {formatTimeShort(checkResult.checked_at)}
              </span>
            ) : undefined
          }
        />
      )}

      {lastPublish && (
        <Panel
          padding="sm"
          className="h-auto border-ok-border bg-ok-soft/60 shadow-none text-xs font-mono text-ok"
        >
          最近发布：HTTP {lastPublish.http_status} · {lastPublish.bytes} bytes ·{' '}
          {lastPublish.rule_count} rules
          {lastPublish.audit_id !== undefined ? ` · audit #${lastPublish.audit_id}` : ''}
        </Panel>
      )}

      {/* Dynamic Invariant Cards returned by backend */}
      {invariants.length > 0 ? (
        <BentoGrid columns="2" className="gap-3">
          {invariants.map((inv) => (
            <Panel key={inv.id} padding="sm" className="space-y-2">
              <div className="flex items-start justify-between gap-2">
                <h3 className="text-sm font-semibold text-text">{inv.name}</h3>
                <StatusBadge status={inv.status} />
              </div>
              {inv.detail && (
                <div className="rounded-md border border-line-subtle bg-sunken px-2.5 py-1.5 font-mono text-micro text-text-2 break-words">
                  {inv.detail}
                </div>
              )}
            </Panel>
          ))}
        </BentoGrid>
      ) : (
        <Panel
          padding="md"
          className="h-auto items-center justify-center py-8 text-center space-y-2"
        >
          <p className="text-sm text-text-2">
            {checkResult
              ? '本次校验未返回额外不变量结果。'
              : '点击右上角「运行配置校验」执行通用图不变量与可选 Profile 隔离检查。'}
          </p>
          <p className="text-xs text-text-3">
            自动校验 DNS 防环路、冷启动 <span className="font-mono">lazy</span> 探活、坏节点排除规则以及 Profile 中声明的隔离策略。
          </p>
        </Panel>
      )}

      {/* ConfigDiffDrawer: Publish lives strictly inside footerSlot */}
      <ConfigDiffDrawer
        open={drawerOpen}
        onOpenChange={setDrawerOpen}
        checkResult={checkResult}
        footerSlot={
          hasDeployScript === false ? (
            <div className="flex items-center gap-2 text-micro text-text-3">
              <Info className="h-3.5 w-3.5 shrink-0" />
              <span>
                未配置受控发布脚本（<span className="font-mono">deploy_script</span>），远端发布功能已禁用。
              </span>
            </div>
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-3">
              <span className="text-micro text-text-3">
                {allGreen
                  ? '已满足发布门槛（仍需二次确认词 publish）'
                  : '仅在校验全绿（无 fail 项）后解锁发布'}
              </span>
              <Button
                variant="danger"
                size="sm"
                disabled={!allGreen || publishing}
                onClick={() => {
                  setPublishError(null);
                  setPublishConfirmOpen(true);
                }}
              >
                <Rocket className="h-3.5 w-3.5" />
                发布到远端订阅
              </Button>
            </div>
          )
        }
      />

      {/* Double-confirm publish action */}
      <ConfirmAction
        open={publishConfirmOpen}
        onOpenChange={setPublishConfirmOpen}
        title="发布配置到远端静态订阅"
        tone="danger"
        confirmWord="publish"
        confirmLabel="确认发布"
        pending={publishing}
        error={publishError}
        description="将调用本地 Profile 配置的受控发布脚本更新远端订阅文件，并仅返回 HTTP 状态、字节数与规则条数。"
        impact="发布前会再次执行校验；严禁回显 VPS 地址、订阅路径或任何密钥。发布完成后需在客户端刷新远端订阅。"
        onConfirm={handlePublish}
      />
    </div>
  );
}
