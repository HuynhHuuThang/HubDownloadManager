// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  siteOf, typeOf, rows, filterRows, choices, selectVisible, allVisibleSelected,
  checkFileName, checkFolder, editEntry, deleteEntries, formatSize, EXPIRY_LABELS,
} from '../lib/review.js';

const NOW = new Date('2026-11-07T10:00:00Z');
const LOG = [
  { url: 'https://cdn-a.example/v/Talk%201.mp4', page: 'https://site-a.example/talks', title: 'Talks', kind: 'media', contentType: 'video/mp4', size: 5 * 1024 * 1024, capturedAt: '2026-11-07T09:00:00Z', expiresAt: '2026-11-07T12:00:00Z' },
  { url: 'https://cdn-a.example/a/song.mp3', page: 'https://site-a.example/music', kind: 'media', contentType: 'application/octet-stream', expiresAt: '2026-11-07T10:30:00Z', hasAuthorization: true },
  { url: 'https://cdn-b.example/s/master.m3u8', page: 'https://site-b.example/live', kind: 'playlist', tag: 'v2', expiresAt: '2026-11-07T09:00:00Z' },
  { url: 'https://cdn-b.example/v/clip.webm', kind: 'media', contentType: 'video/webm', fileName: 'my clip.webm', folder: 'trip/day 1' },
  { url: 'https://site-b.example/x/voice.ogg', page: 'https://site-b.example/live', kind: 'media', contentType: 'audio/ogg' },
];

test('each row: name, site, type, size, expiry, re-capture', () => {
  const r = rows(LOG, {}, NOW);
  assert.deepEqual(r.map(x => [x.name, x.site, x.type, x.expiry, x.recapture]), [
    ['Talk 1.mp4', 'site-a.example', 'video', 'fresh', false],
    ['song.mp3', 'site-a.example', 'audio', 'expiring', true],
    ['master.m3u8', 'site-b.example', 'playlist', 'expired', false],
    ['my clip.webm', 'cdn-b.example', 'video', 'unknown', false],
    ['voice.ogg', 'site-b.example', 'audio', 'unknown', false],
  ]);
  assert.equal(r[0].size, 5 * 1024 * 1024);
  assert.equal(r[2].size, null);
  assert.equal(r[3].fileName, 'my clip.webm');
  assert.equal(r[3].folder, 'trip/day 1');
  assert.equal(r[0].fileName, '', 'no name of its own yet: the downloader picks one');
  assert.equal(rows(LOG, { 'https://cdn-a.example/a/song.mp3': 'Bearer x' }, NOW)[1].recapture, false);
  assert.deepEqual(rows(undefined), []);
});

test('the expiry words', () => {
  assert.deepEqual(EXPIRY_LABELS, { fresh: 'fresh', expiring: 'expiring within 1 h', expired: 'expired', unknown: 'unknown' });
});

test('site and type come from the page and the file', () => {
  assert.equal(siteOf({ url: 'https://cdn.example/v.mp4' }), 'cdn.example');
  assert.equal(siteOf({ url: 'https://cdn.example/v.mp4', page: 'https://www.example/p' }), 'www.example');
  assert.equal(typeOf({ url: 'https://c.example/a.FLAC' }), 'audio');
  assert.equal(typeOf({ url: 'https://c.example/a.mp3', contentType: 'video/mp4' }), 'video', 'the label wins');
  assert.equal(typeOf({ url: 'https://c.example/get?id=1' }), 'video');
});

test('filters combine: site and type and text', () => {
  const all = rows(LOG, {}, NOW);
  const names = (f) => filterRows(all, f).map(r => r.name);
  assert.deepEqual(names({}), all.map(r => r.name));
  assert.deepEqual(names({ site: 'site-b.example' }), ['master.m3u8', 'voice.ogg']);
  assert.deepEqual(names({ site: 'b.example' }), [], 'a site is matched whole');
  assert.deepEqual(names({ site: 'site-b.example', type: 'audio' }), ['voice.ogg']);
  assert.deepEqual(names({ type: 'audio', text: 'SONG' }), ['song.mp3']);
  assert.deepEqual(names({ site: 'site-a.example', type: 'audio', text: 'talk' }), []);
  assert.deepEqual(names({ text: 'day 1' }), ['my clip.webm'], 'the folder counts');
  assert.deepEqual(names({ text: 'cdn-b' }), ['master.m3u8', 'my clip.webm'], 'the address counts');
  assert.deepEqual(names({ text: '  talks ' }), ['Talk 1.mp4'], 'the title counts, spaces trimmed');
  assert.deepEqual(choices(all), { sites: ['cdn-b.example', 'site-a.example', 'site-b.example'], types: ['audio', 'playlist', 'video'] });
});

test('select all selects only the visible rows, and keeps hidden ones as they were', () => {
  const all = rows(LOG, {}, NOW);
  const visible = filterRows(all, { type: 'audio' });
  let selected = new Set(['https://cdn-b.example/v/clip.webm']); // hidden, ticked before
  selected = selectVisible(selected, visible, true);
  assert.deepEqual([...selected].sort(), ['https://cdn-a.example/a/song.mp3', 'https://cdn-b.example/v/clip.webm', 'https://site-b.example/x/voice.ogg']);
  assert.equal(allVisibleSelected(selected, visible), true);
  assert.equal(allVisibleSelected(selected, all), false);
  selected = selectVisible(selected, visible, false);
  assert.deepEqual([...selected], ['https://cdn-b.example/v/clip.webm']);
  assert.equal(allVisibleSelected(new Set(), []), false, 'nothing visible: not ticked');
});

test('names and folders the engine would refuse are caught here', () => {
  assert.deepEqual(checkFileName('  clip.mp4 '), { value: 'clip.mp4' });
  assert.ok(checkFileName('a/b.mp4').error);
  assert.ok(checkFileName('..\\b.mp4').error);
  assert.ok(checkFileName('..').error);
  assert.deepEqual(checkFileName('what?.mp4'), { value: 'what?.mp4' }, 'the engine replaces the ?');
  assert.deepEqual(checkFolder(' trip/day 1 '), { value: 'trip/day 1' });
  assert.deepEqual(checkFolder(''), { value: '' });
  for (const bad of ['/abs', '\\abs', 'C:\\Users', 'c:x', 'a/../b', '..', 'a\\..\\b']) assert.ok(checkFolder(bad).error, bad);
  assert.deepEqual(checkFolder('a..b/c'), { value: 'a..b/c' }, '".." only as a whole part');
});

test('an edit sets the name and folder; empty removes them; a refused one changes nothing', () => {
  const url = 'https://cdn-a.example/v/Talk%201.mp4';
  const { log } = editEntry(LOG, url, { fileName: ' talk.mp4 ', folder: 'talks' });
  assert.equal(log[0].fileName, 'talk.mp4');
  assert.equal(log[0].folder, 'talks');
  assert.equal(LOG[0].fileName, undefined, 'the old log is not changed in place');
  assert.equal(log[1], LOG[1], 'other entries stay the same objects');
  const cleared = editEntry(log, url, { fileName: '' }).log;
  assert.equal(cleared[0].fileName, undefined);
  assert.equal(cleared[0].folder, 'talks', 'a field not given stays');
  assert.equal(editEntry(log, url, { folder: 'other' }).log[0].fileName, 'talk.mp4', 'a name not given stays');
  assert.equal(editEntry(cleared, url, { folder: 'talks' }).log, cleared, 'no change: the same log');
  assert.deepEqual(editEntry(LOG, url, { folder: '../up' }), { error: 'folder: no ".." in it' });
  assert.match(editEntry(LOG, url, { fileName: 'a/b' }).error, /^name: /);
  assert.deepEqual(editEntry(LOG, 'https://gone.example/', { fileName: 'x' }), { error: 'that item is no longer in the log' });
});

test('deleting removes those entries only', () => {
  const next = deleteEntries(LOG, ['https://cdn-a.example/a/song.mp3', 'https://not.in/log']);
  assert.deepEqual(next.map(e => e.url), LOG.filter((_, i) => i !== 1).map(e => e.url));
  assert.equal(deleteEntries(LOG, ['https://not.in/log']), LOG, 'nothing deleted: the same log');
  assert.deepEqual(deleteEntries(undefined, ['x']), []);
});

test('sizes people read', () => {
  assert.equal(formatSize(null), '');
  assert.equal(formatSize(1000), '1 KB');
  assert.equal(formatSize(5 * 1024 * 1024), '5.0 MB');
  assert.equal(formatSize(3 * 1024 ** 3), '3.0 GB');
  assert.equal(formatSize(1024 ** 3), '1.0 GB');
});
