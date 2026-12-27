import { useEffect, useRef, useState } from 'react';
import { ArrowLeft, FolderSearch, Loader2 } from 'lucide-react';
import { ApiError, api } from '../../api';
import { useI18n } from '../../i18n';
import type { MigrationPreview, MigrationSelection, MigrationSource } from '../../types';
import { Button } from '../../components/ui';

interface Props {
  value: MigrationSelection | null;
  onChange: (value: MigrationSelection | null) => void;
}

export function MigrationPicker({ value, onChange }: Props) {
  const { locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const [sources, setSources] = useState<MigrationSource[]>();
  const [path, setPath] = useState('');
  const [source, setSource] = useState<MigrationSource>();
  const [preview, setPreview] = useState<MigrationPreview>();
  const [error, setError] = useState('');
  const request = useRef<AbortController | null>(null);

  // Only mounted after an explicit migration request. Never read a candidate
  // directory's profiles until the user picks it.
  useEffect(() => {
    const ctrl = new AbortController();
    api.migrationSources(ctrl.signal).then(
      ({ candidates }) => { if (!ctrl.signal.aborted) setSources(candidates ?? []); },
      () => {
        if (ctrl.signal.aborted) return;
        setSources([]);
        setError(l('无法检测应用，可手动填写目录。', 'Detection failed. Enter a folder manually.'));
      },
    );
    return () => {
      ctrl.abort();
      request.current?.abort();
    };
  }, []);

  function reset() {
    request.current?.abort();
    setPreview(undefined);
    setSource(undefined);
    setError('');
    onChange(null);
  }

  async function inspect(candidate: MigrationSource) {
    reset();
    const ctrl = new AbortController();
    request.current = ctrl;
    setSource(candidate);
    try {
      const result = await api.previewMigration(candidate.path, ctrl.signal);
      if (ctrl.signal.aborted) return;
      setPreview(result);
      if (result.profiles.length === 1) {
        onChange({ path: candidate.path, selection: result.profiles[0].selection });
      }
    } catch (err) {
      if (ctrl.signal.aborted) return;
      setSource(undefined);
      setError(err instanceof ApiError && err.status === 423
        ? l('请完全退出星轨便携版后再试。', 'Exit Starline Portable and try again.')
        : l('无法读取配置。请选择便携版根目录或兼容的 YAML 文件。', 'Select the Starline Portable folder or a compatible YAML file.'));
    }
  }

  return (
    <div className="space-y-3 text-sm">
      <p className="leading-relaxed text-text-2">
        {preview?.portable
          ? l('保留订阅、配置覆写和专属分流。全局规则、系统代理和 TUN 设置保持不变。',
            'Keeps subscriptions, overrides and profile routes. Global rules, system proxy and TUN settings stay unchanged.')
          : source
            ? l('只复制一份本地配置。需要自动更新时，请使用订阅链接。',
              'Copies a local snapshot. Use a subscription URL for automatic updates.')
            : l('从星轨便携版或其他应用复制一份配置，原文件保持不变。请先退出便携版。',
              'Copy a profile from Starline Portable or another app. Exit Portable first. Original files stay unchanged.')}
      </p>
      {source ? (
        <>
          <Button variant="ghost" className="max-w-full px-0" onClick={reset}>
            <ArrowLeft className="h-4 w-4" />
            {l('更换来源', 'Change source')}
          </Button>
          <div className="truncate font-medium" title={source.path}>{source.label}</div>
          {!preview ? <Loader2 className="h-4 w-4 animate-spin" aria-label={l('读取中', 'Reading')} /> :
            preview.profiles.length === 0 ? (
              <p role="status">{l('未找到兼容的配置，可改用订阅链接或本地文件。', 'No compatible profiles. Try a subscription URL or local file.')}</p>
            ) : (
              <fieldset className="min-w-0 space-y-2">
                <legend className="text-xs text-text-2">{l('选择要复制的配置', 'Choose a profile to copy')}</legend>
                <div className="max-h-44 divide-y divide-line overflow-auto rounded-lg border border-line bg-sunken">
                  {preview.profiles.map((item) => (
                    <label key={item.selection} className="flex cursor-pointer items-center gap-3 px-3 py-3 hover:bg-hover focus-within:bg-selected">
                      <input type="radio" name="migration-selection" className="accent-accent"
                        checked={value?.selection === item.selection}
                        onChange={() => onChange({ path: source.path, selection: item.selection })} />
                      <span className="min-w-0 flex-1 break-words">
                        {item.name}
                        {preview.portable && (
                          <span className="mt-1 block text-xs text-text-3">
                            {[
                              item.subscription ? l('订阅', 'Subscription') : l('本地配置', 'Local profile'),
                              item.has_override && l('包含覆写', 'Overrides'),
                              !!item.route_count && l(`${item.route_count} 条分流`, `${item.route_count} routes`),
                            ].filter(Boolean).join(' · ')}
                          </span>
                        )}
                      </span>
                      {item.current && <span className="text-xs text-accent">{l('正在使用', 'Current')}</span>}
                    </label>
                  ))}
                </div>
                {preview.has_unsupported_scripts && (
                  <p className="text-xs text-warn">{l('检测到脚本，迁移时将跳过，不会执行。', 'Scripts were found and will be skipped, never executed.')}</p>
                )}
              </fieldset>
            )}
        </>
      ) : (
        <>
          {!sources ? <p role="status">{l('正在检查已支持的应用…', 'Checking supported apps…')}</p> :
            sources.length ? sources.map((candidate) => (
              <button key={candidate.path} type="button" onClick={() => void inspect(candidate)}
                className="flex w-full cursor-pointer items-center gap-3 rounded-lg border border-line bg-sunken p-3 text-left hover:border-accent-border">
                <FolderSearch className="h-5 w-5 shrink-0 text-accent" />
                <span className="min-w-0 flex-1">
                  <span className="block font-medium">{candidate.label}</span>
                  <span className="block truncate text-xs text-text-3" title={candidate.path}>{candidate.path}</span>
                </span>
                <span className="text-xs text-accent">{l('查看配置', 'View profiles')}</span>
              </button>
            )) : !error && (
              <p role="status" className="rounded-lg bg-sunken p-3 text-text-2">
                {l('未发现配置。可粘贴含 portable.flag 的星轨目录，或指定兼容的 YAML 文件。',
                  'Enter the Starline folder containing portable.flag or a compatible YAML file.')}
              </p>
            )}
          {sources && (
            <details open={!sources.length}>
              <summary className="cursor-pointer text-text-2">{l('手动填写便携版目录、配置目录或 YAML 路径', 'Enter a portable folder, profile folder or YAML path')}</summary>
              <div className="mt-2 flex gap-2">
                <input className="h-9 min-w-0 flex-1 rounded-lg border border-line bg-sunken px-3"
                  aria-label={l('配置路径', 'Profile path')} value={path} autoComplete="off"
                  onChange={(event) => { setError(''); setPath(event.target.value); }} />
                <Button variant="secondary" size="md" disabled={!path.trim()}
                  onClick={() => void inspect({ label: path.trim(), path: path.trim(), has_profiles_yaml: false })}>
                  {l('查看配置', 'View profiles')}
                </Button>
              </div>
            </details>
          )}
          {error && <p role="alert" className="text-err">{error}</p>}
        </>
      )}
    </div>
  );
}
