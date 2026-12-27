import * as Tooltip from '@radix-ui/react-tooltip';
import { HelpCircle } from 'lucide-react';
import { useI18n, type TranslationKey } from '../../i18n';
import { cn } from '../../lib/format';

export interface GlossaryTerm {
  id: string;
  term: string;
  summary: string;
  detail: string;
}

export const GLOSSARY: Record<
  'cliff_drop' | 'fixed_lock' | 'store_selected' | 'compatible' | 'over_60s_survival',
  GlossaryTerm
> = {
  cliff_drop: {
    id: 'cliff_drop',
    term: '连接关闭原因',
    summary: '空闲连接在检测窗口内关闭时，有关联客户端错误才记为异常中断。无报错时按窗口分别标为疑似超时或空闲回收，两者都不计入异常。',
    detail: '可在「设置 → 检测与阈值偏好」切换「标准（推荐）」或「长连接敏感」预设，或自定义断连窗口与报错关联时长。',
  },
  fixed_lock: {
    id: 'fixed_lock',
    term: '已手动固定（自动切换暂停）',
    summary: '在自动策略组（Fallback / URLTest）中手动指定节点后，系统会写入 fixed 标记并暂停自动切换与故障转移。',
    detail: '固定期间即使节点超时也不会自动切换；点击「解除锁定」即可恢复内核的自动测速与容灾。',
  },
  store_selected: {
    id: 'store_selected',
    term: 'store-selected',
    summary: 'Mihomo 将你在界面中手动选过的节点持久化到本地缓存，重启后继续沿用。',
    detail: '即使修改了配置文件里的第一顺位节点，重启后也可能沿用旧缓存；当运行态与配置首选不一致时界面会给出提示。',
  },
  compatible: {
    id: 'compatible',
    term: '兼容链路（COMPATIBLE）',
    summary: 'COMPATIBLE 是内核的兼容链路标记。仅凭此标记无法判断连接是否失效或流量是否重复。',
    detail: '只有内核明确标记的内部传输才单独统计。',
  },
  over_60s_survival: {
    id: 'over_60s_survival',
    term: '>60s 存活率',
    summary: '长连接在超过 60 秒窗口时仍保持存活、未遭遇异常中断的比例。',
    detail: '分母仅包含持续 ≥60s 或命中异常中断的会话，已排除大量 2s–10s 的普通短 HTTP 请求，避免样本失真误报 0%。',
  },
};

const GLOSSARY_SUMMARY_KEYS = new Map<string, TranslationKey>([
  [GLOSSARY.cliff_drop.summary, 'ui.glossary.cliff_drop.summary'],
  [GLOSSARY.fixed_lock.summary, 'ui.glossary.fixed_lock.summary'],
  [GLOSSARY.store_selected.summary, 'ui.glossary.store_selected.summary'],
  [GLOSSARY.compatible.summary, 'ui.glossary.compatible.summary'],
  [GLOSSARY.over_60s_survival.summary, 'ui.glossary.over_60s_survival.summary'],
]);

export interface HelpTipProps {
  text: string;
  label?: string;
  side?: 'top' | 'right' | 'bottom' | 'left';
  className?: string;
}

export function HelpTip({
  text,
  label,
  side = 'top',
  className,
}: HelpTipProps) {
  const { t } = useI18n();
  const resolvedLabel = label ?? t('ui.help.label');
  const summaryKey = GLOSSARY_SUMMARY_KEYS.get(text);
  const resolvedText = summaryKey ? t(summaryKey) : text;

  return (
    <Tooltip.Root delayDuration={120}>
      <Tooltip.Trigger asChild>
        <button
          type="button"
          aria-label={resolvedLabel}
          onClick={(e) => e.stopPropagation()}
          className={cn(
            'inline-flex min-h-6 min-w-6 shrink-0 items-center justify-center rounded-full text-text-faint hover:text-accent focus-visible:text-accent cursor-help transition-colors align-middle',
            className,
          )}
        >
          <HelpCircle className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      </Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content
          side={side}
          sideOffset={6}
          className="z-tooltip max-w-[260px] rounded-lg border border-line bg-overlay px-2.5 py-2 text-micro leading-relaxed text-text shadow-float"
        >
          {resolvedText}
          <Tooltip.Arrow className="fill-line" />
        </Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip.Root>
  );
}
