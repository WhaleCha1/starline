import { useEffect, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { Link2, Loader2, X } from 'lucide-react';
import { toast } from 'sonner';
import { api, extractPortInUse } from '../../api';
import type { ProfileKind } from '../../types';
import { Button, SegmentedSwitch } from '../../components/ui';

export interface AddProfileDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  isFirstProfile: boolean;
  onCreated: () => void;
  onPortConflict?: (port: number) => void;
}

export function AddProfileDialog({
  open,
  onOpenChange,
  isFirstProfile,
  onCreated,
  onPortConflict,
}: AddProfileDialogProps) {
  const [kind, setKind] = useState<ProfileKind>('remote');
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [yaml, setYaml] = useState('');
  const [interval, setInterval] = useState('720');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setError(null);
    }
  }, [open]);

  const handleCreate = async () => {
    setError(null);
    if (!name.trim()) {
      setError('请填写订阅名称');
      return;
    }
    if (kind === 'remote' && !/^https?:\/\//i.test(url.trim())) {
      setError('请输入以 http:// 或 https:// 开头的订阅链接');
      return;
    }
    if (kind === 'local' && !yaml.trim()) {
      setError('请粘贴有效的 YAML 配置内容');
      return;
    }
    setPending(true);
    try {
      const intervalMin = Math.max(0, Math.trunc(Number(interval) || 0));
      const created = await api.createProfile({
        name: name.trim(),
        kind,
        url: kind === 'remote' ? url.trim() : undefined,
        content_yaml: kind === 'local' ? yaml : undefined,
        update_interval_min: kind === 'remote' ? intervalMin : undefined,
        fetch_now: kind === 'remote',
      });
      if (isFirstProfile) {
        try {
          await api.activateProfile(created.id);
        } catch (actErr) {
          const conflictPort = extractPortInUse(actErr);
          if (conflictPort) onPortConflict?.(conflictPort);
        }
      }
      toast.success('订阅已添加');
      onOpenChange(false);
      setName('');
      setUrl('');
      setYaml('');
      onCreated();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(false);
    }
  };

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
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
            value={kind}
            onChange={(k) => {
              setKind(k);
              setError(null);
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
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="例如：备用线路"
                className="h-9 w-full rounded-lg border border-line bg-sunken px-3 text-xs text-text placeholder:text-text-faint"
              />
            </label>

            {kind === 'remote' ? (
              <>
                <label className="block space-y-1">
                  <span className="text-xs font-medium text-text-2">订阅 URL</span>
                  <div className="relative">
                    <Link2 className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-faint" />
                    <input
                      type="url"
                      value={url}
                      onChange={(e) => setUrl(e.target.value)}
                      placeholder="https://example.com/sub"
                      className="h-9 w-full rounded-lg border border-line bg-sunken pl-8 pr-3 font-mono text-xs text-text placeholder:text-text-faint"
                    />
                  </div>
                </label>
                <label className="block space-y-1">
                  <span className="text-xs font-medium text-text-2">自动更新频率</span>
                  <select
                    value={interval}
                    onChange={(e) => setInterval(e.target.value)}
                    className="h-9 w-full sm:w-56 rounded-lg border border-line bg-sunken px-3 text-xs text-text hover:border-line-strong"
                  >
                    <option value="720">每 12 小时（推荐）</option>
                    <option value="360">每 6 小时</option>
                    <option value="1440">每 24 小时</option>
                    <option value="0">仅手动更新</option>
                  </select>
                </label>
              </>
            ) : (
              <label className="block space-y-1">
                <span className="text-xs font-medium text-text-2">YAML 内容</span>
                <textarea
                  rows={8}
                  value={yaml}
                  onChange={(e) => setYaml(e.target.value)}
                  placeholder="proxies:&#10;  - ..."
                  className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-xs text-text placeholder:text-text-faint resize-y"
                />
              </label>
            )}
          </div>

          {error && (
            <div className="rounded-md border border-err-border bg-err-soft px-3 py-2 text-xs text-err">
              {error}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 pt-1">
            <Button variant="secondary" size="sm" onClick={() => onOpenChange(false)}>
              取消
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={pending}
              onClick={() => void handleCreate()}
            >
              {pending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存订阅
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
