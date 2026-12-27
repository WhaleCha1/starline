import { useState } from 'react';
import { RotateCcw } from 'lucide-react';
import { toast } from 'sonner';
import { api } from '../api';
import { useI18n } from '../i18n';
import { Button, ConfirmAction } from './ui';

export function NetworkRecovery({ disabled, onRefresh }: { disabled: boolean; onRefresh: () => void }) {
  const { locale } = useI18n();
  const l = (zh: string, en: string) => locale === 'en-US' ? en : zh;
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);

  async function release() {
    setPending(true);
    try {
      const result = await api.recoverNetwork();
      const proxy = {
        restored: l('已还原系统代理', 'System proxy restored'),
        unchanged: l('系统代理未改动', 'System proxy unchanged'),
        failed: l('无法确认系统代理已还原', 'Could not verify system proxy restoration'),
      }[result.system_proxy];
      const tun = {
        disabled: l('已关闭星轨 TUN', 'Starline TUN disabled'),
        already_off: l('星轨 TUN 已关闭', 'Starline TUN already off'),
        not_managed: l('当前实例未管理 TUN', 'TUN not managed by this instance'),
        failed: l('无法确认 TUN 已关闭，请检查增强服务', 'Could not verify TUN is off. Check the service'),
      }[result.tun];
      const message = [proxy, tun].join(' · ');
      if (result.ok) toast.success(message);
      else toast.error(message, { duration: 10000 });
    } catch {
      toast.error(l('未收到恢复结果，请检查星轨服务和系统代理状态。', 'No recovery result. Check the service and system proxy.'), { duration: 10000 });
    } finally {
      setPending(false);
      setOpen(false);
      onRefresh();
    }
  }

  return (
    <>
      <Button variant="ghost" size="sm" className="h-7 px-2 text-xs text-text-2" disabled={disabled || pending} onClick={() => setOpen(true)}>
        <RotateCcw className="h-3.5 w-3.5" />
        {l('退出接管', 'Release network')}
      </Button>
      <ConfirmAction
        open={open}
        onOpenChange={setOpen}
        title={l('退出星轨的网络接管？', 'Release Starline network control?')}
        description={l('关闭星轨管理的 TUN，并还原接管前的系统代理。其他应用后来设置的代理会保留。',
          'Disable Starline TUN and restore the previous system proxy. Proxy changes made by other apps are kept.')}
        impact={l('部分连接可能中断或改为直连。内核继续运行，启动设置保持不变。',
          'Some connections may drop or go direct. The kernel keeps running and startup preferences stay unchanged.')}
        tone="warn"
        confirmLabel={l('确认退出接管', 'Release control')}
        pending={pending}
        onConfirm={release}
      />
    </>
  );
}
