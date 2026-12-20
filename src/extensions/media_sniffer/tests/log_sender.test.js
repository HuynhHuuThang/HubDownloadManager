// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"
//
// Log mode sends to the engine (T35): the outbox, chunks, refusals, retries, and v1's log moving over once.

import { test as nodeTest } from 'node:test';
import assert from 'node:assert/strict';
import { LogSender, enqueue, withoutSent, refusedItems, logState, OUTBOX, V1_LOG, DROPPED, OUTBOX_MAX, CHUNK } from '../lib/log_sender.js';

const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);

const entry = (n, more = {}) => ({ url: `https://cdn.example/${n}.mp4`, kind: 'media', ...more });

// harness: chrome.storage.local, an engine behind the relay, and a clock that only moves when told.
function harness({ local = {}, answer } = {}) {
  const posts = [];
  const timers = [];
  const engine = []; // what the engine took, in order
  const h = {
    local, posts, engine, timers, warnings: [],
    // answer(entries) → a reply, or throws (the relay is down). The default takes everything, as the engine does.
    answer: answer ?? ((entries) => {
      for (const e of entries) if (!engine.some(x => x.url === e.url)) engine.push(e);
      return { status: 200, body: { added: entries.length, changed: 0 } };
    }),
  };
  let queue = Promise.resolve();
  h.sender = new LogSender({
    read: async (key) => structuredClone(local[key]),
    update: (key, change) => {
      queue = queue.then(() => {
        const next = change(structuredClone(local[key]));
        if (next === undefined) delete local[key];
        else local[key] = structuredClone(next);
      });
      return queue;
    },
    post: async (entries) => {
      posts.push(entries.map(e => e.url));
      return h.answer(entries);
    },
    timers: {
      setTimeout: (fn, ms) => {
        const t = { fn, ms };
        timers.push(t);
        return t;
      },
      clearTimeout: (t) => {
        const i = timers.indexOf(t);
        if (i >= 0) timers.splice(i, 1);
      },
    },
    warn: (text) => h.warnings.push(text),
  });
  // tick runs the waiting timers, as if their time had come.
  h.tick = async () => {
    for (const t of timers.splice(0)) t.fn();
    await h.sender.running;
  };
  return h;
}

test('enqueue keeps one entry per URL, marks a later token, and stops at the cap', () => {
  let { outbox, dropped } = enqueue(undefined, entry(1));
  assert.deepEqual(outbox, [entry(1)]);
  assert.equal(dropped, false);
  ({ outbox } = enqueue(outbox, entry(1, { title: 'again' })));
  assert.deepEqual(outbox, [entry(1)], 'the first capture stays');
  ({ outbox } = enqueue(outbox, entry(1, { hasAuthorization: true })));
  assert.equal(outbox[0].hasAuthorization, true);
  const full = Array.from({ length: 3 }, (_, i) => entry(i));
  assert.deepEqual(enqueue(full, entry(9), 3), { outbox: full, dropped: true });
  assert.equal(enqueue(full, entry(2, { hasAuthorization: true }), 3).dropped, false, 'a URL already waiting is not new');
  assert.equal(OUTBOX_MAX, 500);
});

test('withoutSent removes what was sent, unless it changed since', () => {
  const sent = [entry(1), entry(2)];
  assert.deepEqual(withoutSent([entry(1), entry(2), entry(3)], sent), [entry(3)]);
  assert.deepEqual(withoutSent([entry(1, { hasAuthorization: true }), entry(2)], sent), [entry(1, { hasAuthorization: true })]);
  assert.equal(withoutSent([entry(1), entry(2)], sent), undefined, 'nothing left: the key goes');
  assert.equal(withoutSent(undefined, sent), undefined);
});

test('refusedItems reads the errors of a 400 invalid_entries, by position', () => {
  const reply = { status: 400, body: { error: { code: 'invalid_entries', details: [
    { item: 2, field: 'url', severity: 'error', message: 'not http' },
    { item: 0, field: 'fileName', severity: 'warning', message: 'long' },
    { item: 9, field: 'url', severity: 'error', message: 'out of the chunk' },
  ] } } };
  assert.deepEqual([...refusedItems(reply, 3)], [2]);
  assert.equal(refusedItems({ status: 400, body: { error: { code: 'invalid_request' } } }, 3).size, 0);
  assert.equal(refusedItems({ status: 500 }, 3).size, 0);
});

test('log mode from 3 tabs reaches the engine once it is up; nothing is sent while it is down', async () => {
  const h = harness();
  await h.sender.add(entry('tab7'));
  await h.sender.add(entry('tab8'));
  await h.sender.add(entry('tab9', { hasAuthorization: true }));
  assert.equal(h.posts.length, 0, 'the engine is down: nothing sent');
  assert.equal(h.local[OUTBOX].length, 3);

  await h.sender.online(true);
  assert.deepEqual(h.engine.map(e => e.url), [entry('tab7').url, entry('tab8').url, entry('tab9').url]);
  assert.equal(h.posts.length, 1, 'one request for the three');
  assert.equal(h.local[OUTBOX], undefined, 'the outbox is empty, and gone');
  assert.equal(h.engine[2].hasAuthorization, true);

  await h.sender.add(entry('later'));
  assert.equal(h.engine.at(-1).url, entry('later').url, 'once up, each entry goes at once');
  assert.equal(h.local[OUTBOX], undefined);
});

test('the outbox holds at most 500 while the engine is away; the rest is counted, not kept', async () => {
  const h = harness();
  for (let i = 0; i < OUTBOX_MAX + 7; i++) await h.sender.add(entry(i));
  assert.equal(h.local[OUTBOX].length, OUTBOX_MAX);
  assert.equal(h.local[OUTBOX].at(-1).url, entry(OUTBOX_MAX - 1).url, 'the first 500 wait; later ones are dropped');
  assert.equal(h.local[DROPPED], 7);

  await h.sender.online(true);
  assert.equal(h.engine.length, OUTBOX_MAX);
  assert.deepEqual(h.posts.map(p => p.length), [CHUNK, CHUNK, CHUNK, CHUNK, CHUNK], 'in chunks of 100');
  assert.equal(h.local[OUTBOX], undefined);
});

test('a failed send changes nothing, and is tried again later while the engine is up', async () => {
  let down = true;
  const h = harness();
  const takes = h.answer;
  h.answer = (entries) => {
    if (down) throw new Error('the relay stopped');
    return takes(entries);
  };
  await h.sender.add(entry(1));
  await h.sender.online(true);
  assert.equal(h.posts.length, 1);
  assert.deepEqual(h.local[OUTBOX], [entry(1)], 'still waiting');
  assert.equal(h.timers.length, 1, 'a retry is planned');
  assert.equal(h.timers[0].ms, 30000);

  await h.tick();
  assert.deepEqual(h.local[OUTBOX], [entry(1)], 'still failing: still waiting');
  assert.equal(h.timers.length, 1, 'and planned again');

  down = false;
  await h.tick();
  assert.equal(h.local[OUTBOX], undefined);
  assert.deepEqual(h.engine.map(e => e.url), [entry(1).url]);
  assert.equal(h.timers.length, 0, 'nothing left to retry');

  h.answer = () => ({ status: 503, body: { error: { code: 'unavailable' } } });
  await h.sender.add(entry(2));
  assert.deepEqual(h.local[OUTBOX], [entry(2)], 'an engine error keeps the entry too');
  await h.sender.online(false);
  assert.equal(h.timers.length, 0, 'down: no retry until the engine is back');
});

test('an entry the engine refuses leaves, is counted, and the rest of its chunk still goes', async () => {
  const h = harness();
  const takes = h.answer;
  h.answer = (entries) => {
    const bad = entries.findIndex(e => e.url.includes('bad'));
    if (bad < 0) return takes(entries);
    return { status: 400, body: { error: { code: 'invalid_entries', message: '1 error in the entries', details: [{ item: bad, field: 'url', severity: 'error', message: 'nope' }] } } };
  };
  await h.sender.add(entry(1));
  await h.sender.add(entry('bad'));
  await h.sender.add(entry(3));
  await h.sender.online(true);
  assert.deepEqual(h.engine.map(e => e.url), [entry(1).url, entry(3).url]);
  assert.equal(h.local[OUTBOX], undefined);
  assert.equal(h.local[DROPPED], 1);
  assert.match(h.warnings[0], /refused 1 log entry: 1 error in the entries/);
});

test('a refusal that names nobody is narrowed down one entry at a time', async () => {
  const h = harness();
  const takes = h.answer;
  h.answer = (entries) => (entries.some(e => e.url.includes('odd'))
    ? { status: 400, body: { error: { code: 'invalid_request', message: 'bad JSON' } } }
    : takes(entries));
  for (const n of [1, 'odd', 3]) await h.sender.add(entry(n));
  await h.sender.online(true);
  assert.deepEqual(h.engine.map(e => e.url), [entry(1).url, entry(3).url]);
  assert.equal(h.local[DROPPED], 1);
  assert.equal(h.local[OUTBOX], undefined);
});

test("v1's log moves over on first contact, before new entries, and is deleted once the engine confirms", async () => {
  const v1 = Array.from({ length: 150 }, (_, i) => entry(`v1-${i}`, { fileName: `named ${i}.mp4` }));
  const h = harness({ local: { [V1_LOG]: structuredClone(v1), logOn: true } });
  let confirm = false;
  const takes = h.answer;
  h.answer = (entries) => {
    if (!confirm) throw new Error('no answer from the relay within 30 s');
    return takes(entries);
  };
  await h.sender.add(entry('new'));
  await h.sender.online(true);
  assert.deepEqual(h.local[V1_LOG], v1, 'not confirmed: all of it is still there');

  confirm = true;
  await h.tick();
  assert.equal(h.local[V1_LOG], undefined, 'confirmed: deleted');
  assert.equal(h.local.logOn, true, 'only the log goes');
  assert.equal(h.engine.length, 151);
  assert.equal(h.engine[0].fileName, 'named 0.mp4', 'edits move with it');
  assert.equal(h.engine.at(-1).url, entry('new').url, "v1's entries first");

  const sent = h.posts.length;
  await h.sender.online(false);
  await h.sender.online(true);
  assert.equal(h.posts.length, sent, 'moved once: nothing to send again');
});

test("a v1 log that moves over halfway keeps only what the engine hasn't confirmed", async () => {
  const v1 = Array.from({ length: 250 }, (_, i) => entry(`v1-${i}`));
  const h = harness({ local: { [V1_LOG]: structuredClone(v1) } });
  const takes = h.answer;
  h.answer = (entries) => {
    if (h.posts.length > 2) throw new Error('the relay stopped');
    return takes(entries);
  };
  await h.sender.online(true);
  assert.equal(h.engine.length, 200);
  assert.deepEqual(h.local[V1_LOG], v1.slice(200));
});

test('entries sent while a new capture marks them are sent again, not lost', async () => {
  const h = harness();
  let release;
  const takes = h.answer;
  h.answer = (entries) => new Promise((resolve) => { release = () => resolve(takes(entries)); });
  const posted = async (n) => {
    while (h.posts.length < n) await new Promise(r => setImmediate(r));
  };
  await h.sender.add(entry(1));
  const first = h.sender.online(true);
  await posted(1);
  const second = h.sender.add(entry(1, { hasAuthorization: true })); // arrives while the first request is out
  await new Promise(r => setImmediate(r));
  release();
  await posted(2);
  release();
  await Promise.all([first, second]);
  assert.equal(h.posts.length, 2);
  assert.equal(h.local[OUTBOX], undefined);
});

test('an entry that arrives just as a send finds nothing more is sent too', async () => {
  const h = harness();
  let open;
  const gate = new Promise((resolve) => { open = resolve; });
  const read = h.sender.read;
  h.sender.read = async (key) => {
    const value = await read(key); // what storage holds now: nothing
    if (key === OUTBOX) await gate; // ... said late
    return value;
  };
  const first = h.sender.online(true);
  await new Promise(r => setImmediate(r));
  const second = h.sender.add(entry(1)); // lands while the send is about to say "nothing left"
  await new Promise(r => setImmediate(r));
  h.sender.read = read;
  open();
  await Promise.all([first, second]);
  assert.deepEqual(h.engine.map(e => e.url), [entry(1).url]);
  assert.equal(h.local[OUTBOX], undefined);
});

test('a storage write that fails stops the sending until later, instead of sending the same entries again', async () => {
  const h = harness();
  await h.sender.add(entry(1));
  const update = h.sender.update;
  h.sender.update = async (key, change) => (key === OUTBOX ? undefined : update(key, change)); // the write is lost
  await h.sender.online(true);
  assert.equal(h.posts.length, 1, 'sent once, not in a loop');
  assert.equal(h.timers.length, 1, 'tried again later');
  h.sender.update = update;
  await h.tick();
  assert.equal(h.local[OUTBOX], undefined);
});

test('logState counts the engine, what waits in Chrome, and what needs re-capture', () => {
  const engine = [entry(1), entry(2, { hasAuthorization: true, title: 'Two' })];
  const waiting = [entry(2, { hasAuthorization: true }), entry(3, { hasAuthorization: true }), entry(4)];
  const state = logState({ engine, waiting, dropped: 2, auths: { [entry(3).url]: 'Bearer x' } });
  assert.equal(state.count, 2);
  assert.equal(state.waiting, 2, 'entry 2 is in the engine already');
  assert.equal(state.dropped, 2);
  assert.deepEqual(state.recapture.map(r => r.where), ['Two']);
  assert.equal(logState({ waiting }).count, null, "the engine can't be asked");
  assert.equal(logState({ waiting }).waiting, 3);
});
