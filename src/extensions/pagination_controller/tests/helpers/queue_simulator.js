// SPDX-License-Identifier: GPL-3.0-or-later
// A small stand-in for Chrome and a receiver, to drive lib/queue.js with a fake clock in tests (not a test file
// itself: node --test only runs *.test.js).
//
// It carries out the queue's actions: openTab (a tab id, then a load after loadMs), closeTab, and send (the
// receiver function decides the reply and when). It wakes the queue at nextWake, and records what happened.

import { step, nextWake } from '../../lib/queue.js';

export const T0 = Date.UTC(2026, 10, 11, 9, 0, 0);

// receiver(message, now) → how the receiver answers one message we sent:
//   { reply, after = 0, later = [] }   the reply comes after `after` ms (no answer at all if after > timeoutMs);
//                                       later: [{ after, message }] messages it sends us afterwards (progress, done)
//   'reject'                            the send fails at once (nobody listening)
//   null / undefined                    it never answers: the send's own clock runs out
export function simulate(run, { loadMs = () => 500, until = T0 + 3_600_000, onTab, receiver } = {}) {
  let now = T0;
  let nextTabId = 100;
  const pending = []; // [{ at, event }]
  const open = new Set();
  const log = { opens: [], closes: [], maxOpen: 0, sends: [], replies: [] };
  let result = step(run, { type: 'tick' }, now);
  for (let guard = 0; guard < 100_000; guard++) {
    run = result.run;
    if (result.reply !== undefined) log.replies.push({ at: now, reply: result.reply });
    for (const action of result.actions) carryOut(action);
    pending.sort((a, b) => a.at - b.at);
    const wake = nextWake(run);
    const nextEvent = pending[0]?.at ?? Infinity;
    const at = Math.min(wake ?? Infinity, nextEvent);
    if (at === Infinity || at > until) break;
    now = Math.max(now, at);
    result = nextEvent <= now ? step(run, pending.shift().event, now) : step(run, { type: 'tick' }, now);
  }
  return { run, log, open, now };

  function carryOut(action) {
    if (action.type === 'openTab') {
      const tabId = nextTabId++;
      open.add(tabId);
      log.maxOpen = Math.max(log.maxOpen, open.size);
      log.opens.push({ at: now, pageId: action.pageId, url: action.url });
      pending.push({ at: now, event: { type: 'tabCreated', pageId: action.pageId, tabId } });
      const extra = onTab?.(action, tabId, now);
      if (extra) pending.push(...extra);
      else pending.push({ at: now + loadMs(action), event: { type: 'tabLoaded', tabId, url: action.url } });
    } else if (action.type === 'closeTab') {
      if (open.delete(action.tabId)) log.closes.push({ at: now, tabId: action.tabId });
    } else if (action.type === 'send') {
      const m = action.message;
      log.sends.push({ at: now, type: m.type, pageId: m.pageId, reason: m.reason, timeoutMs: action.timeoutMs });
      const answer = receiver ? receiver(m, now) : 'reject';
      const replied = (at, fields) => pending.push({ at, event: { type: 'replied', pageId: m.pageId, to: m.type, ...fields } });
      if (answer === 'reject') replied(now, { failed: 'Could not establish connection. Receiving end does not exist.' });
      else if (!answer || (answer.after ?? 0) > action.timeoutMs) replied(now + action.timeoutMs, { failed: 'no answer in time' });
      else replied(now + (answer.after ?? 0), { reply: answer.reply });
      for (const later of answer?.later ?? []) {
        pending.push({ at: now + later.after, event: { type: 'message', message: later.message } });
      }
    }
  }
}

// Every open at least `delayMs` after the previous page open or close.
export function gapsHold(log, delayMs) {
  const events = [...log.opens.map((o) => ({ ...o, kind: 'open' })), ...log.closes.map((c) => ({ ...c, kind: 'close' }))]
    .sort((a, b) => a.at - b.at || (a.kind === 'close' ? -1 : 1));
  for (const open of log.opens) {
    const before = events.filter((e) => e !== open && (e.at < open.at || (e.at === open.at && e.kind === 'close')));
    const last = before[before.length - 1];
    if (last && open.at - last.at < delayMs) return `open at +${open.at - T0} ms is only ${open.at - last.at} ms after a ${last.kind}`;
  }
  return '';
}
