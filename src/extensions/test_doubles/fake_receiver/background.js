// SPDX-License-Identifier: GPL-3.0-or-later
// The fake receiver: the receiver side of the hubdl-pages protocol (docs/design/controller_protocol.md), in a mode
// picked in its popup, so the Pagination Controller can be built and tried before HubDownload has its side. It
// follows the protocol doc's receiver checklist, so it is also a worked example for HubDownload.
//
// Modes:
//   ok                  accept go, send done after doneAfterS
//   slow                accept go, send progress every progressEveryS, done after doneAfterS
//   silent              answer nothing at all, not even hello
//   accept-then-silent  accept go, then never answer status and never send done
//   decline-busy        decline go with busy
//   not-ready           decline go with not_ready
//   forget              accept go, then answer status with unknown, never send done
//   late-done           accept go, send done only after lateDoneS (after the controller gave up)

import { isOurs, validate, ok, refuse, makeMessage, pickVersion } from './protocol.js';

const NAME = 'Fake receiver';
const VERSION = chrome.runtime.getManifest().version;
const DEFAULTS = { mode: 'ok', allowed: [], doneAfterS: 2, progressEveryS: 5, lateDoneS: 60 };
const KEEP_DONE_MS = 10 * 60_000; // the protocol: a finished page's outcome is kept 10 minutes for status
const NO_REPLY = Symbol('no reply');

// --- storage: one write queue, like the controller's lib/store.js ---

let queue = Promise.resolve();
function update(key, change) {
  const result = queue.then(async () => {
    const { [key]: current } = await chrome.storage.local.get(key);
    const next = change(current);
    await chrome.storage.local.set({ [key]: next });
    return next;
  });
  queue = result.catch(() => {});
  return result;
}

async function settings() {
  const { settings: saved } = await chrome.storage.local.get('settings');
  return { ...DEFAULTS, ...saved };
}

function note(entry) {
  return update('log', (log = []) => [...log, { at: Date.now(), ...entry }].slice(-200));
}

// jobs: { "runId/pageId": { runId, pageId, tabId, controllerId, state: 'working' | 'done', doneAt,
//                           nextProgressAt, outcome, endedAt } }
const jobKey = (m) => `${m.runId}/${m.pageId}`;

// --- answering the controller ---

chrome.runtime.onMessageExternal.addListener((message, sender, sendResponse) => {
  if (!isOurs(message)) return; // not ours: no answer at all
  answer(message, sender).then((reply) => {
    if (reply !== NO_REPLY) sendResponse(reply);
  });
  return true; // the answer comes after an await
});

async function answer(m, sender) {
  const s = await settings();
  const reply = await decide(m, sender, s, Date.now());
  await note({
    dir: 'in', type: m.type, pageId: m.pageId, from: sender.id, reply: reply === NO_REPLY ? 'no reply' : reply,
    ...(m.type === 'go' ? { site: m.site } : {}), // which site a go names (a list run's pages each name their own)
  });
  return reply;
}

async function decide(m, sender, s, now) {
  if (s.mode === 'silent') return NO_REPLY;
  if (!s.allowed.includes(sender.id)) return refuse('not_allowed', `${sender.id} isn't an allowed controller`);
  const check = validate(m);
  if (!check.ok) return check; // already { ok: false, error }

  switch (m.type) {
    case 'hello': {
      const v = pickVersion(m.versions);
      return v ? ok({ v, receiver: { name: NAME, version: VERSION } }) : refuse('unsupported_version', 'speaks version 1');
    }
    case 'go': {
      if (s.mode === 'decline-busy') return refuse('busy', 'fake receiver in busy mode');
      if (s.mode === 'not-ready') return refuse('not_ready', 'fake receiver in not_ready mode');
      const doneIn = { ok: s.doneAfterS, slow: s.doneAfterS, 'late-done': s.lateDoneS }[s.mode];
      await update('jobs', (jobs = {}) => ({
        ...jobs,
        [jobKey(m)]: {
          runId: m.runId, pageId: m.pageId, tabId: m.tabId, controllerId: sender.id, state: 'working',
          doneAt: doneIn === undefined ? null : now + doneIn * 1000,
          nextProgressAt: s.mode === 'slow' ? now + s.progressEveryS * 1000 : null,
          doneAfterS: doneIn ?? null,
        },
      }));
      schedule();
      return ok();
    }
    case 'status': {
      if (s.mode === 'accept-then-silent') return NO_REPLY;
      if (s.mode === 'forget') return ok({ state: 'unknown' });
      const { jobs = {} } = await chrome.storage.local.get('jobs');
      const job = jobs[jobKey(m)];
      if (!job || (job.state === 'done' && now - job.endedAt > KEEP_DONE_MS)) return ok({ state: 'unknown' });
      return job.state === 'done' ? ok({ state: 'done', outcome: job.outcome, message: job.message }) : ok({ state: 'working' });
    }
    case 'cancel':
      await update('jobs', (jobs = {}) => {
        const { [jobKey(m)]: gone, ...rest } = jobs;
        return rest;
      });
      return ok();
    default:
      return refuse('unknown_type', `a receiver doesn't take ${m.type}`);
  }
}

// --- sending progress and done when they are due ---

let timer = null;

async function sendDueMessages() {
  const now = Date.now();
  const { jobs = {} } = await chrome.storage.local.get('jobs');
  for (const [key, job] of Object.entries(jobs)) {
    if (job.state !== 'working') continue;
    while (job.nextProgressAt !== null && job.nextProgressAt <= now && (job.doneAt === null || job.nextProgressAt < job.doneAt)) {
      const reply = await tell(job, makeMessage('progress', { runId: job.runId, pageId: job.pageId, message: 'fake receiver: working' }));
      if (reply?.ok === false) return forget(key); // unknown_page: the controller gave up on it
      job.nextProgressAt += (await settings()).progressEveryS * 1000;
      await update('jobs', (all = {}) => (all[key] ? { ...all, [key]: { ...all[key], nextProgressAt: job.nextProgressAt } } : all));
    }
    if (job.doneAt !== null && job.doneAt <= now) {
      const message = `fake receiver: done after ${job.doneAfterS} s`;
      await update('jobs', (all = {}) => (all[key]
        ? { ...all, [key]: { ...all[key], state: 'done', outcome: 'ok', message, endedAt: now } } : all));
      await tell(job, makeMessage('done', { runId: job.runId, pageId: job.pageId, outcome: 'ok', message }));
    }
  }
  await update('jobs', (all = {}) => Object.fromEntries(Object.entries(all)
    .filter(([, j]) => j.state !== 'done' || now - j.endedAt <= KEEP_DONE_MS)));
  schedule();
}

async function forget(key) {
  await update('jobs', (all = {}) => {
    const { [key]: gone, ...rest } = all;
    return rest;
  });
  schedule();
}

async function tell(job, message) {
  let reply;
  try {
    reply = await chrome.runtime.sendMessage(job.controllerId, message);
  } catch (err) {
    reply = `failed: ${err.message}`;
  }
  await note({ dir: 'out', type: message.type, pageId: message.pageId, to: job.controllerId, reply: reply ?? 'undefined' });
  return reply;
}

// Wakes for the next due job. A stopped worker loses this timer; the alarm below wakes it again.
async function schedule() {
  clearTimeout(timer);
  const { jobs = {} } = await chrome.storage.local.get('jobs');
  const due = Object.values(jobs).filter((j) => j.state === 'working')
    .flatMap((j) => [j.nextProgressAt, j.doneAt]).filter((t) => t !== null);
  if (!due.length) return;
  timer = setTimeout(sendDueMessages, Math.min(Math.max(Math.min(...due) - Date.now(), 0), 25_000));
}

chrome.alarms.create('send_due_messages', { periodInMinutes: 1 });
chrome.alarms.onAlarm.addListener(sendDueMessages);
chrome.runtime.onStartup.addListener(sendDueMessages);
chrome.runtime.onInstalled.addListener(sendDueMessages);
schedule();
