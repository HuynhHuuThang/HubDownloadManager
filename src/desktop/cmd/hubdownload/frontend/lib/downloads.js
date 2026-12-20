// SPDX-License-Identifier: GPL-3.0-or-later
//
// The downloads page (spec contract 6, T23): batches and jobs as the engine streams them. The page loads
// GET /batches and /jobs once and applies the events on top (contract 4: subscribe first, then load). Pure, so
// node --test can check it; downloads.js draws it.

import { fileNameOf } from './log.js';
import { formatSize } from './review.js';

// States still moving: they count as "to go", and their card shows a progress bar.
export const ACTIVE = new Set(['queued', 'waiting', 'probing', 'downloading', 'verifying', 'resolving', 'joining']);

// actionsFor is what a job in this state can be asked (POST /jobs/{id}/{action}), in button order.
export function actionsFor(state) {
  if (state === 'done') return ['reveal'];
  if (state === 'paused') return ['resume', 'cancel'];
  if (state === 'failed' || state === 'canceled') return ['retry'];
  if (ACTIVE.has(state)) return ['pause', 'cancel'];
  return [];
}

export const ACTION_LABELS = { pause: 'Pause', resume: 'Resume', cancel: 'Cancel', retry: 'Retry', reveal: 'Show in folder' };

// siteView is a failed job's "open the site" line: the engine sets openSite when the job failed for want of the
// site's cookies (Chrome closed, or without a cookie for the site). {url, host}, or null.
export function siteView(j) {
  if (j.state !== 'failed' || !j.openSite) return null;
  let host;
  try {
    const u = new URL(j.openSite);
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
    host = u.host;
  } catch {
    return null;
  }
  return { url: j.openSite, host };
}

// Model holds what the page shows. Each change marks what it touched, so the page redraws only that.
export class Model {
  constructor() {
    this.batches = new Map(); // id → summary
    this.jobs = new Map(); // id → job record, with the latest event's fields on top
    this.order = new Map(); // batch id → its job ids, in list order
    this.dirtyJobs = new Set();
    this.dirtyBatches = new Set();
    this.reshaped = true; // batches or jobs came or went: the page lays them out again
  }

  // load replaces everything with GET /batches and GET /jobs.
  load(batches = [], jobs = []) {
    this.batches = new Map(batches.map(b => [b.id, b]));
    this.jobs = new Map();
    this.order = new Map(batches.map(b => [b.id, []]));
    for (const j of jobs) this.addJob(j);
    this.reshaped = true;
  }

  // loadJobs adds a batch's jobs (GET /jobs?batch=…), for a batch that arrived by event.
  loadJobs(batchId, jobs = []) {
    for (const j of jobs) if (j.batchId === batchId && !this.jobs.has(j.id)) this.addJob(j);
    this.reshaped = true;
  }

  addJob(j) {
    this.jobs.set(j.id, { ...j });
    if (!this.order.has(j.batchId)) this.order.set(j.batchId, []);
    this.order.get(j.batchId).push(j.id);
  }

  // event applies one engine event. It returns {needJobs: batchId} when a batch arrived whose jobs the page
  // hasn't got (a new batch sends no per-job events: contract 4), {reload: true} when the stream says so.
  event(name, data) {
    if (name === 'overflow') return { reload: true };
    if (!data || typeof data !== 'object' || typeof data.id !== 'string') return {};
    if (name === 'batch') {
      if (data.removed) {
        this.batches.delete(data.id);
        for (const id of this.order.get(data.id) || []) this.jobs.delete(id);
        this.order.delete(data.id);
        this.reshaped = true;
        return {};
      }
      const known = this.batches.has(data.id);
      this.batches.set(data.id, data);
      this.dirtyBatches.add(data.id);
      if (!known) {
        this.reshaped = true;
        if (!this.order.has(data.id)) this.order.set(data.id, []);
        if (!this.order.get(data.id).length && data.jobs > 0) return { needJobs: data.id };
      }
      return {};
    }
    if (name === 'job') {
      if (data.removed) {
        if (this.jobs.delete(data.id)) {
          const ids = this.order.get(data.batchId);
          if (ids) this.order.set(data.batchId, ids.filter(id => id !== data.id));
          this.reshaped = true;
        }
        return {};
      }
      const job = this.jobs.get(data.id);
      if (!job) return this.batches.has(data.batchId) ? { needJobs: data.batchId } : {};
      Object.assign(job, data); // the event's newer fields (state, received, speed, connections…) win
      this.dirtyJobs.add(data.id);
      return {};
    }
    return {};
  }

  // take returns and clears what changed since the last draw.
  take() {
    const changes = { reshaped: this.reshaped, jobs: [...this.dirtyJobs], batches: [...this.dirtyBatches] };
    this.reshaped = false;
    this.dirtyJobs.clear();
    this.dirtyBatches.clear();
    return changes;
  }

  // batchesInOrder: the newest first.
  batchesInOrder() {
    return [...this.batches.values()].sort((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)));
  }

  jobsOf(batchId) {
    return (this.order.get(batchId) || []).map(id => this.jobs.get(id)).filter(Boolean);
  }
}

function baseName(path) {
  return String(path).split(/[\\/]/).pop();
}

export function formatSpeed(bytesPerSecond) {
  return bytesPerSecond > 0 ? `${formatSize(bytesPerSecond)}/s` : '';
}

// formatDuration: "45 s", "3 min 20 s", "1 h 5 min".
export function formatDuration(seconds) {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s} s`;
  if (s < 3600) return `${Math.floor(s / 60)} min${s % 60 ? ` ${s % 60} s` : ''}`;
  return `${Math.floor(s / 3600)} h${Math.floor((s % 3600) / 60) ? ` ${Math.floor((s % 3600) / 60)} min` : ''}`;
}

// jobView is one job's card: {name, state, percent (null when the size is unknown), detail, problem, site,
// actions}. site (siteView) is the page to open in Chrome before a retry, or null.
export function jobView(j) {
  const name = (j.path && baseName(j.path)) || j.item?.fileName || fileNameOf(j.item?.url || '') || j.id;
  const size = j.size > 0 ? j.size : null;
  const received = j.received > 0 ? j.received : 0;
  const percent = size ? Math.min(100, Math.floor((received / size) * 100)) : null;
  const parts = [];
  if (j.state === 'done') parts.push(formatSize(received || size) || '0 KB');
  else if (size) parts.push(`${formatSize(received) || '0 KB'} of ${formatSize(size)}`);
  else if (received) parts.push(formatSize(received));
  if (j.pieces?.total > 0 && j.state !== 'done') parts.push(`${j.pieces.done} of ${j.pieces.total} pieces`); // a stream (spec v2)
  if (j.state === 'joining') parts.push('joining the pieces');
  if (j.state === 'downloading') {
    if (j.speed > 0) parts.push(formatSpeed(j.speed));
    if (size && j.speed > 0) parts.push(`${formatDuration((size - received) / j.speed)} left`);
    if (j.connections > 0) parts.push(`${j.connections} connection${j.connections === 1 ? '' : 's'}`);
  }
  if (j.attempts > 1) parts.push(`attempt ${j.attempts}`);
  return {
    id: j.id,
    name,
    url: j.item?.url || '',
    state: j.state,
    active: ACTIVE.has(j.state),
    percent,
    detail: parts.join(' · '),
    problem: j.error || j.note || '',
    site: siteView(j),
    actions: actionsFor(j.state),
  };
}

// batchText is a batch's line, worded as hubdl status says it: "6/10 done, 1 failed, 3 to go".
export function batchText(s) {
  const counts = s.counts || {};
  const parts = [`${counts.done || 0}/${s.jobs || 0} done`];
  for (const state of ['failed', 'canceled', 'paused']) if (counts[state] > 0) parts.push(`${counts[state]} ${state}`);
  const toGo = [...ACTIVE].reduce((n, st) => n + (counts[st] || 0), 0);
  if (toGo > 0) parts.push(`${toGo} to go`);
  if (s.needsYou > 0) parts.push(`${s.needsYou} needs you`);
  if (s.tls === 'NOT VERIFIED') parts.push('TLS NOT VERIFIED');
  return parts.join(', ');
}

// batchActions: what the whole batch can be asked (POST /batches/{id}/{action}).
export function batchActions(s) {
  if (s.finished) return (s.counts?.failed || 0) + (s.counts?.canceled || 0) > 0 ? ['retry'] : [];
  const actions = [];
  const counts = s.counts || {};
  if ([...ACTIVE].some(st => counts[st] > 0)) actions.push('pause');
  if (counts.paused > 0) actions.push('resume');
  actions.push('cancel');
  return actions;
}

// --- Collapsing batches (T23b) ---
// A batch's jobs can be folded away. What you chose for a batch stays (choices: {batchId: true|false}, kept in
// this browser); a batch you haven't touched is closed once it is finished, so the page opens on what is running.

export function isCollapsed(batch, choices = {}) {
  return typeof choices?.[batch.id] === 'boolean' ? choices[batch.id] : Boolean(batch.finished);
}

// keepChoices drops the choices of batches that are gone, so the kept list doesn't grow forever.
export function keepChoices(choices = {}, ids = []) {
  const live = new Set(ids);
  return Object.fromEntries(Object.entries(choices || {}).filter(([id, v]) => live.has(id) && typeof v === 'boolean'));
}
