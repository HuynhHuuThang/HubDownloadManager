// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { canHaveButton, ENDLESS, groupStreams, chooseStream } from '../lib/player_match.js';

// A player as the content script reports it: an ordinary video playing a file, unless said otherwise.
const player = (facts = {}) => ({
  tag: 'video', address: 'https://a.example/clip.mp4', sources: [], length: 60, width: 640, height: 360,
  loop: false, muted: false, controls: true, failed: false, srcObject: false, ...facts,
});
const BLOB = 'blob:https://a.example/1';

test('a player of a web address gets a button, whatever the document loaded', () => {
  assert.equal(canHaveButton(player(), false), true);
  assert.equal(canHaveButton(player({ address: 'http://a.example/live.m3u8' }), false), true);
  assert.equal(canHaveButton(player({ length: null }), false), true, 'its length is not needed');
  assert.equal(canHaveButton(player({ failed: true }), false), false, 'the address does not load');
});

test('a video smaller than 200 x 112, lying or standing, is decoration', () => {
  const sized = (width, height, facts) => canHaveButton(player({ width, height, ...facts }), false);
  assert.equal(sized(200, 112), true);
  assert.equal(sized(199, 112), false);
  assert.equal(sized(178, 315), true, 'a portrait video in a 560 x 315 player (docs/issues/button_vanishes_on_portrait_videos.md)');
  assert.equal(sized(112, 200), true);
  assert.equal(sized(111, 300), false);
  assert.equal(sized(90, 160), false, 'a small portrait preview');
  assert.equal(sized(150, 150), false);
  assert.equal(sized(300, 111), false);
  assert.equal(sized(160, 90), false);
  assert.equal(sized(300, 40, { tag: 'audio' }), true, 'an audio bar is low');
});

test('a looping, muted video without controls is decoration, until any of the three changes', () => {
  const clip = { loop: true, muted: true, controls: false };
  assert.equal(canHaveButton(player(clip), false), false);
  assert.equal(canHaveButton(player({ ...clip, muted: false }), false), true, 'its sound was turned on');
  assert.equal(canHaveButton(player({ ...clip, controls: true }), false), true);
  assert.equal(canHaveButton(player({ ...clip, loop: false }), false), true);
  assert.equal(canHaveButton(player({ ...clip, address: BLOB }), true), false, 'a stream too');
  assert.equal(canHaveButton(player({ ...clip, tag: 'audio' }), false), true, 'the rule is for videos');
});

test('a player without a box on the page has no place for a button', () => {
  assert.equal(canHaveButton(player({ tag: 'audio', width: 0, height: 0 }), false), false);
  assert.equal(canHaveButton(player({ tag: 'audio', width: 300, height: 0 }), false), false);
});

test('a blob: player needs a playlist and a known, finite length', () => {
  const blob = (facts, hasPlaylist = true) => canHaveButton(player({ address: BLOB, ...facts }), hasPlaylist);
  assert.equal(blob({}), true);
  assert.equal(blob({}, false), false, 'nothing explains the stream');
  assert.equal(blob({ length: null }), false, 'not loaded yet');
  assert.equal(blob({ length: ENDLESS }), false, 'a live stream');
  assert.equal(blob({ length: 0 }), false, 'nothing in it yet');
  assert.equal(blob({ failed: true }), false);
});

test('<source> files count only while the player has no address of its own', () => {
  const waiting = { address: '', length: null };
  assert.equal(canHaveButton(player({ ...waiting, sources: ['https://a.example/a.webm', 'https://a.example/a.mp4'] }), false), true);
  assert.equal(canHaveButton(player({ ...waiting, sources: ['blob:https://a.example/2', 'data:video/mp4;base64,AA'] }), false), false);
  assert.equal(canHaveButton(player(waiting), true), false, 'nothing to download yet');
  assert.equal(canHaveButton(player({ address: BLOB, sources: ['https://a.example/a.mp4'] }), false), false);
});

test('a camera, a call and other addresses never get one', () => {
  assert.equal(canHaveButton(player({ srcObject: true, address: '', sources: ['https://a.example/a.mp4'] }), true), false);
  for (const address of ['data:video/mp4;base64,AA', 'file:///C:/a.mp4', 'chrome-extension://x/a.mp4', 'not an address']) {
    assert.equal(canHaveButton(player({ address }), true), false, address);
  }
});

test('facts that make no sense are not a player', () => {
  for (const facts of [undefined, null, {}, 'x', { ...player(), width: 'wide' }]) assert.equal(canHaveButton(facts, true), false);
});

// --- Which stream fits (16.3) ---------------------------------------------------

const master = (name, lists) => [{ url: `${name}/master.m3u8`, tag: 'HLS' }, { kind: 'master', lists: lists.map(l => `${name}/${l}`), length: null }];
const playlist = (url, length) => [{ url, tag: 'HLS' }, { kind: 'playlist', lists: [], length }];
const manifest = (url, length) => [{ url, tag: 'DASH' }, { kind: 'dash', lists: [], length }];
const unread = (url) => [{ url, tag: 'HLS' }, undefined];
// A whole HLS video as its player loads it: the master, one quality, the separate audio.
const video = (name, length) => [master(name, ['1080p', '360p', 'audio']), playlist(`${name}/360p`, length), playlist(`${name}/audio`, length + 0.02)];

// streamsOf takes [captured playlist, what reading it gave] pairs, in the order they were loaded.
const streamsOf = (...pairs) => groupStreams(pairs.map(([item]) => item), new Map(pairs.map(([item, outline]) => [item.url, outline])));
const blobPlayer = (length) => player({ address: BLOB, length });
// choose says what a click would do: the address it downloads, or ['list', address, 'fits', …].
function choose(length, streams, blobPlayers = 1) {
  const choice = chooseStream(blobPlayer(length), streams, blobPlayers);
  return choice.stream ? choice.stream.url : ['list', ...choice.list.flatMap(s => (s.fits ? [s.url, 'fits'] : [s.url]))];
}

test('a master and the playlists it lists are one stream, with the length of a loaded one', () => {
  assert.deepEqual(streamsOf(...video('a', 60)), [{ url: 'a/master.m3u8', tag: 'HLS', kind: 'master', length: 60.02 }]);
  assert.deepEqual(streamsOf(...video('a', 60).reverse()).map(s => s.url), ['a/master.m3u8'], 'in any order');
  assert.deepEqual(streamsOf(playlist('b.m3u8', 30), ...video('a', 60), manifest('c.mpd', 8)).map(s => [s.url, s.length]),
    [['b.m3u8', 30], ['a/master.m3u8', 60.02], ['c.mpd', 8]]);
  assert.deepEqual(streamsOf(), []);
});

test('one click downloads the only stream that fits', () => {
  assert.equal(choose(60, streamsOf(...video('a', 60))), 'a/master.m3u8');
  assert.equal(choose(60, streamsOf(manifest('c.mpd', 60))), 'c.mpd');
  assert.equal(choose(60, streamsOf(playlist('b.m3u8', 60))), 'b.m3u8');
});

test('the advert before the video, and the video before this one, do not fit', () => {
  const streams = streamsOf(...video('advert', 8), ...video('film', 60));
  assert.equal(choose(60, streams), 'film/master.m3u8');
  assert.equal(choose(8, streams), 'advert/master.m3u8', 'while the advert plays, it is what the player shows');
  assert.equal(choose(30, streamsOf(...video('first', 60), ...video('second', 30))), 'second/master.m3u8');
});

test('two players in one document each get their own', () => {
  const streams = streamsOf(...video('a', 60), ...video('b', 30));
  assert.equal(choose(60, streams, 2), 'a/master.m3u8');
  assert.equal(choose(30, streams, 2), 'b/master.m3u8');
});

test('lengths fit within 2 s or 1 %, whichever is larger', () => {
  const fits = (length, streamLength) => choose(length, streamsOf(manifest('c.mpd', streamLength)), 2) === 'c.mpd';
  assert.equal(fits(60, 62), true);
  assert.equal(fits(60, 62.1), false);
  assert.equal(fits(60, 57.9), false);
  assert.equal(fits(3600, 3636), true);
  assert.equal(fits(3600, 3637), false);
});

test('several that fit, or none: the list, the fitting ones first, then the newest', () => {
  assert.deepEqual(choose(60, streamsOf(...video('a', 60), manifest('x.mpd', 8), ...video('b', 60.5), manifest('y.mpd', 9))),
    ['list', 'b/master.m3u8', 'fits', 'a/master.m3u8', 'fits', 'y.mpd', 'x.mpd']);
  assert.deepEqual(choose(60, streamsOf(manifest('x.mpd', 8))), ['list', 'x.mpd'], 'one stream, of another length');
  const ten = Array.from({ length: 10 }, (_, i) => manifest(`${i}.mpd`, 8));
  assert.deepEqual(choose(60, streamsOf(...ten)), ['list', ...[9, 8, 7, 6, 5, 4, 3, 2].map(i => `${i}.mpd`)], 'at most 8');
});

test('one stream without a length downloads only for the only blob: player', () => {
  assert.equal(choose(60, streamsOf(unread('a.m3u8'))), 'a.m3u8');
  assert.equal(choose(60, streamsOf(master('a', ['1080p']))), 'a/master.m3u8', 'none of its playlists could be read');
  assert.deepEqual(choose(60, streamsOf(unread('a.m3u8')), 2), ['list', 'a.m3u8']);
  assert.deepEqual(choose(60, streamsOf(unread('a.m3u8'), unread('b.m3u8'))), ['list', 'b.m3u8', 'a.m3u8']);
});

// Its links redirected, or it couldn't be read: the playlist may be one quality of that master, or its sound alone.
test('a lone HLS playlist next to a master of unknown length is never taken without asking', () => {
  assert.deepEqual(choose(60, streamsOf(master('a', ['360p']), playlist('cdn/360p', 60))), ['list', 'cdn/360p', 'fits', 'a/master.m3u8']);
  assert.deepEqual(choose(60, streamsOf(unread('a/master.m3u8'), playlist('a/360p', 60))), ['list', 'a/360p', 'fits', 'a/master.m3u8']);
  assert.equal(choose(60, streamsOf(master('next', ['360p']), ...video('film', 60))), 'film/master.m3u8', 'a whole video that fits is sure');
  assert.equal(choose(60, streamsOf(master('next', ['360p']), manifest('film.mpd', 60))), 'film.mpd');
});

test('a player whose length is not known is never matched', () => {
  assert.deepEqual(choose(null, streamsOf(...video('a', 60))), ['list', 'a/master.m3u8']);
  assert.deepEqual(choose(ENDLESS, streamsOf(unread('a.m3u8'))), ['list', 'a.m3u8']);
});
