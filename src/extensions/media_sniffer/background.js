// SPDX-License-Identifier: GPL-3.0-or-later
//
// The service worker: Chrome's events in, lib/ logic in the middle, storage and the relay out.
// The rules live in lib/ (tested with node --test); this file only wires them to chrome.*.

import { classify, getHeader, totalSize, withoutCookies, emptyTab, addToTab } from './lib/detect.js';
import { RelayClient, HOST_NAME, NOT_REGISTERED } from './lib/relay_client.js';
import { cookiesFor } from './lib/cookies.js';
import { oneItemBatch, addResult } from './lib/download.js';
import { TabResolver, isChallenge } from './lib/tab_resolver.js';
import { logEntry, addToLog, badgeText } from './lib/log.js';
import { LogSender, logState, OUTBOX, V1_LOG, DROPPED } from './lib/log_sender.js';
import { scanFrame, scannedItems } from './lib/scan.js';
import { PagesReceiver, readSettings, SETTINGS as PAGES_SETTINGS, OLD_LOG as OLD_PAGES_LOG, SETTLE_DEFAULT_S } from './lib/pages_receiver.js';
import { isOurs } from './lib/protocol.js';
import { ButtonRequests } from './lib/button_requests.js';
import { BatchWatch } from './lib/batch_watch.js';
import { listItem } from './lib/download.js';
import { addEvents, describeAddress, shortenText } from './lib/history.js';
import { makeReport } from './lib/problem_report.js';

// --- Storage -----------------------------------------------------------------
// Chrome stops an idle service worker after ~30 s, which wipes every variable.
// So anything the popup needs lives in chrome.storage.session (memory only, cleared when
// the browser closes), and the log (T19) in chrome.storage.local, which survives a restart. Each
// change is a read-modify-write, so changes are queued one after another; two events arriving
// together can't overwrite each other.

let queue = Promise.resolve();

function update(area, key, change) {
  queue = queue
    .then(async () => {
      const store = chrome.storage[area];
      const { [key]: current } = await store.get(key);
      const next = change(current);
      if (next === current) return { next, changed: false };
      if (next === undefined) await store.remove(key);
      else await store.set({ [key]: next });
      return { next, changed: true };
    })
    .catch(err => {
      console.error('storage update failed', err);
      return { changed: false };
    });
  return queue;
}

const updateSession = (key, change) => update('session', key, change);

// The badge: each tab's item count, or REC on every tab while log mode is on.
function setBadge(tabId, count) {
  chrome.action.setBadgeText({ tabId, text: badgeText(recording, count) })
    .catch(() => {}); // the tab closed meanwhile (a resolve tab closes as soon as it has the file)
}

function remember(tabId, item) {
  updateSession(`tab:${tabId}`, (tab = emptyTab()) => addToTab(tab, item)).then(({ next, changed }) => {
    if (changed && next) setBadge(tabId, next.items.length);
    // A blob: player may get its button now: its document asks again (contract 16.6). One without our script doesn't hear it.
    if (changed && item.kind === 'playlist') {
      for (const documentId of item.documents ?? []) chrome.tabs.sendMessage(tabId, { type: 'button-media' }, { documentId }).catch(() => {});
    }
  });
}

function forgetTab(tabId) {
  updateSession(`tab:${tabId}`, () => undefined);
  setBadge(tabId, 0);
}

// recordEvents adds to a tab's history (contract 16.8), which only the popup's Copy report reads.
function recordEvents(tabId, events) {
  updateSession(`history:${tabId}`, (history) => addEvents(history, events));
}

// --- Log mode (T19, T35) -----------------------------------------------------------
// Off by default. While on, every detected or scanned file and playlist from every tab goes to the engine's
// review log (lib/log_sender.js: through an outbox of at most 500 while the engine can't be reached), except from
// the engine's own resolve tabs. A captured Authorization stays in session storage: the engine asks for it.

let recording = false;

chrome.storage.local.get('logOn').then(({ logOn }) => {
  if (logOn) setRecording(true);
}).catch(() => {});

async function setRecording(on) {
  if (on && !recording) await update('local', DROPPED, () => undefined); // a new recording starts the count again
  recording = on;
  await chrome.storage.local.set({ logOn: on });
  chrome.action.setBadgeText({ text: on ? 'REC' : '' }).catch(() => {});
  // Per-tab texts win over the global one, so every open tab is set again.
  const tabs = await chrome.tabs.query({}).catch(() => []);
  const keys = tabs.map(t => `tab:${t.id}`);
  const stored = keys.length ? await chrome.storage.session.get(keys) : {};
  for (const t of tabs) setBadge(t.id, stored[`tab:${t.id}`]?.items.length ?? 0);
}

async function logItem(tabId, item) {
  if (!recording || resolver.has(tabId) || (item.kind !== 'media' && item.kind !== 'playlist')) return;
  const tab = await chrome.tabs.get(tabId).catch(() => null);
  const { entry, auth } = logEntry(item, tab);
  // The token first: the engine may ask for it as soon as the entry arrives.
  if (auth) await updateSession('logAuth', (auths = {}) => (auths[entry.url] === auth ? auths : { ...auths, [entry.url]: auth }));
  await logSender.add(entry);
}

// logSender sends log entries to the engine, and v1's log on first contact. Its storage goes through the same queue
// as everything else here.
const logSender = new LogSender({
  read: async (key) => (await chrome.storage.local.get(key))[key],
  update: (key, change) => update('local', key, change),
  post: async (entries) => relay.api('POST', '/log', entries),
  warn: (text) => console.warn('HubDownload log:', text),
});

// popupLog is what the popup shows about the log: the engine's count, what waits in Chrome, and the entries that
// need re-capture.
async function popupLog() {
  const [{ logOn, [OUTBOX]: outbox = [], [V1_LOG]: v1 = [], [DROPPED]: dropped = 0 }, { logAuth = {} }] = await Promise.all([
    chrome.storage.local.get(['logOn', OUTBOX, V1_LOG, DROPPED]), chrome.storage.session.get('logAuth'),
  ]);
  let engine = null;
  if (engineUp) {
    const reply = await relay.api('GET', '/log').catch(() => null);
    if (reply?.status === 200 && Array.isArray(reply.body)) engine = reply.body;
  }
  return { ok: true, on: Boolean(logOn), ...logState({ engine, waiting: [...v1, ...outbox], dropped, auths: logAuth }) };
}

// --- The app's pages (T39) -----------------------------------------------------------------------
// The extension's Downloads, Review log and Settings pages moved into the desktop app (T36, T37, and Settings
// after 2.1.0); the popup asks the engine to show the app's (POST /ui/show).

function engineError(reply) {
  return { ok: false, message: reply?.body?.error?.message || `the engine answered ${reply?.status ?? 'nothing'}`, details: reply?.body?.error?.details };
}

// showInApp asks the engine to open the desktop app's window on page, starting the app when none is running.
async function showInApp(page) {
  if (!['downloads', 'review', 'settings'].includes(page)) return { ok: false, message: 'not a page of the HubDownload app' };
  const reply = await relay.api('POST', '/ui/show', { page });
  return reply.status === 202 ? { ok: true, app: reply.body?.app } : engineError(reply);
}

// startHubDownload is the popup's Start HubDownload (T39), shown while the engine isn't running (after the tray's
// Exit, say). Any engine call makes the relay start the app in the tray, which starts the engine. The first call can
// fail on the engine that just went away (the relay then forgets it); the second starts it.
async function startHubDownload() {
  for (let attempt = 1; ; attempt++) {
    try {
      const reply = await relay.api('GET', '/health');
      return reply.status === 200 ? { ok: true } : engineError(reply);
    } catch (err) {
      if (attempt === 2 || err.code !== 'engine_unavailable') return { ok: false, message: err.message };
    }
  }
}

// --- Scan page (T19) -----------------------------------------------------------------
// The popup's button: every frame of the tab is read for media elements and media links (lib/scan.js).
// What it finds joins the tab's list (and the log, while it is on). No link is followed.

async function scan(tabId) {
  let results;
  try {
    results = await chrome.scripting.executeScript({ target: { tabId, allFrames: true }, func: scanFrame });
  } catch (err) {
    return { ok: false, message: `This page can't be scanned: ${err.message}` };
  }
  const items = scannedItems((results || []).map(r => r?.result));
  for (const item of items) {
    remember(tabId, item);
    logItem(tabId, item);
  }
  const count = (kind) => items.filter(i => i.kind === kind).length;
  return { ok: true, media: count('media'), playlists: count('playlist'), streams: count('stream') };
}

// --- Resolve in browser ------------------------------------------------------------
// The engine hands over links that aren't media files (spec contract 8). Each opens in a muted
// background tab; the capture below also feeds that tab's requests to the resolver. The open tabs'
// ids live in session storage, so a restarted worker closes the ones it lost.

const resolver = new TabResolver({
  tabs: chrome.tabs,
  windows: chrome.windows,
  scripting: chrome.scripting,
  onTabs: (ids) => updateSession('resolveTabs', () => (ids.length ? ids : undefined)),
  log: (step, details) => console.info('HubDownload resolve:', step, details ?? ''),
});

chrome.storage.session.get('resolveTabs').then(({ resolveTabs = [] }) => {
  for (const id of resolveTabs) if (!resolver.has(id)) chrome.tabs.remove(id).catch(() => {});
}).catch(() => {});

chrome.tabs.onUpdated.addListener((tabId, info) => {
  if (info.status === 'complete') resolver.loaded(tabId);
});

// --- Capture -----------------------------------------------------------------
// Two events per request. onSendHeaders sees what the browser SENDS (referer, user-agent);
// onHeadersReceived sees what the server ANSWERS (content-type). They share a requestId, so
// the request headers wait here for the few milliseconds until the answer arrives.

const pendingHeaders = new Map();

chrome.webRequest.onSendHeaders.addListener(
  (details) => {
    if (details.tabId < 0) return; // not from a tab (e.g. this extension's own requests)
    if (details.type === 'main_frame') { // the tab opened a new page
      forgetTab(details.tabId);
      updateSession(`history:${details.tabId}`, (history) => history && addEvents(history, [{ at: Date.now(), event: 'page' }]));
    }
    pendingHeaders.set(details.requestId, withoutCookies(details.requestHeaders));
  },
  { urls: ['<all_urls>'] },
  ['requestHeaders', 'extraHeaders'], // extraHeaders: without it Chrome hides Referer
);

chrome.webRequest.onHeadersReceived.addListener(
  (details) => {
    const requestHeaders = pendingHeaders.get(details.requestId) || [];
    pendingHeaders.delete(details.requestId);

    if (details.tabId < 0) return;
    // A bot check answers with an error status, so it is looked for first.
    if (resolver.has(details.tabId) && isChallenge(details.responseHeaders)) resolver.challenged(details.tabId);
    if (details.statusCode < 200 || details.statusCode >= 300) return; // skip redirects, errors
    const contentType = getHeader(details.responseHeaders, 'content-type').toLowerCase();
    const found = classify(details.url, contentType);
    if (!found) return;

    const item = {
      url: details.url,
      contentType,
      size: totalSize(details.responseHeaders),
      requestHeaders,
      documents: details.documentId ? [details.documentId] : [], // which page or frame asked (contract 16.7)
      capturedAt: new Date().toISOString(),
      ...found,
    };
    remember(details.tabId, item);
    logItem(details.tabId, item);
    resolver.recordSeen(details.tabId, item);
  },
  { urls: ['<all_urls>'] },
  ['responseHeaders'],
);

// A request that fails never reaches onHeadersReceived; don't leak its headers.
chrome.webRequest.onErrorOccurred.addListener(
  (details) => pendingHeaders.delete(details.requestId),
  { urls: ['<all_urls>'] },
);

chrome.tabs.onRemoved.addListener((tabId) => {
  forgetTab(tabId);
  updateSession(`history:${tabId}`, () => undefined);
  resolver.removed(tabId);
});

// --- The relay -----------------------------------------------------------------
// One port to `hubdl native-host`, opened whenever the service worker starts. While it is
// open Chrome keeps this worker alive; lib/relay_client.js reopens it when the relay exits.

// --- The Settings page (T23) ---------------------------------------------------------------------
// This worker holds the one relay port and its event stream. Open pages connect here (port "events") and get
// every engine event, the relay's status, and "reload" when the engine comes back (events were missed meanwhile).

const pages = new Set();
let engineUp = false;

function toPages(name, data) {
  for (const port of pages) {
    try {
      port.postMessage({ name, data });
    } catch {
      pages.delete(port); // closing: onDisconnect follows
    }
  }
}

chrome.runtime.onConnect.addListener((port) => {
  if (port.name !== 'events' || !ownPage(port.sender)) {
    port.disconnect();
    return;
  }
  pages.add(port);
  port.onDisconnect.addListener(() => pages.delete(port));
});

// batchWatch follows the batches of the on-page button for jobs that fail at once (contract 16.4).
const batchWatch = new BatchWatch({
  jobsOf: async (batchId) => {
    const reply = await relay.api('GET', `/jobs?batch=${encodeURIComponent(batchId)}`);
    return Array.isArray(reply.body) ? reply.body : [];
  },
});

const relay = new RelayClient({
  connect: () => chrome.runtime.connectNative(HOST_NAME),
  lastError: () => chrome.runtime.lastError?.message,
  onStatus: (status) => {
    chrome.storage.session.set({ relay: status }).catch(err => console.error('storage update failed', err));
    const up = status.relay === 'connected' && status.engine?.connected === true;
    if (up && !engineUp) {
      toPages('reload');
      // The engine is there: settings 1.5.0 kept here move to it now, so the app's Settings page shows them at once.
      pagesSettings().catch(() => {});
      batchWatch.recheck(); // an engine that a click started may have failed the job already
    }
    engineUp = up;
    logSender.online(up);
    toPages('status', status);
  },
  onEvent: (name, data) => { // job, batch, browser and overflow events
    toPages(name, data);
    batchWatch.event(name, data);
  },
  // The engine asks for a download's cookies when it needs them (spec contract 2): answered live, never kept.
  onCookieRequest: (url) => cookiesFor(url, (query) => chrome.cookies.getAll(query)),
  // ... and to find the media of a page link, in a tab of the user's own Chrome (contract 8).
  onResolveRequest: (url, options) => resolver.resolve(url, options),
  // ... and for a token log mode captured, when a log download or export needs it (spec v2 contract 11): from
  // session memory, by exact URL; '' when this Chrome session hasn't got it (re-capture needed).
  onTokenRequest: async (url) => (await chrome.storage.session.get('logAuth')).logAuth?.[url] || '',
});
relay.start();

// --- The Pagination Controller (spec contract 15) ------------------------------------------------
// Another extension, the Pagination Controller, opens listing pages and sends `go` for each loaded one
// (docs/design/controller_protocol.md, hubdl-pages v1). lib/pages_receiver.js answers; here it gets its hands: the
// tab's media (the Scan, plus what the sniffer caught), the engine through the relay, and the controller.
// Only the controllers listed on the desktop app's Settings page are answered (empty: the feature is off). Those
// settings, and the activity lines, live in the engine (GET/PUT /pages/settings, POST /pages/activity).

const sleep = (ms) => new Promise(resolve => setTimeout(resolve, ms));

// collectPage is what a page's batch is made of: the Scan of every frame (it adds what it finds to the tab's
// items), then the tab's items as list entries. A tab's items are files and playlists only (streams and segments
// are counted apart, lib/detect.js). A page that can't be scanned keeps what the sniffer caught.
async function collectPage(tabId) {
  await scan(tabId).catch(() => null);
  await queue; // the Scan's items are written through the storage queue
  const tab = await chrome.tabs.get(tabId).catch(() => null);
  if (!tab) return { ok: false, message: "the page's tab was closed" };
  const key = `tab:${tabId}`;
  const { [key]: found } = await chrome.storage.session.get(key);
  return { ok: true, items: (found?.items ?? []).map(i => listItem(i, tab)) };
}

// submitBatch is POST /batches. When the engine isn't running, the relay starts the app (v2 Decided 7); the first
// call can fail on an engine that just went away, so it is tried once more, as Start HubDownload does. A failed
// call never reached the engine, so trying again can't make a second batch.
async function submitBatch(body, onRetry = () => {}) {
  for (let attempt = 1; ; attempt++) {
    try {
      return await relay.api('POST', '/batches', body);
    } catch (err) {
      if (attempt === 2 || err.code !== 'engine_unavailable') throw err;
      onRetry();
    }
  }
}

// submitClick is submitBatch for the on-page button (contract 16.4). It calls onStarting, once, when HubDownload isn't
// running: known before, learned from a first call that failed, or supposed when the engine isn't there after a second.
const SLOW_START_MS = 1000;
async function submitClick(body, onStarting) {
  let told = false;
  const tellStarting = () => {
    if (!told) onStarting();
    told = true;
  };
  if (relay.status.relay === 'down') relay.retryNow(); // as opening the popup does: don't wait for the next try
  if (relay.status.relay === 'connected' && !engineUp) tellStarting();
  const timer = setTimeout(() => { if (!engineUp) tellStarting(); }, SLOW_START_MS);
  try {
    return await submitBatch(body, tellStarting);
  } catch (err) {
    throw relay.status.notInstalled ? new Error(NOT_REGISTERED) : err;
  } finally {
    clearTimeout(timer);
  }
}

async function findBatch(name) {
  const reply = await relay.api('GET', '/batches');
  if (reply.status !== 200 || !Array.isArray(reply.body)) throw new Error(`the engine answered ${reply.status}`);
  return reply.body.find(b => b.name === name) ?? null;
}

// relayReady: a go needs the relay, not a running engine (the relay starts it). A worker that a message just started
// is still saying hello to the relay, so it waits up to 3 s for the answer.
async function relayReady() {
  for (let waited = 0; relay.status.relay === 'connecting' && waited < 3000; waited += 100) await sleep(100);
  const { relay: state, error, notInstalled } = relay.status;
  if (state === 'connected') return { ok: true };
  if (notInstalled) return { ok: false, message: NOT_REGISTERED };
  return { ok: false, message: `HubDownload's relay isn't connected${error ? `: ${error}` : ''}` };
}

// within resolves with work's answer, or rejects after ms: a controller wants its reply within 5 s.
function within(work, ms) {
  let timer;
  const late = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`no answer within ${ms / 1000} s`)), ms); });
  return Promise.race([work, late]).finally(() => clearTimeout(timer));
}

// pagesSettings reads the Pagination Controller's settings from the engine, on every message, so a change in the
// app counts at once. The last copy read is kept in this extension's storage and used when the engine can't answer
// in time (it may be starting): the receiver still answers hello, status and cancel then. Settings from before they
// moved (extension 1.5.0 kept them here) go to the engine once, while it has never saved any.
const SETTINGS_WAIT_MS = 2000;
async function pagesSettings() {
  try {
    for (let waited = 0; relay.status.relay === 'connecting' && waited < SETTINGS_WAIT_MS; waited += 100) await sleep(100);
    let reply = await within(relay.api('GET', '/pages/settings'), SETTINGS_WAIT_MS);
    if (reply.status !== 200 || !reply.body) throw new Error(`the engine answered ${reply.status}`);
    const { [PAGES_SETTINGS]: kept } = await chrome.storage.local.get(PAGES_SETTINGS);
    const older = readSettings(kept);
    if (!reply.body.saved && (older.allowed.length || older.settleS !== SETTLE_DEFAULT_S)) {
      const moved = await within(relay.api('PUT', '/pages/settings', older), SETTINGS_WAIT_MS);
      if (moved.status === 200 && moved.body) reply = moved;
    }
    const settings = readSettings(reply.body);
    await chrome.storage.local.set({ [PAGES_SETTINGS]: settings });
    return settings;
  } catch {
    return readSettings((await chrome.storage.local.get(PAGES_SETTINGS))[PAGES_SETTINGS]);
  }
}

// reportPages sends one activity line to the engine, for the app's Settings page. Never waited for: a line that
// can't be sent is lost, and an answer is never late because of it.
function reportPages(line) {
  if (relay.status.relay !== 'connected') return;
  relay.api('POST', '/pages/activity', line).catch(() => {});
}

const manifest = chrome.runtime.getManifest();
const pagesReceiver = new PagesReceiver({
  read: async (key) => (await chrome.storage.local.get(key))[key],
  update: (key, change) => update('local', key, change),
  now: () => Date.now(),
  sleep,
  every: (ms, fn) => {
    const timer = setInterval(fn, ms);
    return () => clearInterval(timer);
  },
  collect: collectPage,
  submit: submitBatch,
  findBatch,
  tell: (controllerId, message) => chrome.runtime.sendMessage(controllerId, message),
  relayReady,
  settings: pagesSettings,
  report: reportPages,
  receiver: { name: manifest.name, version: manifest.version },
});

// A message that isn't ours gets no answer at all; ours always gets exactly one, after an await (hence true).
chrome.runtime.onMessageExternal.addListener((message, sender, sendResponse) => {
  if (!isOurs(message)) return undefined;
  pagesReceiver.handle(message, sender).then(sendResponse);
  return true;
});

// A stopped worker loses its timers: the pages it was working on start again (15.4).
pagesReceiver.resume();
// Extension 1.5.0 kept the activity lines here, for its own Settings page; they live in the engine now.
chrome.storage.local.remove(OLD_PAGES_LOG).catch(() => {});

// --- The popup -----------------------------------------------------------------
// The popup only asks; the work happens here, so closing the popup doesn't cancel it.

// download sends one captured item to the engine as a one-item batch with the default settings. The popup
// names the item by tab and URL only: what is sent comes from what this worker captured.
async function download(tabId, url) {
  const key = `tab:${tabId}`;
  const { [key]: tab } = await chrome.storage.session.get(key);
  const item = tab?.items.find(i => i.url === url);
  if (!item) return { ok: false, message: 'That item is gone: reload the page and try again.' };
  if (item.kind !== 'media' && item.kind !== 'playlist') return { ok: false, message: 'Only files and playlists can be downloaded.' };
  const page = await chrome.tabs.get(tabId).catch(() => null);
  const result = await relay.api('POST', '/batches', oneItemBatch(item, page)).then(addResult, (err) => ({ ok: false, message: err.message }));
  recordEvents(tabId, [{ at: Date.now(), event: 'popup', ok: result.ok, message: shortenText(result.message), batch: result.batchId, ...describeAddress(url) }]);
  return result;
}

// problemReport is the text of the popup's Copy report (contract 16.8).
async function problemReport(tabId) {
  await queue; // what just happened is written through the storage queue
  const [tabKey, historyKey] = [`tab:${tabId}`, `history:${tabId}`];
  const stored = await chrome.storage.session.get([tabKey, historyKey]);
  const page = await chrome.tabs.get(tabId).catch(() => null);
  const { onPageButton } = await chrome.storage.local.get('onPageButton');
  const text = makeReport({
    history: stored[historyKey], captured: stored[tabKey], page: page?.url, relay: relay.status, switchedOn: onPageButton !== false,
    version: manifest.version, browser: globalThis.navigator?.userAgent, now: Date.now(),
  });
  return { ok: true, text };
}

// Only this extension's own pages may ask: not a web page, and not a script injected into one (T19's scan).
const ownPage = (sender) => sender?.id === chrome.runtime.id && String(sender.url).startsWith(chrome.runtime.getURL(''));

// The on-page button's messages (contract 16.6) come from this extension's content script, in a tab's page or frame.
// They are the only ones it may send.
const ownContentScript = (sender) => sender?.id === chrome.runtime.id && Boolean(sender.tab && sender.documentId) && !ownPage(sender);

const buttonRequests = new ButtonRequests({
  itemsOf: async (tabId) => {
    await queue; // what was just captured is written through the storage queue
    const key = `tab:${tabId}`;
    return (await chrome.storage.session.get(key))[key]?.items ?? [];
  },
  tabOf: (tabId) => chrome.tabs.get(tabId).catch(() => null),
  submit: submitClick,
  watch: batchWatch,
  // The page may be gone by now: then nobody needs the message.
  tell: (sender, message) => { chrome.tabs.sendMessage(sender.tab.id, message, { documentId: sender.documentId }).catch(() => {}); },
  isResolveTab: (tabId) => resolver.has(tabId),
  record: recordEvents,
});

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  if (String(msg?.type).startsWith('button-')) {
    if (!ownContentScript(sender)) return;
    buttonRequests.handle(msg, sender).then(sendResponse, (err) => {
      recordEvents(sender.tab.id, [{ at: Date.now(), event: 'error', frame: sender.documentId, message: shortenText(err.message) }]);
      sendResponse({ state: 'refused', message: err.message });
    });
    return true;
  }
  if (!ownPage(sender)) return;
  if (msg?.type === 'relay-retry') relay.retryNow();
  if (msg?.type === 'log-mode') {
    setRecording(msg.on === true).then(() => sendResponse({ ok: true }), (err) => sendResponse({ ok: false, message: err.message }));
    return true;
  }
  const answer = (work) => {
    work.catch(err => ({ ok: false, message: err.message })).then(sendResponse);
    return true;
  };
  if (msg?.type === 'ui-show') return answer(showInApp(msg.page));
  if (msg?.type === 'start-app') return answer(startHubDownload());
  if (msg?.type === 'relay-status') return answer(Promise.resolve({ ok: true, status: relay.status }));
  if (msg?.type === 'log-state') return answer(popupLog());
  if (msg?.type === 'problem-report') return answer(problemReport(msg.tabId));
  if (msg?.type === 'scan') {
    scan(msg.tabId).catch(err => ({ ok: false, message: err.message })).then(sendResponse);
    return true;
  }
  if (msg?.type === 'download') {
    download(msg.tabId, msg.url)
      .catch(err => ({ ok: false, message: err.message }))
      .then(sendResponse);
    return true; // the answer comes later
  }
});
