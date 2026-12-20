// SPDX-License-Identifier: GPL-3.0-or-later
//
// Resolve in browser (spec contract 8), the extension's half. The engine hands over a link that isn't
// a media file; this opens it in a muted background tab, watches only that tab's requests, and answers
// with the media file the page plays.
//
// Three layers, so node --test can check each:
//   pick         what a tab has shown, as an answer (pure)
//   Watch        one tab's clock: when to call play(), when to ask for the user, when to answer (pure)
//   TabResolver  drives Watches with chrome.tabs / chrome.scripting, which come in as fakes in tests
//
// It never types or submits anything on the page. What it runs there is probeMedia, which reads the
// <video>/<audio> elements and may call play() on them, muted, and, only when the batch turned on
// posterClick (T18d), clickPoster: one click on a page-filling poster when the page has no media
// element at all, for player pages that make their <video> only when someone clicks.

import { addToTab, emptyTab, getHeader, streamCount } from './detect.js';

// play and needsYou were 10 s and 30 s in v1; T38 halved them (the user found the wait long): a page that plays by
// itself starts within a few seconds of loading, and a click-to-play player gets 10 s after play() to start.
export const TIMES = {
  play: 5_000, //       nothing seen this long after the page loaded: call play()
  needsYou: 15_000, //  nothing seen yet: bring the tab forward and ask for the user
  settle: 3_000, //     after the first find, wait this long for a bigger file before answering
  afterClick: 3_000, // after a poster click, wait this long for the player, then play() again
  giveUp: 600_000, //   10 minutes after opening: "timeout"
};

// What the engine may take from the media request (spec contract 8). Cookies come live (contract 2).
const KEEP = ['Referer', 'User-Agent'];
const AUDIO_EXTENSIONS = ['.mp3', '.m4a', '.ogg', '.oga', '.opus', '.flac', '.wav'];

function isAudio(item) {
  const type = (item.contentType || '').toLowerCase();
  if (type.startsWith('audio/')) return true;
  if (type.startsWith('video/')) return false;
  let path = '';
  try {
    path = new URL(item.url).pathname.toLowerCase();
  } catch {
    // classify only lets http(s) addresses through
  }
  return AUDIO_EXTENSIONS.some(ext => path.endsWith(ext));
}

// largest is the item with the biggest known size; the first one seen when sizes tie or are unknown.
function largest(items) {
  let best = null;
  for (const item of items) if (!best || (item.size ?? -1) > (best.size ?? -1)) best = item;
  return best;
}

// hostOf is an address's host, for the log: page addresses can carry tokens.
function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return '?';
  }
}

// mediaOf is the found file as the engine reads it: {url, contentType, size, headers}.
export function mediaOf(item) {
  const headers = {};
  for (const name of KEEP) {
    const value = getHeader(item.requestHeaders, name);
    if (value) headers[name] = value;
  }
  const media = { url: item.url, contentType: item.contentType || '', headers };
  if (item.size > 0 && item.kind !== 'playlist') media.size = item.size; // a playlist's own size says nothing of the video's
  return media;
}

// pick turns what a tab has shown (a detect.js tab) into an answer, or null when there is nothing
// yet: the largest video file, else the largest audio file; else the playlist the page played
// (HLS/DASH: "found", the engine downloads it as a stream, spec v2 contract 9); else "stream" for
// blob:/MSE with no playlist (segments with no playlist count as one). Segments are never picked.
export function pick(tab) {
  const files = tab.items.filter(i => i.kind === 'media');
  const best = largest(files.filter(i => !isAudio(i))) || largest(files.filter(isAudio));
  if (best) return { status: 'found', media: mediaOf(best) };
  const playlist = tab.items.find(i => i.kind === 'playlist'); // the first: a player fetches the master first
  if (playlist) return { status: 'found', media: mediaOf(playlist) };
  if (streamCount(tab) > 0) return { status: 'stream' };
  return null;
}

// isChallenge: the site answered with its bot check (Cloudflare's `Cf-Mitigated: challenge`).
export function isChallenge(responseHeaders) {
  return getHeader(responseHeaders, 'cf-mitigated').trim().toLowerCase() === 'challenge';
}

// probeMedia runs in each frame of the tab (chrome.scripting serializes it, so it uses nothing from
// outside). It lists the blob: sources of the page's media elements and, when asked, starts them,
// muted. Nothing else on the page is touched.
export function probeMedia(play) {
  const blobs = [];
  let elements = 0;
  for (const el of document.querySelectorAll('video, audio')) {
    elements++;
    const src = el.currentSrc || el.src || '';
    if (src.startsWith('blob:')) blobs.push(src);
    if (play) {
      el.muted = true;
      try {
        const started = el.play();
        if (started && typeof started.catch === 'function') started.catch(() => {});
      } catch {
        // a player that refuses: the user can press play
      }
    }
  }
  return { elements, blobs };
}

// clickPoster runs in the tab's top frame (serialized, like probeMedia). It clicks once in the middle
// of the page, and only on a poster: the element there has almost no text of its own, and it or one
// of its 4 nearest ancestors covers at least half the page. Never a link, a form or its fields, a
// frame, or editable text. It says what it did, for the service worker's console.
export function clickPoster() {
  const x = innerWidth / 2;
  const y = innerHeight / 2;
  const seen = { size: `${innerWidth}x${innerHeight}`, visibility: document.visibilityState };
  const target = document.elementFromPoint(x, y);
  if (!target) return { clicked: false, why: 'nothing in the middle of the page', ...seen };
  seen.target = target.tagName;
  if (target.closest('a[href], form, input, select, textarea, iframe, [contenteditable]:not([contenteditable="false"])')) {
    return { clicked: false, why: 'a link, a form, a frame or editable text', ...seen };
  }
  if ((target.textContent || '').trim().length > 100) return { clicked: false, why: 'text, not a poster', ...seen };
  let poster = null;
  let el = target;
  for (let level = 0; el && level <= 4; level++, el = el.parentElement) {
    if (el === document.body || el === document.documentElement) break;
    const r = el.getBoundingClientRect();
    const w = Math.min(r.right, innerWidth) - Math.max(r.left, 0);
    const h = Math.min(r.bottom, innerHeight) - Math.max(r.top, 0);
    if (w > 0 && h > 0 && w * h >= 0.5 * innerWidth * innerHeight) {
      poster = el;
      break;
    }
  }
  if (!poster) return { clicked: false, why: 'no page-filling poster', ...seen };
  const options = { bubbles: true, cancelable: true, composed: true, clientX: x, clientY: y, button: 0, view: window };
  const Pointer = typeof PointerEvent === 'function' ? PointerEvent : MouseEvent;
  for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click']) {
    target.dispatchEvent(new (type.startsWith('pointer') ? Pointer : MouseEvent)(type, options));
  }
  return { clicked: true, ...seen };
}

// Watch is one resolve's state. Events go in (loaded, saw, challenged, probed); step(now) says what
// to do now, and sets `next` to when step should run again (null when it is done).
//
// The clock: `play` and `needsYou` count from the page's load (from the tab's opening while it is
// still loading); `giveUp` from the opening. The first find starts `settle`; what the tab has shown
// by then is the answer. A bot check asks for the user at once. Finding goes on while it waits.
//
// With `click` (the batch's posterClick), a probe that finds no media element in any frame, with
// nothing seen and no bot check, leads to one poster click; `afterClick` later, play() runs again.
export class Watch {
  constructor(now, times = TIMES, click = false) {
    this.times = times;
    this.click = click;
    this.elements = null; // media elements the last probe found, in all frames
    this.clickedAt = null;
    this.replayed = false;
    this.openedAt = now;
    this.loadedAt = null;
    this.tab = emptyTab();
    this.seenAt = null; // when pick first had an answer
    this.probes = 0;
    this.challenge = false;
    this.askedForYou = false;
    this.done = false;
    this.next = null;
  }

  loaded(now) {
    if (this.loadedAt === null) this.loadedAt = now;
  }

  // recordSeen takes one classified request of the tab (detect.js's classify, with url, contentType, size
  // and requestHeaders).
  recordSeen(item, now) {
    this.tab = addToTab(this.tab, item);
    if (this.seenAt === null && pick(this.tab)) this.seenAt = now;
  }

  challenged() {
    this.challenge = true;
  }

  // probed takes probeMedia's results from every frame.
  probed(results, now) {
    let elements = 0;
    for (const r of results || []) {
      elements += Number(r?.elements) || 0;
      for (const url of r?.blobs || []) this.recordSeen({ kind: 'stream', url }, now);
    }
    this.elements = elements;
  }

  // answer is what the tab has shown so far: the user closed it, so this is all there is.
  answer() {
    return pick(this.tab) || { status: 'closed' };
  }

  // step returns the actions due at `now`: {do: 'probe', play}, {do: 'click'}, {do: 'front'},
  // {do: 'needs-you'}, {do: 'finish', reply}. After 'finish' there are no more.
  step(now) {
    if (this.done) return [];
    const t = this.times;
    if (this.seenAt !== null && now >= this.seenAt + t.settle) return this.finish(pick(this.tab));
    if (now >= this.openedAt + t.giveUp) return this.finish({ status: 'timeout' });

    const actions = [];
    const base = this.loadedAt ?? this.openedAt;
    const nothing = this.seenAt === null;
    if (nothing && this.probes === 0 && now >= base + t.play) {
      this.probes = 1;
      actions.push({ do: 'probe', play: true });
    }
    if (nothing && this.click && this.clickedAt === null && !this.challenge && this.elements === 0) {
      this.clickedAt = now; // never on a bot check: that is the user's
      actions.push({ do: 'click' });
    }
    if (nothing && this.clickedAt !== null && !this.replayed && now >= this.clickedAt + t.afterClick) {
      this.replayed = true;
      actions.push({ do: 'probe', play: true });
    }
    if (!this.askedForYou && (this.challenge || (nothing && now >= base + t.needsYou))) {
      this.askedForYou = true;
      actions.push({ do: 'front' }, { do: 'needs-you' });
      if (nothing && this.probes === 1) {
        this.probes = 2; // look once more for a blob: player before waiting on the user
        actions.push({ do: 'probe', play: false });
      }
    }

    const due = [this.openedAt + t.giveUp];
    if (this.seenAt !== null) due.push(this.seenAt + t.settle);
    else {
      if (this.probes === 0) due.push(base + t.play);
      if (!this.askedForYou) due.push(base + t.needsYou);
      if (this.clickedAt !== null && !this.replayed) due.push(this.clickedAt + t.afterClick);
    }
    this.next = Math.min(...due);
    return actions;
  }

  finish(reply) {
    this.done = true;
    this.next = null;
    return [{ do: 'finish', reply }];
  }
}

// TabResolver opens one tab per resolve and answers it. Chrome comes in through `tabs`, `windows`
// and `scripting`; background.js feeds it the webRequest and tab events. Requests from other tabs
// are not its business. `onTabs` hears the open resolve tabs' ids, so a restarted service worker can
// close the ones it lost. `log` hears each step (the page's host, never its address), for the service
// worker's console.
export class TabResolver {
  constructor({ tabs, windows, scripting, timers = globalThis, now = () => Date.now(), times = TIMES, onTabs = () => {}, log = () => {} }) {
    Object.assign(this, { tabs, windows, scripting, timers, now, times, onTabs, log });
    this.runs = new Map(); // tabId → run
  }

  has(tabId) {
    return this.runs.has(tabId);
  }

  // resolve opens url and settles with the final answer, {status, media?}. needsYou is called when
  // the tab comes forward for the user. An aborted signal closes the tab; the answer is then
  // "closed", and nobody reads it. `click` allows one poster click (the batch's posterClick).
  async resolve(url, { needsYou = () => {}, signal, click = false } = {}) {
    if (signal?.aborted) return { status: 'closed' };
    let tab;
    try {
      tab = await this.tabs.create({ url, active: false });
    } catch (err) {
      this.log('no tab', err?.message);
      return { status: 'closed' }; // no window to open it in
    }
    this.log('open', { tab: tab.id, host: hostOf(url), posterClick: click === true });
    return new Promise((settle) => {
      const run = { tabId: tab.id, windowId: tab.windowId, watch: new Watch(this.now(), this.times, click === true), needsYou, settle, timer: null };
      this.runs.set(tab.id, run);
      this.onTabs([...this.runs.keys()]);
      this.tabs.update(tab.id, { muted: true }).catch(() => {});
      if (tab.status === 'complete') run.watch.loaded(this.now());
      signal?.addEventListener('abort', () => this.end(run, { status: 'closed' }, true), { once: true });
      if (signal?.aborted) this.end(run, { status: 'closed' }, true);
      else this.step(run);
    });
  }

  // The tab's events, from background.js.
  loaded(tabId) {
    this.event(tabId, (run) => {
      if (run.watch.loadedAt === null) this.log('loaded', { tab: tabId });
      run.watch.loaded(this.now());
    });
  }

  recordSeen(tabId, item) {
    this.event(tabId, (run) => run.watch.recordSeen(item, this.now()));
  }

  challenged(tabId) {
    this.event(tabId, (run) => {
      if (!run.watch.challenge) this.log('bot check', { tab: tabId });
      run.watch.challenged();
    });
  }

  // removed: the tab is gone (the user closed it). What it showed is the answer; with nothing, "closed".
  removed(tabId) {
    const run = this.runs.get(tabId);
    if (run) this.end(run, run.watch.answer(), false);
  }

  event(tabId, change) {
    const run = this.runs.get(tabId);
    if (!run) return;
    change(run);
    this.step(run);
  }

  step(run) {
    if (this.runs.get(run.tabId) !== run) return;
    for (const action of run.watch.step(this.now())) {
      switch (action.do) {
        case 'probe':
          this.probe(run, action.play);
          break;
        case 'click':
          this.scripting.executeScript({ target: { tabId: run.tabId }, func: clickPoster }) // the top frame only
            .then((results) => this.log('poster click', { tab: run.tabId, ...results?.[0]?.result }))
            .catch((err) => this.log('poster click failed', { tab: run.tabId, error: err?.message }));
          break;
        case 'front':
          this.tabs.update(run.tabId, { active: true }).catch(() => {});
          if (run.windowId !== undefined) this.windows.update(run.windowId, { focused: true }).catch(() => {});
          break;
        case 'needs-you':
          this.log('needs you', { tab: run.tabId });
          try {
            run.needsYou();
          } catch {
            // the relay's port is closing
          }
          break;
        case 'finish':
          this.end(run, action.reply, true);
          return;
      }
    }
    this.timers.clearTimeout(run.timer);
    run.timer = run.watch.next === null ? null
      : this.timers.setTimeout(() => this.step(run), Math.max(0, run.watch.next - this.now()));
  }

  probe(run, play) {
    this.scripting.executeScript({ target: { tabId: run.tabId, allFrames: true }, func: probeMedia, args: [play] })
      .then((results) => {
        if (this.runs.get(run.tabId) !== run) return;
        const found = (results || []).map(r => r?.result);
        this.log('probe', {
          tab: run.tabId, play, frames: found.length,
          elements: found.reduce((n, r) => n + (Number(r?.elements) || 0), 0),
          blobs: found.reduce((n, r) => n + (r?.blobs?.length || 0), 0),
        });
        run.watch.probed((results || []).map(r => r?.result), this.now());
        this.step(run);
      })
      .catch((err) => this.log('probe failed', { tab: run.tabId, error: err?.message })); // the requests still count
  }

  // end answers once, forgets the run and, unless the user already closed it, closes the tab.
  end(run, reply, close) {
    if (this.runs.get(run.tabId) !== run) return;
    this.runs.delete(run.tabId);
    this.timers.clearTimeout(run.timer);
    run.watch.done = true;
    this.onTabs([...this.runs.keys()]);
    if (close) this.tabs.remove(run.tabId).catch(() => {});
    this.log('answer', { tab: run.tabId, status: reply.status });
    run.settle(reply);
  }
}
