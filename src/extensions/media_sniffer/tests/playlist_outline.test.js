// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"
//
// The playlists are the demo site's own (tests/demo_site/make_streams.py), shortened.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readOutline } from '../lib/playlist_outline.js';

const BASE = 'http://127.0.0.1:8765/streams/hls/master.m3u8';
const NOTHING = { kind: null, lists: [], length: null };

const MASTER = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="group_aud",NAME="audio_3",DEFAULT=YES,CHANNELS="1",URI="audio/index.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=884352,RESOLUTION=640x360,CODECS="avc1.64001e,mp4a.40.2",AUDIO="group_aud"
360p/index.m3u8

#EXT-X-STREAM-INF:BANDWIDTH=5342960,RESOLUTION=1920x1080,CODECS="avc1.640028,mp4a.40.2",AUDIO="group_aud"
1080p/index.m3u8
`;

const AUDIO = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:4
#EXT-X-PLAYLIST-TYPE:VOD
#EXTINF:4.017056,
seg-0.ts
#EXTINF:3.993833,
seg-1.ts
#EXTINF:0.023222,
seg-2.ts
#EXT-X-ENDLIST
`;

const mpd = (attributes) => `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011"
	type="static"
	${attributes}
	minBufferTime="PT8.0S">
	<Period id="0" start="PT0.0S" duration="PT7S"></Period>
</MPD>`;

test('an HLS master lists its qualities and its separate audio, and has no length of its own', () => {
  assert.deepEqual(readOutline(MASTER, BASE), {
    kind: 'master',
    lists: ['audio', '360p', '1080p'].map(name => `http://127.0.0.1:8765/streams/hls/${name}/index.m3u8`),
    length: null,
  });
});

test("a master's addresses: absolute, from the root, on another server, with a query, listed twice", () => {
  const text = ['#EXTM3U',
    '#EXT-X-STREAM-INF:BANDWIDTH=1', '/root.m3u8?t=1',
    '#EXT-X-STREAM-INF:BANDWIDTH=2', '# a comment', '', 'https://cdn.example/a.m3u8',
    '#EXT-X-STREAM-INF:BANDWIDTH=3', '//cdn.example/b.m3u8',
    '#EXT-X-STREAM-INF:BANDWIDTH=4,AUDIO="backup"', '/root.m3u8?t=1',
    '#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=5,URI="iframes.m3u8"',
    '#EXT-X-MEDIA:TYPE=SUBTITLES,NAME="has, comma",URI="subs.m3u8"',
    '#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,NAME="none"'].join('\r\n');
  assert.deepEqual(readOutline(text, 'https://a.example/v/master.m3u8').lists, [
    'https://a.example/root.m3u8?t=1', 'https://cdn.example/a.m3u8', 'https://cdn.example/b.m3u8',
    'https://a.example/v/iframes.m3u8', 'https://a.example/v/subs.m3u8',
  ]);
});

test("an HLS playlist's length is the sum of its pieces", () => {
  const outline = readOutline(AUDIO, BASE);
  assert.equal(outline.kind, 'playlist');
  assert.deepEqual(outline.lists, []);
  assert.ok(Math.abs(outline.length - 8.034111) < 1e-6, String(outline.length));
  assert.equal(readOutline('\uFEFF#EXTM3U\r\n#EXTINF:10,A title, with 5 commas\r\na.ts\r\n#EXT-X-ENDLIST\r\n', BASE).length, 10);
});

test('a playlist that may still grow, or was cut off, has no length', () => {
  assert.deepEqual(readOutline(AUDIO.replace('#EXT-X-ENDLIST\n', ''), BASE), { kind: 'playlist', lists: [], length: null });
  assert.deepEqual(readOutline(AUDIO.slice(0, 120), BASE), { kind: 'playlist', lists: [], length: null });
  assert.equal(readOutline('#EXTM3U\n#EXT-X-ENDLIST\n', BASE).length, null, 'no pieces');
  assert.equal(readOutline('#EXTM3U\n#EXTINF:abc,\na.ts\n#EXT-X-ENDLIST\n', BASE).length, null, 'a broken one');
});

test("a DASH manifest's length is its mediaPresentationDuration", () => {
  const length = (duration) => readOutline(mpd(`mediaPresentationDuration="${duration}"`), BASE).length;
  assert.equal(length('PT1M0.0S'), 60);
  assert.equal(length('PT1H2M3.5S'), 3723.5);
  assert.equal(length('PT60S'), 60);
  assert.equal(length('P1DT1S'), 86401);
  assert.equal(length('P0Y0M0DT0H3M30.000S'), 210);
  for (const broken of ['', 'PT', 'P', '60', 'PT-5S', 'P1Y', 'PT0S']) assert.equal(length(broken), null, broken);
  assert.deepEqual(readOutline(mpd(''), BASE), { kind: 'dash', lists: [], length: null }, 'a period\'s length is not the video\'s');
  assert.equal(readOutline("<ns:MPD mediaPresentationDuration='PT5S'/>", BASE).length, 5);
});

test('anything else says nothing, and nothing throws', () => {
  for (const text of ['', '   ', null, undefined, '<!doctype html><title>Sign in</title>', '{"error":403}', 'MPD', '\0\0\0']) {
    assert.deepEqual(readOutline(text, BASE), NOTHING, String(text));
  }
  assert.deepEqual(readOutline('#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nhttp://[broken\n', BASE), { kind: 'master', lists: [], length: null });
  assert.deepEqual(readOutline(MASTER, 'not an address').lists, []);
});
