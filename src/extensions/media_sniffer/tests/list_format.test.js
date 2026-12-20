// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { exportList, exportText, exportHeaders, hasCredentials, rfc3339, listFromLog } from '../lib/list_format.js';

const read = (name) => readFileSync(new URL(`../../../../tests/fixtures/lists/${name}`, import.meta.url), 'utf8').replace(/\r\n/g, '\n');
const NOW = new Date('2026-11-07T10:30:00Z');

// The shared fixture (T20): the engine's TestExportMatchesTheSharedFixtures checks the same two files, and
// that its Parse (hubdl validate) accepts them with no problem.
test('the export is byte for byte what the engine writes, with and without credentials', () => {
  const source = JSON.parse(read('export_source.json'));
  const before = structuredClone(source);
  assert.equal(exportText(source, { now: NOW }), read('exported.json'));
  assert.equal(exportText(source, { now: NOW, withCredentials: true }), read('exported_credentials.json'));
  assert.deepEqual(source, before, 'the list it was given is not changed');
});

test('without the opt-in: no Cookie or Authorization in any case, no cookies, includesCredentials false', () => {
  const out = exportList({
    defaults: { headers: { COOKIE: 'a=secret', Referer: 'https://r.example/' } },
    items: [{
      url: 'https://a.example/v.mp4',
      headers: { authorization: 'Bearer secret', 'User-Agent': 'UA' },
      cookies: [{ name: 'sid', value: 'secret' }],
    }],
  }, { now: NOW });
  assert.doesNotMatch(JSON.stringify(out), /secret/);
  assert.equal(out.includesCredentials, false);
  assert.deepEqual(out.defaults, { headers: { Referer: 'https://r.example/' } });
  assert.deepEqual(out.items[0], { url: 'https://a.example/v.mp4', headers: { 'User-Agent': 'UA' } });
});

test('with the opt-in, a credential only in the defaults still counts', () => {
  const out = exportList({ defaults: { headers: { Cookie: 'a=1' } }, items: [{ url: 'https://a.example/v.mp4' }] },
    { now: NOW, withCredentials: true });
  assert.equal(out.includesCredentials, true);
  assert.equal(exportList({ items: [{ url: 'x', headers: { Authorization: '' } }] }, { withCredentials: true }).includesCredentials, false,
    'an empty header holds nothing');
});

test('empty fields are left out as Go leaves them out, in Go\'s order', () => {
  const out = exportList({
    items: [{
      expect: { size: 0, sha256: '' }, size: 0, title: '', url: 'https://a.example/v.mp4', kind: 'media',
      hasAuthorization: true, capturedAt: '0001-01-01T00:00:00Z', headers: {}, cookies: [],
    }],
  }, { now: NOW });
  assert.deepEqual(Object.keys(out), ['format', 'version', 'createdAt', 'includesCredentials', 'items']);
  assert.deepEqual(out.items[0], { url: 'https://a.example/v.mp4', expect: {} });
});

test('times are written as Go writes them', () => {
  assert.equal(rfc3339(new Date('2026-11-07T10:30:00.000Z')), '2026-11-07T10:30:00Z');
  assert.equal(rfc3339(new Date('2026-11-07T10:30:00.120Z')), '2026-11-07T10:30:00.12Z');
  const [item] = exportList({ items: [{ url: 'u', capturedAt: '2026-11-07T10:30:00.500Z', expiresAt: '2026-11-07T17:30:00+00:00' }] }).items;
  assert.equal(item.capturedAt, '2026-11-07T10:30:00.5Z');
  assert.equal(item.expiresAt, '2026-11-07T17:30:00Z');
  const [kept] = exportList({ items: [{ url: 'u', capturedAt: '2026-11-07T17:30:00.000+07:00' }] }).items;
  assert.equal(kept.capturedAt, '2026-11-07T17:30:00+07:00');
});

test('strings are escaped as Go escapes them', () => {
  const text = exportText({ items: [{ url: 'https://a.example/v.mp4?a=1&b=<2>', title: 'a"b\\c\nd\te\bf\fg h\u0001\ud800' }] }, { now: NOW });
  assert.match(text, /"url": "https:\/\/a\.example\/v\.mp4\?a=1&b=<2>"/);
  assert.ok(text.includes('"title": "a\\"b\\\\c\\nd\\te\\bf\\fg\\u2028h\\u0001�"'), text);
  assert.ok(text.endsWith('\n  ]\n}\n'));
});

test('headers are sorted by name; hasCredentials matches the engine\'s', () => {
  assert.deepEqual(Object.keys(exportHeaders({ b: '1', A: '2', a: '3' }, false)), ['A', 'a', 'b']);
  assert.equal(exportHeaders({ Cookie: 'x' }, false), undefined);
  assert.equal(hasCredentials({ cookies: [{}] }), true);
  assert.equal(hasCredentials({ headers: { cookie: 'x' } }), true);
  assert.equal(hasCredentials({ headers: { 'X-Auth': 'x' } }), false);
  assert.equal(hasCredentials(undefined), false);
});

test('a list from the log keeps the format\'s fields only', () => {
  const list = listFromLog([{
    url: 'https://a.example/v.mp4', page: 'https://a.example/', title: 'A', contentType: 'video/mp4', size: 5,
    capturedAt: '2026-11-07T10:00:00.000Z', expiresAt: '2026-11-07T11:00:00Z', headers: { Referer: 'https://a.example/' },
    kind: 'media', scanned: true, hasAuthorization: true, fileName: 'mine.mp4', folder: 'trip',
  }]);
  assert.deepEqual(exportList(list, { now: NOW }).items, [{
    url: 'https://a.example/v.mp4', page: 'https://a.example/', title: 'A', fileName: 'mine.mp4', folder: 'trip',
    contentType: 'video/mp4', size: 5, capturedAt: '2026-11-07T10:00:00Z', expiresAt: '2026-11-07T11:00:00Z',
    headers: { Referer: 'https://a.example/' },
  }]);
  assert.deepEqual(listFromLog(undefined), { items: [] });
});
