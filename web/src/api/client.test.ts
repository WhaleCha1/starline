import assert from 'node:assert/strict';
import { afterEach, beforeEach, describe, it } from 'node:test';
import { createLogFeed } from '../lib/logFeed.ts';
import { getKernelSetup, installKernel } from './kernelSetup.ts';
import type { LogEnvelope, LogsResponse } from '../types';
import {
  ApiError,
  EventStream,
  LogStream,
  fetchJson,
  fetchJsonWithMeta,
  fetchSessionToken,
  resetCsrfToken,
} from './client.ts';

interface Listener {
  (ev: MessageEvent<string> | Event): void;
}

class MockEventSource {
  static instances: MockEventSource[] = [];
  url: string;
  withCredentials: boolean;
  closed = false;
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent<string>) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  private listeners = new Map<string, Listener[]>();

  constructor(url: string, init?: { withCredentials?: boolean }) {
    this.url = url;
    this.withCredentials = Boolean(init?.withCredentials);
    MockEventSource.instances.push(this);
  }

  addEventListener(type: string, fn: Listener): void {
    const arr = this.listeners.get(type) ?? [];
    arr.push(fn);
    this.listeners.set(type, arr);
  }

  emit(type: string, data: string, lastEventId = ''): void {
    const ev = { data, lastEventId } as MessageEvent<string>;
    if (type === 'message' && this.onmessage) {
      this.onmessage(ev);
    }
    for (const fn of this.listeners.get(type) ?? []) {
      fn(ev);
    }
  }

  triggerError(): void {
    this.onerror?.(new Event('error'));
  }

  close(): void {
    this.closed = true;
  }
}

const originalFetch = globalThis.fetch;
const originalEventSource = globalThis.EventSource;

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  });
}

describe('api/client.ts', () => {
  beforeEach(() => {
    resetCsrfToken();
    MockEventSource.instances = [];
    globalThis.EventSource = MockEventSource as unknown as typeof EventSource;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    globalThis.EventSource = originalEventSource;
    resetCsrfToken();
  });

  it('checks the kernel without mutation and sends explicit JSON or raw ZIP installs with CSRF', async () => {
    const calls: Request[] = [];
    globalThis.fetch = async (url, init) => {
      if (url === '/api/session') return jsonResponse({ csrf_token: 'kernel-token' });
      calls.push(new Request(new URL(String(url), 'http://localhost'), init));
      return jsonResponse({ state: calls.length === 1 ? 'missing' : 'ready' });
    };
    const { signal } = new AbortController();
    assert.equal((await getKernelSetup(signal)).state, 'missing');
    assert.equal(calls.length, 1);
    assert.equal(calls[0].method, 'GET');
    assert.equal(new URL(calls[0].url).pathname, '/api/kernel/setup');

    const archive = new File([new Uint8Array([80, 75, 3, 4, 255])], 'test.zip');
    assert.equal((await installKernel(signal)).state, 'ready');
    assert.equal((await installKernel(signal, archive)).state, 'ready');
    for (const request of calls.slice(1)) {
      assert.equal(new URL(request.url).pathname, '/api/kernel/install');
      assert.equal(request.method, 'POST');
      assert.equal(request.headers.get('X-Starline-CSRF'), 'kernel-token');
    }
    assert.equal(calls[1].headers.get('Content-Type'), 'application/json');
    assert.equal(await calls[1].text(), '{}');
    assert.equal(calls[2].headers.get('Content-Type'), 'application/zip');
    assert.deepEqual(await calls[2].arrayBuffer(), await archive.arrayBuffer());
  });

  it('[W1-6] resetCsrfToken clears in-flight /api/session promise after 401', async () => {
    let calls = 0;
    let resolveFirst!: (res: Response) => void;

    globalThis.fetch = (async () => {
      calls += 1;
      if (calls === 1) {
        return new Promise<Response>((resolve) => {
          resolveFirst = resolve;
        });
      }
      return jsonResponse({ csrf_token: 'fresh-tok-2' });
    }) as typeof fetch;

    const first = fetchSessionToken(false);
    // Simulate a 401 invalidating the session while #1 is still in flight.
    resetCsrfToken();

    const second = fetchSessionToken(false);
    resolveFirst(jsonResponse({ csrf_token: 'stale-tok-1' }));

    const [t1, t2] = await Promise.all([first, second]);
    assert.equal(calls, 2);
    assert.equal(t1, 'stale-tok-1');
    assert.equal(t2, 'fresh-tok-2');

    // Subsequent cached read must retain fresh-tok-2, not stale-tok-1.
    assert.equal(await fetchSessionToken(false), 'fresh-tok-2');
    assert.equal(calls, 2);
  });

  it('coalesces concurrent 403 CSRF rotation refreshes onto a single /api/session call', async () => {
    let sessionCalls = 0;
    let mutationCalls = 0;

    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      if (url === '/api/session') {
        sessionCalls += 1;
        await new Promise((r) => setTimeout(r, 10));
        return jsonResponse({ csrf_token: sessionCalls === 1 ? 'tok-old' : 'tok-new' });
      }
      mutationCalls += 1;
      const csrf = new Headers(init?.headers).get('X-Starline-CSRF');
      if (csrf === 'tok-old') {
        return jsonResponse({ error: 'csrf mismatch' }, 403);
      }
      assert.equal(csrf, 'tok-new');
      return jsonResponse({ ok: true, url });
    }) as typeof fetch;

    const [a, b] = await Promise.all([
      fetchJson<{ ok: boolean }>('/api/mode', { method: 'PUT', body: '{}' }),
      fetchJson<{ ok: boolean }>('/api/tun', { method: 'POST', body: '{}' }),
    ]);

    assert.equal(a.ok, true);
    assert.equal(b.ok, true);
    assert.equal(sessionCalls, 2); // 1 initial + 1 coalesced refresh
    assert.equal(mutationCalls, 4); // 2 initial 403s + 2 retries
  });

  it('skips 403 retry when AbortSignal is already aborted and extracts error_summary/code', async () => {
    const ctrl = new AbortController();
    let mutationCalls = 0;

    globalThis.fetch = (async (input: string | URL | Request) => {
      const url = String(input);
      if (url === '/api/session') {
        return jsonResponse({ csrf_token: 'tok-1' });
      }
      mutationCalls += 1;
      ctrl.abort();
      return jsonResponse({ error: 'csrf expired' }, 403);
    }) as typeof fetch;

    await assert.rejects(
      () => fetchJson('/api/mode', { method: 'PUT', body: '{}', signal: ctrl.signal }),
      (err: unknown) => err instanceof Error && err.name === 'AbortError',
    );
    assert.equal(mutationCalls, 1);

    globalThis.fetch = (async () =>
      jsonResponse({ error_summary: 'preflight failed', code: 'check_failed' }, 409)) as typeof fetch;

    await assert.rejects(
      () => fetchJson('/api/config/publish', { method: 'POST', body: '{}' }),
      (err: unknown) =>
        err instanceof ApiError &&
        err.status === 409 &&
        err.code === 'check_failed' &&
        err.message === 'preflight failed',
    );
  });

  it('preserves Headers instance, forwards If-Match, and captures ETag in fetchJsonWithMeta', async () => {
    let seenCustom = '';
    let seenIfMatch = '';

    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input);
      if (url === '/api/session') {
        return jsonResponse({ csrf_token: 'tok-etag' });
      }
      const hdrs = new Headers(init?.headers);
      seenCustom = hdrs.get('X-Custom') ?? '';
      seenIfMatch = hdrs.get('If-Match') ?? '';
      return jsonResponse({ ok: true }, 200, { ETag: 'W/"v2"' });
    }) as typeof fetch;

    const reqHeaders = new Headers({ 'X-Custom': 'yes', 'If-Match': 'W/"v1"' });
    const res = await fetchJsonWithMeta<{ ok: boolean }>('/api/profiles/p1/overrides', {
      method: 'PUT',
      headers: reqHeaders,
      body: '{}',
    });

    assert.equal(seenCustom, 'yes');
    assert.equal(seenIfMatch, 'W/"v1"');
    assert.equal(res.etag, 'W/"v2"');
    assert.equal(res.data.ok, true);
  });

  it('[FEARCH-1] EventStream handles stale_cursor, replay_gap, and downward snapshot reset', () => {
    const dropped: number[] = [];
    const es = new EventStream({
      since_id: 500,
      onEvent: () => {},
      onDropped: (count) => dropped.push(count),
    });

    es.start();
    assert.equal(MockEventSource.instances.length, 1);
    const sock1 = MockEventSource.instances[0];
    assert.equal(sock1.url, '/api/events?since_id=500');

    // Server restarts with lower cursor (snapID=3).
    sock1.emit('dropped', JSON.stringify({ reason: 'stale_cursor', since_id: 500, last_id: 3 }));
    assert.deepEqual(dropped, [1]);

    // Closing and restarting should reconnect from ?since_id=3, not 500.
    es.close();
    es.start();
    const sock2 = MockEventSource.instances[1];
    assert.equal(sock2.url, '/api/events?since_id=3');

    // replay_gap without dropped_count must still notify onDropped.
    sock2.emit('dropped', JSON.stringify({ reason: 'replay_gap', since_id: 3, last_id: 9 }));
    assert.deepEqual(dropped, [1, 1]);

    // Snapshot with lower ID resets downward even without stale_cursor frame.
    sock2.emit('snapshot', JSON.stringify({ id: 2, ts: '2026-01-01T00:00:00Z', data: {} }), '2');
    es.close();
    es.start();
    assert.equal(MockEventSource.instances[2].url, '/api/events?since_id=2');
    es.close();
  });

  it('batches bursts, bounds paused logs and drops pending work on clear, reset and dispose', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    let shown: LogEnvelope[] = [];
    let deliveries = 0;
    let overflow = 0;
    let dropUpdates = 0;
    const feed = createLogFeed({
      load: async () => ({ logs: [] }),
      onEntries: (rows) => { shown = rows; deliveries++; },
      onDropped: (count) => { overflow = count; dropUpdates++; },
      onStatus: () => {},
    });
    await feed.start(true);
    const emit = (id: number) => MockEventSource.instances.at(-1)!.emit(
      'message', JSON.stringify({ id, message: String(id), level: 'info' }),
    );
    for (let i = 1; i <= 10_001; i++) emit(i);
    assert.equal(deliveries, 0);
    t.mock.timers.tick(100);
    assert.equal(deliveries, 1);
    assert.deepEqual(shown.map((row) => row.id), Array.from({ length: 2000 }, (_, i) => 8002 + i));
    emit(10_002);
    feed.setPaused(true);
    assert.equal(shown.at(-1)?.id, 10_002);
    const beforePause = dropUpdates;
    for (let i = 10_003; i <= 11_106; i++) emit(i);
    t.mock.timers.tick(100);
    assert.equal(deliveries, 2);
    assert.equal(dropUpdates, beforePause + 1);
    assert.equal(overflow, 604);
    feed.setPaused(false);
    assert.equal(shown.length, 2000);
    assert.equal(shown.at(-501)?.id, 10_002);
    assert.equal(shown.at(-500)?.id, 10_607);
    assert.equal(shown.at(-1)?.id, 11_106);

    const beforeServerDrops = dropUpdates;
    for (let i = 1; i <= 10; i++) {
      MockEventSource.instances[0].emit('dropped', JSON.stringify({ reason: 'overflow', dropped_count: i }));
    }
    t.mock.timers.tick(100);
    assert.equal(dropUpdates, beforeServerDrops + 1);
    assert.equal(overflow, 614);

    emit(11_107);
    feed.clear();
    feed.setVisible(false);
    feed.setVisible(true);
    const resumed = MockEventSource.instances.at(-1)!;
    assert.equal(resumed.url, '/api/logs/stream?since_id=11107');
    t.mock.timers.tick(100);
    assert.deepEqual(shown, []);
    emit(11_108);
    resumed.emit('dropped', JSON.stringify({ reason: 'stale_cursor', last_id: 0 }));
    emit(1);
    t.mock.timers.tick(100);
    assert.deepEqual(shown.map((row) => row.id), [1]);
    emit(2);
    const beforeDispose = deliveries;
    feed.dispose();
    t.mock.timers.tick(100);
    assert.equal(deliveries, beforeDispose);
  });

  it('resets paused logs, backfills reused IDs, and resumes at the new daemon cursor', async (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const row = (id: number, message: string): LogEnvelope =>
      ({ id, message, source: 'system', level: 'info', ts: '' });
    let resolveReload!: (snapshot: LogsResponse) => void;
    const reload = new Promise<LogsResponse>((resolve) => { resolveReload = resolve; });
    let loads = 0;
    let shown: string[] = [];
    let dropped = 0;
    const feed = createLogFeed({
      load: () => ++loads === 1
        ? Promise.resolve({ logs: [row(1, 'old'), row(2, 'old-2')], dropped_count: 5 })
        : reload,
      onEntries: (rows) => { shown = rows.map((r) => r.message); },
      onDropped: (count) => { dropped = count; },
      onStatus: () => {},
    });
    await feed.start(true);
    const first = MockEventSource.instances[0];
    assert.equal(first.url, '/api/logs/stream?since_id=2');
    feed.setPaused(true);
    first.emit('message', JSON.stringify(row(3, 'old-queued')));
    first.emit('dropped', JSON.stringify({ reason: 'stale_cursor', last_id: 1 }));
    assert.equal(first.closed, true);
    assert.deepEqual(shown, []);
    assert.equal(dropped, 0);
    feed.setVisible(false);
    resolveReload({ logs: [row(1, 'new'), row(2, 'new-2')] });
    await reload;
    assert.equal(MockEventSource.instances.length, 1);
    feed.setVisible(true);
    const next = MockEventSource.instances[1];
    assert.equal(next.url, '/api/logs/stream?since_id=2');
    next.emit('message', JSON.stringify(row(2, 'duplicate')));
    next.emit('message', JSON.stringify(row(3, 'new-3')));
    assert.deepEqual(shown, []);
    feed.setPaused(false);
    assert.deepEqual(shown, ['new', 'new-2', 'new-3']);
    feed.setVisible(false);
    feed.setVisible(true);
    const resumed = MockEventSource.instances[2];
    assert.equal(resumed.url, '/api/logs/stream?since_id=3');
    resumed.emit('dropped', JSON.stringify({ reason: 'stale_cursor', last_id: 0 }));
    resumed.emit('message', JSON.stringify(row(1, 'after-empty-reset')));
    t.mock.timers.tick(100);
    assert.deepEqual(shown, ['after-empty-reset']);
    assert.equal(loads, 2);
    feed.dispose();
  });

  it('ignores a late log snapshot after clear and preserves the reset cursor', async () => {
    let resolveReload!: (snapshot: LogsResponse) => void;
    const reload = new Promise<LogsResponse>((resolve) => { resolveReload = resolve; });
    const old = { id: 500, message: 'old', level: 'info' as const, source: 'system', ts: '' };
    let loads = 0;
    let shown: LogEnvelope[] = [];
    const feed = createLogFeed({
      load: () => ++loads === 1 ? Promise.resolve({ logs: [old] }) : reload,
      onEntries: (rows) => { shown = rows; },
      onDropped: () => {},
      onStatus: () => {},
    });
    await feed.start(true);
    MockEventSource.instances[0].emit('dropped', JSON.stringify({ reason: 'stale_cursor', last_id: 4 }));
    feed.clear();
    assert.equal(MockEventSource.instances[1].url, '/api/logs/stream?since_id=4');
    resolveReload({ logs: [old] });
    await reload;
    assert.deepEqual(shown, []);
    assert.equal(MockEventSource.instances.length, 2);
    feed.dispose();
  });

  it('backfills on visibility resume when the reset ring was empty', async () => {
    const row = { id: 1, message: 'while hidden', level: 'info' as const, source: 'system', ts: '' };
    let loads = 0;
    let shown: LogEnvelope[] = [];
    const feed = createLogFeed({
      load: async () => ({ logs: [++loads === 1 ? { ...row, id: 20 } : row] }),
      onEntries: (rows) => { shown = rows; },
      onDropped: () => {},
      onStatus: () => {},
    });
    await feed.start(true);
    MockEventSource.instances[0].emit('dropped', JSON.stringify({ reason: 'stale_cursor', last_id: 0 }));
    feed.setVisible(false);
    await feed.setVisible(true);
    assert.deepEqual(shown, [row]);
    assert.equal(MockEventSource.instances[1].url, '/api/logs/stream?since_id=1');
    feed.dispose();
  });

  it('[FEARCH-2] EventStream and LogStream halt on 401 and clear cached CSRF token', async () => {
    let authStatuses: number[] = [];
    let eventStatuses: string[] = [];
    let logAuthStatuses: number[] = [];

    globalThis.fetch = (async (input: string | URL | Request) => {
      const url = String(input);
      if (url === '/api/session') {
        return jsonResponse({ csrf_token: 'tok-before-401' });
      }
      return new Response('', { status: 401 });
    }) as typeof fetch;

    await fetchSessionToken(false);

    const evStream = new EventStream({
      since_id: 99,
      onEvent: () => {},
      onStatus: (s) => eventStatuses.push(s),
      onAuthError: (code) => authStatuses.push(code),
    });
    evStream.start();
    MockEventSource.instances[0].triggerError();
    await new Promise((r) => setTimeout(r, 20));
    assert.deepEqual(authStatuses, [401]);
    assert.equal(eventStatuses[eventStatuses.length - 1], 'closed');
    assert.equal(MockEventSource.instances.length, 1);

    const logStream = new LogStream({
      since_id: 88,
      onEntry: () => {},
      onAuthError: (code) => logAuthStatuses.push(code),
    });
    logStream.start();
    MockEventSource.instances[1].triggerError();
    await new Promise((r) => setTimeout(r, 20));
    assert.deepEqual(logAuthStatuses, [401]);
    assert.equal(MockEventSource.instances.length, 2);

    evStream.close();
    logStream.close();
  });
});
