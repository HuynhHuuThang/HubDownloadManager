// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { makeReport, REASONS } from '../lib/problem_report.js';
import { addEvents, describeAddress } from '../lib/history.js';
import { judgePlayer } from '../lib/player_match.js';

const NOW = new Date(2026, 11, 12, 23, 5, 0).getTime(); // the report shows this computer's own time
const VIDEO = 'https://cdn.example/key-123/videoplayback?sig=SECRET';
const at = (ms) => ({ at: NOW + ms, frame: 'DOC-A', site: 'https://player.example/…/embed', player: 1 });
const report = (facts = {}) => makeReport({ version: '1.6.0', browser: 'Mozilla/5.0 Chrome/143.0.0.0 Safari/537.36', now: NOW, ...facts });

test('a button lost to the size rule reads as just that', () => {
  const judged = (ms, width, length) => ({ ...at(ms), event: 'player', tag: 'video', ...judgePlayer({ tag: 'video', address: VIDEO, width, height: 315 }, false), width, height: 315, length, ...describeAddress(VIDEO) });
  const text = report({
    history: addEvents(undefined, [judged(120, 560, null), { ...at(300), event: 'shown', cause: 'intro', left: 420, top: 8, windowWidth: 560, windowHeight: 315 }, judged(900, 100, 412.781)]),
    captured: { items: [{ url: VIDEO, kind: 'media', contentType: 'video/mp4', size: 20435096, capturedAt: new Date(NOW).toISOString(), documents: ['DOC-A'] }] },
    page: 'https://site.example/folder/a-video/?ref=SECRET', relay: { relay: 'connected', engine: { connected: true, version: '2.1.0' } },
  });
  const { mark } = describeAddress(VIDEO);
  for (const line of [
    'Media Sniffer 1.6.0, Chrome/143.0.0.0', 'HubDownload: running, version 2.1.0', 'This tab: https://site.example/…/a-video',
    `  1. 23:05:00.000  file, video/mp4, 19.5 MB  https://cdn.example/…/videoplayback #${mark}  (frame A)`,
    `  23:05:00.120  A1 video  BUTTON: it plays a file. 560 x 315 px, length unknown. https://cdn.example/…/videoplayback #${mark} = media 1`,
    '  23:05:00.300  A1  the button shows by itself, the first time on screen, at 420, 8 in a window of 560 x 315',
    `  23:05:00.900  A1 video  NO BUTTON: too small, so taken for a preview (the limit is 200 x 112, lying or standing). 100 x 315 px, 412.8 s. https://cdn.example/…/videoplayback #${mark} = media 1`,
    '  A = https://player.example/…/embed',
  ]) assert.ok(text.split('\n').includes(line), `${line}\nis missing from:\n${text}`);
  assert.doesNotMatch(text, /SECRET|key-123|folder/);
});

test('every reason the rules give has a sentence', () => {
  const player = (facts) => ({ tag: 'video', address: VIDEO, sources: [], length: 60, width: 640, height: 360, ...facts });
  const blob = { address: 'blob:https://a.example/1' };
  const given = [
    [player(), false], [player({ address: '', sources: [VIDEO] }), false], [player(blob), true], [player({ width: 0 }), false], [player({ srcObject: true }), false],
    [player({ failed: true }), false], [player({ width: 90, height: 160 }), false], [player({ loop: true, muted: true }), false], [player(blob), false],
    [player({ ...blob, length: null }), true], [player({ ...blob, length: 'endless' }), true], [player({ address: '' }), false],
  ].map(([facts, hasPlaylist]) => judgePlayer(facts, hasPlaylist).reason);
  assert.deepEqual(given, Object.keys(REASONS));
});

test('a click and what came of it', () => {
  const text = report({ history: addEvents(undefined, [
    { ...at(0), event: 'click', ...describeAddress(VIDEO) },
    { ...at(40), event: 'answer', state: 'added', message: 'Added to HubDownload', batch: 'b7', ms: 40 },
    { ...at(90), event: 'answer', state: 'refused', message: 'the list is broken', ms: 9 },
    { ...at(95), event: 'starting' },
    { ...at(97), event: 'failed', message: 'it is live', batch: 'b7' },
    { at: NOW + 99, event: 'popup', ok: true, message: 'Added to HubDownload', batch: 'b8', ...describeAddress(VIDEO) },
  ]) });
  assert.match(text, /A1 {2}CLICK\. https:\/\/cdn\.example/);
  assert.match(text, /A1 {2}ADDED after 40 ms: Added to HubDownload \(batch b7\)/);
  assert.match(text, /A1 {2}REFUSED after 9 ms: the list is broken\n/);
  assert.match(text, /A1 {2}HubDownload wasn't running: starting it\n/);
  assert.match(text, /A1 {2}FAILED after it was added: it is live \(batch b7\)/);
  assert.match(text, /99 {2}Download in the popup: ADDED: Added to HubDownload \(batch b8\)/);
});

test('the switch in the popup is in the report, as it is now and when it was turned', () => {
  assert.match(report(), /\nDownload button on players: on\n/);
  const text = report({ switchedOn: false, history: addEvents(undefined, [{ ...at(0), event: 'off' }, { ...at(9), event: 'on' }]) });
  assert.match(text, /\nDownload button on players: SWITCHED OFF in the popup/);
  assert.match(text, /switched off in the popup\n.*switched on in the popup\n/);
});

test('a tab with nothing to say says so, and how HubDownload is', () => {
  const text = report();
  assert.match(text, /MEDIA FOUND ON THIS PAGE \(0\)\n {2}None\./);
  assert.match(text, /no video or audio player was seen/);
  assert.match(text, /This tab: unknown/);
  const state = (relay) => report({ relay }).match(/HubDownload: (.*)/)[1];
  assert.equal(state(undefined), 'not asked yet');
  assert.equal(state({ relay: 'down', notInstalled: true }), "its relay isn't installed for Chrome");
  assert.equal(state({ relay: 'down', error: 'Native host has exited.' }), 'the relay is down: Native host has exited.');
  assert.equal(state({ relay: 'connected', engine: { connected: false, message: "the engine isn't running" } }), "not running: the engine isn't running");
});
