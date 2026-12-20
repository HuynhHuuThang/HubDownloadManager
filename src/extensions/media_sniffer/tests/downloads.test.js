// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Model, jobView, siteView, batchText, batchActions, actionsFor, formatDuration, isCollapsed, keepChoices } from '../lib/downloads.js';

const batch = (id, createdAt, extra = {}) => ({ id, createdAt, jobs: 2, counts: { queued: 2 }, finished: false, tls: 'verified', ...extra });
const job = (id, batchId, extra = {}) => ({
  id, batchId, state: 'queued', size: -1, received: 0, attempts: 0,
  item: { url: `https://cdn.example/${id}.mp4` }, createdAt: '2026-11-08T10:00:00Z', ...extra,
});

function loaded() {
  const m = new Model();
  m.load([batch('b1', '2026-11-08T10:00:00Z'), batch('b2', '2026-11-08T11:00:00Z')],
    [job('j1', 'b1'), job('j2', 'b1'), job('j3', 'b2'), job('j4', 'b2')]);
  m.take();
  return m;
}

test('a snapshot, newest batch first, jobs in list order', () => {
  const m = loaded();
  assert.deepEqual(m.batchesInOrder().map(b => b.id), ['b2', 'b1']);
  assert.deepEqual(m.jobsOf('b1').map(j => j.id), ['j1', 'j2']);
  assert.deepEqual(m.jobsOf('nope'), []);
});

test('job events update the job and mark only it to redraw', () => {
  const m = loaded();
  assert.deepEqual(m.event('job', { id: 'j1', batchId: 'b1', state: 'downloading', size: 1000, received: 250, speed: 500, connections: 4 }), {});
  assert.deepEqual(m.take(), { reshaped: false, jobs: ['j1'], batches: [] });
  const j = m.jobs.get('j1');
  assert.equal(j.state, 'downloading');
  assert.deepEqual([j.size, j.received, j.speed, j.connections], [1000, 250, 500, 4], 'the progress is kept');
  assert.equal(j.item.url, 'https://cdn.example/j1.mp4', 'the record\'s own fields stay');
  assert.deepEqual(m.take(), { reshaped: false, jobs: [], batches: [] }, 'taken: nothing left');
});

test('a batch that arrives by event asks for its jobs; a removed one takes them along', () => {
  const m = loaded();
  assert.deepEqual(m.event('batch', batch('b3', '2026-11-08T12:00:00Z')), { needJobs: 'b3' });
  assert.equal(m.take().reshaped, true);
  m.loadJobs('b3', [job('j5', 'b3'), job('j9', 'other')]);
  assert.deepEqual(m.jobsOf('b3').map(j => j.id), ['j5']);
  assert.deepEqual(m.event('batch', batch('b3', '2026-11-08T12:00:00Z', { counts: { done: 1 } })), {}, 'known now');
  assert.deepEqual(m.event('batch', { id: 'b1', removed: true }), {});
  assert.equal(m.jobs.has('j1'), false);
  assert.deepEqual(m.batchesInOrder().map(b => b.id), ['b3', 'b2']);
  assert.deepEqual(m.event('batch', batch('b0', '2026-11-08T09:00:00Z', { jobs: 0 })), {}, 'no jobs to ask for');
});

test('a job the page has not got asks for its batch; a removed job leaves', () => {
  const m = loaded();
  assert.deepEqual(m.event('job', { id: 'j7', batchId: 'b2', state: 'queued' }), { needJobs: 'b2' });
  assert.deepEqual(m.event('job', { id: 'j8', batchId: 'unknown', state: 'queued' }), {});
  m.event('job', { id: 'j3', batchId: 'b2', removed: true });
  assert.deepEqual(m.jobsOf('b2').map(j => j.id), ['j4']);
  assert.equal(m.take().reshaped, true);
});

test('overflow means reload; junk is ignored', () => {
  const m = loaded();
  assert.deepEqual(m.event('overflow', {}), { reload: true });
  assert.deepEqual(m.event('job', null), {});
  assert.deepEqual(m.event('browser', { connected: true }), {});
  assert.deepEqual(m.event('job', { batchId: 'b1' }), {});
});

test('a downloading job: size, speed, time left, connections', () => {
  const v = jobView({ id: 'j1', state: 'downloading', size: 10 * 1024 * 1024, received: 5 * 1024 * 1024, speed: 1024 * 1024,
    connections: 4, attempts: 1, item: { url: 'https://c.example/v/My%20Clip.mp4' } });
  assert.deepEqual(v, {
    id: 'j1', name: 'My Clip.mp4', url: 'https://c.example/v/My%20Clip.mp4', state: 'downloading', active: true, percent: 50,
    detail: '5.0 MB of 10.0 MB · 1.0 MB/s · 5 s left · 4 connections', problem: '', site: null, actions: ['pause', 'cancel'],
  });
});

test('names, unknown sizes, problems and finished jobs', () => {
  assert.equal(jobView({ id: 'j', state: 'done', path: 'C:\\dl\\clip (1).mp4', size: 2048, received: 2048, item: { url: 'u', fileName: 'clip.mp4' } }).name, 'clip (1).mp4');
  assert.equal(jobView({ id: 'j', state: 'queued', item: { url: 'https://c.example/a.mp4', fileName: 'named.mp4' } }).name, 'named.mp4');
  const unknown = jobView({ id: 'j', state: 'downloading', size: -1, received: 3000, speed: 10, item: { url: 'https://c.example/a' } });
  assert.equal(unknown.percent, null);
  assert.equal(unknown.detail, '3 KB · 10 B/s'.replace('10 B/s', '1 KB/s'));
  const failed = jobView({ id: 'j', state: 'failed', error: 'server answered 404', attempts: 3, item: { url: 'u' } });
  assert.deepEqual([failed.problem, failed.actions, failed.detail], ['server answered 404', ['retry'], 'attempt 3']);
  assert.equal(jobView({ id: 'j', state: 'resolving', note: 'needs you: …', item: { url: 'u' } }).problem, 'needs you: …');
  const done = jobView({ id: 'j', state: 'done', size: 5 * 1024 * 1024, received: 5 * 1024 * 1024, item: { url: 'u' } });
  assert.deepEqual([done.percent, done.detail, done.active, done.actions], [100, '5.0 MB', false, ['reveal']]);
});

// T41: a job that failed for want of the site's cookies names the page to open in Chrome; only a failed job
// does, and only an http or https page.
test('the site to open for cookies', () => {
  const failed = { id: 'j', state: 'failed', error: 'probe 127.0.0.1:8765: server answered 403 Forbidden: Chrome has no cookie for this site',
    openSite: 'http://127.0.0.1:8765/', item: { url: 'http://127.0.0.1:8765/videos/demo.mp4' } };
  assert.deepEqual(jobView(failed).site, { url: 'http://127.0.0.1:8765/', host: '127.0.0.1:8765' });
  assert.deepEqual(jobView(failed).actions, ['retry']);
  assert.equal(siteView({ ...failed, state: 'queued' }), null); // retried: the engine clears it, the view too
  assert.equal(siteView({ ...failed, openSite: '' }), null);
  assert.equal(siteView({ ...failed, openSite: 'javascript:alert(1)' }), null);
  assert.equal(siteView({ ...failed, openSite: 'not a url' }), null);
});

test('the actions a state allows', () => {
  assert.deepEqual(['queued', 'waiting', 'probing', 'downloading', 'verifying', 'resolving'].map(actionsFor), Array(6).fill(['pause', 'cancel']));
  assert.deepEqual(actionsFor('paused'), ['resume', 'cancel']);
  assert.deepEqual(actionsFor('canceled'), ['retry']);
  assert.deepEqual(actionsFor('done'), ['reveal']);
  assert.deepEqual(actionsFor('odd'), []);
});

test('a batch line reads like hubdl status', () => {
  assert.equal(batchText({ jobs: 10, counts: { done: 6, failed: 1, downloading: 2, queued: 1 } }), '6/10 done, 1 failed, 3 to go');
  assert.equal(batchText({ jobs: 3, counts: { resolving: 1, done: 1, paused: 1 }, needsYou: 1, tls: 'NOT VERIFIED' }),
    '1/3 done, 1 paused, 1 to go, 1 needs you, TLS NOT VERIFIED');
  assert.equal(batchText({}), '0/0 done');
});

test('a batch\'s actions', () => {
  assert.deepEqual(batchActions({ finished: false, counts: { downloading: 1, paused: 1 } }), ['pause', 'resume', 'cancel']);
  assert.deepEqual(batchActions({ finished: false, counts: { paused: 2 } }), ['resume', 'cancel']);
  assert.deepEqual(batchActions({ finished: true, counts: { done: 2, failed: 1 } }), ['retry']);
  assert.deepEqual(batchActions({ finished: true, counts: { done: 2 } }), []);
});

test('time left reads short', () => {
  assert.deepEqual([45, 200, 3900, 7200, -5].map(formatDuration), ['45 s', '3 min 20 s', '1 h 5 min', '2 h', '0 s']);
});

test('collapsing: finished batches start closed, running ones open, and a choice made stays', () => {
  const running = { id: 'b1', finished: false };
  const finished = { id: 'b2', finished: true };
  assert.equal(isCollapsed(running), false);
  assert.equal(isCollapsed(finished), true);
  assert.equal(isCollapsed(finished, { b2: false }), false, 'opened by hand: stays open');
  assert.equal(isCollapsed(running, { b1: true }), true, 'closed by hand: stays closed while it runs');
  assert.equal(isCollapsed(running, { b1: 'yes' }), false, 'only true or false counts');
  assert.equal(isCollapsed(running, null), false);
  assert.deepEqual(keepChoices({ b1: true, gone: false, b2: 'x' }, ['b1', 'b2']), { b1: true });
  assert.deepEqual(keepChoices(undefined, ['b1']), {});
});

// Spec v2 contract 9: a stream job shows its pieces while it runs, and "joining" is a running state
// (Pause and Cancel apply).
test('a stream job shows its pieces and its joining', () => {
  const v = jobView({ id: 's', state: 'downloading', size: 4000, received: 1000, pieces: { done: 12, total: 45 }, item: { url: 'https://c.example/master.m3u8' } });
  assert.equal(v.detail, '1 KB of 4 KB · 12 of 45 pieces');
  const j = jobView({ id: 's', state: 'joining', size: 4000, received: 4000, pieces: { done: 45, total: 45 }, item: { url: 'u' } });
  assert.deepEqual([j.active, j.actions, j.detail], [true, ['pause', 'cancel'], '4 KB of 4 KB · 45 of 45 pieces · joining the pieces']);
  assert.equal(jobView({ id: 's', state: 'done', size: 4000, received: 4000, pieces: { done: 45, total: 45 }, item: { url: 'u' } }).detail, '4 KB');
});
