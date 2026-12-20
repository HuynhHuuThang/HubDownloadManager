// SPDX-License-Identifier: GPL-3.0-or-later
// The run queue (spec contract 3), as a pure state machine.
//
//   step(run, event, now) → { run, actions, reply? }
//
// Every way a run can change goes through step: a Chrome event (a tab opened, loaded, failed, was closed), the
// user's controls, a timer firing ('tick'), the reply to a message we sent ('replied'), or a message the receiver
// sent us ('message', which also gets the reply to send back). It returns a new run (the old one is never changed)
// and the actions background.js must carry out, in order: open a tab, close a tab, send a message. The run is
// plain JSON, stored after every step, and every deadline in it is a time, so a service worker Chrome stopped
// loses nothing: the next wake-up ticks, and whatever is due then happens, once. nextWake(run) says when that is.
//
// Without a receiver, each page opens, loads, stays open for the dwell time and closes. With one, a loaded page
// gets `go`, and the receiver says when it is `done` (docs/design/controller_protocol.md, "Timing").

import { makeMessage, ok, refuse, readReply } from './protocol.js';

const GO_WAIT_MS = 10_000;    // the reply to go
const CANCEL_WAIT_MS = 5000;  // the reply to cancel (nothing depends on it)

export const DEFAULT_SETTINGS = Object.freeze({
  delayMs: 1000, tabsAtOnce: 1, loadTimeoutS: 60, useReceiver: true, dwellMs: 3000,
  idleTimeoutS: 30, statusEveryS: 10, statusTries: 3, pageTimeoutMin: 20, pauseAfterFails: 3,
});

// The lowest and highest value of each number setting (the pages show them in the (i) tips).
export const RANGES = {
  delayMs: [0, 3_600_000], tabsAtOnce: [1, 10], loadTimeoutS: [5, 600], dwellMs: [0, 600_000],
  idleTimeoutS: [10, 3600], statusEveryS: [2, 600], statusTries: [1, 20], pageTimeoutMin: [1, 1440],
  pauseAfterFails: [0, 100],
};

// The page holds a slot: it has (or is getting) a tab, or, in a Background scan, it is being fetched ('reading').
const OPEN = ['opening', 'loading', 'loaded', 'waiting', 'reading'];
const RUNNABLE = ['interrupted', 'queued'];                 // waiting for a tab; interrupted ones go first
const SKIPS = ['timed out', 'declined', 'lost', 'failed'];  // count toward pauseAfterFails

// What is wrong with the settings, or undefined. Names the setting, so the run page can point at it.
export function checkSettings(settings) {
  for (const [name, [min, max]] of Object.entries(RANGES)) {
    const value = settings?.[name];
    if (!Number.isInteger(value) || value < min || value > max) {
      return `${name} must be a whole number from ${min.toLocaleString('en')} to ${max.toLocaleString('en')}`;
    }
  }
  if (typeof settings.useReceiver !== 'boolean') return 'useReceiver must be on or off';
}

// What the reply to hello means for a run: { receiver, receiverNote }. outcome is { reply } (whatever the send
// resolved with, undefined included) or { failed } (why the send rejected or its clock ran out).
export function helloResult(outcome) {
  const none = (receiverNote) => ({ receiver: null, receiverNote });
  if (outcome?.failed !== undefined) {
    return none(`HubDownload isn't installed, is disabled, or isn't listening (${outcome.failed})`);
  }
  const read = readReply('hello', outcome?.reply);
  if (read.kind === 'ok') return { receiver: { v: read.v, ...read.receiver }, receiverNote: '' };
  if (read.kind === 'error' && read.code === 'unsupported_version') {
    return none(`no protocol version in common${read.message ? ` (${read.message})` : ''}`);
  }
  if (read.kind === 'error') return none(`the receiver refused: ${read.code}${read.message ? `: ${read.message}` : ''}`);
  return none(outcome?.reply === undefined
    ? "the receiver doesn't speak this protocol (no reply)"
    : "the receiver's reply to hello wasn't understood");
}

// A new run over pages [{ number, url }], in the order they will open. template is what made them
// ({ template, base, step, page1Url }), kept for the log. receiver is null without one, and
// receiverNote says why (helloResult); with useReceiver off there is never one.
//
// kind 'scan' (Subpage Scan spec, contracts 1–2): each page is read for links instead of getting go or a dwell.
// scanMode 'tab' reads it in its tab once loaded; 'fetch' (Background) asks background.js to fetch it, with no tab.
// Either way the action is readLinks, and background.js answers with a scanned or scanFailed event. A scan sends
// the receiver nothing, so it never has one.
// Where a page came from, kept when given: a link run's sourcePage (the pagination page the link was found on); a
// list run's sourceLine (its line in the pasted list) and site (its own host, which its go names).
export const PAGE_ORIGIN = ['sourcePage', 'sourceLine', 'site'];
const pick = (from, keys) => Object.fromEntries(keys.filter((k) => from[k] !== undefined).map((k) => [k, from[k]]));

export function newRun({
  runId, site, pages, settings, template = null, receiver = null, receiverNote = '', kind = 'pages', scanMode = 'tab',
}, now) {
  const scan = kind === 'scan';
  const useReceiver = settings.useReceiver !== false && !scan;
  return {
    runId, site, template, kind, ...(scan ? { scanMode } : {}),
    state: 'running', note: '', settings: { ...settings },
    receiver: useReceiver ? receiver : null,
    receiverNote: scan ? 'a scan sends nothing to the receiver'
      : useReceiver ? receiverNote : 'the receiver is turned off for this run',
    startedAt: now, endedAt: null,
    lastOpenOrCloseAt: null, // the delay counts from the most recent page tab opening or closing
    skipStreak: 0,
    pages: pages.map((p, i) => ({
      pageId: `p${i + 1}`, index: i + 1, number: p.number, url: p.url,
      ...pick(p, PAGE_ORIGIN),
      state: 'queued', tabId: null, finalUrl: null, outcome: null, message: null, deadline: null,
      times: { opened: null, loaded: null, sent: null, ended: null },
      wait: null, // while waiting for done: { lastLifeAt, asked, nextAskAt }
    })),
  };
}

export function step(run, event, now) {
  const ended = run.state === 'finished' || run.state === 'stopped';
  if (ended && event?.type !== 'tabCreated') {
    return event?.type === 'message' ? { run, actions: [], reply: unknownPage(event.message) } : { run, actions: [] };
  }
  const next = structuredClone(run);
  const actions = [];
  const reply = HANDLERS[event?.type]?.(next, event, now, actions);
  advance(next, now, actions);
  return event?.type === 'message' ? { run: next, actions, reply } : { run: next, actions };
}

// When the run next needs a tick (a time, possibly already past), or null when only an event can move it.
export function nextWake(run) {
  if (run.state === 'finished' || run.state === 'stopped') return null;
  const times = run.pages.filter((p) => OPEN.includes(p.state) && p.deadline !== null).map((p) => p.deadline);
  if (run.state === 'running' && nextToOpen(run)) {
    const at = openAllowedAt(run);
    if (at !== Infinity) times.push(Math.max(at, run.startedAt));
  }
  return times.length ? Math.min(...times) : null;
}

const HANDLERS = {
  tick() {},

  // The tab background.js opened for a page. A tab for a page that no longer wants one (stopped meanwhile) closes.
  tabCreated(run, { pageId, tabId }, now, actions) {
    const page = run.pages.find((p) => p.pageId === pageId);
    if (page?.state !== 'opening') {
      actions.push({ type: 'closeTab', tabId });
      return;
    }
    page.tabId = tabId;
    page.state = 'loading';
  },

  // Chrome couldn't make the tab. With no window to put it in (every window closed, Chrome may be quitting), the
  // page isn't at fault: it waits at the front and the run pauses.
  tabFailed(run, { pageId, error, noWindow }, now, actions) {
    const page = run.pages.find((p) => p.pageId === pageId);
    if (page?.state !== 'opening') return;
    if (noWindow) return interrupt(run, page, 'No Chrome window was open to put the next page in');
    finish(run, page, 'failed', now, actions, { message: `Chrome couldn't open a tab: ${error}` });
  },

  // status 'complete' for a page tab. Chrome reports about:blank first for a new tab: only a web address counts.
  // With a receiver the page now gets go; without one, the dwell time starts.
  tabLoaded(run, { tabId, url }, now, actions) {
    const page = pageWithTab(run, tabId);
    if (page?.state !== 'loading' || !/^https?:/.test(url ?? '')) return;
    page.state = 'loaded';
    page.times.loaded = now;
    if (url !== page.url) page.finalUrl = url; // redirected
    if (run.kind === 'scan') return startReading(run, page, now, actions, { tabId, url: page.url });
    if (!run.receiver) {
      page.deadline = now + run.settings.dwellMs;
      return;
    }
    page.times.sent = now;
    page.deadline = now + GO_WAIT_MS; // in case the reply never reaches us (a worker stopped mid-send)
    actions.push(send(page, 'go', GO_WAIT_MS, {
      runId: run.runId, pageId: page.pageId, tabId, url: page.url, site: page.site ?? run.site, // a list run: each page's own
      page: { index: page.index, total: run.pages.length },
    }));
  },

  // What became of a message we sent: { pageId, to, reply } or { pageId, to, failed } (rejected, or no reply in
  // time). Only go and status replies matter, and only while the page is still at that point.
  replied(run, { pageId, to, reply, failed }, now, actions) {
    const page = run.pages.find((p) => p.pageId === pageId);
    if (!page || !run.receiver) return;
    if (to === 'go' && page.state === 'loaded') {
      if (failed !== undefined) return startWaiting(run, page, page.times.sent); // silence, counted from go
      const read = readReply('go', reply);
      if (read.kind === 'ok') return startWaiting(run, page, now); // accepted
      const message = read.kind === 'error' ? `${read.code}${read.message ? `: ${read.message}` : ''}` : 'no protocol reply';
      return finish(run, page, 'declined', now, actions, { message });
    }
    if (to === 'status' && page.state === 'waiting' && failed === undefined) {
      const read = readReply('status', reply);
      if (read.kind !== 'ok') return; // undefined or a refusal: not an answer, the asks go on
      if (read.state === 'working') return signOfLife(run, page, now);
      if (read.state === 'done') {
        return finish(run, page, 'done', now, actions, { outcome: read.outcome, message: read.message ?? page.message });
      }
      cancel(run, page, 'timeout', actions); // 'unknown': the receiver forgot it
      finish(run, page, 'lost', now, actions, { message: 'the receiver no longer knows this page' });
    }
  },

  // A message the receiver sent us (already checked by protocol.validate). Returns the reply to send back.
  message(run, { message: m }, now, actions) {
    const page = m.runId === run.runId && run.pages.find((p) => p.pageId === m.pageId);
    if (!run.receiver || !page || !['loaded', 'waiting'].includes(page.state)) return unknownPage(m);
    if (m.type === 'progress') {
      if (page.state === 'loaded') startWaiting(run, page, now); // progress before go's reply: it was accepted
      else signOfLife(run, page, now);
      if (m.message !== undefined) page.message = m.message;
      return ok();
    }
    if (m.type === 'done') {
      finish(run, page, 'done', now, actions, { outcome: m.outcome, message: m.message ?? page.message });
      return ok();
    }
    return refuse('unknown_type', `the controller doesn't take ${m.type}`);
  },

  // A scan page's links were read and stored (background.js did both before sending this). The counts are for the
  // log: found on the page, new in the harvest, and removed from it by the 3-page rule.
  // finalUrl: where a Background fetch ended up after redirects (a tab's is known from tabLoaded).
  scanned(run, { pageId, found = 0, added = 0, removed = 0, finalUrl }, now, actions) {
    const page = run.pages.find((p) => p.pageId === pageId);
    if (page?.state !== 'reading') return; // late (stopped or timed out meanwhile)
    if (finalUrl && finalUrl !== page.url) page.finalUrl = finalUrl;
    const message = `${found} links found, ${added} new, ${removed} removed as repeated`;
    finish(run, page, 'done', now, actions, { outcome: 'scanned', message });
  },

  // A scan page couldn't be read: the fetch failed (status, not HTML, network) or the script couldn't run.
  scanFailed(run, { pageId, error }, now, actions) {
    const page = run.pages.find((p) => p.pageId === pageId);
    if (page?.state === 'reading') finish(run, page, 'failed', now, actions, { message: String(error) });
  },

  // A new worker found Background pages still 'reading': their fetches died with the old worker (Chrome stopped
  // it), so they are fetched again, with a fresh timeout, rather than left to time out as failed.
  refetch(run, { pageIds = [] }, now, actions) {
    if (!isFetchScan(run)) return;
    for (const page of run.pages) {
      if (page.state === 'reading' && page.tabId === null && pageIds.includes(page.pageId)) {
        startReading(run, page, now, actions, { url: page.url, fetch: true });
      }
    }
  },

  // A main-frame navigation error (net::ERR_…) before the page loaded.
  navError(run, { tabId, error }, now, actions) {
    const page = pageWithTab(run, tabId);
    if (page && ['opening', 'loading'].includes(page.state)) finish(run, page, 'failed', now, actions, { message: String(error) });
  },

  // A page tab went away without us closing it: the user closed it, or a restarted worker found it gone. With
  // windowClosing, its whole window went (closing Chrome closes every window first): the page wasn't closed on
  // purpose, so it waits at the front and the run pauses, as after a Chrome restart.
  tabRemoved(run, { tabId, windowClosing = false }, now, actions) {
    const page = pageWithTab(run, tabId);
    if (!page) return;
    page.tabId = null; // already gone: nothing to close
    run.lastOpenOrCloseAt = now;
    cancel(run, page, 'tab-closed', actions);
    if (windowClosing) return interrupt(run, page, 'The window with the run\'s pages was closed');
    finish(run, page, 'closed by you', now, actions);
  },

  pause(run) {
    if (run.state === 'running') run.state = 'paused';
  },

  resume(run) {
    if (run.state !== 'paused') return;
    run.state = 'running';
    run.note = '';
    run.skipStreak = 0;
  },

  stop(run, event, now, actions) {
    for (const page of run.pages) {
      if (OPEN.includes(page.state)) {
        cancel(run, page, 'stopped', actions);
        finish(run, page, 'canceled', now, actions);
      } else if (RUNNABLE.includes(page.state)) {
        page.state = 'not run';
      }
    }
    run.state = 'stopped';
    run.endedAt = now;
  },

  // Chrome itself (or this extension) restarted: every page tab of the run is gone, or no longer ours. Tabs Chrome
  // restores are new tabs we don't own, so they are left alone.
  chromeStarted(run) {
    if (run.state !== 'running' && run.state !== 'paused') return;
    run.state = 'paused';
    run.note = 'Chrome was closed (or the extension restarted) during the run';
    for (const page of run.pages.filter((p) => OPEN.includes(p.state))) {
      Object.assign(page, { state: 'interrupted', tabId: null, deadline: null });
    }
  },
};

// A page that didn't get its chance through no fault of its own: back to the front, and the run pauses so nothing
// opens into a window that is going away. Resume opens it again first.
function interrupt(run, page, note) {
  Object.assign(page, { state: 'interrupted', tabId: null, deadline: null });
  if (run.state === 'running') {
    run.state = 'paused';
    run.note = note;
  }
}

// After every event: what is due, then at most one new page, then whether the run is over.
function advance(run, now, actions) {
  if (run.state === 'finished' || run.state === 'stopped') return;
  for (const page of run.pages) {
    if (OPEN.includes(page.state) && page.deadline !== null && page.deadline <= now) expire(run, page, now, actions);
  }
  const page = run.state === 'running' && nextToOpen(run);
  if (page && openAllowedAt(run) <= now) open(run, page, now, actions);
  if (!run.pages.some((p) => OPEN.includes(p.state) || RUNNABLE.includes(p.state))) {
    run.state = 'finished';
    run.endedAt = now;
  }
}

function expire(run, page, now, actions) {
  if (page.state === 'opening' || page.state === 'loading') {
    finish(run, page, 'failed', now, actions, { message: `did not load within ${run.settings.loadTimeoutS} s` });
  } else if (page.state === 'reading') {
    finish(run, page, 'failed', now, actions, { message: `links not read within ${run.settings.loadTimeoutS} s` });
  } else if (page.state === 'loaded' && !run.receiver) {
    finish(run, page, 'done', now, actions, { outcome: 'opened' }); // no receiver: the dwell time is over
  } else if (page.state === 'loaded') {
    startWaiting(run, page, page.times.sent); // go's reply never reached us: silence, counted from go
  } else if (page.state === 'waiting') {
    const { settings } = run;
    if (now >= page.times.sent + settings.pageTimeoutMin * 60_000) {
      cancel(run, page, 'timeout', actions);
      finish(run, page, 'timed out', now, actions, { message: `took longer than ${settings.pageTimeoutMin} min` });
    } else if (page.wait.asked < settings.statusTries) {
      askStatus(run, page, now, actions);
    } else {
      cancel(run, page, 'timeout', actions);
      finish(run, page, 'timed out', now, actions, { message: 'no answer from the receiver' });
    }
  }
}

// --- the receiver path ---

function startWaiting(run, page, lastLifeAt) {
  page.state = 'waiting';
  page.wait = { lastLifeAt, asked: 0, nextAskAt: null };
  setWaitDeadline(run, page);
}

// progress, or a status answer 'working': back to a full idle wait.
function signOfLife(run, page, now) {
  page.wait = { lastLifeAt: now, asked: 0, nextAskAt: null };
  setWaitDeadline(run, page);
}

// Idle: ask at lastLifeAt + idle, then every statusEvery; the page cap counts from go whatever happens.
function setWaitDeadline(run, page) {
  const { settings } = run;
  const cap = page.times.sent + settings.pageTimeoutMin * 60_000;
  const next = page.wait.asked === 0 ? page.wait.lastLifeAt + settings.idleTimeoutS * 1000 : page.wait.nextAskAt;
  page.deadline = Math.min(cap, next);
}

function askStatus(run, page, now, actions) {
  const every = run.settings.statusEveryS * 1000;
  page.wait.asked += 1;
  page.wait.nextAskAt = now + every;
  setWaitDeadline(run, page);
  // An answer to any ask counts until the page is declared timed out, statusEvery after the last ask.
  const untilTimedOut = (run.settings.statusTries - page.wait.asked + 1) * every;
  actions.push(send(page, 'status', untilTimedOut, { runId: run.runId, pageId: page.pageId }));
}

// Tells the receiver to stop working on a page that got go. With a receiver, a page is 'loaded' or 'waiting' only
// after its go went out; pages before that have nothing to cancel.
function cancel(run, page, reason, actions) {
  if (!run.receiver || !['loaded', 'waiting'].includes(page.state)) return;
  actions.push(send(page, 'cancel', CANCEL_WAIT_MS, { runId: run.runId, pageId: page.pageId, reason }));
}

function send(page, type, timeoutMs, fields) {
  return { type: 'send', pageId: page.pageId, message: makeMessage(type, fields), timeoutMs };
}

function unknownPage(m) {
  return refuse('unknown_page', `no open page ${m?.pageId} in run ${m?.runId}`);
}

function open(run, page, now, actions) {
  Object.assign(page, { state: 'opening', tabId: null, finalUrl: null, deadline: now + run.settings.loadTimeoutS * 1000 });
  page.times = { opened: now, loaded: null, sent: null, ended: null };
  run.lastOpenOrCloseAt = now;
  if (isFetchScan(run)) return startReading(run, page, now, actions, { url: page.url, fetch: true });
  actions.push({ type: 'openTab', pageId: page.pageId, url: page.url });
}

// A scan page is read for links: in its tab (Real tab, once loaded) or by a fetch (Background). The load timeout
// applies again to the read, so a stuck script or a slow server can't hold the slot for ever.
function startReading(run, page, now, actions, fields) {
  page.state = 'reading';
  page.deadline = now + run.settings.loadTimeoutS * 1000;
  actions.push({ type: 'readLinks', pageId: page.pageId, ...fields });
}

function isFetchScan(run) {
  return run.kind === 'scan' && run.scanMode === 'fetch';
}

// A page leaves the run: close its tab if it still has one, and count skips.
function finish(run, page, state, now, actions, fields = {}) {
  Object.assign(page, { state, deadline: null, ...fields });
  page.times.ended = now;
  if (page.tabId !== null) {
    actions.push({ type: 'closeTab', tabId: page.tabId });
    page.tabId = null;
    run.lastOpenOrCloseAt = now;
  } else if (isFetchScan(run)) {
    run.lastOpenOrCloseAt = now; // a fetch's end counts as a close: the delay is between requests
  }
  if (state === 'done') run.skipStreak = 0;
  if (!SKIPS.includes(state)) return;
  run.skipStreak += 1;
  const limit = run.settings.pauseAfterFails;
  if (limit > 0 && run.skipStreak >= limit && run.state === 'running') {
    run.state = 'paused';
    run.note = `${run.skipStreak} pages in a row were skipped (the last: ${state}${page.message ? `, ${page.message}` : ''})`;
  }
}

function nextToOpen(run) {
  return run.pages.find((p) => p.state === 'interrupted') ?? run.pages.find((p) => p.state === 'queued');
}

// When the next page may open: Infinity while every slot is taken.
function openAllowedAt(run) {
  if (run.pages.filter((p) => OPEN.includes(p.state)).length >= run.settings.tabsAtOnce) return Infinity;
  return run.lastOpenOrCloseAt === null ? -Infinity : run.lastOpenOrCloseAt + run.settings.delayMs;
}

function pageWithTab(run, tabId) {
  return run.pages.find((p) => p.tabId === tabId && OPEN.includes(p.state));
}
