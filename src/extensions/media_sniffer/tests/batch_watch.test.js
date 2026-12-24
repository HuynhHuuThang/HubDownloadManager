// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BatchWatch, WATCH_MS } from '../lib/batch_watch.js';

// watcher is a BatchWatch with a clock of its own: pass(ms) lets time go by.
function watcher(jobsOf = async () => []) {
  let now = 0;
  const waiting = new Map();
  const timers = {
    setTimeout: (fn, ms) => { const id = waiting.size + 1; waiting.set(id, { fn, at: now + ms }); return id; },
    clearTimeout: (id) => { waiting.delete(id); },
  };
  const watch = new BatchWatch({ jobsOf, timers });
  const pass = (ms) => {
    now += ms;
    for (const [id, { fn, at }] of [...waiting]) if (at <= now) { waiting.delete(id); fn(); }
  };
  return { watch, pass };
}
const failed = (batchId, error = 'DRM-protected stream: not downloadable') => ({ id: 'j1', batchId, state: 'failed', error });
const added = async () => ({ batch: 'b1', state: 'added' });

test('a job that fails within 15 s is told once, in the engine\'s words', async () => {
  const { watch, pass } = watcher();
  const told = [];
  assert.deepEqual(await watch.follow(added, (reason) => told.push(reason)), { batch: 'b1', state: 'added' });
  for (const state of ['probing', 'downloading', 'done']) watch.event('job', { id: 'j1', batchId: 'b1', state });
  watch.event('batch', { ...failed('b1') });
  watch.event('job', failed('b2'));
  watch.event('job', undefined);
  assert.deepEqual(told, [], 'other states, other events and other batches say nothing');
  pass(WATCH_MS - 1);
  watch.event('job', failed('b1'));
  watch.event('job', failed('b1'));
  assert.deepEqual(told, ['DRM-protected stream: not downloadable']);
});

test('a later failure is the app\'s to show', async () => {
  const { watch, pass } = watcher();
  const told = [];
  await watch.follow(added, (reason) => told.push(reason));
  pass(WATCH_MS);
  watch.event('job', failed('b1'));
  assert.deepEqual(told, []);
});

test("a failure before the engine's answer is part of the answer", async () => {
  const { watch } = watcher();
  const send = async () => {
    watch.event('job', failed('b7', 'not ours'));
    watch.event('job', failed('b1', ''));
    return added();
  };
  const answer = await watch.follow(send, () => assert.fail('told twice'));
  assert.match(answer.failure, /^The download failed\. /, 'a job without a reason still says something');
  assert.equal(watch.early.size, 0, 'nothing is kept');
  assert.equal((await watch.follow(added, () => {})).failure, undefined);
});

test('a batch that was refused, or never arrived, is not followed', async () => {
  const { watch } = watcher();
  await watch.follow(async () => ({ state: 'refused' }), () => {});
  await assert.rejects(watch.follow(async () => { throw new Error('gone'); }, () => {}), /gone/);
  assert.deepEqual([watch.watched.size, watch.sending], [0, 0]);
});

test('after missed events it asks the engine', async () => {
  const asked = [];
  const { watch } = watcher(async (batch) => { asked.push(batch); return [{ ...failed(batch, 'live'), batchId: batch }]; });
  const told = [];
  await watch.follow(added, (reason) => told.push(reason));
  watch.event('overflow', {});
  await new Promise(resolve => setImmediate(resolve));
  await watch.recheck();
  assert.deepEqual([asked, told], [['b1'], ['live']]);
  const down = watcher(async () => { throw new Error('no engine'); });
  await down.watch.follow(added, () => assert.fail('nothing is known'));
  await down.watch.recheck();
});
