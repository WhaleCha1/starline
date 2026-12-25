import { clsx, type ClassValue } from 'clsx';
import { extendTailwindMerge } from 'tailwind-merge';
import type { CloseReason, DelayHealth } from '../types';

const twMerge = extendTailwindMerge({
  extend: {
    classGroups: {
      'font-size': [{ text: ['micro', 'title', 'kpi'] }],
    },
  },
});

export function formatDuration(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms < 0) return '—';
  const totalSec = ms / 1000;
  if (totalSec < 9.95) return `${totalSec.toFixed(1)}s`;
  const rounded = Math.round(totalSec);
  if (rounded < 60) return `${rounded}s`;
  const m = Math.floor(rounded / 60);
  const s = rounded % 60;
  if (m < 60) return s === 0 ? `${m}m` : `${m}m ${s}s`;
  const h = Math.floor(m / 60);
  const rm = m % 60;
  return rm === 0 ? `${h}h` : `${h}h ${rm}m`;
}

export function formatSeconds(s: number | undefined | null): string {
  if (s === undefined || s === null || Number.isNaN(s) || s < 0) return '—';
  return formatDuration(s * 1000);
}

export function formatBytes(bytes: number | undefined | null): string {
  if (bytes === undefined || bytes === null || Number.isNaN(bytes) || bytes < 0) return '—';
  if (bytes === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  // Carry over before displaying 4-digit values (e.g. 1015 MB -> 0.99 GB) while keeping binary 1024 base.
  while ((val >= 1000 || (idx > 0 && Math.round(val) >= 1000)) && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  const decimals = idx === 0 ? 0 : val >= 100 ? 0 : val >= 10 ? 1 : 2;
  return `${val.toFixed(decimals)} ${units[idx]}`;
}

export function formatDelay(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms <= 0) return '—';
  return `${Math.round(ms)} ms`;
}

export function formatMsOrMissing(ms: number | undefined | null): string {
  if (ms === undefined || ms === null || Number.isNaN(ms) || ms < 0) return '未采集';
  return `${Math.round(ms)} ms`;
}

export function formatPct(pct: number | undefined | null): string {
  if (pct === undefined || pct === null || Number.isNaN(pct)) return '—';
  return `${pct.toFixed(pct >= 99.95 || pct === 0 ? 0 : 1)}%`;
}

/**
 * Resolve a single unified delay health bucket matching backend thresholds:
 * !alive -> err; <=0 -> unknown; <300ms -> ok; 300-600ms -> warn; >600ms -> err
 */
export function resolveDelayHealth(
  health: DelayHealth | undefined | null,
  alive: boolean | undefined,
  delayMs: number | undefined | null,
): DelayHealth {
  if (health === 'ok' || health === 'warn' || health === 'err' || health === 'unknown') {
    return health;
  }
  if (alive === false) return 'err';
  if (delayMs === undefined || delayMs === null || Number.isNaN(delayMs) || delayMs <= 0) {
    return 'unknown';
  }
  if (delayMs < 300) return 'ok';
  if (delayMs <= 600) return 'warn';
  return 'err';
}

export function delayHealthTextClass(health: DelayHealth): string {
  switch (health) {
    case 'ok':
      return 'text-ok';
    case 'warn':
      return 'text-warn';
    case 'err':
      return 'text-err';
    case 'unknown':
    default:
      return 'text-text-faint';
  }
}

export function delayHealthKpiTone(health: DelayHealth): 'ok' | 'warn' | 'err' | 'default' {
  switch (health) {
    case 'ok':
      return 'ok';
    case 'warn':
      return 'warn';
    case 'err':
      return 'err';
    case 'unknown':
    default:
      return 'default';
  }
}

export interface SurvivalDisplay {
  label: string;
  compactLabel: string;
  barPct: number;
  barClass: string;
  textClass: string;
  sufficient: boolean;
  tooltip: string;
}

export interface HonestSurvivalInput {
  over_60s_survival_pct?: number | null;
  survival_sample_count?: number | null;
  long_conn_sample_count?: number | null;
  long_conn_survival_pct?: number | null;
  short_conn_count?: number | null;
}

/**
 * Honest survival readout distinguishing zero/low long-connection sample counts
 * from a true low survival rate. Ordinary short (<60s) closes are excluded from
 * the denominator when `long_conn_sample_count` is supplied by the backend.
 */
export function resolveSurvivalDisplay(
  pct: number | undefined | null,
  sampleCount: number | undefined | null,
  opts?: {
    longConnSampleCount?: number | null;
    longConnSurvivalPct?: number | null;
    shortConnCount?: number | null;
  },
): SurvivalDisplay {
  const hasLongDenom =
    opts?.longConnSampleCount !== undefined && opts?.longConnSampleCount !== null;
  const effSamples = hasLongDenom ? opts!.longConnSampleCount! : sampleCount;
  const effPct = hasLongDenom ? opts?.longConnSurvivalPct : pct;
  const shortExcluded =
    opts?.shortConnCount !== undefined && opts?.shortConnCount !== null && opts.shortConnCount > 0
      ? opts.shortConnCount
      : 0;
  const excludedNote =
    shortExcluded > 0 ? `（已排除 ${shortExcluded} 条短连接）` : '';

  if (effSamples !== undefined && effSamples !== null) {
    if (effSamples <= 0) {
      return {
        label: '— 暂无长连接样本',
        compactLabel: '—',
        barPct: 0,
        barClass: 'bg-line',
        textClass: 'text-text-faint',
        sufficient: false,
        tooltip: hasLongDenom
          ? `仅统计 ≥60s 或异常中断连接${excludedNote}，当前暂无长连接样本`
          : '当前窗口暂无样本',
      };
    }
    if (effSamples < 3) {
      return {
        label: `— 长连接样本不足 (n=${effSamples})`,
        compactLabel: `— n=${effSamples}`,
        barPct: 0,
        barClass: 'bg-line',
        textClass: 'text-text-3',
        sufficient: false,
        tooltip: hasLongDenom
          ? `仅统计 ≥60s 或异常中断连接${excludedNote}，长连接样本不足 3 条（当前 n=${effSamples}），不计算百分比`
          : `样本不足 3 条（当前 n=${effSamples}）`,
      };
    }
  } else if (effPct === undefined || effPct === null || effPct === 0) {
    // Missing denominator from legacy payload: never paint alarming red 0%.
    return {
      label: '— 暂无长连接样本',
      compactLabel: '—',
      barPct: 0,
      barClass: 'bg-line',
      textClass: 'text-text-faint',
      sufficient: false,
      tooltip: '后端未返回长连接样本数，暂不展示百分比以避免短连接误报',
    };
  }

  const safePct = Math.max(0, Math.min(100, effPct ?? 0));
  const formatted = formatPct(safePct);
  const sampleNote =
    effSamples !== undefined && effSamples !== null ? ` · n=${effSamples}` : '';
  const tooltip = hasLongDenom
    ? `仅统计 ≥60s 或异常中断连接${excludedNote}，当前长连接存活 ${formatted}${sampleNote}`
    : `>60s 存活 ${formatted}${sampleNote}`;

  if (safePct >= 80) {
    return {
      label: formatted,
      compactLabel: formatted,
      barPct: safePct,
      barClass: 'bg-ok',
      textClass: 'text-text-2',
      sufficient: true,
      tooltip,
    };
  }
  if (safePct >= 50) {
    return {
      label: formatted,
      compactLabel: formatted,
      barPct: safePct,
      barClass: 'bg-warn',
      textClass: 'text-warn',
      sufficient: true,
      tooltip,
    };
  }
  return {
    label: formatted,
    compactLabel: formatted,
    barPct: safePct,
    barClass: 'bg-err',
    textClass: 'text-err',
    sufficient: true,
    tooltip,
  };
}

export function resolveHonestSurvival(item: HonestSurvivalInput): SurvivalDisplay {
  return resolveSurvivalDisplay(
    item.over_60s_survival_pct,
    item.survival_sample_count,
    {
      longConnSampleCount: item.long_conn_sample_count,
      longConnSurvivalPct: item.long_conn_survival_pct,
      shortConnCount: item.short_conn_count,
    },
  );
}

export function formatTimeShort(ts: string | undefined | null): string {
  if (!ts) return '—';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

export function formatDateTimeShort(ts: string | undefined | null): string {
  if (!ts) return '—';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return '—';
  const mo = String(d.getMonth() + 1).padStart(2, '0');
  const da = String(d.getDate()).padStart(2, '0');
  const time = d.toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
  return `${mo}-${da} ${time}`;
}

export function formatRelativeTime(ts: string | undefined | null, nowMs = Date.now()): string {
  if (!ts) return '—';
  const t = new Date(ts).getTime();
  if (Number.isNaN(t)) return '—';
  const diffS = Math.max(0, Math.round((nowMs - t) / 1000));
  if (diffS < 60) return `${diffS}s 前`;
  const m = Math.floor(diffS / 60);
  if (m < 60) return `${m}m 前`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h 前`;
  return `${Math.floor(h / 24)}d 前`;
}

export function formatUptime(s: number | undefined | null): string {
  if (s === undefined || s === null || s < 0) return '—';
  if (s < 60) return `${Math.round(s)}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  const rm = m % 60;
  if (h < 24) return `${h}h ${rm}m`;
  const d = Math.floor(h / 24);
  return `${d}d ${h % 24}h`;
}

export function formatChain(chain: string[] | undefined | null, sep = ' › '): string {
  if (!chain || chain.length === 0) return '—';
  return chain.join(sep);
}

/**
 * Collapse long proxy chains to `首跳 › … › 末跳` for compact display.
 */
export function collapseChain(chain: string[] | undefined | null): string[] {
  if (!chain || chain.length === 0) return [];
  if (chain.length <= 2) return chain;
  return [chain[0], '…', chain[chain.length - 1]];
}

export function isCliffBucket(bucket: string | undefined | null): boolean {
  return Boolean(bucket && bucket.trim() !== '');
}

const IPV4_LITERAL_RE = /^\d{1,3}(?:\.\d{1,3}){3}$/;
const IPV6_LITERAL_RE = /^\[?[0-9a-fA-F:]+\]?$/;

export function isDirectChain(chain: string[] | undefined | null): boolean {
  if (!chain || chain.length === 0) return false;
  return chain.every((h) => h.trim().toUpperCase() === 'DIRECT');
}

export function isIpLiteral(host: string | undefined | null): boolean {
  if (!host) return false;
  const h = host.trim();
  if (!h) return false;
  return IPV4_LITERAL_RE.test(h) || (h.includes(':') && IPV6_LITERAL_RE.test(h));
}

export interface OuterTunnelInfo {
  isOuterTunnel: boolean;
  hasCompatible: boolean;
  reason: string;
}

/**
 * Detect bare :443 outer tunnel rows (including reload-race COMPATIBLE hops).
 */
export function detectOuterTunnel(conn: {
  host?: string | null;
  dst_ip?: string | null;
  dst_port?: string | number | null;
  chain?: string[] | null;
  rule?: string | null;
}): OuterTunnelInfo {
  const port = Number(conn.dst_port ?? 0);
  const host = (conn.host ?? '').trim();
  const bareTarget = !host || isIpLiteral(host);
  const chain = conn.chain ?? [];
  const hasCompatible = chain.some((h) => h.trim().toUpperCase() === 'COMPATIBLE');

  if (hasCompatible) {
    return {
      isOuterTunnel: true,
      hasCompatible: true,
      reason: '旧连接残留（建议关闭重连）：常见于配置重载竞态下遗留的临时占位出口，关闭后重连即可恢复正常分流。',
    };
  }
  if (bareTarget && port === 443 && !isDirectChain(chain)) {
    return {
      isOuterTunnel: true,
      hasCompatible: false,
      reason: '无域名的纯 IP:443 外层隧道连接（可能为上游加密通道或客户端直连 IP）',
    };
  }
  return { isOuterTunnel: false, hasCompatible: false, reason: '' };
}

const NON_PROXY_TARGETS = new Set(['DIRECT', 'REJECT', 'REJECT-DROP', 'PASS']);

/**
 * True idle cliff check aligned with backend `store.IsTrueCliffDrop`:
 * non-empty, non-DIRECT/REJECT/REJECT-DROP/PASS chain AND
 * (59s bucket with idle >= 40s, or longer cliff bucket with idle >= 45s).
 */
export function isTrueIdleCliff(ev: {
  chain?: string[] | null;
  cliff_bucket?: string | null;
  duration_ms?: number | null;
  idle_ms?: number | null;
}): boolean {
  const chain = ev.chain ?? [];
  if (chain.length === 0) return false;
  if (chain.every((h) => NON_PROXY_TARGETS.has(h.trim().toUpperCase()))) return false;
  const idleMs = ev.idle_ms ?? 0;
  if (idleMs <= 0) return false;

  const bucketRaw = (ev.cliff_bucket ?? '').trim();
  if (bucketRaw) {
    if (bucketRaw === '59s') return idleMs >= 40_000;
    return idleMs >= 45_000;
  }

  const durS = (ev.duration_ms ?? 0) / 1000;
  if (durS >= 55 && durS <= 65) return idleMs >= 40_000;
  if ((durS >= 85 && durS <= 95) || (durS >= 115 && durS <= 125) || (durS >= 175 && durS <= 185)) {
    return idleMs >= 45_000;
  }
  return false;
}

export interface CloseReasonInput {
  close_reason?: CloseReason | string | null;
  correlated_error?: boolean | null;
  matched_window_s?: number | null;
  chain?: string[] | null;
  cliff_bucket?: string | null;
  duration_ms?: number | null;
  idle_ms?: number | null;
  idle_before_close_ms?: number | null;
}

/**
 * Resolve honest close reason preferring backend classification (`anomaly_drop` | `idle_recycle` | `normal`).
 */
export function resolveCloseReason(item: CloseReasonInput): CloseReason {
  if (
    item.close_reason === 'anomaly_drop' ||
    item.close_reason === 'idle_recycle' ||
    item.close_reason === 'normal'
  ) {
    return item.close_reason;
  }
  const idleMs = item.idle_ms ?? item.idle_before_close_ms ?? 0;
  if (
    isTrueIdleCliff({
      chain: item.chain,
      cliff_bucket: item.cliff_bucket,
      duration_ms: item.duration_ms,
      idle_ms: idleMs,
    })
  ) {
    const durS = (item.duration_ms ?? 0) / 1000;
    const isRecycleBucket =
      item.cliff_bucket === '89s' ||
      item.cliff_bucket === '119s' ||
      item.cliff_bucket === '179s' ||
      (durS >= 85 && durS <= 95) ||
      (durS >= 115 && durS <= 125) ||
      (durS >= 175 && durS <= 185);
    return isRecycleBucket && !item.correlated_error ? 'idle_recycle' : 'anomaly_drop';
  }
  return 'normal';
}

export function formatCloseReasonLabel(reason: CloseReason): string {
  switch (reason) {
    case 'anomaly_drop':
      return '异常中断';
    case 'idle_recycle':
      return '空闲回收';
    case 'normal':
    default:
      return '正常关闭';
  }
}

export function formatCloseReasonSubtitle(reason: CloseReason, item: CloseReasonInput): string {
  const win = item.matched_window_s && item.matched_window_s > 0 ? Math.round(item.matched_window_s) : 0;
  if (reason === 'anomaly_drop') {
    if (item.correlated_error) {
      return win > 0 ? `关联客户端报错 · ${win}s` : '关联客户端报错';
    }
    return win > 0 ? `疑似 ${win}s 超时` : '疑似异常超时';
  }
  if (reason === 'idle_recycle') {
    return win > 0 ? `空闲回收 ${win}s` : '连接池空闲回收';
  }
  return '正常关闭';
}

/**
 * Pretty-format inline `dur=90984ms` / `idle=57064ms` tokens into readable `dur=91s` / `idle=57s`.
 * Keep raw text untouched for copy / JSONL export.
 */
export function formatInlineDurationTokens(text: string): string {
  return text.replace(/\b(dur|idle)=(\d+)ms\b/g, (_match, key: string, rawMs: string) => {
    const ms = Number(rawMs);
    if (!Number.isFinite(ms) || ms < 1000) return `${key}=${rawMs}ms`;
    return `${key}=${formatDuration(ms)}`;
  });
}

export function isLongAiHost(host: string, extraPatterns?: string[]): boolean {
  const h = host.toLowerCase();
  if (extraPatterns && extraPatterns.length > 0) {
    return extraPatterns.some((p) => p && h.includes(p.toLowerCase()));
  }
  return (
    h.includes('anthropic.com') ||
    h.includes('openai.com') ||
    h.includes('chatgpt.com')
  );
}

export function cn(...inputs: ClassValue[]): string {
  return twMerge(clsx(inputs));
}

export const DEFAULT_ZASHBOARD_URL = 'https://board.zash.run.place/';

/**
 * Returns the trimmed URL when it uses http: or https:, or empty string otherwise.
 */
export function safeHttpUrl(raw: string | undefined | null): string {
  const trimmed = (raw ?? '').trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.toString() : '';
  } catch {
    return '';
  }
}

/**
 * Client-side defense-in-depth redaction for freeform diagnostic hints.
 */
export function sanitizeHint(text: string | undefined | null): string {
  if (!text) return '';
  return text
    .replace(/Bearer\s+[A-Za-z0-9._-]+/gi, 'Bearer [REDACTED]')
    .replace(/\/sub-[a-f0-9]+\.yaml/gi, '/sub-[REDACTED].yaml')
    .replace(/([?&](?:token|secret|password|key)=)[^&\s]+/gi, '$1[REDACTED]');
}

/**
 * Estimate visible width treating CJK wide glyphs as 2 columns (safe truncation helper).
 */
export function cjkVisualLength(text: string): number {
  let len = 0;
  for (const ch of text) {
    const code = ch.codePointAt(0) ?? 0;
    len += code > 0xff ? 2 : 1;
  }
  return len;
}

export function truncateCjk(text: string, maxVisualCols: number): string {
  if (cjkVisualLength(text) <= maxVisualCols) return text;
  let len = 0;
  let out = '';
  for (const ch of text) {
    const w = (ch.codePointAt(0) ?? 0) > 0xff ? 2 : 1;
    if (len + w > maxVisualCols - 1) return `${out}…`;
    out += ch;
    len += w;
  }
  return out;
}
