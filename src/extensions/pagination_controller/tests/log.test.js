// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// lib/log.js (spec contract 4): run records, the history and its limits, filters, the progress line, and the
// templates saved per site.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  toRecord, addToHistory, clearSite, withLive, stateSince, sitesIn, entries, counts, progressLine, withSite, siteFor,
  pageAddress,
  MAX_RUNS, MAX_PAGES_KEPT, MAX_SITES, stateKind, progressParts,
} from '../lib/log.js';
import { newRun, step, DEFAULT_SETTINGS } from '../lib/queue.js';
import { T0 } from './helpers/queue_simulator.js';

const TEMPLATE = { template: 'https://site.example/page/{n}/', base: 1, step: 1, page1Url: 'https://site.example/' };

function makeRun(runId, site, count, states = []) {
  const pages = Array.from({ length: count }, (_, i) => ({ number: i + 1, url: `https://${site}/page/${i + 1}/` }));
  const run = newRun({ runId, site, pages, settings: { ...DEFAULT_SETTINGS }, template: TEMPLATE }, T0);
  states.forEach((state, i) => { run.pages[i].state = state; });
  return run;
}
const id = (n) => `20261111-0900${String(n).padStart(2, '0')}-a1b2c3`;

test('the limits', () => {
  assert.equal(MAX_RUNS, 30);
  assert.equal(MAX_PAGES_KEPT, 20_000);
  assert.equal(MAX_SITES, 200);
});

test('a run record keeps what the log shows, and drops what only the queue needs', () => {
  let run = makeRun(id(1), 'site.example', 2);
  run = step(run, { type: 'tick' }, T0).run; // p1 opening: it has a deadline
  const record = toRecord(run);
  assert.equal(record.runId, id(1));
  assert.equal(record.site, 'site.example');
  assert.deepEqual(record.template, TEMPLATE);
  assert.deepEqual(record.settings, DEFAULT_SETTINGS);
  assert.equal(record.state, 'running');
  assert.deepEqual(record.counts, { opening: 1, queued: 1 });
  assert.deepEqual(Object.keys(record.pages[0]).sort(),
    ['finalUrl', 'index', 'message', 'number', 'outcome', 'pageId', 'state', 'times', 'url']);
  assert.equal(record.lastOpenOrCloseAt, undefined);
});

test('counts and the progress line', () => {
  const run = makeRun(id(1), 'site.example', 100, ['done', 'done', 'done', 'timed out', 'loading', 'waiting']);
  assert.deepEqual(counts(run), { done: 3, 'timed out': 1, loading: 1, waiting: 1, queued: 94 });
  assert.equal(progressLine(run), 'page 6 of 100 · 2 open · 3 done · 1 timed out');
  assert.equal(progressLine(makeRun(id(2), 'a.example', 3)), 'page 0 of 3 · 0 open');
  const finished = makeRun(id(3), 'a.example', 2, ['done', 'failed']);
  finished.state = 'finished';
  assert.equal(progressLine(finished), 'finished · 1 done · 1 failed');
});

test('addToHistory puts the newest first, and replaces a run it already has', () => {
  let history = [];
  history = addToHistory(history, toRecord(makeRun(id(1), 'a.example', 2)));
  history = addToHistory(history, toRecord(makeRun(id(2), 'b.example', 2)));
  assert.deepEqual(history.map((r) => r.runId), [id(2), id(1)]);
  const again = makeRun(id(1), 'a.example', 2, ['done', 'done']);
  history = addToHistory(history, toRecord(again));
  assert.deepEqual(history.map((r) => r.runId), [id(1), id(2)]);
  assert.deepEqual(history[0].counts, { done: 2 });
});

test('run 31 drops the oldest run and its pages', () => {
  let history = [];
  for (let n = 1; n <= 31; n++) history = addToHistory(history, toRecord(makeRun(id(n), 'a.example', 2)));
  assert.equal(history.length, 30);
  assert.equal(history.at(-1).runId, id(2));
  assert.ok(!history.some((r) => r.runId === id(1)));
});

test('the oldest runs go when the pages kept would pass the limit, but never the newest', () => {
  let history = [];
  history = addToHistory(history, toRecord(makeRun(id(1), 'a.example', 8000)));
  history = addToHistory(history, toRecord(makeRun(id(2), 'a.example', 8000)));
  history = addToHistory(history, toRecord(makeRun(id(3), 'a.example', 8000)));
  assert.deepEqual(history.map((r) => r.runId), [id(3), id(2)]);
  history = addToHistory(history, toRecord(makeRun(id(4), 'a.example', 10_000)));
  history = addToHistory(history, toRecord(makeRun(id(5), 'a.example', 10_000)));
  assert.deepEqual(history.map((r) => r.runId), [id(5), id(4)]);
  // A list is capped at 10,000 pages, but if a record were ever bigger than the whole limit, it still stays.
  history = addToHistory([], toRecord(makeRun(id(6), 'a.example', MAX_PAGES_KEPT + 1)));
  assert.deepEqual(history.map((r) => r.runId), [id(6)]);
});

test('sites, filters and clearing by site', () => {
  let history = [];
  history = addToHistory(history, toRecord(makeRun(id(1), 'site.example', 3, ['done', 'timed out', 'done'])));
  history = addToHistory(history, toRecord(makeRun(id(2), 'example.com', 2, ['done', 'failed'])));
  history = addToHistory(history, toRecord(makeRun(id(3), 'site.example', 1, ['failed'])));
  assert.deepEqual(sitesIn(history), ['example.com', 'site.example']);

  const forSite = entries(history, { site: 'site.example' });
  assert.equal(forSite.length, 4);
  assert.ok(forSite.every((e) => e.site === 'site.example'));
  assert.deepEqual(forSite.map((e) => [e.runId, e.pageId]), [[id(3), 'p1'], [id(1), 'p1'], [id(1), 'p2'], [id(1), 'p3']]);
  assert.deepEqual(entries(history, { runId: id(1) }).map((e) => e.state), ['done', 'timed out', 'done']);
  assert.deepEqual(entries(history, { state: 'failed' }).map((e) => e.site), ['site.example', 'example.com']);
  assert.equal(entries(history, {}).length, 6);

  const cleared = clearSite(history, 'site.example');
  assert.deepEqual(sitesIn(cleared), ['example.com']);
  assert.equal(history.length, 3, 'clearSite returns a new list');
});

test('a template saved for a site comes back with its range and selection', () => {
  const saved = { ...TEMPLATE, from: 1, to: 100, selection: '5-20, 31' };
  const sites = withSite({}, 'site.example', saved, T0);
  assert.deepEqual(siteFor(sites, 'site.example'), { ...saved, updatedAt: T0 });
  assert.equal(siteFor(sites, 'example.com'), null);
  const updated = withSite(sites, 'site.example', { ...saved, to: 120 }, T0 + 1);
  assert.equal(siteFor(updated, 'site.example').to, 120);
  assert.equal(siteFor(sites, 'site.example').to, 100, 'withSite returns a new map');
});

test('past MAX_SITES, the site saved longest ago goes', () => {
  let sites = {};
  for (let n = 0; n <= MAX_SITES; n++) sites = withSite(sites, `s${n}.example`, TEMPLATE, T0 + n);
  assert.equal(Object.keys(sites).length, MAX_SITES);
  assert.equal(siteFor(sites, 's0.example'), null);
  assert.notEqual(siteFor(sites, `s${MAX_SITES}.example`), null);
});

test('clearSite can keep a run that is still going', () => {
  let history = [];
  history = addToHistory(history, toRecord(makeRun(id(1), 'site.example', 1)));
  history = addToHistory(history, toRecord(makeRun(id(2), 'site.example', 1)));
  history = addToHistory(history, toRecord(makeRun(id(3), 'example.com', 1)));
  assert.deepEqual(clearSite(history, 'site.example', id(2)).map((r) => r.runId), [id(3), id(2)]);
  assert.deepEqual(clearSite(history, 'site.example').map((r) => r.runId), [id(3)]);
});

test('withLive shows the active run as it is now, first, once', () => {
  const run = makeRun(id(2), 'site.example', 3, ['done', 'loading']);
  let history = addToHistory([], toRecord(makeRun(id(1), 'a.example', 1)));
  history = addToHistory(history, toRecord(makeRun(id(2), 'site.example', 3))); // the copy taken at its start
  const live = withLive(history, run);
  assert.deepEqual(live.map((r) => r.runId), [id(2), id(1)]);
  assert.deepEqual(live[0].counts, { done: 1, loading: 1, queued: 1 });
  assert.equal(withLive(history, null), history);
});

test('stateSince: when an open page entered its state', () => {
  const page = (state, times) => ({ state, times: { opened: 1, loaded: 2, sent: 3, ended: null, ...times } });
  assert.equal(stateSince(page('opening')), 1);
  assert.equal(stateSince(page('loading')), 1);
  assert.equal(stateSince(page('loaded')), 2);
  assert.equal(stateSince(page('waiting')), 3);
  assert.equal(stateSince(page('done')), null);
  assert.equal(stateSince(page('queued')), null);
});

test('a link run (Subpage Scan Start): each page keeps the page it was found on, in the record and the address', () => {
  const pages = [{ number: 1, url: 'https://a.example/post/7/', sourcePage: 2 }, { number: 2, url: 'https://a.example/post/9/', sourcePage: 3 }];
  const run = newRun({ runId: id(1), site: 'a.example', pages, settings: { ...DEFAULT_SETTINGS }, kind: 'links' }, T0);
  assert.equal(run.pages[0].sourcePage, 2);
  const record = toRecord(run);
  assert.deepEqual(record.pages.map((p) => p.sourcePage), [2, 3]);
  assert.equal(entries([record])[1].sourcePage, 3);
  assert.equal(pageAddress(record.pages[0]), 'https://a.example/post/7/ · from page 2');
  assert.equal(pageAddress({ ...record.pages[0], finalUrl: 'https://a.example/p/7' }),
    'https://a.example/post/7/ → https://a.example/p/7 · from page 2');
  assert.equal(pageAddress({ url: 'https://a.example/page/2/', finalUrl: null }), 'https://a.example/page/2/', 'a page run: no "from"');
  assert.equal(makeRun(id(2), 'a.example', 1).pages[0].sourcePage, undefined, 'a page run has none');
});

test('a scan\'s progress line says scanning', () => {
  const pages = Array.from({ length: 12 }, (_, i) => ({ number: i + 1, url: `https://a.example/page/${i + 1}/` }));
  const run = newRun({ runId: id(1), site: 'a.example', pages, settings: { ...DEFAULT_SETTINGS }, kind: 'scan' }, T0);
  ['done', 'done', 'done', 'done', 'reading'].forEach((state, i) => { run.pages[i].state = state; });
  assert.equal(progressLine(run), 'scanning page 5 of 12 · 1 open · 4 done');
});

test('a list run: each page keeps its line and site in the record, and its address says from line n', () => {
  const pages = [{ number: 1, url: 'https://a.example/x', sourceLine: 4, site: 'a.example' }];
  const run = newRun({ runId: id(1), site: 'a.example', pages, settings: { ...DEFAULT_SETTINGS }, kind: 'list' }, T0);
  const [page] = toRecord(run).pages;
  assert.equal(page.sourceLine, 4);
  assert.equal(page.site, 'a.example');
  assert.equal(pageAddress(page), 'https://a.example/x · from line 4');
  assert.equal(pageAddress({ ...page, finalUrl: 'https://a.example/y' }), 'https://a.example/x → https://a.example/y · from line 4');
});

test('stateKind: good, bad, busy or idle', () => {
  assert.equal(stateKind('done'), 'good');
  for (const state of ['timed out', 'declined', 'lost', 'failed']) assert.equal(stateKind(state), 'bad', state);
  for (const state of ['opening', 'loading', 'loaded', 'waiting', 'reading']) assert.equal(stateKind(state), 'busy', state);
  for (const state of ['queued', 'interrupted', 'canceled', 'closed by you', 'not run']) assert.equal(stateKind(state), 'idle', state);
});

test('progressParts: the shares of the progress bar', () => {
  const pages = ['done', 'done', 'failed', 'waiting', 'queued', 'queued', 'queued', 'queued'].map((state) => ({ state }));
  assert.deepEqual(progressParts({ pages }), { good: 25, bad: 12.5, busy: 12.5 });
  assert.deepEqual(progressParts({ pages: [] }), { good: 0, bad: 0, busy: 0 });
});
