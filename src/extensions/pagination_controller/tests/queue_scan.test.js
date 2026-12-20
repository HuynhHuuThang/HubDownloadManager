// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Subpage Scan spec, contract 1–2: a scan run is a queue run with kind 'scan'. A page is read for links
// (readLinks) instead of getting go or a dwell; Real tab mode reads it in its tab after it loads, Background mode
// fetches it with no tab. The rest (slots, delay, timeouts, pause, stop, restarts) is v0.1's, checked here only
// where a scan differs.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newRun, step, nextWake, DEFAULT_SETTINGS } from '../lib/queue.js';
import { T0 } from './helpers/queue_simulator.js';

const RUN_ID = '20261122-090000-a1b2c3';

function makeScan(count, scanMode, settings = {}) {
  const pages = Array.from({ length: count }, (_, i) => ({ number: i + 1, url: `https://test.com/page/${i + 1}/` }));
  return newRun({
    runId: RUN_ID, site: 'test.com', pages, kind: 'scan', scanMode,
    settings: { ...DEFAULT_SETTINGS, ...settings }, receiver: { version: 1 },
  }, T0);
}

function feedEvents(run, events) {
  const actions = [];
  for (const [event, now] of events) {
    const result = step(run, event, now);
    run = result.run;
    actions.push(...result.actions.map((a) => ({ ...a, at: now })));
  }
  return { run, actions };
}

const pageOf = (run, pageId) => run.pages.find((p) => p.pageId === pageId);
const types = (actions) => actions.map((a) => a.type);

test('a scan run never has a receiver, whatever it was given', () => {
  const run = makeScan(2, 'tab');
  assert.equal(run.kind, 'scan');
  assert.equal(run.scanMode, 'tab');
  assert.equal(run.receiver, null);
  assert.match(run.receiverNote, /scan/);
  assert.equal(newRun({ runId: RUN_ID, site: 's', pages: [], settings: DEFAULT_SETTINGS }, T0).kind, 'pages');
});

test('Real tab: open, load, readLinks in that tab, scanned → done, tab closed', () => {
  const { run, actions } = feedEvents(makeScan(1, 'tab'), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 7 }, T0 + 10],
    [{ type: 'tabLoaded', tabId: 7, url: 'https://test.com/page/1/' }, T0 + 500],
    [{ type: 'scanned', pageId: 'p1', found: 40, added: 12, removed: 3 }, T0 + 600],
  ]);
  assert.deepEqual(types(actions), ['openTab', 'readLinks', 'closeTab']);
  assert.deepEqual(actions[1], { type: 'readLinks', pageId: 'p1', tabId: 7, url: 'https://test.com/page/1/', at: T0 + 500 });
  const page = pageOf(run, 'p1');
  assert.equal(page.state, 'done');
  assert.equal(page.outcome, 'scanned');
  assert.equal(page.message, '40 links found, 12 new, 3 removed as repeated');
  assert.equal(run.state, 'finished');
  assert.ok(!actions.some((a) => a.type === 'send'), 'a scan sends nothing');
});

test('Background: readLinks with fetch and no tab; it takes a slot; the delay counts from its end', () => {
  const settings = { tabsAtOnce: 1, delayMs: 1000 };
  let { run, actions } = feedEvents(makeScan(2, 'fetch', settings), [[{ type: 'tick' }, T0]]);
  assert.deepEqual(actions.map(({ at, ...a }) => a), [{ type: 'readLinks', pageId: 'p1', url: 'https://test.com/page/1/', fetch: true }]);
  assert.equal(pageOf(run, 'p1').state, 'reading');
  assert.equal(pageOf(run, 'p1').tabId, null);
  // the slot is taken: nothing more opens while p1 reads
  ({ run, actions } = feedEvents(run, [[{ type: 'tick' }, T0 + 5000]]));
  assert.deepEqual(actions, []);
  ({ run, actions } = feedEvents(run, [[{ type: 'scanned', pageId: 'p1', found: 3, added: 3, removed: 0 }, T0 + 6000]]));
  assert.deepEqual(actions, [], 'no tab to close, and the delay starts now');
  assert.equal(nextWake(run), T0 + 7000);
  ({ run, actions } = feedEvents(run, [[{ type: 'tick' }, T0 + 7000]]));
  assert.deepEqual(types(actions), ['readLinks']);
  assert.equal(actions[0].pageId, 'p2');
});

test('Background: tabsAtOnce reads that many pages at once', () => {
  const { run, actions } = feedEvents(makeScan(5, 'fetch', { tabsAtOnce: 3, delayMs: 0 }), [
    [{ type: 'tick' }, T0], [{ type: 'tick' }, T0], [{ type: 'tick' }, T0], [{ type: 'tick' }, T0],
  ]);
  assert.equal(actions.length, 3);
  assert.equal(run.pages.filter((p) => p.state === 'reading').length, 3);
});

test('a read that fails or takes too long fails the page, and failures count toward pauseAfterFails', () => {
  let { run, actions } = feedEvents(makeScan(4, 'fetch', { delayMs: 0, loadTimeoutS: 10, pauseAfterFails: 3 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'scanFailed', pageId: 'p1', error: 'HTTP 404' }, T0 + 100],
    [{ type: 'tick' }, T0 + 100],
    [{ type: 'scanFailed', pageId: 'p2', error: 'not HTML (image/png)' }, T0 + 200],
    [{ type: 'tick' }, T0 + 200],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'failed');
  assert.equal(pageOf(run, 'p1').message, 'HTTP 404');
  assert.equal(pageOf(run, 'p3').state, 'reading');
  ({ run } = feedEvents(run, [[{ type: 'tick' }, T0 + 200 + 10_000]]));
  assert.equal(pageOf(run, 'p3').state, 'failed');
  assert.match(pageOf(run, 'p3').message, /not read within 10 s/);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /3 pages in a row/);
});

test('Real tab: a read that takes too long fails the page and closes its tab', () => {
  const { run, actions } = feedEvents(makeScan(1, 'tab', { loadTimeoutS: 10 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 7 }, T0],
    [{ type: 'tabLoaded', tabId: 7, url: 'https://test.com/page/1/' }, T0 + 1000],
    [{ type: 'tick' }, T0 + 11_000],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'failed');
  assert.deepEqual(types(actions), ['openTab', 'readLinks', 'closeTab']);
});

test('scanned or scanFailed for a page that is not reading changes nothing', () => {
  const start = feedEvents(makeScan(2, 'fetch'), [[{ type: 'tick' }, T0]]).run;
  for (const event of [
    { type: 'scanned', pageId: 'p2', found: 1, added: 1, removed: 0 },
    { type: 'scanFailed', pageId: 'p2', error: 'x' },
    { type: 'scanned', pageId: 'nope', found: 1, added: 1, removed: 0 },
  ]) {
    const { run, actions } = step(start, event, T0 + 1);
    assert.deepEqual(run.pages, start.pages, event.type);
    assert.deepEqual(actions, []);
  }
});

test('the user closing a scanned tab while it is read: closed by you', () => {
  const { run } = feedEvents(makeScan(1, 'tab'), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 7 }, T0],
    [{ type: 'tabLoaded', tabId: 7, url: 'https://test.com/page/1/' }, T0 + 100],
    [{ type: 'tabRemoved', tabId: 7 }, T0 + 200],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'closed by you');
});

test('stop: pages being read are canceled, the rest not run; nothing is sent', () => {
  const { run, actions } = feedEvents(makeScan(3, 'fetch', { tabsAtOnce: 2, delayMs: 0 }), [
    [{ type: 'tick' }, T0], [{ type: 'tick' }, T0],
    [{ type: 'stop' }, T0 + 50],
  ]);
  assert.deepEqual(run.pages.map((p) => p.state), ['canceled', 'canceled', 'not run']);
  assert.ok(!actions.some((a) => a.type === 'send'));
});

test('Chrome restarting during a read: the page is interrupted and read again first on Resume', () => {
  let { run } = feedEvents(makeScan(2, 'fetch', { delayMs: 0 }), [[{ type: 'tick' }, T0], [{ type: 'chromeStarted' }, T0 + 10]]);
  assert.equal(run.state, 'paused');
  assert.equal(pageOf(run, 'p1').state, 'interrupted');
  const { actions } = feedEvents(run, [[{ type: 'resume' }, T0 + 20]]);
  assert.equal(actions[0].type, 'readLinks');
  assert.equal(actions[0].pageId, 'p1');
});

test('a page run (kind pages) is unchanged: loaded pages still get go', () => {
  const pages = [{ number: 1, url: 'https://test.com/page/1/' }];
  const run = newRun({ runId: RUN_ID, site: 'test.com', pages, settings: DEFAULT_SETTINGS, receiver: { version: 1 } }, T0);
  const { actions } = feedEvents(run, [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 7 }, T0],
    [{ type: 'tabLoaded', tabId: 7, url: 'https://test.com/page/1/' }, T0 + 100],
  ]);
  assert.deepEqual(types(actions), ['openTab', 'send']);
  assert.equal(actions[1].message.type, 'go');
});

test('refetch: a new worker fetches again the Background pages its old worker was reading, with a fresh timeout', () => {
  let { run } = feedEvents(makeScan(3, 'fetch', { tabsAtOnce: 2, delayMs: 0, loadTimeoutS: 10 }), [
    [{ type: 'tick' }, T0], [{ type: 'tick' }, T0],
  ]);
  assert.deepEqual(run.pages.map((p) => p.state), ['reading', 'reading', 'queued']);
  // 9 s later the old worker is gone; its fetches died with it
  const { run: after, actions } = feedEvents(run, [[{ type: 'refetch', pageIds: ['p1', 'p2', 'p3', 'nope'] }, T0 + 9000]]);
  assert.deepEqual(actions.map(({ at, ...a }) => a), [
    { type: 'readLinks', pageId: 'p1', url: 'https://test.com/page/1/', fetch: true },
    { type: 'readLinks', pageId: 'p2', url: 'https://test.com/page/2/', fetch: true },
  ], 'only pages being read; p3 is still queued');
  assert.equal(pageOf(after, 'p1').deadline, T0 + 9000 + 10_000, 'not timed out at T0 + 10 s');
  ({ run } = feedEvents(after, [[{ type: 'tick' }, T0 + 12_000]]));
  assert.equal(pageOf(run, 'p1').state, 'reading');
});

test('refetch changes nothing in a Real tab scan or a page run (their pages have tabs)', () => {
  const tabScan = feedEvents(makeScan(1, 'tab'), [[{ type: 'tick' }, T0], [{ type: 'tabCreated', pageId: 'p1', tabId: 7 },
    T0], [{ type: 'tabLoaded', tabId: 7, url: 'https://test.com/page/1/' }, T0 + 100]]).run;
  const { run, actions } = step(tabScan, { type: 'refetch', pageIds: ['p1'] }, T0 + 200);
  assert.deepEqual(actions, []);
  assert.deepEqual(run.pages, tabScan.pages);
});
