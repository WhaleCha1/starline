import { useEffect, useRef, useState } from 'react';
import { Download, FolderOpen, ShieldCheck } from 'lucide-react';
import { api } from '../api';
import { ApiError } from '../api/client';
import { getKernelSetup, installKernel, type KernelSetupStatus } from '../api/kernelSetup';
import { useI18n } from '../i18n';
import { Button } from './ui';

interface KernelSetupProps {
  onChange: (ready: boolean) => void;
  onBusyChange?: (busy: boolean) => void;
  onInstalled?: () => void;
  disabled?: boolean;
}

type Action = 'check' | 'download' | 'offline' | 'repair';

export function KernelSetup({ onChange, onBusyChange, onInstalled, disabled }: KernelSetupProps) {
  const { locale } = useI18n();
  const tr = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const [status, setStatus] = useState<KernelSetupStatus>();
  const [busy, setBusy] = useState<Action | null>('check');
  const [error, setError] = useState('');
  const active = useRef<AbortController | null>(null);
  const input = useRef<HTMLInputElement>(null);
  const ready = status?.state === 'ready' || status?.state === 'external';

  useEffect(() => { onChange(ready); }, [ready, onChange]);
  useEffect(() => { onBusyChange?.(busy !== null); }, [busy, onBusyChange]);

  async function run(action: Action, archive?: File) {
    if (active.current) return;
    if (action === 'offline' && (
      !archive || !archive.size || !/\.zip$/i.test(archive.name) ||
      (status?.archive_bytes ? archive.size !== status.archive_bytes : archive.size > 32 * 1024 * 1024)
    )) {
      setError('invalid_archive');
      return;
    }
    const request = new AbortController();
    active.current = request;
    const timer = window.setTimeout(() => request.abort(), action === 'check' ? 10_000 : 180_000);
    setBusy(action);
    setError('');
    try {
      let next: KernelSetupStatus;
      if (action === 'repair' || action === 'check') {
        if (action === 'repair') await api.serviceInstall(request.signal);
        next = await getKernelSetup(request.signal);
        if (action === 'repair' && next.state === 'repair_service') setError('repair_pending');
      } else {
        try {
          next = await installKernel(request.signal, archive);
        } catch (err) {
          if (!(err instanceof ApiError) || err.status !== 409) throw err;
          next = await getKernelSetup(request.signal);
          setError(err.code ?? 'install_failed');
        }
      }
      if (active.current !== request) return;
      setStatus(next);
      if (action !== 'check') onInstalled?.();
    } catch (err) {
      if (active.current !== request) return;
      setError(request.signal.aborted ? 'timeout' : err instanceof ApiError && err.code ? err.code : action);
    } finally {
      window.clearTimeout(timer);
      if (active.current === request) {
        active.current = null;
        setBusy(null);
      }
    }
  }

  useEffect(() => {
    void run('check');
    return () => {
      active.current?.abort();
      active.current = null;
    };
  }, []);

  if (ready || (!status && busy)) return null;
  const locked = disabled || busy !== null;
  const install = status?.can_install && (status.state === 'missing' || status.state === 'unknown');
  const repair = status?.state === 'repair_service' && status.portable === false;
  const officialUrl = status?.download_url?.startsWith('https://github.com/MetaCubeX/mihomo/releases/download/')
    ? status.download_url : undefined;
  const errors: Record<string, string> = {
    timeout: tr('等待超时。请先重新检查安装状态。', 'Timed out. Recheck the installation status first.'),
    invalid_archive: tr('离线包不匹配，请按上方文件名和校验值选择原版 ZIP。', 'Choose the original ZIP matching the filename and checksum above.'),
    download_failed: tr('下载失败。请检查 GitHub 连接，或使用离线包。', 'Download failed. Check GitHub access or use the offline ZIP.'),
    unsafe_path: tr('安装目录不安全，请检查目录权限和链接。', 'Check the installation folder permissions and links.'),
    install_in_progress: tr('另一项安装正在进行，请稍后重新检查。', 'Another installation is running. Recheck shortly.'),
    uac_cancelled: tr('已取消管理员授权。', 'Administrator approval was cancelled.'),
    binary_not_found: tr('缺少增强服务或内核文件，请检查安装目录。', 'Check the installation folder for missing service or kernel files.'),
    service_installer_unavailable: tr('无法修复增强服务，请重新运行安装程序。', 'Run the Starline installer again to repair the service.'),
    install_failed: repair
      ? tr('服务修复失败。请检查本地内核是否来自星轨指定的官方版本，再运行安装程序。', 'Repair failed. Check that the local kernel matches the official version selected by Starline, then rerun the installer.')
      : tr('安装失败，请检查安装目录的写入权限和剩余空间。', 'Installation failed. Check folder permissions and free space.'),
    repair_pending: tr('服务尚未就绪，请稍后重新检查。', 'The service is still unavailable. Recheck shortly.'),
    check: tr('无法检查内核，请确认星轨正在运行。', 'Could not check the kernel. Check that Starline is running.'),
  };

  return (
    <section className="space-y-2 rounded-lg border border-line bg-sunken p-3 text-xs text-text-2">
      <h3 className="text-sm font-medium text-text">
        {install ? tr('安装 Mihomo 内核', 'Install Mihomo') + ' ' + (status.version ?? '')
          : repair ? tr('修复增强服务', 'Repair the privileged service') : tr('检查内核', 'Check kernel')}
      </h3>
      {install ? (
        <>
          <p>{tr('从 GitHub 下载并校验官方 ZIP，也可选择已下载的文件。', 'Download and verify the official ZIP from GitHub or select a local copy.')}</p>
          <details className="break-all">
            <summary className="cursor-pointer">{tr('离线包与校验值', 'Offline package and checksum')}</summary>
            <div className="mt-1 select-text font-mono">
              {officialUrl ? <a href={officialUrl} target="_blank" rel="noopener noreferrer" className="text-accent underline">
                {status.archive_name}
              </a> : status.archive_name}
              <br />SHA-256 {status.sha256}
            </div>
          </details>
          <input ref={input} type="file" hidden accept=".zip" onChange={event => {
            const file = event.currentTarget.files?.[0];
            event.currentTarget.value = '';
            if (file && !locked) void run('offline', file);
          }} />
        </>
      ) : repair ? (
        <p>{tr('修复需要管理员授权，重启增强服务可能短暂中断连接。', 'Repair needs administrator approval. Restarting the service may briefly interrupt connections.')}</p>
      ) : status?.state === 'custom_missing' ? (
        <p>{tr('找不到自定义内核，请检查指定的文件路径。', 'Check the configured path to your custom kernel.')}</p>
      ) : status?.state === 'unsupported' ? (
        <p>{tr('当前平台不支持自动安装，请手动安装 Mihomo。', 'Install Mihomo manually on this platform.')}</p>
      ) : status && (
        <p>{tr('暂时无法确认内核状态，请检查内核文件和服务连接。', 'Check the kernel files and service connection, then try again.')}</p>
      )}
      {error && <p role="alert" className="text-err">{errors[error] ?? tr('操作失败，请重新检查状态后重试。', 'Operation failed. Recheck the status and retry.')}</p>}
      <div className="flex flex-wrap gap-2">
        {install && <>
          <Button size="sm" variant="primary" disabled={locked} loading={busy === 'download'} onClick={() => void run('download')}>
            <Download className="size-3.5" />{tr('下载并安装', 'Download and install')}
          </Button>
          <Button size="sm" variant="secondary" disabled={locked} loading={busy === 'offline'} onClick={() => input.current?.click()}>
            <FolderOpen className="size-3.5" />{tr('选择离线包', 'Choose ZIP')}
          </Button>
        </>}
        {repair && <Button size="sm" variant="primary" disabled={locked} loading={busy === 'repair'} onClick={() => void run('repair')}>
          <ShieldCheck className="size-3.5" />{tr('以管理员身份修复', 'Repair as administrator')}
        </Button>}
        <Button size="sm" variant="ghost" disabled={locked} loading={busy === 'check'} onClick={() => void run('check')}>
          {tr('重新检查', 'Recheck')}
        </Button>
      </div>
    </section>
  );
}
