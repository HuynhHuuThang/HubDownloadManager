// SPDX-License-Identifier: GPL-3.0-or-later
// The Pagination Controller's service worker: the only writer of its storage. The pages (popup, run page, and
// later the log page) ask it for things with chrome.runtime.sendMessage and render what it stores.
//
// The run: every change goes through apply(event), one at a time. It loads the stored run, steps it
// (lib/queue.js), stores the result, and only then carries out the actions: open or close a tab, send a message
// to the receiver. Chrome events for the run's own tabs, the replies to our messages and the receiver's own
// messages become queue events; timers become 'tick'. Chrome may stop this worker at any moment: nothing lives
// only in variables, and the next start picks the run up from storage (spec contract 3).
//
// The receiver (HubDownload, or src/extensions/test_doubles/fake_receiver) speaks docs/design/controller_protocol.md.
// Tasks: Detect and Save (C8), the run wiring (C9), the receiver (C10).
//
// Subpage Scan (docs/spec/subpage_scan.md): a scan is a run of kind 'scan'. Its readLinks action reads a page's
// links (Real tab: scanLinks in the page's tab; Background: a fetch read by lib/html_links.js), lib/harvest.js filters them, and
// lib/link_db.js stores them in IndexedDB, then the queue hears scanned or scanFailed.

import { inferTemplate, checkTemplate, expandPages, pickPages, pageUrl } from './lib/template.js';
import { scanPage, scanLinks } from './lib/page_scan.js';
import { openLinkDb } from './lib/link_db.js';
import { extractLinks } from './lib/html_links.js';
import { parseUrlList, listSite, tooManyMessage } from './lib/url_list.js';
import { newHarvest, addPage } from './lib/harvest.js';
import { makeStore, KEYS } from './lib/store.js';
import { withSite, siteFor, toRecord, addToHistory, clearSite } from './lib/log.js';
import { newRun, step, nextWake, checkSettings, helloResult, DEFAULT_SETTINGS } from './lib/queue.js';
import { makeRunId, makeMessage, isOurs, validate, refuse, VERSIONS } from './lib/protocol.js';

const store = makeStore(chrome.storage.local);
const SHORT_WAIT_MS = 25_000; // a worker lives ~30 s after its last event: shorter waits use setTimeout
const HELLO_WAIT_MS = 5000;
const RECEIVER_ID = /^[a-p]{32}$/;
const DETECT_LOAD_MS = 60_000; // Detect from an address: how long the page may take to load
const SCAN_MODES = ['tab', 'fetch'];
const MAX_HTML_BYTES = 5 * 1024 * 1024; // Background: the part of a page that is read (spec contract 2)
const HTML_TYPES = ['text/html', 'application/xhtml+xml'];

// The link log, opened on first use (a worker that never scans never opens it).
let linkDbOpening = null;
const linkDb = () => (linkDbOpening ??= openLinkDb());

// --- the run ---

// One change at a time, in the order they came. exclusive() runs fn after every change queued before it.
let chain = Promise.resolve();
function exclusive(fn) {
  const result = chain.then(fn);
  chain = result.catch((err) => console.error('Pagination: a change failed', err));
  return result;
}
const apply = (event) => exclusive(() => applyNow(event));

async function applyNow(event) {
  const now = Date.now();
  let before = null;
  let result = null;
  const run = await store.update(KEYS.run, (current) => {
    if (!current) return current;
    before = current;
    result = step(current, event, now);
    return result.run;
  });
  if (!result) return undefined; // no run
  track(run);
  if (ended(run) && !ended(before)) {
    await store.update(KEYS.history, (history = []) => addToHistory(history, toRecord(run)));
  }
  if (run.kind === 'scan') await syncHarvest(before, run, now);
  for (const action of result.actions) carryOut(action, run);
  schedule(run);
  return result.reply;
}

const ended = (run) => run.state === 'finished' || run.state === 'stopped';

// The run's tabs, kept in memory so events for every other tab in the browser cost nothing. A tab Chrome just
// made for us is "pending" until the queue has heard of it.
let ourTabs = new Set();
const pendingTabs = new Set();
function track(run) {
  ourTabs = new Set(run?.pages.filter((p) => p.tabId !== null).map((p) => p.tabId) ?? []);
}
const isOurTab = (tabId) => ourTabs.has(tabId) || pendingTabs.has(tabId);
// What tabs.create says when there is no window to put a tab in (every window closed, Chrome quitting).
const NO_WINDOW = /no current window|no window/i;

function carryOut(action, run) {
  if (action.type === 'openTab') {
    chrome.tabs.create({ url: action.url, active: false }).then(async (tab) => {
      pendingTabs.add(tab.id);
      chrome.tabs.update(tab.id, { muted: true }).catch(() => {});
      await apply({ type: 'tabCreated', pageId: action.pageId, tabId: tab.id });
      pendingTabs.delete(tab.id);
      // A fast page may have finished loading before the queue knew its tab: ask once.
      const now = await chrome.tabs.get(tab.id).catch(() => null);
      if (now?.status === 'complete') apply({ type: 'tabLoaded', tabId: tab.id, url: now.url });
    }, (err) => apply({ type: 'tabFailed', pageId: action.pageId, error: err.message, noWindow: NO_WINDOW.test(err.message) }));
  } else if (action.type === 'readLinks') {
    readLinks(action);
  } else if (action.type === 'closeTab') {
    chrome.tabs.remove(action.tabId).catch(() => {}); // already gone is fine
  } else if (action.type === 'send' && run.receiver) {
    const { type } = action.message;
    send(run.receiver.id, action.message, action.timeoutMs).then((outcome) => {
      // Only the replies to go and status change anything; cancel's reply is only for the record.
      if (type === 'go' || type === 'status') apply({ type: 'replied', pageId: action.pageId, to: type, ...outcome });
    });
  }
}

// --- Subpage Scan ---

const HARVEST_STATES = { running: 'scanning', paused: 'paused', finished: 'done', stopped: 'stopped' };
const failedPages = (run) => run.pages.filter((p) => p.state === 'failed').length;

// The harvest follows its scan run: its state, and how many pages failed. Written only when one of them changed.
async function syncHarvest(before, run, now) {
  if (before.state === run.state && failedPages(before) === failedPages(run)) return;
  try {
    await (await linkDb()).setHarvestState(run.harvestId, HARVEST_STATES[run.state], now, { pagesFailed: failedPages(run) });
  } catch (err) {
    console.error('Pagination: the link log could not be updated', err);
  }
}

// readLinks: get the page's links, then hand them to the harvest.
async function readLinks(action) {
  if (action.fetch) return fetchLinks(action);
  let read;
  try {
    const [injection] = await chrome.scripting.executeScript({ target: { tabId: action.tabId }, func: scanLinks });
    read = injection?.result;
    if (!Array.isArray(read?.links)) throw new Error('the page gave back no links');
  } catch (err) {
    return apply({ type: 'scanFailed', pageId: action.pageId, error: `couldn't read the page's links: ${err.message}` });
  }
  return harvestPage(action.pageId, read.url || action.url, read.links);
}

// Background: fetch the page with the user's cookies, check it is an HTML page, read its first 5 MB and pull the
// links out of the raw HTML, against the address the fetch ended at. Any failure fails the page with the reason.
async function fetchLinks({ pageId, url }) {
  const timeoutS = (await store.get(KEYS.run))?.settings?.loadTimeoutS ?? DEFAULT_SETTINGS.loadTimeoutS;
  let read;
  try {
    read = await fetchPage(url, timeoutS);
  } catch (err) {
    return apply({ type: 'scanFailed', pageId, error: err.message });
  }
  return harvestPage(pageId, read.url, read.links, { finalUrl: read.url });
}

async function fetchPage(url, timeoutS) {
  const failed = (err) => new Error(err?.name === 'TimeoutError'
    ? `no answer within ${timeoutS} s`
    : `couldn't fetch the page: ${err?.message ?? err}`);
  let response;
  try {
    response = await fetch(url, { credentials: 'include', redirect: 'follow', signal: AbortSignal.timeout(timeoutS * 1000) });
  } catch (err) {
    throw failed(err);
  }
  const type = response.headers.get('content-type') ?? '';
  const mime = type.split(';')[0].trim().toLowerCase();
  let problem = null;
  if (!response.ok) problem = `HTTP ${response.status}${response.statusText ? ` ${response.statusText}` : ''}`;
  else if (!HTML_TYPES.includes(mime)) problem = `not an HTML page (${mime || 'no Content-Type'})`;
  if (problem) {
    response.body?.cancel().catch(() => {});
    throw new Error(problem);
  }
  let html;
  try {
    html = await readStart(response, MAX_HTML_BYTES, type);
  } catch (err) {
    throw failed(err);
  }
  const finalUrl = response.url || url;
  return { url: finalUrl, links: extractLinks(html, finalUrl) };
}

// The first `max` bytes of a response, as text in the charset its Content-Type names (UTF-8 otherwise). The rest is
// never downloaded.
async function readStart(response, max, type) {
  const chunks = [];
  let size = 0;
  const reader = response.body?.getReader();
  if (reader) {
    while (size < max) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      size += value.byteLength;
    }
    reader.cancel().catch(() => {});
  }
  const bytes = new Uint8Array(Math.min(size, max));
  let at = 0;
  for (const chunk of chunks) {
    const part = chunk.subarray(0, bytes.length - at);
    bytes.set(part, at);
    at += part.length;
  }
  return new TextDecoder(charsetOf(type)).decode(bytes);
}

function charsetOf(type) {
  const label = /charset=["']?([^;"'\s]+)/i.exec(type)?.[1];
  try {
    return new TextDecoder(label).encoding;
  } catch {
    return 'utf-8'; // a charset TextDecoder doesn't know
  }
}

// The pagination addresses of a scan: every page of its template's range, ticked or not, so a 1-3 scan doesn't keep
// the pager's link to page 12. Worked out once per run.
let scanPagesOf = { runId: null, scan: null };
function scanPages(run) {
  if (scanPagesOf.runId !== run.runId) {
    const range = expandPages(run.range?.from, run.range?.to).pages ?? [];
    const pages = [...new Set([...run.pages.map((p) => p.url), ...range.map((n) => pageUrl(run.template, n))])];
    scanPagesOf = { runId: run.runId, scan: { pages } };
  }
  return scanPagesOf.scan;
}

// Filters a page's links into the harvest and stores them (one IndexedDB transaction), then tells the queue. Runs in
// the run's own order (exclusive), so two pages read at once never update the harvest from the same old state, and
// a page stopped or timed out meanwhile stores nothing.
function harvestPage(pageId, pageAddress, links, extra = {}) {
  return exclusive(async () => {
    const run = await store.get(KEYS.run);
    const page = run?.pages.find((p) => p.pageId === pageId);
    if (run?.kind !== 'scan' || page?.state !== 'reading') return undefined;
    let event;
    try {
      const db = await linkDb();
      const state = (await db.getScanState(run.harvestId)) ?? newHarvest();
      const result = addPage(state, { pageNumber: page.number, pageUrl: pageAddress, links }, scanPages(run));
      await db.applyPage(run.harvestId, { added: result.added, removed: result.removed, state: result.state, now: Date.now() });
      event = { type: 'scanned', pageId, found: links.length, added: result.added.length, removed: result.removed.length, ...extra };
    } catch (err) {
      event = { type: 'scanFailed', pageId, error: `the link log couldn't be written: ${err.message}` };
    }
    return applyNow(event);
  });
}

// For checking a scan before the links page exists (S6): in the service worker's console, dumpHarvest() shows the
// latest harvest, dumpHarvest('h-...') a given one.
globalThis.dumpHarvest = async (harvestId) => {
  const db = await linkDb();
  const harvest = harvestId ? await db.getHarvest(harvestId) : (await db.listHarvests())[0];
  if (!harvest) return 'no harvest';
  const byPage = {};
  for (const { page } of await db.pageGroups(harvest.harvestId)) {
    byPage[`Page ${page}`] = (await db.linksOfPage(harvest.harvestId, page, { limit: 10_000 })).map((l) => l.url);
  }
  return { harvest, byPage };
};

// For the size check (spec #7): in the service worker's console, await seedHarvest() adds a finished harvest of
// 50,000 made-up links on 100 pages (site seed.test, every 10th address has /post/ in it) and returns its ID. Clear
// it from the links page afterwards. seedHarvest(n, pages) for another size.
globalThis.seedHarvest = async (count = 50_000, pages = 100) => {
  const db = await linkDb();
  const now = Date.now();
  const harvestId = `h-seed-${now}`;
  const pageNumbers = Array.from({ length: pages }, (_, i) => i + 1);
  await db.createHarvest({ harvestId, site: 'seed.test', rootUrl: 'https://seed.test/page/1/',
    template: 'https://seed.test/page/{n}/', pages: pageNumbers, mode: 'fetch', startedAt: now });
  const perPage = Math.ceil(count / pages);
  let order = 0;
  for (const page of pageNumbers) {
    const added = [];
    for (let i = 0; i < perPage && order < count; i++, order++) {
      added.push({ url: `https://seed.test/${order % 10 === 0 ? 'post' : 'tag'}/${order}/`, firstPage: page, order });
    }
    await db.applyPage(harvestId, { added, removed: [], state: newHarvest(), now });
  }
  await db.setHarvestState(harvestId, 'done', now);
  return harvestId;
};

// Sends one message to another extension, racing its own clock: a listener that never answers keeps the promise
// pending for minutes (C1 check 2c). Resolves with { reply } (undefined included: C1 check 2b) or { failed }.
function send(extensionId, message, timeoutMs) {
  let timer;
  const clock = new Promise((resolve) => {
    timer = setTimeout(() => resolve({ failed: `no answer within ${timeoutMs / 1000} s` }), timeoutMs);
  });
  const sent = chrome.runtime.sendMessage(extensionId, message)
    .then((reply) => ({ reply }), (err) => ({ failed: err.message }));
  return Promise.race([sent, clock]).finally(() => clearTimeout(timer));
}

// The next wake-up: setTimeout when it is soon, an alarm when it is far (a stopped worker loses its timers), and
// a 1-minute heartbeat alarm while the run is running, in case a wake-up is ever lost.
let wakeTimer = null;
function schedule(run) {
  clearTimeout(wakeTimer);
  wakeTimer = null;
  const at = nextWake(run);
  if (at === null) {
    chrome.alarms.clear('wake');
  } else if (at - Date.now() < SHORT_WAIT_MS) {
    wakeTimer = setTimeout(() => apply({ type: 'tick' }), Math.max(at - Date.now(), 0));
  } else {
    chrome.alarms.create('wake', { when: at });
  }
  if (run.state !== 'running') {
    chrome.alarms.clear('heartbeat');
  } else {
    // Created once: creating it again on every change would keep pushing its first beat away.
    chrome.alarms.get('heartbeat').then((alarm) => alarm || chrome.alarms.create('heartbeat', { periodInMinutes: 1 }));
  }
}

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === 'wake' || alarm.name === 'heartbeat') apply({ type: 'tick' });
});

// --- Chrome events for the run's tabs ---

const ready = store.get(KEYS.run).then((run) => {
  track(run);
  return run;
});
const whenOurs = (tabId, event) => ready.then(() => {
  if (isOurTab(tabId)) apply(event);
});

chrome.tabs.onUpdated.addListener((tabId, info, tab) => {
  if (info.status === 'complete') whenOurs(tabId, { type: 'tabLoaded', tabId, url: tab?.url });
});

chrome.webNavigation.onErrorOccurred.addListener(({ tabId, frameId, error }) => {
  // Only the page itself, not its frames. ERR_ABORTED means a navigation was replaced by another one (a redirect,
  // a script): the page may still load, and the load timeout catches it if it doesn't.
  if (frameId === 0 && error !== 'net::ERR_ABORTED') whenOurs(tabId, { type: 'navError', tabId, error });
});

// isWindowClosing: the tab went with its window (the user closed the window, or Chrome is quitting), not alone.
chrome.tabs.onRemoved.addListener((tabId, info) => {
  whenOurs(tabId, { type: 'tabRemoved', tabId, windowClosing: info?.isWindowClosing === true });
});

// A new worker: Chrome stopped the last one, or Chrome itself (or this extension) restarted. storage.session is
// emptied when Chrome closes and when the extension reloads, so a missing marker means every page tab is gone
// (the run pauses, its open pages go back to the front). Otherwise, check the run's tabs are still there, and fetch
// again the Background pages the old worker was reading (their fetches died with it). This is the first change on
// the chain, so no event (a heartbeat tick, say) can time those pages out before they are fetched again.
exclusive(async () => {
  const run = await ready;
  const { alive } = await chrome.storage.session.get('alive');
  await chrome.storage.session.set({ alive: true });
  if (!run || ended(run)) return;
  if (!alive) {
    await applyNow({ type: 'chromeStarted' });
    return;
  }
  for (const page of run.pages.filter((p) => p.tabId !== null)) {
    const tab = await chrome.tabs.get(page.tabId).catch(() => null);
    if (!tab) await applyNow({ type: 'tabRemoved', tabId: page.tabId });
  }
  const reading = run.pages.filter((p) => p.state === 'reading' && p.tabId === null).map((p) => p.pageId);
  await applyNow(reading.length ? { type: 'refetch', pageIds: reading } : { type: 'tick' });
});

// --- messages from the receiver ---

// progress and done. Only from the receiver this run said hello to (or, with no run, the one in the connection
// settings), only valid hubdl-pages messages, and only about a page that is open in this run (the queue decides).
chrome.runtime.onMessageExternal.addListener((message, sender, sendResponse) => {
  if (!isOurs(message)) return; // not ours: no answer at all
  fromReceiver(message, sender).then(sendResponse, (err) => sendResponse(refuse('bad_message', err.message)));
  return true;
});

async function fromReceiver(message, sender) {
  const run = await store.get(KEYS.run);
  const expected = run?.receiver?.id ?? (await store.get(KEYS.connection))?.receiverId;
  if (!expected || sender.id !== expected) return refuse('not_allowed', `${sender.id} isn't this controller's receiver`);
  const check = validate(message);
  if (!check.ok) return check;
  if (message.type !== 'progress' && message.type !== 'done') {
    return refuse('unknown_type', `the controller doesn't take ${message.type}`);
  }
  return (await apply({ type: 'message', message })) ?? refuse('unknown_page', 'no run');
}

// hello to a receiver: { receiver: { v, name, version, id } | null, receiverNote }.
async function hello(receiverId) {
  if (!receiverId) return { receiver: null, receiverNote: 'no receiver ID set (run page, Connection)' };
  const message = makeMessage('hello', {
    versions: VERSIONS, controller: { name: 'Pagination Controller', version: chrome.runtime.getManifest().version },
  });
  const result = helloResult(await send(receiverId, message, HELLO_WAIT_MS));
  return result.receiver ? { ...result, receiver: { ...result.receiver, id: receiverId } } : result;
}

// --- requests from our own pages ---

const REQUESTS = {
  // Proposes a template for the tab's site: the saved one first (source 'saved'), unless `again`; otherwise a scan
  // of the page. activeTab lets the popup's click scan the current tab without any host permission.
  async detect({ tabId, again = false }) {
    const tab = await chrome.tabs.get(tabId);
    const url = webUrl(tab.url);
    if (!url) return { error: 'Detect works on web pages (http:// or https://).' };
    const host = url.host;
    const saved = siteFor(await store.get(KEYS.sites), host);
    if (saved && !again) return { host, ...saved, source: 'saved' };
    const [injection] = await chrome.scripting.executeScript({ target: { tabId }, func: scanPage });
    const found = { host, ...inferTemplate(injection?.result) };
    if (saved) found.saved = true;
    return found;
  },

  // Saves a confirmed template for a site, with its page range, selection and skip.
  async saveSite({ host, entry }) {
    const problem = siteProblem(host, entry);
    if (problem) return { error: problem };
    const { template, base, step: by, page1Url, from, to, selection = '', skip = '' } = entry;
    await store.update(KEYS.sites, (sites = {}) =>
      withSite(sites, host, { template, base, step: by, page1Url, from, to, selection, skip }, Date.now()));
    return { ok: true };
  },

  // Detect from a typed address (spec contract 1). The run page asks Chrome for the site's permission first, since
  // that needs the user's click; this opens the address in a background tab, scans it once it has loaded, and
  // closes it.
  async detectAddress({ url }) {
    const address = webUrl(url);
    if (!address) return { error: 'Type a web address (http:// or https://).' };
    const tab = await chrome.tabs.create({ url: address.href, active: false });
    chrome.tabs.update(tab.id, { muted: true }).catch(() => {});
    try {
      if (!(await loaded(tab.id, DETECT_LOAD_MS))) return { error: `The page didn't load within ${DETECT_LOAD_MS / 1000} s.` };
      const [injection] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: scanPage });
      const host = webUrl(injection?.result?.url)?.host ?? address.host; // after any redirect
      const found = { host, ...inferTemplate(injection?.result) };
      if (siteFor(await store.get(KEYS.sites), host)) found.saved = true;
      return found;
    } finally {
      chrome.tabs.remove(tab.id).catch(() => {});
    }
  },

  // Starts a run over a template's pages: from..to, or only the ones in `selection` ("5-20, 31"; empty: all of
  // them), without the ones in `skip` (the same form). One run at a time. All of it is saved for the site.
  startRun({ entry, from, to, selection = '', skip = '', settings }) {
    return exclusive(async () => {
      const ready = await prepare({ entry, from, to, selection, skip, settings });
      if (ready.error) return ready;
      const { host, site, runSettings, picked } = ready;
      // hello once, at the start: a receiver for the whole run, or none and why (protocol doc, Without a receiver)
      const { receiver, receiverNote } = runSettings.useReceiver
        ? await hello((await store.get(KEYS.connection))?.receiverId)
        : { receiver: null, receiverNote: '' };
      const run = newRun({
        runId: makeRunId(), site: host, template: site, settings: runSettings,
        pages: picked.pages.map((number) => ({ number, url: pageUrl(site, number) })),
        receiver, receiverNote,
      }, Date.now());
      await store.update(KEYS.run, () => run);
      await store.update(KEYS.history, (history = []) => addToHistory(history, toRecord(run)));
      await store.update(KEYS.settings, () => runSettings); // the user's defaults for the next run
      await store.update(KEYS.sites, (sites = {}) =>
        withSite(sites, host, { ...site, from, to, selection: selection.trim(), skip: skip.trim() }, Date.now()));
      await applyNow({ type: 'tick' }); // opens the first page
      return { ok: true, runId: run.runId };
    });
  },

  // Starts a Subpage Scan over a template's pages (spec contract 1): a run of kind 'scan' and a new harvest in the
  // link log. mode: 'tab' (Real tab) or 'fetch' (Background). The run page asks for the site's permission first.
  startScan({ entry, from, to, selection = '', skip = '', settings, mode = 'tab' }) {
    return exclusive(async () => {
      if (!SCAN_MODES.includes(mode)) return { error: `unknown scan mode ${mode}` };
      const ready = await prepare({ entry, from, to, selection, skip, settings });
      if (ready.error) return ready;
      const { host, site, runSettings, picked } = ready;
      const now = Date.now();
      const runId = makeRunId();
      const run = {
        ...newRun({
          runId, site: host, template: site, settings: runSettings, kind: 'scan', scanMode: mode,
          pages: picked.pages.map((number) => ({ number, url: pageUrl(site, number) })),
        }, now),
        harvestId: `h-${runId}`, range: { from, to },
      };
      await (await linkDb()).createHarvest({
        harvestId: run.harvestId, site: host, rootUrl: run.pages[0]?.url ?? '', template: site.template,
        pages: picked.pages, mode, startedAt: now,
      });
      await store.update(KEYS.run, () => run);
      await store.update(KEYS.history, (history = []) => addToHistory(history, toRecord(run)));
      await store.update(KEYS.settings, () => ({ ...runSettings, scanMode: mode }));
      await store.update(KEYS.sites, (sites = {}) =>
        withSite(sites, host, { ...site, from, to, selection: selection.trim(), skip: skip.trim() }, now));
      await applyNow({ type: 'tick' });
      return { ok: true, runId, harvestId: run.harvestId };
    });
  },

  // The links page's Delete selected (spec contract 5). In the run's own order, so it can't land between a scanned
  // page's read of the scan state and its write: while the harvest is scanning the addresses also go into its
  // deleted set, and later pages don't bring them back (assumption 6).
  deleteLinks({ harvestId, urls }) {
    if (typeof harvestId !== 'string' || !harvestId) return Promise.resolve({ error: 'Which harvest?' });
    if (!Array.isArray(urls) || !urls.every((url) => typeof url === 'string')) {
      return Promise.resolve({ error: 'Delete takes a list of addresses.' });
    }
    return exclusive(async () => {
      const db = await linkDb();
      if (!(await db.getHarvest(harvestId))) return { error: `no harvest ${harvestId}` };
      return { ok: true, deleted: await db.deleteLinks(harvestId, urls) };
    });
  },

  // The links page's Clear harvest: the harvest and every link in it. Not while its scan is still going.
  clearHarvest({ harvestId }) {
    if (typeof harvestId !== 'string' || !harvestId) return Promise.resolve({ error: 'Which harvest?' });
    return exclusive(async () => {
      const run = await store.get(KEYS.run);
      if (run?.harvestId === harvestId && !ended(run)) {
        return { error: 'This harvest\'s scan is still going: stop it first (run page, Stop).' };
      }
      await (await linkDb()).clearHarvest(harvestId);
      return { ok: true };
    });
  },

  // The links page's Start (spec contract 5): a v0.1 run over the selected links of a harvest, in log order (page,
  // then found order), each with the page it was found on (sourcePage). Only addresses still in the harvest are
  // opened, so a link deleted meanwhile, or one never in it, isn't. The run uses the user's saved run settings (the
  // run page's, saved by their last Start or Scan) and the receiver, as a page run does. The harvest is unchanged.
  startLinkRun({ harvestId, urls }) {
    if (typeof harvestId !== 'string' || !harvestId) return Promise.resolve({ error: 'Which harvest?' });
    if (!Array.isArray(urls) || !urls.every((url) => typeof url === 'string')) {
      return Promise.resolve({ error: 'Start takes a list of addresses.' });
    }
    return exclusive(async () => {
      const current = await store.get(KEYS.run);
      if (current && !ended(current)) return { error: 'A run is already active: stop it first.' };
      const db = await linkDb();
      const harvest = await db.getHarvest(harvestId);
      if (!harvest) return { error: `no harvest ${harvestId}` };
      const wanted = new Set(urls);
      const pages = [];
      for (const { page, urls: found } of await db.linksByPage(harvestId)) {
        for (const url of found) if (wanted.has(url)) pages.push({ number: pages.length + 1, url, sourcePage: page });
      }
      if (!pages.length) return { error: 'None of the selected links is in this harvest any more.' };
      const { scanMode, ...saved } = (await store.get(KEYS.settings)) ?? {};
      const runSettings = { ...DEFAULT_SETTINGS, ...saved };
      const bad = checkSettings(runSettings);
      if (bad) return { error: `The run settings: ${bad}. Fix them on the run page.` };
      const { receiver, receiverNote } = runSettings.useReceiver
        ? await hello((await store.get(KEYS.connection))?.receiverId)
        : { receiver: null, receiverNote: '' };
      const runId = makeRunId();
      const run = {
        ...newRun({ runId, site: harvest.site, settings: runSettings, kind: 'links', pages, receiver, receiverNote }, Date.now()),
        harvestId,
      };
      await store.update(KEYS.run, () => run);
      await store.update(KEYS.history, (history = []) => addToHistory(history, toRecord(run)));
      await applyNow({ type: 'tick' }); // opens the first link
      return { ok: true, runId, count: pages.length };
    });
  },

  // The run page's Open a list (docs/spec/url_list.md, contract 3): a v0.1 run of kind 'list' over the addresses
  // pasted in the box, in list order. The text is read again here (the page's count is only a preview), so a
  // skipped line never opens. Each page keeps its line and its own site, which its go names. The settings are the
  // run page's, and become the user's defaults, as Start and Scan do.
  startListRun({ text, settings }) {
    if (typeof text !== 'string') return Promise.resolve({ error: 'Paste a list of addresses, one per line.' });
    return exclusive(async () => {
      const current = await store.get(KEYS.run);
      if (current && !ended(current)) return { error: 'A run is already active: stop it first.' };
      const list = parseUrlList(text);
      if (!list.urls.length) return { error: 'The list has no web address (http:// or https://).' };
      if (list.tooMany) return { error: tooManyMessage(list.urls.length) };
      const { scanMode, ...rest } = settings ?? {};
      const runSettings = { ...DEFAULT_SETTINGS, ...rest };
      const bad = checkSettings(runSettings);
      if (bad) return { error: bad };
      const { receiver, receiverNote } = runSettings.useReceiver
        ? await hello((await store.get(KEYS.connection))?.receiverId)
        : { receiver: null, receiverNote: '' };
      const pages = list.urls.map(({ line, url }, i) => ({ number: i + 1, url, sourceLine: line, site: new URL(url).host }));
      const runId = makeRunId();
      const run = newRun({
        runId, site: listSite(list.urls), settings: runSettings, kind: 'list', pages, receiver, receiverNote,
      }, Date.now());
      await store.update(KEYS.run, () => run);
      await store.update(KEYS.history, (history = []) => addToHistory(history, toRecord(run)));
      // the user's defaults for the next run; a Subpage Scan mode chosen earlier stays
      await store.update(KEYS.settings, (old = {}) => ({ ...runSettings, ...(old.scanMode ? { scanMode: old.scanMode } : {}) }));
      await applyNow({ type: 'tick' }); // opens the first address
      return { ok: true, runId, count: pages.length, skipped: list.skipped.length };
    });
  },

  // The receiver's extension ID (HubDownload's, or the fake receiver's). Empty clears it.
  async setConnection({ receiverId = '' }) {
    if (receiverId && !RECEIVER_ID.test(receiverId)) return { error: 'An extension ID is 32 letters from a to p.' };
    await store.update(KEYS.connection, (connection = {}) => ({ ...connection, receiverId }));
    return { ok: true };
  },

  // Says hello to the saved receiver, to show the user what it answers.
  async testConnection() {
    return hello((await store.get(KEYS.connection))?.receiverId);
  },

  // Clears a site's runs from the log. A run of that site still going stays; a finished one shown on the run page
  // goes too.
  clearSite({ site }) {
    return exclusive(async () => {
      const run = await store.get(KEYS.run);
      const keep = run && !ended(run) && run.site === site ? run.runId : null;
      await store.update(KEYS.history, (history = []) => clearSite(history, site, keep));
      if (run && ended(run) && run.site === site) await store.update(KEYS.run, () => undefined);
      return { ok: true, kept: Boolean(keep) };
    });
  },

  // Pause, Resume and Stop.
  async control({ action }) {
    if (!['pause', 'resume', 'stop'].includes(action)) return { error: `unknown control ${action}` };
    await apply({ type: action });
    return { ok: true };
  },
};

chrome.runtime.onMessage.addListener((request, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id) return; // only our own pages
  const handle = REQUESTS[request?.type];
  if (!handle) return;
  handle(request).then(sendResponse, (err) => sendResponse({ error: err.message }));
  return true; // the answer comes after an await
});

// Resolves true once the tab has loaded a web page, false if it hasn't after `ms` (or the tab went away).
function loaded(tabId, ms) {
  return new Promise((resolve) => {
    const finish = (value) => {
      clearTimeout(timer);
      chrome.tabs.onUpdated.removeListener(onUpdated);
      chrome.tabs.onRemoved.removeListener(onRemoved);
      resolve(value);
    };
    const onUpdated = (id, info, tab) => {
      if (id === tabId && info.status === 'complete' && webUrl(tab?.url)) finish(true);
    };
    const onRemoved = (id) => {
      if (id === tabId) finish(false);
    };
    const timer = setTimeout(() => finish(false), ms);
    chrome.tabs.onUpdated.addListener(onUpdated);
    chrome.tabs.onRemoved.addListener(onRemoved);
    chrome.tabs.get(tabId).then((tab) => { if (tab.status === 'complete' && webUrl(tab.url)) finish(true); }, () => finish(false));
  });
}

// What startRun and startScan both check: no other run active, the template and range, the settings, the pages.
async function prepare({ entry, from, to, selection, skip, settings }) {
  const current = await store.get(KEYS.run);
  if (current && !ended(current)) return { error: 'A run is already active: stop it first.' };
  const host = webUrl(entry?.template?.replace('{n}', '1') ?? '')?.host ?? '';
  const problem = siteProblem(host, { ...entry, from, to });
  if (problem) return { error: problem };
  const { scanMode, ...rest } = settings ?? {}; // the saved defaults carry scanMode; a run's settings don't
  const runSettings = { ...DEFAULT_SETTINGS, ...rest };
  const bad = checkSettings(runSettings);
  if (bad) return { error: bad };
  const picked = pickPages({ from, to, only: selection, skip });
  if (picked.error) return { error: `${picked.field === 'skip' ? 'Skip' : 'Only'}: ${picked.error}` }; // the run page's names
  const { template, base, step: by, page1Url } = entry;
  return { host, site: { template, base, step: by, page1Url }, runSettings, picked };
}

function siteProblem(host, entry) {
  if (typeof host !== 'string' || !host) return 'Which site? Detect on one of its pages first.';
  const { template, base, step: by, page1Url, from, to } = entry ?? {};
  const problem = checkTemplate(template) ?? expandPages(from, to).error;
  if (problem) return problem;
  if (!Number.isInteger(base) || base < 0) return 'The base must be a whole number, 0 or more.';
  if (!Number.isInteger(by) || by < 1) return 'The step must be a whole number, 1 or more.';
  if (page1Url && !webUrl(page1Url)) return 'The first page URL must start with http:// or https://, or stay empty.';
}

function webUrl(value) {
  try {
    const url = new URL(value);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url : null;
  } catch {
    return null;
  }
}
