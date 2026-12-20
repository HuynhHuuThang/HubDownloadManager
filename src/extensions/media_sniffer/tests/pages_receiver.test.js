// SPDX-License-Identifier: GPL-3.0-or-later
// node --test (from src/extensions/media_sniffer/)
//
// The pages receiver (spec contract 15, docs/spec/integration.md) against fakes: storage, the clock, the tab's
// media, the engine and the controller are all injected, so every rule of the hubdl-pages protocol can be checked
// without Chrome.

import { test as nodeTest } from 'node:test';
import assert from 'node:assert/strict';
import { PagesReceiver, batchName, readSettings, JOBS, SENT, OLD_LOG, KEEP_DONE_MS, PROGRESS_EVERY_MS } from '../lib/pages_receiver.js';
import { makeMessage, ok, refuse } from '../lib/protocol.js';

// A call that never settles must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);

const CTRL = 'abcdefghijklmnopabcdefghijklmnop';
const OTHER = 'ponmlkjihgfedcbaponmlkjihgfedcba';
const RUN = '20261121-093000-a1b2c3';
const RUN2 = '20261121-100000-ffffff';
const T0 = Date.UTC(2026, 10, 21, 9, 30);

function gate() {
  let open;
  const promise = new Promise((resolve) => { open = resolve; });
  return { promise, open };
}

const entry = (url, extra = {}) => ({ url, page: 'http://127.0.0.1:8765/pages/', ...extra });

// setup builds a receiver on fakes. Every fake records what it was given.
function setup(over = {}) {
  const f = {
    store: {},
    clock: T0,
    allowed: [CTRL],
    settleS: 2,
    relay: { ok: true },
    items: { 812: [entry('http://127.0.0.1:8765/pagemedia/page-1.mp4'), entry('http://127.0.0.1:8765/pagemedia/common.mp4')] },
    batches: [],
    told: [],
    reported: [],
    reportFails: false,
    submitted: [],
    collected: [],
    slept: [],
    timers: [],
    sleepGate: null,
    submitGate: null,
    tellReply: () => ok(),
    submitReply: (body) => ({ status: 201, body: { batchId: 'b1', jobIds: body.list.items.map((_, i) => `j${i}`), warnings: [] } }),
    ...over,
  };
  const env = {
    read: async (key) => structuredClone(f.store[key]),
    update: async (key, change) => {
      const next = change(structuredClone(f.store[key]));
      if (next === undefined) delete f.store[key];
      else f.store[key] = structuredClone(next);
      return { next };
    },
    now: () => f.clock,
    sleep: async (ms) => {
      f.slept.push(ms);
      if (f.sleepGate) await f.sleepGate.promise;
    },
    every: (ms, fn) => {
      const timer = { ms, fn, stopped: false };
      f.timers.push(timer);
      return () => { timer.stopped = true; };
    },
    collect: async (tabId) => {
      f.collected.push(tabId);
      return f.items[tabId] ? { ok: true, items: f.items[tabId] } : { ok: false, message: "the page's tab was closed" };
    },
    submit: async (body) => {
      f.submitted.push(body);
      if (f.submitGate) await f.submitGate.promise;
      const reply = f.submitReply(body);
      if (reply instanceof Error) throw reply;
      return reply;
    },
    findBatch: async (name) => f.batches.find(b => b.name === name) ?? null,
    tell: async (to, message) => {
      f.told.push({ to, message });
      const reply = f.tellReply(message);
      if (reply instanceof Error) throw reply;
      return reply;
    },
    relayReady: async () => f.relay,
    settings: async () => readSettings({ allowed: f.allowed, settleS: f.settleS }),
    report: async (line) => {
      if (f.reportFails) throw new Error('not connected to the relay');
      f.reported.push(line);
    },
    receiver: { name: 'HubDownload Media Sniffer', version: '1.5.0' },
  };
  return { f, env, r: new PagesReceiver(env) };
}

const senderFor = (id = CTRL) => ({ id, url: `chrome-extension://${id}/background.js` });
const hello = () => makeMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } });
const go = (pageId = 'p1', tabId = 812, runId = RUN, index = 1) => makeMessage('go', {
  runId, pageId, tabId, url: `http://127.0.0.1:8765/pages/page/${index}/`, site: '127.0.0.1', page: { index, total: 12 },
});
const status = (pageId = 'p1', runId = RUN) => makeMessage('status', { runId, pageId });
const cancel = (pageId = 'p1', runId = RUN, reason = 'stopped') => makeMessage('cancel', { runId, pageId, reason });
const sent = (f, type) => f.told.filter(t => t.message.type === type).map(t => t.message);

// --- 15.1 listening ---

test("a message that isn't ours gets no answer and no log line", async () => {
  const { f, r } = setup();
  for (const m of [undefined, null, 'go', { type: 'go' }, { proto: 'other', type: 'hello' }, []]) {
    assert.equal(await r.handle(m, senderFor()), undefined);
  }
  assert.deepEqual(f.reported, []);
  assert.equal(f.store[OLD_LOG], undefined, 'nothing is kept in storage either');
});

test("a sender that isn't allowed gets not_allowed, and the message names its ID", async () => {
  const { r } = setup();
  const reply = await r.handle(hello(), senderFor(OTHER));
  assert.equal(reply.ok, false);
  assert.equal(reply.error.code, 'not_allowed');
  assert.match(reply.error.message, new RegExp(OTHER));
  assert.match(reply.error.message, /Settings/);
  assert.ok(reply.error.message.length <= 200);
});

test('an empty allowed list turns the feature off: even hello is refused', async () => {
  const { r } = setup({ allowed: [] });
  assert.equal((await r.handle(hello(), senderFor())).error.code, 'not_allowed');
  assert.equal((await r.handle(go(), senderFor())).error.code, 'not_allowed');
});

test('the sender is checked before the message: a bad message from a stranger is not_allowed', async () => {
  const { r } = setup();
  assert.equal((await r.handle(makeMessage('go', { runId: 'x' }), senderFor(OTHER))).error.code, 'not_allowed');
});

test('every field is validated with the shared protocol.js', async () => {
  const { f, r } = setup();
  assert.equal((await r.handle({ ...go(), tabId: -1 }, senderFor())).error.code, 'bad_message');
  assert.equal((await r.handle({ ...go(), url: 'file:///C:/x' }, senderFor())).error.code, 'bad_message');
  assert.equal((await r.handle({ ...status(), runId: 'yesterday' }, senderFor())).error.code, 'bad_message');
  assert.equal((await r.handle({ ...go(), v: 2 }, senderFor())).error.code, 'unsupported_version');
  assert.equal((await r.handle(makeMessage('dance'), senderFor())).error.code, 'unknown_type');
  assert.equal(f.store[JOBS], undefined, 'no job from a refused go');
});

test('progress and done go the other way: unknown_type', async () => {
  const { r } = setup();
  assert.equal((await r.handle(makeMessage('progress', { runId: RUN, pageId: 'p1' }), senderFor())).error.code, 'unknown_type');
  assert.equal((await r.handle(makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok' }), senderFor())).error.code, 'unknown_type');
});

test('fields it does not know are ignored', async () => {
  const { r } = setup();
  assert.equal((await r.handle({ ...hello(), extra: { a: 1 } }, senderFor())).ok, true);
});

// --- 15.2 the messages ---

test('hello answers version 1 and the receiver', async () => {
  const { r } = setup();
  assert.deepEqual(await r.handle(hello(), senderFor()), ok({ v: 1, receiver: { name: 'HubDownload Media Sniffer', version: '1.5.0' } }));
  const none = await r.handle({ ...hello(), versions: [2, 3] }, senderFor());
  assert.equal(none.error.code, 'unsupported_version');
});

test('go is answered before the work is done, with the job already stored', async () => {
  const { f, r } = setup({ sleepGate: gate() });
  assert.deepEqual(await r.handle(go(), senderFor()), ok());
  const job = f.store[JOBS][`${RUN}/p1`];
  assert.equal(job.tabId, 812);
  assert.equal(job.controllerId, CTRL);
  assert.equal(job.step, 'collecting');
  assert.deepEqual(job.page, { index: 1, total: 12 });
  assert.equal(f.submitted.length, 0, 'not sent yet: it waits for the page to settle');
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'working' }));
  f.sleepGate.open();
  await r.idle();
  assert.equal(sent(f, 'done').length, 1);
});

test('the whole page: progress, the wait, collect, one batch, done ok', async () => {
  const { f, r } = setup({ settleS: 3 });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.deepEqual(f.slept, [3000]);
  assert.deepEqual(f.collected, [812]);
  assert.equal(f.submitted.length, 1);
  const body = f.submitted[0];
  assert.equal(body.name, `127.0.0.1 page 1/12 · ${RUN} p1`);
  assert.equal(body.list.format, 'hubdownload.list');
  assert.equal(body.list.version, 1);
  assert.equal(body.list.includesCredentials, false);
  assert.deepEqual(body.list.items.map(i => i.url), ['http://127.0.0.1:8765/pagemedia/page-1.mp4', 'http://127.0.0.1:8765/pagemedia/common.mp4']);
  assert.equal(body.settings, undefined, "the engine's default settings");
  const progress = sent(f, 'progress');
  assert.equal(progress[0].message, 'looking for media');
  assert.equal(progress[1].message, 'sending 2 files to the engine');
  for (const m of [...progress, ...sent(f, 'done')]) {
    assert.equal(m.runId, RUN);
    assert.equal(m.pageId, 'p1');
  }
  assert.deepEqual(sent(f, 'done'), [makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok', message: '2 files queued' })]);
  assert.ok(f.told.every(t => t.to === CTRL), 'everything goes to the controller that sent go');
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'done', outcome: 'ok', message: '2 files queued' }));
});

test('a captured Authorization makes the list one with credentials', async () => {
  const { f, r } = setup({ items: { 812: [entry('https://a.test/v.mp4', { headers: { Authorization: 'Bearer x' } })] } });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(f.submitted[0].list.includesCredentials, true);
  assert.doesNotMatch(JSON.stringify(f.store), /Bearer/, 'never stored in the jobs');
  assert.doesNotMatch(JSON.stringify(f.told), /Bearer/, 'never in a protocol message');
});

test('a second go for the same page is accepted again without a second job', async () => {
  const { f, r } = setup();
  await r.handle(go(), senderFor());
  assert.deepEqual(await r.handle(go(), senderFor()), ok());
  await r.idle();
  assert.deepEqual(await r.handle(go(), senderFor()), ok());
  await r.idle();
  assert.equal(f.collected.length, 1);
  assert.equal(f.submitted.length, 1);
  f.relay = { ok: false, message: 'relay gone' };
  assert.deepEqual(await r.handle(go(), senderFor()), ok(), 'a page it has is accepted whatever the relay is doing');
});

test('go is declined with not_ready when the relay is not connected, and nothing is stored', async () => {
  const { f, r } = setup({ relay: { ok: false, message: "HubDownload's relay isn't connected: hubdl isn't installed" } });
  const reply = await r.handle(go(), senderFor());
  assert.deepEqual(reply, refuse('not_ready', "HubDownload's relay isn't connected: hubdl isn't installed"));
  assert.equal(f.store[JOBS]?.[`${RUN}/p1`], undefined);
  assert.equal(f.collected.length, 0);
});

test('several pages at once are all accepted: never busy', async () => {
  const items = {};
  for (let t = 1; t <= 10; t++) items[t] = [entry(`https://a.test/${t}.mp4`)];
  const { f, r } = setup({ items });
  for (let t = 1; t <= 10; t++) assert.deepEqual(await r.handle(go(`p${t}`, t, RUN, t), senderFor()), ok());
  await r.idle();
  assert.equal(sent(f, 'done').length, 10);
  assert.ok(sent(f, 'done').every(d => d.outcome === 'ok'));
});

test('status: unknown for a page never seen, and for one done more than 10 minutes ago', async () => {
  const { f, r } = setup();
  assert.deepEqual(await r.handle(status('p9'), senderFor()), ok({ state: 'unknown' }));
  await r.handle(go(), senderFor());
  await r.idle();
  f.clock += KEEP_DONE_MS;
  assert.equal((await r.handle(status(), senderFor())).state, 'done', 'kept for 10 minutes');
  f.clock += 1;
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'unknown' }));
});

test('cancel answers ok even for a page it never saw', async () => {
  const { r } = setup();
  assert.deepEqual(await r.handle(cancel('p77'), senderFor()), ok());
});

test('cancel while the page settles: no collect, no batch, no done, and the page is forgotten', async () => {
  const { f, r } = setup({ sleepGate: gate() });
  await r.handle(go(), senderFor());
  assert.deepEqual(await r.handle(cancel(), senderFor()), ok());
  f.sleepGate.open();
  await r.idle();
  assert.equal(f.collected.length, 0);
  assert.equal(f.submitted.length, 0);
  assert.equal(sent(f, 'done').length, 0);
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'unknown' }));
});

test('cancel while the batch is being sent: no done is sent for it', async () => {
  const { f, r } = setup({ submitGate: gate() });
  await r.handle(go(), senderFor());
  while (!f.submitted.length) await new Promise(res => setImmediate(res));
  await r.handle(cancel(), senderFor());
  f.submitGate.open();
  await r.idle();
  assert.equal(sent(f, 'done').length, 0);
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'unknown' }));
});

test('a progress answered unknown_page stops the work: the controller gave up on the page', async () => {
  const { f, r } = setup({ tellReply: (m) => (m.type === 'progress' ? refuse('unknown_page', 'no such page') : ok()) });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(f.collected.length, 0);
  assert.equal(f.submitted.length, 0);
  assert.equal(sent(f, 'done').length, 0);
  assert.equal(f.store[JOBS]?.[`${RUN}/p1`], undefined);
});

test('a done answered unknown_page is dropped', async () => {
  const { f, r } = setup({ tellReply: (m) => (m.type === 'done' ? refuse('unknown_page', 'too late') : ok()) });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(sent(f, 'done').length, 1);
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'unknown' }));
});

test("a done that can't be delivered stays stored, so the next status gets it", async () => {
  const { f, r } = setup({ tellReply: () => new Error('Could not establish connection. Receiving end does not exist.') });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.deepEqual(await r.handle(status(), senderFor()), ok({ state: 'done', outcome: 'ok', message: '2 files queued' }));
});

test('progress every 10 s while working, saying the current step; the timer stops with the page', async () => {
  const { f, r } = setup({ sleepGate: gate() });
  await r.handle(go(), senderFor());
  await new Promise(res => setImmediate(res));
  assert.equal(f.timers.length, 1);
  assert.equal(f.timers[0].ms, PROGRESS_EVERY_MS);
  assert.ok(PROGRESS_EVERY_MS <= 15_000, 'the protocol promises at least every 15 s');
  const before = sent(f, 'progress').length;
  await f.timers[0].fn();
  const progress = sent(f, 'progress');
  assert.equal(progress.length, before + 1);
  assert.equal(progress.at(-1).message, 'looking for media');
  f.sleepGate.open();
  await r.idle();
  assert.equal(f.timers[0].stopped, true);
});

// --- 15.3 outcomes ---

test('nothing on the page: outcome nothing, no batch', async () => {
  const { f, r } = setup({ items: { 812: [] } });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(f.submitted.length, 0);
  assert.deepEqual(sent(f, 'done')[0], makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'nothing', message: 'no media on this page' }));
});

test('the tab is gone: outcome failed', async () => {
  const { f, r } = setup({ items: {} });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(sent(f, 'done')[0].outcome, 'failed');
  assert.equal(sent(f, 'done')[0].message, "the page's tab was closed");
});

test("the engine refuses the list: failed with the engine's message, and its files may be queued again later", async () => {
  let refuseIt = true;
  const { f, r } = setup({
    items: { 812: [entry('https://a.test/v.mp4')], 813: [entry('https://a.test/v.mp4')] },
    submitReply: (body) => (refuseIt
      ? { status: 400, body: { error: { code: 'invalid_list', message: '1 error in the list', details: [{ message: 'items[0].url: bad' }] } } }
      : { status: 201, body: { batchId: 'b2', jobIds: ['j1'], warnings: [] } }),
  });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.deepEqual(sent(f, 'done')[0], makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'failed', message: 'engine: 1 error in the list: items[0].url: bad' }));
  refuseIt = false;
  await r.handle(go('p2', 813, RUN, 2), senderFor());
  await r.idle();
  assert.equal(sent(f, 'done')[1].message, '1 file queued');
});

test("the engine can't be reached: failed, engine: and why", async () => {
  const { f, r } = setup({ submitReply: () => new Error('no answer from the relay within 30 s') });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.deepEqual(sent(f, 'done')[0], makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'failed', message: 'engine: no answer from the relay within 30 s' }));
});

test("the engine's first warning is passed on, and every message is at most 200 characters", async () => {
  const { f, r } = setup({ submitReply: () => ({ status: 201, body: { batchId: 'b', jobIds: ['a', 'b'], warnings: [{ message: 'w'.repeat(300) }] } }) });
  await r.handle(go(), senderFor());
  await r.idle();
  const done = sent(f, 'done')[0];
  assert.match(done.message, /^2 files queued \(warning: w+/);
  assert.equal(done.message.length, 200);
});

test('a file is queued once per run: later pages leave it out and say so', async () => {
  const common = entry('https://a.test/common.mp4');
  const { f, r } = setup({
    items: {
      1: [entry('https://a.test/1.mp4'), common],
      2: [entry('https://a.test/2.mp4'), common],
      3: [common],
      4: [common, entry('https://a.test/4.mp4')],
    },
  });
  await r.handle(go('p1', 1, RUN, 1), senderFor());
  await r.idle();
  await r.handle(go('p2', 2, RUN, 2), senderFor());
  await r.idle();
  await r.handle(go('p3', 3, RUN, 3), senderFor());
  await r.idle();
  await r.handle(go('p1', 4, RUN2, 1), senderFor()); // another run: not affected
  await r.idle();
  const done = sent(f, 'done');
  assert.equal(done[0].message, '2 files queued');
  assert.equal(done[1].message, '1 file queued, 1 already queued in this run');
  assert.deepEqual(f.submitted[1].list.items.map(i => i.url), ['https://a.test/2.mp4']);
  assert.deepEqual([done[2].outcome, done[2].message], ['nothing', 'nothing new: 1 already queued in this run']);
  assert.equal(done[3].message, '2 files queued');
});

test('two pages at once never both queue the same file', async () => {
  const common = entry('https://a.test/common.mp4');
  const { f, r } = setup({ items: { 1: [common], 2: [common] } });
  await Promise.all([r.handle(go('p1', 1, RUN, 1), senderFor()), r.handle(go('p2', 2, RUN, 2), senderFor())]);
  await r.idle();
  assert.equal(f.submitted.length, 1);
  assert.deepEqual(sent(f, 'done').map(d => d.outcome).sort(), ['nothing', 'ok']);
});

test('the same URL twice on one page is one file', async () => {
  const { f, r } = setup({ items: { 812: [entry('https://a.test/a.mp4'), entry('https://a.test/a.mp4')] } });
  await r.handle(go(), senderFor());
  await r.idle();
  assert.equal(f.submitted[0].list.items.length, 1);
});

// --- 15.4 state and restarts ---

const stored = (step, extra = {}) => ({
  [`${RUN}/p1`]: {
    runId: RUN, pageId: 'p1', tabId: 812, controllerId: CTRL, url: 'http://127.0.0.1:8765/pages/', site: '127.0.0.1',
    page: { index: 1, total: 12 }, step, startedAt: T0 - 5000, ...extra,
  },
});

test("a worker start resumes a page left collecting: the whole work runs, once", async () => {
  const { f, env } = setup();
  f.store[JOBS] = stored('collecting');
  const r = new PagesReceiver(env);
  r.resume();
  r.resume();
  await r.idle();
  assert.equal(f.collected.length, 1);
  assert.equal(f.submitted.length, 1);
  assert.equal(sent(f, 'done')[0].outcome, 'ok');
});

test('a page left sending whose batch exists: done from it, nothing sent again', async () => {
  const { f, env } = setup({ batches: [{ id: 'b1', name: `127.0.0.1 page 1/12 · ${RUN} p1`, jobs: 3 }] });
  f.store[JOBS] = stored('sending', { already: 1 });
  const r = new PagesReceiver(env);
  r.resume();
  await r.idle();
  assert.equal(f.submitted.length, 0);
  assert.equal(f.collected.length, 0);
  assert.deepEqual(sent(f, 'done')[0], makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok', message: '3 files queued, 1 already queued in this run' }));
});

test("a page left sending whose batch doesn't exist: collected and sent again, its own files not counted twice", async () => {
  const { f, env } = setup();
  f.store[JOBS] = stored('sending');
  f.store[SENT] = { [RUN]: { 'http://127.0.0.1:8765/pagemedia/page-1.mp4': 'p1', 'http://127.0.0.1:8765/pagemedia/common.mp4': 'p1' } };
  const r = new PagesReceiver(env);
  r.resume();
  await r.idle();
  assert.equal(f.submitted.length, 1);
  assert.equal(f.submitted[0].list.items.length, 2);
  assert.equal(sent(f, 'done')[0].message, '2 files queued');
});

test('resume leaves done pages alone', async () => {
  const { f, env } = setup();
  f.store[JOBS] = stored('done', { outcome: 'ok', message: '2 files queued', endedAt: T0 });
  const r = new PagesReceiver(env);
  r.resume();
  await r.idle();
  assert.equal(f.told.length, 0);
});

test("done pages older than 10 minutes are dropped when jobs are written, and with them their run's files", async () => {
  const { f, r } = setup();
  await r.handle(go(), senderFor());
  await r.idle();
  assert.ok(f.store[SENT][RUN]);
  f.clock += KEEP_DONE_MS + 1;
  f.items[900] = [];
  await r.handle(go('p1', 900, RUN2), senderFor());
  await r.idle();
  assert.equal(f.store[JOBS][`${RUN}/p1`], undefined);
  assert.equal(f.store[SENT][RUN], undefined);
});

test("a jobs write that fails keeps the run's files (the worker's queue answers {changed: false} without next)", async () => {
  const { f, env } = setup({ items: { 813: [entry('http://127.0.0.1:8765/pagemedia/common.mp4')] } });
  f.store[SENT] = { [RUN]: { 'http://127.0.0.1:8765/pagemedia/common.mp4': 'p1' } };
  const update = env.update;
  let fail = true;
  env.update = async (key, change) => {
    if (key === JOBS && fail) {
      fail = false;
      return { changed: false };
    }
    return update(key, change);
  };
  const r = new PagesReceiver(env);
  await r.handle(go('p2', 813, RUN, 2), senderFor());
  assert.deepEqual(f.store[SENT][RUN], { 'http://127.0.0.1:8765/pagemedia/common.mp4': 'p1' });
});

// --- the activity log ---

test('the activity: what came in and what went out goes to the engine, line by line, in order', async () => {
  const { f, r } = setup();
  await r.handle(hello(), senderFor(OTHER));
  await r.handle(go(), senderFor());
  await r.idle();
  const log = f.reported;
  assert.deepEqual(log[0], { at: T0, dir: 'in', controller: OTHER, type: 'hello', result: 'not_allowed' });
  assert.deepEqual(log[1], { at: T0, dir: 'in', controller: CTRL, type: 'go', pageId: 'p1', page: '1/12', result: 'ok' });
  const done = log.find(l => l.type === 'done');
  assert.deepEqual(done, { at: T0, dir: 'out', controller: CTRL, type: 'done', pageId: 'p1', page: '1/12', text: 'ok · 2 files queued', result: 'ok' });
  assert.equal(f.store[OLD_LOG], undefined, 'never kept in this extension\'s storage: the engine keeps the last 200');
});

test("a line that can't reach the engine never stops an answer", async () => {
  const { f, r } = setup({ reportFails: true });
  assert.equal((await r.handle(hello(), senderFor())).ok, true);
  assert.equal((await r.handle(go(), senderFor())).ok, true);
  await r.idle();
  assert.equal(sent(f, 'done').length, 1, 'the page was still worked and reported');
});

// --- helpers ---

test('batchName: site, page and the run and page ids; at most 200 bytes', () => {
  assert.equal(batchName({ site: 'example.com', page: { index: 5, total: 100 }, runId: RUN, pageId: 'p5' }),
    `example.com page 5/100 · ${RUN} p5`);
  const long = batchName({ site: 'a'.repeat(253), page: { index: 10000, total: 10000 }, runId: RUN, pageId: 'p10000' });
  assert.ok(new TextEncoder().encode(long).length <= 200);
  assert.match(long, new RegExp(`${RUN} p10000$`));
});

test('readSettings: defaults, IDs kept only when valid, the wait kept within 0-60 s', () => {
  assert.deepEqual(readSettings(undefined), { allowed: [], settleS: 2 });
  assert.deepEqual(readSettings({ allowed: [CTRL, 'nope', 42, CTRL.toUpperCase()], settleS: 99 }), { allowed: [CTRL], settleS: 60 });
  assert.deepEqual(readSettings({ allowed: 'x', settleS: -1 }), { allowed: [], settleS: 0 });
  assert.deepEqual(readSettings({ settleS: 'soon' }), { allowed: [], settleS: 2 });
});
