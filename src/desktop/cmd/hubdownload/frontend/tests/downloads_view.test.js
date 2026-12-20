// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Model } from '../lib/downloads.js';
import * as view from '../downloads_view.js';

// Times are local, as the window shows them: 14 Nov 2026, 15:30.
const now = new Date(2026, 10, 14, 15, 30).getTime();
const at = (day, hour = 12, month = 10) => new Date(2026, month, day, hour).toISOString();

const MB = 1024 * 1024;
const job = (id, batchId, state, name, more = {}) => ({
  id, batchId, state, size: 10 * MB, received: state === 'done' ? 10 * MB : 0, category: 'video', attempts: 1,
  item: { url: `https://cdn.example/files/${name}` }, ...more,
});

// Three batches, the newest first: lectures (running), page (finished long ago), mixed (stopped, with failures).
function sample() {
  const model = new Model();
  model.load([
    { id: 'old', name: 'cdn.example page 1/2', createdAt: at(1), finishedAt: at(2), finished: true, counts: { done: 2 }, jobs: 2 },
    { id: 'mixed', name: '', createdAt: at(13), finished: true, counts: { done: 1, failed: 1, canceled: 1 }, jobs: 3 },
    { id: 'new', name: 'Lectures', createdAt: at(14, 9), finished: false, counts: { downloading: 1, queued: 1, done: 1 }, jobs: 3 },
  ], [
    job('n1', 'new', 'downloading', 'talk-01.mp4', { received: 5 * MB, speed: MB, connections: 4 }),
    job('n2', 'new', 'queued', 'talk-02.mp4', { size: -1 }),
    job('n3', 'new', 'done', 'slides.pdf', { category: 'documents', finishedAt: at(14, 10) }),
    job('m1', 'mixed', 'done', 'song.mp3', { category: 'music', finishedAt: at(13, 10), size: 2 * MB, received: 2 * MB }),
    job('m2', 'mixed', 'failed', 'gone.mp4', { error: '404 Not Found', finishedAt: at(13, 11) }),
    job('m3', 'mixed', 'canceled', 'stop.mp4'),
    job('o1', 'old', 'done', 'a.mp4', { finishedAt: at(1, 13) }),
    job('o2', 'old', 'done', 'b.mp4', { finishedAt: at(2, 13) }),
  ]);
  return { model, ...view.rowsOf(model) };
}
const ui = (changes = {}) => ({ view: 'all', group: 'all', query: '', range: 'week', sort: 'added', desc: true, open: new Set(), ...changes });
const ids = (rows) => rows.map(r => r.id);
const list = (data, changes) => ids(view.listRows(data, ui(changes), now).list);

test('All Downloads: a row per file, the newest batch first, its files in list order', () => {
  const data = sample();
  assert.deepEqual(list(data), ['n1', 'n2', 'n3', 'm1', 'm2', 'm3', 'o1', 'o2']);
  assert.deepEqual(list(data, { desc: false }), ['o1', 'o2', 'm1', 'm2', 'm3', 'n1', 'n2', 'n3'], 'oldest first keeps each batch in order');
});

test('each status has its view, and every file is in exactly one', () => {
  const data = sample();
  assert.deepEqual(list(data, { view: 'unfinished' }), ['n1', 'n2']);
  assert.deepEqual(list(data, { view: 'failed' }), ['m2', 'm3']);
  assert.deepEqual(list(data, { view: 'finished', range: 'all' }), ['n3', 'm1', 'o2', 'o1'], 'the latest finished first');
  const model = new Model();
  const states = ['queued', 'waiting', 'probing', 'downloading', 'verifying', 'resolving', 'joining', 'paused', 'done', 'failed', 'canceled'];
  model.load([{ id: 'b', createdAt: at(1) }], states.map(s => job(s, 'b', s, `${s}.mp4`)));
  const counts = view.countViews(view.rowsOf(model).files, 1);
  assert.deepEqual([counts.unfinished, counts.finished, counts.failed], [8, 1, 2]);
});

test('Finished keeps to its range, by when a file finished', () => {
  const data = sample();
  assert.deepEqual(list(data, { view: 'finished', range: 'today' }), ['n3']);
  assert.deepEqual(list(data, { view: 'finished', range: 'week' }), ['n3', 'm1']);
  assert.equal(view.rangeStart('week', now).getTime(), new Date(2026, 10, 8).getTime());
  assert.equal(view.rangeStart('month', now).getTime(), new Date(2026, 9, 16).getTime());
  assert.equal(view.rangeStart('all', now), null);
  assert.equal(view.rangeStart('nonsense', now), null);
});

test('a category and a tab narrow together, and the tabs count the category', () => {
  const data = sample();
  const shown = view.listRows(data, ui({ view: 'cat:video', group: 'failed' }), now);
  assert.deepEqual(ids(shown.list), ['m2', 'm3']);
  assert.deepEqual(shown.tabs, { all: 6, active: 2, done: 2, failed: 2 });
  assert.deepEqual(list(data, { view: 'cat:documents' }), ['n3']);
  // A status view has no tabs: one left over from another view doesn't hide rows.
  assert.deepEqual(list(data, { view: 'unfinished', group: 'failed' }), ['n1', 'n2']);
});

test('search finds names, sites and batch names, without case', () => {
  const data = sample();
  assert.deepEqual(list(data, { query: ' TALK ' }), ['n1', 'n2']);
  assert.deepEqual(list(data, { query: 'lectures' }), ['n1', 'n2', 'n3']);
  assert.deepEqual(list(data, { query: 'nothing like it' }), []);
});

test('sorting: by each column, and rows that are equal keep their order', () => {
  const data = sample();
  assert.equal(list(data, { sort: 'name', desc: false })[0], 'o1');
  assert.equal(list(data, { sort: 'speed' })[0], 'n1');
  assert.equal(list(data, { sort: 'left', desc: false })[0], 'n1', 'what has no time left comes last');
  assert.deepEqual(list(data, { sort: 'size', desc: false }).slice(0, 2), ['n2', 'm1'], 'an unknown size is the smallest');
  assert.deepEqual(list(data, { sort: 'made up' }), list(data), 'an unknown column sorts like Added');
  assert.equal(view.isSort('name'), true);
  assert.equal(view.isSort('toString'), false);
});

test('Batches lists batches; an unfolded one is followed by its files', () => {
  const data = sample();
  assert.deepEqual(list(data, { view: 'batches' }), ['new', 'mixed', 'old']);
  assert.deepEqual(list(data, { view: 'batches', open: new Set(['mixed', 'gone']) }), ['new', 'mixed', 'm1', 'm2', 'm3', 'old']);
  assert.deepEqual(list(data, { view: 'batches', query: 'song' }), ['mixed'], 'found by a file in it');
  assert.deepEqual(list(data, { view: 'batches', group: 'active' }), ['new']);
  assert.deepEqual(list(data, { view: 'batches', group: 'done' }), ['old']);
  assert.deepEqual(view.listRows(data, ui({ view: 'batches' }), now).tabs, { all: 3, active: 1, done: 1, failed: 1 });
});

test('a batch row adds its files up, and says what matters most', () => {
  const [latest, mixed, old] = sample().batches;
  assert.deepEqual([latest.label, latest.done, latest.speed, latest.moving], ['Downloading', 1, MB, true]);
  assert.equal(Math.round(latest.percent), 75, '15 of the 20 MB whose size is known');
  assert.deepEqual([mixed.label, mixed.tone, mixed.fullName], ['1 failed', 'bad', 'Batch mixed']);
  assert.equal(Math.round(mixed.percent), 33, 'a stopped batch counts files');
  assert.deepEqual([old.label, old.percent, view.progressText(old)], ['Done', 100, { left: '', right: '' }]);
  assert.deepEqual(view.progressText(latest), { left: '1 of 3 done', right: '75%' });
  assert.equal(view.fromText(mixed), 'cdn.example · 3 files · 1 failed · 1 canceled');
  assert.equal(view.batchRow({ id: 'x' }, []).label, 'Queued', 'a batch whose files are on their way here');
});

test('batch names: without the run id, and by its time without a name', () => {
  const name = (n) => view.batchName({ id: 'b1', name: n, createdAt: at(14, 9) }, now);
  assert.equal(name('127.0.0.1:8765 page 2/12 · 20261212-041853-332a0e p2'), '127.0.0.1:8765 page 2/12');
  assert.equal(name('My page 2/12 · part two'), 'My page 2/12 · part two', 'only what the controller adds');
  assert.match(name(''), /^Batch, Today /);
  assert.equal(view.fullBatchName({ id: 'b1', name: '' }), 'Batch b1');
  const data = sample();
  assert.deepEqual(list(data, { view: 'batches', query: 'batch mixed' }), ['mixed'], 'its id still finds it');
});

test('only rows of jobs that changed are made again', () => {
  const { model, rows } = sample();
  model.take();
  model.event('job', { id: 'n1', batchId: 'new', state: 'done', size: 10 * MB, received: 10 * MB, speed: 0 });
  const next = view.rowsOf(model, rows, new Set(model.take().jobs));
  assert.notEqual(next.rows.get('n1'), rows.get('n1'));
  assert.equal(next.rows.get('n1').label, 'Done');
  assert.equal(next.rows.get('n2'), rows.get('n2'));
});

test('a job that waits for you in Chrome says so; an unknown state or category still shows', () => {
  const batch = { id: 'b', createdAt: at(1) };
  const row = view.fileRow(job('a', 'b', 'resolving', 'x', { note: 'needs you: press play' }), batch);
  assert.deepEqual([row.label, row.tone, row.problem], ['Needs you', 'warn', 'needs you: press play']);
  assert.equal(view.batchRow(batch, [row]).label, 'Needs you');
  const odd = view.fileRow(job('a', 'b', 'brand-new', 'x', { category: 'toString' }), batch);
  assert.deepEqual([odd.label, odd.category], ['brand-new', 'other']);
});

test('an error from an earlier try isn\'t shown on a job that goes on', () => {
  assert.equal(view.fileRow(job('a', 'b', 'queued', 'x', { error: '404 Not Found' }), {}).problem, '');
});

test('progress: by size, by pieces, or unknown', () => {
  const row = (more) => view.fileRow(job('a', 'b', 'downloading', 'x', more), {});
  assert.deepEqual(view.progressText(row({ received: 2.5 * MB })), { left: '25.0%', right: '2.5 MB' });
  assert.deepEqual(view.progressText(row({ size: -1, received: MB, pieces: { done: 3, total: 12 } })), { left: '25.0%', right: '3/12 pieces' });
  const unknown = row({ size: -1, received: MB });
  assert.equal(unknown.percent, null);
  assert.deepEqual(view.progressText(unknown), { left: '', right: '1.0 MB' });
});

test('the small line: the site, and the batch without the site said twice', () => {
  const data = sample();
  const row = (id) => data.files.find(f => f.id === id);
  assert.equal(view.fromText(row('n1')), 'cdn.example · Lectures');
  assert.equal(view.fromText(row('o1')), 'cdn.example · page 1/2');
  assert.equal(view.fromText(row('m1')), 'cdn.example');
  assert.equal(view.fromText(row('n1'), true), 'cdn.example', 'under its batch');
});

test('long names keep their end, and never cut a letter in half', () => {
  assert.deepEqual(view.splitName('short.mp4'), ['short.mp4', '']);
  const [start, end] = view.splitName('a-very-long-lecture-name-episode-12a.mp4');
  assert.equal(end, 'e-12a.mp4');
  assert.equal(start + end, 'a-very-long-lecture-name-episode-12a.mp4');
  const faces = '😀'.repeat(30);
  assert.equal(view.splitName(faces)[1], '😀'.repeat(9));
});

test('selecting: alone, toggled, and from the anchor', () => {
  const rows = ['a', 'b', 'c', 'd'];
  const one = view.nextSelection({ selected: new Set(['d']), anchor: 'd' }, rows, 'b');
  assert.deepEqual([[...one.selected], one.anchor], [['b'], 'b']);
  const range = view.nextSelection(one, rows, 'd', { extend: true });
  assert.deepEqual([[...range.selected], range.anchor], [['b', 'c', 'd'], 'b']);
  assert.deepEqual([...view.nextSelection(range, rows, 'a', { extend: true }).selected], ['a', 'b'], 'the anchor stays');
  const without = view.nextSelection(range, rows, 'c', { toggle: true });
  assert.deepEqual([...without.selected], ['b', 'd']);
  assert.deepEqual([...range.selected], ['b', 'c', 'd'], 'the old selection is left as it was');
  assert.deepEqual([...view.nextSelection({ selected: new Set(), anchor: 'gone' }, rows, 'c', { extend: true }).selected], ['c']);
});

test('actions fit what is chosen', () => {
  const { files, batches } = sample();
  const file = (id) => files.find(f => f.id === id);
  const allowed = (chosen) => Object.keys(view.ACTIONS).filter(a => view.canRun(a, chosen));
  assert.deepEqual(allowed([file('n1')]), ['pause', 'cancel', 'remove']);
  assert.deepEqual(allowed([file('n3')]), ['open', 'reveal', 'remove', 'trash']);
  assert.deepEqual(allowed([file('m2')]), ['retry', 'remove']);
  assert.deepEqual(allowed([file('n3'), file('m1')]), ['remove', 'trash'], 'one file at a time opens');
  assert.deepEqual(allowed([batches[0]]), ['pause', 'cancel', 'remove', 'trash']);
  assert.deepEqual(allowed([]), []);
  assert.equal(view.actionLabel('retry', true), 'Retry failed');
  assert.equal(view.actionLabel('retry', false), 'Retry');
  assert.equal(view.actionLabel('open', true), 'Open');
});

test('a whole batch is one request; its files aren\'t asked again', () => {
  const { files, batches } = sample();
  const file = (id) => files.find(f => f.id === id);
  assert.deepEqual(view.requestsFor('pause', [batches[0], file('n1')]), [{ kind: 'batch', id: 'new' }]);
  assert.deepEqual(view.requestsFor('pause', [file('n1'), file('n3')]), [{ kind: 'job', id: 'n1' }]);
  assert.deepEqual(view.requestsFor('retry', [batches[1]]), [{ kind: 'batch', id: 'mixed' }]);
  assert.deepEqual(view.requestsFor('retry', [batches[2]]), []);
  // The engine retries a batch once it is finished; before that, the failed files one by one.
  const busy = view.batchRow({ id: 'x', finished: false, counts: { failed: 1, downloading: 1 } }, [file('m2'), file('n1')]);
  assert.deepEqual(view.requestsFor('retry', [busy]), [{ kind: 'job', id: 'm2' }]);
});

test('the questions name what happens', () => {
  const { files } = sample();
  const file = (id) => files.find(f => f.id === id);
  assert.equal(view.removeQuestion([file('n3'), file('m2')]), null, 'nothing is lost: no question');
  assert.match(view.removeQuestion([file('n1'), file('n3')]).text, /^1 file isn't finished\./);
  assert.match(view.removeQuestion([file('n1'), file('n2')]).text, /^2 files aren't finished\./);
  assert.match(view.trashQuestion([file('n3')]).text, /^slides\.pdf will move to the Recycle Bin.*restore it/);
  assert.equal(view.trashQuestion([file('n3'), file('m1')]).title, 'Delete 2 files?');
  assert.equal(view.openQuestion(file('n3')), null);
  assert.match(view.openQuestion({ ...file('n3'), category: 'programs', name: 'setup.exe' }).text, /^setup\.exe came from cdn\.example/);
  assert.match(view.clearQuestion(1, 'today').text, /^1 finished file from today will leave/);
  assert.match(view.clearQuestion(3, 'all').text, /^3 finished files will leave/);
});

test('what Delete file says afterwards', () => {
  assert.deepEqual(view.trashText({ moved: 2, failed: [] }), { text: 'Moved 2 files to the Recycle Bin.', bad: false });
  const { text, bad } = view.trashText({ moved: 1, failed: [{ id: 'a', message: 'open in a program' }, { id: 'b', message: 'x' }] }, () => 'talk.mp4');
  assert.equal(bad, true);
  assert.equal(text, 'Moved 1 file to the Recycle Bin. 2 files stayed. talk.mp4: open in a program (and 1 more)');
});

test('addresses: a view or a batch, and nothing else', () => {
  assert.equal(view.viewFromHash('#view=cat:video'), 'cat:video');
  assert.equal(view.viewFromHash('#view=cat%3Amusic'), 'cat:music');
  assert.equal(view.viewFromHash('#view=batches'), 'batches');
  for (const bad of ['', '#', '#view=', '#view=nonsense', '#view=cat:toString', '#view=%E0%A4%A', undefined]) assert.equal(view.viewFromHash(bad), '', String(bad));
  assert.equal(view.batchFromHash('#batch=20261114-170000-abcdef&at=1794663154111'), '20261114-170000-abcdef');
  assert.equal(view.batchFromHash('#at=1&batch=b1'), 'b1');
  for (const bad of ['', '#batch=', '#batch=../x', '#batch=%3Cb%3E', `#batch=${'a'.repeat(101)}`, '#batch=%E0%A4%A', null]) assert.equal(view.batchFromHash(bad), '', String(bad));
  assert.equal(view.pick('week', view.RANGES, 'all'), 'week');
  assert.equal(view.pick('toString', view.RANGES, 'all'), 'all');
  assert.equal(view.pick(7, view.RANGES, 'all'), 'all');
});

test('times: today, yesterday, or the date', () => {
  assert.match(view.formatWhen(Date.parse(at(14, 9)), now), /^Today .*9/);
  assert.match(view.formatWhen(Date.parse(at(13, 23)), now), /^Yesterday /);
  assert.match(view.formatWhen(Date.parse(at(12)), now), /2026/);
  assert.equal(view.formatWhen(0, now), '');
  assert.deepEqual([45, 185, 4800, 1e9, null, Infinity].map(view.formatLeft), ['45s', '3m 05s', '1h 20m', 'days', '', '']);
});

test('what an empty table says', () => {
  assert.equal(view.emptyText(ui(), 0).title, 'No downloads yet');
  const search = view.emptyText(ui({ query: ' cat ' }), 5);
  assert.deepEqual([search.clear, search.text], [true, 'No name, site or batch here contains “cat”.']);
  assert.equal(view.emptyText(ui({ view: 'finished', range: 'today' }), 5).text, 'No download finished today.');
  assert.equal(view.emptyText(ui({ view: 'cat:music' }), 5).text, 'No file is in this category.');
  assert.equal(view.emptyText(ui({ view: 'cat:music', group: 'done' }), 5).text, 'No file is in this tab.');
});

test('the line under the title', () => {
  const data = sample();
  assert.equal(view.summaryText(view.listRows(data, ui(), now), 'all', 3), '8 files · 1 downloading · 62.0 MB total');
  assert.match(view.summaryText(view.listRows(data, ui({ view: 'batches' }), now), 'batches', 3), /^3 batches · 8 files · 1 downloading/);
});

test('the parts of a file: written is a position, and what lies between the unfinished ranges is done', () => {
  const near = (parts) => parts.map(p => [Number(p.share.toFixed(3)), Number(p.done.toFixed(3))]);
  assert.deepEqual(near(view.partsOf({ state: 'downloading', size: 1000, segments: [{ start: 500, written: 750, end: 999 }, { start: 0, written: 0, end: 249 }] })),
    [[0.25, 0], [0.25, 1], [0.5, 0.5]]);
  assert.deepEqual(near(view.partsOf({ state: 'downloading', size: 1000, received: 250 })), [[1, 0.25]], 'no parts known: one bar');
  assert.deepEqual(view.partsOf({ state: 'done', size: 5 }), [{ share: 1, done: 1 }]);
  assert.deepEqual(view.partsOf({ state: 'downloading', size: -1, received: 250 }), []);
});

test('only the rows in view are drawn', () => {
  const rows = [{ kind: 'batch' }, { kind: 'file' }, { kind: 'file' }, { kind: 'batch' }];
  assert.deepEqual(view.rowOffsets(rows, true), [0, 46, 86, 126, 172]);
  assert.deepEqual(view.rowOffsets(rows, false), [0, 46, 92, 138, 184]);
  const offsets = view.rowOffsets(Array.from({ length: 5000 }, () => ({ kind: 'file' })), false);
  assert.deepEqual(view.rowsInView(offsets, 0, 460, 2), [0, 12]);
  assert.deepEqual(view.rowsInView(offsets, 46 * 100, 460, 2), [98, 112]);
  assert.deepEqual(view.rowsInView(offsets, 46 * 100 + 1, 460, 2), [98, 113]);
  assert.deepEqual(view.rowsInView(offsets, 46 * 4990, 460, 2), [4988, 5000]);
  assert.deepEqual(view.rowsInView(offsets, 1e9, 460, 2)[1], 5000, 'scrolled past the end: the list got shorter');
  assert.deepEqual(view.rowsInView([0], 0, 460), [0, 0]);
});
