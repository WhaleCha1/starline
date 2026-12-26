import assert from 'node:assert/strict';
import { afterEach, describe, it } from 'node:test';
import { onlineManager, QueryObserver } from '@tanstack/react-query';
import { pageQueryClient as client, pageReadOptions } from './pageQuery.ts';

describe('page queries', () => {
  afterEach(() => {
    client.clear();
    onlineManager.setOnline(true);
  });

  it('does not start hidden or inactive reads, and aborts when the last observer detaches', () => {
    const signals: AbortSignal[] = [];
    const options = {
      queryKey: ['histogram', '24h', 'proxy'],
      interval: 10_000,
      read: (signal: AbortSignal) => {
        signals.push(signal);
        return new Promise(() => {});
      },
    };
    for (const [visible, enabled] of [[true, false], [false, true]]) {
      const dormant = pageReadOptions({ ...options, enabled }, visible);
      assert.equal(dormant.subscribed, false);
      const observer = new QueryObserver(client, dormant);
      observer.subscribe(() => {})();
      assert.equal(signals.length, 0);
    }
    const live = pageReadOptions(options, true);
    const first = new QueryObserver(client, live).subscribe(() => {});
    const second = new QueryObserver(client, live).subscribe(() => {});
    assert.equal(signals.length, 1);
    first();
    assert.equal(signals[0].aborted, false);
    second();
    assert.equal(signals[0].aborted, true);
  });

  it('reuses fresh snapshots, including offline, and invalidates only the selected key', async () => {
    onlineManager.setOnline(false);
    let reads = 0;
    const options = pageReadOptions({
      queryKey: ['overview', '24h'],
      interval: 6_000,
      read: async () => ++reads,
    }, true);
    assert.equal(await client.fetchQuery(options), 1);
    assert.equal(await client.fetchQuery(options), 1);
    await client.invalidateQueries({ queryKey: options.queryKey, exact: true });
    assert.equal(await client.fetchQuery(options), 2);
    assert.equal(client.getQueryData(['overview', '7d']), undefined);
  });

  it('never shows the previous selection while waiting for replay and never polls replay', async () => {
    const live = pageReadOptions({
      queryKey: ['routing', 'live', { group: 'A' }],
      interval: 2_500,
      read: async () => 'A',
    }, true);
    const replay = pageReadOptions({
      queryKey: ['routing', 'replay', { group: 'B', date: '2026-12-25' }],
      interval: false,
      read: async () => 'B',
    }, true);
    await client.fetchQuery(live);
    const observer = new QueryObserver(client, live);
    assert.equal(observer.getCurrentResult().data, 'A');
    observer.setOptions(replay);
    assert.equal(observer.getCurrentResult().data, undefined);
    assert.equal(replay.refetchInterval, false);
    assert.equal(replay.refetchOnWindowFocus, false);
    assert.equal(await client.fetchQuery(replay), 'B');
  });
});
