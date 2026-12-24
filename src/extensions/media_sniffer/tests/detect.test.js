// SPDX-License-Identifier: GPL-3.0-or-later
// node --test src/extensions/media_sniffer/tests/

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { classify, getHeader, totalSize, withoutCookies, emptyTab, addToTab, streamCount } from '../lib/detect.js';

const kind = (url, contentType = '') => classify(url, contentType)?.kind ?? null;

test('media: by content type, then by extension', () => {
  assert.equal(kind('https://a.example/v', 'video/mp4'), 'media');
  assert.equal(kind('https://a.example/v', 'audio/mpeg'), 'media');
  assert.equal(kind('https://a.example/clip.webm', 'application/octet-stream'), 'media');
  assert.equal(kind('https://a.example/SONG.MP3'), 'media');
  assert.equal(kind('https://a.example/x.mkv?token=1'), 'media');
  assert.equal(kind('https://a.example/initial-d.mp4'), 'media', 'a name starting with "init" is not an init segment');
  assert.equal(kind('https://a.example/video_initial.mp4'), 'media');
});

test('not media', () => {
  assert.equal(kind('https://a.example/', 'text/html'), null);
  assert.equal(kind('https://a.example/app.js', 'text/javascript'), null);
  assert.equal(kind('https://a.example/a.mp4.html', 'text/html'), null);
  assert.equal(kind('https://a.example/v/clip.mp4', 'text/html; charset=utf-8'), null, 'an error or bot-check page at a video address');
  assert.equal(kind('not a url', 'video/mp4'), null);
  assert.equal(kind('data:video/mp4;base64,AAAA', 'video/mp4'), null);
  assert.equal(kind('ftp://a.example/v.mp4', 'video/mp4'), null);
});

test('segments are never media', () => {
  const segments = [
    ['https://a.example/seg-1.ts', 'video/mp2t'],
    ['https://a.example/seg-1', 'video/MP2T'],
    ['https://a.example/seg-1.ts', 'application/octet-stream'],
    ['https://a.example/SEG-1.TS', ''],
    ['https://a.example/chunk-5.m4s', 'video/mp4'],
    ['https://a.example/chunk-5.m4f', 'video/mp4'],
    ['https://a.example/chunk-5', 'video/iso.segment'],
    ['https://a.example/chunk-5', 'audio/iso.segment'],
    ['https://a.example/v/init.mp4', 'video/mp4'],
    ['https://a.example/v/init-0.m4s', 'video/mp4'],
    ['https://a.example/v/video_init.mp4', 'video/mp4'],
    ['https://a.example/v/audio-init.m4a', 'audio/mp4'],
    ['https://a.example/v/init.720p.mp4', 'video/mp4'],
    ['https://a.example/v/INIT.MP4', ''],
  ];
  for (const [url, type] of segments) assert.equal(kind(url, type), 'segment', `${url} (${type})`);
});

test('playlists are listed, tagged HLS or DASH', () => {
  const playlists = [
    ['https://a.example/master.m3u8', '', 'HLS'],
    ['https://a.example/master.m3u8', 'text/plain', 'HLS'],
    ['https://a.example/play', 'application/vnd.apple.mpegurl', 'HLS'],
    ['https://a.example/play', 'application/x-mpegURL', 'HLS'],
    ['https://a.example/play', 'audio/mpegurl', 'HLS'],
    ['https://a.example/manifest.mpd', 'application/octet-stream', 'DASH'],
    ['https://a.example/play', 'application/dash+xml', 'DASH'],
  ];
  for (const [url, type, tag] of playlists) {
    assert.deepEqual(classify(url, type.toLowerCase()), { kind: 'playlist', tag }, `${url} (${type})`);
  }
  assert.equal(classify('https://a.example/v.mp4', 'video/mp4').tag, undefined, 'files have no tag');
});

test('blob: is a stream', () => {
  assert.equal(kind('blob:https://a.example/2f6c0c5e-91a1-4d5b-a3c3-1d2a5f0e9b11'), 'stream');
  assert.equal(kind('BLOB:https://a.example/x', 'video/mp4'), 'stream');
});

test('getHeader ignores case; totalSize reads Content-Range, then Content-Length', () => {
  const h = [{ name: 'Content-Type', value: 'video/mp4' }, { name: 'content-length', value: '1048576' }];
  assert.equal(getHeader(h, 'content-type'), 'video/mp4');
  assert.equal(getHeader(h, 'CONTENT-TYPE'), 'video/mp4');
  assert.equal(getHeader(undefined, 'x'), '');
  assert.equal(totalSize(h), 1048576);
  assert.equal(totalSize([{ name: 'Content-Range', value: 'bytes 0-1023/52428800' }, ...h]), 52428800);
  assert.equal(totalSize([{ name: 'Content-Range', value: 'bytes 0-1023/*' }]), null);
  assert.equal(totalSize([]), null);
});

test('withoutCookies drops only the Cookie header', () => {
  const headers = [
    { name: 'Referer', value: 'https://a.example/watch' },
    { name: 'Cookie', value: 'session=secret' },
    { name: 'cookie', value: 'other=secret' },
    { name: 'User-Agent', value: 'Chrome' },
  ];
  assert.deepEqual(withoutCookies(headers).map(h => h.name), ['Referer', 'User-Agent']);
  assert.deepEqual(withoutCookies(undefined), []);
});

const item = (url, contentType = 'video/mp4') => ({ url, contentType, ...classify(url, contentType) });

test('a tab lists files and playlists once, counts streams and segments, lists neither', () => {
  let tab = emptyTab();
  tab = addToTab(tab, item('https://a.example/a.mp4'));
  tab = addToTab(tab, item('https://a.example/a.mp4')); // seen again (a Range request)
  tab = addToTab(tab, item('https://a.example/m.m3u8', 'application/vnd.apple.mpegurl'));
  tab = addToTab(tab, item('https://a.example/s1.ts', 'video/mp2t'));
  tab = addToTab(tab, item('https://a.example/s2.ts', 'video/mp2t'));
  tab = addToTab(tab, item('blob:https://a.example/1', ''));
  tab = addToTab(tab, item('blob:https://a.example/1', '')); // the same stream
  tab = addToTab(tab, item('blob:https://a.example/2', ''));

  assert.deepEqual(tab.items.map(i => [i.url, i.kind, i.tag]), [
    ['https://a.example/a.mp4', 'media', undefined],
    ['https://a.example/m.m3u8', 'playlist', 'HLS'],
  ]);
  assert.deepEqual(tab.streams, ['blob:https://a.example/1', 'blob:https://a.example/2']);
  assert.equal(tab.segments, 2);
  assert.equal(streamCount(tab), 0, 'the player plays the listed playlist: that is what to download (spec v2)');
});

test('addToTab leaves the tab alone when nothing changes', () => {
  const tab = addToTab(emptyTab(), item('https://a.example/a.mp4'));
  assert.equal(addToTab(tab, item('https://a.example/a.mp4')), tab, 'a duplicate');
  assert.equal(addToTab(tab, { url: 'https://a.example/', kind: null }), tab, 'not media');
  assert.equal(addToTab(tab, item('blob:https://a.example/1', '')).items, tab.items);
  const before = structuredClone(tab);
  addToTab(tab, item('https://a.example/b.mp4'));
  assert.deepEqual(tab, before, 'the old tab is never changed');
});

// Contract 16.7: the on-page button offers a player only what its own document asked for.
test('an item remembers every document that asked for it', () => {
  const from = (document, url = 'https://a.example/m.m3u8') => ({ ...item(url), documents: document ? [document] : [] });
  const first = addToTab(emptyTab(), from('D1'));
  assert.deepEqual(first.items[0].documents, ['D1']);
  assert.equal(addToTab(first, from('D1')), first, 'the same document again changes nothing');

  const second = addToTab(first, { ...from('D2'), size: 5 });
  assert.equal(second.items.length, 1, 'still one item');
  assert.deepEqual(second.items[0], { ...first.items[0], documents: ['D1', 'D2'] }, 'only the document is added');
  assert.deepEqual(first.items[0].documents, ['D1'], 'the old tab is never changed');
});

test('an item without a document (Scan page) changes no document, and gets one when a document asks for it', () => {
  const scanned = addToTab(emptyTab(), item('https://a.example/a.mp4'));
  assert.equal(addToTab(scanned, item('https://a.example/a.mp4')), scanned);
  const asked = addToTab(scanned, { ...item('https://a.example/a.mp4'), documents: ['D1'] });
  assert.deepEqual(asked.items[0].documents, ['D1']);
  assert.equal(addToTab(asked, item('https://a.example/a.mp4')), asked, 'a later scan forgets nothing');
});

test('segments of a listed playlist are not a stream', () => {
  let tab = addToTab(emptyTab(), item('https://a.example/m.mpd', 'application/dash+xml'));
  tab = addToTab(tab, item('https://a.example/c1.m4s', 'video/iso.segment'));
  assert.equal(streamCount(tab), 0);
});

test('blob: streams with no playlist stay "not downloadable"', () => {
  let tab = addToTab(emptyTab(), item('blob:https://a.example/1', ''));
  tab = addToTab(tab, item('blob:https://a.example/2', ''));
  assert.equal(streamCount(tab), 2);
  tab = addToTab(tab, item('https://a.example/m.mpd', 'application/dash+xml'));
  assert.equal(streamCount(tab), 0, 'a playlist explains them');
});

test('segments with no playlist are one stream', () => {
  let tab = emptyTab();
  assert.equal(streamCount(tab), 0);
  tab = addToTab(tab, item('https://a.example/c1.m4s', 'video/iso.segment'));
  tab = addToTab(tab, item('https://a.example/c2.m4s', 'video/iso.segment'));
  assert.equal(streamCount(tab), 1);
  tab = addToTab(tab, item('blob:https://a.example/1', ''));
  assert.equal(streamCount(tab), 1, 'the blob: is that same stream');
  assert.equal(tab.items.length, 0);
});
