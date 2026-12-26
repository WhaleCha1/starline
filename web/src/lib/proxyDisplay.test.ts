import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import type { ProxyGroup } from '../types';
import {
  buildProxyMemberRows,
  deriveResolvedChainFallback,
  formatGroupTypeLabel,
  getEffectiveChain,
  isGroupChained,
  isGroupDialerChained,
  parseProxyLabel,
  parseProxyLabelWithMeta,
  summarizeChainForCard,
} from './proxyDisplay.ts';

function makeGroup(overrides: Partial<ProxyGroup>): ProxyGroup {
  return {
    name: 'Group',
    type: 'Selector',
    now: '',
    all: [],
    alive: true,
    delay_ms: 0,
    history: [],
    ...overrides,
  };
}

describe('lib/proxyDisplay.ts', () => {
  it('parses each displayed name once, preserving numeric order and pinned tie breaks', () => {
    let labelReads = 0;
    const meta = (cleanName: string) => ({
      type: 'ss', alive: true, delay_ms: 10, is_group: false,
      get clean_name() { labelReads++; return cleanName; },
    });
    const group = makeGroup({
      all: ['a', 'b', 'c', 'd', '日本JP-10', '日本JP-2'],
      member_meta: { a: meta('Node 10'), b: meta('Node 2'), c: meta('node 2'), d: meta('Node 1') },
    });
    const options = {
      pinned: ['a', 'c', 'b'], pinnedOnly: false, sortMode: 'name' as const,
      hideUnavailable: false, nodeDelays: {},
    };
    const rows = buildProxyMemberRows(group, options);
    assert.equal(labelReads, 4);
    assert.deepEqual(rows.slice(0, 3).map((r) => r.rawMember), ['c', 'b', 'a']);
    assert.deepEqual(rows.filter((r) => !r.isFav).map((r) => r.parsed.cleanName),
      ['Node 1', '日本-10', '日本-2'].sort((a, b) =>
        a.localeCompare(b, undefined, { numeric: true, sensitivity: 'base' })));
    const pins = buildProxyMemberRows(group, { ...options, pinnedOnly: true, sortMode: 'original' });
    assert.deepEqual(pins.map((r) => r.rawMember), ['a', 'c', 'b']);
    assert.equal(labelReads, 7);
    assert.deepEqual(group.all, ['a', 'b', 'c', 'd', '日本JP-10', '日本JP-2']);
  });

  it('uses measured delays ahead of metadata and keeps selected, group and builtin rows', () => {
    const dead = { type: 'ss', alive: false, delay_ms: 0, is_group: false };
    const group = makeGroup({
      now: 'current',
      all: ['current', 'DIRECT', 'offline', 'subgroup', 'slow', 'fast', 'unknown'],
      member_meta: {
        current: dead, DIRECT: dead, offline: dead, subgroup: { ...dead, is_group: true },
        slow: { ...dead, alive: true, delay_ms: 10 }, fast: dead,
      },
    });
    const rows = buildProxyMemberRows(group, {
      pinned: [], pinnedOnly: false, hideUnavailable: true, sortMode: 'delay',
      nodeDelays: {
        'Group::fast': { delay_ms: 5, alive: true },
        'Group::current': { delay_ms: 99, alive: false },
      },
    });
    assert.deepEqual(rows.map((row) => row.rawMember), ['fast', 'slow', 'current', 'DIRECT', 'subgroup', 'unknown']);
    assert.deepEqual(rows.map((row) => row.displayDelayMs), [5, 10, 0, 0, 0, 0]);
    assert.equal(rows[2].showTimeout, true);
  });

  it('parses noisy proxy labels into region, provider, multiplier, protocol, and clean name', () => {
    const parsed = parseProxyLabel('🇬🇧 [VIP] 英国GB-01 0.5x HY2');
    assert.equal(parsed.raw, '🇬🇧 [VIP] 英国GB-01 0.5x HY2');
    assert.equal(parsed.regionCode, 'UK');
    assert.equal(parsed.providerTag, 'VIP');
    assert.equal(parsed.multiplier, '0.5x');
    assert.equal(parsed.protocol, 'HY2');
    assert.equal(parsed.cleanName, '英国-01');

    const jp = parseProxyLabel('日本JP-02', 'anytls');
    assert.equal(jp.regionCode, 'JP');
    assert.equal(jp.protocol, 'AnyTLS');
    assert.equal(jp.cleanName, '日本-02');

    const cjkMult = parseProxyLabel('新加坡SG 1.5倍 [VLESS]');
    assert.equal(cjkMult.regionCode, 'SG');
    assert.equal(cjkMult.multiplier, '1.5x');
    assert.equal(cjkMult.protocol, 'VLESS');
    assert.equal(cjkMult.cleanName, '新加坡');

    const builtin = parseProxyLabel('direct');
    assert.equal(builtin.isBuiltin, true);
    assert.equal(builtin.cleanName, 'DIRECT');
  });

  it('prefers backend normalized metadata in parseProxyLabelWithMeta and falls back cleanly', () => {
    const withMeta = parseProxyLabelWithMeta('🇺🇸 raw node', {
      clean_name: 'US Clean',
      provider_tag: 'Main',
      region_code: 'US',
      protocol: 'hysteria2',
      multiplier: '2x',
      is_info_node: true,
    });
    assert.equal(withMeta.cleanName, 'US Clean');
    assert.equal(withMeta.providerTag, 'Main');
    assert.equal(withMeta.regionCode, 'US');
    assert.equal(withMeta.protocol, 'HY2');
    assert.equal(withMeta.multiplier, '2x');
    assert.equal(withMeta.isInfoNode, true);

    const fallback = parseProxyLabelWithMeta('🇭🇰 香港HK-03', { type: 'trojan', is_info_node: true });
    assert.equal(fallback.regionCode, 'HK');
    assert.equal(fallback.protocol, 'Trojan');
    assert.equal(fallback.isInfoNode, true);
  });

  it('localizes group type labels', () => {
    assert.equal(formatGroupTypeLabel('Selector', 'zh-CN'), '手动');
    assert.equal(formatGroupTypeLabel('Selector', 'en-US'), 'Manual');
    assert.equal(formatGroupTypeLabel('URLTest', 'en-US'), 'Auto');
    assert.equal(formatGroupTypeLabel('Fallback', 'zh-CN'), '容灾');
    assert.equal(formatGroupTypeLabel('LoadBalance', 'en-US'), 'Balance');
    assert.equal(formatGroupTypeLabel('Relay', 'zh-CN'), '链式');
  });

  it('resolves nested and dialer-proxy chains safely with loop and depth caps', () => {
    const leafExit = makeGroup({
      name: 'Exit-US',
      type: 'VLESS',
      dialer_proxy: 'Relay-HK',
      delay_ms: 120,
    });
    const relayLeaf = makeGroup({ name: 'Relay-HK', type: 'SS', delay_ms: 45 });
    const sub = makeGroup({ name: 'Auto-US', type: 'URLTest', now: 'Exit-US', all: ['Exit-US'] });
    const root = makeGroup({ name: 'AI', type: 'Selector', now: 'Auto-US', all: ['Auto-US'] });
    const byName = new Map([root, sub, leafExit, relayLeaf].map((g) => [g.name, g]));

    const chain = getEffectiveChain(root, byName);
    assert.deepEqual(
      chain.map((h) => [h.name, h.kind]),
      [
        ['AI', 'group'],
        ['Auto-US', 'group'],
        ['Exit-US', 'relay_exit'],
        ['Relay-HK', 'leaf'],
      ],
    );
    assert.equal(isGroupDialerChained(root, byName), true);
    assert.equal(isGroupChained(root, byName), true);

    const summary = summarizeChainForCard(chain);
    assert.equal(summary.hasDialerChain, true);
    assert.equal(summary.relayBoundaryIndex, 2);
    assert.equal(summary.exitHop?.name, 'Exit-US');
    assert.equal(summary.relayLeafHop?.name, 'Relay-HK');
    assert.equal(summary.intermediateGroup?.name, 'Auto-US');
    assert.equal(summary.rawPathTitle, 'AI › Auto-US › Exit-US ⇄ Relay-HK');

    // Cycle protection: A -> B -> A must terminate cleanly.
    const a = makeGroup({ name: 'A', now: 'B', all: ['B'] });
    const b = makeGroup({ name: 'B', now: 'A', all: ['A'] });
    const cyclic = deriveResolvedChainFallback(a, new Map([['A', a], ['B', b]]));
    assert.deepEqual(cyclic.map((h) => h.name), ['A', 'B']);

    // Depth cap protection (MAX_CHAIN_DEPTH = 16).
    const deepGroups = new Map<string, ProxyGroup>();
    for (let i = 0; i < 25; i += 1) {
      deepGroups.set(
        `G${i}`,
        makeGroup({ name: `G${i}`, now: `G${i + 1}`, all: [`G${i + 1}`] }),
      );
    }
    const deepChain = deriveResolvedChainFallback(deepGroups.get('G0')!, deepGroups);
    assert.equal(deepChain.length, 16);

    // Backend resolved_chain takes precedence when present.
    const withBackend = makeGroup({
      name: 'Root',
      now: 'Auto-US',
      all: ['Auto-US'],
      resolved_chain: [
        { name: 'Root', type: 'Selector', kind: 'group', delay_ms: 0, alive: true, switchable: true },
        { name: 'DIRECT', type: 'DIRECT', kind: 'builtin', delay_ms: 0, alive: true, switchable: false },
      ],
    });
    assert.deepEqual(getEffectiveChain(withBackend, byName).map((h) => h.name), ['Root', 'DIRECT']);
  });
});
