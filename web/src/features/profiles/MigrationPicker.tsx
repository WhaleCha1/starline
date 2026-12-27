import { useEffect, useRef, useState } from 'react';
import { ArrowLeft, FolderSearch, Loader2 } from 'lucide-react';
import { ApiError, api } from '../../api';
import { useI18n } from '../../i18n';
import type { MigrationPreview, MigrationSelection, MigrationSource } from '../../types';
import { Button } from '../../components/ui';

interface Props {
  allowLink: boolean;
  value: MigrationSelection | null;
  onChange: (value: MigrationSelection | null) => void;
}

export function MigrationPicker({ value, onChange, allowLink }: Props) {
  const { locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const [sources, setSources] = useState<MigrationSource[]>();
  const [path, setPath] = useState('');
  const [selectedKey, setSelectedKey] = useState('');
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
    setSelectedKey('');
    setSource(undefined);
    setError('');
    onChange(null);
  }

  const selected = preview?.profiles.find(item => item.selection === selectedKey);
  const schedule = selected?.update_interval_min;
  const choose = (path: string, result: MigrationPreview, item: MigrationPreview['profiles'][number], keep = true) => {
    setSelectedKey(item.selection);
    const subscription = !result.portable && item.subscription && keep;
    if (subscription && item.existing_subscription_id) {
      onChange(null);
      return;
    }
    onChange({
      path, selection: item.selection,
      subscription: subscription || undefined,
      link_profile_id: subscription && allowLink ? item.matching_profile_id : undefined,
    });
  };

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
        choose(candidate.path, result, result.profiles[0]);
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
            ? l('选择要迁移的配置。星轨会检查能否保留订阅，不会修改原应用。',
              'Choose a profile. Starline checks for a subscription without changing the original app.')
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
                <legend className="text-xs text-text-2">{l('来源配置', 'Source profile')}</legend>
                <div className="max-h-56 divide-y divide-line overflow-auto rounded-lg border border-line bg-sunken">
                  {preview.profiles.map((item) => (
                    <label key={item.selection} className="flex cursor-pointer items-center gap-3 px-3 py-3 hover:bg-hover focus-within:bg-selected">
                      <input type="radio" name="migration-selection" className="accent-accent"
                        checked={selectedKey === item.selection}
                        onChange={() => choose(source.path, preview, item)} />
                      <span className="min-w-0 flex-1 break-words">
                        {item.name}
                        {!preview.portable && (
                          <span className="mt-0.5 block text-xs text-text-3">
                            {item.existing_subscription_id ? l('订阅已存在', 'Already subscribed')
                              : item.matching_profile_id && allowLink ? l('匹配已有配置', 'Matches a saved profile')
                              : item.subscription ? l('远程订阅', 'Subscription') : l('本地快照', 'Local snapshot')}
                          </span>
                        )}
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
                {!preview.portable && selected && (
                  selected.subscription ? (
                    <div className="space-y-1.5 pt-1">
                      <label className="flex cursor-pointer items-center gap-2 font-medium">
                        <input type="checkbox" className="accent-accent" checked={value === null || !!value.subscription}
                          onChange={event => choose(source.path, preview, selected, event.target.checked)} />
                        {l('保留订阅链接', 'Keep subscription URL')}
                      </label>
                      <p className="text-xs leading-relaxed text-text-2">
                        {value === null
                          ? l('星轨已有此订阅，可直接更新原配置。取消勾选可另存本地快照。', 'This subscription is already saved. Refresh it or uncheck to save a snapshot.')
                          : !value.subscription
                            ? l('只保存当前内容，整份配置不会自动更新。', 'Save only the current content without subscription updates.')
                            : value.link_profile_id
                              ? l('内容与已有配置完全一致。只关联更新来源，保留现有分流，不切换或重载。', 'Exact match. Link the source to the existing profile without switching, reloading or changing routes.')
                              : l('先使用本地内容，订阅链接在本机加密保存。', 'Start with cached content. The subscription URL is encrypted locally.')}
                        {value?.subscription && (schedule
                          ? schedule % 60 === 0
                            ? l(` 每 ${schedule / 60} 小时检查更新，受全局开关控制。`, ` Checks every ${schedule / 60}h, subject to global settings.`)
                            : l(` 每 ${schedule} 分钟检查更新，受全局开关控制。`, ` Checks every ${schedule} min, subject to global settings.`)
                          : l(' 仅手动更新。', ' Manual updates only.'))}
                      </p>
                    </div>
                  ) : (
                    <p className="text-xs text-text-3">{l('未找到可靠的订阅链接，只保存本地快照。', 'No verified subscription source. Only a snapshot will be saved.')}</p>
                  )
                )}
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
