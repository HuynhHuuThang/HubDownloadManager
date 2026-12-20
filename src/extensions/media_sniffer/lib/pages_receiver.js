// SPDX-License-Identifier: GPL-3.0-or-later
//
// The pages receiver (spec contract 15, docs/spec/integration.md): HubDownload's side of the hubdl-pages protocol
// (docs/design/controller_protocol.md). The Pagination Controller opens a listing page in a tab and sends `go`;
// HubDownload collects that tab's media, queues it in the engine as one batch, and reports `done`. The controller
// decides WHEN; HubDownload decides WHAT, and when it is done.
//
// Pure: storage, the clock, the tab, the engine and the controller are injected (env below), so node --test checks
// every rule. background.js gives it chrome.* and the relay.
//
// env: {
//   read(key), update(key, change) → {next}     chrome.storage.local, through the worker's one write queue
//   now() → ms, sleep(ms), every(ms, fn) → stop  the clock
//   collect(tabId) → {ok: true, items} | {ok: false, message}   the tab's media as list entries (listItem's)
//   submit({list, name}) → the relay's reply to POST /batches; rejects when the relay can't be reached
//   findBatch(name) → the batch summary with that name, or null
//   tell(controllerId, message) → the controller's reply (rejects when it can't be reached)
//   relayReady() → {ok} | {ok: false, message}
//   settings() → readSettings(…)                {allowed, settleS}: the engine's (GET /pages/settings), set in the
//                                               desktop app's Settings page
//   report(line)                                one activity line for the app's Settings page (POST /pages/activity);
//                                               never waited for, and its failures are not the receiver's
//   receiver: {name, version}
// }

import { isOurs, validate, ok, refuse, makeMessage, pickVersion, readReply, VERSIONS } from './protocol.js';
import { listOf, addResult } from './download.js';

export const JOBS = 'pagesJobs'; //   {"runId/pageId": job}, see go() for a job's fields
export const SENT = 'pagesSent'; //   {runId: {url: pageId}}: the files a run has queued, and which page queued each
export const OLD_LOG = 'pagesLog'; // extension 1.5.0's activity lines; they go to the engine now (env.report)
export const SETTINGS = 'pagesSettings'; // {allowed: [id…], settleS}: the last copy read from the engine

export const KEEP_DONE_MS = 10 * 60_000; // the protocol: a done page's outcome is kept 10 minutes for status
export const PROGRESS_EVERY_MS = 10_000; // the protocol promises progress at least every 15 s
const MAX_MESSAGE = 200;
const ID = /^[a-p]{32}$/;
export const SETTLE_DEFAULT_S = 2;
export const SETTLE_MAX_S = 60;

const keyOf = (m) => `${m.runId}/${m.pageId}`;
const cap = (text, max = MAX_MESSAGE) => String(text).slice(0, max);
const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

// readSettings is what is stored under SETTINGS, made safe to use: only well-formed IDs, the wait within 0-60 s.
export function readSettings(saved) {
  const allowed = Array.isArray(saved?.allowed) ? saved.allowed.filter(id => typeof id === 'string' && ID.test(id)) : [];
  const n = Number(saved?.settleS);
  const settleS = saved?.settleS === undefined || saved?.settleS === null || !Number.isFinite(n)
    ? SETTLE_DEFAULT_S : Math.min(Math.max(Math.round(n), 0), SETTLE_MAX_S);
  return { allowed: [...new Set(allowed)], settleS };
}

// batchName names a page's batch in the engine: readable in the Downloads window, and unique, so a restarted worker
// can find the batch it may have created (15.4). The engine allows 200 bytes; host names are ASCII.
export function batchName(job) {
  return `${cap(job.site, 60)} page ${job.page.index}/${job.page.total} · ${job.runId} ${job.pageId}`;
}

function queuedText(count, already, warning) {
  let text = `${plural(count, 'file')} queued`;
  if (already) text += `, ${already} already queued in this run`;
  if (warning) text += ` (warning: ${warning})`;
  return cap(text);
}

// What a reply was, in a word or two, for the activity log.
function resultText(reply) {
  if (reply === undefined) return 'no answer';
  if (!reply?.ok) return reply?.error?.code ?? 'no answer';
  if (reply.state) return `ok · ${reply.state}${reply.outcome ? ` ${reply.outcome}` : ''}`;
  return 'ok';
}

export class PagesReceiver {
  constructor(env) {
    this.env = env;
    this.running = new Map(); // key → the work's promise, so one worker never works a page twice
    this.current = new Map(); // key → what the page's progress says now
  }

  // handle answers one external message: the reply to send, or undefined for a message that isn't ours (it gets no
  // answer at all: the other extension may have other external messages). Never rejects.
  async handle(message, sender) {
    if (!isOurs(message)) return undefined;
    let reply;
    try {
      reply = await this.decide(message, sender);
    } catch (err) {
      reply = refuse('not_ready', cap(`HubDownload: ${err?.message ?? err}`));
    }
    await this.note({ dir: 'in', controller: sender?.id, type: message.type, ...where(message), result: resultText(reply) });
    return reply;
  }

  async decide(m, sender) {
    const { allowed } = await this.env.settings();
    if (!sender?.id || !allowed.includes(sender.id)) {
      return refuse('not_allowed', `${sender?.id || 'this sender'} isn't an allowed controller: add its ID in HubDownload's Settings, under Pagination Controller`);
    }
    const check = validate(m);
    if (!check.ok) return check;
    switch (m.type) {
      case 'hello': {
        const v = pickVersion(m.versions);
        return v ? ok({ v, receiver: { ...this.env.receiver } }) : refuse('unsupported_version', `HubDownload speaks version ${VERSIONS.join(', ')}`);
      }
      case 'go':
        return this.go(m, sender.id);
      case 'status':
        return this.status(m);
      case 'cancel':
        await this.forget(keyOf(m), true);
        return ok();
      default:
        return refuse('unknown_type', `HubDownload doesn't take ${m.type}: that one goes to the controller`);
    }
  }

  // go stores the page, answers, and starts the work without waiting for it (the reply is due within 5 s).
  async go(m, controllerId) {
    const key = keyOf(m);
    if ((await this.env.read(JOBS))?.[key]) return ok(); // the same go again: still the one job
    const ready = await this.env.relayReady();
    if (!ready?.ok) return refuse('not_ready', cap(ready?.message || "HubDownload's relay isn't connected"));
    let created = false;
    await this.writeJobs((jobs) => {
      if (jobs[key]) return jobs;
      created = true;
      return {
        ...jobs,
        [key]: {
          runId: m.runId, pageId: m.pageId, tabId: m.tabId, controllerId, url: m.url, site: m.site,
          page: { index: m.page.index, total: m.page.total }, step: 'collecting', startedAt: this.env.now(),
        },
      };
    });
    if (created) this.start(key);
    return ok();
  }

  async status(m) {
    const job = (await this.env.read(JOBS))?.[keyOf(m)];
    if (!job || (job.step === 'done' && this.env.now() - job.endedAt > KEEP_DONE_MS)) return ok({ state: 'unknown' });
    if (job.step !== 'done') return ok({ state: 'working' });
    const reply = ok({ state: 'done', outcome: job.outcome });
    if (job.message) reply.message = job.message;
    return reply;
  }

  // resume starts the work of every page a stopped worker left unfinished (15.4). Called when the worker starts.
  resume() {
    this.resuming = (async () => {
      const jobs = (await this.env.read(JOBS)) ?? {};
      for (const [key, job] of Object.entries(jobs)) if (job.step !== 'done') this.start(key);
    })().catch(err => console.error('HubDownload pages: resume failed', err));
    return this.resuming;
  }

  // idle resolves once no page is being worked on (for tests, and nothing else).
  async idle() {
    await this.resuming;
    while (this.running.size) await Promise.allSettled([...this.running.values()]);
  }

  start(key) {
    if (this.running.has(key)) return;
    const work = this.work(key)
      .catch(err => console.error('HubDownload pages:', key, err))
      .finally(() => {
        this.running.delete(key);
        this.current.delete(key);
      });
    this.running.set(key, work);
  }

  // work runs the steps of 15.3 for one page. Before each step it checks the page is still wanted: a cancel, or a
  // controller that gave up, removes the job, and the work stops there.
  async work(key) {
    let job = await this.job(key);
    if (!job) return;
    const stop = this.env.every(PROGRESS_EVERY_MS, () => this.progress(key));
    try {
      if (job.step === 'sending') {
        // The worker stopped while the batch was being sent: the engine may have it.
        let found;
        try {
          found = await this.env.findBatch(batchName(job));
        } catch (err) {
          return await this.finish(key, 'failed', `engine: ${err?.message ?? err}`);
        }
        if (found) return await this.finish(key, 'ok', queuedText(found.jobs, job.already ?? 0));
        job = await this.setStep(key, 'collecting');
        if (!job) return;
      }

      if (!(await this.progress(key, 'looking for media'))) return;
      const { settleS } = await this.env.settings();
      await this.env.sleep(settleS * 1000); // the page's player may still start its requests
      if (!(await this.job(key))) return;
      const got = await this.env.collect(job.tabId);
      if (!(await this.job(key))) return;
      if (!got?.ok) return await this.finish(key, 'failed', got?.message || "the page's tab was closed");

      const { fresh, already } = await this.reserve(job, got.items ?? []);
      if (!fresh.length) {
        return await this.finish(key, 'nothing', already ? `nothing new: ${already} already queued in this run` : 'no media on this page');
      }
      job = await this.setStep(key, 'sending', { already });
      if (!job || !(await this.progress(key, `sending ${plural(fresh.length, 'file')} to the engine`))) {
        await this.unreserve(job ?? { runId: key.split('/')[0], pageId: key.split('/')[1] });
        return;
      }

      let reply;
      try {
        reply = await this.env.submit({ list: listOf(fresh, new Date(this.env.now())), name: batchName(job) });
      } catch (err) {
        await this.unreserve(job);
        return await this.finish(key, 'failed', `engine: ${err?.message ?? err}`);
      }
      if (reply?.status !== 201) {
        await this.unreserve(job);
        return await this.finish(key, 'failed', `engine: ${addResult(reply).message}`);
      }
      const count = Array.isArray(reply.body?.jobIds) ? reply.body.jobIds.length : fresh.length;
      const warning = Array.isArray(reply.body?.warnings) ? reply.body.warnings.find(w => w?.message)?.message : undefined;
      return await this.finish(key, 'ok', queuedText(count, already, warning));
    } finally {
      stop();
    }
  }

  // reserve takes the collected entries this page may queue: one per URL, without the URLs another page of the run
  // has queued (or is queuing). It marks them as this page's in the same write, so two pages at once can't both
  // take a file. A URL this same page reserved before a worker stop stays its own.
  async reserve(job, items) {
    let fresh = [];
    let already = 0;
    await this.env.update(SENT, (sent = {}) => {
      fresh = [];
      already = 0;
      const run = { ...(sent[job.runId] ?? {}) };
      const seen = new Set();
      for (const item of items) {
        if (!item?.url || seen.has(item.url)) continue;
        seen.add(item.url);
        const owner = run[item.url];
        if (owner && owner !== job.pageId) {
          already++;
          continue;
        }
        run[item.url] = job.pageId;
        fresh.push(item);
      }
      return { ...sent, [job.runId]: run };
    });
    return { fresh, already };
  }

  // unreserve gives back the URLs a page reserved but didn't queue, so a later page of the run may.
  async unreserve(job) {
    await this.env.update(SENT, (sent) => {
      const run = sent?.[job.runId];
      if (!run) return sent;
      return { ...sent, [job.runId]: Object.fromEntries(Object.entries(run).filter(([, page]) => page !== job.pageId)) };
    });
  }

  // progress tells the controller the page is still being worked on. False when the controller answered
  // unknown_page: it gave up on the page, so the work stops and the page is forgotten.
  async progress(key, text) {
    if (text) this.current.set(key, text);
    const job = await this.job(key);
    if (!job) return false;
    const reply = await this.tell(job, makeMessage('progress', { runId: job.runId, pageId: job.pageId, message: this.current.get(key) ?? 'working' }));
    const read = readReply('progress', reply);
    if (read.kind === 'error' && read.code === 'unknown_page') {
      await this.forget(key, true);
      return false;
    }
    return true;
  }

  // finish stores the outcome first (a status asked after a lost done still gets it), then tells the controller.
  async finish(key, outcome, message) {
    message = cap(message);
    let job = null;
    await this.writeJobs((jobs) => {
      if (!jobs[key] || jobs[key].step === 'done') return jobs; // canceled meanwhile: nothing to report
      job = { ...jobs[key], step: 'done', outcome, message, endedAt: this.env.now() };
      return { ...jobs, [key]: job };
    });
    if (!job) return;
    const reply = await this.tell(job, makeMessage('done', { runId: job.runId, pageId: job.pageId, outcome, message }));
    const read = readReply('done', reply);
    if (read.kind === 'error' && read.code === 'unknown_page') await this.forget(key, false); // too late: dropped
  }

  // forget removes a page; unreserve also gives back the files it hadn't queued yet.
  async forget(key, unreserve) {
    let gone = null;
    await this.writeJobs((jobs) => {
      if (!jobs[key]) return jobs;
      const { [key]: job, ...rest } = jobs;
      gone = job;
      return rest;
    });
    if (unreserve && gone && gone.step !== 'done') await this.unreserve(gone);
  }

  async tell(job, message) {
    let reply;
    try {
      reply = await this.env.tell(job.controllerId, message);
    } catch {
      reply = undefined; // the controller can't be reached: for done, the next status gets the outcome
    }
    const text = message.type === 'done' ? `${message.outcome} · ${message.message}` : message.message;
    await this.note({ dir: 'out', controller: job.controllerId, type: message.type, pageId: job.pageId, page: pageText(job.page), text, result: resultText(reply) });
    return reply;
  }

  async job(key) {
    const job = (await this.env.read(JOBS))?.[key];
    return job && job.step !== 'done' ? job : null;
  }

  async setStep(key, step, extra = {}) {
    let job = null;
    await this.writeJobs((jobs) => {
      if (!jobs[key] || jobs[key].step === 'done') return jobs;
      job = { ...jobs[key], ...extra, step };
      return { ...jobs, [key]: job };
    });
    return job;
  }

  // writeJobs changes the jobs, drops done pages older than KEEP_DONE_MS, and drops the files of runs that have no
  // page left (15.4).
  async writeJobs(change) {
    const now = this.env.now();
    const { next } = await this.env.update(JOBS, (jobs = {}) => {
      const changed = change(jobs);
      const kept = Object.entries(changed).filter(([, j]) => j.step !== 'done' || now - j.endedAt <= KEEP_DONE_MS);
      return kept.length === Object.keys(changed).length ? changed : Object.fromEntries(kept);
    });
    if (!next) return; // the write failed: keep the files, the next write prunes them
    const runs = new Set(Object.values(next).map(j => j.runId));
    await this.env.update(SENT, (sent) => {
      if (!sent || Object.keys(sent).every(run => runs.has(run))) return sent;
      return Object.fromEntries(Object.entries(sent).filter(([run]) => runs.has(run)));
    });
  }

  async note(line) {
    const entry = { at: this.env.now() };
    for (const [k, v] of Object.entries(line)) if (v !== undefined) entry[k] = v;
    try {
      await this.env.report?.(entry);
    } catch {
      // the activity is a convenience: a line that can't be sent never stops an answer
    }
  }
}

function pageText(page) {
  return page ? `${page.index}/${page.total}` : undefined;
}

// where names a message's page for the log: its pageId, and for go its place in the run.
function where(m) {
  const out = {};
  if (typeof m.pageId === 'string') out.pageId = m.pageId.slice(0, 8);
  if (m.type === 'go' && Number.isInteger(m.page?.index) && Number.isInteger(m.page?.total)) out.page = pageText(m.page);
  return out;
}
