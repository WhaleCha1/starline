import assert from 'node:assert/strict';
import { test } from 'node:test';
import { activationConfirmed, checkedEnvironment, kernelConnected, proxyConfirmed } from './onboarding.ts';

test('saving, activating another profile, or failing reload cannot confirm activation', () => {
  const result = { ok: true, profile_id: 'saved', reloaded: true };
  assert.equal(activationConfirmed('saved', result), true);
  for (const override of [{ ok: false }, { profile_id: 'other' }, { reloaded: false }, { reload_error: 'failed' }]) {
    assert.equal(activationConfirmed('saved', { ...result, ...override }), false);
  }
});

test('incomplete or absent coexistence checks do not imply exclusive launch is safe', () => {
  const clear = { conflict_detected: false };
  assert.equal(checkedEnvironment(clear), clear);
  assert.equal(checkedEnvironment({ ...clear, checks_incomplete: true }), null);
  assert.equal(checkedEnvironment({}), null);
  const conflict = { conflict_detected: true, suggested_parallel_port: 7899 };
  assert.equal(checkedEnvironment(conflict), conflict);
});

test('running, connected, and the requested trial port must agree', () => {
  const state = { state: 'running', connected: true, mixed_port: 7899 };
  assert.equal(kernelConnected(state, 7899), true);
  assert.equal(kernelConnected(state, 7898), false);
  assert.equal(kernelConnected({ ...state, state: 'starting' }), false);
  assert.equal(kernelConnected({ ...state, connected: false }), false);
});

test('proxy completion requires a readback with ownership and the expected server', () => {
  const state = { enabled: true, owned: true, server: '127.0.0.1:7899', expected_server: '127.0.0.1:7899' };
  assert.equal(proxyConfirmed(state), true);
  assert.equal(proxyConfirmed(null), false);
  assert.equal(proxyConfirmed({ ...state, enabled: false }), false);
  assert.equal(proxyConfirmed({ ...state, owned: false }), false);
  assert.equal(proxyConfirmed({ ...state, server: '127.0.0.1:1234' }), false);
});
