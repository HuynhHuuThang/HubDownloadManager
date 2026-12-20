// SPDX-License-Identifier: GPL-3.0-or-later
//
// Expiry hints (spec, "Expiry hints"): many media addresses are signed and stop working after a while. The
// time is often in the address itself; this reads it, so the review page can say fresh / expiring / expired.
// It is a hint: an address can stop working earlier, and anything not listed here is "unknown". Pure.
//
// Read from the query, first match wins:
//   X-Amz-Date (20261107T103000Z) + X-Amz-Expires (seconds)   S3 presigned URLs
//   se (2026-11-07T10:30:00Z, or a date), with sig             Azure SAS
//   Expires, expires, exp (Unix seconds)                       CloudFront and many CDNs
// A Unix time in milliseconds (13 digits) is read as such.

import { rfc3339 } from './list_format.js';

const SOON = 60 * 60 * 1000; // "expiring" within this long

function unixTime(value) {
  if (!/^\d{9,13}$/.test(value || '')) return null;
  const n = Number(value);
  return new Date(value.length >= 13 ? n : n * 1000);
}

function amzTime(date, seconds) {
  const m = /^(\d{4})(\d\d)(\d\d)T(\d\d)(\d\d)(\d\d)Z$/.exec(date || '');
  if (!m || !/^\d{1,7}$/.test(seconds || '')) return null;
  const start = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]), Number(m[6]));
  return new Date(start + Number(seconds) * 1000);
}

function azureTime(value) {
  if (!/^\d{4}-\d\d-\d\d(T\d\d:\d\d(:\d\d(\.\d+)?)?(Z|[+-]\d\d:\d\d))?$/.test(value || '')) return null;
  return new Date(value); // a date alone is read as UTC midnight
}

// expiryOf returns when url's signature says it stops working, as an RFC 3339 string, or null when it doesn't say.
export function expiryOf(url) {
  let query;
  try {
    query = new URL(url).searchParams;
  } catch {
    return null;
  }
  const found =
    (query.has('X-Amz-Date') && amzTime(query.get('X-Amz-Date'), query.get('X-Amz-Expires'))) ||
    (query.has('sig') && azureTime(query.get('se'))) ||
    unixTime(query.get('Expires')) || unixTime(query.get('expires')) || unixTime(query.get('exp'));
  if (!found || Number.isNaN(found.getTime())) return null;
  return rfc3339(found);
}

// expiryStatus is what the review page shows for an expiresAt: 'fresh', 'expiring' (within the hour),
// 'expired', or 'unknown' when there is none.
export function expiryStatus(expiresAt, now = new Date()) {
  const at = expiresAt ? new Date(expiresAt).getTime() : NaN;
  if (Number.isNaN(at)) return 'unknown';
  const left = at - now.getTime();
  if (left <= 0) return 'expired';
  return left <= SOON ? 'expiring' : 'fresh';
}
