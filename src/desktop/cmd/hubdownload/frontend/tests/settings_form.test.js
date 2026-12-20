// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { FIELDS, formFromSettings, changesFrom, fieldErrors, ffmpegText } from '../settings_form.js';

const SETTINGS = {
  maxActiveFiles: 3, connectionsPerFile: 4, minPartSize: 1048576, dynamicSplit: true, splitFloor: 131072,
  delayMs: { min: 0, max: 0 }, requestsPerMinute: 0, retries: 3, timeouts: { connect: 15, idleRead: 30 },
  folder: 'C:\\Users\\me\\Downloads\\HubDownload', cookies: 'auto', resolve: 'off', posterClick: false,
  categoryFolders: true, maxBytesPerSecond: 2097152, ffmpegPath: 'C:\\ffmpeg\\bin',
};

test('every setting of the spec has a field', () => {
  const tops = new Set(FIELDS.map(f => f.name.split('.')[0]));
  assert.deepEqual([...tops].sort(), Object.keys(SETTINGS).sort());
});

test('the form shows the engine\'s settings; unchanged, nothing is sent', () => {
  const values = formFromSettings(SETTINGS);
  assert.equal(values['delayMs.max'], '0');
  assert.equal(values['timeouts.idleRead'], '30');
  assert.equal(values.dynamicSplit, true);
  assert.equal(values.posterClick, false);
  assert.deepEqual(changesFrom(values, SETTINGS), { changes: {} });
});

test('only what changed is sent; a nested pair goes whole', () => {
  const values = { ...formFromSettings(SETTINGS), retries: ' 5 ', 'delayMs.max': '900', dynamicSplit: false, folder: ' D:\\dl ' };
  assert.deepEqual(changesFrom(values, SETTINGS), { changes: { retries: 5, delayMs: { min: 0, max: 900 }, dynamicSplit: false, folder: 'D:\\dl' } });
  const both = { ...formFromSettings(SETTINGS), 'timeouts.connect': '20', 'timeouts.idleRead': '60' };
  assert.deepEqual(changesFrom(both, SETTINGS).changes, { timeouts: { connect: 20, idleRead: 60 } });
});

test('out of range is the engine\'s to say; not a number is said here', () => {
  assert.deepEqual(changesFrom({ ...formFromSettings(SETTINGS), maxActiveFiles: '99' }, SETTINGS), { changes: { maxActiveFiles: 99 } });
  assert.deepEqual(changesFrom({ ...formFromSettings(SETTINGS), maxActiveFiles: 'many', 'delayMs.min': '1.5' }, SETTINGS),
    { errors: { maxActiveFiles: 'a whole number', 'delayMs.min': 'a whole number' } });
});

test('the engine\'s errors land on their fields', () => {
  assert.deepEqual(fieldErrors([
    { field: 'maxActiveFiles', message: 'must be 1 to 64, got 99' },
    { field: 'delayMs.max', message: 'must be at least delayMs.min (500)' },
    { field: 'something', message: 'unknown' },
    { field: 'maxActiveFiles', message: 'again' },
  ]), { maxActiveFiles: 'must be 1 to 64, got 99; again', 'delayMs.max': 'must be at least delayMs.min (500)', '': 'unknown' });
  assert.deepEqual(fieldErrors(undefined), {});
  // The engine's own words for a pair (store.Settings.Validate)
  assert.deepEqual(fieldErrors([{ field: 'delayMs', message: 'min 500 is larger than max 100' }]), { 'delayMs.max': 'min 500 is larger than max 100' });
});

// Spec v2 contract 10: the speed limit is MB/s in the form (1 MB = 1,048,576 bytes) and bytes per second
// for the engine; empty is no limit. The engine leaves out a limit of 0 and an empty ffmpeg path.
test('the speed limit in MB/s, and the fields the engine leaves out', () => {
  const plain = { ...SETTINGS };
  delete plain.maxBytesPerSecond;
  delete plain.ffmpegPath;
  const values = formFromSettings(plain);
  assert.equal(values.maxBytesPerSecond, '');
  assert.equal(values.ffmpegPath, '');
  assert.deepEqual(changesFrom(values, plain), { changes: {} }, 'nothing to send when nothing changed');
  assert.deepEqual(changesFrom({ ...values, maxBytesPerSecond: ' 2 ' }, plain), { changes: { maxBytesPerSecond: 2097152 } });
  assert.deepEqual(changesFrom({ ...values, maxBytesPerSecond: '0.0625' }, plain), { changes: { maxBytesPerSecond: 65536 } });
  assert.equal(formFromSettings(SETTINGS).maxBytesPerSecond, '2');
  assert.equal(formFromSettings({ ...SETTINGS, maxBytesPerSecond: 1572864 }).maxBytesPerSecond, '1.5');
  assert.deepEqual(changesFrom({ ...formFromSettings(SETTINGS), maxBytesPerSecond: '' }, SETTINGS), { changes: { maxBytesPerSecond: 0 } },
    'emptied: no limit');
  assert.deepEqual(changesFrom({ ...values, maxBytesPerSecond: 'fast' }, plain), { errors: { maxBytesPerSecond: 'a number of MB/s, or empty for no limit' } });
  assert.deepEqual(changesFrom({ ...values, ffmpegPath: ' D:\\tools\\ffmpeg.exe ' }, plain), { changes: { ffmpegPath: 'D:\\tools\\ffmpeg.exe' } });
});

test('what the page says about ffmpeg', () => {
  assert.deepEqual(ffmpegText({ found: true, version: '9.0.1' }), { ok: true, text: 'Found: ffmpeg 9.0.1' });
  assert.equal(ffmpegText({ found: false }).ok, false);
  assert.match(ffmpegText({ found: false }).text, /winget install ffmpeg/);
  assert.deepEqual(ffmpegText(null), { ok: false, text: '' }, 'an engine that says nothing about ffmpeg: say nothing');
});
