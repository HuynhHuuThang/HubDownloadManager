// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The fake receiver (src/extensions/test_doubles/fake_receiver/): the real background.js against a fake chrome.*, with mocked
// timers, one mode at a time. It stands in for HubDownload until HubDownload has its side of the protocol.

import { test as nodeTest, mock, before, beforeEach } from 'node:test';

// A wait that never ends must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { makeMessage, ok, PROTO } from '../lib/protocol.js';

const CONTROLLER = 'abcdefghijklmnopabcdefghijklmnop';
const STRANGER = 'ponmlkjihgfedcbaponmlkjihgfedcba';
const RUN = '20261112-090000-a1b2c3';
const T0 = Date.UTC(2026, 10, 12, 9, 0, 0);

function event() {
  const fns = [];
  return { fns, addListener: (fn) => fns.push(fn) };
}

const data = {};
const sent = []; // what the fake receiver sent to the controller: { to, message }
let controllerReply = ok();
const chrome = {
  runtime: {
    id: 'emfbbknpnbdfpgemdjnlfcljbojgopdm',
    getManifest: () => ({ version: '0.1.0' }),
    onMessageExternal: event(),
    onStartup: event(),
    onInstalled: event(),
    async sendMessage(to, message) {
      sent.push({ to, message });
      return controllerReply;
    },
  },
  storage: {
    local: {
      async get(key) {
        return key in data ? { [key]: structuredClone(data[key]) } : {};
      },
      async set(items) {
        Object.assign(data, structuredClone(items));
      },
    },
    onChanged: event(),
  },
  alarms: { create() {}, onAlarm: event() },
};

const flush = async () => {
  for (let i = 0; i < 20; i++) await new Promise((resolve) => setImmediate(resolve));
};

// Sends one message as an extension would; resolves with the reply, 'no reply', or 'not ours'.
async function ask(message, from = CONTROLLER) {
  let reply = 'no reply';
  const results = chrome.runtime.onMessageExternal.fns.map((fn) => fn(message, { id: from }, (r) => { reply = r; }));
  if (!results.includes(true)) return 'not ours';
  await flush();
  return reply;
}

async function wait(ms) {
  mock.timers.tick(ms);
  await flush();
}

const go = (pageId = 'p1') => makeMessage('go', {
  runId: RUN, pageId, tabId: 7, url: 'https://site.example/page/1/', site: 'site.example', page: { index: 1, total: 3 },
});
const status = (pageId = 'p1') => makeMessage('status', { runId: RUN, pageId });
const sentTypes = () => sent.map((s) => s.message.type);

async function setup(settings) {
  data.settings = { allowed: [CONTROLLER], doneAfterS: 2, progressEveryS: 5, lateDoneS: 60, ...settings };
}

before(async () => {
  mock.timers.enable({ apis: ['setTimeout', 'Date'], now: T0 });
  globalThis.chrome = chrome;
  await import('../../test_doubles/fake_receiver/background.js');
});

beforeEach(async () => {
  await wait(24 * 3600 * 1000); // let any timer left by the previous test run out
  for (const key of Object.keys(data)) delete data[key];
  sent.length = 0;
  controllerReply = ok();
});

test('its protocol.js is a byte-identical copy of the controller\'s', () => {
  const read = (path) => readFileSync(new URL(path, import.meta.url));
  assert.ok(read('../../test_doubles/fake_receiver/protocol.js').equals(read('../lib/protocol.js')));
});

test('messages that aren\'t ours get no answer at all', async () => {
  await setup({ mode: 'ok' });
  assert.equal(await ask({ hello: 'world' }), 'not ours');
  assert.equal(await ask({ ...go(), proto: 'other' }), 'not ours');
});

test('a sender that isn\'t allowed gets not_allowed; an empty list allows nobody', async () => {
  await setup({ mode: 'ok' });
  assert.equal((await ask(go(), STRANGER)).error.code, 'not_allowed');
  await setup({ mode: 'ok', allowed: [] });
  assert.equal((await ask(go())).error.code, 'not_allowed');
});

test('a broken message gets the protocol\'s error', async () => {
  await setup({ mode: 'ok' });
  assert.equal((await ask({ ...go(), tabId: -1 })).error.code, 'bad_message');
  assert.equal((await ask(makeMessage('fetch', { runId: RUN, pageId: 'p1' }))).error.code, 'unknown_type');
  assert.equal((await ask(makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok' }))).error.code, 'unknown_type');
});

test('hello answers with version 1 and its name', async () => {
  await setup({ mode: 'ok' });
  assert.deepEqual(await ask(makeMessage('hello', { versions: [1], controller: { name: 'C', version: '1' } })),
    ok({ v: 1, receiver: { name: 'Fake receiver', version: '0.1.0' } }));
  assert.equal((await ask(makeMessage('hello', { versions: [2], controller: { name: 'C', version: '1' } }))).error.code,
    'unsupported_version');
});

test('mode ok: accepts go, then sends done after doneAfterS', async () => {
  await setup({ mode: 'ok', doneAfterS: 2 });
  assert.deepEqual(await ask(go()), ok());
  assert.deepEqual(await ask(status()), ok({ state: 'working' }));
  await wait(1999);
  assert.deepEqual(sent, []);
  await wait(1);
  assert.deepEqual(sent, [{ to: CONTROLLER, message: makeMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok', message: 'fake receiver: done after 2 s' }) }]);
  const after = await ask(status());
  assert.equal(after.state, 'done');
  assert.equal(after.outcome, 'ok');
});

test('mode slow: progress every progressEveryS until done', async () => {
  await setup({ mode: 'slow', doneAfterS: 12, progressEveryS: 5 });
  await ask(go());
  await wait(12_000);
  assert.deepEqual(sentTypes(), ['progress', 'progress', 'done']);
  // no progress at the moment it is done
  sent.length = 0;
  await setup({ mode: 'slow', doneAfterS: 10, progressEveryS: 5 });
  await ask(go('p2'));
  await wait(10_000);
  assert.deepEqual(sentTypes(), ['progress', 'done']);
});

test('mode silent: no answer to anything, not even hello', async () => {
  await setup({ mode: 'silent' });
  assert.equal(await ask(makeMessage('hello', { versions: [1], controller: { name: 'C', version: '1' } })), 'no reply');
  assert.equal(await ask(go()), 'no reply');
});

test('mode accept-then-silent: go is accepted, then nothing: no status answer, no done', async () => {
  await setup({ mode: 'accept-then-silent' });
  assert.deepEqual(await ask(go()), ok());
  assert.equal(await ask(status()), 'no reply');
  await wait(3600_000);
  assert.deepEqual(sent, []);
});

test('modes busy and not-ready decline go', async () => {
  await setup({ mode: 'decline-busy' });
  assert.equal((await ask(go())).error.code, 'busy');
  await setup({ mode: 'not-ready' });
  assert.equal((await ask(go())).error.code, 'not_ready');
});

test('mode forget: go is accepted, status says unknown, no done', async () => {
  await setup({ mode: 'forget' });
  assert.deepEqual(await ask(go()), ok());
  assert.deepEqual(await ask(status()), ok({ state: 'unknown' }));
  await wait(3600_000);
  assert.deepEqual(sent, []);
});

test('mode late-done: done comes only after lateDoneS', async () => {
  await setup({ mode: 'late-done', lateDoneS: 60 });
  await ask(go());
  await wait(59_999);
  assert.deepEqual(sent, []);
  await wait(1);
  assert.deepEqual(sentTypes(), ['done']);
});

test('cancel stops the work: no done, and status says unknown', async () => {
  await setup({ mode: 'ok', doneAfterS: 2 });
  await ask(go());
  assert.deepEqual(await ask(makeMessage('cancel', { runId: RUN, pageId: 'p1', reason: 'timeout' })), ok());
  await wait(5000);
  assert.deepEqual(sent, []);
  assert.deepEqual(await ask(status()), ok({ state: 'unknown' }));
});

test('status for a page it never saw is unknown, and a finished page is forgotten after 10 minutes', async () => {
  await setup({ mode: 'ok', doneAfterS: 2 });
  assert.deepEqual(await ask(status('p9')), ok({ state: 'unknown' }));
  await ask(go());
  await wait(2000);
  assert.equal((await ask(status())).state, 'done');
  await wait(10 * 60_000);
  assert.equal((await ask(status())).state, 'done', 'kept for 10 minutes');
  await wait(1);
  assert.deepEqual(await ask(status()), ok({ state: 'unknown' }));
});

test('a progress answered unknown_page stops the work', async () => {
  await setup({ mode: 'slow', doneAfterS: 30, progressEveryS: 5 });
  await ask(go());
  controllerReply = { ok: false, error: { code: 'unknown_page', message: 'too late' } };
  await wait(30_000);
  assert.deepEqual(sentTypes(), ['progress']);
});

test('every message in and out is logged for the popup', async () => {
  await setup({ mode: 'ok', doneAfterS: 2 });
  await ask(go());
  await wait(2000);
  const log = data.log;
  assert.deepEqual(log.map((e) => [e.dir, e.type]), [['in', 'go'], ['out', 'done']]);
  assert.equal(log[0].from, CONTROLLER);
  assert.equal(log[0].site, 'site.example', 'the site a go names is logged');
  assert.deepEqual(log[0].reply, ok());
  assert.ok(log.every((e) => e.at >= T0));
  assert.equal(PROTO, 'hubdl-pages');
});
