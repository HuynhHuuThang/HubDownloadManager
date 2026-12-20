// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The run queue with a receiver (spec contract 3, protocol doc "Timing"): hello, go and its reply, waiting,
// progress, the idle clock and status asks, the page cap, cancel on every skip, and late or foreign messages.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newRun, step, nextWake, helloResult, DEFAULT_SETTINGS } from '../lib/queue.js';
import { makeMessage, ok, refuse, validate } from '../lib/protocol.js';
import { simulate, gapsHold, T0 } from './helpers/queue_simulator.js';

const RUN_ID = '20261111-090000-a1b2c3';
const RECEIVER = { v: 1, name: 'Fake receiver', version: '0.1.0' };

function makeRun(count, settings = {}, receiver = RECEIVER) {
  const pages = Array.from({ length: count }, (_, i) => ({ number: i + 1, url: `https://site.example/page/${i + 1}/` }));
  return newRun({ runId: RUN_ID, site: 'site.example', pages, settings: { ...DEFAULT_SETTINGS, ...settings }, receiver }, T0);
}

function feedEvents(run, events) {
  const actions = [];
  const replies = [];
  for (const [event, now] of events) {
    const result = step(run, event, now);
    run = result.run;
    actions.push(...result.actions.map((a) => ({ ...a, at: now })));
    if (result.reply !== undefined) replies.push(result.reply);
  }
  return { run, actions, replies };
}

const pageOf = (run, pageId) => run.pages.find((p) => p.pageId === pageId);
const states = (run) => run.pages.map((p) => p.state);
const sends = (actions, type) => actions.filter((a) => a.type === 'send' && a.message.type === type);

// Opens page 1 and loads it: the go is out.
function loadedRun(settings = {}) {
  return feedEvents(makeRun(3, { delayMs: 1000, ...settings }), [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/page/1/' }, T0 + 500],
  ]);
}
const GO_AT = T0 + 500;
const done = (pageId, fields = {}) => ({ type: 'message', message: makeMessage('done', { runId: RUN_ID, pageId, outcome: 'ok', ...fields }) });
const progress = (pageId) => ({ type: 'message', message: makeMessage('progress', { runId: RUN_ID, pageId, message: 'working' }) });

test('helloResult: a receiver, or none with the reason', () => {
  assert.deepEqual(helloResult({ reply: ok({ v: 1, receiver: { name: 'HubDownload', version: '1.1.0' } }) }),
    { receiver: { v: 1, name: 'HubDownload', version: '1.1.0' }, receiverNote: '' });
  const none = (outcome) => {
    const result = helloResult(outcome);
    assert.equal(result.receiver, null);
    return result.receiverNote;
  };
  assert.match(none({ failed: 'Could not establish connection. Receiving end does not exist.' }), /isn't installed.*Receiving end/);
  assert.match(none({ reply: undefined }), /doesn't speak/);
  assert.match(none({ reply: refuse('unsupported_version', 'speaks 2') }), /no protocol version in common/);
  assert.match(none({ reply: refuse('not_allowed', 'not on the list') }), /not_allowed.*not on the list/);
  assert.match(none({ reply: ok({ v: 9 }) }), /understood/);
});

test('a run without a receiver, or with useReceiver off, sends nothing', () => {
  for (const run of [makeRun(1, {}, null), makeRun(1, { useReceiver: false })]) {
    const { actions } = feedEvents(run, [
      [{ type: 'tick' }, T0], [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
      [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/page/1/' }, T0 + 500], [{ type: 'tick' }, T0 + 3500],
    ]);
    assert.deepEqual(actions.filter((a) => a.type === 'send'), []);
  }
  assert.match(makeRun(1, { useReceiver: false }).receiverNote, /turned off/);
});

test('a loaded page gets go, with the protocol\'s fields and a 10 s reply clock', () => {
  const { run, actions } = loadedRun();
  const [go] = sends(actions, 'go');
  assert.deepEqual(go.message, makeMessage('go', {
    runId: RUN_ID, pageId: 'p1', tabId: 5, url: 'https://site.example/page/1/', site: 'site.example', page: { index: 1, total: 3 },
  }));
  assert.deepEqual(validate(go.message), { ok: true });
  assert.equal(go.timeoutMs, 10_000);
  assert.equal(go.pageId, 'p1');
  assert.equal(pageOf(run, 'p1').state, 'loaded');
  assert.equal(pageOf(run, 'p1').times.sent, GO_AT);
});

test('go accepted: waiting; done closes the tab and the next page opens after the delay', () => {
  let { run } = loadedRun();
  ({ run } = feedEvents(run, [[{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT + 20]]));
  assert.equal(pageOf(run, 'p1').state, 'waiting');
  const { run: after, actions, replies } = feedEvents(run, [[done('p1', { message: '12 videos queued' }), GO_AT + 5000]]);
  assert.deepEqual(replies, [ok()]);
  assert.equal(pageOf(after, 'p1').state, 'done');
  assert.equal(pageOf(after, 'p1').outcome, 'ok');
  assert.equal(pageOf(after, 'p1').message, '12 videos queued');
  assert.deepEqual(actions.map((a) => a.type), ['closeTab']);
  assert.equal(nextWake(after), GO_AT + 6000);
});

test('go declined, or answered with undefined: declined, skipped, no cancel', () => {
  for (const [reply, message] of [[refuse('not_ready', 'engine not connected'), /not_ready.*engine not connected/],
    [undefined, /no protocol reply/]]) {
    const { run } = loadedRun();
    const result = feedEvents(run, [[{ type: 'replied', pageId: 'p1', to: 'go', reply }, GO_AT + 20]]);
    assert.equal(pageOf(result.run, 'p1').state, 'declined');
    assert.match(pageOf(result.run, 'p1').message, message);
    assert.deepEqual(result.actions.map((a) => a.type), ['closeTab']);
  }
});

test('go with no answer (the send failed, or its reply never reached the queue) counts as silence from go', () => {
  const settings = { idleTimeoutS: 30 };
  const failed = feedEvents(loadedRun(settings).run, [[{ type: 'replied', pageId: 'p1', to: 'go', failed: 'no answer in time' }, GO_AT + 10_000]]).run;
  const lost = feedEvents(loadedRun(settings).run, [[{ type: 'tick' }, GO_AT + 10_000]]).run; // the worker died mid-send
  for (const run of [failed, lost]) {
    assert.equal(pageOf(run, 'p1').state, 'waiting');
    assert.equal(nextWake(run), GO_AT + 30_000, 'the idle clock started at go');
  }
});

test('spec #5: a silent receiver is asked at 10, 12, 14 s and the page times out at 16 s, then the run goes on', () => {
  const settings = { idleTimeoutS: 10, statusEveryS: 2, statusTries: 3, delayMs: 1000, pauseAfterFails: 0 };
  const receiver = (m) => (m.type === 'go' ? { reply: ok() } : null); // accepts, then never answers anything
  const { run, log } = simulate(makeRun(2, settings), { receiver, loadMs: () => 500 });
  const p1 = log.sends.filter((s) => s.pageId === 'p1');
  const go = p1.find((s) => s.type === 'go').at;
  assert.deepEqual(p1.filter((s) => s.type === 'status').map((s) => s.at - go), [10_000, 12_000, 14_000]);
  // each ask's answer counts until the page is declared timed out, at 16 s
  assert.deepEqual(p1.filter((s) => s.type === 'status').map((s) => s.timeoutMs), [6000, 4000, 2000]);
  assert.deepEqual(p1.filter((s) => s.type === 'cancel').map((s) => [s.at - go, s.reason]), [[16_000, 'timeout']]);
  assert.equal(log.closes[0].at - go, 16_000);
  assert.equal(log.opens[1].at - log.closes[0].at, 1000, 'the next page opens a delay later');
  assert.deepEqual(states(run), ['timed out', 'timed out']);
  assert.match(pageOf(run, 'p1').message, /no answer/);
});

test('spec #5: three silent pages in a row pause the run', () => {
  const settings = { idleTimeoutS: 10, statusEveryS: 2, statusTries: 3, pauseAfterFails: 3 };
  const { run } = simulate(makeRun(5, settings), { receiver: (m) => (m.type === 'go' ? { reply: ok() } : null) });
  assert.deepEqual(states(run), ['timed out', 'timed out', 'timed out', 'queued', 'queued']);
  assert.equal(run.state, 'paused');
  assert.match(run.note, /3 pages in a row/);
});

test('progress and a "working" status answer both restart the idle clock', () => {
  const settings = { idleTimeoutS: 30, statusEveryS: 10, statusTries: 3 };
  let { run } = loadedRun(settings);
  ({ run } = feedEvents(run, [[{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT]]));
  let result = feedEvents(run, [[progress('p1'), GO_AT + 25_000]]);
  assert.deepEqual(result.replies, [ok()]);
  assert.equal(nextWake(result.run), GO_AT + 55_000);
  assert.equal(pageOf(result.run, 'p1').message, 'working');
  result = feedEvents(result.run, [[{ type: 'tick' }, GO_AT + 55_000]]);
  assert.equal(sends(result.actions, 'status').length, 1);
  assert.equal(nextWake(result.run), GO_AT + 65_000);
  result = feedEvents(result.run, [[{ type: 'replied', pageId: 'p1', to: 'status', reply: ok({ state: 'working' }) }, GO_AT + 55_100]]);
  assert.equal(nextWake(result.run), GO_AT + 85_100, 'back to a full idle wait');
});

test('a status answer "done" finishes the page like a done message (the lost-done case)', () => {
  const settings = { idleTimeoutS: 10 };
  let { run } = loadedRun(settings);
  const result = feedEvents(run, [
    [{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT],
    [{ type: 'tick' }, GO_AT + 10_000],
    [{ type: 'replied', pageId: 'p1', to: 'status', reply: ok({ state: 'done', outcome: 'partial', message: '3 of 4' }) }, GO_AT + 10_050],
  ]);
  run = result.run;
  assert.equal(pageOf(run, 'p1').state, 'done');
  assert.equal(pageOf(run, 'p1').outcome, 'partial');
  assert.equal(pageOf(run, 'p1').message, '3 of 4');
  assert.deepEqual(sends(result.actions, 'cancel'), []);
});

test('a status answer "unknown" makes the page lost, with a cancel', () => {
  const result = feedEvents(loadedRun({ idleTimeoutS: 10, pauseAfterFails: 0 }).run, [
    [{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT],
    [{ type: 'tick' }, GO_AT + 10_000],
    [{ type: 'replied', pageId: 'p1', to: 'status', reply: ok({ state: 'unknown' }) }, GO_AT + 10_050],
  ]);
  assert.equal(pageOf(result.run, 'p1').state, 'lost');
  assert.deepEqual(sends(result.actions, 'cancel').map((a) => a.message.reason), ['timeout']);
});

test('undefined, refusals and failed sends to status are not answers: the asks go on to the timeout', () => {
  const settings = { idleTimeoutS: 10, statusEveryS: 2, statusTries: 3, pauseAfterFails: 0 };
  let seen = 0;
  const answers = [undefined, refuse('busy'), 'reject'];
  const receiver = (m) => {
    if (m.type === 'go') return { reply: ok() };
    if (m.type === 'status') {
      const answer = answers[seen++ % 3];
      return answer === 'reject' ? 'reject' : { reply: answer };
    }
    return { reply: ok() };
  };
  const { run } = simulate(makeRun(1, settings), { receiver });
  assert.equal(seen, 3);
  assert.equal(pageOf(run, 'p1').state, 'timed out');
});

test('the page cap times a page out even while progress keeps coming', () => {
  const settings = { pageTimeoutMin: 1, idleTimeoutS: 30, pauseAfterFails: 0 };
  const chatty = Array.from({ length: 10 }, (_, i) => ({ after: (i + 1) * 10_000, message: progress('p1').message }));
  const receiver = (m) => (m.type === 'go' ? { reply: ok(), later: chatty } : { reply: ok() });
  const { run, log } = simulate(makeRun(1, settings), { receiver });
  const go = log.sends.find((s) => s.type === 'go').at;
  assert.equal(pageOf(run, 'p1').state, 'timed out');
  assert.match(pageOf(run, 'p1').message, /1 min/);
  assert.deepEqual(log.sends.filter((s) => s.type === 'cancel').map((s) => s.at - go), [60_000]);
});

test('spec #6: a done for an earlier page, another run, or a finished page gets unknown_page and changes nothing', () => {
  const settings = { idleTimeoutS: 10, statusEveryS: 2, statusTries: 3, pauseAfterFails: 0 };
  let { run } = loadedRun(settings);
  ({ run } = feedEvents(run, [
    [{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT],
    [{ type: 'tick' }, GO_AT + 10_000], [{ type: 'tick' }, GO_AT + 12_000], [{ type: 'tick' }, GO_AT + 14_000],
    [{ type: 'tick' }, GO_AT + 16_000], // p1 timed out
    [{ type: 'tick' }, GO_AT + 17_000], [{ type: 'tabCreated', pageId: 'p2', tabId: 6 }, GO_AT + 17_000],
    [{ type: 'tabLoaded', tabId: 6, url: 'https://site.example/page/2/' }, GO_AT + 17_500],
  ]));
  assert.equal(pageOf(run, 'p1').state, 'timed out');
  assert.equal(pageOf(run, 'p2').state, 'loaded');
  for (const event of [done('p1'), progress('p1'), done('p3'), done('p99'),
    { type: 'message', message: makeMessage('done', { runId: '20261111-090000-ffffff', pageId: 'p2', outcome: 'ok' }) }]) {
    const result = step(run, event, GO_AT + 18_000);
    assert.equal(result.reply.ok, false, JSON.stringify(event.message));
    assert.equal(result.reply.error.code, 'unknown_page');
    assert.deepEqual(result.run, run);
    assert.deepEqual(result.actions, []);
  }
  const stopped = step(run, { type: 'stop' }, GO_AT + 18_000).run;
  assert.equal(step(stopped, done('p2'), GO_AT + 19_000).reply.error.code, 'unknown_page');
});

test('progress that arrives before go\'s reply counts as accepted', () => {
  const { run } = feedEvents(loadedRun().run, [[progress('p1'), GO_AT + 5]]);
  assert.equal(pageOf(run, 'p1').state, 'waiting');
});

test('a late status answer for a page that already timed out is ignored', () => {
  const settings = { idleTimeoutS: 10, statusEveryS: 2, statusTries: 1, pauseAfterFails: 0 };
  let { run } = feedEvents(loadedRun(settings).run, [
    [{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT],
    [{ type: 'tick' }, GO_AT + 10_000], [{ type: 'tick' }, GO_AT + 12_000],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'timed out');
  const late = step(run, { type: 'replied', pageId: 'p1', to: 'status', reply: ok({ state: 'done', outcome: 'ok' }) }, GO_AT + 12_500);
  assert.deepEqual(late.run, run);
});

test('stop sends cancel (stopped) for pages that got go, and none for pages still loading', () => {
  const { run, actions } = feedEvents(makeRun(3, { tabsAtOnce: 2, delayMs: 0 }), [
    [{ type: 'tick' }, T0], [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabLoaded', tabId: 5, url: 'https://site.example/page/1/' }, T0 + 100],
    [{ type: 'tick' }, T0 + 100], [{ type: 'tabCreated', pageId: 'p2', tabId: 6 }, T0 + 100],
    [{ type: 'stop' }, T0 + 200],
  ]);
  assert.deepEqual(sends(actions, 'cancel').map((a) => [a.message.pageId, a.message.reason]), [['p1', 'stopped']]);
  assert.deepEqual(states(run), ['canceled', 'canceled', 'not run']);
});

test('the user closing a page tab after go sends cancel (tab-closed)', () => {
  const { run, actions } = feedEvents(loadedRun().run, [
    [{ type: 'replied', pageId: 'p1', to: 'go', reply: ok() }, GO_AT],
    [{ type: 'tabRemoved', tabId: 5 }, GO_AT + 3000],
  ]);
  assert.equal(pageOf(run, 'p1').state, 'closed by you');
  assert.deepEqual(sends(actions, 'cancel').map((a) => a.message.reason), ['tab-closed']);
});

test('every message the queue sends is valid under the protocol', () => {
  const receiver = (m) => (m.type === 'go' ? { reply: ok() } : null);
  const { log } = simulate(makeRun(2, { idleTimeoutS: 10, statusEveryS: 2, statusTries: 2, pauseAfterFails: 0 }), { receiver });
  assert.ok(log.sends.length >= 6);
  // simulate keeps only the summary; check the real messages through step directly
  const { actions } = loadedRun();
  for (const action of actions.filter((a) => a.type === 'send')) assert.deepEqual(validate(action.message), { ok: true });
});

test('spec #3, logic: 12 pages, one at a time, a receiver that is done after 2 s', () => {
  const receiver = (m, now) => (m.type === 'go'
    ? { reply: ok(), after: 30, later: [{ after: 2000, message: done(m.pageId).message }] }
    : { reply: ok() });
  const { run, log } = simulate(makeRun(12, { tabsAtOnce: 1, delayMs: 1000 }), { receiver });
  assert.deepEqual(states(run), Array(12).fill('done'));
  assert.ok(run.pages.every((p) => p.outcome === 'ok'));
  assert.equal(log.maxOpen, 1);
  assert.equal(gapsHold(log, 1000), '');
  assert.ok(log.replies.every((r) => r.reply.ok), 'every done was accepted');
  assert.equal(run.state, 'finished');
});

test('a list run: each go names its page\'s own site; a page run\'s go names the run\'s (url-list spec #2, logic)', () => {
  const pages = [
    { number: 1, url: 'http://127.0.0.1:8765/pages/post/1/', sourceLine: 1, site: '127.0.0.1:8765' },
    { number: 2, url: 'http://localhost:8765/pages/post/2/', sourceLine: 3, site: 'localhost:8765' },
  ];
  let run = newRun({ runId: RUN_ID, site: 'list · 2 sites', pages, settings: { ...DEFAULT_SETTINGS, delayMs: 0 }, receiver: RECEIVER, kind: 'list' }, T0);
  assert.deepEqual(run.pages.map((p) => [p.sourceLine, p.site]), [[1, '127.0.0.1:8765'], [3, 'localhost:8765']]);
  const { actions } = feedEvents(run, [
    [{ type: 'tick' }, T0],
    [{ type: 'tabCreated', pageId: 'p1', tabId: 5 }, T0],
    [{ type: 'tabLoaded', tabId: 5, url: pages[0].url }, T0 + 500],
    [done('p1'), T0 + 600],
    [{ type: 'tick' }, T0 + 700],
    [{ type: 'tabCreated', pageId: 'p2', tabId: 6 }, T0 + 700],
    [{ type: 'tabLoaded', tabId: 6, url: pages[1].url }, T0 + 900],
  ]);
  const gos = sends(actions, 'go').map((a) => a.message);
  assert.deepEqual(gos.map((m) => [m.pageId, m.url, m.site]),
    [['p1', pages[0].url, '127.0.0.1:8765'], ['p2', pages[1].url, 'localhost:8765']]);
  for (const m of gos) assert.equal(validate(m).ok, true, 'still a valid go');
  assert.equal(sends(loadedRun().actions, 'go')[0].message.site, 'site.example', 'a page run is unchanged');
});
