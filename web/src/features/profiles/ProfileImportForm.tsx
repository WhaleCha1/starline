import { useState } from 'react';
import { ArrowRight, FileText, FolderInput, Link2, LockKeyhole, Upload } from 'lucide-react';
import { ApiError, api, extractPortInUse } from '../../api';
import { useI18n } from '../../i18n';
import type { MigrationSelection, ProfileItem } from '../../types';
import { cn } from '../../lib/format';
import { Button } from '../../components/ui';
import { MigrationPicker } from './MigrationPicker';
import { activationConfirmed } from './onboarding';

type Source = 'remote' | 'local' | 'migration';

interface Props {
  wizard?: boolean;
  activate: boolean;
  pending: boolean;
  setPending: (pending: boolean) => void;
  onCancel: () => void;
  onImported: (profile: ProfileItem, warnings: string[], conflict?: number, portable?: boolean, linked?: boolean) => void;
}

export function ProfileImportForm({ wizard, activate, pending, setPending, onCancel, onImported }: Props) {
  const { t, locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const [source, setSource] = useState<Source>('remote');
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [interval, setInterval] = useState('');
  const [file, setFile] = useState<File>();
  const [yaml, setYaml] = useState('');
  const [paste, setPaste] = useState(false);
  const [selection, setSelection] = useState<MigrationSelection | null>(null);
  const [previewRevision, setPreviewRevision] = useState(0);
  const [error, setError] = useState('');
  const sources = [
    { mode: 'remote', icon: Link2, label: t('wizard.mode.remote') },
    { mode: 'local', icon: FileText, label: l('本地文件', 'Local file') },
    { mode: 'migration', icon: FolderInput, label: l('迁移配置', 'Migrate profiles') },
  ] as const;

  async function finishImport(created: ProfileItem, warnings: string[], portable?: boolean, linked?: boolean) {
    const activationWarning = l(
      '配置已保存，但未确认激活。请在订阅页检查并重试，无需重新导入。',
      'Profile saved. Check and retry activation on the Profiles page without importing again.',
    );
    let conflict: number | undefined;
    if (activate && !linked) {
      try {
        const result = await api.activateProfile(created.id);
        warnings.push(...(result.warnings ?? []));
        if (!activationConfirmed(created.id, result)) {
          warnings.unshift(activationWarning);
          const reason = result.reload_error || result.error;
          if (reason) warnings.push(reason);
        }
      } catch (err) {
        warnings.unshift(activationWarning);
        conflict = extractPortInUse(err) ?? undefined;
        warnings.push(conflict
          ? l(`端口 ${conflict} 已占用，请更换端口或退出占用它的应用。`, `Port ${conflict} is busy. Choose a different port or close the other app.`)
          : err instanceof Error ? err.message : String(err));
      }
    }
    onImported(created, [...new Set(warnings)], conflict, portable, linked);
  }

  async function submit() {
    if (pending) return;
    setError('');
    setPending(true);
    try {
      if (source === 'migration') {
        if (!selection) return;
        // Activate by saved ID so migration and direct import get the same reload and conflict checks.
        const result = await api.importMigration({
          ...selection,
          name: selection.link_profile_id ? undefined : name.trim() || undefined,
          activate: false,
        });
        const warnings = [...(result.warnings ?? [])];
        if (result.reload_error) warnings.push(result.reload_error);
        await finishImport(result.profile, warnings, result.portable, Boolean(selection.link_profile_id));
        return;
      }

      const remote = source === 'remote';
      if (remote && !/^https?:\/\//i.test(url.trim())) {
        setError(l('请输入以 http:// 或 https:// 开头的订阅链接。', 'Enter an HTTP or HTTPS subscription URL.'));
        return;
      }
      if (!remote && !paste && file && file.size > 10 * 1024 * 1024) {
        setError(l('请选择不超过 10 MiB 的配置文件。', 'Choose a profile no larger than 10 MiB.'));
        return;
      }
      const content = remote ? undefined : paste ? yaml : await file?.text();
      if (!remote && !content?.trim()) {
        setError(l('请选择非空的 YAML 文件或粘贴配置内容。', 'Choose a non-empty YAML file or paste a configuration.'));
        return;
      }
      const fallback = remote ? l('我的订阅', 'My subscription')
        : (!paste && file?.name.replace(/\.ya?ml$/i, '')) || l('本地配置', 'Local profile');
      const created = await api.createProfile({
        name: name.trim() || fallback,
        kind: source,
        url: remote ? url.trim() : undefined,
        content_yaml: content,
        fetch_now: remote,
        update_interval_min: remote && interval ? Number(interval) : undefined,
      });
      const warnings = [...(created.warnings ?? [])];
      if (remote && created.has_content === false) {
        onImported(created, [l('已保存订阅链接，但未能获取配置。请在订阅页检查链接并重试更新。', 'Link saved, but the download failed. Check the link and retry the update on the Profiles page.')]);
        return;
      }
      await finishImport(created, warnings);
    } catch (err) {
      if (source === 'migration' && err instanceof ApiError && err.status === 409) {
        setSelection(null);
        setPreviewRevision(revision => revision + 1);
        setError(err.code === 'duplicate_subscription'
          ? l('此订阅已存在，请在订阅页更新原配置。', 'This subscription is already saved. Refresh it on the Profiles page.')
          : l('来源已变化，请重新查看并选择配置。', 'The source changed. Preview it again and choose a profile.'));
      } else if (source === 'migration' && err instanceof ApiError && err.status === 423) {
        setError(l('请完全退出星轨便携版后再试。', 'Exit Starline Portable and try again.'));
      } else if (source === 'migration' && err instanceof ApiError && err.status === 422) {
        setError(l('无法读取这份配置。请使用原 Windows 账户，并确认配置在便携版中可用。', 'Use the original Windows account and verify this profile in Starline Portable.'));
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setPending(false);
    }
  }

  return (
    <form noValidate onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <fieldset disabled={pending} className="min-w-0 space-y-5">
        <div className="flex flex-wrap gap-x-5 gap-y-2 border-b border-line" role="group" aria-label={t('profiles.addDialog.kind')}>
          {sources.map(({ mode, icon: Icon, label }) => (
            <button type="button" key={mode} aria-pressed={source === mode}
              onClick={() => {
                if (mode === source) return;
                setSelection(null);
                setError('');
                setSource(mode);
              }}
              className={cn('-mb-px flex min-h-10 cursor-pointer items-center gap-2 border-b-2 pb-2 text-sm font-medium',
                mode === 'migration' && 'sm:ml-auto',
                source === mode ? 'border-accent text-accent' : 'border-transparent text-text-2 hover:text-text')}>
              <Icon className="h-4 w-4 shrink-0" />{label}
            </button>
          ))}
        </div>
        {source === 'remote' && (
          <div className="space-y-4">
            <label className="block">
              <span className="sr-only">{t('profiles.addDialog.url')}</span>
              <input type="url" autoComplete="off" spellCheck={false} value={url}
                onChange={(e) => { setUrl(e.target.value); setError(''); }}
                placeholder={l('在此粘贴订阅链接', 'Paste your subscription URL')}
                className="h-11 w-full rounded-lg border border-line-strong bg-sunken px-3.5 text-base text-text placeholder:text-text-3 hover:border-accent-border" />
              <span className="flex items-center gap-1.5 pt-2 text-xs text-text-3">
                <LockKeyhole className="h-3.5 w-3.5" />
                {l('链接在本机加密保存，可自动更新', 'Encrypted on this device. Supports automatic updates.')}
              </span>
            </label>
            {!wizard && (
              <label className="flex flex-wrap items-center justify-between gap-2 text-sm text-text-2">
                {l('自动更新频率', 'Auto-update interval')}
                <select className="h-9 rounded-lg border border-line bg-sunken px-3" value={interval} onChange={(e) => setInterval(e.target.value)}>
                  <option value="">{l('使用当前默认值', 'Current default')}</option>
                  {[6, 12, 24].map(h => <option key={h} value={h * 60}>{h}h</option>)}
                  <option value="0">{l('手动', 'Manual')}</option>
                </select>
              </label>
            )}
          </div>
        )}
        {source === 'local' && (
          <div className="space-y-3">
            {paste ? (
              <textarea rows={5} value={yaml} spellCheck={false} aria-label={t('profiles.addDialog.yaml')}
                placeholder={t('profiles.addDialog.yaml')} onChange={(e) => { setYaml(e.target.value); setError(''); }}
                className="w-full rounded-lg border border-line bg-sunken p-3 font-mono text-sm" />
            ) : file ? (
              <div className="flex items-center gap-3 rounded-lg border border-line bg-sunken px-3 py-2">
                <FileText className="h-4 w-4 shrink-0 text-accent" />
                <span className="min-w-0 flex-1 truncate text-sm" title={file.name}>{file.name}</span>
                <Button variant="ghost" onClick={() => { setFile(undefined); setError(''); }}>{l('移除', 'Remove')}</Button>
              </div>
            ) : (
              <label className="relative flex cursor-pointer flex-col items-center gap-2 rounded-xl border border-dashed border-line-strong bg-sunken p-5 text-sm hover:border-accent focus-within:border-accent">
                <Upload className="h-5 w-5 text-accent" />
                {l('选择 YAML 配置文件', 'Choose a YAML file')}
                <input className="absolute inset-0 h-full w-full cursor-pointer opacity-0" type="file" accept=".yaml,.yml"
                  onChange={(e) => { setFile(e.target.files?.[0]); setError(''); }} />
              </label>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-text-3">
              <span>{l('支持 Mihomo 兼容配置，保存为本地副本。', 'Use a Mihomo-compatible profile. Saved as a local copy.')}</span>
              <Button size="xs" variant="ghost" onClick={() => { setPaste(!paste); setError(''); }}>
                {paste ? l('选择文件', 'Choose file') : l('粘贴 YAML', 'Paste YAML')}
              </Button>
            </div>
          </div>
        )}
        {source === 'migration' && <MigrationPicker key={previewRevision} allowLink={!wizard && !activate} value={selection} onChange={choice => { setSelection(choice); setError(''); }} />}
        {(source !== 'migration' || (selection && !selection.link_profile_id)) && (
          <label className="block space-y-2">
            <span className="text-sm font-medium text-text-2">
              {l('配置名称', 'Profile name')}
              <span className="ml-2 text-xs font-normal text-text-3">{l('可选', 'Optional')}</span>
            </span>
            <input type="text" value={name} onChange={(e) => setName(e.target.value)}
              placeholder={source === 'remote' ? t('profiles.addDialog.namePlaceholder') : l('留空则自动命名', 'Use the default name')}
              className="h-10 w-full rounded-lg border border-line bg-sunken px-3.5 text-base text-text placeholder:text-text-3 hover:border-line-strong" />
          </label>
        )}
        {error && <p role="alert" className="break-words rounded-lg bg-err-soft px-3 py-2 text-sm text-err">{error}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Button variant="ghost" onClick={onCancel}>{wizard ? t('wizard.skip') : t('common.cancel')}</Button>
          <Button variant="solid" type="submit" size="md" className="h-10 rounded-lg px-5 text-sm" loading={pending}
            disabled={source === 'migration' && !selection}>
            {selection?.link_profile_id ? l('关联已有配置', 'Link existing profile') : wizard ? t('wizard.next') : activate ? l('导入并启用', 'Import & activate') : l('导入配置', 'Import profile')}
            {wizard && <ArrowRight className="h-4 w-4" />}
          </Button>
        </div>
      </fieldset>
    </form>
  );
}
