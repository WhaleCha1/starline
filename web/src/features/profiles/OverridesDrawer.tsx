import { useEffect, useMemo, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Switch from '@radix-ui/react-switch';
import { ChevronDown, ChevronRight, Loader2, Save, X } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import type { LogLevel, OverridePreset, ProfileItem, ProfileTypedPatch } from '../../types';
import { cn } from '../../lib/format';
import { Badge, Button, Select } from '../../components/ui';

export interface OverridesDrawerProps {
  profile: ProfileItem | null;
  onClose: () => void;
  onSaved: () => void;
  onPortConflict?: (port: number) => void;
}

const REGION_CHIPS = [
  { id: 'HK', label: '香港 HK' },
  { id: 'TW', label: '台湾 TW' },
  { id: 'SG', label: '新加坡 SG' },
  { id: 'JP', label: '日本 JP' },
  { id: 'US', label: '美国 US' },
  { id: 'KR', label: '韩国 KR' },
  { id: 'GB', label: '英国 GB' },
  { id: 'DE', label: '德国 DE' },
] as const;

const PROTOCOL_CHIPS = [
  { id: 'ss', label: 'SS' },
  { id: 'ssr', label: 'SSR' },
  { id: 'vmess', label: 'VMess' },
  { id: 'vless', label: 'VLESS' },
  { id: 'trojan', label: 'Trojan' },
  { id: 'hysteria2', label: 'Hy2' },
  { id: 'tuic', label: 'TUIC' },
  { id: 'anytls', label: 'AnyTLS' },
] as const;

const LOG_LEVEL_OPTIONS = [
  { value: '', label: '沿用预设' },
  { value: 'debug', label: '详细' },
  { value: 'info', label: '常规' },
  { value: 'warn', label: '警告' },
  { value: 'error', label: '仅错误' },
] as const;

interface OverrideSnapshot {
  preset: OverridePreset;
  patch: ProfileTypedPatch;
  customYaml: string;
}

function clonePatch(patch: ProfileTypedPatch): ProfileTypedPatch {
  return {
    ...patch,
    exclude_regions: patch.exclude_regions ? [...patch.exclude_regions] : undefined,
    exclude_protocols: patch.exclude_protocols ? [...patch.exclude_protocols] : undefined,
    extra_exclude: patch.extra_exclude ? [...patch.extra_exclude] : undefined,
  };
}

function sameSortedList(a: string[] | undefined, b: string[] | undefined): boolean {
  const sa = [...(a ?? [])].sort();
  const sb = [...(b ?? [])].sort();
  if (sa.length !== sb.length) return false;
  for (let i = 0; i < sa.length; i += 1) {
    if (sa[i] !== sb[i]) return false;
  }
  return true;
}

function countOverrideChanges(curr: OverrideSnapshot, base: OverrideSnapshot): number {
  let n = 0;
  if (curr.preset !== base.preset) n += 1;
  if (Boolean(curr.patch.exclude_high_rate) !== Boolean(base.patch.exclude_high_rate)) n += 1;
  if (Boolean(curr.patch.exclude_low_rate) !== Boolean(base.patch.exclude_low_rate)) n += 1;
  if (!sameSortedList(curr.patch.exclude_regions, base.patch.exclude_regions)) n += 1;
  if (!sameSortedList(curr.patch.exclude_protocols, base.patch.exclude_protocols)) n += 1;
  if ((curr.patch.mixed_port ?? undefined) !== (base.patch.mixed_port ?? undefined)) n += 1;
  if ((curr.patch.log_level || undefined) !== (base.patch.log_level || undefined)) n += 1;
  if (Boolean(curr.patch.allow_lan) !== Boolean(base.patch.allow_lan)) n += 1;
  if (Boolean(curr.patch.ipv6) !== Boolean(base.patch.ipv6)) n += 1;
  if (curr.customYaml !== base.customYaml) n += 1;
  return n;
}

function toggleInList(list: string[] | undefined, value: string): string[] {
  const cur = list ?? [];
  return cur.includes(value) ? cur.filter((x) => x !== value) : [...cur, value];
}

export function OverridesDrawer({
  profile,
  onClose,
  onSaved,
  onPortConflict,
}: OverridesDrawerProps) {
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [savingAction, setSavingAction] = useState<'save' | 'apply' | null>(null);
  const saving = savingAction !== null;
  const [error, setError] = useState<string | null>(null);
  const [preset, setPreset] = useState<OverridePreset>('balanced');
  const [patch, setPatch] = useState<ProfileTypedPatch>({});
  const [customYaml, setCustomYaml] = useState('');
  const [baseline, setBaseline] = useState<OverrideSnapshot | null>(null);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const [yamlExpanded, setYamlExpanded] = useState(false);

  const profileId = profile?.id ?? null;

  useEffect(() => {
    if (!profileId) {
      setBaseline(null);
      setConfirmDiscardOpen(false);
      return;
    }
    let cancelled = false;
    const ctrl = new AbortController();

    setLoading(true);
    setLoadError(null);
    setError(null);
    setConfirmDiscardOpen(false);
    setYamlExpanded(false);

    const load = async () => {
      try {
        const res = await api.profileOverrides(profileId, ctrl.signal);
        if (cancelled) return;
        const nextPreset: OverridePreset = res.preset || 'balanced';
        const nextPatch = res.patch ?? {};
        const nextYaml = res.custom_yaml ?? '';
        setPreset(nextPreset);
        setPatch(clonePatch(nextPatch));
        setCustomYaml(nextYaml);
        setBaseline({
          preset: nextPreset,
          patch: clonePatch(nextPatch),
          customYaml: nextYaml,
        });
        if (nextYaml.trim() !== '') {
          setYamlExpanded(true);
        }
      } catch (err) {
        if (cancelled || ctrl.signal.aborted) return;
        const msg = err instanceof Error ? err.message : String(err);
        setLoadError(`无法读取当前覆写配置：${msg}（为防止覆盖原有设置，已暂停保存）`);
      } finally {
        if (!cancelled) setLoading(false);
      }
    };

    void load();
    return () => {
      cancelled = true;
      ctrl.abort();
    };
  }, [profileId]);

  const dirtyCount = useMemo(() => {
    if (!baseline || loading || loadError) return 0;
    return countOverrideChanges({ preset, patch, customYaml }, baseline);
  }, [baseline, loading, loadError, preset, patch, customYaml]);

  const isDirty = dirtyCount > 0;

  useEffect(() => {
    if (!isDirty && confirmDiscardOpen) {
      setConfirmDiscardOpen(false);
    }
  }, [isDirty, confirmDiscardOpen]);

  const handleDiscardDraft = () => {
    if (!baseline) return;
    setPreset(baseline.preset);
    setPatch(clonePatch(baseline.patch));
    setCustomYaml(baseline.customYaml);
    setError(null);
    setConfirmDiscardOpen(false);
  };

  const requestClose = () => {
    if (saving) return;
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  const handleSave = async (applyNow: boolean) => {
    if (!profile) return;
    setSavingAction(applyNow ? 'apply' : 'save');
    setError(null);
    try {
      const res = await api.updateProfileOverrides(profile.id, {
        preset,
        patch,
        custom_yaml: customYaml,
        apply: applyNow,
      });
      if (res.reload_error) {
        toast.warning(`覆写已保存，但重载提示：${res.reload_error}`);
      } else {
        toast.success(applyNow ? '覆写已保存并重新编译生效' : '覆写规则已保存');
      }
      setConfirmDiscardOpen(false);
      setBaseline(null);
      onClose();
      onSaved();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSavingAction(null);
    }
  };

  return (
    <Dialog.Root
      open={Boolean(profile)}
      onOpenChange={(open) => {
        if (!open) requestClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop backdrop-blur-[2px]" />
        <Dialog.Content
          aria-describedby={undefined}
          onEscapeKeyDown={(e) => {
            if (saving || isDirty) {
              e.preventDefault();
              if (!saving) setConfirmDiscardOpen(true);
            }
          }}
          onPointerDownOutside={(e) => {
            if (saving || isDirty) {
              e.preventDefault();
              if (!saving) setConfirmDiscardOpen(true);
            }
          }}
          className="fixed inset-y-0 right-0 z-drawer flex w-full max-w-[540px] flex-col border-l border-line-strong bg-overlay shadow-overlay focus:outline-none"
        >
          <div className="flex items-center justify-between gap-3 border-b border-line-subtle px-5 py-4 shrink-0">
            <div className="min-w-0">
              <Dialog.Title className="text-base font-semibold text-text cjk-truncate">
                覆写与优化 · {profile?.name}
              </Dialog.Title>
              <p className="text-xs text-text-3 max-w-[68ch]">
                声明式合并，无脚本风险；保存前自动校验并支持一键回滚。
              </p>
            </div>
            <Button
              variant="ghost"
              size="xs"
              aria-label="关闭抽屉"
              disabled={saving}
              onClick={requestClose}
              className="h-7 w-7 px-0"
            >
              <X className="h-4 w-4" />
            </Button>
          </div>

          <div className="flex-1 overflow-y-auto overscroll-contain px-5 py-4 space-y-5">
            {loading ? (
              <div className="flex items-center justify-center py-12 text-xs text-text-3 gap-2">
                <Loader2 className="h-4 w-4 animate-spin" />
                正在读取覆写配置…
              </div>
            ) : loadError ? (
              <div className="rounded-md bg-err-soft px-3 py-3 text-xs text-err">
                {loadError}
              </div>
            ) : (
              <>
                {/* Preset */}
                <section className="space-y-2">
                  <div className="text-xs font-semibold text-text">优化预设</div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    <button
                      type="button"
                      aria-pressed={preset === 'balanced'}
                      onClick={() => setPreset('balanced')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'balanced'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="text-xs font-semibold text-text">均衡（Balanced）</div>
                      <p className="text-xs text-text-3">
                        并发握手、统一测速、基础保活与私网嗅探豁免。
                      </p>
                    </button>
                    <button
                      type="button"
                      aria-pressed={preset === 'long_conn'}
                      onClick={() => setPreset('long_conn')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'long_conn'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="flex items-center justify-between gap-1">
                        <span className="text-xs font-semibold text-text">长连接稳定</span>
                        <Badge tone="accent" size="xs">推荐</Badge>
                      </div>
                      <p className="text-xs text-text-3">
                        补充 gRPC 心跳与更严格的 DNS/前置防休眠策略。
                      </p>
                    </button>
                  </div>
                </section>

                {/* Node Filter Chips */}
                <section className="space-y-3 border-t border-line-subtle pt-4">
                  <div className="text-xs font-semibold text-text">节点过滤（排除不需要的节点）</div>
                  <div className="flex flex-wrap gap-2">
                    <button
                      type="button"
                      aria-pressed={Boolean(patch.exclude_high_rate)}
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_high_rate: !p.exclude_high_rate }))
                      }
                      className={cn(
                        'h-7 rounded-md border px-3 text-xs font-medium transition-colors cursor-pointer',
                        patch.exclude_high_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      排除高倍率（≥2x）
                    </button>
                    <button
                      type="button"
                      aria-pressed={Boolean(patch.exclude_low_rate)}
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_low_rate: !p.exclude_low_rate }))
                      }
                      className={cn(
                        'h-7 rounded-md border px-3 text-xs font-medium transition-colors cursor-pointer',
                        patch.exclude_low_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      排除低倍率（0.x）
                    </button>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-xs text-text-3">排除地区</div>
                    <div className="flex flex-wrap gap-1.5">
                      {REGION_CHIPS.map((r) => {
                        const active = (patch.exclude_regions ?? []).includes(r.id);
                        return (
                          <button
                            key={r.id}
                            type="button"
                            aria-pressed={active}
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_regions: toggleInList(p.exclude_regions, r.id),
                              }))
                            }
                            className={cn(
                              'h-7 rounded-md border px-2.5 text-xs transition-colors cursor-pointer',
                              active
                                ? 'border-accent-border bg-selected text-accent font-medium'
                                : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                            )}
                          >
                            {r.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-xs text-text-3">排除协议</div>
                    <div className="flex flex-wrap gap-1.5">
                      {PROTOCOL_CHIPS.map((pr) => {
                        const active = (patch.exclude_protocols ?? []).includes(pr.id);
                        return (
                          <button
                            key={pr.id}
                            type="button"
                            aria-pressed={active}
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_protocols: toggleInList(p.exclude_protocols, pr.id),
                              }))
                            }
                            className={cn(
                              'h-7 rounded-md border px-2.5 font-mono text-xs transition-colors cursor-pointer',
                              active
                                ? 'border-accent-border bg-selected text-accent font-medium'
                                : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                            )}
                          >
                            {pr.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                </section>

                {/* Form-level Typed Patch */}
                <section className="space-y-3 border-t border-line-subtle pt-4">
                  <div className="text-xs font-semibold text-text">表单级参数覆写</div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <label className="space-y-1">
                      <span className="text-xs text-text-3">本地代理端口</span>
                      <input
                        type="number"
                        min={1024}
                        max={65535}
                        placeholder="留空沿用默认"
                        value={patch.mixed_port ?? ''}
                        onChange={(e) =>
                          setPatch((p) => ({
                            ...p,
                            mixed_port: e.target.value ? Math.trunc(Number(e.target.value)) : undefined,
                          }))
                        }
                        className="h-8 w-full rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text tabular-nums placeholder:text-text-faint"
                      />
                    </label>
                    <div className="space-y-1">
                      <span className="block text-xs text-text-3">内核日志级别</span>
                      <Select
                        value={patch.log_level ?? ''}
                        onValueChange={(val) =>
                          setPatch((p) => ({
                            ...p,
                            log_level: val ? (val as LogLevel) : undefined,
                          }))
                        }
                        options={LOG_LEVEL_OPTIONS}
                        size="sm"
                        ariaLabel="内核日志级别"
                        placeholder="沿用预设"
                      />
                    </div>
                  </div>

                  <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                    <div>
                      <div className="text-xs font-medium text-text">允许局域网连接</div>
                      <div className="text-xs text-text-faint">开启后同局域网设备可接入本地代理端口</div>
                    </div>
                    <Switch.Root
                      checked={Boolean(patch.allow_lan)}
                      onCheckedChange={(v) => setPatch((p) => ({ ...p, allow_lan: v }))}
                      aria-label="允许局域网连接"
                      className={cn(
                        'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                        patch.allow_lan
                          ? 'bg-accent border-accent-border'
                          : 'bg-raised border-line-strong',
                      )}
                    >
                      <Switch.Thumb
                        className={cn(
                          'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                          patch.allow_lan
                            ? 'translate-x-[18px] bg-on-accent'
                            : 'translate-x-[2px] bg-text-3',
                        )}
                      />
                    </Switch.Root>
                  </div>

                  <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                    <div>
                      <div className="text-xs font-medium text-text">启用 IPv6 路由</div>
                      <div className="text-xs text-text-faint">如遇双栈泄漏或连接异常建议保持关闭</div>
                    </div>
                    <Switch.Root
                      checked={Boolean(patch.ipv6)}
                      onCheckedChange={(v) => setPatch((p) => ({ ...p, ipv6: v }))}
                      aria-label="启用 IPv6 路由"
                      className={cn(
                        'relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors',
                        patch.ipv6
                          ? 'bg-accent border-accent-border'
                          : 'bg-raised border-line-strong',
                      )}
                    >
                      <Switch.Thumb
                        className={cn(
                          'block h-3.5 w-3.5 rounded-full shadow-card transition-transform',
                          patch.ipv6
                            ? 'translate-x-[18px] bg-on-accent'
                            : 'translate-x-[2px] bg-text-3',
                        )}
                      />
                    </Switch.Root>
                  </div>
                </section>

                {/* Raw YAML Merge folded under Advanced */}
                <section className="border-t border-line-subtle pt-4 space-y-2.5">
                  <button
                    type="button"
                    aria-expanded={yamlExpanded}
                    onClick={() => setYamlExpanded((v) => !v)}
                    className="inline-flex items-center gap-1.5 text-xs font-semibold text-text-2 hover:text-text cursor-pointer"
                  >
                    {yamlExpanded ? (
                      <ChevronDown className="h-3.5 w-3.5 text-text-3" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 text-text-3" />
                    )}
                    高级：自定义 YAML 合并
                  </button>
                  {yamlExpanded && (
                    <div className="space-y-1.5">
                      <p className="text-xs text-text-faint max-w-[68ch]">
                        按 <code className="font-mono">name</code> 深度合并至基础配置；保存时将执行安全不变量校验，失败会自动回滚。
                      </p>
                      <textarea
                        rows={8}
                        value={customYaml}
                        onChange={(e) => setCustomYaml(e.target.value)}
                        placeholder="# 仅编写需要追加或覆写的 YAML 片段&#10;rules:&#10;  - DOMAIN-SUFFIX,example.com,DIRECT"
                        className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                      />
                    </div>
                  )}
                </section>

                {error && (
                  <div className="rounded-md bg-err-soft px-3 py-2 text-xs text-err">
                    {error}
                  </div>
                )}
              </>
            )}
          </div>

          <div className="border-t border-line-subtle bg-sunken/70 px-5 py-3 shrink-0 space-y-2.5">
            {confirmDiscardOpen ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/60 px-3 py-2">
                <span className="text-xs font-medium text-warn tabular-nums">
                  放弃未保存的 {dirtyCount} 项修改？
                </span>
                <div className="flex items-center gap-2">
                  <Button
                    variant="secondary"
                    size="xs"
                    onClick={() => setConfirmDiscardOpen(false)}
                    className="h-7 px-2.5 text-xs"
                  >
                    继续编辑
                  </Button>
                  <Button
                    variant="danger"
                    size="xs"
                    onClick={() => {
                      setConfirmDiscardOpen(false);
                      onClose();
                    }}
                    className="h-7 px-2.5 text-xs"
                  >
                    放弃并关闭
                  </Button>
                </div>
              </div>
            ) : isDirty ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-warn-border bg-warn-soft/45 px-3 py-1.5">
                <span className="text-xs font-medium text-warn tabular-nums">
                  {dirtyCount} 项未保存更改
                </span>
                <Button
                  variant="ghost"
                  size="xs"
                  disabled={saving}
                  onClick={handleDiscardDraft}
                  className="h-7 px-2.5 text-xs text-text-2 hover:text-text"
                >
                  放弃
                </Button>
              </div>
            ) : null}

            <div className="flex items-center justify-end gap-2">
              <Button variant="ghost" size="sm" disabled={saving} onClick={requestClose}>
                取消
              </Button>
              <Button
                variant="secondary"
                size="sm"
                loading={savingAction === 'save'}
                disabled={saving || loading || Boolean(loadError)}
                onClick={() => void handleSave(false)}
              >
                仅保存
              </Button>
              <Button
                variant="solid"
                size="sm"
                loading={savingAction === 'apply'}
                disabled={saving || loading || Boolean(loadError)}
                onClick={() => void handleSave(true)}
              >
                <Save className="h-3.5 w-3.5" />
                保存并应用
              </Button>
            </div>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
