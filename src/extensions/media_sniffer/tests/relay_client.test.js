// SPDX-License-Identifier: GPL-3.0-or-later
// node --test src/extensions/media_sniffer/tests/

import { test as nodeTest } from 'node:test';

// A call that never settles must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { RelayClient, NOT_REGISTERED } from '../lib/relay_client.js';

// A fake Chrome: connectNative gives ports the test drives by hand.
function fakeChrome() {
  const ports = [];
  let lastError;
  const connect = () => {
    const port = {
      posted: [], closed: false, messageFns: [], disconnectFns: [],
      onMessage: { addListener: (fn) => port.messageFns.push(fn) },
      onDisconnect: { addListener: (fn) => port.disconnectFns.push(fn) },
      postMessage(msg) {
        if (port.closed) throw new Error('Attempting to use a disconnected port object');
        port.posted.push(structuredClone(msg));
      },
      disconnect() { port.closed = true; },
      // test side
      send(msg) { for (const fn of port.messageFns) fn(msg); },
      exit(error) { // the relay exits, or can't start
        port.closed = true;
        lastError = error ? { message: error } : undefined;
        for (const fn of port.disconnectFns) fn(port);
        lastError = undefined;
      },
      sent(type) { return port.posted.filter(m => m.type === type); },
    };
    ports.push(port);
    return port;
  };
  return { ports, connect, lastError: () => lastError?.message };
}

// A clock the test moves by hand.
function fakeClock() {
  let now = 0, next = 1;
  const timers = new Map();
  return {
    setTimeout(fn, ms) { timers.set(next, { at: now + ms, fn }); return next++; },
    clearTimeout(id) { timers.delete(id); },
    pending() { return [...timers.values()].map(t => t.at - now).sort((a, b) => a - b); },
    tick(ms) {
      const until = now + ms;
      for (;;) {
        const due = [...timers.entries()].filter(([, t]) => t.at <= until).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        timers.delete(due[0]);
        now = due[1].at;
        due[1].fn();
      }
      now = until;
    },
  };
}

function setup(options = {}) {
  const chrome = fakeChrome();
  const clock = fakeClock();
  const statuses = [], events = [];
  const relay = new RelayClient({
    connect: chrome.connect, lastError: chrome.lastError, timers: clock,
    onStatus: (s) => statuses.push(structuredClone(s)), onEvent: (name, data) => events.push([name, data]),
    ...options,
  });
  return { chrome, clock, relay, statuses, events };
}

// The relay's answer to the first hello and subscribe on port.
function greet(port) {
  const [hello] = port.sent('hello');
  port.send({ id: hello.id, type: 'hello', relay: '0.1.0-dev', engine: { version: '0.1.0-dev', uptime: 3, browserConnected: false } });
  const [sub] = port.sent('subscribe');
  port.send({ id: sub.id, type: 'subscribed' });
  port.send({ type: 'engine', connected: true });
}

const flush = () => new Promise(resolve => setImmediate(resolve));

test('start opens one port, says hello and subscribes', async () => {
  const { chrome, relay, statuses } = setup();
  relay.start();
  relay.start(); // a second call while connected does nothing
  assert.equal(chrome.ports.length, 1);
  const [port] = chrome.ports;
  assert.equal(port.sent('hello').length, 1);
  assert.equal(port.sent('subscribe').length, 1);
  assert.equal(relay.status.relay, 'connecting');

  greet(port);
  await flush();
  assert.equal(relay.status.relay, 'connected');
  assert.equal(relay.status.version, '0.1.0-dev');
  assert.deepEqual(relay.status.engine, { connected: true, version: '0.1.0-dev' });
  assert.equal(statuses.at(-1).relay, 'connected');
  relay.start();
  assert.equal(chrome.ports.length, 1);
});

test('api calls get their own reply, in any order', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  const a = relay.api('GET', '/batches');
  const b = relay.api('POST', '/batches', { list: { items: [{ url: 'https://a.example/v.mp4' }] } });
  const [ma, mb] = port.sent('api');
  assert.deepEqual([ma.method, ma.path, mb.method, mb.body.list.items[0].url], ['GET', '/batches', 'POST', 'https://a.example/v.mp4']);
  assert.notEqual(ma.id, mb.id);
  port.send({ id: mb.id, type: 'reply', status: 201, contentType: 'application/json', body: { batchId: 'b1' } });
  port.send({ id: ma.id, type: 'reply', status: 200, contentType: 'text/csv', text: 'a,b\n' });
  assert.deepEqual(await b, { status: 201, contentType: 'application/json', body: { batchId: 'b1' } });
  assert.deepEqual(await a, { status: 200, contentType: 'text/csv', text: 'a,b\n' });
});

test('an engine error status is a reply, not a failure', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const p = relay.api('GET', '/jobs/nope');
  const [m] = port.sent('api');
  const error = { error: { code: 'not_found', message: 'no such job' } };
  port.send({ id: m.id, type: 'reply', status: 404, contentType: 'application/json', body: error });
  assert.deepEqual(await p, { status: 404, contentType: 'application/json', body: error });
});

test('a relay error rejects with its code', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const p = relay.api('GET', '/events');
  const [m] = port.sent('api');
  port.send({ id: m.id, type: 'error', error: { code: 'bad_request', message: 'path not allowed' } });
  await assert.rejects(p, (err) => err.code === 'bad_request' && /path not allowed/.test(err.message));
});

test('a reply in parts is joined, then parsed', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const p = relay.api('GET', '/jobs');
  const [m] = port.sent('api');
  const text = JSON.stringify({ jobs: [{ id: 'é1' }, { id: 'j2' }] });
  port.send({ id: m.id, type: 'reply-part', text: text.slice(0, 10) });
  port.send({ id: m.id, type: 'reply-part', text: text.slice(10) });
  port.send({ id: m.id, type: 'reply', status: 200, contentType: 'application/json; charset=utf-8', parts: 2 });
  assert.deepEqual(await p, { status: 200, contentType: 'application/json; charset=utf-8', body: JSON.parse(text) });
});

test('a reply with missing parts is refused', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const p = relay.api('GET', '/jobs');
  const [m] = port.sent('api');
  port.send({ id: m.id, type: 'reply-part', text: '{"jobs":' });
  port.send({ id: m.id, type: 'reply', status: 200, contentType: 'application/json', parts: 2 });
  await assert.rejects(p, /1 of 2 parts/);
});

test('events go to onEvent; engine messages change the status', async () => {
  const { chrome, relay, events } = setup();
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ type: 'event', event: 'job', data: { id: 'j1', state: 'downloading' } });
  port.send({ type: 'engine', connected: false, message: 'the engine stopped' });
  assert.deepEqual(events, [['job', { id: 'j1', state: 'downloading' }]]);
  assert.deepEqual(relay.status.engine, { connected: false, version: '0.1.0-dev', message: 'the engine stopped' });
  port.send({ type: 'engine', connected: true });
  assert.deepEqual(relay.status.engine, { connected: true, version: '0.1.0-dev' });
});

test('hello without an engine: the relay is up, the engine is not', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const [hello] = port.sent('hello');
  port.send({ id: hello.id, type: 'error', error: { code: 'engine_unavailable', message: 'start the engine yourself with `hubdl serve`' } });
  await flush();
  assert.equal(relay.status.relay, 'connected');
  assert.deepEqual(relay.status.engine, { connected: false, message: 'start the engine yourself with `hubdl serve`' });
});

test('after the relay exits: waiting calls fail, are never resent, and a new port opens', async () => {
  const { chrome, clock, relay } = setup({ firstRetry: 1000, maxRetry: 8000 });
  relay.start();
  const [first] = chrome.ports;
  greet(first);
  const p = relay.api('POST', '/batches', { list: { items: [] } });
  first.exit();
  await assert.rejects(p, /relay stopped/);
  assert.equal(relay.status.relay, 'down');
  assert.equal(chrome.ports.length, 1, 'waits before reconnecting');

  clock.tick(999);
  assert.equal(chrome.ports.length, 1);
  clock.tick(1);
  assert.equal(chrome.ports.length, 2);
  const second = chrome.ports[1];
  assert.equal(second.sent('api').length, 0, 'the POST is not sent twice');
  assert.equal(second.sent('hello').length, 1);
  assert.equal(second.sent('subscribe').length, 1);
  greet(second);
  await flush();
  assert.equal(relay.status.relay, 'connected');
});

test('reconnects back off while the relay keeps failing, and reset once it answers', async () => {
  const { chrome, clock, relay, statuses } = setup({ firstRetry: 1000, maxRetry: 8000 });
  relay.start();
  const waits = [];
  for (let i = 0; i < 6; i++) {
    chrome.ports.at(-1).exit('Specified native messaging host not found.');
    waits.push(clock.pending()[0]);
    clock.tick(clock.pending()[0]);
  }
  assert.deepEqual(waits, [1000, 2000, 4000, 8000, 8000, 8000]);
  assert.equal(chrome.ports.length, 7);
  const down = statuses.findLast(s => s.relay === 'down');
  assert.equal(down.error, 'Specified native messaging host not found.');
  assert.equal(down.notInstalled, true);

  greet(chrome.ports.at(-1));
  await flush();
  chrome.ports.at(-1).exit();
  assert.deepEqual(clock.pending(), [1000], 'a relay that answered starts over at the first wait');
});

test('retryNow skips the wait, and does nothing while connected', () => {
  const { chrome, clock, relay } = setup({ firstRetry: 1000, maxRetry: 60000 });
  relay.start();
  for (let i = 0; i < 4; i++) {
    chrome.ports.at(-1).exit('Specified native messaging host not found.');
    clock.tick(clock.pending()[0]);
  }
  chrome.ports.at(-1).exit('Specified native messaging host not found.');
  assert.deepEqual(clock.pending(), [16000]);
  relay.retryNow();
  assert.equal(chrome.ports.length, 6);
  assert.deepEqual(clock.pending().filter(ms => ms > 0 && ms !== 30000), [], 'the planned retry is cancelled');
  relay.retryNow();
  assert.equal(chrome.ports.length, 6, 'one port at a time');
  chrome.ports.at(-1).exit('Specified native messaging host not found.');
  assert.deepEqual(clock.pending().filter(ms => ms !== 30000), [1000], 'the wait starts over');
});

test('messages from an old port are ignored', async () => {
  const { chrome, clock, relay } = setup();
  relay.start();
  const [old] = chrome.ports;
  greet(old);
  old.exit();
  clock.tick(1000);
  const fresh = chrome.ports[1];
  const [hello] = fresh.sent('hello');
  old.send({ id: hello.id, type: 'hello', relay: 'old', engine: {} });
  old.send({ type: 'engine', connected: false });
  assert.equal(relay.status.relay, 'connecting');
  old.exit('late'); // a second disconnect from the old port
  assert.equal(chrome.ports.length, 2);
  assert.equal(relay.status.relay, 'connecting');
});

test('a call with no answer times out and is not resent', async () => {
  const { chrome, clock, relay } = setup({ timeout: 5000 });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  const p = relay.api('GET', '/health');
  clock.tick(5000);
  await assert.rejects(p, /no answer from the relay within 5 s/);
  assert.equal(port.sent('api').length, 1);
  const [m] = port.sent('api');
  port.send({ id: m.id, type: 'reply', status: 200, contentType: 'application/json', body: {} }); // late: ignored
});

test('a call with no relay fails at once', async () => {
  const { chrome, relay } = setup();
  relay.start();
  chrome.ports[0].exit('Specified native messaging host not found.');
  await assert.rejects(relay.api('GET', '/health'), /not connected to the relay/);
});

test('messages for other ids or types are ignored', async () => {
  const { chrome, relay, events } = setup();
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  const p = relay.api('GET', '/health');
  port.send({ id: 'c1', type: 'cookie-request', url: 'https://a.example/' }); // no provider: ignored
  port.send({ id: 999, type: 'reply', status: 200, contentType: 'application/json', body: {} });
  port.send({ type: 'error', error: { code: 'bad_message', message: 'not a JSON object' } });
  port.send('nonsense');
  port.send(null);
  const [m] = port.sent('api');
  port.send({ id: m.id, type: 'reply', status: 200, contentType: 'application/json', body: { version: 'x' } });
  assert.deepEqual((await p).body, { version: 'x' });
  assert.deepEqual(events, []);
});

test('stop closes the port and stays stopped', async () => {
  const { chrome, clock, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  const p = relay.api('GET', '/health');
  relay.stop();
  assert.equal(port.closed, true);
  await assert.rejects(p, /relay stopped/);
  clock.tick(120000);
  assert.equal(chrome.ports.length, 1);
});

test('connectNative throwing counts as an exit', () => {
  const { clock, relay } = setup({ connect: () => { throw new Error('Access to the native messaging host was disabled'); } });
  relay.start();
  assert.equal(relay.status.relay, 'down');
  assert.equal(relay.status.error, 'Access to the native messaging host was disabled');
  assert.deepEqual(clock.pending(), [1000]);
});

test('with a cookie provider, every port says provide too', async () => {
  const { chrome, relay } = setup({ onCookieRequest: async () => ({ cookie: '' }) });
  relay.start();
  assert.deepEqual(chrome.ports[0].posted.map(m => m.type), ['hello', 'subscribe', 'provide']);
  chrome.ports[0].exit('Native host has exited.');
  relay.retryNow();
  assert.deepEqual(chrome.ports[1].posted.map(m => m.type), ['hello', 'subscribe', 'provide']);
});

test('without one, the relay is never asked to poll for cookies', () => {
  const { chrome, relay } = setup();
  relay.start();
  assert.equal(chrome.ports[0].sent('provide').length, 0);
});

test('a cookie request is answered on the same port with the same id', async () => {
  const asked = [];
  const { chrome, relay } = setup({
    onCookieRequest: async (url) => { asked.push(url); return { cookie: 'demo_session=letmein' }; },
  });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'c12', type: 'cookie-request', url: 'http://127.0.0.1:8000/videos/demo.mp4' });
  await flush();
  assert.deepEqual(asked, ['http://127.0.0.1:8000/videos/demo.mp4']);
  assert.deepEqual(port.sent('cookie-reply'), [{ type: 'cookie-reply', id: 'c12', cookie: 'demo_session=letmein' }]);
});

test('a provider that fails or says why still gets an answer to the relay', async () => {
  let n = 0;
  const { chrome, relay } = setup({
    onCookieRequest: async () => {
      n++;
      if (n === 1) throw new Error('no permission');
      return { cookie: '', error: 'not an http or https address' };
    },
  });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'c1', type: 'cookie-request', url: 'https://a.example/' });
  port.send({ id: 'c2', type: 'cookie-request', url: 'blob:https://a.example/1' });
  await flush();
  assert.deepEqual(port.sent('cookie-reply'), [
    { type: 'cookie-reply', id: 'c1', cookie: '', error: 'no permission' },
    { type: 'cookie-reply', id: 'c2', cookie: '', error: 'not an http or https address' },
  ]);
});

test('an answer for a port that closed meanwhile is dropped, not sent to the next relay', async () => {
  let release;
  const { chrome, relay } = setup({
    onCookieRequest: () => new Promise(resolve => { release = resolve; }),
  });
  relay.start();
  const [first] = chrome.ports;
  greet(first);
  first.send({ id: 'c1', type: 'cookie-request', url: 'https://a.example/' });
  await flush();
  first.exit('Native host has exited.');
  relay.retryNow();
  const [, second] = chrome.ports;
  release({ cookie: 'session=secret' });
  await flush();
  assert.equal(first.sent('cookie-reply').length, 0);
  assert.equal(second.sent('cookie-reply').length, 0);
});

test('a provider that answers nothing still answers the relay, with no cookie', async () => {
  const { chrome, relay } = setup({ onCookieRequest: async () => null });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'c1', type: 'cookie-request', url: 'https://a.example/' });
  await flush();
  assert.deepEqual(port.sent('cookie-reply'), [{ type: 'cookie-reply', id: 'c1', cookie: '' }]);
});

test('a cookie request without a string id is ignored', async () => {
  let asked = 0;
  const { chrome, relay } = setup({ onCookieRequest: async () => { asked++; return { cookie: 'x=1' }; } });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ type: 'cookie-request', url: 'https://a.example/' });
  port.send({ id: 5, type: 'cookie-request', url: 'https://a.example/' });
  await flush();
  assert.equal(asked, 0);
  assert.equal(port.sent('cookie-reply').length, 0);
});

// --- Resolve requests (T18c) ---

// resolver is an onResolveRequest the test settles by hand: calls[i] = {url, signal, needsYou, answer}.
function resolver() {
  const calls = [];
  const fn = (url, { signal, needsYou }) => new Promise((answer) => calls.push({ url, signal, needsYou, answer }));
  return { calls, fn };
}

test('with only a resolver, every port says provide too', () => {
  const { chrome, relay } = setup({ onResolveRequest: async () => ({ status: 'none' }) });
  relay.start();
  assert.equal(chrome.ports[0].sent('provide').length, 1);
});

test('a resolve request gets needs-you replies, then one final answer, on the same port and id', async () => {
  const r = resolver();
  const { chrome, relay } = setup({ onResolveRequest: r.fn });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'r7', type: 'resolve-request', url: 'http://127.0.0.1:8765/' });
  port.send({ id: 'r7', type: 'resolve-request', url: 'http://127.0.0.1:8765/' }); // the same one again: ignored
  await flush();
  assert.equal(r.calls.length, 1);
  assert.equal(r.calls[0].url, 'http://127.0.0.1:8765/');
  r.calls[0].needsYou();
  r.calls[0].needsYou();
  const media = { url: 'http://127.0.0.1:8765/videos/demo.mp4', contentType: 'video/mp4', size: 5, headers: { Referer: 'http://127.0.0.1:8765/' } };
  r.calls[0].answer({ status: 'found', media });
  await flush();
  assert.deepEqual(port.sent('resolve-reply'), [
    { type: 'resolve-reply', id: 'r7', status: 'needs-you' },
    { type: 'resolve-reply', id: 'r7', status: 'needs-you' },
    { type: 'resolve-reply', id: 'r7', status: 'found', media },
  ]);
  assert.equal(relay.resolves.size, 0);
});

test('final answers other than found carry no media; odd answers say closed', async () => {
  const answers = [{ status: 'playlist', media: { url: 'x' } }, null, { status: 'needs-you' }, { status: 7 }];
  let n = 0;
  const { chrome, relay } = setup({
    onResolveRequest: async () => {
      const a = answers[n++];
      if (n === 4) throw new Error('tabs.create failed');
      return a;
    },
  });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  for (const id of ['r1', 'r2', 'r3', 'r4']) port.send({ id, type: 'resolve-request', url: 'https://a.example/' });
  await flush();
  assert.deepEqual(port.sent('resolve-reply'), [
    { type: 'resolve-reply', id: 'r1', status: 'playlist' },
    { type: 'resolve-reply', id: 'r2', status: 'closed' },
    { type: 'resolve-reply', id: 'r3', status: 'closed' },
    { type: 'resolve-reply', id: 'r4', status: 'closed' },
  ]);
});

test('a cancel aborts the resolve, and nothing more is sent for it', async () => {
  const r = resolver();
  const { chrome, relay } = setup({ onResolveRequest: r.fn });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'r1', type: 'resolve-request', url: 'https://a.example/' });
  port.send({ id: 'r2', type: 'resolve-request', url: 'https://b.example/' });
  await flush();
  port.send({ id: 'r1', type: 'resolve-cancel' });
  port.send({ id: 'r9', type: 'resolve-cancel' }); // not ours: nothing happens
  assert.equal(r.calls[0].signal.aborted, true);
  assert.equal(r.calls[1].signal.aborted, false);
  r.calls[0].needsYou();
  r.calls[0].answer({ status: 'closed' });
  r.calls[1].answer({ status: 'none' });
  await flush();
  assert.deepEqual(port.sent('resolve-reply'), [{ type: 'resolve-reply', id: 'r2', status: 'none' }]);
});

test('the port closing aborts every resolve; their answers reach no relay', async () => {
  const r = resolver();
  const { chrome, relay } = setup({ onResolveRequest: r.fn });
  relay.start();
  const [first] = chrome.ports;
  greet(first);
  first.send({ id: 'r1', type: 'resolve-request', url: 'https://a.example/' });
  await flush();
  first.exit('Native host has exited.');
  assert.equal(r.calls[0].signal.aborted, true);
  relay.retryNow();
  const [, second] = chrome.ports;
  r.calls[0].needsYou();
  r.calls[0].answer({ status: 'found', media: { url: 'https://cdn.example/v.mp4' } });
  await flush();
  assert.equal(first.sent('resolve-reply').length + second.sent('resolve-reply').length, 0);
  second.send({ id: 'r1', type: 'resolve-request', url: 'https://a.example/' }); // the new relay asks again
  await flush();
  assert.equal(r.calls.length, 2);
});

test('a resolve request without a string id, or without a resolver, is ignored', async () => {
  const r = resolver();
  const { chrome, relay } = setup({ onResolveRequest: r.fn });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ type: 'resolve-request', url: 'https://a.example/' });
  port.send({ id: 5, type: 'resolve-request', url: 'https://a.example/' });
  await flush();
  assert.equal(r.calls.length, 0);

  const other = setup({ onCookieRequest: async () => ({ cookie: '' }) });
  other.relay.start();
  const [p] = other.chrome.ports;
  greet(p);
  p.send({ id: 'r1', type: 'resolve-request', url: 'https://a.example/' });
  await flush();
  assert.equal(p.sent('resolve-reply').length, 0);
});

test('a resolve request with click: true passes click on; anything else is no click', async () => {
  const r = resolver();
  const { chrome, relay } = setup({ onResolveRequest: (url, options) => { r.calls.push({ url, click: options.click }); return new Promise(() => {}); } });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 'r1', type: 'resolve-request', url: 'https://a.example/', click: true });
  port.send({ id: 'r2', type: 'resolve-request', url: 'https://b.example/' });
  port.send({ id: 'r3', type: 'resolve-request', url: 'https://c.example/', click: 'yes' });
  await flush();
  assert.deepEqual(r.calls.map(c => c.click), [true, false, false]);
});

// Spec v2 contract 11: a token request is answered from this Chrome session, on the same port, with the
// same id; '' when there is none, and a failure still gets an answer.
test('a token request is answered on the same port with the same id', async () => {
  const kept = { 'https://api.example/v.mp4': 'Bearer KEPT' };
  const { chrome, relay } = setup({
    onTokenRequest: async (url) => kept[url] || '',
  });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  assert.equal(port.sent('provide').length, 1, 'a token provider offers to answer');
  port.send({ id: 't1', type: 'token-request', url: 'https://api.example/v.mp4' });
  port.send({ id: 't2', type: 'token-request', url: 'https://api.example/other.mp4' });
  await flush();
  assert.deepEqual(port.sent('token-reply'), [
    { type: 'token-reply', id: 't1', token: 'Bearer KEPT' },
    { type: 'token-reply', id: 't2', token: '' },
  ]);
});

test('a token provider that fails still answers', async () => {
  const { chrome, relay } = setup({ onTokenRequest: async () => { throw new Error('storage gone'); } });
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  port.send({ id: 't3', type: 'token-request', url: 'https://x/' });
  await flush();
  assert.deepEqual(port.sent('token-reply'), [{ type: 'token-reply', id: 't3', token: '', error: 'storage gone' }]);
});

// An engine from before Settings moved into the app may still send `open-settings`: there is no page to open now,
// so it is ignored, and nothing goes back.
test('an old open-settings message is ignored', async () => {
  const { chrome, relay } = setup();
  relay.start();
  const [port] = chrome.ports;
  greet(port);
  const before = port.posted.length;
  port.send({ type: 'open-settings' });
  await flush();
  assert.equal(port.posted.length, before, 'no answer');
});

test('an unregistered relay tells the user to open the app, never to run hubdl install', () => {
  assert.equal(NOT_REGISTERED, "HubDownload isn't connected to Chrome yet: open the HubDownload app once");
  for (const file of ['../pages/popup.js', '../background.js']) {
    assert.ok(!readFileSync(new URL(file, import.meta.url), 'utf8').includes('hubdl install'), file);
  }
});
