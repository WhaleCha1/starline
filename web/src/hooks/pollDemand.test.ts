import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { fetchResource, pollDemand } from './pollDemand.ts';

describe('route polling', () => {
  it('loads connection details only for routing, connections, and live rule views', () => {
    const active = (path: string, search = '') => pollDemand(path, search, false).active;
    assert.equal(active('/routing'), true);
    assert.equal(active('/diagnostics', '?tab=connections&scope=all'), true);
    assert.equal(active('/diagnostics', '?tab=rules'), false); // redirects to the rule stack
    assert.equal(active('/Rules/', '?tab=stack'), false);
    assert.equal(active('/Rules/', '?tab=live'), true);
    assert.equal(active('/rules', '?tab=live'), true);
    assert.equal(active('/rules', '?tab=simulate'), false);
    assert.equal(active('/rules'), false);
    assert.equal(active('/diagnostics', '?tab=logs'), false);
    assert.equal(active('/diagnostics', '?tab=service'), false);
    for (const path of ['/', '/proxies', '/profiles', '/settings', '/diagnostics']) {
      assert.equal(active(path), false, path);
    }
  });

  it('reserves probe history for the overview unless a legacy daemon needs the badge fallback', () => {
    for (const search of ['', '?tab=drops', '?tab=unknown']) {
      assert.equal(pollDemand('/diagnostics', search, false).probes, true);
    }
    for (const search of ['?tab=connections', '?tab=rules', '?tab=logs', '?tab=service']) {
      assert.equal(pollDemand('/diagnostics', search, false).probes, false);
    }
    assert.equal(pollDemand('/', '', false).probes, false);
    assert.equal(pollDemand('/', '', true).probes, true);
  });

  it('loads full proxy history only on the proxy route', () => {
    assert.equal(pollDemand('/proxies', '?group=Auto', false).compact, false);
    assert.equal(pollDemand('/Proxies/', '', false).compact, false);
    for (const path of ['/', '/routing', '/rules', '/diagnostics', '/profiles', '/settings']) {
      assert.equal(pollDemand(path, '', false).compact, true, path);
    }
  });

  it('ignores superseded results, errors and loading changes after abort', async () => {
    const updates: unknown[] = [];
    const record = (value: unknown) => updates.push(value);
    const ctrl = new AbortController();
    const compact = fetchResource(ctrl.signal, Promise.resolve('compact'), record, record, record);
    const active = fetchResource(ctrl.signal, Promise.reject(new Error('aborted')), record, record, record);
    ctrl.abort();
    const full = fetchResource(new AbortController().signal, Promise.resolve('full'), record, record, record);
    await Promise.all([compact, active, full]);
    assert.deepEqual(updates, ['full', null, false]);
  });
});
