// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { listItem, oneItemBatch, addResult } from '../lib/download.js';

const captured = {
  url: 'http://127.0.0.1:8000/videos/demo.mp4',
  kind: 'media',
  contentType: 'video/mp4',
  size: 52428800,
  capturedAt: '2026-11-06T10:00:00.000Z',
  requestHeaders: [
    { name: 'Accept', value: '*/*' },
    { name: 'Range', value: 'bytes=0-' },
    { name: 'referer', value: 'http://127.0.0.1:8000/' },
    { name: 'User-Agent', value: 'Mozilla/5.0 test' },
    { name: 'Sec-Fetch-Dest', value: 'video' },
  ],
};
const tab = { id: 7, url: 'http://127.0.0.1:8000/', title: 'Members-only video' };

test('a captured item becomes a list entry with only the headers a download needs', () => {
  assert.deepEqual(listItem(captured, tab), {
    url: 'http://127.0.0.1:8000/videos/demo.mp4',
    page: 'http://127.0.0.1:8000/',
    title: 'Members-only video',
    contentType: 'video/mp4',
    size: 52428800,
    capturedAt: '2026-11-06T10:00:00.000Z',
    headers: { Referer: 'http://127.0.0.1:8000/', 'User-Agent': 'Mozilla/5.0 test' },
  });
});

test('missing facts are left out, not sent empty', () => {
  assert.deepEqual(listItem({ url: 'https://a.example/a.mp4', size: null, requestHeaders: [] }, null),
    { url: 'https://a.example/a.mp4' });
  // a page that isn't a web address (chrome://, a file) is not a page the engine could open
  assert.equal(listItem(captured, { url: 'chrome://newtab/' }).page, undefined);
});

test('the batch is one item with no credentials and no settings', () => {
  const body = oneItemBatch(captured, tab, new Date('2026-11-06T10:01:00Z'));
  assert.deepEqual(Object.keys(body), ['list'], 'settings left to the engine\'s defaults');
  assert.equal(body.list.format, 'hubdownload.list');
  assert.equal(body.list.version, 1);
  assert.equal(body.list.createdAt, '2026-11-06T10:01:00.000Z');
  assert.equal(body.list.includesCredentials, false);
  assert.equal(body.list.items.length, 1);
  assert.doesNotMatch(JSON.stringify(body), /cookie/i);
});

test('a captured Authorization header goes along and marks the list as holding credentials', () => {
  const item = { ...captured, requestHeaders: [...captured.requestHeaders, { name: 'Authorization', value: 'Bearer t' }] };
  const body = oneItemBatch(item, tab);
  assert.equal(body.list.items[0].headers.Authorization, 'Bearer t');
  assert.equal(body.list.includesCredentials, true);
});

test('the engine\'s answer becomes one line', () => {
  assert.deepEqual(addResult({ status: 201, body: { batchId: 'b1', jobIds: ['j1'], warnings: [] } }),
    { ok: true, message: 'Added to HubDownload', batchId: 'b1' });
  assert.deepEqual(addResult({ status: 201, body: { batchId: 'b1', jobIds: ['j1'], warnings: [{ item: 0, field: 'fileName', message: 'renamed' }] } }),
    { ok: true, message: 'Added to HubDownload (warning: renamed)', batchId: 'b1' });
  assert.deepEqual(addResult({ status: 400, body: { error: { code: 'invalid_list', message: 'the list has problems', details: [{ item: 0, field: 'url', message: 'not http or https' }] } } }),
    { ok: false, message: 'the list has problems: not http or https' });
  assert.deepEqual(addResult({ status: 401, body: { error: { code: 'unauthorized', message: 'missing token' } } }),
    { ok: false, message: 'missing token' });
  assert.deepEqual(addResult({ status: 502, contentType: 'text/plain', text: 'bad gateway' }),
    { ok: false, message: 'the engine answered 502' });
  assert.equal(addResult(undefined).ok, false);
});
