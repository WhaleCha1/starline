import { useCallback, useEffect, useRef, useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { Loader2, Search, Upload, X } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import { Button } from '../../components/ui';

export interface ImportClashDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  isFirstProfile: boolean;
  onImported: () => void;
}

export function ImportClashDialog({
  open,
  onOpenChange,
  isFirstProfile,
  onImported,
}: ImportClashDialogProps) {
  const [importPath, setImportPath] = useState('');
  const [importName, setImportName] = useState('');
  const [pending, setPending] = useState(false);
  const [detecting, setDetecting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const localFileInputRef = useRef<HTMLInputElement>(null);

  const handleDetectPath = useCallback(async (silent = false) => {
    setDetecting(true);
    setError(null);
    try {
      const res = await api.detectClashPaths();
      if (res.candidates && res.candidates.length > 0) {
        setImportPath((prev) => prev.trim() || res.candidates[0].path);
        if (!silent) toast.success(`已定位 ${res.candidates[0].label}`);
      } else if (!silent) {
        setError('未在默认目录找到 Clash Verge，可点击「选择本地 YAML 文件」直接导入');
      }
    } catch (err) {
      if (!silent) setError(err instanceof Error ? err.message : String(err));
    } finally {
      setDetecting(false);
    }
  }, []);

  useEffect(() => {
    if (open && !importPath) {
      void handleDetectPath(true);
    }
  }, [open, importPath, handleDetectPath]);

  const handleImportLocalFile = async (file: File | null) => {
    if (!file) return;
    setError(null);
    setPending(true);
    try {
      const text = await file.text();
      if (!text.trim()) {
        setError('所选 YAML 文件为空');
        return;
      }
      const derived = importName.trim() || file.name.replace(/\.(yaml|yml)$/i, '') || '本地配置';
      await api.createProfile({ name: derived, kind: 'local', content_yaml: text });
      toast.success(`已导入本地配置：${derived}`);
      onOpenChange(false);
      setImportPath('');
      setImportName('');
      onImported();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(false);
      if (localFileInputRef.current) localFileInputRef.current.value = '';
    }
  };

  const handleImportClash = async () => {
    setError(null);
    const trimmed = importPath.trim();
    if (!trimmed) {
      setError('请手动输入 Clash Verge 配置目录或 YAML 文件路径');
      return;
    }
    setPending(true);
    try {
      const res = await api.importClashProfile({
        path: trimmed,
        name: importName.trim() || undefined,
        activate: isFirstProfile,
      });
      if (res.has_unsupported_scripts || (res.warnings?.length ?? 0) > 0) {
        toast.warning('已导入配置：检测到 JS 脚本覆写并已安全拦截');
      } else {
        toast.success(`已导入「${res.profile.name}」`);
      }
      onOpenChange(false);
      setImportPath('');
      setImportName('');
      onImported();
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
              disabled={detecting || pending}
              onClick={() => void handleDetectPath(false)}
            >
              {detecting ? (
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
              disabled={pending}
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
              onClick={() => void handleImportClash()}
            >
              {pending && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              开始导入
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
