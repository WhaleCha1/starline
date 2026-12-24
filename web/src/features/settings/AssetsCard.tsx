import { useCallback, useEffect, useState } from 'react';
import {
  Database,
  Download,
  Globe,
  HardDrive,
  RefreshCw,
  Shield,
  Trash2,
} from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../../api';
import type { AssetStatusItem, LogLevel, RuntimeConfigResponse } from '../../types';
import { formatBytes } from '../../lib/format';
import {
  Badge,
  Button,
  ConfirmAction,
  Panel,
  PanelHeader,
  SegmentedSwitch,
} from '../../components/ui';

export interface AssetsCardProps {
  runtime: RuntimeConfigResponse | null;
  onRuntimeChanged: () => void;
}

const LOG_LEVEL_OPTIONS: Array<{ value: LogLevel; label: string }> = [
  { value: 'debug', label: '详细' },
  { value: 'info', label: '常规' },
  { value: 'warn', label: '警告' },
  { value: 'error', label: '仅错误' },
];

const LOG_LEVEL_LABELS: Record<LogLevel, string> = {
  debug: '详细',
  info: '常规',
  warn: '警告',
  error: '仅错误',
};

export function AssetsCard({ runtime, onRuntimeChanged }: AssetsCardProps) {
  const [assets, setAssets] = useState<AssetStatusItem[]>([]);
  const [assetsDir, setAssetsDir] = useState('');
  const [assetsSyncing, setAssetsSyncing] = useState(false);
  const [exportingDiag, setExportingDiag] = useState(false);

  const [logLevel, setLogLevel] = useState<LogLevel>('info');
  const [syncMihomo, setSyncMihomo] = useState(false);
  const [savingLevel, setSavingLevel] = useState(false);

  const [cleanupOpen, setCleanupOpen] = useState(false);
  const [cleanupPending, setCleanupPending] = useState(false);
  const [cleanupError, setCleanupError] = useState<string | null>(null);

  useEffect(() => {
    if (runtime?.log_level) {
      setLogLevel(runtime.log_level);
    }
  }, [runtime?.log_level]);

  const loadAssets = useCallback(async () => {
    try {
      const res = await api.assetsStatus();
      setAssets(res.assets ?? []);
      setAssetsDir(res.dir || res.core_dir || '');
    } catch {
      // ignore when offline
    }
  }, []);

  useEffect(() => {
    void loadAssets();
  }, [loadAssets]);

  const handleSyncAssets = async () => {
    setAssetsSyncing(true);
    try {
      const res = await api.syncAssets();
      setAssets(res.assets ?? []);
      toast.success('Geo 规则资产已同步更新');
    } catch (err) {
      toast.error(`同步 Geo 资产失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setAssetsSyncing(false);
    }
  };

  const handleExportDiag = async () => {
    setExportingDiag(true);
    try {
      const { blob, filename } = await api.exportDiagBundle();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      toast.success(`已导出脱敏诊断包：${filename}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err), { duration: Infinity });
    } finally {
      setExportingDiag(false);
    }
  };

  const handleLogLevelChange = async (next: LogLevel) => {
    const prev = logLevel;
    setLogLevel(next);
    setSavingLevel(true);
    try {
      const res = await api.setLogLevel({ level: next, sync_mihomo: syncMihomo });
      setLogLevel(res.level);
      toast.success(`日志级别已更新为「${LOG_LEVEL_LABELS[res.level] ?? res.level}」`);
    } catch (err) {
      setLogLevel(prev);
      toast.error(`修改日志级别失败：${err instanceof Error ? err.message : String(err)}`, {
        duration: Infinity,
      });
    } finally {
      setSavingLevel(false);
    }
  };

  const handleCleanup = async () => {
    setCleanupPending(true);
    setCleanupError(null);
    try {
      const res = await api.cleanupSystem();
      const totalDeleted = typeof res.total_deleted === 'number' ? res.total_deleted : 0;
      toast.success(`已完成过期数据清理（删除 ${totalDeleted} 条记录）`);
      setCleanupOpen(false);
      onRuntimeChanged();
    } catch (err) {
      setCleanupError(err instanceof Error ? err.message : String(err));
    } finally {
      setCleanupPending(false);
    }
  };

  return (
    <div id="assets" className="space-y-4 scroll-mt-16">
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-stretch">
        <Panel padding="md" className="gap-3">
          <PanelHeader
            icon={<Globe className="h-4 w-4" />}
            title="Geo 规则资产"
            subtitle={assetsDir ? `目录：${assetsDir}` : '用于域名/IP 分流识别'}
            actions={
              <Button
                variant="secondary"
                size="xs"
                loading={assetsSyncing}
                onClick={() => void handleSyncAssets()}
                className="h-7 px-2.5 text-xs"
              >
                <RefreshCw className="h-3 w-3" />
                同步更新
              </Button>
            }
          />

          <ul className="divide-y divide-line-subtle border-t border-line-subtle text-xs flex-1">
            {assets.length === 0 ? (
              <li className="py-4 text-center text-xs text-text-faint">
                暂未读取到资产状态
              </li>
            ) : (
              assets.map((a) => {
                const present = Boolean(a.exists ?? a.installed);
                return (
                  <li key={a.name} className="flex items-center justify-between gap-2 py-2.5">
                    <div className="flex items-center gap-2 min-w-0">
                      <HardDrive className="h-3.5 w-3.5 text-text-3 shrink-0" />
                      <span className="font-mono text-text cjk-truncate">{a.name}</span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      {typeof a.size_bytes === 'number' && a.size_bytes > 0 && (
                        <span className="font-mono text-xs text-text-3 tabular-nums">
                          {formatBytes(a.size_bytes)}
                        </span>
                      )}
                      <Badge tone={present ? 'ok' : 'warn'} size="xs">
                        {present ? '已就绪' : '待下载'}
                      </Badge>
                    </div>
                  </li>
                );
              })
            )}
          </ul>
        </Panel>

        <Panel padding="md" className="gap-3">
          <PanelHeader
            icon={<Shield className="h-4 w-4" />}
            title="脱敏诊断包"
            subtitle="仅打包白名单健康摘要与脱敏日志"
          />
          <p className="text-xs text-text-3 leading-relaxed border-t border-line-subtle pt-3 max-w-[68ch]">
            导出的压缩包会自动剔除订阅链接、令牌、原始配置与凭据，可放心用于反馈排障。
          </p>
          <div className="mt-auto flex flex-wrap items-center gap-2 pt-2">
            <Button
              variant="primary"
              size="sm"
              loading={exportingDiag}
              onClick={() => void handleExportDiag()}
            >
              <Download className="h-3.5 w-3.5" />
              导出脱敏诊断包
            </Button>
          </div>
        </Panel>
      </div>

      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Database className="h-4 w-4" />}
          title="日志与本地历史数据"
          actions={
            <Button
              variant="secondary"
              size="xs"
              onClick={() => {
                setCleanupError(null);
                setCleanupOpen(true);
              }}
              className="h-7 px-2.5 text-xs border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
            >
              <Trash2 className="h-3 w-3" />
              清理过期数据
            </Button>
          }
        />

        <div className="space-y-2.5 py-2 border-t border-line-subtle">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-sm font-medium text-text">日志输出级别</div>
              <p className="text-xs text-text-3 max-w-[68ch]">仅持久化警告和错误级别至本地历史数据。</p>
            </div>
            <SegmentedSwitch<LogLevel>
              value={logLevel}
              disabled={savingLevel}
              onChange={(lv) => void handleLogLevelChange(lv)}
              ariaLabel="日志级别"
              options={LOG_LEVEL_OPTIONS}
            />
          </div>

          <label className="inline-flex items-center gap-2 text-xs text-text-2 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={syncMihomo}
              onChange={(e) => setSyncMihomo(e.target.checked)}
              className="h-4 w-4 rounded border-line bg-sunken accent-accent cursor-pointer"
            />
            <span>同步修改 Mihomo 内存级别（仅当前运行时生效）</span>
          </label>
        </div>

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">本地历史数据占用</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {typeof runtime?.db_size_bytes === 'number'
                ? formatBytes(runtime.db_size_bytes)
                : '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-micro text-text-3">保留策略（天）</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {runtime?.retention
                ? `会话 ${runtime.retention.sessions_days} · 探活 ${runtime.retention.health_days} · 日志 ${runtime.retention.logs_days} · 审计 ${runtime.retention.audit_days}`
                : '—'}
            </dd>
          </div>
        </dl>
      </Panel>

      <ConfirmAction
        open={cleanupOpen}
        onOpenChange={setCleanupOpen}
        title="清理过期历史数据"
        tone="warn"
        pending={cleanupPending}
        error={cleanupError}
        confirmLabel="确认清理"
        description="将按当前保留策略清理本地历史数据中的过期记录。"
        impact="清理操作不可逆，当前活跃连接不受影响。"
        onConfirm={handleCleanup}
      />
    </div>
  );
}
