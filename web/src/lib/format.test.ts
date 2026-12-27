import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  cjkVisualLength,
  connectionTransport,
  formatCloseReasonSubtitle,
  formatBytes,
  formatDelay,
  formatDuration,
  formatInlineDurationTokens,
  formatPct,
  isIpLiteral,
  isTrueIdleCliff,
  resolveCloseReason,
  resolveDelayHealth,
  resolveHonestSurvival,
  resolveSurvivalDisplay,
  safeHttpUrl,
  sanitizeHint,
  truncateCjk,
} from './format.ts';

describe('lib/format.ts', () => {
  it('formats durations, bytes, delays, and percentages consistently', () => {
    assert.equal(formatDuration(null), '—');
    assert.equal(formatDuration(-1), '—');
    assert.equal(formatDuration(4500), '4.5s');
    assert.equal(formatDuration(10_000), '10s');
    assert.equal(formatDuration(60_000), '1m');
    assert.equal(formatDuration(90_000), '1m 30s');
    assert.equal(formatDuration(3_600_000), '1h');
    assert.equal(formatDuration(3_660_000), '1h 1m');

    assert.equal(formatBytes(0), '0 B');
    assert.equal(formatBytes(512), '512 B');
    assert.equal(formatBytes(1024), '1.00 KB');
    assert.equal(formatBytes(1015 * 1024 * 1024), '0.99 GB');

    assert.equal(formatDelay(0), '—');
    assert.equal(formatDelay(123.6), '124 ms');
    assert.equal(formatPct(0), '0%');
    assert.equal(formatPct(99.96), '100%');
    assert.equal(formatPct(84.24), '84.2%');
    assert.equal(formatInlineDurationTokens('dur=90984ms idle=57064ms fast=420ms'), 'dur=1m 31s idle=57s fast=420ms');
  });

  it('matches backend delay health thresholds', () => {
    assert.equal(resolveDelayHealth(undefined, false, 50), 'err');
    assert.equal(resolveDelayHealth(undefined, true, 0), 'unknown');
    assert.equal(resolveDelayHealth(undefined, true, 299), 'ok');
    assert.equal(resolveDelayHealth(undefined, true, 300), 'warn');
    assert.equal(resolveDelayHealth(undefined, true, 600), 'warn');
    assert.equal(resolveDelayHealth(undefined, true, 601), 'err');
    // Explicit backend classification wins.
    assert.equal(resolveDelayHealth('ok', false, 9999), 'ok');
  });

  it('distinguishes insufficient long-conn denominator from true low survival', () => {
    const empty = resolveSurvivalDisplay(0, 12, { longConnSampleCount: 0, shortConnCount: 12 });
    assert.equal(empty.sufficient, false);
    assert.equal(empty.compactLabel, '—');
    assert.equal(empty.barPct, 0);
    assert.match(empty.tooltip, /12/);

    const lowN = resolveSurvivalDisplay(50, 2, { longConnSampleCount: 2, longConnSurvivalPct: 50 });
    assert.equal(lowN.sufficient, false);
    assert.equal(lowN.compactLabel, '— n=2');

    const legacyZero = resolveSurvivalDisplay(0, undefined);
    assert.equal(legacyZero.sufficient, false);
    assert.equal(legacyZero.textClass, 'text-text-faint');

    const ok = resolveHonestSurvival({
      over_60s_survival_pct: 20,
      long_conn_sample_count: 10,
      long_conn_survival_pct: 90,
      short_conn_count: 30,
    });
    assert.equal(ok.sufficient, true);
    assert.equal(ok.compactLabel, '90.0%');
    assert.equal(ok.barClass, 'bg-ok');

    const warn = resolveSurvivalDisplay(65, 8);
    assert.equal(warn.barClass, 'bg-warn');

    const err = resolveSurvivalDisplay(35, 8);
    assert.equal(err.barClass, 'bg-err');
  });

  it('classifies true idle cliffs and close reasons accurately', () => {
    assert.equal(
      isTrueIdleCliff({ chain: ['DIRECT'], cliff_bucket: '59s', idle_ms: 50_000 }),
      false,
    );
    assert.equal(
      isTrueIdleCliff({ chain: ['REJECT'], cliff_bucket: '89s', idle_ms: 60_000 }),
      false,
    );
    assert.equal(
      isTrueIdleCliff({ chain: ['Proxy', 'HK-01'], cliff_bucket: '59s', idle_ms: 39_999 }),
      false,
    );
    assert.equal(
      isTrueIdleCliff({ chain: ['Proxy', 'HK-01'], cliff_bucket: '59s', idle_ms: 40_000 }),
      true,
    );
    assert.equal(
      isTrueIdleCliff({ chain: ['Proxy', 'HK-01'], duration_ms: 90_000, idle_ms: 44_999 }),
      false,
    );
    assert.equal(
      isTrueIdleCliff({ chain: ['Proxy', 'HK-01'], duration_ms: 90_000, idle_ms: 45_000 }),
      true,
    );

    assert.equal(
      resolveCloseReason({ chain: ['Proxy', 'HK-01'], cliff_bucket: '59s', idle_ms: 45_000 }),
      'suspected_timeout',
    );
    assert.equal(
      resolveCloseReason({ chain: ['Proxy', 'HK-01'], cliff_bucket: '89s', idle_ms: 50_000 }),
      'idle_recycle',
    );
    assert.equal(
      resolveCloseReason({
        chain: ['Proxy', 'HK-01'],
        cliff_bucket: '89s',
        idle_ms: 50_000,
        correlated_error: true,
      }),
      'anomaly_drop',
    );
    assert.equal(
      resolveCloseReason({
        close_reason: 'normal',
        chain: ['Proxy', 'HK-01'],
        cliff_bucket: '59s',
        idle_ms: 50_000,
      }),
      'normal',
    );
  });

  it('keeps uncertain idle timeouts separate from client errors', () => {
    const evidence = { chain: ['Proxy'], cliff_bucket: '59s', idle_before_close_ms: 60_000 };
    assert.equal(resolveCloseReason(evidence), 'suspected_timeout');
    assert.equal(resolveCloseReason({ ...evidence, correlated_error: true }), 'anomaly_drop');
    assert.equal(resolveCloseReason({ close_reason: 'suspected_timeout' }), 'suspected_timeout');
    assert.match(formatCloseReasonSubtitle('suspected_timeout', {}, 'en-US'), /No matching client error/);
    assert.match(formatCloseReasonSubtitle('suspected_timeout', {}, 'zh-CN'), /未找到关联/);
  });

  it('only treats collector-confirmed transport as separate traffic', () => {
    assert.equal(isIpLiteral('1.1.1.1'), true);
    assert.equal(isIpLiteral('[2606:4700:4700::1111]'), true);
    assert.equal(isIpLiteral('api.example.com'), false);
    assert.equal(connectionTransport({ chain: ['COMPATIBLE'] }), 'compatible');
    assert.equal(connectionTransport({ chain: ['Proxy', 'HK-01'] }), null);
    assert.equal(connectionTransport({ is_transport: true, chain: ['COMPATIBLE'] }), 'transport');
    assert.equal(connectionTransport({ is_transport: true }), 'transport');
  });

  it('guards safeHttpUrl, redacts hints, and measures/truncates CJK width', () => {
    assert.equal(safeHttpUrl('https://board.zash.run.place/'), 'https://board.zash.run.place/');
    assert.equal(safeHttpUrl('http://127.0.0.1:9090/ui'), 'http://127.0.0.1:9090/ui');
    assert.equal(safeHttpUrl('javascript:alert(1)'), '');
    assert.equal(safeHttpUrl('data:text/html,<script>'), '');
    assert.equal(safeHttpUrl('file:///etc/passwd'), '');
    assert.equal(safeHttpUrl('not a url'), '');

    assert.equal(
      sanitizeHint('Authorization: Bearer abc.def-123 /cfg/sub-deadbeef.yaml?token=secret&secret=xyz'),
      'Authorization: Bearer [REDACTED] /cfg/sub-[REDACTED].yaml?token=[REDACTED]&secret=[REDACTED]',
    );

    assert.equal(cjkVisualLength('香港HK'), 6);
    assert.equal(truncateCjk('香港HK-01', 5), '香港…');
    assert.equal(truncateCjk('HK', 4), 'HK');
  });
});
