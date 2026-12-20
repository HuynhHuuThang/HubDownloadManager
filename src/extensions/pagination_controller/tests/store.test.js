// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// lib/store.js: one write queue over a chrome.storage area, so two events that change the same key at once
// never lose each other's change.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { makeStore, KEYS } from '../lib/store.js';

// A storage area like chrome.storage.local whose calls take a random few milliseconds, so unqueued
// read-modify-writes would interleave.
function slowArea(seed = 1) {
  const data = {};
  const calls = { set: 0, remove: 0 };
  const random = () => ((seed = (seed * 48271) % 2147483647) / 2147483647);
  const later = (value) => new Promise((resolve) => setTimeout(() => resolve(value), Math.floor(random() * 5)));
  return {
    data, calls,
    get: (key) => later({ ...(key in data ? { [key]: structuredClone(data[key]) } : {}) }),
    set: (items) => { calls.set++; Object.assign(data, structuredClone(items)); return later(); },
    remove: (key) => { calls.remove++; delete data[key]; return later(); },
  };
}

test('the keys are fixed names', () => {
  assert.deepEqual(KEYS, { run: 'run', history: 'history', sites: 'sites', settings: 'settings', connection: 'connection' });
});

test('twenty updates started together all land', async () => {
  const area = slowArea();
  const store = makeStore(area);
  await Promise.all(Array.from({ length: 20 }, () => store.update('count', (n = 0) => n + 1)));
  assert.equal(area.data.count, 20);
  assert.equal(await store.get('count'), 20);
});

test('update resolves with the new value, in order', async () => {
  const store = makeStore(slowArea());
  const seen = await Promise.all([1, 2, 3].map((n) => store.update('list', (list = []) => [...list, n])));
  assert.deepEqual(seen, [[1], [1, 2], [1, 2, 3]]);
});

test('returning the same value writes nothing; returning undefined removes the key', async () => {
  const area = slowArea();
  const store = makeStore(area);
  await store.update('x', () => ({ a: 1 }));
  assert.equal(area.calls.set, 1);
  await store.update('x', (current) => current);
  assert.equal(area.calls.set, 1);
  await store.update('x', () => undefined);
  assert.equal(area.calls.remove, 1);
  assert.equal(await store.get('x'), undefined);
});

test('a change that throws rejects its own update and doesn\'t stop the next', async () => {
  const store = makeStore(slowArea());
  const failing = store.update('n', () => { throw new Error('broken change'); });
  const next = store.update('n', (n = 0) => n + 1);
  await assert.rejects(failing, /broken change/);
  assert.equal(await next, 1);
});

test('get reads what was written, and undefined for a missing key', async () => {
  const store = makeStore(slowArea());
  assert.equal(await store.get('missing'), undefined);
  await store.update('run', () => ({ runId: 'r' }));
  assert.deepEqual(await store.get('run'), { runId: 'r' });
});
