import { useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { ClipboardList, Copy } from 'lucide-react';
import { toast } from 'sonner';
import { Button } from '../../components/ui';
import { useI18n } from '../../i18n';
import type { DiagScope, HistogramBucket, TimeWindow } from '../../types';
import { copyTextToClipboard } from './connectionExport';

export function histogramCounts(buckets: HistogramBucket[]) {
  function sum(key: 'count' | 'anomaly_count' | 'suspected_timeout_count' | 'recycle_count') {
    let total = 0;
    for (const bucket of buckets) {
      const value = bucket[key];
      if (value === undefined && bucket.count === 0) continue;
      if (value === undefined || !Number.isSafeInteger(value) || value < 0 || value > bucket.count) return null;
      total += value;
    }
    return Number.isSafeInteger(total) ? total : null;
  }
  return { total: sum('count'), anomalies: sum('anomaly_count'), suspected: sum('suspected_timeout_count'), recycled: sum('recycle_count') };
}

interface DiagnosticSummaryProps {
  counts: ReturnType<typeof histogramCounts>;
  range: TimeWindow;
  scope: DiagScope;
  disabled: boolean;
}

export function DiagnosticSummary({ counts, range, scope, disabled }: DiagnosticSummaryProps) {
  const { locale, t } = useI18n();
  const en = locale === 'en-US';
  const [preview, setPreview] = useState('');
  const title = en ? 'Diagnostic summary' : '诊断摘要';

  // Snapshot the allowlisted fields once so polling cannot change what gets copied.
  function openPreview(open: boolean) {
    if (!open) return setPreview('');
    const windowLabel = ['1h', '6h', '24h', '7d'].includes(range) ? range : '—';
    const traffic = scope === 'proxy' ? (en ? 'Proxied' : '代理')
      : scope === 'direct' ? (en ? 'Direct' : '直连') : t('common.all');
    setPreview([
      `Starline · ${title}`,
      `${windowLabel} · ${traffic}`,
      `${en ? 'Closed connections' : '已结束连接'} · ${counts.total ?? '—'}`,
      `${en ? 'Abnormal drops' : '异常断连'} · ${counts.anomalies ?? '—'}`,
      `${t('diag.kpi.suspectedCount')} · ${counts.suspected ?? '—'}`,
      `${en ? 'Idle reclaims' : '空闲回收'} · ${counts.recycled ?? '—'}`,
    ].join('\n'));
  }

  async function copy() {
    if (await copyTextToClipboard(preview)) {
      toast.success(en ? 'Summary copied' : '已复制诊断摘要');
      setPreview('');
    } else {
      toast.error(en ? 'Select the preview and copy it manually.' : '复制失败，请选中预览内容手动复制。');
    }
  }

  return (
    <Dialog.Root open={Boolean(preview)} onOpenChange={openPreview}>
      <Dialog.Trigger asChild>
        <Button disabled={disabled || !counts.total}>
          <ClipboardList className="h-3.5 w-3.5" />
          {title}
        </Button>
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-modal starline-modal-backdrop" />
        <Dialog.Content className="fixed left-1/2 top-1/2 z-modal max-h-[calc(100dvh-24px)] w-[calc(100vw-24px)] max-w-md -translate-x-1/2 -translate-y-1/2 space-y-4 overflow-y-auto rounded-2xl border border-line-strong bg-raised p-6 text-text shadow-overlay focus:outline-none">
          <Dialog.Title className="text-heading font-semibold">{title}</Dialog.Title>
          <Dialog.Description className="text-xs leading-relaxed text-text-2">
            {en ? 'Only these totals will be copied. Nothing is sent automatically.'
              : '仅复制下方汇总数据，不含访问地址、进程或节点名称。不会自动发送。'}
          </Dialog.Description>
          <pre className="select-text whitespace-pre-wrap rounded-lg border border-line-subtle bg-sunken p-4 text-xs leading-6">{preview}</pre>
          <div className="flex justify-end gap-2">
            <Dialog.Close asChild><Button variant="ghost">{t('common.close')}</Button></Dialog.Close>
            <Button variant="solid" onClick={copy}>
              <Copy className="h-3.5 w-3.5" />
              {en ? 'Copy summary' : '复制摘要'}
            </Button>
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
