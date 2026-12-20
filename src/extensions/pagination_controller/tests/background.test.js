// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The real background.js against a fake chrome.*, with mocked timers, to check its wiring: the popup's Detect
// and Save (C8), the run (C9): tabs opened and closed for the queue, Chrome's tab events fed back to it, the
// run stored after every change, wake-ups, a worker Chrome stopped, and Chrome restarting; and the receiver (C10):
// hello, go / status / cancel with their clocks, and the receiver's own messages.

import { test as nodeTest, mock, before, beforeEach } from 'node:test';

// A wait that never ends must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);
import assert from 'node:assert/strict';
import { makeMessage, ok, refuse } from '../lib/protocol.js';
import { makeFakeIndexedDB, FakeKeyRange } from './helpers/fake_indexed_db.js';
import { openLinkDb } from '../lib/link_db.js';
import { matcher, selectButton } from '../lib/link_view.js';
import { DEFAULT_SETTINGS } from '../lib/queue.js';

const SELF = 'cccccccccccccccccccccccccccccccc';
const T0 = Date.UTC(2026, 10, 12, 9, 0, 0);

function event() {
  const fns = [];
  return {
    fns,
    addListener: (fn) => fns.push(fn),
    removeListener: (fn) => fns.includes(fn) && fns.splice(fns.indexOf(fn), 1),
    fire: (...args) => [...fns].forEach((fn) => fn(...args)),
  };
}

const data = {};        // chrome.storage.local
const session = {};     // chrome.storage.session: emptied when Chrome closes
const tabsOpen = {};    // tabId → { url, status, muted }
const created = [];     // tabs.create calls
const removed = [];     // tabs.remove calls
const alarms = {};      // name → info
const injected = [];
const writes = { count: 0 };
let nextTabId = 100;
let loadsAtOnce = false; // a page so fast it is complete before tabs.create returns
let noWindow = false;    // every window is closed: tabs.create has nowhere to go
let scanResult = null;
let scanError = null;
let pageLinks = {};      // url -> the links scanLinks finds there (Subpage Scan)
const fakeIdb = makeFakeIndexedDB(); // one IndexedDB for every worker, as in Chrome
let pageHtml = {};       // url -> the raw HTML a Background scan's fetch gets
const fetched = [];      // fetch calls: { url, init }
// How the site answers a fetch: a Response (or a promise of one), or a throw.
const defaultFetch = (url) => (url in pageHtml ? respond(pageHtml[url]) : respond('not here', { status: 404 }));
let fetchAnswer = defaultFetch;
const RECEIVER = 'eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee';
const STRANGER = 'ffffffffffffffffffffffffffffffff';
const toReceiver = []; // what the controller sent: { to, message }
// How the receiver answers one message: a reply value, 'reject' (nobody listening) or 'never' (no answer at all).
let receiverAnswers = () => 'reject';

const chrome = {
  runtime: {
    id: SELF, onMessage: event(), onMessageExternal: event(),
    getManifest: () => ({ version: '0.1.0' }),
    sendMessage(to, message) {
      toReceiver.push({ to, message });
      const answer = receiverAnswers(message);
      if (answer === 'reject') return Promise.reject(new Error('Could not establish connection. Receiving end does not exist.'));
      if (answer === 'never') return new Promise(() => {});
      return Promise.resolve(answer);
    },
  },
  tabs: {
    async get(tabId) {
      if (!tabsOpen[tabId]) throw new Error(`No tab with id: ${tabId}.`);
      return { id: tabId, ...tabsOpen[tabId] };
    },
    async create({ url, active }) {
      if (noWindow) throw new Error('No current window');
      const id = nextTabId++;
      tabsOpen[id] = { url, status: loadsAtOnce ? 'complete' : 'loading' };
      created.push({ id, url, active });
      return { id, url };
    },
    async update(tabId, props) {
      if (tabsOpen[tabId]) Object.assign(tabsOpen[tabId], props);
    },
    async remove(tabId) {
      removed.push(tabId);
      const had = tabsOpen[tabId];
      delete tabsOpen[tabId];
      if (!had) throw new Error(`No tab with id: ${tabId}.`);
      chrome.tabs.onRemoved.fire(tabId, {}); // Chrome tells us about our own closes too
    },
    onUpdated: event(),
    onRemoved: event(),
  },
  webNavigation: { onErrorOccurred: event() },
  scripting: {
    async executeScript({ target, func }) {
      injected.push({ tabId: target.tabId, func: func.name });
      if (scanError) throw new Error(scanError);
      if (func.name === 'scanLinks') {
        const url = tabsOpen[target.tabId]?.url;
        return [{ frameId: 0, result: { url, links: pageLinks[url] ?? [] } }];
      }
      return [{ frameId: 0, result: scanResult }];
    },
  },
  storage: {
    local: {
      async get(key) { return key in data ? { [key]: structuredClone(data[key]) } : {}; },
      async set(items) { writes.count++; Object.assign(data, structuredClone(items)); },
      async remove(key) { delete data[key]; },
    },
    session: {
      async get(key) { return key in session ? { [key]: session[key] } : {}; },
      async set(items) { Object.assign(session, items); },
    },
  },
  alarms: {
    create(name, info) { alarms[name] = info; },
    async get(name) { return alarms[name] ? { name, ...alarms[name] } : undefined; },
    async clear(name) { delete alarms[name]; return true; },
    onAlarm: event(),
  },
};
const EVENTS = [chrome.runtime.onMessage, chrome.runtime.onMessageExternal, chrome.tabs.onUpdated,
  chrome.tabs.onRemoved, chrome.webNavigation.onErrorOccurred, chrome.alarms.onAlarm];

let clock = T0;
let workers = 0;
const flush = async () => {
  for (let i = 0; i < 30; i++) await new Promise((resolve) => setImmediate(resolve));
};
async function wait(ms) {
  clock += ms;
  mock.timers.tick(ms);
  await flush();
}

// A new service worker: Chrome stopped the old one (its timers die with it), or Chrome itself restarted
// (storage.session is empty, and so are the tabs).
async function startWorker({ chromeRestarted = false } = {}) {
  mock.timers.reset();
  mock.timers.enable({ apis: ['setTimeout', 'Date'], now: clock });
  for (const e of EVENTS) e.fns.length = 0;
  if (chromeRestarted) {
    for (const key of Object.keys(session)) delete session[key];
    for (const key of Object.keys(tabsOpen)) delete tabsOpen[key];
  }
  await import(`../background.js?worker=${++workers}`);
  await flush();
}

// Sends a message the way our pages do; resolves with the answer, or 'no answer'.
function popup(request, sender = { id: SELF }) {
  return new Promise((resolve) => {
    const kept = chrome.runtime.onMessage.fns.map((fn) => fn(request, sender, resolve));
    if (!kept.includes(true)) resolve('no answer');
  });
}

const DEMO = 'http://127.0.0.1:8765/pages/';
const ENTRY = { template: `${DEMO}page/{n}/`, base: 1, step: 1, page1Url: DEMO };
const OPENER = { useReceiver: false, delayMs: 1000, dwellMs: 3000, tabsAtOnce: 1, loadTimeoutS: 60 };

async function startRun(to = 3, settings = {}) {
  const answer = await popup({ type: 'startRun', entry: ENTRY, from: 1, to, settings: { ...OPENER, ...settings } });
  await flush();
  return answer;
}
async function load(tabId, url = tabsOpen[tabId].url) {
  tabsOpen[tabId].status = 'complete';
  chrome.tabs.onUpdated.fire(tabId, { status: 'complete' }, { id: tabId, url });
  await flush();
}
async function userCloses(tabId) {
  delete tabsOpen[tabId];
  chrome.tabs.onRemoved.fire(tabId, { isWindowClosing: false });
  await flush();
}
const page = (pageId) => data.run.pages.find((p) => p.pageId === pageId);
const lastTab = () => created.at(-1).id;

before(async () => {
  globalThis.chrome = chrome;
  globalThis.indexedDB = fakeIdb;
  globalThis.IDBKeyRange = FakeKeyRange;
  globalThis.fetch = async (url, init) => {
    fetched.push({ url, init });
    return fetchAnswer(url, init);
  };
  await startWorker();
});

beforeEach(async () => {
  await wait(24 * 3600_000); // timers left by the previous test fire on an empty storage
  for (const store of [data, session, tabsOpen, alarms]) for (const key of Object.keys(store)) delete store[key];
  session.alive = true; // the same Chrome session as the worker
  for (const list of [created, removed, injected, toReceiver]) list.length = 0;
  receiverAnswers = () => 'reject';
  loadsAtOnce = false;
  noWindow = false;
  scanResult = demoScan;
  scanError = null;
  pageLinks = {};
  pageHtml = {};
  fetched.length = 0;
  fetchAnswer = defaultFetch;
});

// --- C8: Detect and Save ---

const demoScan = {
  url: DEMO, relNext: `${DEMO}page/2/`, relPrev: null,
  anchors: [2, 3, 12].map((n) => ({ href: `${DEMO}page/${n}/`, text: String(n), rel: '', label: '', inPager: true })),
};

test('Detect scans the tab and proposes a template (spec #1, wiring)', async () => {
  tabsOpen[4] = { url: DEMO };
  assert.deepEqual(await popup({ type: 'detect', tabId: 4 }), {
    host: '127.0.0.1:8765', template: `${DEMO}page/{n}/`, base: 1, step: 1, from: 1, to: 12, page1Url: DEMO, source: 'pager',
  });
  assert.deepEqual(injected, [{ tabId: 4, func: 'scanPage' }]);
});

test('a saved template comes back first, without scanning; Detect again scans', async () => {
  tabsOpen[4] = { url: `${DEMO}page/5/` };
  const entry = { ...ENTRY, from: 1, to: 12, selection: '2-6' };
  assert.deepEqual(await popup({ type: 'saveSite', host: '127.0.0.1:8765', entry }), { ok: true });
  const saved = await popup({ type: 'detect', tabId: 4 });
  assert.equal(saved.source, 'saved');
  assert.equal(saved.selection, '2-6');
  assert.equal(saved.to, 12);
  assert.deepEqual(injected, []);
  const again = await popup({ type: 'detect', tabId: 4, again: true });
  assert.equal(again.source, 'pager');
  assert.equal(again.saved, true, 'it says a saved one exists');
  assert.equal(injected.length, 1);
});

test('Detect on a page that isn\'t a web page says so', async () => {
  tabsOpen[4] = { url: 'chrome://extensions/' };
  assert.match((await popup({ type: 'detect', tabId: 4 })).error, /web pages/);
  assert.deepEqual(injected, []);
});

test('a scan Chrome refuses comes back as an error, not a hang', async () => {
  tabsOpen[4] = { url: DEMO };
  scanError = 'Cannot access contents of the page. Extension manifest must request permission to access the respective host.';
  assert.match((await popup({ type: 'detect', tabId: 4 })).error, /Cannot access/);
  assert.match((await popup({ type: 'detect', tabId: 99 })).error, /No tab/);
});

test('Save refuses a broken template or range and stores nothing', async () => {
  const good = { ...ENTRY, from: 1, to: 12 };
  for (const [change, error] of [
    [{ template: `${DEMO}page/` }, /\{n\}/], [{ from: 5, to: 2 }, /at least from/], [{ to: null }, /whole page numbers/],
    [{ page1Url: 'ftp://x.example/' }, /first page URL/], [{ step: 0 }, /step/], [{ base: -1 }, /base/],
  ]) {
    const answer = await popup({ type: 'saveSite', host: '127.0.0.1:8765', entry: { ...good, ...change } });
    assert.match(answer.error ?? '', error, JSON.stringify(change));
  }
  assert.match((await popup({ type: 'saveSite', host: '', entry: good })).error, /site/);
  assert.equal(data.sites, undefined);
});

test('an empty page 1 address is allowed: the template makes page 1', async () => {
  const entry = { ...ENTRY, page1Url: '', from: 1, to: 12 };
  assert.deepEqual(await popup({ type: 'saveSite', host: '127.0.0.1:8765', entry }), { ok: true });
  assert.equal(data.sites['127.0.0.1:8765'].page1Url, '');
});

test('messages from other extensions, or of unknown types, get no answer', async () => {
  tabsOpen[4] = { url: DEMO };
  assert.equal(await popup({ type: 'detect', tabId: 4 }, { id: 'dddddddddddddddddddddddddddddddd' }), 'no answer');
  assert.equal(await popup({ type: 'format-disk' }), 'no answer');
  assert.deepEqual(injected, []);
});

// --- C9: the run ---

test('a 3-page run without a receiver: open in the background, load, dwell, close, delay, next (spec #7, wiring)', async () => {
  const answer = await startRun(3);
  assert.equal(answer.ok, true);
  assert.match(answer.runId, /^\d{8}-\d{6}-[0-9a-f]{6}$/);
  assert.deepEqual(created.map((c) => [c.url, c.active]), [[DEMO, false]]);
  assert.equal(tabsOpen[lastTab()].muted, true);
  assert.equal(page('p1').state, 'loading');
  assert.deepEqual(data.settings, { ...data.settings, ...OPENER }, 'the settings become the defaults');

  for (const [n, url] of [[1, DEMO], [2, `${DEMO}page/2/`], [3, `${DEMO}page/3/`]]) {
    const tab = lastTab();
    assert.equal(created.at(-1).url, url);
    await load(tab);
    assert.equal(page(`p${n}`).state, 'loaded');
    await wait(2999);
    assert.ok(tabsOpen[tab], 'still open during the dwell');
    await wait(1);
    assert.equal(page(`p${n}`).state, 'done');
    assert.ok(removed.includes(tab));
    assert.equal(created.length, n, 'nothing opens before the delay');
    await wait(1000);
  }
  assert.equal(data.run.state, 'finished');
  assert.equal(data.history[0].runId, answer.runId);
  assert.equal(data.history[0].state, 'finished');
  assert.deepEqual(data.history[0].counts, { done: 3 });
  assert.ok(!data.run.pages.some((p) => p.state === 'closed by you'), 'our own closes are not the user\'s');
});

test('a second run is refused while one is active; bad settings or templates are refused', async () => {
  assert.equal((await startRun(3)).ok, true);
  assert.match((await startRun(3)).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  assert.match((await startRun(3, { delayMs: -1 })).error, /delayMs/);
  const broken = await popup({ type: 'startRun', entry: { ...ENTRY, template: 'nonsense' }, from: 1, to: 3, settings: OPENER });
  assert.ok(broken.error);
  assert.match((await popup({ type: 'startRun', entry: ENTRY, from: 3, to: 1, settings: OPENER })).error, /at least from/);
});

test('a page that loads before the queue knows its tab still counts as loaded', async () => {
  loadsAtOnce = true;
  await startRun(1);
  assert.equal(page('p1').state, 'loaded');
});

test('the user closing a page tab: closed by you, and the run goes on', async () => {
  await startRun(2);
  const tab = lastTab();
  await userCloses(tab);
  assert.equal(page('p1').state, 'closed by you');
  assert.ok(!removed.includes(tab));
  await wait(1000);
  assert.equal(created.length, 2);
});

test('closing the window with the run in it pauses the run, nothing fails, and Resume reopens the pages (spec #9)', async () => {
  await startRun(4, { tabsAtOnce: 2, delayMs: 0 });
  await wait(0);
  const tabs = created.map((c) => c.id);
  assert.equal(tabs.length, 2);
  noWindow = true; // Chrome closes its last window: each tab goes, then nothing can open
  for (const tab of tabs) {
    delete tabsOpen[tab];
    chrome.tabs.onRemoved.fire(tab, { windowId: 1, isWindowClosing: true });
  }
  await flush();
  await wait(5000);
  assert.equal(data.run.state, 'paused');
  assert.deepEqual(data.run.pages.map((p) => p.state), ['interrupted', 'interrupted', 'queued', 'queued']);
  assert.equal(created.length, 2, 'nothing opened into the closing window');

  noWindow = false; // a window again
  await popup({ type: 'control', action: 'resume' });
  await flush();
  await wait(0);
  assert.deepEqual(created.slice(2).map((c) => c.url), [DEMO, `${DEMO}page/2/`], 'the interrupted pages first');
});

test('a page whose tab finds no window waits at the front, and the run pauses', async () => {
  noWindow = true;
  await startRun(2);
  assert.equal(data.run.state, 'paused');
  assert.equal(page('p1').state, 'interrupted');
  assert.match(data.run.note, /window/);
});

test('a complete for about:blank, or for some other tab, changes nothing and writes nothing', async () => {
  await startRun(1);
  const tab = lastTab();
  const before = writes.count;
  chrome.tabs.onUpdated.fire(tab, { status: 'complete' }, { id: tab, url: 'about:blank' });
  chrome.tabs.onUpdated.fire(999, { status: 'complete' }, { id: 999, url: 'https://elsewhere.example/' });
  chrome.tabs.onRemoved.fire(998, {});
  chrome.webNavigation.onErrorOccurred.fire({ tabId: 997, frameId: 0, error: 'net::ERR_FAILED' });
  await flush();
  assert.equal(page('p1').state, 'loading');
  assert.equal(writes.count - before, 1, 'only the about:blank event of our own tab is stepped');
});

test('a network error fails the page; aborted navigations and frame errors don\'t', async () => {
  await startRun(1, { pauseAfterFails: 0 });
  const tab = lastTab();
  chrome.webNavigation.onErrorOccurred.fire({ tabId: tab, frameId: 0, error: 'net::ERR_ABORTED' });
  chrome.webNavigation.onErrorOccurred.fire({ tabId: tab, frameId: 3, error: 'net::ERR_BLOCKED_BY_CLIENT' });
  await flush();
  assert.equal(page('p1').state, 'loading');
  chrome.webNavigation.onErrorOccurred.fire({ tabId: tab, frameId: 0, error: 'net::ERR_NAME_NOT_RESOLVED' });
  await flush();
  assert.equal(page('p1').state, 'failed');
  assert.equal(page('p1').message, 'net::ERR_NAME_NOT_RESOLVED');
  assert.ok(removed.includes(tab));
});

test('pause, resume and stop from the run page', async () => {
  await startRun(3, { dwellMs: 0 });
  assert.deepEqual(await popup({ type: 'control', action: 'pause' }), { ok: true });
  await load(lastTab());
  await wait(5000);
  assert.equal(data.run.state, 'paused');
  assert.equal(created.length, 1, 'paused: nothing new opens');
  await popup({ type: 'control', action: 'resume' });
  await flush();
  assert.equal(created.length, 2);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  assert.equal(data.run.state, 'stopped');
  assert.deepEqual(data.run.pages.map((p) => p.state), ['done', 'canceled', 'not run']);
  assert.equal(data.history[0].state, 'stopped');
  assert.match((await popup({ type: 'control', action: 'explode' })).error, /unknown control/);
});

test('long waits use an alarm; a running run keeps a heartbeat, a stopped one doesn\'t', async () => {
  await startRun(2, { delayMs: 60_000, dwellMs: 0 });
  assert.deepEqual(alarms.heartbeat, { periodInMinutes: 1 });
  await load(lastTab());
  assert.equal(alarms.wake?.when, clock + 60_000, 'the next open is a minute away');
  chrome.alarms.onAlarm.fire({ name: 'wake' });
  await flush();
  assert.equal(created.length, 1, 'an early alarm does nothing that isn\'t due');
  await wait(60_000);
  chrome.alarms.onAlarm.fire({ name: 'wake' }); // the worker may have slept through: the alarm wakes it
  await flush();
  assert.equal(created.length, 2);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  assert.equal(alarms.heartbeat, undefined);
});

test('a worker Chrome stopped picks the run up: no page opens twice, and a tab that went meanwhile is closed by you', async () => {
  await startRun(3);
  const first = lastTab();
  await startWorker(); // the old worker and its timers are gone
  assert.equal(created.length, 1, 'page 1 is still open: nothing reopened');
  assert.equal(page('p1').state, 'loading');
  await load(first);
  assert.equal(page('p1').state, 'loaded', 'the new worker hears the old worker\'s tab');

  delete tabsOpen[first]; // closed while no worker was running
  await startWorker();
  assert.equal(page('p1').state, 'closed by you');
  await wait(1000);
  assert.equal(created.length, 2);
  assert.equal(created.at(-1).url, `${DEMO}page/2/`);
});

test('Chrome restarting pauses the run; its open page is interrupted and opens again first on resume (spec #9, wiring)', async () => {
  await startRun(3);
  await startWorker({ chromeRestarted: true });
  assert.equal(data.run.state, 'paused');
  assert.match(data.run.note, /Chrome was closed/);
  assert.equal(page('p1').state, 'interrupted');
  assert.deepEqual(removed, [], 'Chrome\'s restored tabs are left alone');
  await popup({ type: 'control', action: 'resume' });
  await wait(1000); // a full delay after page 1 first opened
  assert.deepEqual(created.map((c) => c.url), [DEMO, DEMO]);
  assert.equal(session.alive, true);
});

// --- C10: the receiver ---

const HELLO_OK = ok({ v: 1, receiver: { name: 'Fake receiver', version: '0.1.0' } });
// A receiver that says hello and accepts go; status and cancel as given.
const accepting = ({ status = ok({ state: 'working' }) } = {}) => (m) => {
  if (m.type === 'hello') return HELLO_OK;
  if (m.type === 'go') return ok();
  if (m.type === 'status') return status;
  return ok();
};
const sentTypes = () => toReceiver.map((s) => s.message.type);
const connect = (receiverId = RECEIVER) => popup({ type: 'setConnection', receiverId });

// A message from another extension; resolves with the answer, or 'not ours' when no listener takes it.
function fromExtension(message, from = RECEIVER) {
  return new Promise((resolve) => {
    const kept = chrome.runtime.onMessageExternal.fns.map((fn) => fn(message, { id: from }, resolve));
    if (!kept.includes(true)) resolve('not ours');
  });
}
const done = (pageId, fields = {}) => makeMessage('done', { runId: data.run.runId, pageId, outcome: 'ok', ...fields });

test('the connection: a receiver ID is 32 letters a-p; Test says hello and shows the answer', async () => {
  assert.match((await connect('not-an-id')).error, /32 letters/);
  assert.equal(data.connection, undefined);
  assert.deepEqual(await popup({ type: 'testConnection' }),
    { receiver: null, receiverNote: 'no receiver ID set (run page, Connection)' });
  assert.deepEqual(await connect(), { ok: true });
  assert.deepEqual(data.connection, { receiverId: RECEIVER });
  receiverAnswers = accepting();
  assert.deepEqual(await popup({ type: 'testConnection' }), {
    receiver: { v: 1, name: 'Fake receiver', version: '0.1.0', id: RECEIVER }, receiverNote: '',
  });
  assert.deepEqual(toReceiver[0], {
    to: RECEIVER, message: makeMessage('hello', { versions: [1], controller: { name: 'Pagination Controller', version: '0.1.0' } }),
  });
  receiverAnswers = () => 'reject';
  assert.match((await popup({ type: 'testConnection' })).receiverNote, /isn't installed.*Receiving end/);
});

test('spec #3, wiring: hello at start, go when a page loads, done closes it, the next page follows', async () => {
  await connect();
  receiverAnswers = accepting();
  await startRun(2, { useReceiver: true });
  assert.deepEqual(data.run.receiver, { v: 1, name: 'Fake receiver', version: '0.1.0', id: RECEIVER });
  assert.deepEqual(sentTypes(), ['hello']);
  const tab = lastTab();
  await load(tab);
  const go = toReceiver.at(-1);
  assert.equal(go.to, RECEIVER);
  assert.deepEqual(go.message, makeMessage('go', {
    runId: data.run.runId, pageId: 'p1', tabId: tab, url: DEMO, site: '127.0.0.1:8765', page: { index: 1, total: 2 },
  }));
  assert.equal(page('p1').state, 'waiting', 'accepted');
  assert.deepEqual(await fromExtension(done('p1', { message: '3 videos queued' })), ok());
  assert.equal(page('p1').state, 'done');
  assert.equal(page('p1').message, '3 videos queued');
  assert.ok(removed.includes(tab));
  await wait(1000);
  assert.equal(created.length, 2);
});

test('a go with no answer counts as silence after 10 s', async () => {
  await connect();
  receiverAnswers = (m) => (m.type === 'hello' ? HELLO_OK : 'never');
  await startRun(1, { useReceiver: true });
  await load(lastTab());
  assert.equal(page('p1').state, 'loaded');
  await wait(10_000);
  assert.equal(page('p1').state, 'waiting');
});

test('spec #5, wiring: a silent receiver is asked, then the page times out with a cancel', async () => {
  await connect();
  receiverAnswers = accepting({ status: 'never' });
  await startRun(1, { useReceiver: true, idleTimeoutS: 10, statusEveryS: 2, statusTries: 2, pauseAfterFails: 0 });
  const tab = lastTab();
  await load(tab);
  await wait(10_000);
  assert.deepEqual(sentTypes(), ['hello', 'go', 'status']);
  await wait(2000);
  assert.deepEqual(sentTypes(), ['hello', 'go', 'status', 'status']);
  await wait(2000);
  assert.equal(page('p1').state, 'timed out');
  assert.deepEqual(toReceiver.at(-1).message, makeMessage('cancel', { runId: data.run.runId, pageId: 'p1', reason: 'timeout' }));
  assert.ok(removed.includes(tab));
});

test('spec #6, wiring: only the run\'s receiver may send, only valid messages, only about open pages', async () => {
  await connect();
  receiverAnswers = accepting();
  await startRun(2, { useReceiver: true });
  await load(lastTab());
  const before = structuredClone(data.run);
  assert.equal((await fromExtension(done('p1'), STRANGER)).error.code, 'not_allowed');
  assert.equal((await fromExtension({ ...done('p1'), outcome: 'great' })).error.code, 'bad_message');
  assert.equal((await fromExtension({ ...done('p1'), type: 'go' })).error.code, 'bad_message'); // a go with no tab
  assert.equal((await fromExtension(makeMessage('status', { runId: data.run.runId, pageId: 'p1' }))).error.code, 'unknown_type');
  // the type is checked before the page: a receiver gets the error that names its real mistake
  assert.equal((await fromExtension(makeMessage('status', { runId: data.run.runId, pageId: 'p2' }))).error.code, 'unknown_type');
  assert.equal((await fromExtension(done('p2'))).error.code, 'unknown_page');
  assert.equal(await fromExtension({ hello: 'there' }), 'not ours');
  assert.deepEqual(data.run, before, 'none of them changed the run');
});

test('a receiver that isn\'t there, or no receiver ID: the run goes on without one and says why', async () => {
  await connect();
  await startRun(1, { useReceiver: true }); // receiverAnswers rejects: nobody listening
  assert.equal(data.run.receiver, null);
  assert.match(data.run.receiverNote, /isn't installed/);
  await load(lastTab());
  assert.equal(page('p1').state, 'loaded');
  assert.deepEqual(sentTypes(), ['hello'], 'no go without a receiver');
  await popup({ type: 'control', action: 'stop' });
  await flush();

  await connect('');
  await startRun(1, { useReceiver: true });
  assert.match(data.run.receiverNote, /no receiver ID set/);
});

test('a receiver that never answers hello can\'t hold Start for long: 5 s, then no receiver', async () => {
  await connect();
  receiverAnswers = () => 'never';
  const starting = popup({ type: 'startRun', entry: ENTRY, from: 1, to: 1, settings: { ...OPENER, useReceiver: true } });
  await flush(); // hello is out and its clock is running
  await wait(4999);
  assert.equal(data.run, undefined, 'still waiting for hello');
  await wait(1);
  assert.equal((await starting).ok, true);
  assert.equal(data.run.receiver, null);
  assert.match(data.run.receiverNote, /no answer within 5 s/);
});

test('a refused hello names the reason', async () => {
  await connect();
  receiverAnswers = () => refuse('not_allowed', 'cccc… isn\'t an allowed controller');
  await startRun(1, { useReceiver: true });
  assert.match(data.run.receiverNote, /refused: not_allowed/);
});

// --- C11: the full run page ---

test('a selection runs only those pages, in order; a bad selection is refused (spec #2, wiring)', async () => {
  const query = { template: 'http://127.0.0.1:8765/pages/?page={n}', base: 1, step: 1, page1Url: '' };
  const answer = await popup({ type: 'startRun', entry: query, from: 1, to: 10, selection: '7, 3-5', settings: OPENER });
  assert.equal(answer.ok, true);
  assert.deepEqual(data.run.pages.map((p) => [p.number, p.url]), [
    [3, 'http://127.0.0.1:8765/pages/?page=3'], [4, 'http://127.0.0.1:8765/pages/?page=4'],
    [5, 'http://127.0.0.1:8765/pages/?page=5'], [7, 'http://127.0.0.1:8765/pages/?page=7'],
  ]);
  assert.equal(created[0].url, 'http://127.0.0.1:8765/pages/?page=3');
  await popup({ type: 'control', action: 'stop' });
  await flush();
  const bad = await popup({ type: 'startRun', entry: query, from: 1, to: 10, selection: '3-12', settings: OPENER });
  assert.match(bad.error, /^Only: page 12 is outside 1–10/);
});

test('skip leaves pages out of the run; a skip that leaves nothing is refused', async () => {
  const answer = await popup({ type: 'startRun', entry: ENTRY, from: 1, to: 6, skip: '2, 4-5', settings: OPENER });
  assert.equal(answer.ok, true);
  assert.deepEqual(data.run.pages.map((p) => p.number), [1, 3, 6]);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  const none = await popup({ type: 'startRun', entry: ENTRY, from: 1, to: 6, skip: '1-6', settings: OPENER });
  assert.match(none.error, /^Skip: /);
  const bad = await popup({ type: 'startRun', entry: ENTRY, from: 1, to: 6, skip: 'two', settings: OPENER });
  assert.match(bad.error, /^Skip: .*two/);
});

test('starting a run saves the site\'s template, range, selection and skip', async () => {
  await popup({ type: 'startRun', entry: ENTRY, from: 2, to: 9, selection: '2-4', skip: ' 3 ', settings: OPENER });
  assert.deepEqual(
    { ...data.sites['127.0.0.1:8765'], updatedAt: 0 },
    { ...ENTRY, from: 2, to: 9, selection: '2-4', skip: '3', updatedAt: 0 },
  );
});

test('Detect from an address: a muted background tab, scanned once loaded, then closed', async () => {
  const detecting = popup({ type: 'detectAddress', url: DEMO });
  await flush();
  const tab = lastTab();
  assert.deepEqual(created.at(-1), { id: tab, url: DEMO, active: false });
  assert.equal(tabsOpen[tab].muted, true);
  assert.deepEqual(injected, [], 'nothing is scanned before the page loads');
  chrome.tabs.onUpdated.fire(tab, { status: 'loading' }, { id: tab, url: DEMO });
  chrome.tabs.onUpdated.fire(tab, { status: 'complete' }, { id: tab, url: 'about:blank' });
  await flush();
  assert.deepEqual(injected, [], 'loading, or a blank page, is not the page loaded');
  await load(tab);
  assert.deepEqual(await detecting, {
    host: '127.0.0.1:8765', template: `${DEMO}page/{n}/`, base: 1, step: 1, from: 1, to: 12, page1Url: DEMO, source: 'pager',
  });
  assert.deepEqual(injected, [{ tabId: tab, func: 'scanPage' }]);
  assert.ok(removed.includes(tab));
  assert.equal(chrome.tabs.onUpdated.fns.length, 1, 'its own load listener is gone again');
});

test('Detect from an address gives up after 60 s, or when the scan is refused, and always closes its tab', async () => {
  const slow = popup({ type: 'detectAddress', url: DEMO });
  await flush();
  const tab = lastTab();
  await wait(60_000);
  assert.match((await slow).error, /didn't load within 60 s/);
  assert.ok(removed.includes(tab));

  scanError = 'Cannot access contents of the page.';
  loadsAtOnce = true;
  const refused = await popup({ type: 'detectAddress', url: DEMO });
  assert.match(refused.error, /Cannot access/);
  assert.ok(removed.includes(lastTab()));

  assert.match((await popup({ type: 'detectAddress', url: 'chrome://settings' })).error, /web address/);
});

// --- C12: the log ---

test('Clear removes a site\'s runs, but keeps one still going', async () => {
  await startRun(1);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  await startRun(2); // a second run of the same site, going
  data.history.push({ runId: '20261101-000000-aaaaaa', site: 'example.com', pages: [] });
  const goingId = data.run.runId;
  assert.deepEqual(await popup({ type: 'clearSite', site: '127.0.0.1:8765' }), { ok: true, kept: true });
  assert.deepEqual(data.history.map((r) => r.runId), [goingId, '20261101-000000-aaaaaa']);
  assert.ok(data.run, 'the run going is untouched');

  await popup({ type: 'control', action: 'stop' });
  await flush();
  assert.deepEqual(await popup({ type: 'clearSite', site: '127.0.0.1:8765' }), { ok: true, kept: false });
  assert.deepEqual(data.history.map((r) => r.site), ['example.com']);
  assert.equal(data.run, undefined, 'the finished run on the run page goes too');
});


// --- S6: Subpage Scan, Real tab mode (docs/spec/subpage_scan.md, contracts 1-4) ---

// IndexedDB work takes many turns of the event loop: wait for all of it.
const settleLong = async () => {
  for (let i = 0; i < 40; i++) await flush();
};
const demoPage = (n) => (n === 1 ? DEMO : `${DEMO}page/${n}/`);
const NAV = ['http://127.0.0.1:8765/', `${DEMO}about/`, `${DEMO}contact/`];
const postsOf = (n) => [1, 2].map((i) => `${DEMO}post/${(n - 1) * 2 + i}/`);
// What scanLinks finds on demo page n: nav, two posts, the pager (pages 1, 2 and 12).
const demoLinks = (n) => [...NAV, ...postsOf(n), demoPage(1), demoPage(2), demoPage(12)];
const SCAN = { useReceiver: true, delayMs: 0, tabsAtOnce: 1, loadTimeoutS: 60 };

async function startScan(from, to, settings = {}, selection = '') {
  for (let n = from; n <= to; n++) pageLinks[demoPage(n)] = demoLinks(n);
  const answer = await popup({ type: 'startScan', entry: ENTRY, from, to, selection, settings: { ...SCAN, ...settings }, mode: 'tab' });
  await settleLong();
  return answer;
}
// Loads each page tab that is still loading, one after another, until the run is over.
async function loadAll(limit = 50) {
  for (let i = 0; i < limit && data.run.state === 'running'; i++) {
    const open = Object.entries(tabsOpen).find(([, t]) => t.status !== 'complete');
    if (!open) break;
    await load(Number(open[0]));
    await settleLong();
  }
}
const linkLog = () => openLinkDb({ indexedDB: fakeIdb, IDBKeyRange: FakeKeyRange });

test('a Real tab scan reads each page in its tab, fills the link log by page, and closes the tabs (spec #1, wiring)', async () => {
  receiverAnswers = () => ok({ v: 1, receiver: { name: 'Fake', version: '1' } });
  const answer = await startScan(1, 3);
  assert.equal(answer.ok, true);
  assert.match(answer.harvestId, /^h-\d{8}-\d{6}-[0-9a-f]{6}$/);
  assert.equal(data.run.kind, 'scan');
  await loadAll();
  assert.equal(data.run.state, 'finished');
  assert.deepEqual(data.run.pages.map((p) => p.state), ['done', 'done', 'done']);
  assert.deepEqual(data.run.pages.map((p) => p.message), [
    '8 links found, 6 new, 0 removed as repeated', // page 12 is outside this scan's range 1-3: a plain link
    '8 links found, 2 new, 0 removed as repeated',
    '8 links found, 2 new, 4 removed as repeated', // the 3 nav links and page 12
  ]);
  assert.deepEqual(injected.map((i) => i.func), ['scanLinks', 'scanLinks', 'scanLinks']);
  assert.deepEqual(Object.keys(tabsOpen), [], 'every tab it opened is closed');
  assert.deepEqual(created.map((c) => c.url), [demoPage(1), demoPage(2), demoPage(3)], 'only the ticked pages');
  assert.deepEqual(toReceiver, [], 'a scan sends nothing');

  const db = await linkLog();
  const harvest = await db.getHarvest(answer.harvestId);
  assert.equal(harvest.state, 'done');
  assert.deepEqual(harvest.counts, { kept: 6, removedAsRepeated: 4, pagesScanned: 3, pagesFailed: 0 });
  assert.deepEqual(await db.pageGroups(answer.harvestId), [{ page: 1, count: 2 }, { page: 2, count: 2 }, { page: 3, count: 2 }]);
  assert.deepEqual(await db.matching(answer.harvestId, ''), [1, 2, 3, 4, 5, 6].map((i) => `${DEMO}post/${i}/`));
  assert.equal(data.settings.scanMode, 'tab', 'the mode is saved with the defaults');
});

test('pages 1-2 ticked of 1-12: links on 2 pages stay, the pager links to pages 1-12 never count (spec #3, wiring)', async () => {
  const answer = await startScan(1, 12, {}, '1-2');
  assert.deepEqual(data.run.pages.map((p) => p.number), [1, 2]);
  await loadAll();
  const kept = await (await linkLog()).matching(answer.harvestId, '');
  assert.deepEqual(kept, [...NAV, ...postsOf(1), ...postsOf(2)]);
});

test('one run at a time covers scans and page runs', async () => {
  await startScan(1, 3);
  assert.match((await startRun(3)).error, /already active/);
  assert.match((await popup({ type: 'startScan', entry: ENTRY, from: 1, to: 2, settings: SCAN })).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await settleLong();
  assert.equal((await startScan(1, 1)).ok, true);
});

test('a page whose links cannot be read fails, and the harvest counts it', async () => {
  const answer = await startScan(1, 2, { pauseAfterFails: 0 });
  scanError = 'Cannot access contents of the page.';
  await loadAll();
  assert.deepEqual(data.run.pages.map((p) => p.state), ['failed', 'failed']);
  assert.match(data.run.pages[0].message, /couldn't read the page's links: Cannot access/);
  const harvest = await (await linkLog()).getHarvest(answer.harvestId);
  assert.equal(harvest.state, 'done');
  assert.equal(harvest.counts.pagesFailed, 2);
  assert.equal(harvest.counts.pagesScanned, 0);
});

test('stopping a scan stops its harvest; a late read stores nothing', async () => {
  const answer = await startScan(1, 3);
  const tabId = lastTab();
  tabsOpen[tabId] = { ...tabsOpen[tabId] };
  await popup({ type: 'control', action: 'stop' });
  await settleLong();
  const db = await linkLog();
  assert.equal((await db.getHarvest(answer.harvestId)).state, 'stopped');
  assert.deepEqual(await db.matching(answer.harvestId, ''), []);
  assert.equal(await db.getScanState(answer.harvestId), undefined);
});

test('a worker Chrome stops mid-scan: nothing lost, nothing twice, a deleted link stays deleted (S6)', async () => {
  const answer = await startScan(1, 3);
  await load(lastTab());
  await settleLong();
  const db = await linkLog();
  assert.equal(await db.deleteLinks(answer.harvestId, [`${DEMO}about/`]), 1); // the user's Delete (S9)
  await startWorker(); // Chrome stopped the worker; a new one starts
  await settleLong();
  await loadAll();
  assert.equal(data.run.state, 'finished');
  assert.equal(created.length, 3, 'no page opened twice');
  const kept = await db.matching(answer.harvestId, '');
  assert.equal(kept.includes(`${DEMO}about/`), false, 'not brought back by pages 2-3');
  assert.equal(new Set(kept).size, kept.length);
  assert.equal((await db.getHarvest(answer.harvestId)).counts.pagesScanned, 3);
});

test('spec #5, wiring: Chrome closed mid-scan pauses it with the note, keeps what was scanned, and Resume finishes it', async () => {
  const answer = await startScan(1, 3);
  await load(lastTab()); // page 1 read
  await settleLong();
  assert.equal(page('p2').state, 'loading', 'page 2 is open when Chrome closes');
  assert.deepEqual(await popup({ type: 'deleteLinks', harvestId: answer.harvestId, urls: [`${DEMO}about/`] }), { ok: true, deleted: 1 });
  await startWorker({ chromeRestarted: true });
  await settleLong();
  assert.equal(data.run.state, 'paused');
  assert.match(data.run.note, /Chrome was closed/);
  const db = await linkLog();
  const paused = await db.getHarvest(answer.harvestId);
  assert.equal(paused.state, 'paused');
  assert.equal(paused.counts.pagesScanned, 1, 'the pages already scanned are there');
  assert.ok(await db.getScanState(answer.harvestId), 'a paused harvest keeps its scan state');

  await popup({ type: 'control', action: 'resume' });
  await settleLong();
  await loadAll();
  assert.equal(data.run.state, 'finished');
  const done = await db.getHarvest(answer.harvestId);
  assert.equal(done.state, 'done');
  assert.equal(done.counts.pagesScanned, 3);
  const kept = await db.matching(answer.harvestId, '');
  assert.equal(kept.includes(`${DEMO}about/`), false, 'the deleted link did not come back');
  assert.equal(done.counts.kept, kept.length);
});

test('a scan refuses an unknown mode, and checks the template and pages like a run', async () => {
  assert.match((await popup({ type: 'startScan', entry: ENTRY, from: 1, to: 3, settings: SCAN, mode: 'ftp' })).error, /mode/);
  assert.match((await popup({ type: 'startScan', entry: { ...ENTRY, template: `${DEMO}page/` }, from: 1, to: 3, settings: SCAN })).error, /\{n\}/);
  assert.equal(data.run, undefined);
});

// --- S7: Subpage Scan, Background mode (docs/spec/subpage_scan.md, contract 2) ---

// The demo pages as raw HTML: the same links scanLinks finds there, as <a href>.
const demoHtml = (n) => `<!doctype html><title>Page ${n}</title><body>${demoLinks(n).map((l) => `<a href="${l}">x</a>`).join('\n')}</body>`;
function respond(body, { status = 200, statusText = '', type = 'text/html; charset=utf-8', url } = {}) {
  const response = new Response(body, { status, statusText, headers: type ? { 'content-type': type } : {} });
  if (url) Object.defineProperty(response, 'url', { value: url });
  if (!type) Object.defineProperty(response, 'headers', { value: new Headers() }); // Response adds text/plain itself
  return response;
}

async function startFetchScan(from, to, settings = {}) {
  for (let n = from; n <= to; n++) pageHtml[demoPage(n)] = demoHtml(n);
  const answer = await popup({ type: 'startScan', entry: ENTRY, from, to, settings: { ...SCAN, ...settings }, mode: 'fetch' });
  await settleLong();
  return answer;
}
// Lets every fetch and its harvest finish, page after page, until the run is over.
async function fetchAll(limit = 30) {
  for (let i = 0; i < limit && data.run.state === 'running'; i++) {
    await wait(0);
    await settleLong();
  }
}

test('a Background scan fetches each page with cookies, opens no tab, and fills the same link log (spec #2, wiring)', async () => {
  const answer = await startFetchScan(1, 3);
  assert.equal(answer.ok, true);
  await fetchAll();
  assert.equal(data.run.state, 'finished');
  assert.deepEqual(data.run.pages.map((p) => p.message), [
    '8 links found, 6 new, 0 removed as repeated', // as in Real tab mode: page 12 is outside the range 1-3
    '8 links found, 2 new, 0 removed as repeated',
    '8 links found, 2 new, 4 removed as repeated',
  ]);
  assert.deepEqual(created, [], 'no tab opened');
  assert.deepEqual(injected, [], 'no script run');
  assert.deepEqual(fetched.map((f) => f.url), [demoPage(1), demoPage(2), demoPage(3)], 'only the ticked pages');
  assert.ok(fetched.every((f) => f.init.credentials === 'include' && f.init.redirect === 'follow' && f.init.signal));
  const harvest = await (await linkLog()).getHarvest(answer.harvestId);
  assert.equal(harvest.mode, 'fetch');
  assert.deepEqual(harvest.counts, { kept: 6, removedAsRepeated: 4, pagesScanned: 3, pagesFailed: 0 });
  assert.equal(data.settings.scanMode, 'fetch');
});

test('Background: 404, not HTML, a network error and the timeout each fail the page with the reason', async () => {
  const answers = {
    [demoPage(1)]: () => respond('gone', { status: 404, statusText: 'Not Found' }),
    [demoPage(2)]: () => respond('PNG', { type: 'image/png' }),
    [demoPage(3)]: () => { throw new TypeError('Failed to fetch'); },
    [demoPage(4)]: () => { throw new DOMException('The operation timed out.', 'TimeoutError'); },
    [demoPage(5)]: () => respond('{}', { type: '' }),
  };
  fetchAnswer = (url) => answers[url]();
  const answer = await startFetchScan(1, 5, { pauseAfterFails: 0, loadTimeoutS: 30 });
  await fetchAll();
  assert.deepEqual(data.run.pages.map((p) => [p.state, p.message]), [
    ['failed', 'HTTP 404 Not Found'],
    ['failed', 'not an HTML page (image/png)'],
    ['failed', "couldn't fetch the page: Failed to fetch"],
    ['failed', 'no answer within 30 s'],
    ['failed', 'not an HTML page (no Content-Type)'],
  ]);
  const harvest = await (await linkLog()).getHarvest(answer.harvestId);
  assert.equal(harvest.counts.pagesFailed, 5);
  assert.equal(harvest.counts.pagesScanned, 0);
});

test('Background: links resolve against the address the fetch ended at, which the run table shows', async () => {
  const moved = `${DEMO}listing/`;
  fetchAnswer = () => respond('<a href="post/9/">a</a> <a href="/pages/post/10/">b</a>', { url: moved });
  const answer = await startFetchScan(1, 1);
  await fetchAll();
  assert.equal(data.run.pages[0].finalUrl, moved);
  assert.deepEqual(await (await linkLog()).matching(answer.harvestId, ''), [`${moved}post/9/`, `${DEMO}post/10/`]);
});

test('Background: only the first 5 MB of a page is read', async () => {
  const filler = 'x'.repeat(6 * 1024 * 1024);
  fetchAnswer = () => respond(`<a href="${DEMO}post/1/">a</a>${filler}<a href="${DEMO}post/2/">b</a>`);
  const answer = await startFetchScan(1, 1);
  await fetchAll();
  assert.equal(data.run.pages[0].state, 'done');
  assert.deepEqual(await (await linkLog()).matching(answer.harvestId, ''), [`${DEMO}post/1/`]);
});

test('Background: a worker Chrome stopped mid-fetch fetches that page again on its next start, not a timeout (S7)', async () => {
  let hung = 0;
  fetchAnswer = (url) => {
    if (url === demoPage(2) && hung++ === 0) return new Promise(() => {}); // dies with the worker
    return respond(pageHtml[url]);
  };
  const answer = await startFetchScan(1, 3, { loadTimeoutS: 10 });
  await fetchAll(3);
  assert.equal(data.run.pages[1].state, 'reading');
  await wait(9000); // most of the timeout gone, then Chrome stops the worker
  await startWorker();
  await settleLong();
  await wait(5000); // past the old deadline: a new one counts from the new worker's fetch
  await fetchAll();
  assert.equal(data.run.state, 'finished');
  assert.deepEqual(data.run.pages.map((p) => p.state), ['done', 'done', 'done']);
  assert.deepEqual(fetched.map((f) => f.url), [demoPage(1), demoPage(2), demoPage(2), demoPage(3)]);
  assert.equal((await (await linkLog()).getHarvest(answer.harvestId)).counts.pagesScanned, 3);
});

// --- S9: Delete and Clear from the links page (docs/spec/subpage_scan.md, contract 5) ---

// A finished harvest of 1,000 links on 2 pages, 1 in 5 of them a /post/1… address, straight into the link log.
// The link log outlives each test (one IndexedDB, as in Chrome): each call makes its own harvest.
let thousands = 0;
async function thousandLinks() {
  const db = await linkLog();
  const id = `h-thousand-${++thousands}`;
  await db.createHarvest({ harvestId: id, site: '127.0.0.1:8765', rootUrl: DEMO, template: ENTRY.template, pages: [1, 2],
    mode: 'fetch', startedAt: T0 });
  for (const page of [1, 2]) {
    const added = Array.from({ length: 500 }, (_, i) => ({
      url: i % 5 === 0 ? `${DEMO}post/1${page}${i}/` : `${DEMO}tag/${page}-${i}/`, firstPage: page, order: i,
    }));
    await db.applyPage(id, { added, removed: [], state: { kept: {}, seen: {}, deleted: {} }, now: T0 });
  }
  await db.setHarvestState(id, 'done', T0);
  return { db, id };
}

test('Select all matching then Delete removes exactly the matching links, drawn or not (spec #4, 1,000 links)', async () => {
  const { db, id } = await thousandLinks();
  const selected = await db.matching(id, '/post/1'); // what Select all matching selects
  assert.equal(selected.length, 200);
  const answer = await popup({ type: 'deleteLinks', harvestId: id, urls: selected });
  assert.deepEqual(answer, { ok: true, deleted: 200 });
  const left = await db.matching(id, '');
  assert.equal(left.length, 800);
  assert.ok(left.every((url) => url.includes('/tag/')));
  assert.equal((await db.getHarvest(id)).counts.kept, 800);
});

test('a link deleted from the links page during a scan does not come back from later pages', async () => {
  const answer = await startScan(1, 3);
  await load(lastTab());
  await settleLong();
  const reply = await popup({ type: 'deleteLinks', harvestId: answer.harvestId, urls: [`${DEMO}about/`] });
  assert.deepEqual(reply, { ok: true, deleted: 1 });
  await loadAll();
  assert.equal(data.run.state, 'finished');
  assert.equal((await (await linkLog()).matching(answer.harvestId, '')).includes(`${DEMO}about/`), false);
});

test('Clear harvest: refused while its scan runs, done once it ended; other harvests stay', async () => {
  const { db, id } = await thousandLinks();
  const answer = await startScan(1, 3);
  assert.match((await popup({ type: 'clearHarvest', harvestId: answer.harvestId })).error, /scan.*stop it first/i);
  assert.ok(await db.getHarvest(answer.harvestId));
  await popup({ type: 'control', action: 'stop' });
  await settleLong();
  assert.deepEqual(await popup({ type: 'clearHarvest', harvestId: answer.harvestId }), { ok: true });
  assert.equal(await db.getHarvest(answer.harvestId), undefined);
  assert.deepEqual(await db.matching(answer.harvestId, ''), []);
  assert.equal((await db.getHarvest(id)).counts.kept, 1000);
});

test('Delete and Clear check what they are given', async () => {
  assert.match((await popup({ type: 'deleteLinks', harvestId: 'h-x', urls: 'all' })).error, /addresses/);
  assert.match((await popup({ type: 'deleteLinks', urls: [] })).error, /harvest/);
  assert.match((await popup({ type: 'clearHarvest' })).error, /harvest/);
  assert.match((await popup({ type: 'deleteLinks', harvestId: 'h-none', urls: [`${DEMO}a/`] })).error, /no harvest h-none/);
});

// --- S10: Start a link run from the links page (docs/spec/subpage_scan.md, contract 5) ---

// A finished harvest: page 1 → posts 1-2, page 2 → posts 3-4, page 3 → post 5. Its own id per call.
let linkHarvests = 0;
async function smallHarvest() {
  const db = await linkLog();
  const id = `h-links-${++linkHarvests}`;
  await db.createHarvest({ harvestId: id, site: '127.0.0.1:8765', rootUrl: DEMO, template: ENTRY.template, pages: [1, 2, 3],
    mode: 'tab', startedAt: T0 });
  let order = 0;
  for (const [page, posts] of [[1, [1, 2]], [2, [3, 4]], [3, [5]]]) {
    const added = posts.map((n) => ({ url: `${DEMO}post/${n}/`, firstPage: page, order: order++ }));
    await db.applyPage(id, { added, removed: [], state: { kept: {}, seen: {}, deleted: {} }, now: T0 });
  }
  await db.setHarvestState(id, 'done', T0);
  return { db, id };
}
const post = (n) => `${DEMO}post/${n}/`;
const LINK_RULES = { useReceiver: true, delayMs: 1000, dwellMs: 3000, tabsAtOnce: 1, loadTimeoutS: 60, scanMode: 'tab' };

test('spec #6, wiring: Start runs the selected links in log order through the receiver, each from its page', async () => {
  const { db, id } = await smallHarvest();
  const before = await db.linksByPage(id);
  data.settings = { ...LINK_RULES }; // the run page's rules, saved by the last Start or Scan
  await connect();
  receiverAnswers = accepting();
  // selected in another order, plus an address that isn't in the harvest (it must never open)
  const answer = await popup({ type: 'startLinkRun', harvestId: id, urls: [post(5), post(3), post(1), `${DEMO}elsewhere/`] });
  await flush();
  assert.equal(answer.ok, true);
  assert.equal(answer.count, 3);
  assert.equal(data.run.kind, 'links');
  assert.equal(data.run.harvestId, id);
  assert.equal(data.run.site, '127.0.0.1:8765');
  assert.deepEqual(data.run.receiver, { v: 1, name: 'Fake receiver', version: '0.1.0', id: RECEIVER });
  assert.deepEqual(data.run.pages.map((p) => [p.number, p.url, p.sourcePage]), [[1, post(1), 1], [2, post(3), 2], [3, post(5), 3]]);
  assert.equal(data.run.settings.scanMode, undefined, 'a run\'s settings carry no scanMode');

  for (const [n, url] of [[1, post(1)], [2, post(3)], [3, post(5)]]) {
    assert.equal(created.length, n);
    const tab = lastTab();
    assert.equal(created.at(-1).url, url);
    await load(tab);
    const go = toReceiver.at(-1).message;
    assert.equal(go.type, 'go');
    assert.equal(go.url, url);
    assert.deepEqual(go.page, { index: n, total: 3 });
    assert.deepEqual(await fromExtension(done(`p${n}`)), ok());
    assert.ok(removed.includes(tab));
    await wait(1000);
  }
  assert.equal(data.run.state, 'finished');
  assert.deepEqual(created.map((c) => c.url), [post(1), post(3), post(5)], 'only the selected links, never another');
  assert.deepEqual(data.history[0].pages.map((p) => [p.url, p.state, p.sourcePage]),
    [[post(1), 'done', 1], [post(3), 'done', 2], [post(5), 'done', 3]]);
  assert.deepEqual(await db.linksByPage(id), before, 'the harvest is unchanged by the run');
});

test('Start is refused while a run or a scan is active, and checks what it is given', async () => {
  const { id } = await smallHarvest();
  data.settings = { ...LINK_RULES, useReceiver: false };
  await startRun(2);
  assert.match((await popup({ type: 'startLinkRun', harvestId: id, urls: [post(1)] })).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await startScan(1, 2);
  assert.match((await popup({ type: 'startLinkRun', harvestId: id, urls: [post(1)] })).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await flush();

  assert.match((await popup({ type: 'startLinkRun', harvestId: 'h-none', urls: [post(1)] })).error, /no harvest h-none/);
  assert.match((await popup({ type: 'startLinkRun', urls: [post(1)] })).error, /harvest/);
  assert.match((await popup({ type: 'startLinkRun', harvestId: id, urls: 'all' })).error, /addresses/);
  assert.match((await popup({ type: 'startLinkRun', harvestId: id, urls: [`${DEMO}elsewhere/`] })).error, /none of the selected/i);
  data.settings = { ...LINK_RULES, tabsAtOnce: 0 };
  assert.match((await popup({ type: 'startLinkRun', harvestId: id, urls: [post(1)] })).error, /run settings.*run page/);
  data.settings = undefined;
  delete data.settings;
  const plain = await popup({ type: 'startLinkRun', harvestId: id, urls: [post(2)] });
  assert.equal(plain.ok, true, 'no saved settings: the defaults');
});

// --- S11: the size check (spec #7) ---

test('spec #7, unit: 50,000 links (the dev seedHarvest call) read, filter and select in under 1 s each, and outlive the worker', async () => {
  const id = await globalThis.seedHarvest(50_000, 100);
  const db = await linkLog();
  assert.equal((await db.getHarvest(id)).counts.kept, 50_000);
  const timed = async (fn) => {
    const start = performance.now();
    const result = await fn();
    return { result, ms: performance.now() - start };
  };
  // what the links page does: one read of every address, then the filter and the select button in memory
  const read = await timed(() => db.linksByPage(id));
  assert.equal(read.result.length, 100);
  assert.equal(read.result.reduce((n, g) => n + g.urls.length, 0), 50_000);
  const filter = await timed(() => read.result.flatMap(({ urls }) => urls.filter(matcher('/post/'))));
  assert.equal(filter.result.length, 5_000);
  const select = await timed(() => {
    const selected = new Set();
    const { unselect } = selectButton('/post/', filter.result, selected);
    for (const url of filter.result) if (!unselect) selected.add(url);
    return selectButton('/post/', filter.result, selected);
  });
  assert.equal(select.result.label, 'Unselect the 5,000 matching');
  for (const [what, { ms }] of Object.entries({ read, filter, select })) assert.ok(ms < 1000, `${what} took ${Math.round(ms)} ms`);

  await startWorker(); // Chrome stopped the worker: the link log is still there
  assert.equal((await (await linkLog()).getHarvest(id)).counts.kept, 50_000);
  await popup({ type: 'clearHarvest', harvestId: id });
});

// --- v0.3: Open a list (docs/spec/url_list.md) ---

const LIST_RULES = { useReceiver: true, delayMs: 1000, dwellMs: 3000, tabsAtOnce: 1, loadTimeoutS: 60, pauseAfterFails: 3 };
const startList = async (text, settings = {}) => {
  const answer = await popup({ type: 'startListRun', text, settings: { ...LIST_RULES, ...settings } });
  await flush();
  return answer;
};

test('url-list spec #1, wiring: the listed addresses open in order through the receiver; skipped lines never open', async () => {
  await connect();
  receiverAnswers = accepting();
  data.settings = { ...LIST_RULES, scanMode: 'fetch' }; // a Scan mode chosen earlier
  const text = [post(1), '', 'hello', post(3), post(1).replace('http:', 'HTTP:'), `  ${post(2)}  `].join('\n');
  const answer = await startList(text, { delayMs: 500 });
  assert.equal(answer.ok, true);
  assert.equal(answer.count, 3);
  assert.equal(answer.skipped, 2, '"hello" and the repeat of line 1');
  assert.equal(data.run.kind, 'list');
  assert.equal(data.run.site, '127.0.0.1:8765');
  assert.deepEqual(data.run.pages.map((p) => [p.number, p.url, p.sourceLine, p.site]), [
    [1, post(1), 1, '127.0.0.1:8765'], [2, post(3), 4, '127.0.0.1:8765'], [3, post(2), 6, '127.0.0.1:8765'],
  ]);
  assert.deepEqual(data.settings, { ...DEFAULT_SETTINGS, ...LIST_RULES, delayMs: 500, scanMode: 'fetch' },
    'the rules become the defaults; the Scan mode stays');

  for (const [n, url] of [[1, post(1)], [2, post(3)], [3, post(2)]]) {
    assert.equal(created.at(-1).url, url);
    const tab = lastTab();
    await load(tab);
    const go = toReceiver.at(-1).message;
    assert.deepEqual([go.type, go.url, go.site], ['go', url, '127.0.0.1:8765']);
    assert.deepEqual(await fromExtension(done(`p${n}`)), ok());
    await wait(500);
  }
  assert.equal(data.run.state, 'finished');
  assert.deepEqual(created.map((c) => c.url), [post(1), post(3), post(2)], 'exactly the listed addresses, each once');
  assert.deepEqual(data.history[0].pages.map((p) => [p.sourceLine, p.state]), [[1, 'done'], [4, 'done'], [6, 'done']]);
});

test('url-list spec #2, wiring: a mixed-site list runs every site; each go names its page\'s own site', async () => {
  await connect();
  receiverAnswers = accepting();
  const other = 'http://localhost:8765/pages/post/9/';
  const answer = await startList(`${post(1)}\n${other}\nhttps://example.org/a`, { delayMs: 0 });
  assert.equal(answer.ok, true);
  assert.equal(data.run.site, 'list · 3 sites');
  await load(lastTab());
  assert.equal(toReceiver.at(-1).message.site, '127.0.0.1:8765');
  await fromExtension(done('p1'));
  await flush();
  await load(lastTab());
  assert.equal(created.at(-1).url, other);
  assert.equal(toReceiver.at(-1).message.site, 'localhost:8765');
});

test('url-list spec #3, wiring: refused while a run or scan is active, with no address, over 5,000, or bad rules', async () => {
  data.settings = { ...LIST_RULES, useReceiver: false };
  await startRun(2);
  assert.match((await startList(post(1))).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await startScan(1, 2);
  assert.match((await startList(post(1))).error, /already active/);
  await popup({ type: 'control', action: 'stop' });
  await flush();
  const before = created.length;

  assert.match((await startList('')).error, /no web address/);
  assert.match((await startList('hello\nftp://a.com/x')).error, /no web address/);
  assert.match((await popup({ type: 'startListRun', settings: LIST_RULES })).error, /Paste a list/);
  const many = Array.from({ length: 5001 }, (_, i) => `https://a.com/${i}`).join('\n');
  assert.equal((await startList(many)).error, 'A list can hold at most 5,000 addresses (this one has 5,001).');
  assert.match((await startList(post(1), { tabsAtOnce: 0 })).error, /tabsAtOnce must be a whole number/);
  assert.equal(created.length, before, 'nothing opened');
});
