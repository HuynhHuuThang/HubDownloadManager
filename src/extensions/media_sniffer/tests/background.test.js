// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"
//
// Loads the real background.js against a fake chrome.*, to check the wiring: requests in,
// tabs in session storage out, one relay port, cookie requests answered, the popup's Download, and
// resolve requests opening a tab (the resolver's clock is tested in tab_resolver.test.js), log mode and scan.

import { test as nodeTest, before } from 'node:test';

// A call that never settles must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);
import assert from 'node:assert/strict';
import { NOT_REGISTERED } from '../lib/relay_client.js';
import { refuse } from '../lib/protocol.js';

function event() {
  const fns = [];
  return { fns, addListener: (fn) => fns.push(fn), fire: (...args) => fns.forEach(fn => fn(...args)) };
}

const session = { resolveTabs: [55] }; // a resolve tab a stopped worker left open
const local = {};
let scanFrames = []; // what each frame's scanFrame answers, for the next scan
const badges = [];
const tabCalls = [];
let nextTab = 60;
const ports = [];
const cookieQueries = [];
const toPages = []; // what the worker told the content scripts
const toControllers = []; // what the worker sent other extensions (the Pagination Controller)
// The engine's Pagination Controller settings and activity (GET/PUT /pages/settings, POST /pages/activity): the fake
// relay port answers those calls itself, as the engine would, unless enginePages.down says it can't be reached.
const enginePages = { allowed: [], settleS: 2, saved: false, receivers: [], down: false };
const pagesPuts = [];
const pagesActivity = [];
function answerPages(port, m) {
  if (m.type !== 'api' || !String(m.path).startsWith('/pages/') || enginePages.down) return;
  const answer = (status, body) => queueMicrotask(() => port.onMessage.fire({ id: m.id, type: 'reply', status, contentType: 'application/json', body }));
  const { down, ...shown } = enginePages;
  if (m.method === 'GET' && m.path === '/pages/settings') return answer(200, structuredClone(shown));
  if (m.method === 'PUT' && m.path === '/pages/settings') {
    pagesPuts.push(structuredClone(m.body));
    Object.assign(enginePages, structuredClone(m.body), { saved: true });
    const { down: _, ...now } = enginePages;
    return answer(200, structuredClone(now));
  }
  if (m.method === 'POST' && m.path === '/pages/activity') {
    pagesActivity.push(structuredClone(m.body));
    return answer(204, undefined);
  }
}
const chrome = {
  runtime: {
    id: 'abcdefghijklmnopabcdefghijklmnop',
    lastError: undefined,
    getURL: (path = '') => `chrome-extension://abcdefghijklmnopabcdefghijklmnop/${path}`,
    onMessage: event(),
    onMessageExternal: event(),
    onConnect: event(),
    getManifest: () => ({ name: 'HubDownload Media Sniffer', version: '1.5.0' }),
    async sendMessage(to, message) {
      toControllers.push({ to, message });
      return { ok: true };
    },
    connectNative(name) {
      const port = {
        name, posted: [], onMessage: event(), onDisconnect: event(),
        postMessage: (m) => { port.posted.push(m); answerPages(port, m); }, disconnect() {},
      };
      ports.push(port);
      return port;
    },
  },
  storage: {
    session: {
      async get(keys) {
        const out = {};
        for (const k of [].concat(keys)) if (k in session) out[k] = structuredClone(session[k]);
        return out;
      },
      async set(items) { Object.assign(session, structuredClone(items)); },
      async remove(key) { delete session[key]; },
    },
    local: {
      async get(keys) {
        const out = {};
        for (const k of [].concat(keys)) if (k in local) out[k] = structuredClone(local[k]);
        return out;
      },
      async set(items) { Object.assign(local, structuredClone(items)); },
      async remove(key) { delete local[key]; },
    },
  },
  action: { setBadgeText: async (b) => { badges.push(b); } },
  tabs: {
    onRemoved: event(),
    onUpdated: event(),
    async create(opts) { tabCalls.push(['create', opts]); return { id: nextTab++, windowId: 2, status: 'loading' }; },
    async update(id, opts) { tabCalls.push(['update', id, opts]); return {}; },
    async remove(id) { tabCalls.push(['remove', id]); },
    async get(tabId) {
      if (tabId === 812) return { id: 812, url: 'http://127.0.0.1:8765/pages/', title: 'Listing, page 1 of 12' };
      if (![7, 8, 9].includes(tabId)) throw new Error(`No tab with id: ${tabId}.`);
      if (tabId === 7) return { id: 7, url: 'https://a.example/watch', title: 'Watch A' };
      return { id: tabId, url: `https://tab${tabId}.example/page`, title: `Page ${tabId}` };
    },
    async sendMessage(tabId, message, to) {
      toPages.push([tabId, message.type, to.documentId]);
      throw new Error('Could not establish connection. Receiving end does not exist.');
    },
    async query() { return [{ id: 7 }, { id: 8 }, { id: 9 }]; },
  },
  cookies: {
    async getAll(query) {
      cookieQueries.push(query);
      return [{ name: 'session', value: 'secret', path: '/' }];
    },
  },
  windows: { async update(id, opts) { tabCalls.push(['window', id, opts]); return {}; } },
  scripting: {
    async executeScript({ target, func }) {
      if (func.name !== 'scanFrame') return [];
      if (target.tabId === 666) throw new Error('Cannot access a chrome:// URL');
      return scanFrames.map(result => ({ result }));
    },
  },
  webRequest: { onSendHeaders: event(), onHeadersReceived: event(), onErrorOccurred: event() },
};

const realSetTimeout = globalThis.setTimeout;

before(async () => {
  globalThis.chrome = chrome;
  // The relay client's 30 s call timeouts would keep this process alive after the tests.
  globalThis.setTimeout = (fn, ms, ...args) => {
    const timer = realSetTimeout(fn, ms, ...args);
    timer.unref();
    return timer;
  };
  await import('../background.js');
});

const settle = () => new Promise(resolve => realSetTimeout(resolve, 20));

const popup = { id: chrome.runtime.id, url: chrome.runtime.getURL('pages/popup.html') };

// message sends msg as sender would, and resolves with the answer (undefined when there is none).
function message(msg, sender = popup) {
  return new Promise((resolve) => {
    let waiting = false;
    for (const fn of chrome.runtime.onMessage.fns) if (fn(msg, sender, resolve) === true) waiting = true;
    if (!waiting) resolve(undefined);
  });
}
let nextRequest = 1;

// One request from a tab (7 unless said), as Chrome reports it.
function request(url, { tabId = 7, type = 'media', status = 200, contentType = 'video/mp4', length = '1000', headers, extra = [], documentId = 'DOC-7' } = {}) {
  const requestId = String(nextRequest++);
  chrome.webRequest.onSendHeaders.fire({
    requestId, tabId, type, url,
    requestHeaders: headers ?? [{ name: 'Referer', value: 'https://a.example/watch' }, { name: 'Cookie', value: 'session=secret' }],
  });
  chrome.webRequest.onHeadersReceived.fire({
    requestId, tabId, url, statusCode: status, documentId,
    responseHeaders: [{ name: 'Content-Type', value: contentType }, { name: 'Content-Length', value: length }, ...extra],
  });
}

// engineTakesLog plays the engine's POST /log (T35): it answers every log request the worker sent on port, as the
// engine would, until no more come, and keeps what arrived in engineLog.
const engineLog = [];
const answeredLog = new Set();
async function engineTakesLog(port = ports[0]) {
  for (;;) {
    await settle();
    const call = port.posted.find(m => m.type === 'api' && m.method === 'POST' && m.path === '/log' && !answeredLog.has(m.id));
    if (!call) return;
    answeredLog.add(call.id);
    for (const e of call.body) if (!engineLog.some(x => x.url === e.url)) engineLog.push(structuredClone(e));
    port.onMessage.fire({ id: call.id, type: 'reply', status: 200, contentType: 'application/json', body: { added: call.body.length, changed: 0 } });
  }
}

test('one relay port, opened at start, says hello, subscribes and provides cookies', () => {
  assert.equal(ports.length, 1);
  assert.equal(ports[0].name, 'com.hubdownload.relay');
  assert.deepEqual(ports[0].posted.map(m => m.type), ['hello', 'subscribe', 'provide']);
});

test('the relay status reaches session storage', async () => {
  const [port] = ports;
  const hello = port.posted.find(m => m.type === 'hello');
  port.onMessage.fire({ id: hello.id, type: 'hello', relay: '0.1.0-dev', engine: { version: '0.1.0-dev' } });
  await settle();
  assert.equal(session.relay.relay, 'connected');
  assert.deepEqual(session.relay.engine, { connected: true, version: '0.1.0-dev' });
});

test('requests become the tab\'s list, without cookies', async () => {
  request('https://a.example/', { type: 'main_frame', contentType: 'text/html' });
  request('https://a.example/a.mp4');
  request('https://a.example/a.mp4'); // again
  request('https://a.example/m.m3u8', { contentType: 'application/vnd.apple.mpegURL' });
  request('https://a.example/s1.ts', { contentType: 'video/mp2t' });
  request('https://a.example/gone.mp4', { status: 404 });
  request('https://a.example/app.js', { contentType: 'text/javascript' });
  await settle();

  const tab = session['tab:7'];
  assert.deepEqual(tab.items.map(i => [i.url, i.kind, i.tag ?? '']), [
    ['https://a.example/a.mp4', 'media', ''],
    ['https://a.example/m.m3u8', 'playlist', 'HLS'],
  ]);
  assert.equal(tab.items[0].size, 1000);
  assert.equal(tab.items[1].contentType, 'application/vnd.apple.mpegurl');
  assert.equal(tab.segments, 1);
  assert.deepEqual(tab.items[0].requestHeaders, [{ name: 'Referer', value: 'https://a.example/watch' }]);
  assert.doesNotMatch(JSON.stringify(session), /secret/, 'no cookie value in session storage');
  assert.deepEqual(badges.filter(b => b.tabId === 7).at(-1), { tabId: 7, text: '2' });
});

// Contract 16.7.
test('a captured item keeps the documents that asked for it', async () => {
  request('https://a.example/m.m3u8', { contentType: 'application/vnd.apple.mpegurl', documentId: 'DOC-FRAME' });
  request('https://a.example/old-chrome.mp4', { documentId: null });
  await settle();
  const documents = Object.fromEntries(session['tab:7'].items.map(i => [i.url, i.documents]));
  assert.deepEqual(documents, {
    'https://a.example/a.mp4': ['DOC-7'],
    'https://a.example/m.m3u8': ['DOC-7', 'DOC-FRAME'],
    'https://a.example/old-chrome.mp4': [],
  });
});

test('a new page or a closed tab forgets the list', async () => {
  request('https://a.example/next', { type: 'main_frame', contentType: 'text/html' });
  await settle();
  assert.equal(session['tab:7'], undefined);
  request('https://a.example/b.mp4');
  await settle();
  assert.equal(session['tab:7'].items.length, 1);
  chrome.tabs.onRemoved.fire(7);
  await settle();
  assert.equal(session['tab:7'], undefined);
});

test('a cookie request is answered from chrome.cookies, live', async () => {
  const [port] = ports;
  port.onMessage.fire({ id: 'c3', type: 'cookie-request', url: 'https://a.example/b.mp4' });
  await settle();
  assert.deepEqual(cookieQueries, [{ url: 'https://a.example/b.mp4' }]);
  assert.deepEqual(port.posted.filter(m => m.type === 'cookie-reply'),
    [{ type: 'cookie-reply', id: 'c3', cookie: 'session=secret' }]);
  assert.doesNotMatch(JSON.stringify(session), /secret/, 'the answer is not kept');
});

test('Download sends the captured item to the engine as a one-item batch', async () => {
  request('https://a.example/c.mp4');
  await settle();
  const [port] = ports;
  const answer = message({ type: 'download', tabId: 7, url: 'https://a.example/c.mp4' });
  await settle();
  const call = port.posted.findLast(m => m.type === 'api');
  assert.equal(call.method, 'POST');
  assert.equal(call.path, '/batches');
  const [item] = call.body.list.items;
  assert.equal(item.url, 'https://a.example/c.mp4');
  assert.equal(item.page, 'https://a.example/watch');
  assert.equal(item.title, 'Watch A');
  assert.equal(item.size, 1000);
  assert.ok(!Number.isNaN(Date.parse(item.capturedAt)), 'capturedAt is a time');
  assert.deepEqual(item.headers, { Referer: 'https://a.example/watch' });
  assert.equal(call.body.list.includesCredentials, false);
  assert.doesNotMatch(JSON.stringify(call.body), /secret/, 'no cookie in the batch');
  assert.doesNotMatch(JSON.stringify(call.body), /documents|DOC-/, 'nor the documents it came from (contract 16.7)');

  port.onMessage.fire({ id: call.id, type: 'reply', status: 201, contentType: 'application/json',
    body: { batchId: 'b1', jobIds: ['j1'], warnings: [] } });
  assert.deepEqual(await answer, { ok: true, message: 'Added to HubDownload', batchId: 'b1' });
});

test("Download answers why when it can't", async () => {
  const [port] = ports;
  const before = port.posted.length;
  assert.deepEqual(await message({ type: 'download', tabId: 7, url: 'https://a.example/never.mp4' }),
    { ok: false, message: 'That item is gone: reload the page and try again.' });
  assert.equal(port.posted.length, before, 'nothing sent to the engine');
});

// Spec v2 contract 13: a playlist downloads like a file; the engine makes it a stream job. Its own
// size (a few KB of text) isn't sent as the video's.
test('Download sends a playlist too', async () => {
  request('https://a.example/p.m3u8', { contentType: 'application/vnd.apple.mpegurl' });
  await settle();
  const [port] = ports;
  const answer = message({ type: 'download', tabId: 7, url: 'https://a.example/p.m3u8' });
  await settle();
  const call = port.posted.findLast(m => m.type === 'api');
  const [item] = call.body.list.items;
  assert.equal(item.url, 'https://a.example/p.m3u8');
  assert.equal(item.contentType, 'application/vnd.apple.mpegurl');
  assert.equal(item.size, undefined, "the playlist's own size is not the video's");
  assert.equal(item.title, 'Watch A', 'the page title: it names the joined file');
  port.onMessage.fire({ id: call.id, type: 'reply', status: 201, contentType: 'application/json',
    body: { batchId: 'b2', jobIds: ['j2'], warnings: [] } });
  assert.deepEqual(await answer, { ok: true, message: 'Added to HubDownload', batchId: 'b2' });
});

test("web pages and injected scripts can't ask for a download", async () => {
  const [port] = ports;
  const before = port.posted.length;
  for (const sender of [
    { id: chrome.runtime.id, url: 'https://evil.example/', tab: { id: 7 } }, // a content script
    { id: 'someotherextensionidxxxxxxxxxxxx', url: 'chrome-extension://someotherextensionidxxxxxxxxxxxx/x.html' },
    {},
  ]) {
    assert.equal(await message({ type: 'download', tabId: 7, url: 'https://a.example/c.mp4' }, sender), undefined);
  }
  assert.equal(port.posted.length, before);
});

test('a resolve tab left by a stopped worker is closed at start', () => {
  assert.deepEqual(tabCalls.filter(c => c[0] === 'remove'), [['remove', 55]]);
});

test('a resolve request opens a muted background tab; closed after the video played, it answers found', async () => {
  const [port] = ports;
  port.onMessage.fire({ id: 'r5', type: 'resolve-request', url: 'http://127.0.0.1:8765/' });
  await settle();
  assert.deepEqual(tabCalls.slice(-2), [['create', { url: 'http://127.0.0.1:8765/', active: false }], ['update', 60, { muted: true }]]);
  assert.deepEqual(session.resolveTabs, [60]);
  request('http://127.0.0.1:8765/videos/demo.mp4', { tabId: 60, length: '12345',
    headers: [{ name: 'Referer', value: 'http://127.0.0.1:8765/' }, { name: 'User-Agent', value: 'Chrome/140' }, { name: 'Cookie', value: 'demo_session=letmein' }] });
  request('https://a.example/elsewhere.mp4', { tabId: 8, length: '99999999' }); // another tab
  chrome.tabs.onRemoved.fire(60); // the user closes it
  await settle();
  assert.deepEqual(port.posted.filter(m => m.type === 'resolve-reply'), [{
    type: 'resolve-reply', id: 'r5', status: 'found',
    media: { url: 'http://127.0.0.1:8765/videos/demo.mp4', contentType: 'video/mp4', size: 12345,
      headers: { Referer: 'http://127.0.0.1:8765/', 'User-Agent': 'Chrome/140' } },
  }]);
  assert.equal(session.resolveTabs, undefined);
  assert.doesNotMatch(JSON.stringify(port.posted), /letmein/, 'no cookie in the answer');
});

test('a bot check brings the resolve tab forward with needs-you; a cancel closes the tab', async () => {
  const [port] = ports;
  port.onMessage.fire({ id: 'r6', type: 'resolve-request', url: 'https://site.example/watch' });
  await settle();
  request('https://site.example/watch', { tabId: 61, type: 'main_frame', status: 403, contentType: 'text/html',
    extra: [{ name: 'cf-mitigated', value: 'challenge' }] });
  request('https://site.example/other', { tabId: 7, type: 'main_frame', status: 403, contentType: 'text/html',
    extra: [{ name: 'cf-mitigated', value: 'challenge' }] }); // not a resolve tab
  await settle();
  assert.deepEqual(port.posted.filter(m => m.id === 'r6'), [{ type: 'resolve-reply', id: 'r6', status: 'needs-you' }]);
  assert.ok(tabCalls.some(c => c[0] === 'update' && c[1] === 61 && c[2].active === true));
  assert.ok(tabCalls.some(c => c[0] === 'window' && c[1] === 2 && c[2].focused === true));
  assert.ok(!tabCalls.some(c => c[0] === 'update' && c[1] === 7));
  port.onMessage.fire({ id: 'r6', type: 'resolve-cancel' });
  await settle();
  assert.deepEqual(tabCalls.at(-1), ['remove', 61]);
  assert.equal(port.posted.filter(m => m.id === 'r6').length, 1, 'nothing after the cancel');
  assert.equal(session.resolveTabs, undefined);
});

// --- Log mode and scan (T19) ---

test('log mode is off by default: nothing is logged', () => {
  assert.equal(local.log, undefined);
  assert.equal(local.logOutbox, undefined);
  assert.equal(local.logOn, undefined);
});

test("log mode on: REC on every tab, and files from 3 tabs reach the engine's log once each, with no cookie", async () => {
  assert.deepEqual(await message({ type: 'log-mode', on: true }), { ok: true });
  await settle();
  assert.equal(local.logOn, true);
  const last = (tabId) => badges.filter(b => b.tabId === tabId).at(-1)?.text;
  assert.deepEqual([7, 8, 9].map(last), ['REC', 'REC', 'REC']);
  assert.ok(badges.some(b => b.tabId === undefined && b.text === 'REC'), 'the global badge too');

  request('https://a.example/one.mp4');
  request('https://a.example/one.mp4'); // again: one entry
  request('https://b.example/two.webm', { tabId: 8, contentType: 'video/webm' });
  request('https://c.example/three.m3u8', { tabId: 9, contentType: 'application/vnd.apple.mpegurl' });
  request('https://c.example/s1.ts', { tabId: 9, contentType: 'video/mp2t' }); // a segment: never
  request('https://api.example/four.mp4', { tabId: 8, headers: [{ name: 'Authorization', value: 'Bearer TOKEN' }, { name: 'Cookie', value: 'session=secret' }] });
  await settle();
  assert.ok(local.logOutbox.length > 0, 'they wait in the outbox until the engine answers');
  assert.doesNotMatch(JSON.stringify(local), /secret|TOKEN/, 'no cookie or Authorization value waits on disk');
  await engineTakesLog();
  assert.equal(local.logOutbox, undefined, 'the engine took them all: nothing waits');
  assert.equal(local.log, undefined, "log mode doesn't write v1's log any more");
  assert.deepEqual(engineLog.map(e => [e.url, e.kind, e.page, e.title]), [
    ['https://a.example/one.mp4', 'media', 'https://a.example/watch', 'Watch A'],
    ['https://b.example/two.webm', 'media', 'https://tab8.example/page', 'Page 8'],
    ['https://c.example/three.m3u8', 'playlist', 'https://tab9.example/page', 'Page 9'],
    ['https://api.example/four.mp4', 'media', 'https://tab8.example/page', 'Page 8'],
  ]);
  assert.equal(engineLog[3].hasAuthorization, true);
  assert.doesNotMatch(JSON.stringify(engineLog), /secret|TOKEN/, 'no cookie or Authorization value goes to the engine');
  assert.doesNotMatch(JSON.stringify(engineLog), /documents|DOC-/, 'nor the documents an item came from (contract 16.7)');
  assert.deepEqual(session.logAuth, { 'https://api.example/four.mp4': 'Bearer TOKEN' }, 'Authorization in memory only');
  assert.equal(badges.filter(b => b.tabId === 8).at(-1).text, 'REC', 'REC, not the count');
  request('https://a.example/next-page', { type: 'main_frame', contentType: 'text/html' }); // tab 7 moves on
  await settle();
  assert.equal(badges.filter(b => b.tabId === 7).at(-1).text, 'REC', 'a new page keeps REC');
});

test('the engine\'s resolve tabs are not logged', async () => {
  const [port] = ports;
  port.onMessage.fire({ id: 'r9', type: 'resolve-request', url: 'https://site.example/watch' });
  await settle();
  const tabId = tabCalls.filter(c => c[0] === 'create').at(-1)[1] && nextTab - 1;
  request('https://cdn.example/resolved.mp4', { tabId });
  await settle();
  await engineTakesLog();
  assert.ok(!engineLog.some(e => e.url === 'https://cdn.example/resolved.mp4'));
  assert.equal(local.logOutbox, undefined);
  port.onMessage.fire({ id: 'r9', type: 'resolve-cancel' });
  await settle();
});

test('Scan page adds what the frames show to the tab and the log, following no link', async () => {
  scanFrames = [
    { page: 'https://a.example/watch', found: [
      { url: 'https://a.example/never-loaded.mp4', from: 'video', type: '' },
      { url: 'https://a.example/list.m3u8', from: 'link', type: '' },
      { url: 'blob:https://a.example/1', from: 'video', type: '' },
      { url: 'https://a.example/one.mp4', from: 'link', type: '' }, // logged already
    ] },
    { page: 'https://frame.example/embed', found: [{ url: 'https://frame.example/f.webm', from: 'source', type: 'video/webm' }] },
  ];
  const answer = await message({ type: 'scan', tabId: 7 });
  await settle();
  assert.deepEqual(answer, { ok: true, media: 3, playlists: 1, streams: 1 });
  const tab = session['tab:7'];
  assert.ok(tab.items.some(i => i.url === 'https://a.example/never-loaded.mp4' && i.scanned));
  assert.deepEqual(tab.streams, ['blob:https://a.example/1']);
  await engineTakesLog();
  const scanned = engineLog.filter(e => e.scanned).map(e => [e.url, e.headers?.Referer]);
  assert.deepEqual(scanned, [
    ['https://a.example/never-loaded.mp4', 'https://a.example/watch'],
    ['https://a.example/list.m3u8', 'https://a.example/watch'],
    ['https://frame.example/f.webm', 'https://frame.example/embed'],
  ]);
  assert.equal(engineLog.filter(e => e.url === 'https://a.example/one.mp4').length, 1);
  assert.ok(!engineLog.some(e => e.url.startsWith('blob:')), 'a stream has nothing to download: never logged');
});

test('a page that can\'t be scanned says why', async () => {
  const answer = await message({ type: 'scan', tabId: 666 });
  assert.equal(answer.ok, false);
  assert.match(answer.message, /can't be scanned/);
});

test('only the extension\'s own pages can turn log mode on or scan', async () => {
  const page = { id: chrome.runtime.id, url: 'https://evil.example/', tab: { id: 7 } };
  assert.equal(await message({ type: 'log-mode', on: false }, page), undefined);
  assert.equal(await message({ type: 'scan', tabId: 7 }, page), undefined);
  assert.equal(local.logOn, true);
});

test("the popup gets the engine's count, what waits, and what needs re-capture", async () => {
  const [port] = ports;
  const answer = message({ type: 'log-state' });
  await settle();
  const call = port.posted.findLast(m => m.type === 'api');
  assert.deepEqual([call.method, call.path], ['GET', '/log']);
  port.onMessage.fire({ id: call.id, type: 'reply', status: 200, contentType: 'application/json',
    body: [...engineLog, { url: 'https://old.example/gone.mp4', kind: 'media', title: 'Old', hasAuthorization: true }] });
  const state = await answer;
  assert.equal(state.ok, true);
  assert.equal(state.on, true);
  assert.equal(state.count, engineLog.length + 1);
  assert.equal(state.waiting, 0);
  assert.deepEqual(state.recapture.map(r => r.where), ['Old'], 'four.mp4 still has its token in this session');
});

test('the engine asks for a kept token: answered from session memory, by exact URL', async () => {
  const [port] = ports;
  port.onMessage.fire({ id: 't1', type: 'token-request', url: 'https://api.example/four.mp4' });
  port.onMessage.fire({ id: 't2', type: 'token-request', url: 'https://api.example/four.mp4?other' });
  await settle();
  assert.deepEqual(port.posted.filter(m => m.type === 'token-reply'), [
    { type: 'token-reply', id: 't1', token: 'Bearer TOKEN' }, { type: 'token-reply', id: 't2', token: '' },
  ]);
});

test('log mode off: the counts come back, and nothing more is logged', async () => {
  const before = engineLog.length;
  await message({ type: 'log-mode', on: 'false' }); // only true turns it on
  await settle();
  assert.equal(local.logOn, false);
  assert.equal(badges.filter(b => b.tabId === 7).at(-1).text, String(session['tab:7'].items.length));
  assert.equal(badges.filter(b => b.tabId === 9).at(-1).text, '1');
  request('https://a.example/after.mp4');
  await settle();
  await engineTakesLog();
  assert.equal(engineLog.length, before, 'nothing more is sent');
  assert.equal(local.logOutbox, undefined, 'nor kept');
});

// --- The app's pages (T39) ---
// The Downloads, Review log and Settings pages moved into the desktop app; their calls went with them.

const popupPage = { id: chrome.runtime.id, url: chrome.runtime.getURL('pages/popup.html') };

function pagePort(sender = popupPage, name = 'events') {
  const port = { name, sender, posted: [], disconnected: false, onDisconnect: event(),
    postMessage(m) { port.posted.push(structuredClone(m)); }, disconnect() { port.disconnected = true; } };
  chrome.runtime.onConnect.fire(port);
  return port;
}

// reply answers the relay's last api call.
function reply(status, body, extra = {}) {
  const [port] = ports;
  const call = port.posted.findLast(m => m.type === 'api');
  port.onMessage.fire({ id: call.id, type: 'reply', status, contentType: 'application/json', body, ...extra });
  return call;
}

test('an open page gets every engine event; web pages and other names are turned away', async () => {
  const page = pagePort();
  const evil = pagePort({ id: chrome.runtime.id, url: 'https://evil.example/', tab: { id: 7 } });
  const other = pagePort(popupPage, 'something-else');
  assert.equal(evil.disconnected, true);
  assert.equal(other.disconnected, true);
  const [port] = ports;
  port.onMessage.fire({ type: 'event', event: 'job', data: { id: 'j1', batchId: 'b1', state: 'downloading', received: 10 } });
  port.onMessage.fire({ type: 'event', event: 'batch', data: { id: 'b1', jobs: 1 } });
  assert.deepEqual(page.posted, [
    { name: 'job', data: { id: 'j1', batchId: 'b1', state: 'downloading', received: 10 } },
    { name: 'batch', data: { id: 'b1', jobs: 1 } },
  ]);
  assert.equal(evil.posted.length, 0);
  page.onDisconnect.fire(page);
  port.onMessage.fire({ type: 'event', event: 'job', data: { id: 'j1' } });
  assert.equal(page.posted.length, 2, 'a closed page gets nothing more');
});

test('when the engine comes back, open pages are told to reload', async () => {
  const page = pagePort();
  const [port] = ports;
  port.onMessage.fire({ type: 'engine', connected: false, message: 'stopped' });
  port.onMessage.fire({ type: 'engine', connected: true });
  assert.deepEqual(page.posted.map(m => m.name), ['status', 'reload', 'status']);
  port.onMessage.fire({ type: 'engine', connected: true });
  assert.deepEqual(page.posted.map(m => m.name), ['status', 'reload', 'status', 'status'], 'only when it was down');
  page.onDisconnect.fire(page);
});

test("web pages can't use the engine calls", async () => {
  const page = { id: chrome.runtime.id, url: 'https://evil.example/', tab: { id: 7 } };
  for (const msg of [{ type: 'ui-show', page: 'review' }, { type: 'ui-show', page: 'settings' }, { type: 'start-app' }]) {
    assert.equal(await message(msg, page), undefined, msg.type);
  }
});

test('Review log, All downloads and Settings ask the engine to show the app on that page', async () => {
  for (const page of ['review', 'downloads', 'settings']) {
    const answer = message({ type: 'ui-show', page });
    await settle();
    const call = reply(202, { app: 'started' });
    assert.deepEqual([call.method, call.path, call.body], ['POST', '/ui/show', { page }]);
    assert.deepEqual(await answer, { ok: true, app: 'started' });
  }
  const failing = message({ type: 'ui-show', page: 'review' });
  await settle();
  reply(503, { error: { code: 'app_unavailable', message: "can't start the HubDownload app: hubdownload.exe isn't next to hubdl.exe" } });
  assert.equal((await failing).message, "can't start the HubDownload app: hubdownload.exe isn't next to hubdl.exe");
  const before = ports[0].posted.length;
  assert.deepEqual(await message({ type: 'ui-show', page: '../settings' }), { ok: false, message: 'not a page of the HubDownload app' });
  assert.equal(ports[0].posted.length, before, 'nothing sent');
});

test('Start HubDownload asks the relay for the engine, once more after an engine that just went away', async () => {
  const [port] = ports;
  const lastApi = () => port.posted.findLast(m => m.type === 'api');
  const answer = message({ type: 'start-app' });
  await settle();
  const first = lastApi();
  assert.deepEqual([first.method, first.path], ['GET', '/health']);
  port.onMessage.fire({ id: first.id, type: 'error', error: { code: 'engine_unavailable', message: 'the engine stopped answering' } });
  await settle();
  const second = lastApi();
  assert.notEqual(second.id, first.id, 'asked again');
  port.onMessage.fire({ id: second.id, type: 'reply', status: 200, contentType: 'application/json', body: { version: '2.0.0-dev' } });
  assert.deepEqual(await answer, { ok: true });

  const failing = message({ type: 'start-app' });
  for (let i = 0; i < 2; i++) {
    await settle();
    port.onMessage.fire({ id: lastApi().id, type: 'error', error: { code: 'engine_unavailable', message: "the engine didn't start within 15s" } });
  }
  assert.deepEqual(await failing, { ok: false, message: "the engine didn't start within 15s" });
});

test('the relay port reopens after the relay exits', async () => {
  chrome.runtime.lastError = { message: 'Native host has exited.' };
  ports[0].onDisconnect.fire(ports[0]);
  chrome.runtime.lastError = undefined;
  await settle();
  assert.equal(session.relay.relay, 'down');
  assert.equal(session.relay.error, 'Native host has exited.');
  await message({ type: 'relay-retry' }, { id: chrome.runtime.id, url: 'https://evil.example/' });
  assert.equal(ports.length, 1, 'only our own pages can ask');
  await message({ type: 'relay-retry' }); // the popup opened
  assert.equal(ports.length, 2);
  assert.deepEqual(ports[1].posted.map(m => m.type), ['hello', 'subscribe', 'provide']);
});

// --- The Pagination Controller (spec contract 15) ---

const CTRL = 'cdefghijklmnopabcdefghijklmnopab';
const RUN = '20261121-093000-a1b2c3';
const controller = { id: CTRL, url: `chrome-extension://${CTRL}/background.js` };
const makePagesMessage = (type, fields = {}) => ({ proto: 'hubdl-pages', v: 1, type, ...fields });
const pageGo = (pageId, tabId = 812, index = 1) => makePagesMessage('go', {
  runId: RUN, pageId, tabId, url: 'http://127.0.0.1:8765/pages/', site: '127.0.0.1', page: { index, total: 12 },
});

// external sends msg as another extension would, and resolves with the answer (undefined when there is none).
function external(msg, sender = controller) {
  return new Promise((resolve) => {
    let waiting = false;
    for (const fn of chrome.runtime.onMessageExternal.fns) if (fn(msg, sender, resolve) === true) waiting = true;
    if (!waiting) resolve(undefined);
  });
}

// batchCall waits for the worker's POST /batches on port, the first one after the calls already seen.
async function batchCall(port, seen = 0) {
  for (let i = 0; i < 100; i++) {
    const calls = port.posted.filter(m => m.type === 'api' && m.method === 'POST' && m.path === '/batches');
    if (calls.length > seen) return calls[seen];
    await settle();
  }
  return undefined;
}

test("another extension's own messages get no answer; ours from a controller not allowed get not_allowed, naming it", async () => {
  assert.equal(await external({ type: 'ping' }), undefined);
  const reply = await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }));
  assert.equal(reply.error.code, 'not_allowed');
  assert.match(reply.error.message, new RegExp(CTRL));
});

test('an allowed controller gets hello: version 1, and this extension by its manifest', async () => {
  Object.assign(enginePages, { allowed: [CTRL], settleS: 0, saved: true }); // saved in the app's Settings page
  const reply = await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }));
  assert.deepEqual(reply, { ok: true, v: 1, receiver: { name: 'HubDownload Media Sniffer', version: '1.5.0' } });
});

test('go waits for the relay to say hello, then the tab is scanned, its media queued as one batch, and done goes to the controller', async () => {
  const port = ports.at(-1); // reopened by the relay-retry test: still saying hello
  assert.equal(session.relay.relay, 'connecting');
  request('http://127.0.0.1:8765/pages/', { tabId: 812, type: 'main_frame', contentType: 'text/html' });
  request('http://127.0.0.1:8765/pagemedia/played.mp4', { tabId: 812, headers: [{ name: 'Referer', value: 'http://127.0.0.1:8765/pages/' }, { name: 'Cookie', value: 'session=secret' }] });
  scanFrames = [{
    page: 'http://127.0.0.1:8765/pages/',
    found: [{ url: 'http://127.0.0.1:8765/pagemedia/page-1.mp4', from: 'link', type: '' }, { url: 'blob:http://127.0.0.1:8765/a1', from: 'video', type: '' }],
  }];
  const replied = external(pageGo('p1'));
  await settle();
  const hello = port.posted.find(m => m.type === 'hello');
  port.onMessage.fire({ id: hello.id, type: 'hello', relay: '2.1.0-dev', engine: { version: '2.1.0-dev' } });
  assert.deepEqual(await replied, { ok: true });

  // The engine had just gone away: the relay says so, and the batch is sent once more (the relay starts the app).
  const first = await batchCall(port);
  assert.ok(first, 'POST /batches went to the relay');
  port.onMessage.fire({ id: first.id, type: 'error', error: { code: 'engine_unavailable', message: 'the engine stopped answering' } });
  const call = await batchCall(port, 1);
  assert.ok(call, 'sent again after engine_unavailable');
  assert.equal(call.body.name, `127.0.0.1 page 1/12 · ${RUN} p1`);
  assert.deepEqual(call.body.list.items.map(i => i.url), ['http://127.0.0.1:8765/pagemedia/played.mp4', 'http://127.0.0.1:8765/pagemedia/page-1.mp4']);
  assert.equal(call.body.list.items[0].page, 'http://127.0.0.1:8765/pages/');
  assert.doesNotMatch(JSON.stringify(call.body), /secret/, 'no cookie in the batch');
  port.onMessage.fire({ id: call.id, type: 'reply', status: 201, contentType: 'application/json', body: { batchId: 'b1', jobIds: ['j1', 'j2'], warnings: [] } });
  for (let i = 0; i < 50 && !toControllers.some(t => t.message.type === 'done'); i++) await settle();

  const toCtrl = toControllers.filter(t => t.to === CTRL).map(t => t.message);
  assert.deepEqual(toCtrl.filter(m => m.type === 'progress').map(m => m.message), ['looking for media', 'sending 2 files to the engine']);
  assert.deepEqual(toCtrl.find(m => m.type === 'done'), makePagesMessage('done', { runId: RUN, pageId: 'p1', outcome: 'ok', message: '2 files queued' }));
  assert.deepEqual(await external(makePagesMessage('status', { runId: RUN, pageId: 'p1' })), { ok: true, state: 'done', outcome: 'ok', message: '2 files queued' });
  assert.ok(toControllers.every(t => t.to === CTRL), 'nothing goes to any other extension');
  assert.ok(!tabCalls.some(c => c.includes(812)), 'the page tab is never touched');
});

test("cancel is answered for any page; a closed tab's page ends failed", async () => {
  assert.deepEqual(await external(makePagesMessage('cancel', { runId: RUN, pageId: 'p99', reason: 'stopped' })), { ok: true });
  const before = toControllers.length;
  assert.deepEqual(await external(pageGo('p2', 4040, 2)), { ok: true });
  for (let i = 0; i < 50 && !toControllers.slice(before).some(t => t.message.type === 'done'); i++) await settle();
  const done = toControllers.slice(before).find(t => t.message.type === 'done')?.message;
  assert.deepEqual([done?.outcome, done?.message], ['failed', "the page's tab was closed"]);
});

test('when the engine connects, the Pagination Controller settings are read, so 1.5.0\'s move over at once', async () => {
  Object.assign(enginePages, { allowed: [], settleS: 2, saved: false });
  local.pagesSettings = { allowed: [CTRL], settleS: 5 };
  const port = ports.at(-1);
  port.onMessage.fire({ type: 'engine', connected: false, message: 'stopped' });
  port.onMessage.fire({ type: 'engine', connected: true });
  for (let i = 0; i < 20 && !enginePages.saved; i++) await settle();
  assert.deepEqual(pagesPuts.at(-1), { allowed: [CTRL], settleS: 5 }, 'no controller message was needed');
  assert.equal(enginePages.saved, true);
  pagesPuts.length = 0;
  Object.assign(enginePages, { allowed: [CTRL], settleS: 0, saved: true });
});

test("the controllers 1.5.0 allowed here move to the engine once, while it has none saved; then the engine's count", async () => {
  assert.deepEqual(pagesPuts, [], 'nothing moved while the engine had saved settings');
  Object.assign(enginePages, { allowed: [], settleS: 2, saved: false }); // an engine that never saved any
  local.pagesSettings = { allowed: [CTRL], settleS: 0 }; // what extension 1.5.0's Settings page saved
  const reply = await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }));
  assert.deepEqual(reply, { ok: true, v: 1, receiver: { name: 'HubDownload Media Sniffer', version: '1.5.0' } });
  assert.deepEqual(pagesPuts, [{ allowed: [CTRL], settleS: 0 }]);
  assert.equal(enginePages.saved, true);

  // Saved in the app: the engine's settings win over the copy kept here, at once.
  enginePages.allowed = [];
  const refused = await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }));
  assert.equal(refused.error.code, 'not_allowed');
  assert.deepEqual(local.pagesSettings, { allowed: [], settleS: 0 }, 'the copy kept here follows the engine');
  assert.equal(pagesPuts.length, 1, 'never moved again once the engine has saved settings');
  enginePages.allowed = [CTRL];
  assert.equal((await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }))).ok, true);
});

test("while the engine can't answer, the last copy read is used, so hello and status still get an answer", async () => {
  enginePages.down = true;
  const started = Date.now();
  const reply = await external(makePagesMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }));
  enginePages.down = false;
  assert.equal(reply.ok, true, `answered from the copy kept here: ${JSON.stringify(reply)}`);
  assert.ok(Date.now() - started < 4500, 'within the controller\'s 5 s');
});

test('each message and answer goes to the engine as an activity line', async () => {
  const lines = pagesActivity.filter(l => l.type === 'hello');
  assert.ok(lines.length >= 2);
  assert.deepEqual(Object.keys(lines.at(-1)).sort(), ['at', 'controller', 'dir', 'result', 'type']);
  assert.equal(lines.at(-1).dir, 'in');
  assert.equal(local.pagesLog, undefined, 'nothing kept in storage');
});

// Last, since it starts a second worker on the same fake Chrome: a worker that starts while log mode is on
// (Chrome restarted, or the worker was stopped) keeps logging and shows REC.
test('a restarted worker remembers log mode', async () => {
  local.logOn = true;
  const before = badges.length;
  await import('../background.js?restarted');
  await settle();
  assert.ok(badges.slice(before).some(b => b.tabId === undefined && b.text === 'REC'));
  request('https://a.example/after-restart.mp4');
  await settle();
  assert.equal(local.logOutbox.filter(e => e.url === 'https://a.example/after-restart.mp4').length, 1, 'waits for the engine');
});

test("v1's log moves to the engine when it first answers, and is deleted once the engine confirms", async () => {
  const port = ports.at(-1); // the restarted worker's: its engine hasn't answered yet
  const v1 = [{ url: 'https://v1.example/kept.mp4', kind: 'media', fileName: 'named.mp4', folder: 'talks' }, { url: 'https://v1.example/two.mp4', kind: 'media' }];
  local.log = structuredClone(v1);
  assert.ok(!port.posted.some(m => m.type === 'api' && m.path === '/log'), 'nothing sent before the engine answers');
  const hello = port.posted.find(m => m.type === 'hello');
  port.onMessage.fire({ id: hello.id, type: 'hello', relay: '2.0.0', engine: { version: '2.0.0' } });
  await settle();
  const first = port.posted.find(m => m.type === 'api' && m.path === '/log');
  assert.deepEqual(first.body, v1, "v1's log first, its names and folders too");
  assert.deepEqual(local.log, v1, 'not deleted before the engine confirms');
  await engineTakesLog(port);
  assert.equal(local.log, undefined, 'deleted once confirmed');
  assert.equal(local.logOutbox, undefined, 'and what waited went after it');
  assert.ok(engineLog.some(e => e.url === 'https://a.example/after-restart.mp4'));
  assert.equal(engineLog.find(e => e.url === 'https://v1.example/kept.mp4').fileName, 'named.mp4');
});

// After the restarts above: a worker that starts with a page left half done picks it up again (15.4).
test('a restarted worker resumes a page it left collecting', async () => {
  local.pagesJobs = {
    [`${RUN}/p3`]: {
      runId: RUN, pageId: 'p3', tabId: 812, controllerId: CTRL, url: 'http://127.0.0.1:8765/pages/page/3/', site: '127.0.0.1',
      page: { index: 3, total: 12 }, step: 'collecting', startedAt: Date.now(),
    },
    [`${RUN}/p4`]: {
      runId: RUN, pageId: 'p4', tabId: 813, controllerId: CTRL, url: 'http://127.0.0.1:8765/pages/page/4/', site: '127.0.0.1',
      page: { index: 4, total: 12 }, step: 'sending', startedAt: Date.now(),
    },
  };
  scanFrames = [{ page: 'http://127.0.0.1:8765/pages/', found: [{ url: 'http://127.0.0.1:8765/pagemedia/page-3.mp4', from: 'link', type: '' }] }];
  await import('../background.js?resumed');
  const port = ports.at(-1);
  const hello = port.posted.find(m => m.type === 'hello');
  port.onMessage.fire({ id: hello.id, type: 'hello', relay: '2.1.0-dev', engine: { version: '2.1.0-dev' } });
  const call = await batchCall(port);
  assert.ok(call, 'the resumed page was sent');
  assert.equal(call.body.name, `127.0.0.1 page 3/12 · ${RUN} p3`);
  assert.ok(call.body.list.items.some(i => i.url === 'http://127.0.0.1:8765/pagemedia/page-3.mp4'));

  // p4 was being sent when the worker stopped: the engine has its batch, so it is not sent again.
  const list = port.posted.find(m => m.type === 'api' && m.method === 'GET' && m.path === '/batches');
  assert.ok(list, 'looked for its batch');
  const before = toControllers.length;
  port.onMessage.fire({ id: list.id, type: 'reply', status: 200, contentType: 'application/json', body: [
    { id: 'b0', name: 'something else', jobs: 9 }, { id: 'b4', name: `127.0.0.1 page 4/12 · ${RUN} p4`, jobs: 1 },
  ] });
  for (let i = 0; i < 50 && !toControllers.slice(before).some(t => t.message.pageId === 'p4' && t.message.type === 'done'); i++) await settle();
  const done = toControllers.slice(before).find(t => t.message.pageId === 'p4' && t.message.type === 'done')?.message;
  assert.equal(done?.message, '1 file queued');
  assert.ok(!port.posted.some(m => m.type === 'api' && m.path === '/batches' && m.method === 'POST' && m.body.name.endsWith(' p4')));
});

// --- The on-page button (contract 16) ---------------------------------------------------------------

const contentScript = { id: chrome.runtime.id, url: 'https://tab9.example/page', origin: 'https://tab9.example', documentId: 'DOC-9', tab: { id: 9 } };
const onPagePlayer = (address) => ({
  tag: 'video', address, sources: [], length: 60, width: 640, height: 360, loop: false, muted: false, controls: true, failed: false, srcObject: false,
});

test("only our content script's messages are answered, and it may send no others", async () => {
  const ask = { type: 'button-players', players: [onPagePlayer('https://tab9.example/a.mp4')] };
  assert.deepEqual(await message(ask, contentScript), { buttons: [true] });
  assert.equal(await message(ask, { ...contentScript, id: 'another-extension' }), undefined);
  assert.equal(await message(ask, { ...contentScript, documentId: undefined }), undefined);
  assert.equal(await message(ask, { ...contentScript, tab: undefined }), undefined);
  assert.equal(await message(ask, popup), undefined, 'not the popup either');
  for (const type of ['download', 'log-mode', 'scan', 'ui-show', 'start-app', 'relay-status']) {
    assert.equal(await message({ type, tabId: 9, url: 'https://tab9.example/a.mp4', on: true }, contentScript), undefined, type);
  }
});

test("a click on the button sends the captured item through the relay, once", async () => {
  const port = ports.at(-1);
  request('https://tab9.example/a.mp4', { tabId: 9, documentId: 'DOC-9', headers: [{ name: 'Referer', value: 'https://tab9.example/page' }] });
  await settle();
  const before = port.posted.length;
  const answer = message({ type: 'button-click', player: onPagePlayer('https://tab9.example/a.mp4') }, contentScript);
  await settle();
  const calls = port.posted.slice(before).filter(m => m.type === 'api' && m.path === '/batches');
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0].body.list.items.map(i => [i.url, i.page, i.title, i.headers.Referer]),
    [['https://tab9.example/a.mp4', 'https://tab9.example/page', 'Page 9', 'https://tab9.example/page']]);
  port.onMessage.fire({ id: calls[0].id, type: 'reply', status: 201, contentType: 'application/json', body: { batchId: 'b9', jobIds: ['j9'], warnings: [] } });
  assert.deepEqual(await answer, { state: 'added', message: 'Added to HubDownload' });
});

test('a document is told once when it loads a playlist, so a blob: player can get its button', async () => {
  const load = (url, documentId, contentType = 'application/vnd.apple.mpegurl') => request(url, { tabId: 9, documentId, contentType });
  await settle();
  toPages.length = 0;
  load('https://tab9.example/live/index.m3u8', 'DOC-9');
  load('https://tab9.example/live/index.m3u8', 'DOC-10');
  load('https://tab9.example/other.mp4', 'DOC-9', 'video/mp4');
  await settle();
  // The restarted workers of the tests above listen too, so a message may be there more than once.
  assert.deepEqual([...new Set(toPages.splice(0).map(String))], ['9,button-media,DOC-9', '9,button-media,DOC-10']);
  load('https://tab9.example/live/index.m3u8', 'DOC-9'); // a live player asks again and again
  await settle();
  assert.deepEqual(toPages, []);
  const blob = { ...onPagePlayer('blob:https://tab9.example/1'), id: 1 };
  assert.deepEqual(await message({ type: 'button-players', players: [blob] }, contentScript), { buttons: [true] });
  assert.deepEqual(await message({ type: 'button-click', player: blob }, contentScript), { state: 'read', urls: ['https://tab9.example/live/index.m3u8'] });
});

test("Copy report tells the tab's history and media, keeps no secret, and goes with the tab (16.8)", async () => {
  const sender = { ...contentScript, url: 'https://tab8.example/private/page?key=SECRET', documentId: 'DOC-8', tab: { id: 8 } };
  request('https://tab8.example/k-SECRET/b.mp4?sig=SECRET', { tabId: 8, documentId: 'DOC-8', headers: [{ name: 'Authorization', value: 'Bearer SECRET' }] });
  await settle();
  const address = 'https://tab8.example/k-SECRET/b.mp4?sig=SECRET';
  await message({ type: 'button-players', players: [{ ...onPagePlayer(address), id: 1 }] }, sender);
  await message({ type: 'button-players', players: [{ ...onPagePlayer(address), id: 1, width: 90, height: 160 }] }, sender);
  const { ok, text } = await message({ type: 'problem-report', tabId: 8 });
  assert.equal(ok, true);
  assert.match(text, /A1 video {2}BUTTON: it plays a file\..* = media \d/);
  assert.match(text, /A1 video {2}NO BUTTON: too small.* 90 x 160 px/);
  assert.doesNotMatch(text + JSON.stringify(session['history:8']), /SECRET|private|Page 8/);
  assert.equal(await message({ type: 'problem-report', tabId: 8 }, sender), undefined, 'not for a page');

  chrome.webRequest.onSendHeaders.fire({ tabId: 8, type: 'main_frame', requestId: 'reload', requestHeaders: [] });
  await settle();
  assert.deepEqual(session['history:8'].events.map(e => e.event), ['player', 'player', 'page'], 'a reload keeps it');
  chrome.tabs.onRemoved.fire(8);
  await settle();
  assert.equal('history:8' in session, false);
  chrome.webRequest.onSendHeaders.fire({ tabId: 8, type: 'main_frame', requestId: 'other', requestHeaders: [] });
  await settle();
  assert.equal('history:8' in session, false, 'a tab without players has none');
});

test('a click while HubDownload is not running says so, tries once more, and hears of a failure after it', async () => {
  const port = ports.at(-1);
  const address = 'https://tab9.example/late.mp4';
  port.onMessage.fire({ type: 'engine', connected: false, message: 'stopped' });
  await settle();
  toPages.length = 0;
  const told = () => toPages.filter(entry => String(entry).includes('button-')).map(String);
  const before = port.posted.length;
  const posts = () => port.posted.slice(before).filter(m => m.type === 'api' && m.path === '/batches');
  const answer = message({ type: 'button-click', click: 3, player: { ...onPagePlayer(address), id: 1 } }, contentScript);
  await settle();
  assert.equal(posts().length, 1);
  assert.deepEqual(told(), ['9,button-status,DOC-9']);
  port.onMessage.fire({ id: posts()[0].id, type: 'error', error: { code: 'engine_unavailable', message: 'the engine stopped answering' } });
  await settle();
  assert.equal(posts().length, 2, 'once more');
  assert.equal(told().length, 1, 'said once');
  port.onMessage.fire({ id: posts()[1].id, type: 'reply', status: 201, contentType: 'application/json', body: { batchId: 'b10', jobIds: ['j10'], warnings: [] } });
  assert.deepEqual(await answer, { state: 'added', message: 'Added to HubDownload' });

  // The job failed before the engine's events reached us again: the worker asks for the batch's jobs.
  port.onMessage.fire({ type: 'engine', connected: true });
  await settle();
  const asked = port.posted.findLast(m => m.path === '/jobs?batch=b10');
  port.onMessage.fire({ id: asked.id, type: 'reply', status: 200, contentType: 'application/json', body: [{ id: 'j10', batchId: 'b10', state: 'failed', error: 'no' }] });
  await settle();
  assert.deepEqual(told(), ['9,button-status,DOC-9', '9,button-failed,DOC-9']);
});

// This leaves the relay notInstalled: a test added after it must reset that.
test("a go while Chrome has no relay registered is refused with the text that says to open the app", async () => {
  const port = ports.at(-1);
  chrome.runtime.lastError = { message: 'Specified native messaging host not found.' };
  port.onDisconnect.fire(port);
  chrome.runtime.lastError = undefined;
  await settle();
  assert.equal(session.relay.notInstalled, true);
  assert.deepEqual(await external(pageGo('p31', 4141, 3)), refuse('not_ready', NOT_REGISTERED));

  const clicked = message({ type: 'button-click', click: 4, player: { ...onPagePlayer('https://tab9.example/a.mp4'), id: 1 } }, contentScript);
  await settle();
  const retryPort = ports.at(-1);
  assert.notEqual(retryPort, port, 'clicking retries the relay at once');
  chrome.runtime.lastError = { message: 'Specified native messaging host not found.' };
  retryPort.onDisconnect.fire(retryPort);
  chrome.runtime.lastError = undefined;
  assert.deepEqual(await clicked, { state: 'refused', message: NOT_REGISTERED });
});
