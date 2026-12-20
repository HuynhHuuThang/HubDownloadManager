// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { expiryOf, expiryStatus } from '../lib/expiry.js';

test('each URL style gives its expiry', () => {
  const cases = {
    // S3: signed at 10:30:00, good for an hour
    'https://bucket.s3.amazonaws.com/v.mp4?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Date=20261107T103000Z&X-Amz-Expires=3600&X-Amz-Signature=ab':
      '2026-11-07T11:30:00Z',
    // Azure SAS, time and date forms (colons escaped, as they are in real URLs)
    'https://acct.blob.core.windows.net/c/v.mp4?sv=2022-11-02&se=2026-11-07T12%3A00%3A00Z&sr=b&sp=r&sig=xyz': '2026-11-07T12:00:00Z',
    'https://acct.blob.core.windows.net/c/v.mp4?se=2026-11-08&sig=xyz': '2026-11-08T00:00:00Z',
    // CloudFront
    'https://d111.cloudfront.net/v.mp4?Expires=1794049200&Signature=abc&Key-Pair-Id=K1': '2026-11-07T11:00:00Z',
    // other CDNs
    'https://cdn.example/v.mp4?token=t&expires=1794049200': '2026-11-07T11:00:00Z',
    'https://cdn.example/v.mp4?exp=1794049200&hmac=1': '2026-11-07T11:00:00Z',
    'https://cdn.example/v.mp4?exp=1794049200123': '2026-11-07T11:00:00.123Z', // milliseconds
  };
  for (const [url, want] of Object.entries(cases)) assert.equal(expiryOf(url), want, url);
});

test('unknown URLs give null', () => {
  for (const url of [
    'https://cdn.example/v.mp4',
    'https://cdn.example/v.mp4?expires=tomorrow',
    'https://cdn.example/v.mp4?exp=12', // too short to be a time
    'https://cdn.example/v.mp4?se=2026-11-07T12:00:00Z', // se without sig isn't a SAS
    'https://cdn.example/v.mp4?X-Amz-Date=20261107T103000Z', // no X-Amz-Expires
    'https://cdn.example/v.mp4?X-Amz-Date=yesterday&X-Amz-Expires=60',
    'https://cdn.example/v.mp4?se=2026-13-45&sig=x',
    'not a url',
    '',
  ]) assert.equal(expiryOf(url), null, url);
});

test('the first style that matches wins', () => {
  assert.equal(expiryOf('https://b.s3.amazonaws.com/v?X-Amz-Date=20261107T103000Z&X-Amz-Expires=60&Expires=1794049200'), '2026-11-07T10:31:00Z');
});

test('the status: fresh, expiring within the hour, expired, unknown', () => {
  const now = new Date('2026-11-07T10:00:00Z');
  assert.equal(expiryStatus('2026-11-07T12:00:00Z', now), 'fresh');
  assert.equal(expiryStatus('2026-11-07T11:00:00Z', now), 'expiring');
  assert.equal(expiryStatus('2026-11-07T10:00:00Z', now), 'expired');
  assert.equal(expiryStatus('2026-11-07T09:00:00Z', now), 'expired');
  assert.equal(expiryStatus(null, now), 'unknown');
  assert.equal(expiryStatus('soon', now), 'unknown');
});
