// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The words of the links page (docs/spec/subpage_scan.md, contract 5): the summary line, the harvest list, the page
// groups, the storage line, and which harvest is shown.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  summaryLine, harvestLine, groupTitle, sizeLine, bytes, chooseHarvest, selectButton, answerOf, NO_ANSWER,
} from '../lib/link_view.js';

const harvest = (fields = {}) => ({
  harvestId: 'h-20261122-102500-a1b2c3', site: '127.0.0.1:8765', mode: 'tab', state: 'done', startedAt: 0,
  pages: Array.from({ length: 12 }, (_, i) => i + 1),
  counts: { kept: 418, removedAsRepeated: 1206, pagesScanned: 11, pagesFailed: 1 },
  ...fields,
});

test('summary line of an ended harvest: the spec example', () => {
  assert.equal(summaryLine(harvest()), '11 pages scanned · 1 failed · 418 links kept · 1,206 removed as repeated (on 3+ pages)');
});

test('summary line: no "failed" part when none failed, and singulars', () => {
  const h = harvest({ counts: { kept: 1, removedAsRepeated: 0, pagesScanned: 1, pagesFailed: 0 }, pages: [1] });
  assert.equal(summaryLine(h), '1 page scanned · 1 link kept · 0 removed as repeated (on 3+ pages)');
});

test('summary line of a harvest still scanning (or paused) says how far it got', () => {
  const counts = { kept: 21, removedAsRepeated: 0, pagesScanned: 3, pagesFailed: 1 };
  assert.equal(summaryLine(harvest({ state: 'scanning', counts })),
    'Scanning: 4 of 12 pages read · 1 failed · 21 links kept · 0 removed as repeated (on 3+ pages)');
  assert.match(summaryLine(harvest({ state: 'paused', counts })), /^Paused: 4 of 12 pages read/);
});

test('harvest list line: date, mode, kept count, state', () => {
  const when = (ms) => `T${ms}`;
  assert.equal(harvestLine(harvest({ startedAt: 5 }), when), 'T5 · Real tab · 418 kept · done');
  assert.equal(harvestLine(harvest({ mode: 'fetch', state: 'scanning' }), when), 'T0 · Background · 418 kept · scanning');
});

test('group title', () => {
  assert.equal(groupTitle(1, 37), 'Page 1 · 37 links');
  assert.equal(groupTitle(12, 1), 'Page 12 · 1 link');
  assert.equal(groupTitle(2, 1500), 'Page 2 · 1,500 links');
});

test('bytes and the storage line: IndexedDB\'s own share when Chrome gives it, else the whole extension', () => {
  assert.equal(bytes(512), '512 bytes');
  assert.equal(bytes(2048), '2.0 KB');
  assert.equal(bytes(5.5 * 1024 * 1024), '5.5 MB');
  assert.equal(bytes(3 * 1024 ** 3), '3.0 GB');
  assert.equal(sizeLine({ usage: 9_000_000, usageDetails: { indexedDB: 1_258_291 } }), 'The link log takes about 1.2 MB (all harvests).');
  assert.equal(sizeLine({ usage: 2048 }), "This extension's storage takes about 2.0 KB (the link log is part of it).");
  assert.equal(sizeLine(null), '');
});

test('which harvest is shown: the one asked for if it exists, else the newest, else none', () => {
  const list = [{ harvestId: 'h-new' }, { harvestId: 'h-old' }];
  assert.equal(chooseHarvest(list, 'h-old'), 'h-old');
  assert.equal(chooseHarvest(list, 'h-gone'), 'h-new');
  assert.equal(chooseHarvest(list, null), 'h-new');
  assert.equal(chooseHarvest([], 'h-old'), null);
});

test('the filter: plain text, case-insensitive, anywhere in the address; empty or spaces match all', async () => {
  const { matcher } = await import('../lib/link_view.js');
  const post = matcher(' /POST/1 ');
  assert.equal(post('https://t.com/post/12/'), true);
  assert.equal(post('https://t.com/post/2/'), false);
  assert.equal(matcher('.*')('https://t.com/a'), false, 'not a pattern: the two characters as typed');
  assert.equal(matcher('')('x'), true);
  assert.equal(matcher('   ')('x'), true);
});

test('the match line, group titles while filtering, a group box\'s state', async () => {
  const { matchLine, groupState } = await import('../lib/link_view.js');
  assert.equal(matchLine('', 84, 84), '');
  assert.equal(matchLine('/post/1', 42, 418), '42 of 418 match');
  assert.equal(matchLine('zzz', 0, 1500), '0 of 1,500 match');
  assert.equal(groupTitle(1, 3, 37), 'Page 1 · 3 of 37 links');
  assert.equal(groupTitle(1, 37, 37), 'Page 1 · 37 links');
  const picked = new Set(['a', 'b']);
  assert.equal(groupState(['a', 'b'], picked), 'all');
  assert.equal(groupState(['a', 'c'], picked), 'some');
  assert.equal(groupState(['c'], picked), 'none');
  assert.equal(groupState([], picked), 'none');
});

test('the select button selects what the filter shows, then unselects it on the second click', () => {
  const urls = ['https://t.com/a', 'https://t.com/b'];
  assert.deepEqual(selectButton('', urls, new Set()), { label: 'Select all 2', unselect: false, disabled: false });
  assert.deepEqual(selectButton('', urls, new Set(['https://t.com/a'])), { label: 'Select all 2', unselect: false, disabled: false });
  assert.deepEqual(selectButton('', urls, new Set(urls)), { label: 'Unselect all 2', unselect: true, disabled: false });
  assert.deepEqual(selectButton('/a', ['https://t.com/a'], new Set()), { label: 'Select the 1 matching', unselect: false, disabled: false });
  assert.deepEqual(selectButton('/a', ['https://t.com/a'], new Set(urls)), { label: 'Unselect the 1 matching', unselect: true, disabled: false });
  assert.deepEqual(selectButton('zzz', [], new Set(urls)), { label: 'Select the 0 matching', unselect: false, disabled: true });
  assert.equal(selectButton('', Array.from({ length: 1234 }, (_, i) => `u${i}`), new Set()).label, 'Select all 1,234');
});

test('an answer from background.js: undefined (no handler took it) is an error, never a success', () => {
  assert.deepEqual(answerOf(undefined), { error: NO_ANSWER });
  assert.deepEqual(answerOf(null), { error: NO_ANSWER });
  assert.match(NO_ANSWER, /Reload the extension/);
  assert.deepEqual(answerOf({ ok: true, deleted: 3 }), { ok: true, deleted: 3 });
  assert.deepEqual(answerOf({ error: 'no harvest h-x' }), { error: 'no harvest h-x' });
});
