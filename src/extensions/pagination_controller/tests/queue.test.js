// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The run queue (spec contract 3) without a receiver, with a fake clock: opening by slots and the delay rule,
// loading, dwell, failures, the user's controls, the skip streak, worker and Chrome restarts, and waking up.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newRun, step, nextWake, checkSettings, DEFAULT_SETTINGS } from '../lib/queue.js';
import { simulate, gapsHold, T0 } from './helpers/queue_simulator.js';

const RUN_ID = '20261111-090000-a1b2c3';

function makeRun(count, settings = {}) {
  const pages = Array.from({ length: count }, (_, i) => ({ number: i + 1, url: `https://site.example/page/${i + 1}/` }));
  return newRun({ runId: RUN_ID, site: 'site.example', pages, settings: { ...DEFAULT_SETTINGS, ...settings } }, T0);
}

// Feeds events one by one; returns the last run and every action, each tagged with its time.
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
const states = (run) => run.pages.map((p) => p.state);

test('settings: defaults, and every range is checked', () => {
  assert.deepEqual(DEFAULT_SETTINGS, {
    delayMs: 1000, tabsAtOnce: 1, loadTimeoutS: 60, useReceiver: true, dwellMs: 3000,
    idleTimeoutS: 30, statusEveryS: 10, statusTries: 3, pageTimeoutMin: 20, pauseAfterFails: 3,
  });
  assert.equal(checkSettings(DEFAULT_SETTINGS), undefined);
  for (const [name, bad] of [['delayMs', -1], ['delayMs', 3_600_001], ['tabsAtOnce', 0], ['tabsAtOnce', 11],
    ['loadTimeoutS', 4], ['dwellMs', 600_001], ['idleTimeoutS', 9], ['statusEveryS', 1], ['statusTries', 21],
    ['pageTimeoutMin', 0], ['pauseAfterFails', 101], ['tabsAtOnce', 1.5], ['delayMs', '1000'], ['useReceiver', 'yes']]) {
    assert.match(checkSettings({ ...DEFAULT_SETTINGS, [name]: bad }) ?? '', new RegExp(name), `${name} = ${bad}`);
  }
});

test('a new run lists its pages as queued, in order, with page ids', () => {
  const run = makeRun(3);
  assert.equal(run.state, 'running');
  assert.equal(run.runId, RUN_ID);
  assert.equal(run.startedAt, T0);
  assert.deepEqual(run.pages.map((p) => [p.pageId, p.index, p.number, p.state]),
    [['p1', 1, 1, 'queued'], ['p2', 2, 2, 'queued'], ['p3', 3, 3, 'queued']]);
});

test('one at a time: open, load, dwell, close, then the delay before the next', () => {
  const settings = { tabsAtOnce: 1, delayMs: 1000, dwellMs: 3000, useReceiver: false };
  const { run, log } = simulate(makeRun(3, settings), { loadMs: () => 700 });
  assert.deepEqual(states(run), ['done', 'done', 'done']);
  assert.equal(run.state, 'finished');
  assert.equal(log.maxOpen, 1);
  // page 1: opens at 0, loads at 700, closes at 3700; page 2 opens 1000 ms after that close
  assert.deepEqual(log.opens.map((o) => o.at - T0), [0, 4700, 9400]);
  assert.deepEqual(log.closes.map((c) => c.at - T0), [3700, 8400, 13100]);
  assert.deepEqual(run.pages.map((p) => p.outcome), ['opened', 'opened', 'opened']);
  assert.equal(run.endedAt, T0 + 13100);
});

test('tabs at once and the delay hold under uneven load times (spec #3, #4, logic)', () => {
  for (const tabsAtOnce of [1, 3]) {
    let seed = 7;
    const random = () => ((seed = (seed * 48271) % 2147483647) / 2147483647);
    const settings = { tabsAtOnce, delayMs: 1000, dwellMs: 2000, useReceiver: false };
    const { run, log } = simulate(makeRun(12, settings), { loadMs: () => Math.floor(random() * 5000) });
    assert.ok(run.pages.every((p) => p.state === 'done'), `tabsAtOnce ${tabsAtOnce}: ${states(run)}`);
    assert.ok(log.maxOpen <= tabsAtOnce, `max open ${log.maxOpen}`);
    if (tabsAtOnce > 1) assert.equal(log.maxOpen, tabsAtOnce, 'the slots are used');
    assert.equal(gapsHold(log, 1000), '');
    assert.deepEqual(log.opens.map((o) => o.pageId), run.pages.map((p) => p.pageId), 'pages open in order');
  }
});

test('a delay of 0 still opens one page per tick, and nextWake says "now"', () => {
  let run = makeRun(3, { tabsAtOnce: 3, delayMs: 0, useReceiver: false });
  let result = step(run, { type: 'tick' }, T0);
  assert.equal(result.actions.filter((a) => a.type === 'openTab').length, 1);
  assert.equal(nextWake(result.run), T0);
  result = step(result.run, { type: 'tick' }, T0);
  assert.equal(result.actions.filter((a) => a.type === 'openTab').length, 1);
});

test('a page that never loads fails at the load timeout and its tab closes', () => {
  const settings = { loadTimeoutS: 60, useReceiver: false, pauseAfterFails: 0 };
  let { run, actions } = feedEvents(makeRun(2, settings), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0 + 10],
  ]);
  assert.equal(nextWake(run), T0 + 60_000);
  ({ run, actions } = feedEvents(run, [[{ type: 'tick' }, T0 + 59_999]]));
  assert.equal(pageOf(run, 'p1').state, 'loading');
  ({ run, actions } = feedEvents(run, [[{ type: 'tick' }, T0 + 60_000]]));
  assert.equal(pageOf(run, 'p1').state, 'failed');
  assert.match(pageOf(run, 'p1').message, /60 s/);
  assert.deepEqual(actions.filter((a) => a.type === 'closeTab').map((a) => a.tabId), [5]);
});

test('a network error fails the page at once', () => {
  const { run, actions } = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'navError', tabId: 5, error: 'net::ERR_NAME_NOT_RESOLVED' }, T0 + 300],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'failed');
  assert.equal(pageOf(run, 'p1').message, 'net::ERR_NAME_NOT_RESOLVED');
  assert.ok(actions.some((a) => a.type === 'closeTab' && a.tabId === 5));
  assert.equal(run.state, 'finished');
});

test('Chrome not opening a tab fails the page', () => {
  const { run } = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabFailed', pageId: 'p1', error: 'No current window' }, T0 + 5],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'failed');
  assert.match(pageOf(run, 'p1').message, /No current window/);
});

test('a load event for about:blank or for a tab we don\'t know changes nothing', () => {
  const start = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
  ]).run;
  for (const event of [{ type: 'tabLoaded', tabId: 5, url: 'about:blank' }, { type: 'tabLoaded', tabId: 6, url: 'https://x.example/' },
    { type: 'tabRemoved', tabId: 6 }, { type: 'navError', tabId: 6, error: 'x' }, { type: 'nonsense' }]) {
    const { run, actions } = step(start, event, T0 + 100);
    assert.deepEqual(run, start, JSON.stringify(event));
    assert.deepEqual(actions, []);
  }
});

test('a redirect is kept as the final address', () => {
  const { run } = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/' }, T0 + 300],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'loaded');
  assert.equal(pageOf(run, 'p1').finalUrl, 'https://site.example/');
});

test('the user closing a page tab: closed by you, no closeTab, and the run goes on', () => {
  const { run, actions } = feedEvents(makeRun(2, { useReceiver: false, delayMs: 1000 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabRemoved', tabId: 5 }, T0 + 2000],
    [{ type: 'tick' }, T0 + 3000],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'closed by you');
  assert.ok(!actions.some((a) => a.type === 'closeTab'));
  assert.equal(pageOf(run, 'p2').state, 'opening');
});

test('pause opens nothing new, open pages finish; resume goes on', () => {
  let { run } = feedEvents(makeRun(3, { useReceiver: false, dwellMs: 1000, delayMs: 0 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'pause' }, T0 + 100],
    [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/page/1/' }, T0 + 200],
    [{ type: 'tick' }, T0 + 1200],
  ]);
  assert.equal(run.state, 'paused');
  assert.deepEqual(states(run), ['done', 'queued', 'queued']);
  assert.equal(nextWake(run), null, 'nothing to wake for while paused with nothing open');
  ({ run } = feedEvents(run, [[{ type: 'resume' }, T0 + 5000]]));
  assert.equal(run.state, 'running');
  assert.equal(pageOf(run, 'p2').state, 'opening');
});

test('stop cancels open pages, closes their tabs, and marks the rest not run', () => {
  const { run, actions } = feedEvents(makeRun(3, { useReceiver: false, tabsAtOnce: 2, delayMs: 0 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tick' }, T0],
    [{ type: 'stop' }, T0 + 100],
  ]);
  assert.equal(run.state, 'stopped');
  assert.equal(run.endedAt, T0 + 100);
  assert.deepEqual(states(run), ['canceled', 'canceled', 'not run']);
  assert.deepEqual(actions.filter((a) => a.type === 'closeTab').map((a) => a.tabId), [5]);
});

test('a tab that arrives after its page was stopped is closed at once', () => {
  const { actions } = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'stop' }, T0 + 10],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 9 }, T0 + 20],
  ]);
  assert.deepEqual(actions.filter((a) => a.type === 'closeTab').map((a) => [a.tabId, a.at]), [[9, T0 + 20]]);
});

test('three skipped pages in a row pause the run; done resets the count; resume starts it over', () => {
  const settings = { useReceiver: false, pauseAfterFails: 3, delayMs: 0, dwellMs: 0 };
  const fail = (pageId, tabId, at) => [
    [{ type: 'tick' }, at], [{ type: 'tabCreated', pageId, tabId }, at], [{ type: 'navError', tabId, error: 'net::ERR_FAILED' }, at],
  ];
  const ok = (pageId, tabId, at) => [
    [{ type: 'tick' }, at], [{ type: 'tabCreated', pageId, tabId }, at],
    [{ type: 'tabLoaded', tabId, url: 'https://site.example/' }, at],
  ];
  let { run } = feedEvents(makeRun(8, settings), [
    ...fail('p1', 1, T0), ...fail('p2', 2, T0 + 1), ...ok('p3', 3, T0 + 2), ...fail('p4', 4, T0 + 3),
    ...fail('p5', 5, T0 + 4), ...fail('p6', 6, T0 + 5), [{ type: 'tick' }, T0 + 6],
  ]);
  assert.deepEqual(states(run).slice(0, 7), ['failed', 'failed', 'done', 'failed', 'failed', 'failed', 'queued']);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /3 pages in a row/);
  ({ run } = feedEvents(run, [[{ type: 'resume' }, T0 + 10], ...fail('p7', 7, T0 + 11), [{ type: 'tick' }, T0 + 12]]));
  assert.equal(run.state, 'running', 'one more failure after resume does not pause again');
  assert.equal(run.note, '');
});

test('pauseAfterFails 0 never pauses', () => {
  const { run } = simulate(makeRun(5, { useReceiver: false, pauseAfterFails: 0, delayMs: 0 }), {
    onTab: (action, tabId, now) => [{ at: now + 10, event: { type: 'navError', tabId, error: 'net::ERR_FAILED' } }],
  });
  assert.deepEqual(states(run), ['failed', 'failed', 'failed', 'failed', 'failed']);
  assert.equal(run.state, 'finished');
});

test('Chrome restarting pauses the run; open pages are interrupted and run again first', () => {
  let { run, actions } = feedEvents(makeRun(3, { useReceiver: false, tabsAtOnce: 2, delayMs: 0 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p2', tabId: 6 }, T0],
    [{ type: 'chromeStarted' }, T0 + 60_000],
  ]);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /Chrome was closed/);
  assert.deepEqual(states(run), ['interrupted', 'interrupted', 'queued']);
  assert.ok(!actions.some((a) => a.type === 'closeTab'), 'Chrome\'s restored tabs are left alone');
  ({ run, actions } = feedEvents(run, [[{ type: 'resume' }, T0 + 70_000], [{ type: 'tick' }, T0 + 70_000]]));
  assert.deepEqual(actions.filter((a) => a.type === 'openTab').map((a) => a.pageId), ['p1', 'p2']);
});

test('a worker restart that finds a page\'s tab gone treats it as closed by you', () => {
  const { run } = feedEvents(makeRun(1, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabRemoved', tabId: 5 }, T0 + 40_000], // background.js sends this when chrome.tabs.get fails
  ]);
  assert.equal(pageOf(run, 'p1').state, 'closed by you');
});

test('a window closing with the run\'s tabs pauses the run; its pages are interrupted, not closed by you', () => {
  let { run, actions } = feedEvents(makeRun(4, { useReceiver: false, tabsAtOnce: 2, delayMs: 0 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p2', tabId: 6 }, T0],
    [{ type: 'tabRemoved', tabId: 5, windowClosing: true }, T0 + 9000],
    [{ type: 'tabRemoved', tabId: 6, windowClosing: true }, T0 + 9000],
    [{ type: 'tick' }, T0 + 20_000],
  ]);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /window/);
  assert.deepEqual(states(run), ['interrupted', 'interrupted', 'queued', 'queued']);
  assert.equal(run.skipStreak, 0, 'not a skip');
  assert.ok(!actions.some((a) => a.type === 'openTab' && a.at > T0), 'nothing opens into a closing window');
  ({ run, actions } = feedEvents(run, [[{ type: 'resume' }, T0 + 30_000], [{ type: 'tick' }, T0 + 30_000]]));
  assert.deepEqual(actions.filter((a) => a.type === 'openTab').map((a) => a.pageId), ['p1', 'p2']);
});

test('no window to open a page in: the run pauses and the page waits at the front', () => {
  let { run } = feedEvents(makeRun(3, { useReceiver: false }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabFailed', pageId: 'p1', error: 'No current window', noWindow: true }, T0],
    [{ type: 'tick' }, T0 + 60_000],
  ]);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /window/);
  assert.deepEqual(states(run), ['interrupted', 'queued', 'queued']);
  assert.equal(run.skipStreak, 0);
  const { actions } = feedEvents(run, [[{ type: 'resume' }, T0 + 70_000], [{ type: 'tick' }, T0 + 70_000]]);
  assert.deepEqual(actions.filter((a) => a.type === 'openTab').map((a) => a.pageId), ['p1']);
});

test('nextWake is the earliest deadline, and a tick does what is due exactly once', () => {
  let { run } = feedEvents(makeRun(3, { useReceiver: false, tabsAtOnce: 2, delayMs: 5000, dwellMs: 2000 }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/page/1/' }, T0 + 1000],
  ]);
  assert.equal(nextWake(run), T0 + 3000, 'the dwell ends before the next open is allowed');
  const late = T0 + 9000; // a worker that slept through both deadlines
  const first = step(run, { type: 'tick' }, late);
  // The close happens now, so the next open waits a full delay after it: late work never shortens a delay.
  assert.deepEqual(first.actions.map((a) => a.type), ['closeTab']);
  const again = step(first.run, { type: 'tick' }, late);
  assert.deepEqual(again.actions, []);
  assert.equal(nextWake(again.run), late + 5000);
});

test('step never changes the run it is given', () => {
  const run = makeRun(2, { useReceiver: false });
  const copy = structuredClone(run);
  step(run, { type: 'tick' }, T0);
  step(run, { type: 'stop' }, T0);
  assert.deepEqual(run, copy);
});

test('a finished or stopped run ignores everything', () => {
  const { run } = feedEvents(makeRun(1, { useReceiver: false }), [[{ type: 'stop' }, T0]]);
  for (const event of [{ type: 'tick' }, { type: 'resume' }, { type: 'pause' }, { type: 'chromeStarted' }]) {
    assert.deepEqual(step(run, event, T0 + 1).run, run);
  }
  assert.equal(nextWake(run), null);
});

test('never crawls: the addresses opened are exactly the ticked list, each once, whatever the pages do (spec #11, logic)', () => {
  const ticked = [2, 5, 6, 9, 31].map((n) => ({ number: n, url: `https://site.example/page/${n}/` }));
  const run = newRun({ runId: RUN_ID, site: 'site.example', pages: ticked,
    settings: { ...DEFAULT_SETTINGS, useReceiver: false, tabsAtOnce: 3, delayMs: 0 } }, T0);
  const { run: after, log } = simulate(run, {
    onTab: (action, tabId, now) => {
      if (action.url.endsWith('/5/')) return [{ at: now + 300, event: { type: 'navError', tabId, error: 'net::ERR_CONNECTION_REFUSED' } }];
      if (action.url.endsWith('/6/')) return [{ at: now + 300, event: { type: 'tabLoaded', tabId, url: 'https://site.example/page/7/' } }];
      if (action.url.endsWith('/9/')) return []; // never loads: the load timeout
      return null;
    },
  });
  assert.equal(after.state, 'finished');
  assert.deepEqual(log.opens.map((o) => o.url).sort(), ticked.map((p) => p.url).sort(), 'no page beyond the list, none twice');
  assert.equal(after.pages.find((p) => p.number === 6).finalUrl, 'https://site.example/page/7/', 'a redirect is noted, not followed up');
});
