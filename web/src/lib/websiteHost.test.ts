import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { quickRuleTarget, websiteHost } from './websiteHost.ts';

describe('websiteHost', () => {
  it('keeps the exact hostname and discards all other URL components', () => {
    for (const value of [
      ' LAB.Example.ORG. ', 'lab.example.org:8443/path', 'http://Lab.Example.ORG.:80',
      'HTTPS://Lab.Example.org:443/chat?token=private,abc#fragment', 'lab.example.org?token=private',
    ]) {
      assert.equal(websiteHost(value), 'lab.example.org', value);
      assert.equal(quickRuleTarget('DOMAIN', value), 'lab.example.org', value);
      assert.equal(quickRuleTarget('DOMAIN-SUFFIX', value), 'lab.example.org', value);
    }
    assert.equal(websiteHost('https://例子.测试/路径'), 'xn--fsqu00a.xn--0zwm56d');
  });

  it('rejects credentials, malformed authorities, IPs and ambiguous targets', () => {
    for (const value of [
      '', 'localhost', 'example.org..', 'example.org:', 'example.org:0', 'example.org:65536',
      'https://user:pass@example.org', 'https://@example.org', 'user@example.org',
      'https://example.org\\@other.org', 'https://ex%61mple.org', 'https:///example.org',
      'ftp://example.org', '//example.org', 'https://example.org\n.evil.org', 'ex ample.org',
      'example.org,DIRECT', 'example.org\u200B.evil.org', '-a.example.org', 'a-.example.org',
      'a..example.org', '*.example.org', 'a_b.example.org', 'a'.repeat(64) + '.example.org',
      '127.0.0.1', '127.1', 'https://[::1]', '0x7f000001', 'http://2130706433', '0177.0.0.1', 'a.1-2',
    ]) assert.equal(websiteHost(value), null, value);
  });

  it('keeps non-domain rule input separate from URLs', () => {
    for (const type of ['IP-CIDR', 'DOMAIN-KEYWORD', 'PROCESS-NAME'] as const) {
      for (const value of ['https://lab.example.org/a?key=private', 'example.org/chat', 'example.org#token', 'x,DIRECT', 'x\ny']) {
        assert.equal(quickRuleTarget(type, value), null, value);
      }
    }
    assert.equal(quickRuleTarget('IP-CIDR', '10.0.0.0/8'), '10.0.0.0/8');
    assert.equal(quickRuleTarget('IP-CIDR', '2001:db8::/64'), '2001:db8::/64');
    assert.equal(quickRuleTarget('IP-CIDR', 'abc.de/1'), null);
    assert.equal(quickRuleTarget('IP-CIDR', '10.0.0.0/33'), null);
    assert.equal(quickRuleTarget('PROCESS-NAME', 'My Client.exe'), 'My Client.exe');
    assert.equal(quickRuleTarget('DOMAIN-KEYWORD', 'company'), 'company');
  });
});
