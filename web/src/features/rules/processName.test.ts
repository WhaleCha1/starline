import assert from 'node:assert/strict';
import { test } from 'node:test';
import { processName } from './processName.ts';

test('process routing accepts only Windows executable names and never broadens paths', () => {
  assert.equal(processName(' My Client.EXE '), 'my client.exe');
  assert.equal(processName('客户端.exe'), '客户端.exe');
  for (const input of ['C:\\Apps\\foo.exe', 'bin/foo.exe', 'cmd.exe /c', 'sys,foo.exe',
    'chrome.*.exe', 'NUL.exe', 'COM1.other.exe', 'conout$.exe', '.exe', 'x\u200b.exe']) {
    assert.equal(processName(input), '', input);
  }
});
