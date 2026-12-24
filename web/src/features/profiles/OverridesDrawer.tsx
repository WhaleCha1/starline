import { useEffect, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Switch from '@radix-ui/react-switch';
import { ChevronDown, ChevronRight, Loader2, Save, X } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import type { LogLevel, OverridePreset, ProfileItem, ProfileTypedPatch } from '../../types';
import { cn } from '../../lib/format';
import { Badge, Button } from '../../components/ui';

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
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [preset, setPreset] = useState<OverridePreset>('balanced');
  const [patch, setPatch] = useState<ProfileTypedPatch>({});
  const [customYaml, setCustomYaml] = useState('');
  const [yamlExpanded, setYamlExpanded] = useState(false);

  const profileId = profile?.id ?? null;

  useEffect(() => {
    if (!profileId) return;
    let cancelled = false;
    const ctrl = new AbortController();

    setLoading(true);
    setLoadError(null);
    setError(null);
    setYamlExpanded(false);

    const load = async () => {
      try {
        const res = await api.profileOverrides(profileId, ctrl.signal);
        if (cancelled) return;
        setPreset(res.preset || 'balanced');
        setPatch(res.patch ?? {});
        setCustomYaml(res.custom_yaml ?? '');
        if (res.custom_yaml && res.custom_yaml.trim() !== '') {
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

  const handleSave = async (applyNow: boolean) => {
    if (!profile) return;
    setSaving(true);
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
      setSaving(false);
    }
  };

  return (
    <Dialog.Root
      open={Boolean(profile)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-drawer bg-backdrop backdrop-blur-[2px]" />
        <Dialog.Content
          aria-describedby={undefined}
          className="fixed inset-y-0 right-0 z-drawer flex w-full max-w-[540px] flex-col border-l border-line-strong bg-overlay shadow-overlay focus:outline-none"
        >
          <div className="flex items-center justify-between gap-3 border-b border-line-subtle px-5 py-4 shrink-0">
            <div className="min-w-0">
              <Dialog.Title className="text-base font-semibold text-text cjk-truncate">
                覆写与优化 · {profile?.name}
              </Dialog.Title>
              <p className="text-xs text-text-3">
                声明式合并，零 JS 脚本风险；保存前自动校验并支持一键回滚。
              </p>
            </div>
            <Dialog.Close asChild>
              <Button variant="ghost" size="xs" aria-label="关闭抽屉" className="h-7 w-7 px-0">
                <X className="h-4 w-4" />
              </Button>
            </Dialog.Close>
          </div>

          <div className="flex-1 overflow-y-auto px-5 py-4 space-y-5">
            {loading ? (
              <div className="flex items-center justify-center py-12 text-xs text-text-3 gap-2">
                <Loader2 className="h-4 w-4 animate-spin" />
                正在读取覆写配置…
              </div>
            ) : loadError ? (
              <div className="rounded-md border border-err-border bg-err-soft px-3 py-3 text-xs text-err">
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
                      onClick={() => setPreset('balanced')}
                      className={cn(
                        'rounded-lg border p-3 text-left transition-colors cursor-pointer space-y-1',
                        preset === 'balanced'
                          ? 'border-accent-border bg-selected'
                          : 'border-line bg-sunken hover:border-line-strong',
                      )}
                    >
                      <div className="text-xs font-semibold text-text">均衡（Balanced）</div>
                      <p className="text-micro text-text-3">
                        并发握手、统一测速、基础保活与私网嗅探豁免。
                      </p>
                    </button>
                    <button
                      type="button"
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
                      <p className="text-micro text-text-3">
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
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_high_rate: !p.exclude_high_rate }))
                      }
                      className={cn(
                        'h-7 rounded-full border px-3 text-micro font-medium transition-colors cursor-pointer',
                        patch.exclude_high_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      排除高倍率（≥2x）
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        setPatch((p) => ({ ...p, exclude_low_rate: !p.exclude_low_rate }))
                      }
                      className={cn(
                        'h-7 rounded-full border px-3 text-micro font-medium transition-colors cursor-pointer',
                        patch.exclude_low_rate
                          ? 'border-accent-border bg-accent-soft text-accent'
                          : 'border-line bg-sunken text-text-2 hover:border-line-strong',
                      )}
                    >
                      排除低倍率（0.x）
                    </button>
                  </div>

                  <div className="space-y-1.5">
                    <div className="text-micro text-text-3">排除地区</div>
                    <div className="flex flex-wrap gap-1.5">
                      {REGION_CHIPS.map((r) => {
                        const active = (patch.exclude_regions ?? []).includes(r.id);
                        return (
                          <button
                            key={r.id}
                            type="button"
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_regions: toggleInList(p.exclude_regions, r.id),
                              }))
                            }
                            className={cn(
                              'h-6 rounded-md border px-2.5 text-micro transition-colors cursor-pointer',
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
                    <div className="text-micro text-text-3">排除协议</div>
                    <div className="flex flex-wrap gap-1.5">
                      {PROTOCOL_CHIPS.map((pr) => {
                        const active = (patch.exclude_protocols ?? []).includes(pr.id);
                        return (
                          <button
                            key={pr.id}
                            type="button"
                            onClick={() =>
                              setPatch((p) => ({
                                ...p,
                                exclude_protocols: toggleInList(p.exclude_protocols, pr.id),
                              }))
                            }
                            className={cn(
                              'h-6 rounded-md border px-2.5 font-mono text-micro transition-colors cursor-pointer',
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
                      <span className="text-micro text-text-3">Mixed 端口</span>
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
                    <label className="space-y-1">
                      <span className="text-micro text-text-3">内核日志级别</span>
                      <select
                        value={patch.log_level ?? ''}
                        onChange={(e) =>
                          setPatch((p) => ({
                            ...p,
                            log_level: (e.target.value || undefined) as LogLevel | undefined,
                          }))
                        }
                        className="h-8 w-full rounded-md border border-line bg-sunken px-2.5 font-mono text-xs text-text"
                      >
                        <option value="">沿用预设</option>
                        <option value="debug">debug</option>
                        <option value="info">info</option>
                        <option value="warn">warn</option>
                        <option value="error">error</option>
                      </select>
                    </label>
                  </div>

                  <div className="flex items-center justify-between gap-3 rounded-lg bg-sunken px-3 py-2.5">
                    <div>
                      <div className="text-xs font-medium text-text">允许局域网连接</div>
                      <div className="text-micro text-text-faint">开启后同局域网设备可接入 Mixed 端口</div>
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
                      <div className="text-micro text-text-faint">如遇双栈泄漏或连接异常建议保持关闭</div>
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
                      <p className="text-micro text-text-faint">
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
                  <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                    {error}
                  </div>
                )}
              </>
            )}
          </div>

          <div className="flex items-center justify-end gap-2 border-t border-line-subtle bg-sunken/70 px-5 py-3 shrink-0">
            <Button variant="ghost" size="sm" onClick={onClose}>
              取消
            </Button>
            <Button
              variant="secondary"
              size="sm"
              disabled={loading || saving || Boolean(loadError)}
              onClick={() => void handleSave(false)}
            >
              仅保存
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={loading || saving || Boolean(loadError)}
              onClick={() => void handleSave(true)}
            >
              {saving ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <Save className="h-3.5 w-3.5" />
              )}
              保存并应用
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
