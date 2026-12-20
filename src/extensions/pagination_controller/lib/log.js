// SPDX-License-Identifier: GPL-3.0-or-later
// The log (spec contract 4) and the templates saved per site. Pure functions over plain JSON; lib/store.js keeps
// the results in chrome.storage.local.
//
// The log is a history of run records, newest first. A record is the run as the log page shows it: its pages
// with their states, outcomes, messages and times, without what only the queue needs (tab ids, deadlines,
// clocks). The page entries the log page lists are read straight from the records.

import { PAGE_ORIGIN } from './queue.js';

export const MAX_RUNS = 30;
// chrome.storage.local holds 10 MB without the unlimitedStorage permission; a page entry is about 300 bytes.
export const MAX_PAGES_KEPT = 20_000;
export const MAX_SITES = 200;

const OPEN = ['opening', 'loading', 'loaded', 'waiting', 'reading']; // reading: a Subpage Scan page
const WAITING = ['queued', 'interrupted', 'not run'];
const SKIPPED = ['timed out', 'declined', 'lost', 'failed'];
// The order states are listed in the progress line.
const ENDED = ['done', 'timed out', 'declined', 'lost', 'failed', 'closed by you', 'canceled', 'interrupted', 'not run'];

export function toRecord(run) {
  return {
    runId: run.runId, site: run.site, template: run.template ?? null, settings: run.settings,
    state: run.state, note: run.note, receiver: run.receiver, receiverNote: run.receiverNote,
    startedAt: run.startedAt, endedAt: run.endedAt, counts: counts(run),
    pages: run.pages.map((p) => ({
      pageId: p.pageId, index: p.index, number: p.number, url: p.url, finalUrl: p.finalUrl,
      state: p.state, outcome: p.outcome, message: p.message, times: p.times,
      ...Object.fromEntries(PAGE_ORIGIN.filter((k) => p[k] !== undefined).map((k) => [k, p[k]])),
    })),
  };
}

// { state: how many pages }, only the states that occur.
export function counts(run) {
  const result = {};
  for (const page of run.pages) result[page.state] = (result[page.state] ?? 0) + 1;
  return result;
}

// A page's address as the run and log pages show it: where it was redirected to, and for a link run (Subpage Scan,
// Start) the pagination page the link was found on, for a list run its line in the pasted list.
export function pageAddress(page) {
  const address = page.finalUrl ? `${page.url} → ${page.finalUrl}` : page.url;
  if (page.sourcePage !== undefined) return `${address} · from page ${page.sourcePage}`;
  if (page.sourceLine !== undefined) return `${address} · from line ${page.sourceLine}`;
  return address;
}

// What a page's state means for its colour: 'good', 'bad' (skipped: it counts toward the skip limit), 'busy' (open
// now) or 'idle' (not opened, or ended by the user).
export function stateKind(state) {
  if (state === 'done') return 'good';
  if (SKIPPED.includes(state)) return 'bad';
  return OPEN.includes(state) ? 'busy' : 'idle';
}

// The run's progress bar: { good, bad, busy } as percentages of its pages.
export function progressParts(run) {
  const parts = { good: 0, bad: 0, busy: 0 };
  for (const page of run.pages) {
    const kind = stateKind(page.state);
    if (kind !== 'idle') parts[kind] += 1;
  }
  const total = run.pages.length || 1;
  return Object.fromEntries(Object.entries(parts).map(([kind, n]) => [kind, (n / total) * 100]));
}

// "page 6 of 100 · 2 open · 3 done · 1 timed out", or "finished · 98 done · 2 failed" once the run is over. A scan
// says "scanning page 5 of 12".
export function progressLine(run) {
  const c = counts(run);
  const tally = ENDED.filter((state) => c[state]).map((state) => `${c[state]} ${state}`);
  if (run.state === 'finished' || run.state === 'stopped') return [run.state, ...tally].join(' · ');
  const started = run.pages.filter((p) => !WAITING.includes(p.state)).length;
  const open = run.pages.filter((p) => OPEN.includes(p.state)).length;
  const head = `${run.kind === 'scan' ? 'scanning ' : ''}page ${started} of ${run.pages.length} · ${open} open`;
  return [...(run.state === 'paused' ? ['paused'] : []), head, ...tally].join(' · ');
}

// The history with this record first (replacing an older copy of the same run), within the limits: at most
// MAX_RUNS runs and MAX_PAGES_KEPT pages, dropping the oldest runs. The newest run always stays.
export function addToHistory(history, record) {
  const kept = [record, ...history.filter((r) => r.runId !== record.runId)].slice(0, MAX_RUNS);
  let pages = kept.reduce((sum, r) => sum + r.pages.length, 0);
  while (kept.length > 1 && pages > MAX_PAGES_KEPT) pages -= kept.pop().pages.length;
  return kept;
}

// The history without a site's runs, except keepRunId (a run still going, which comes back when it ends anyway).
export function clearSite(history, site, keepRunId = null) {
  return history.filter((r) => r.site !== site || r.runId === keepRunId);
}

// The history as the log page shows it: the active run's record made from the stored run now, not the copy taken
// when it started.
export function withLive(history, run) {
  if (!run) return history;
  return [toRecord(run), ...history.filter((r) => r.runId !== run.runId)];
}

// Since when an open page has been in its state (for "Now open"), or null for pages that aren't open.
export function stateSince(page) {
  const t = page.times;
  return { opening: t.opened, loading: t.opened, loaded: t.loaded, waiting: t.sent }[page.state] ?? null;
}

export function sitesIn(history) {
  return [...new Set(history.map((r) => r.site))].sort();
}

// The page entries, newest run first and in page order within a run, each with its runId and site.
// filter: { site?, runId?, state? }; a missing or empty field doesn't filter.
export function entries(history, { site, runId, state } = {}) {
  return history
    .filter((r) => (!site || r.site === site) && (!runId || r.runId === runId))
    .flatMap((r) => r.pages.map((p) => ({ ...p, runId: r.runId, site: r.site })))
    .filter((e) => !state || e.state === state);
}

// --- templates saved per site ---

// entry: { template, base, step, page1Url, from, to, selection }. Returns a new map; past MAX_SITES, the site
// saved longest ago goes.
export function withSite(sites, host, entry, now) {
  const next = { ...sites, [host]: { ...entry, updatedAt: now } };
  const hosts = Object.keys(next);
  if (hosts.length > MAX_SITES) {
    const oldest = hosts.reduce((a, b) => (next[a].updatedAt <= next[b].updatedAt ? a : b));
    delete next[oldest];
  }
  return next;
}

export function siteFor(sites, host) {
  return sites?.[host] ?? null;
}
