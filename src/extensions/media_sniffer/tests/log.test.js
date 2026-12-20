// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { logEntry, addToLog, needsRecapture, badgeText, recaptureList, fileNameOf } from '../lib/log.js';

const tab = { url: 'https://site.example/watch?v=1', title: 'Watch 1' };

function captured(url, headers = [], extra = {}) {
  return {
    url, kind: 'media', contentType: 'video/mp4', size: 1234, capturedAt: '2026-11-07T10:00:00.000Z',
    requestHeaders: headers, ...extra,
  };
}

test('an entry keeps what a download needs, and only the non-secret headers', () => {
  const { entry, auth } = logEntry(captured('https://cdn.example/v.mp4', [
    { name: 'Referer', value: 'https://site.example/watch?v=1' },
    { name: 'User-Agent', value: 'Chrome/140' },
    { name: 'Accept', value: '*/*' },
  ]), tab);
  assert.deepEqual(entry, {
    url: 'https://cdn.example/v.mp4', page: 'https://site.example/watch?v=1', title: 'Watch 1',
    contentType: 'video/mp4', size: 1234, capturedAt: '2026-11-07T10:00:00.000Z', kind: 'media',
    headers: { Referer: 'https://site.example/watch?v=1', 'User-Agent': 'Chrome/140' },
  });
  assert.equal(auth, '');
});

test('an Authorization value goes apart; the entry only says it had one', () => {
  const { entry, auth } = logEntry(captured('https://api.example/v.mp4', [
    { name: 'authorization', value: 'Bearer SECRET' },
    { name: 'Cookie', value: 'sid=never' }, // capture drops these; the log would too
  ]), null);
  assert.equal(auth, 'Bearer SECRET');
  assert.equal(entry.hasAuthorization, true);
  assert.doesNotMatch(JSON.stringify(entry), /SECRET|sid=never/);
  assert.equal(entry.page, undefined);
});

test('playlists keep their v2 tag, scanned items say so', () => {
  const { entry } = logEntry(captured('https://c.example/m.m3u8', [], { kind: 'playlist', tag: 'v2', scanned: true, size: null }), tab);
  assert.equal(entry.kind, 'playlist');
  assert.equal(entry.tag, 'v2');
  assert.equal(entry.scanned, true);
  assert.equal(entry.size, undefined);
});

test('one entry per exact URL: the first capture stays', () => {
  const a = logEntry(captured('https://c.example/a.mp4'), tab).entry;
  const again = logEntry(captured('https://c.example/a.mp4', [], { size: 99 }), tab).entry;
  const query = logEntry(captured('https://c.example/a.mp4?x=1'), tab).entry;
  let log = addToLog(undefined, a);
  const same = addToLog(log, again);
  assert.equal(same, log, 'the same log back: nothing to write');
  log = addToLog(log, query);
  assert.deepEqual(log.map(e => [e.url, e.size]), [['https://c.example/a.mp4', 1234], ['https://c.example/a.mp4?x=1', 1234]]);
});

test('a later capture with Authorization marks the entry', () => {
  const plain = logEntry(captured('https://c.example/a.mp4'), tab).entry;
  const withAuth = logEntry(captured('https://c.example/a.mp4', [{ name: 'Authorization', value: 'x' }], { size: 99 }), null).entry;
  const log = addToLog(addToLog([], plain), withAuth);
  assert.equal(log.length, 1);
  assert.equal(log[0].hasAuthorization, true);
  assert.equal(log[0].size, 1234, 'the first capture stays');
  assert.equal(log[0].page, 'https://site.example/watch?v=1');
  assert.equal(plain.hasAuthorization, undefined, 'the old entry is not changed in place');
});

test('re-capture needed: had Authorization and the session lost it', () => {
  const e = { url: 'https://c.example/a.mp4', hasAuthorization: true };
  assert.equal(needsRecapture(e, { 'https://c.example/a.mp4': 'Bearer x' }), false);
  assert.equal(needsRecapture(e, {}), true);
  assert.equal(needsRecapture(e), true);
  assert.equal(needsRecapture({ url: 'https://c.example/b.mp4' }, {}), false);
});

test('the badge says REC on every tab while logging, else the count', () => {
  assert.equal(badgeText(true, 0), 'REC');
  assert.equal(badgeText(true, 3), 'REC');
  assert.equal(badgeText(false, 3), '3');
  assert.equal(badgeText(false, 0), '');
});

test('recaptureList names each entry that needs re-capture, with the page to open', () => {
  const log = [
    { url: 'https://api.example/media/clip%201.mp4?sig=x', page: 'https://site.example/watch/1', title: 'Episode 1', hasAuthorization: true },
    { url: 'https://api.example/media/plain.mp4', page: 'https://site.example/watch/2', title: 'Plain' },
    { url: 'https://api.example/media/two.mp4', page: 'https://site.example/watch/2', hasAuthorization: true },
    { url: 'https://api.example/media/kept.mp4', page: 'https://site.example/watch/3', hasAuthorization: true },
    { url: 'https://api.example/media/', hasAuthorization: true },
  ];
  const auths = { 'https://api.example/media/kept.mp4': 'Bearer still-here' };
  assert.deepEqual(recaptureList(log, auths), [
    { url: 'https://api.example/media/clip%201.mp4?sig=x', name: 'clip 1.mp4', where: 'Episode 1', page: 'https://site.example/watch/1' },
    { url: 'https://api.example/media/two.mp4', name: 'two.mp4', where: 'site.example', page: 'https://site.example/watch/2' },
    { url: 'https://api.example/media/', name: 'https://api.example/media/', where: 'api.example', page: '' },
  ]);
  assert.deepEqual(recaptureList(undefined, undefined), []);
});

test('recaptureList never offers a page that is not a web page', () => {
  const [row] = recaptureList([{ url: 'https://a.example/v.mp4', page: 'javascript:alert(1)', hasAuthorization: true }], {});
  assert.equal(row.page, '');
  assert.equal(row.where, 'a.example');
});

test('fileNameOf reads the last part of the path', () => {
  assert.equal(fileNameOf('https://a.example/x/My%20Video.mp4?t=1'), 'My Video.mp4');
  assert.equal(fileNameOf('https://a.example/x/bad%E0.mp4'), 'bad%E0.mp4');
  assert.equal(fileNameOf('not a url'), 'not a url');
});

test('a signed URL gives the entry its expiry (T20)', () => {
  const { entry } = logEntry(captured('https://d1.cloudfront.net/v.mp4?Expires=1794049200&Signature=x'), tab);
  assert.equal(entry.expiresAt, '2026-11-07T11:00:00Z');
  assert.equal(logEntry(captured('https://cdn.example/v.mp4'), tab).entry.expiresAt, undefined);
});
