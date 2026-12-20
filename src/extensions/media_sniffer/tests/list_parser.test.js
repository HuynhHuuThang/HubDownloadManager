// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { parseList, problemText, sanitizeName, canonicalHeader } from '../lib/list_parser.js';

const read = (name) => readFileSync(new URL(`../../../../tests/fixtures/lists/${name}`, import.meta.url), 'utf8');

// The shared fixture (T22): the engine's TestProblemsMatchTheSharedFixtures wrote what Parse (hubdl validate)
// finds in each file. The extension's import must find the same: item, field and severity, in the same order.
test('import finds what hubdl validate finds, in every shared fixture', () => {
  const golden = JSON.parse(read('problems.json'));
  assert.ok(Object.keys(golden).length >= 7);
  for (const [file, want] of Object.entries(golden)) {
    const { list, problems } = parseList(read(file));
    assert.deepEqual(problems.map(({ item, field, severity }) => ({ item, field, severity })), want, file);
    assert.equal(list === null, want.some(p => p.severity === 'error'), `${file}: refused exactly when there is an error`);
  }
});

test('messages read like hubdl validate\'s', () => {
  const { problems } = parseList(read('broken.json'));
  assert.deepEqual(problems.map(problemText).slice(0, 4), [
    'error   defaults.folder: "../outside" must not contain ".."',
    'error   items[1].url: scheme "blob" is not allowed; use http or https',
    'error   items[2].fileName: "..\\\\..\\\\Windows\\\\evil.dll" must be a file name, not a path (put subfolders in "folder")',
    'warning items[3].fileName: changed "what?.mp4" to "what_.mp4" for Windows',
  ]);
  assert.equal(problemText(parseList(read('types.json')).problems[0]), 'error   items[0].expect.size: want a number, got string');
  assert.ok(parseList(read('odd.json')).problems.map(problemText).includes('error   items[2].fileName: "." must not be "." or ".."'));
  assert.match(problemText(parseList(read('truncated.json')).problems[0]), /^error {3}list: not valid JSON: /);
});

test('a good list comes back cleaned, with the defaults applied', () => {
  const { list, problems } = parseList('﻿' + read('example.json'));
  assert.deepEqual(problems, []);
  assert.equal(list.items.length, 2);
  const [a, b] = list.items;
  assert.equal(a.folder, 'batch-a', "an item's own folder wins");
  assert.equal(b.folder, 'my-site-test', 'the default folder fills in');
  assert.deepEqual(b.headers, { Referer: 'https://example.com/' });
  assert.deepEqual(a.headers, { Referer: 'https://example.com/videos/1', 'User-Agent': 'Mozilla/5.0' });
  assert.equal(a.expect.sha256, '9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08');
  assert.equal(list.includesCredentials, false);
});

test('warnings still load, cleaned', () => {
  const { list, problems } = parseList(JSON.stringify({ items: [
    { url: ' https://a.example/v.mp4 ', fileName: 'con.mp4', headers: { 'x-thing': '1', range: 'bytes=0-' } },
    { url: 'https://a.example/w.mp4', headers: { authorization: 'Bearer t' } },
  ] }));
  assert.deepEqual(problems.map(p => p.severity), ['warning', 'warning', 'warning']);
  assert.equal(list.items[0].url, 'https://a.example/v.mp4');
  assert.equal(list.items[0].fileName, '_con.mp4');
  assert.deepEqual(list.items[0].headers, { 'X-Thing': '1' });
  assert.equal(list.includesCredentials, true, 'marked as holding credentials');
});

test('names are cleaned as the engine cleans them', () => {
  assert.equal(sanitizeName('a<b>:c"d|e?f*g.mp4'), 'a_b__c_d_e_f_g.mp4');
  assert.equal(sanitizeName('name. . '), 'name');
  assert.equal(sanitizeName('LPT1.txt'), '_LPT1.txt');
  assert.equal(sanitizeName('com10.txt'), 'com10.txt');
  const long = sanitizeName('ü'.repeat(150) + '.mp4');
  assert.ok(new TextEncoder().encode(long).length <= 200);
  assert.ok(long.endsWith('ü.mp4'), 'whole characters, the extension kept');
  assert.equal(canonicalHeader('x-forwarded-FOR'), 'X-Forwarded-For');
  assert.equal(canonicalHeader('bad name'), 'bad name');
});

test('not a list at all', () => {
  for (const text of ['[]', '"x"', '42', 'null']) {
    const { list, problems } = parseList(text);
    assert.equal(list, null, text);
    assert.match(problems[0].message, /must be a JSON object/, text);
  }
  assert.deepEqual(parseList('{"items": {}}').problems.map(p => p.field), ['items']);
  assert.deepEqual(parseList('{}').problems.map(p => p.message), ['the list has no items']);
});

test('expect.duration: seconds for a stream job, never negative (spec v2 contract 9)', () => {
  const good = parseList(JSON.stringify({ items: [{ url: 'https://a.example/1.m3u8', expect: { duration: 12.5 } }] }));
  assert.deepEqual(good.problems, []);
  assert.equal(good.list.items[0].expect.duration, 12.5);
  const negative = parseList(JSON.stringify({ items: [{ url: 'https://a.example/2.m3u8', expect: { duration: -2 } }] }));
  assert.equal(negative.list, null, 'an error rejects the list');
  assert.equal(problemText(negative.problems[0]), 'error   items[0].expect.duration: must not be negative');
  const bad = parseList(JSON.stringify({ items: [{ url: 'https://a.example/3.m3u8', expect: { duration: '12' } }] }));
  assert.equal(problemText(bad.problems[0]), 'error   items[0].expect.duration: want a number, got string');
});
