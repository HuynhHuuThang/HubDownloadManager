// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { scanFrame, scannedItems } from '../lib/scan.js';

// A fake frame: querySelectorAll answers from lists of plain objects.
function frame(page, { media = [], sources = [], links = [] }) {
  globalThis.location = { href: page };
  globalThis.document = {
    querySelectorAll(sel) {
      if (sel === 'video, audio') return media;
      if (sel === 'video source, audio source') return sources;
      if (sel === 'a[href]') return links;
      throw new Error(`unexpected selector ${sel}`);
    },
  };
  try {
    return scanFrame();
  } finally {
    delete globalThis.location;
    delete globalThis.document;
  }
}

test('scanFrame finds a <video preload="none"> source, <source> children and media links', () => {
  const result = frame('https://site.example/page', {
    media: [
      { tagName: 'VIDEO', currentSrc: '', src: 'https://site.example/never-loaded.mp4' }, // preload="none"
      { tagName: 'AUDIO', currentSrc: 'https://cdn.example/song.mp3', src: '' },
      { tagName: 'VIDEO', currentSrc: '', src: '' }, // its sources are below
    ],
    sources: [{ src: 'https://cdn.example/clip.webm', type: 'video/webm' }, { src: '' }],
    links: [
      { href: 'https://site.example/files/talk.MP4?dl=1' },
      { href: 'https://site.example/about.html' },
      { href: 'https://site.example/live/master.m3u8' },
      { href: 'javascript:void(0)' },
      { href: 'not a url' },
    ],
  });
  assert.equal(result.page, 'https://site.example/page');
  assert.deepEqual(result.found, [
    { url: 'https://site.example/never-loaded.mp4', from: 'video', type: '' },
    { url: 'https://cdn.example/song.mp3', from: 'audio', type: '' },
    { url: 'https://cdn.example/clip.webm', from: 'source', type: 'video/webm' },
    { url: 'https://site.example/files/talk.MP4?dl=1', from: 'link', type: '' },
    { url: 'https://site.example/live/master.m3u8', from: 'link', type: '' },
  ]);
});

const NOW = new Date('2026-11-07T10:00:00Z');

test('scannedItems: element sources are media even without an extension; links need one', () => {
  const items = scannedItems([{
    page: 'https://site.example/page',
    found: [
      { url: 'https://cdn.example/videoplayback?id=1', from: 'video', type: '' },
      { url: 'https://cdn.example/clip.webm', from: 'source', type: 'video/webm' },
      { url: 'https://site.example/get?id=2', from: 'link', type: '' },
      { url: 'https://site.example/talk.mp4', from: 'link', type: '' },
    ],
  }], NOW);
  assert.deepEqual(items.map(i => [i.url, i.kind]), [
    ['https://cdn.example/videoplayback?id=1', 'media'],
    ['https://cdn.example/clip.webm', 'media'],
    ['https://site.example/talk.mp4', 'media'],
  ]);
  assert.deepEqual(items[1], {
    url: 'https://cdn.example/clip.webm', contentType: 'video/webm', size: null,
    requestHeaders: [{ name: 'Referer', value: 'https://site.example/page' }],
    capturedAt: '2026-11-07T10:00:00.000Z', scanned: true, kind: 'media',
  });
});

test('scannedItems: playlists are tagged HLS or DASH, segments skipped, blob: is a stream, one item per URL', () => {
  const items = scannedItems([
    { page: 'https://site.example/a', found: [
      { url: 'https://c.example/m.m3u8', from: 'link', type: '' },
      { url: 'https://c.example/seg-1.ts', from: 'source', type: '' },
      { url: 'https://c.example/init.mp4', from: 'video', type: '' },
      { url: 'blob:https://site.example/123', from: 'video', type: '' },
      { url: 'https://c.example/v.mp4', from: 'video', type: '' },
    ] },
    { page: 'https://frame.example/embed', found: [{ url: 'https://c.example/v.mp4', from: 'link', type: '' }] },
  ], NOW);
  assert.deepEqual(items.map(i => [i.url, i.kind, i.tag ?? '']), [
    ['https://c.example/m.m3u8', 'playlist', 'HLS'],
    ['blob:https://site.example/123', 'stream', ''],
    ['https://c.example/v.mp4', 'media', ''],
  ]);
  assert.deepEqual(items[1], { url: 'blob:https://site.example/123', kind: 'stream' });
  assert.equal(items[2].requestHeaders[0].value, 'https://site.example/a', 'the first frame that had it');
});

test('scannedItems: no Referer from a frame that is not a web page; odd sources and empty answers are skipped', () => {
  const items = scannedItems([
    { page: 'about:blank', found: [{ url: 'https://c.example/v.mp4', from: 'video', type: '' }] },
    { page: 'https://x.example/', found: [{ url: 'data:video/mp4;base64,AAAA', from: 'video', type: '' }, { url: '', from: 'video' }, null] },
    null,
    { page: 'https://y.example/' },
  ], NOW);
  assert.deepEqual(items.map(i => i.url), ['https://c.example/v.mp4']);
  assert.deepEqual(items[0].requestHeaders, []);
  assert.deepEqual(scannedItems(undefined), []);
});
