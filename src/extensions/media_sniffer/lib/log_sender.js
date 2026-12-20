// SPDX-License-Identifier: GPL-3.0-or-later
//
// Log mode sends to the engine (spec v2 contract 11, T35). The review log lives in the engine now; Chrome only
// holds what it couldn't send yet:
//
// - logOutbox (chrome.storage.local): captured entries waiting for the engine, at most OUTBOX_MAX. One per URL,
//   as in the log. When it is full, a new URL is not kept, and logDropped counts it.
// - log (chrome.storage.local): v1's log. The first time a v2 engine answers, it is sent, and each entry leaves
//   only once the engine has confirmed it; the key goes when the last one has.
//
// Both are sent in chunks of CHUNK with POST /log, v1's log first. An entry the engine refuses (400
// invalid_entries names it) would be refused again, so it leaves too, and logDropped counts it. A
// request that fails otherwise (the relay or the engine is gone, a 5xx) changes nothing: it is tried again
// when the engine comes back, when a new entry arrives, or after retryAfter while the engine is up.
//
// Tokens never go along: entries only say hasAuthorization, and the engine asks Chrome for the value when it
// needs it (a `token` request, answered from chrome.storage.session).
//
// Storage comes in through `read` and `update` (background.js's queued read-modify-write) and the engine
// through `post`, so node --test can drive it with fakes.

import { addToLog, recaptureList } from './log.js';

export const OUTBOX = 'logOutbox';
export const V1_LOG = 'log';
export const DROPPED = 'logDropped';
export const OUTBOX_MAX = 500;
export const CHUNK = 100;

// enqueue returns the outbox with entry in it, and whether it had to be dropped (the outbox is full). An URL
// already waiting is not a new item: a later capture with an Authorization header marks it, as in the log.
export function enqueue(outbox = [], entry, max = OUTBOX_MAX) {
  if (outbox.some(e => e.url === entry.url)) return { outbox: addToLog(outbox, entry), dropped: false };
  if (outbox.length >= max) return { outbox, dropped: true };
  return { outbox: [...outbox, entry], dropped: false };
}

// withoutSent removes from list the entries that were sent, when they are still as they were sent; one that
// changed meanwhile (marked hasAuthorization) stays, to be sent again. undefined when nothing is left, so the
// storage key goes.
export function withoutSent(list = [], sent) {
  const sentByURL = new Map(sent.map(e => [e.url, JSON.stringify(e)]));
  const left = list.filter(e => sentByURL.get(e.url) !== JSON.stringify(e));
  return left.length ? left : undefined;
}

// refusedItems is the positions, in the chunk sent, of the entries a 400 invalid_entries names as errors.
export function refusedItems(reply, size) {
  const details = reply?.body?.error?.details;
  const out = new Set();
  if (reply?.status !== 400 || reply.body?.error?.code !== 'invalid_entries' || !Array.isArray(details)) return out;
  for (const p of details) {
    if (p?.severity === 'error' && Number.isInteger(p.item) && p.item >= 0 && p.item < size) out.add(p.item);
  }
  return out;
}

// logState is what the popup shows: entries in the engine's log (null when it can't be asked), entries waiting
// in Chrome, entries that could not be logged, and the ones that need re-capture (from both: this Chrome session
// has lost their token).
export function logState({ engine = null, waiting = [], dropped = 0, auths = {} }) {
  const urls = new Set();
  const all = [];
  for (const e of [...(engine ?? []), ...waiting]) {
    if (!urls.has(e.url)) {
      urls.add(e.url);
      all.push(e);
    }
  }
  const inEngine = new Set((engine ?? []).map(e => e.url));
  return {
    count: engine ? engine.length : null,
    waiting: new Set(waiting.map(e => e.url).filter(u => !inEngine.has(u))).size,
    dropped,
    recapture: recaptureList(all, auths),
  };
}

export class LogSender {
  constructor({ read, update, post, timers = globalThis, retryAfter = 30000, warn = () => {} }) {
    Object.assign(this, { read, update, post, timers, retryAfter, warn });
    this.up = false;
    this.running = null; // the flush in progress
    this.again = false; // something arrived during it
    this.retryTimer = null;
  }

  // add queues a captured entry and sends what is waiting.
  async add(entry) {
    let dropped = false;
    await this.update(OUTBOX, (outbox) => {
      const r = enqueue(outbox, entry);
      dropped = r.dropped;
      return r.outbox;
    });
    if (dropped) await this.update(DROPPED, (n = 0) => n + 1);
    return this.flush();
  }

  // online says whether the engine can be reached now. Coming up sends what is waiting.
  online(up) {
    this.up = up;
    if (up) return this.flush();
    this.timers.clearTimeout(this.retryTimer);
    this.retryTimer = null;
    return this.running ?? Promise.resolve();
  }

  // flush sends everything waiting, one request at a time. A call during a flush makes it look again at the end.
  flush() {
    if (this.running) {
      this.again = true;
      return this.running;
    }
    this.running = (async () => {
      try {
        do {
          this.again = false;
          await this.sendAll();
        } while (this.again && this.up);
      } finally {
        this.running = null;
      }
    })();
    return this.running;
  }

  async sendAll() {
    for (const key of [V1_LOG, OUTBOX]) {
      let size = CHUNK;
      for (;;) {
        if (!this.up) return;
        const result = await this.sendFrom(key, size);
        if (result === 'empty') break;
        if (result === 'split') size = 1; // a refusal without names: one at a time finds the one
        if (result === 'failed') {
          this.retryLater();
          return;
        }
      }
    }
  }

  // sendFrom sends the first size entries under key: 'sent' (or refused, and so gone), 'empty' (nothing to
  // send), 'split' (refused as a whole: try them one by one) or 'failed' (try again later).
  async sendFrom(key, size) {
    const list = await this.read(key);
    if (!Array.isArray(list) || !list.length) return 'empty';
    const chunk = list.slice(0, size);
    let reply;
    try {
      reply = await this.post(chunk);
    } catch {
      return 'failed'; // the relay or the engine went away: the entries stay
    }
    if (reply?.status === 200) return this.remove(key, chunk);
    if (reply?.status !== 400) return 'failed';
    let refused = refusedItems(reply, chunk.length);
    if (!refused.size) {
      if (chunk.length > 1) return 'split';
      refused = new Set([0]);
    }
    const bad = chunk.filter((_, i) => refused.has(i));
    this.warn(`the engine refused ${bad.length} log entr${bad.length === 1 ? 'y' : 'ies'}: ${reply.body?.error?.message ?? 'no reason given'}`);
    await this.update(DROPPED, (n = 0) => n + bad.length);
    return this.remove(key, bad);
  }

  // remove takes the entries that are done with out of key: 'sent', or 'failed' when storage still holds one of
  // them as it was (a write that didn't happen), so the loop waits instead of sending it again and again.
  async remove(key, done) {
    await this.update(key, (now) => withoutSent(now, done));
    const left = new Set(((await this.read(key)) ?? []).map(e => JSON.stringify(e)));
    return done.some(e => left.has(JSON.stringify(e))) ? 'failed' : 'sent';
  }

  retryLater() {
    if (this.retryTimer || !this.up) return;
    this.retryTimer = this.timers.setTimeout(() => {
      this.retryTimer = null;
      this.flush();
    }, this.retryAfter);
  }
}
