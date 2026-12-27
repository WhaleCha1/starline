// Extract only the authority locally. Never return URL paths, queries or credentials.
export function websiteHost(input: string): string | null {
  const value = input.trim();
  if (!value || /[\s\p{Cc}\p{Cf}\\]/u.test(value)) return null;
  const authority = value.replace(/^https?:\/\//i, '').split(/[/?#]/, 1)[0];
  // Reject empty userinfo too, and escaped host characters that URL would silently decode.
  const match = /^([^:@%]+)(?::([0-9]{1,5}))?$/.exec(authority);
  if (!match || (match[2] && Number(match[2]) === 0)) return null;
  let host: string;
  try {
    host = new URL('https://' + authority).hostname.replace(/\.$/, '');
  } catch {
    return null;
  }
  // URL converts IDNs to ASCII and normalizes abbreviated, octal and hex IPv4.
  if (host.length > 253 || !host.includes('.') || !/[a-z]/.test(host.slice(host.lastIndexOf('.') + 1))) return null;
  const label = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
  return host.split('.').every(part => label.test(part)) ? host : null;
}

export type QuickRuleType = 'DOMAIN-SUFFIX' | 'DOMAIN' | 'DOMAIN-KEYWORD' | 'IP-CIDR' | 'PROCESS-NAME';

export function quickRuleTarget(type: QuickRuleType, input: string): string | null {
  if (type === 'DOMAIN' || type === 'DOMAIN-SUFFIX') return websiteHost(input);
  const value = input.trim();
  if (!value || /[,\p{Cc}\p{Cf}]/u.test(value)) return null;
  // Only a network prefix may contain a slash. A URL in another field must
  // never make its way into a rule, even when the scheme was omitted.
  if (type === 'IP-CIDR') {
    const prefix = /^([a-f0-9:.]+)\/(\d{1,3})$/i.exec(value);
    if (!prefix) return null;
    const [, ip, bits] = prefix;
    if (ip.includes(':')) {
      return Number(bits) <= 128 && URL.canParse('http://[' + ip + ']') ? value : null;
    }
    const parts = ip.split('.');
    const octet = (part: string) => /^(0|[1-9]\d{0,2})$/.test(part) && Number(part) <= 255;
    return Number(bits) <= 32 && parts.length === 4 && parts.every(octet) ? value : null;
  }
  return /[:/\\?#@]/.test(value) ? null : value;
}
