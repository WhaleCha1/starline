import type { RuleEntry, RuleSourceLayer, RuleTemplateConfig } from '../../types';
import type { BadgeTone } from '../../components/ui';
import { normalizeRuleType } from '../../lib/rules';

export const REDACTED_ADDR_RE = /\[(?:IP|IPv6|REDACTED)\](?:\/\d+)?/i;

export const SOURCE_LAYER_ORDER: ReadonlyArray<RuleSourceLayer> = [
  'global',
  'profile_override',
  'managed_patch',
  'managed_ruleset',
  'profile_base',
];

export const DEFAULT_TEMPLATE_CONFIG: RuleTemplateConfig = {
  enable_ai: true,
  enable_dev: true,
  enable_streaming: true,
  enable_im: true,
  enable_ads_block: true,
  enable_china_direct: true,
  ruleset_mirror: 'jsdelivr',
};

const RULE_TYPE_HINTS: Record<string, { zh: string; en: string }> = {
  Domain: { zh: '精确匹配完整域名', en: 'Exact full domain match' },
  DomainSuffix: { zh: '匹配该域名及其所有子域名', en: 'Matches domain and all subdomains' },
  DomainKeyword: { zh: '匹配域名中包含指定关键词的请求', en: 'Matches domains containing keyword' },
  DomainRegex: { zh: '使用正则表达式匹配域名', en: 'Matches domain with regular expression' },
  RuleSet: { zh: '引用外部规则集（Rule Provider）中的条目', en: 'References an external rule provider' },
  GeoIP: { zh: '按目标 IP 所属国家/地区数据库匹配', en: 'Matches destination IP country/region' },
  GeoSite: { zh: '按域名分类数据库（GeoSite）匹配', en: 'Matches GeoSite domain category' },
  IPCIDR: { zh: '按 IPv4 网段（CIDR）匹配目标地址', en: 'Matches destination IPv4 CIDR' },
  IPCIDR6: { zh: '按 IPv6 网段（CIDR）匹配目标地址', en: 'Matches destination IPv6 CIDR' },
  SrcIPCIDR: { zh: '按来源客户端 IP 网段匹配', en: 'Matches source client IP CIDR' },
  ProcessName: { zh: '按发起连接的本地进程名匹配', en: 'Matches originating local process name' },
  ProcessPath: { zh: '按发起连接的本地进程完整路径匹配', en: 'Matches full local process path' },
  DstPort: { zh: '按目标端口号或端口范围匹配', en: 'Matches destination port or range' },
  SrcPort: { zh: '按来源端口号匹配', en: 'Matches source port' },
  Network: { zh: '按传输层协议（tcp / udp）匹配', en: 'Matches transport protocol (tcp / udp)' },
  InType: { zh: '按入站监听类型匹配', en: 'Matches inbound listener type' },
  AND: { zh: '逻辑与：所有子条件同时满足才命中', en: 'Logical AND: all conditions must match' },
  OR: { zh: '逻辑或：任一子条件满足即命中', en: 'Logical OR: any condition matches' },
  NOT: { zh: '逻辑非：子条件不满足时命中', en: 'Logical NOT: matches when negated' },
  Match: { zh: '兜底规则：前面规则均未命中时生效', en: 'Fallback rule when no prior rule matched' },
};

export function getRuleTypeHint(type: string, locale: string): string {
  const exact = RULE_TYPE_HINTS[type];
  if (exact) return locale === 'en-US' ? exact.en : exact.zh;
  const lower = type.toLowerCase();
  for (const [k, v] of Object.entries(RULE_TYPE_HINTS)) {
    if (k.toLowerCase() === lower) return locale === 'en-US' ? v.en : v.zh;
  }
  return locale === 'en-US' ? `Rule type: ${type}` : `规则类型：${type}`;
}

export function ruleMatchesProvider(r: RuleEntry, providerName: string): boolean {
  const pf = providerName.trim().toLowerCase();
  if (!pf) return true;
  const payloadLower = (r.payload ?? '').toLowerCase();
  const typeLower = normalizeRuleType(r.type);
  if (typeLower === 'ruleset') {
    return payloadLower === pf || payloadLower.startsWith(`${pf},`);
  }
  if (typeLower === 'and' || typeLower === 'or' || typeLower === 'not') {
    return payloadLower.includes(pf);
  }
  return false;
}

export function templateConfigEqual(a: RuleTemplateConfig, b: RuleTemplateConfig): boolean {
  return (
    a.enable_ai === b.enable_ai &&
    a.enable_dev === b.enable_dev &&
    a.enable_streaming === b.enable_streaming &&
    a.enable_im === b.enable_im &&
    a.enable_ads_block === b.enable_ads_block &&
    a.enable_china_direct === b.enable_china_direct &&
    a.ruleset_mirror === b.ruleset_mirror
  );
}

export function actionBadgeTone(action: string): BadgeTone {
  const upper = action.trim().toUpperCase();
  if (upper === 'DIRECT') return 'ok';
  if (upper === 'REJECT' || upper === 'REJECT-DROP') return 'err';
  if (!upper) return 'neutral';
  return 'accent';
}
