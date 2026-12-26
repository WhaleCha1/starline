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
import { useI18n } from '../../i18n';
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

export function AssetsCard({ runtime, onRuntimeChanged }: AssetsCardProps) {
  const { t, locale } = useI18n();
  const isEn = locale === 'en-US';
  const tr = (zh: string, en: string) => (isEn ? en : zh);

  const logLevelOptions: Array<{ value: LogLevel; label: string }> = [
    { value: 'debug', label: tr('详细', 'Debug') },
    { value: 'info', label: tr('常规', 'Info') },
    { value: 'warn', label: tr('警告', 'Warn') },
    { value: 'error', label: tr('仅错误', 'Error') },
  ];

  const logLevelLabels: Record<LogLevel, string> = {
    debug: tr('详细', 'Debug'),
    info: tr('常规', 'Info'),
    warn: tr('警告', 'Warn'),
    error: tr('仅错误', 'Error'),
  };

  const [assets, setAssets] = useState<AssetStatusItem[]>([]);
  const [assetsDir, setAssetsDir] = useState('');
  const [assetsError, setAssetsError] = useState<string | null>(null);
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
      setAssetsError(null);
    } catch (err) {
      setAssetsError(err instanceof Error ? err.message : String(err));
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
      toast.success(tr('Geo 规则资产已同步更新', 'Geo rule assets synced'));
    } catch (err) {
      toast.error(
        tr(
          `同步 Geo 资产失败：${err instanceof Error ? err.message : String(err)}`,
          `Failed to sync Geo assets: ${err instanceof Error ? err.message : String(err)}`,
        ),
        { duration: 8000 },
      );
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
      toast.success(
        tr(`已导出脱敏诊断包：${filename}`, `Exported redacted diagnostics: ${filename}`),
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err), { duration: 8000 });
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
      toast.success(
        tr(
          `日志级别已更新为「${logLevelLabels[res.level] ?? res.level}」`,
          `Log level updated to ${logLevelLabels[res.level] ?? res.level}`,
        ),
      );
    } catch (err) {
      setLogLevel(prev);
      toast.error(
        tr(
          `修改日志级别失败：${err instanceof Error ? err.message : String(err)}`,
          `Failed to update log level: ${err instanceof Error ? err.message : String(err)}`,
        ),
        { duration: 8000 },
      );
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
      toast.success(
        tr(
          `已完成过期数据清理（删除 ${totalDeleted} 条记录）`,
          `Cleaned up ${totalDeleted} expired records`,
        ),
      );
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
            title={tr('Geo 规则资产', 'Geo rule assets')}
            subtitle={assetsDir ? tr(`目录：${assetsDir}`, `Dir: ${assetsDir}`) : tr('用于域名/IP 分流识别', 'Domain & IP geo databases')}
            actions={
              <Button
                variant="secondary"
                size="sm"
                loading={assetsSyncing}
                onClick={() => void handleSyncAssets()}
              >
                <RefreshCw className="h-3.5 w-3.5" />
                {t('settings.assets.sync')}
              </Button>
            }
          />

          {assetsError ? (
            <div className="flex flex-col items-center justify-center gap-2 border-t border-line-subtle py-5 text-center text-xs text-err">
              <span role="alert" className="break-all">
                {tr(`读取资产状态失败：${assetsError}`, `Failed to load assets: ${assetsError}`)}
              </span>
              <Button variant="secondary" size="xs" onClick={() => void loadAssets()}>
                {t('common.retry')}
              </Button>
            </div>
          ) : (
            <ul className="divide-y divide-line-subtle border-t border-line-subtle text-xs flex-1">
              {assets.length === 0 ? (
                <li className="py-4 text-center text-xs text-text-faint">
                  {tr('暂未读取到资产状态', 'No asset status available')}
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
                          {present ? tr('已就绪', 'Ready') : tr('待下载', 'Missing')}
                        </Badge>
                      </div>
                    </li>
                  );
                })
              )}
            </ul>
          )}
        </Panel>

        <Panel padding="md" className="gap-3">
          <PanelHeader
            icon={<Shield className="h-4 w-4" />}
            title={t('settings.assets.exportDiag')}
            subtitle={tr('仅打包白名单健康摘要与脱敏日志', 'Allow-listed health summaries and redacted logs only')}
          />
          <p className="text-xs text-text-3 leading-relaxed border-t border-line-subtle pt-3 max-w-[68ch]">
            {tr(
              '导出的压缩包会自动剔除订阅链接、令牌、原始配置与凭据，可放心用于反馈排障。',
              'Subscription URLs, tokens, raw configs, and credentials are stripped automatically before export.',
            )}
          </p>
          <div className="mt-auto flex flex-wrap items-center gap-2 pt-2">
            <Button
              variant="primary"
              size="sm"
              loading={exportingDiag}
              onClick={() => void handleExportDiag()}
            >
              <Download className="h-3.5 w-3.5" />
              {t('settings.assets.exportDiag')}
            </Button>
          </div>
        </Panel>
      </div>

      <Panel padding="md" className="h-auto space-y-4">
        <PanelHeader
          icon={<Database className="h-4 w-4" />}
          title={t('settings.assets.title')}
          subtitle={t('settings.assets.subtitle')}
          actions={
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setCleanupError(null);
                setCleanupOpen(true);
              }}
              className="border-warn-border bg-warn-soft/70 text-warn hover:border-warn hover:bg-warn-soft hover:text-warn"
            >
              <Trash2 className="h-3.5 w-3.5" />
              {t('settings.assets.cleanup')}
            </Button>
          }
        />

        <div className="space-y-2.5 py-2 border-t border-line-subtle">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="space-y-0.5 min-w-0 flex-1">
              <div className="text-sm font-medium text-text">
                {tr('日志输出级别', 'Log output level')}
              </div>
              <p className="text-xs text-text-3 max-w-[68ch]">
                {tr(
                  '仅持久化警告和错误级别至本地历史数据。',
                  'Only warn and error levels are persisted to local history.',
                )}
              </p>
            </div>
            <SegmentedSwitch<LogLevel>
              value={logLevel}
              disabled={savingLevel}
              onChange={(lv) => void handleLogLevelChange(lv)}
              ariaLabel={tr('日志级别', 'Log level')}
              options={logLevelOptions}
            />
          </div>

          <label className="inline-flex items-center gap-2 text-xs text-text-2 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={syncMihomo}
              onChange={(e) => setSyncMihomo(e.target.checked)}
              className="h-4 w-4 rounded border-line bg-sunken accent-accent cursor-pointer"
            />
            <span>
              {tr(
                '同步修改 Mihomo 内存级别（仅当前运行时生效）',
                'Sync Mihomo runtime log level (current session only)',
              )}
            </span>
          </label>
        </div>

        <dl className="grid grid-cols-1 sm:grid-cols-2 gap-3 border-t border-line-subtle pt-3 text-xs">
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-xs text-text-3">{tr('本地历史数据占用', 'Local history size')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {typeof runtime?.db_size_bytes === 'number'
                ? formatBytes(runtime.db_size_bytes)
                : '—'}
            </dd>
          </div>
          <div className="rounded-lg bg-sunken px-3 py-2.5">
            <dt className="text-xs text-text-3">{tr('保留策略（天）', 'Retention (days)')}</dt>
            <dd className="mt-0.5 font-mono text-text tabular-nums">
              {runtime?.retention
                ? isEn
                  ? `Sessions ${runtime.retention.sessions_days} · Health ${runtime.retention.health_days} · Logs ${runtime.retention.logs_days} · Audit ${runtime.retention.audit_days}`
                  : `会话 ${runtime.retention.sessions_days} · 探活 ${runtime.retention.health_days} · 日志 ${runtime.retention.logs_days} · 审计 ${runtime.retention.audit_days}`
                : '—'}
            </dd>
          </div>
        </dl>
      </Panel>

      <ConfirmAction
        open={cleanupOpen}
        onOpenChange={setCleanupOpen}
        title={t('settings.assets.cleanup')}
        tone="warn"
        pending={cleanupPending}
        error={cleanupError}
        confirmLabel={t('common.confirm')}
        cancelLabel={t('common.cancel')}
        description={tr(
          '将按当前保留策略清理本地历史数据中的过期记录。',
          'Removes expired records from local history according to the retention policy.',
        )}
        impact={tr(
          '清理操作不可逆，当前活跃连接不受影响。',
          'This cannot be undone. Active connections are not affected.',
        )}
        onConfirm={handleCleanup}
      />
    </div>
  );
}
