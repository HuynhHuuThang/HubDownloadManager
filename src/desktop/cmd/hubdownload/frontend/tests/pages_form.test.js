// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"
//
// The Settings page's Pagination Controller section (spec contract 15.5): reading the boxes, and the activity lines.
// Moved from the extension (its lib/pagessettings.js) with the Settings page.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseAllowed, parseWait, formFromSettings, readForm, activityRows, shortId } from '../pages_form.js';

const A = 'abcdefghijklmnopabcdefghijklmnop';
const B = 'ponmlkjihgfedcbaponmlkjihgfedcba';

test('allowed controllers: one ID per line, blank lines and spaces ignored, repeats once', () => {
  assert.deepEqual(parseAllowed(`  ${A}  \n\n${B}\r\n${A}\n`), { ok: true, ids: [A, B] });
  assert.deepEqual(parseAllowed(''), { ok: true, ids: [] }, 'empty: the feature is off');
  assert.deepEqual(parseAllowed('  \n '), { ok: true, ids: [] });
});

test('a wrong line is named, with what is wrong, and nothing is kept', () => {
  const read = parseAllowed(`${A}\nnot-an-id\n${A.slice(0, 31)}\n${A.toUpperCase()}\n${'z'.repeat(32)}`);
  assert.equal(read.ok, false);
  assert.equal(read.ids, undefined);
  assert.deepEqual(read.errors.map(e => e.line), [2, 3, 4, 5], 'Chrome IDs use only the letters a to p');
  assert.match(read.errors[0].message, /^Line 2: "not-an-id" isn't an extension ID: 32 letters from a to p$/);
  assert.match(read.errors[1].message, /^Line 3: /);
});

test('a very long wrong line is shortened in the message', () => {
  const read = parseAllowed('x'.repeat(500));
  assert.ok(read.errors[0].message.length < 120);
});

test('the wait: a whole number of seconds from 0 to 60', () => {
  assert.deepEqual(parseWait(' 2 '), { ok: true, value: 2 });
  assert.deepEqual(parseWait('0'), { ok: true, value: 0 });
  assert.deepEqual(parseWait('60'), { ok: true, value: 60 });
  for (const bad of ['', '61', '-1', '1.5', 'two', '1e1']) {
    const read = parseWait(bad);
    assert.equal(read.ok, false, bad);
    assert.equal(read.message, 'A whole number of seconds from 0 to 60');
  }
});

test('the form from the engine\'s settings, and back', () => {
  const form = formFromSettings({ allowed: [A, B], settleS: 5, saved: true, receivers: [] });
  assert.deepEqual(form, { allowed: `${A}\n${B}`, wait: '5' });
  assert.deepEqual(formFromSettings({ allowed: [], settleS: 2 }), { allowed: '', wait: '2' });
  assert.deepEqual(formFromSettings(undefined), { allowed: '', wait: '2' }, 'nothing loaded yet: the defaults');
  const back = readForm(form);
  assert.deepEqual(back, { ok: true, settings: { allowed: [A, B], settleS: 5 } });
  const bad = readForm({ allowed: 'nope', wait: '99' });
  assert.equal(bad.ok, false);
  assert.ok(bad.errors.allowed);
  assert.ok(bad.errors.wait);
});

test('activity rows: newest first, at most 50, each line said in words', () => {
  const at = Date.UTC(2026, 10, 21, 9, 30, 5);
  const log = [
    { at, dir: 'in', controller: B, type: 'hello', result: 'not_allowed' },
    { at: at + 1000, dir: 'in', controller: A, type: 'go', pageId: 'p5', page: '5/12', result: 'ok' },
    { at: at + 2000, dir: 'out', controller: A, type: 'progress', pageId: 'p5', page: '5/12', text: 'looking for media', result: 'ok' },
    { at: at + 3000, dir: 'out', controller: A, type: 'done', pageId: 'p5', page: '5/12', text: 'ok · 3 files queued', result: 'unknown_page' },
    { at: at + 4000, dir: 'in', controller: A, type: 'status', pageId: 'p6', result: 'ok · working' },
  ];
  const rows = activityRows(log, { timeZone: 'UTC' });
  assert.equal(rows.length, 5);
  assert.deepEqual(rows[0], { time: '09:30:09', dir: 'in', controller: 'abcdefgh…', what: 'status p6', result: 'ok · working', bad: false });
  assert.deepEqual(rows[1], { time: '09:30:08', dir: 'out', controller: 'abcdefgh…', what: 'done p5 (5/12): ok · 3 files queued', result: 'unknown_page', bad: true });
  assert.equal(rows[2].what, 'progress p5 (5/12): looking for media');
  assert.equal(rows[3].what, 'go p5 (5/12)');
  assert.deepEqual(rows[4], { time: '09:30:05', dir: 'in', controller: 'ponmlkjihgfedcbaponmlkjihgfedcba', what: 'hello', result: 'not_allowed', bad: true });
  const many = Array.from({ length: 120 }, (_, i) => ({ at: at + i, dir: 'in', controller: A, type: 'status', pageId: `p${i}`, result: 'ok · unknown' }));
  const shown = activityRows(many, { timeZone: 'UTC' });
  assert.equal(shown.length, 50);
  assert.equal(shown[0].what, 'status p119');
  assert.deepEqual(activityRows(undefined), []);
});

test('a refused sender is shown in full, so its ID can be copied; an allowed one shortened', () => {
  assert.equal(shortId(A), 'abcdefgh…');
  assert.equal(shortId(undefined), '?');
});
