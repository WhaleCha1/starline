import { useCallback, useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import * as Switch from '@radix-ui/react-switch';
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FolderInput,
  Link2,
  Loader2,
  Plus,
  RefreshCw,
  Rss,
  Save,
  Search,
  Sliders,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../api';
import type {
  LogLevel,
  OverridePreset,
  ProfileItem,
  ProfileKind,
  ProfileTypedPatch,
} from '../types';
import { cn, formatBytes, formatTimeShort } from '../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  SegmentedSwitch,
} from '../components/ui';

export interface ProfilesPageProps {
  profiles: ProfileItem[];
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
  onPortConflict?: (port: number) => void;
  onOpenWizard?: () => void;
}

const KIND_LABELS: Record<ProfileKind, string> = {
  remote: '远程订阅',
  local: '本地 YAML',
  clash_import: 'Clash Verge 导入',
};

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

function formatExpire(expireAt?: string): string {
  if (!expireAt) return '未提供到期时间';
  const d = new Date(expireAt);
  if (Number.isNaN(d.getTime())) return expireAt;
  return d.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' });
}

export function ProfilesPage({
  profiles,
  loading,
  error,
  onRefresh,
  onPortConflict,
  onOpenWizard,
}: ProfilesPageProps) {
  const [addOpen, setAddOpen] = useState(false);
  const [addKind, setAddKind] = useState<ProfileKind>('remote');
  const [addName, setAddName] = useState('');
  const [addUrl, setAddUrl] = useState('');
  const [addYaml, setAddYaml] = useState('');
  const [addInterval, setAddInterval] = useState('1440');
  const [addPending, setAddPending] = useState(false);
  const [addError, setAddError] = useState<string | null>(null);

  const [importOpen, setImportOpen] = useState(false);
  const [importPath, setImportPath] = useState('');
  const [importName, setImportName] = useState('');
  const [importPending, setImportPending] = useState(false);
  const [importDetecting, setImportDetecting] = useState(false);
  const [importError, setImportError] = useState<string | null>(null);
  const localFileInputRef = useRef<HTMLInputElement>(null);

  const [busyId, setBusyId] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ProfileItem | null>(null);
  const [deletePending, setDeletePending] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  // Overrides drawer state
  const [overrideTarget, setOverrideTarget] = useState<ProfileItem | null>(null);
  const [overrideLoading, setOverrideLoading] = useState(false);
  const [overrideSaving, setOverrideSaving] = useState(false);
  const [overrideError, setOverrideError] = useState<string | null>(null);
  const [preset, setPreset] = useState<OverridePreset>('balanced');
  const [patch, setPatch] = useState<ProfileTypedPatch>({});
  const [customYaml, setCustomYaml] = useState('');
  const [yamlExpanded, setYamlExpanded] = useState(false);

  const openOverrides = useCallback(async (profile: ProfileItem) => {
    setOverrideTarget(profile);
    setOverrideLoading(true);
    setOverrideError(null);
    setYamlExpanded(false);
    try {
      const res = await api.profileOverrides(profile.id);
      setPreset(res.preset || 'balanced');
      setPatch(res.patch ?? {});
      setCustomYaml(res.custom_yaml ?? '');
      if (res.custom_yaml && res.custom_yaml.trim() !== '') {
        setYamlExpanded(true);
      }
    } catch {
      setPreset('balanced');
      setPatch({});
      setCustomYaml('');
    } finally {
      setOverrideLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!addOpen) {
      setAddError(null);
    }
  }, [addOpen]);

  const handleCreate = async () => {
    setAddError(null);
    if (!addName.trim()) {
      setAddError('请填写订阅名称');
      return;
    }
    if (addKind === 'remote' && !/^https?:\/\//i.test(addUrl.trim())) {
      setAddError('请输入以 http:// 或 https:// 开头的订阅链接');
      return;
    }
    if (addKind === 'local' && !addYaml.trim()) {
      setAddError('请粘贴有效的 YAML 配置内容');
      return;
    }
    setAddPending(true);
    try {
      const intervalMin = Math.max(0, Math.trunc(Number(addInterval) || 0));
      const created = await api.createProfile({
        name: addName.trim(),
        kind: addKind,
        url: addKind === 'remote' ? addUrl.trim() : undefined,
        content_yaml: addKind === 'local' ? addYaml : undefined,
        update_interval_min: addKind === 'remote' && intervalMin > 0 ? intervalMin : undefined,
        fetch_now: addKind === 'remote',
      });
      if (profiles.length === 0) {
        try {
          await api.activateProfile(created.id);
        } catch (actErr) {
          const conflictPort = extractPortInUse(actErr);
          if (conflictPort) onPortConflict?.(conflictPort);
        }
      }
      toast.success('订阅已添加');
      setAddOpen(false);
      setAddName('');
      setAddUrl('');
      setAddYaml('');
      onRefresh();
    } catch (err) {
      setAddError(err instanceof Error ? err.message : String(err));
    } finally {
      setAddPending(false);
    }
  };

  const handleDetectClashPath = async (silent = false) => {
    setImportDetecting(true);
    setImportError(null);
    try {
      const res = await api.detectClashPaths();
      if (res.candidates && res.candidates.length > 0) {
        setImportPath((prev) => prev.trim() || res.candidates[0].path);
        if (!silent) toast.success(`已定位 ${res.candidates[0].label}`);
      } else if (!silent) {
        setImportError('未在默认目录找到 Clash Verge，可点击「选择本地 YAML 文件」直接导入');
      }
    } catch (err) {
      if (!silent) setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImportDetecting(false);
    }
  };

  useEffect(() => {
    if (importOpen && !importPath) {
      void handleDetectClashPath(true);
    }
  }, [importOpen]);

  const handleImportLocalFile = async (file: File | null) => {
    if (!file) return;
    setImportError(null);
    setImportPending(true);
    try {
      const text = await file.text();
      if (!text.trim()) {
        setImportError('所选 YAML 文件为空');
        return;
      }
      const derived = importName.trim() || file.name.replace(/\.(yaml|yml)$/i, '') || '本地配置';
      await api.createProfile({ name: derived, kind: 'local', content_yaml: text });
      toast.success(`已导入本地配置：${derived}`);
      setImportOpen(false);
      setImportPath('');
      setImportName('');
      onRefresh();
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImportPending(false);
      if (localFileInputRef.current) localFileInputRef.current.value = '';
    }
  };

  const handleImportClash = async () => {
    setImportError(null);
    const trimmed = importPath.trim();
    if (!trimmed) {
      setImportError('请手动输入 Clash Verge 配置目录或 YAML 文件路径');
      return;
    }
    setImportPending(true);
    try {
      const res = await api.importClashProfile({
        path: trimmed,
        name: importName.trim() || undefined,
        activate: profiles.length === 0,
      });
      if (res.has_unsupported_scripts || (res.warnings?.length ?? 0) > 0) {
        toast.warning('已导入配置：检测到 JS 脚本覆写并已安全拦截');
      } else {
        toast.success(`已导入「${res.profile.name}」`);
      }
      setImportOpen(false);
      setImportPath('');
      setImportName('');
      onRefresh();
    } catch (err) {
      setImportError(err instanceof Error ? err.message : String(err));
    } finally {
      setImportPending(false);
    }
  };

  const handleActivate = async (p: ProfileItem) => {
    setBusyId(p.id);
    try {
      const res = await api.activateProfile(p.id);
      if (res.reload_error) {
        toast.warning(`「${p.name}」重载提示：${res.reload_error}`);
      } else {
        toast.success(`已切换并激活「${p.name}」`);
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(`激活失败：${msg}`, { duration: Infinity });
    } finally {
      setBusyId(null);
    }
  };

  const handleRefreshProfile = async (p: ProfileItem) => {
    setBusyId(p.id);
    try {
      const res = await api.refreshProfile(p.id);
      if (res.reload_error) {
        toast.warning(`「${p.name}」已更新，但重载提示：${res.reload_error}`);
      } else {
        toast.success(`已更新「${p.name}」`);
      }
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      const msg = err instanceof Error ? err.message : String(err);
      toast.error(`更新失败：${msg}`, { duration: Infinity });
    } finally {
      setBusyId(null);
    }
  };

  const handleDelete = async () => {
    if (!deleteTarget) return;
    setDeletePending(true);
    setDeleteError(null);
    try {
      await api.deleteProfile(deleteTarget.id);
      toast.success(`已删除「${deleteTarget.name}」`);
      setDeleteTarget(null);
      onRefresh();
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : String(err));
    } finally {
      setDeletePending(false);
    }
  };

  const handleSaveOverrides = async (applyNow: boolean) => {
    if (!overrideTarget) return;
    setOverrideSaving(true);
    setOverrideError(null);
    try {
      const res = await api.updateProfileOverrides(overrideTarget.id, {
        preset,
        patch,
        custom_yaml: customYaml,
        apply: applyNow,
      });
      if (res.reload_error) {
        toast.warning(`覆写已保存，但重载提示：${res.reload_error}`);
      } else {
        toast.success(
          applyNow ? '覆写已保存并重新编译生效' : '覆写规则已保存',
        );
      }
      setOverrideTarget(null);
      onRefresh();
    } catch (err) {
      const conflictPort = extractPortInUse(err);
      if (conflictPort) {
        onPortConflict?.(conflictPort);
        return;
      }
      setOverrideError(err instanceof Error ? err.message : String(err));
    } finally {
      setOverrideSaving(false);
    }
  };

  return (
    <div className="space-y-4 min-w-0">
      {/* Toolbar */}
      <Panel
        padding="sm"
        className="h-auto flex-row flex-wrap items-center justify-between gap-3"
      >
        <div className="flex items-center gap-2 min-w-0">
          <Rss className="h-4 w-4 text-accent shrink-0" />
          <span className="text-sm font-semibold text-text">订阅与配置</span>
          <Badge tone="neutral" mono size="xs">
            {profiles.length}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => setImportOpen(true)}>
            <FolderInput className="h-3.5 w-3.5" />
            从 Clash Verge 导入
          </Button>
          <Button variant="primary" size="sm" onClick={() => setAddOpen(true)}>
            <Plus className="h-3.5 w-3.5" />
            添加订阅
          </Button>
          <Button variant="secondary" size="sm" onClick={onRefresh} aria-label="刷新订阅列表">
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
        </div>
      </Panel>

      {error && (
        <div className="rounded-lg border border-err-border bg-err-soft px-4 py-3 text-xs text-err">
          无法读取订阅列表：{error}
        </div>
      )}

      {/* Profile Cards */}
      {loading && profiles.length === 0 ? (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          {[0, 1].map((i) => (
            <Panel key={i} className="h-44 animate-pulse" padding="none" />
          ))}
        </div>
      ) : profiles.length === 0 ? (
        <Panel padding="md" className="h-auto py-12 items-center text-center gap-3">
          <span className="inline-flex h-11 w-11 items-center justify-center rounded-xl border border-accent-border bg-accent-soft text-accent">
            <Rss className="h-5 w-5" />
          </span>
          <div className="space-y-1">
            <h2 className="text-base font-semibold text-text">还没有导入任何订阅</h2>
            <p className="text-xs text-text-3 max-w-[420px]">
              粘贴你的远程订阅链接，或显式指定本机 Clash Verge 配置路径导入。订阅地址将经本地系统密钥加密存储，绝不出现在日志或诊断包中。
            </p>
          </div>
          <div className="flex flex-wrap items-center justify-center gap-2 pt-1">
            <Button variant="primary" size="sm" onClick={() => setAddOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              添加订阅
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setImportOpen(true)}>
              <FolderInput className="h-3.5 w-3.5" />
              从 Clash Verge 导入
            </Button>
            {onOpenWizard && (
              <Button variant="ghost" size="sm" onClick={onOpenWizard}>
                打开 3 步向导
              </Button>
            )}
          </div>
        </Panel>
      ) : (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-4 items-stretch">
          {profiles.map((p) => {
            const used = (p.upload_bytes ?? 0) + (p.download_bytes ?? 0);
            const total = p.total_bytes ?? 0;
            const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
            const hasWarn = Boolean(
              p.has_unsupported_scripts || (p.warnings && p.warnings.length > 0),
            );
            const isBusy = busyId === p.id;

            return (
              <Panel
                key={p.id}
                padding="md"
                className={cn(
                  'gap-3.5',
                  p.active && 'border-accent-border',
                )}
              >
                <div className="flex items-start justify-between gap-3 min-w-0">
                  <div className="min-w-0 flex-1 space-y-1">
                    <div className="flex flex-wrap items-center gap-2 min-w-0">
                      <h3 className="text-sm font-semibold text-text cjk-truncate" title={p.name}>
                        {p.name}
                      </h3>
                      <Badge tone="neutral" size="xs">
                        {KIND_LABELS[p.kind] ?? p.kind}
                      </Badge>
                      {p.active && (
                        <Badge tone="ok" size="xs" dot>
                          当前生效
                        </Badge>
                      )}
                      {hasWarn && (
                        <Badge tone="warn" size="xs">
                          <AlertTriangle className="h-3 w-3" />
                          含已拦截项
                        </Badge>
                      )}
                    </div>
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-micro text-text-3 font-mono tabular-nums">
                      {p.url_host && <span>{p.url_host}</span>}
                      <span>
                        更新：{p.last_updated_at ? formatTimeShort(p.last_updated_at) : '—'}
                      </span>
                      <span>到期：{formatExpire(p.expire_at)}</span>
                    </div>
                  </div>
                </div>

                {/* Quota Bar */}
                {total > 0 && (
                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between text-micro text-text-3 font-mono tabular-nums">
                      <span>
                        已用 {formatBytes(used)} / {formatBytes(total)}
                      </span>
                      <span>{pct}%</span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-sunken">
                      <div
                        className={cn(
                          'h-full rounded-full transition-all',
                          pct >= 90 ? 'bg-err' : pct >= 75 ? 'bg-warn' : 'bg-accent',
                        )}
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                  </div>
                )}

                {/* Errors & Script Intercept Warnings */}
                {p.last_error && (
                  <div className="rounded-md border border-err-border bg-err-soft/70 px-2.5 py-2 text-micro text-err">
                    最近错误：{p.last_error}
                  </div>
                )}

                {hasWarn && (
                  <details className="rounded-md border border-warn-border bg-warn-soft/55 px-2.5 py-2 text-micro text-warn">
                    <summary className="cursor-pointer font-medium select-none">
                      {p.has_unsupported_scripts
                        ? '检测到 JS 脚本覆写（已安全拦截，未执行）'
                        : `导入提示（${p.warnings?.length ?? 0} 项）`}
                    </summary>
                    {p.warnings && p.warnings.length > 0 && (
                      <ul className="mt-1.5 list-disc pl-4 space-y-0.5 text-text-2">
                        {p.warnings.map((w, i) => (
                          <li key={i}>{w}</li>
                        ))}
                      </ul>
                    )}
                  </details>
                )}

                {/* Footer Actions */}
                <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t border-line-subtle pt-3">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {!p.active && (
                      <Button
                        variant="primary"
                        size="xs"
                        disabled={isBusy}
                        onClick={() => void handleActivate(p)}
                        className="h-7 px-2.5"
                      >
                        {isBusy ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <CheckCircle2 className="h-3 w-3" />
                        )}
                        启用
                      </Button>
                    )}
                    {p.kind === 'remote' && (
                      <Button
                        variant="secondary"
                        size="xs"
                        disabled={isBusy}
                        onClick={() => void handleRefreshProfile(p)}
                        className="h-7 px-2.5"
                      >
                        <RefreshCw className={cn('h-3 w-3', isBusy && 'animate-spin')} />
                        更新
                      </Button>
                    )}
                    <Button
                      variant="secondary"
                      size="xs"
                      onClick={() => void openOverrides(p)}
                      className="h-7 px-2.5"
                    >
                      <Sliders className="h-3 w-3" />
                      覆写与优化
                    </Button>
                  </div>

                  <Button
                    variant="ghost"
                    size="xs"
                    disabled={isBusy}
                    aria-label={`删除 ${p.name}`}
                    onClick={() => {
                      setDeleteError(null);
                      setDeleteTarget(p);
                    }}
                    className="h-7 text-text-3 hover:text-err"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </Panel>
            );
          })}
        </div>
      )}

      {/* Add Profile Dialog */}
      <Dialog.Root open={addOpen} onOpenChange={setAddOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop backdrop-blur-[2px]" />
          <Dialog.Content
            aria-describedby={undefined}
            className="fixed left-1/2 top-1/2 z-modal w-[calc(100vw-24px)] max-w-[520px] -translate-x-1/2 -translate-y-1/2 rounded-xl border border-line-strong bg-overlay p-5 shadow-overlay focus:outline-none space-y-4"
          >
            <div className="flex items-center justify-between gap-2">
              <Dialog.Title className="text-base font-semibold text-text">
                添加订阅
              </Dialog.Title>
              <Dialog.Close asChild>
                <Button variant="ghost" size="xs" aria-label="关闭" className="h-7 w-7 px-0">
                  <X className="h-4 w-4" />
                </Button>
              </Dialog.Close>
            </div>

            <SegmentedSwitch<ProfileKind>
              value={addKind}
              onChange={(k) => {
                setAddKind(k);
                setAddError(null);
              }}
              ariaLabel="订阅类型"
              options={[
                { value: 'remote', label: '远程订阅 URL' },
                { value: 'local', label: '本地 YAML' },
              ]}
            />

            <div className="space-y-3">
              <label className="block space-y-1">
                <span className="text-xs font-medium text-text-2">名称</span>
                <input
                  type="text"
                  value={addName}
                  onChange={(e) => setAddName(e.target.value)}
                  placeholder="例如：备用线路"
                  className="h-9 w-full rounded-lg border border-line bg-sunken px-3 text-xs text-text placeholder:text-text-faint"
                />
              </label>

              {addKind === 'remote' ? (
                <>
                  <label className="block space-y-1">
                    <span className="text-xs font-medium text-text-2">订阅 URL</span>
                    <div className="relative">
                      <Link2 className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
                      <input
                        type="url"
                        value={addUrl}
                        onChange={(e) => setAddUrl(e.target.value)}
                        placeholder="https://example.com/sub"
                        className="h-9 w-full rounded-lg border border-line bg-sunken pl-8 pr-3 font-mono text-xs text-text placeholder:text-text-faint"
                      />
                    </div>
                  </label>
                  <label className="block space-y-1">
                    <span className="text-xs font-medium text-text-2">自动更新间隔（分钟，0 为手动）</span>
                    <input
                      type="number"
                      min={0}
                      max={10080}
                      value={addInterval}
                      onChange={(e) => setAddInterval(e.target.value)}
                      className="h-9 w-36 rounded-lg border border-line bg-sunken px-3 font-mono text-xs text-text tabular-nums"
                    />
                  </label>
                </>
              ) : (
                <label className="block space-y-1">
                  <span className="text-xs font-medium text-text-2">YAML 内容</span>
                  <textarea
                    rows={8}
                    value={addYaml}
                    onChange={(e) => setAddYaml(e.target.value)}
                    placeholder="proxies:&#10;  - ..."
                    className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                  />
                </label>
              )}
            </div>

            {addError && (
              <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                {addError}
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="secondary" size="sm" onClick={() => setAddOpen(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={addPending}
                onClick={() => void handleCreate()}
              >
                {addPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                保存订阅
              </Button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      {/* Explicit Clash Verge Import Dialog */}
      <Dialog.Root open={importOpen} onOpenChange={setImportOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-modal bg-backdrop backdrop-blur-[2px]" />
          <Dialog.Content
            aria-describedby={undefined}
            className="fixed left-1/2 top-1/2 z-modal w-[calc(100vw-24px)] max-w-[520px] -translate-x-1/2 -translate-y-1/2 rounded-xl border border-line-strong bg-overlay p-5 shadow-overlay focus:outline-none space-y-4"
          >
            <div className="flex items-center justify-between gap-2">
              <Dialog.Title className="text-base font-semibold text-text">
                从 Clash Verge 导入
              </Dialog.Title>
              <Dialog.Close asChild>
                <Button variant="ghost" size="xs" aria-label="关闭" className="h-7 w-7 px-0">
                  <X className="h-4 w-4" />
                </Button>
              </Dialog.Close>
            </div>

            <p className="text-xs text-text-3 leading-relaxed">
              打开后会自动定位本机 Clash Verge 默认目录并优先导入当前生效配置，也可直接选择本地 YAML 文件。若包含不兼容的 JS 脚本覆写将自动跳过并给出清单提醒。
            </p>

            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                variant="secondary"
                size="xs"
                disabled={importDetecting || importPending}
                onClick={() => void handleDetectClashPath(false)}
              >
                {importDetecting ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Search className="h-3.5 w-3.5" />
                )}
                重新检测 Clash Verge 目录
              </Button>
              <Button
                type="button"
                variant="secondary"
                size="xs"
                disabled={importPending}
                onClick={() => localFileInputRef.current?.click()}
              >
                <Upload className="h-3.5 w-3.5" />
                选择本地 YAML 文件
              </Button>
              <input
                ref={localFileInputRef}
                type="file"
                accept=".yaml,.yml"
                className="hidden"
                onChange={(e) => void handleImportLocalFile(e.target.files?.[0] ?? null)}
              />
            </div>

            <div className="space-y-3">
              <label className="block space-y-1">
                <span className="text-xs font-medium text-text-2">配置目录或 YAML 路径</span>
                <input
                  type="text"
                  value={importPath}
                  onChange={(e) => setImportPath(e.target.value)}
                  placeholder="点击上方按钮自动填入，或粘贴目录 / YAML 路径"
                  className="h-9 w-full rounded-lg border border-line bg-sunken px-3 font-mono text-xs text-text placeholder:text-text-faint"
                />
              </label>
              <label className="block space-y-1">
                <span className="text-xs font-medium text-text-2">导入后显示名称（可选）</span>
                <input
                  type="text"
                  value={importName}
                  onChange={(e) => setImportName(e.target.value)}
                  placeholder="留空则自动命名"
                  className="h-9 w-full rounded-lg border border-line bg-sunken px-3 text-xs text-text placeholder:text-text-faint"
                />
              </label>
            </div>

            {importError && (
              <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                {importError}
              </div>
            )}

            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="secondary" size="sm" onClick={() => setImportOpen(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={importPending}
                onClick={() => void handleImportClash()}
              >
                {importPending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                开始导入
              </Button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      {/* Overrides Drawer */}
      <Dialog.Root
        open={Boolean(overrideTarget)}
        onOpenChange={(open) => {
          if (!open) setOverrideTarget(null);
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
                  覆写与优化 · {overrideTarget?.name}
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
              {overrideLoading ? (
                <div className="flex items-center justify-center py-12 text-xs text-text-3 gap-2">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  正在读取覆写配置…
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

                  {overrideError && (
                    <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
                      {overrideError}
                    </div>
                  )}
                </>
              )}
            </div>

            <div className="flex items-center justify-end gap-2 border-t border-line-subtle bg-sunken/70 px-5 py-3 shrink-0">
              <Button variant="ghost" size="sm" onClick={() => setOverrideTarget(null)}>
                取消
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={overrideLoading || overrideSaving}
                onClick={() => void handleSaveOverrides(false)}
              >
                仅保存
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={overrideLoading || overrideSaving}
                onClick={() => void handleSaveOverrides(true)}
              >
                {overrideSaving ? (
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

      {/* Delete Confirm */}
      <ConfirmAction
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
        title="删除订阅配置"
        tone="danger"
        pending={deletePending}
        error={deleteError}
        confirmLabel="确认删除"
        description={
          deleteTarget ? (
            <span>
              确定要删除 <span className="font-semibold text-text">{deleteTarget.name}</span> 吗？
            </span>
          ) : null
        }
        impact="该订阅及对应的加密链接与覆写规则将被永久移除。"
        onConfirm={handleDelete}
      />
    </div>
  );
}
