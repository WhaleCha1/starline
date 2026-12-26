import type { ProxyChainHop, ProxyChainHopKind, ProxyGroup, ProxyMemberMeta } from '../types';

export interface ParsedProxyLabel {
  /** Exact untouched raw name — ALWAYS pass this to API calls and `title` tooltips. */
  raw: string;
  /** Cleaned display name with noisy emojis, brackets, and duplicate region codes removed. */
  cleanName: string;
  /** Optional short source/provider tag extracted from `[tag]` or `【tag】`. */
  providerTag?: string;
  /** Standardized 2-letter region code (e.g. HK, TW, SG, JP, US, UK, DE, ...). */
  regionCode?: string;
  /** Standardized short protocol badge (e.g. HY2, AnyTLS, VMess, VLESS, Trojan, SS, TUIC, WG). */
  protocol?: string;
  /** Traffic multiplier tag (e.g. 0.1x, 0.5x, 2x, 4x). */
  multiplier?: string;
  /** True when backend identifies this node as an informational/status placeholder. */
  isInfoNode?: boolean;
  /** True for builtin Mihomo targets (DIRECT / REJECT / REJECT-DROP / PASS / COMPATIBLE). */
  isBuiltin?: boolean;
}

export interface ProxyLabelMeta {
  type?: string;
  clean_name?: string;
  provider_tag?: string;
  region_code?: string;
  protocol?: string;
  multiplier?: string;
  is_info_node?: boolean;
}

const BUILTIN_NAMES = new Set(['DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'COMPATIBLE']);

export const AUTO_GROUP_TYPES: ReadonlySet<string> = new Set([
  'Fallback',
  'URLTest',
  'LoadBalance',
]);

const GROUP_TYPE_SET = new Set([
  'selector',
  'fallback',
  'urltest',
  'url-test',
  'loadbalance',
  'load-balance',
  'relay',
]);

/**
 * Standard ISO-3166 region code -> common localized / English keywords.
 * Used purely for generic region detection and duplicate code deduplication.
 */
const REGION_KEYWORDS: ReadonlyArray<{
  code: string;
  altCodes?: readonly string[];
  terms: readonly string[];
}> = [
  { code: 'HK', terms: ['香港', 'hong kong', 'hongkong'] },
  { code: 'TW', terms: ['台湾', '台灣', 'taiwan', 'taipei', '台北'] },
  { code: 'SG', terms: ['新加坡', '狮城', 'singapore'] },
  { code: 'JP', terms: ['日本', '东京', '東京', '大阪', 'tokyo', 'osaka', 'japan'] },
  { code: 'US', altCodes: ['USA'], terms: ['美国', '美國', 'united states', 'america', 'los angeles', 'san jose', 'seattle', 'new york'] },
  { code: 'KR', terms: ['韩国', '韓國', '首尔', '首爾', 'korea', 'seoul'] },
  { code: 'UK', altCodes: ['GB'], terms: ['英国', '英國', '伦敦', '倫敦', 'united kingdom', 'britain', 'london'] },
  { code: 'DE', terms: ['德国', '德國', '法兰克福', '法蘭克福', 'germany', 'frankfurt'] },
  { code: 'NL', terms: ['荷兰', '荷蘭', '阿姆斯特丹', 'netherlands', 'amsterdam'] },
  { code: 'FR', terms: ['法国', '法國', '巴黎', 'france', 'paris'] },
  { code: 'CA', terms: ['加拿大', '多伦多', '温哥华', 'canada', 'toronto', 'vancouver'] },
  { code: 'AU', terms: ['澳大利亚', '澳洲', '悉尼', 'australia', 'sydney'] },
  { code: 'EU', terms: ['欧洲', '歐洲', 'europe'] },
  { code: 'RU', terms: ['俄罗斯', '俄羅斯', '莫斯科', 'russia', 'moscow'] },
  { code: 'IN', terms: ['印度', '孟买', 'india', 'mumbai'] },
  { code: 'BR', terms: ['巴西', 'brazil'] },
  { code: 'MY', terms: ['马来西亚', '馬來西亞', '大马', 'malaysia'] },
  { code: 'TH', terms: ['泰国', '泰國', '曼谷', 'thailand', 'bangkok'] },
  { code: 'VN', terms: ['越南', 'vietnam'] },
  { code: 'ID', terms: ['印尼', '印度尼西亚', 'indonesia'] },
  { code: 'PH', terms: ['菲律宾', '菲律賓', 'philippines'] },
  { code: 'TR', terms: ['土耳其', 'turkey'] },
  { code: 'IT', terms: ['意大利', '義大利', 'italy'] },
  { code: 'ES', terms: ['西班牙', 'spain'] },
  { code: 'CH', terms: ['瑞士', 'switzerland'] },
  { code: 'SE', terms: ['瑞典', 'sweden'] },
  { code: 'NO', terms: ['挪威', 'norway'] },
  { code: 'FI', terms: ['芬兰', '芬蘭', 'finland'] },
  { code: 'PL', terms: ['波兰', '波蘭', 'poland'] },
  { code: 'IE', terms: ['爱尔兰', '愛爾蘭', 'ireland'] },
  { code: 'AR', terms: ['阿根廷', 'argentina'] },
  { code: 'MX', terms: ['墨西哥', 'mexico'] },
  { code: 'ZA', terms: ['南非', 'south africa'] },
  { code: 'AE', terms: ['阿联酋', '迪拜', 'dubai', 'uae'] },
];

const REGION_CODE_SET = new Set(REGION_KEYWORDS.map((r) => r.code));
const REGION_BY_CODE = new Map(REGION_KEYWORDS.map((r) => [r.code, r]));

const PROTOCOL_MAP: ReadonlyArray<{ pattern: RegExp; label: string }> = [
  { pattern: /^hysteria\s*2$|^hy2$/i, label: 'HY2' },
  { pattern: /^hysteria$/i, label: 'HY' },
  { pattern: /^any[\s_-]*tls$/i, label: 'AnyTLS' },
  { pattern: /^vmess$/i, label: 'VMess' },
  { pattern: /^vless$/i, label: 'VLESS' },
  { pattern: /^trojan$/i, label: 'Trojan' },
  { pattern: /^shadowsocksr$|^ssr$/i, label: 'SSR' },
  { pattern: /^shadowsocks$|^ss$/i, label: 'SS' },
  { pattern: /^tuic$/i, label: 'TUIC' },
  { pattern: /^wireguard$|^wg$/i, label: 'WG' },
  { pattern: /^snell$/i, label: 'Snell' },
  { pattern: /^naive(?:proxy)?$/i, label: 'Naive' },
  { pattern: /^http[s]?$/i, label: 'HTTP' },
  { pattern: /^socks(?:5|4)?$/i, label: 'SOCKS' },
  { pattern: /^reality$/i, label: 'Reality' },
];

const PROTOCOL_TOKEN_LIST =
  'hysteria2|hy2|anytls|vmess|vless|trojan|shadowsocksr|shadowsocks|tuic|wireguard|snell|naiveproxy|naive|reality|ssr|ss|wg';

const MULTIPLIER_TOKEN_RE =
  /(?:^|[\s\-_|·/(\[【])(\d+(?:\.\d+)?)\s*[xX×倍](?=$|[\s\-_|·/)\]】])/;

const BRACKET_TAG_RE = /^\s*[\[【]([^\]】]{1,20})[\]】]\s*/;
const TRAILING_BRACKET_TAG_RE = /\s*[\[【]([^\]】]{1,20})[\]】]\s*$/;

const FLAG_PAIR_RE = /([\u{1F1E6}-\u{1F1FF}]{2})/gu;

const DECORATIVE_LEADING_RE =
  /^(?:[\u{1F1E6}-\u{1F1FF}]{2}|[\p{Extended_Pictographic}\p{Emoji_Presentation}\uFE0F\u200D\u2600-\u27BF\u2B50\u2B55\u2934\u2935\u25AA-\u25FE\u2300-\u23FF]+|[\s·•\-_|/:：>›»]+)+/u;

const DECORATIVE_ANY_RE =
  /[\u{1F1E6}-\u{1F1FF}]{2}|[\p{Extended_Pictographic}\p{Emoji_Presentation}\uFE0F\u200D]/gu;

function escapeRegex(str: string): string {
  return str.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function flagEmojiToRegionCode(flag: string): string | undefined {
  const chars = Array.from(flag);
  if (chars.length !== 2) return undefined;
  const a = chars[0].codePointAt(0);
  const b = chars[1].codePointAt(0);
  if (a === undefined || b === undefined) return undefined;
  if (a < 0x1f1e6 || a > 0x1f1ff || b < 0x1f1e6 || b > 0x1f1ff) return undefined;
  const code = String.fromCharCode(65 + (a - 0x1f1e6), 65 + (b - 0x1f1e6));
  if (code === 'GB') return 'UK';
  return code;
}

export function normalizeProtocol(raw: string | undefined | null): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const lower = trimmed.toLowerCase();
  if (GROUP_TYPE_SET.has(lower) || BUILTIN_NAMES.has(trimmed.toUpperCase())) {
    return undefined;
  }
  for (const entry of PROTOCOL_MAP) {
    if (entry.pattern.test(trimmed)) return entry.label;
  }
  return undefined;
}

function isPureMultiplier(text: string): boolean {
  return /^\d+(?:\.\d+)?\s*[xX×倍]$/.test(text.trim());
}

function normalizeMultiplier(text: string): string | undefined {
  const m = text.trim().match(/^(\d+(?:\.\d+)?)\s*[xX×倍]$/);
  if (!m) return undefined;
  return `${m[1]}x`;
}

function isPureRegionCode(text: string): boolean {
  const upper = text.trim().toUpperCase();
  if (upper === 'GB' || upper === 'USA') return true;
  return REGION_CODE_SET.has(upper);
}

function cleanupEdges(s: string): string {
  return s
    .replace(/\[\s*\]|\(\s*\)|【\s*】/g, ' ')
    .replace(/\s{2,}/g, ' ')
    .replace(/[\-_|·/:：]{2,}/g, (match) => (match.includes('-') ? '-' : ' '))
    .replace(/^[\s\-_|·/:：]+|[\s\-_|·/:：]+$/g, '')
    .trim();
}

/**
 * Strip noisy leading/trailing provider tags, decorative emojis, protocol suffixes,
 * multipliers, and redundant 2-letter region codes — 100% generic heuristics.
 */
export function parseProxyLabel(rawName: string, protocolType?: string): ParsedProxyLabel {
  const raw = rawName ?? '';
  const trimmed = raw.trim();
  if (!trimmed) {
    return { raw, cleanName: '' };
  }

  const upperRaw = trimmed.toUpperCase();
  if (BUILTIN_NAMES.has(upperRaw)) {
    return {
      raw,
      cleanName: upperRaw,
      isBuiltin: true,
    };
  }

  let working = trimmed;
  let regionCode: string | undefined;
  let providerTag: string | undefined;
  let multiplier: string | undefined;
  let protocol = normalizeProtocol(protocolType);

  // 1. Extract flag emoji region code(s) before stripping emojis.
  const flagMatches = working.match(FLAG_PAIR_RE);
  if (flagMatches && flagMatches.length > 0) {
    for (const f of flagMatches) {
      const code = flagEmojiToRegionCode(f);
      if (code) {
        regionCode = code;
        break;
      }
    }
  }

  // 2. Strip decorative leading emojis & symbols (and stray inline flag/symbol emojis).
  working = working.replace(DECORATIVE_LEADING_RE, '');
  working = working.replace(DECORATIVE_ANY_RE, ' ');
  working = cleanupEdges(working);

  // 3. Extract leading `[Tag]` / `【Tag】` (up to 2 brackets if first is rate/region).
  for (let i = 0; i < 2; i += 1) {
    const m = working.match(BRACKET_TAG_RE);
    if (!m) break;
    const inner = m[1].trim();
    if (!inner) {
      working = working.slice(m[0].length);
      continue;
    }
    if (isPureMultiplier(inner)) {
      if (!multiplier) multiplier = normalizeMultiplier(inner);
      working = working.slice(m[0].length);
      continue;
    }
    const innerProto = normalizeProtocol(inner);
    if (innerProto) {
      if (!protocol) protocol = innerProto;
      working = working.slice(m[0].length);
      continue;
    }
    if (isPureRegionCode(inner)) {
      if (!regionCode) {
        const up = inner.toUpperCase();
        regionCode = up === 'GB' ? 'UK' : up === 'USA' ? 'US' : up;
      }
      working = working.slice(m[0].length);
      continue;
    }
    if (!providerTag) {
      providerTag = inner;
      working = working.slice(m[0].length);
      continue;
    }
    break;
  }

  // Also check a trailing bracket tag like `香港-01 [0.5x]` or `日本节点 【Tag】`
  const trailBracket = working.match(TRAILING_BRACKET_TAG_RE);
  if (trailBracket) {
    const inner = trailBracket[1].trim();
    if (isPureMultiplier(inner)) {
      if (!multiplier) multiplier = normalizeMultiplier(inner);
      working = working.slice(0, trailBracket.index);
    } else if (normalizeProtocol(inner)) {
      if (!protocol) protocol = normalizeProtocol(inner);
      working = working.slice(0, trailBracket.index);
    } else if (!providerTag && inner.length <= 16 && !isPureRegionCode(inner)) {
      providerTag = inner;
      working = working.slice(0, trailBracket.index);
    }
  }

  working = cleanupEdges(working);

  // 4. Extract generic multiplier like `0.1x`, `0.5x`, `2x`, `4x`, `1.5倍`.
  if (!multiplier) {
    const mm = working.match(MULTIPLIER_TOKEN_RE);
    if (mm) {
      const fullStart = mm.index ?? 0;
      const numStr = mm[1];
      multiplier = `${numStr}x`;
      // Remove only the multiplier token, preserving leading delimiter if it separates real words
      const leadChar = working.slice(fullStart, fullStart + 1);
      const keepLead = leadChar && /[\s\-_|·/]/.test(leadChar) ? leadChar : '';
      const candidate = cleanupEdges(
        working.slice(0, fullStart) + keepLead + working.slice(fullStart + mm[0].length),
      );
      if (candidate) {
        working = candidate;
      }
    }
  }

  // 5. Extract & strip trailing protocol suffix (e.g. `日本JP-HY2` -> `日本JP`, `protocol=HY2`).
  const protoSuffixRe = new RegExp(
    `[\\s\\-_|·/]+(${PROTOCOL_TOKEN_LIST})$`,
    'i',
  );
  const suffixMatch = working.match(protoSuffixRe);
  if (suffixMatch) {
    const detected = normalizeProtocol(suffixMatch[1]);
    if (detected) {
      if (!protocol) protocol = detected;
      const stripped = cleanupEdges(working.slice(0, suffixMatch.index));
      if (stripped) working = stripped;
    }
  }

  // If protocol still unknown, scan standalone token without removing unless it's a suffix.
  if (!protocol) {
    const anyProtoRe = new RegExp(
      `(?<![A-Za-z])(${PROTOCOL_TOKEN_LIST})(?![A-Za-z])`,
      'i',
    );
    const anyMatch = working.match(anyProtoRe);
    if (anyMatch) {
      protocol = normalizeProtocol(anyMatch[1]);
    }
  }

  // 6. Detect region from localized/English term or standalone 2-letter ISO code.
  const lowerWorking = working.toLowerCase();
  for (const entry of REGION_KEYWORDS) {
    const hasTerm = entry.terms.some((term) => lowerWorking.includes(term));
    if (hasTerm) {
      if (!regionCode) regionCode = entry.code;
      // Deduplicate redundant ISO code adjacent to the region term (e.g. `日本JP`, `SG新加坡`, `狮城-SG-02`).
      const codes = [entry.code, ...(entry.altCodes ?? [])];
      for (const code of codes) {
        const dupRe = new RegExp(
          `(?:^|[\\s\\-_|·/])${escapeRegex(code)}(?=[\\s\\-_|·/\\u4e00-\\u9fff]|$)|(?<=[\\u4e00-\\u9fff])${escapeRegex(code)}(?=$|[\\s\\-_|·/\\d])`,
          'gi',
        );
        const deduped = cleanupEdges(working.replace(dupRe, ''));
        if (deduped) {
          working = deduped;
        }
      }
      break;
    }
  }

  if (!regionCode) {
    for (const entry of REGION_KEYWORDS) {
      const codes = [entry.code, ...(entry.altCodes ?? [])];
      const matched = codes.some((code) => {
        const re = new RegExp(`(?<![A-Za-z])${escapeRegex(code)}(?![A-Za-z])`, 'i');
        return re.test(working);
      });
      if (matched) {
        regionCode = entry.code;
        break;
      }
    }
  }

  // If a flag-derived regionCode matches a Chinese/English term inside `working`, ensure cleanup.
  if (regionCode) {
    const regInfo = REGION_BY_CODE.get(regionCode);
    if (regInfo) {
      const lowNow = working.toLowerCase();
      if (regInfo.terms.some((t) => lowNow.includes(t))) {
        for (const code of [regInfo.code, ...(regInfo.altCodes ?? [])]) {
          const dupRe = new RegExp(
            `(?:^|[\\s\\-_|·/])${escapeRegex(code)}(?=[\\s\\-_|·/\\u4e00-\\u9fff]|$)|(?<=[\\u4e00-\\u9fff])${escapeRegex(code)}(?=$|[\\s\\-_|·/\\d])`,
            'gi',
          );
          const deduped = cleanupEdges(working.replace(dupRe, ''));
          if (deduped) working = deduped;
        }
      }
    }
  }

  const cleanName = cleanupEdges(working) || trimmed;

  return {
    raw,
    cleanName,
    providerTag,
    regionCode,
    protocol,
    multiplier,
  };
}

/**
 * Prefer backend single-source-of-truth normalized fields when `meta?.clean_name`
 * is present, falling back seamlessly to local `parseProxyLabel` when absent.
 */
export function parseProxyLabelWithMeta(
  rawName: string,
  meta?: ProxyLabelMeta,
): ParsedProxyLabel {
  const raw = rawName ?? '';
  const trimmed = raw.trim();
  const cleanFromMeta = meta?.clean_name?.trim();
  if (!cleanFromMeta) {
    const parsed = parseProxyLabel(rawName, meta?.type);
    return meta?.is_info_node ? { ...parsed, isInfoNode: true } : parsed;
  }

  const upperRaw = trimmed.toUpperCase();
  if (BUILTIN_NAMES.has(upperRaw)) {
    return {
      raw,
      cleanName: upperRaw,
      isBuiltin: true,
    };
  }

  const protocol = meta?.protocol
    ? normalizeProtocol(meta.protocol) || meta.protocol.trim()
    : normalizeProtocol(meta?.type);

  return {
    raw,
    cleanName: cleanFromMeta,
    providerTag: meta?.provider_tag?.trim() || undefined,
    regionCode: meta?.region_code?.trim() || undefined,
    protocol: protocol || undefined,
    multiplier: meta?.multiplier?.trim() || undefined,
    isInfoNode: meta?.is_info_node || undefined,
  };
}

export type ProxySortMode = 'original' | 'delay' | 'name';

export interface NodeDelaySnapshot {
  delay_ms: number;
  alive: boolean;
  error?: string;
}

interface MemberRow {
  rawMember: string;
  nodeKey: string;
  parsed: ParsedProxyLabel;
  meta?: ProxyMemberMeta;
  displayDelayMs: number;
  showTimeout: boolean;
  isFav: boolean;
}

let nameCollator: Intl.Collator | undefined;

/** Build only the displayed rows, sharing each parsed label and delay with the renderer. */
export function buildProxyMemberRows(group: ProxyGroup, options: {
  pinned: readonly string[];
  pinnedOnly: boolean;
  hideUnavailable: boolean;
  sortMode: ProxySortMode;
  nodeDelays: Readonly<Record<string, NodeDelaySnapshot>>;
}): MemberRow[] {
  const pinOrder = new Map(options.pinned.map((name, index) => [name, index]));
  const favorites: MemberRow[] = [];
  const rest: MemberRow[] = [];
  for (const rawMember of group.all ?? []) {
    const isFav = pinOrder.has(rawMember);
    if (options.pinnedOnly && !isFav) continue;
    const nodeKey = `${group.name}::${rawMember}`;
    const snap = options.nodeDelays[nodeKey];
    const meta = group.member_meta?.[rawMember];
    if (
      options.hideUnavailable &&
      rawMember !== group.now &&
      !BUILTIN_NAMES.has(rawMember.trim().toUpperCase()) &&
      (snap ? !snap.alive : meta?.alive === false && !meta.is_group)
    ) continue;
    const delay = snap ? (snap.alive ? snap.delay_ms : 0) : (meta?.delay_ms ?? 0);
    (isFav ? favorites : rest).push({
      rawMember, nodeKey, isFav, meta,
      parsed: parseProxyLabelWithMeta(rawMember, meta),
      displayDelayMs: delay > 0 ? delay : 0,
      showTimeout: Boolean(snap && !snap.alive),
    });
  }

  const compare = (a: MemberRow, b: MemberRow) => {
    if (options.sortMode === 'name') {
      nameCollator ??= new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
      return nameCollator.compare(a.parsed.cleanName, b.parsed.cleanName);
    }
    if (options.sortMode === 'delay' && a.displayDelayMs !== b.displayDelayMs) {
      return (a.displayDelayMs || Infinity) - (b.displayDelayMs || Infinity);
    }
    return 0;
  };
  favorites.sort((a, b) =>
    compare(a, b) || pinOrder.get(a.rawMember)! - pinOrder.get(b.rawMember)!,
  );
  if (options.sortMode !== 'original') rest.sort(compare);
  return favorites.length ? favorites.concat(rest) : rest;
}

/**
 * Translate Mihomo proxy group type into concise, human-friendly text.
 */
export function formatGroupTypeLabel(type: string | undefined, locale: string): string {
  const isEn = locale === 'en-US';
  switch ((type ?? '').trim()) {
    case 'Selector':
      return isEn ? 'Manual' : '手动';
    case 'Fallback':
      return isEn ? 'Failover' : '容灾';
    case 'URLTest':
    case 'url-test':
      return isEn ? 'Auto' : '测速';
    case 'LoadBalance':
    case 'load-balance':
      return isEn ? 'Balance' : '均衡';
    case 'Relay':
      return isEn ? 'Relay' : '链式';
    default:
      return type ?? '';
  }
}

const MAX_CHAIN_DEPTH = 16;

function isGroupType(type: string | undefined): boolean {
  return GROUP_TYPE_SET.has((type ?? '').trim().toLowerCase());
}

/**
 * Safe frontend fallback chain resolver when backend `resolved_chain` is absent.
 * Uses `visited` set and hard depth cap to guarantee loop freedom.
 */
export function deriveResolvedChainFallback(
  group: ProxyGroup,
  groupByName: ReadonlyMap<string, ProxyGroup>,
): ProxyChainHop[] {
  const hops: ProxyChainHop[] = [];
  const visited = new Set<string>();
  let current = group.name;

  for (let depth = 0; depth < MAX_CHAIN_DEPTH; depth += 1) {
    if (!current || visited.has(current)) break;
    visited.add(current);

    const upper = current.trim().toUpperCase();
    if (BUILTIN_NAMES.has(upper)) {
      hops.push({
        name: current,
        type: upper,
        kind: 'builtin',
        delay_ms: 0,
        alive: true,
        switchable: false,
      });
      break;
    }

    const grp = groupByName.get(current);
    if (grp) {
      const hasMembers = (grp.all ?? []).length > 0;
      const isGrp = hasMembers || isGroupType(grp.type);
      const dp = (grp.dialer_proxy ?? '').trim();
      const kind: ProxyChainHopKind = isGrp ? 'group' : dp ? 'relay_exit' : 'leaf';
      hops.push({
        name: grp.name,
        type: grp.type,
        kind,
        delay_ms: grp.delay_ms ?? 0,
        alive: grp.alive,
        dialer_proxy: dp || undefined,
        switchable: isGrp && hasMembers,
      });

      if (isGrp && grp.now) {
        current = grp.now;
        continue;
      }
      if (!isGrp && dp) {
        current = dp;
        continue;
      }
      break;
    }

    // Check if previous group has member_meta for this leaf node
    const prevHop = hops[hops.length - 1];
    const prevGroup = prevHop ? groupByName.get(prevHop.name) : undefined;
    const meta = prevGroup?.member_meta?.[current];
    const dp = (meta?.dialer_proxy ?? '').trim();
    hops.push({
      name: current,
      type: meta?.type ?? '',
      kind: dp ? 'relay_exit' : 'leaf',
      delay_ms: meta?.delay_ms ?? 0,
      alive: meta?.alive ?? prevGroup?.alive ?? true,
      dialer_proxy: dp || undefined,
      switchable: false,
    });
    if (dp) {
      current = dp;
      continue;
    }
    break;
  }

  return hops;
}

export function getEffectiveChain(
  group: ProxyGroup,
  groupByName: ReadonlyMap<string, ProxyGroup>,
): ProxyChainHop[] {
  if (group.resolved_chain && group.resolved_chain.length > 0) {
    return group.resolved_chain;
  }
  return deriveResolvedChainFallback(group, groupByName);
}

export interface ChainCardSummary {
  chain: ProxyChainHop[];
  hasDialerChain: boolean;
  isMultiHop: boolean;
  /** Index of the first hop with `kind === 'relay_exit'` or non-empty `dialer_proxy`. */
  relayBoundaryIndex: number;
  /** Primary exit hop (either `relay_exit` node in a dialer chain, or the final leaf/builtin). */
  exitHop: ProxyChainHop | null;
  /** Final upstream relay leaf when `hasDialerChain` is true. */
  relayLeafHop: ProxyChainHop | null;
  /** First sub-group immediately below root (used for nested `Subgroup › Leaf` display). */
  intermediateGroup: ProxyChainHop | null;
  /** Exact raw path string for `title` tooltip. */
  rawPathTitle: string;
}

export function summarizeChainForCard(
  chain: ProxyChainHop[],
  fallbackNow?: string,
): ChainCardSummary {
  const relayBoundaryIndex = chain.findIndex(
    (h) => h.kind === 'relay_exit' || Boolean(h.dialer_proxy && h.dialer_proxy.trim()),
  );
  const hasDialerChain = relayBoundaryIndex >= 0;
  const isMultiHop = hasDialerChain || chain.length >= 3;

  const exitHop = hasDialerChain
    ? chain[relayBoundaryIndex]
    : chain.length > 1
      ? chain[chain.length - 1]
      : fallbackNow
        ? {
            name: fallbackNow,
            type: '',
            kind: 'leaf' as ProxyChainHopKind,
            delay_ms: 0,
            alive: true,
            switchable: false,
          }
        : null;

  const relayLeafHop =
    hasDialerChain && chain.length > relayBoundaryIndex + 1
      ? chain[chain.length - 1]
      : null;

  const intermediateGroup =
    chain.length >= 3 && chain[1]?.kind === 'group' ? chain[1] : null;

  const rawPathTitle = chain
    .map((h, idx) => {
      if (idx === relayBoundaryIndex && relayBoundaryIndex < chain.length - 1) {
        return `${h.name} ⇄`;
      }
      if (idx < chain.length - 1) {
        return `${h.name} ›`;
      }
      return h.name;
    })
    .join(' ');

  return {
    chain,
    hasDialerChain,
    isMultiHop,
    relayBoundaryIndex,
    exitHop,
    relayLeafHop,
    intermediateGroup,
    rawPathTitle: rawPathTitle || fallbackNow || '',
  };
}

export function isGroupDialerChained(
  group: ProxyGroup,
  groupByName: ReadonlyMap<string, ProxyGroup>,
): boolean {
  if (typeof group.has_dialer_chain === 'boolean') {
    return group.has_dialer_chain;
  }
  const chain = getEffectiveChain(group, groupByName);
  return chain.some((h) => h.kind === 'relay_exit' || Boolean(h.dialer_proxy?.trim()));
}

export function isGroupChained(
  group: ProxyGroup,
  groupByName: ReadonlyMap<string, ProxyGroup>,
): boolean {
  if (group.has_dialer_chain || group.is_chained) {
    return true;
  }
  if (typeof group.has_dialer_chain === 'boolean' && typeof group.is_chained === 'boolean') {
    return false;
  }
  const chain = getEffectiveChain(group, groupByName);
  return chain.length >= 3 || chain.some((h) => h.kind === 'relay_exit' || Boolean(h.dialer_proxy?.trim()));
}
