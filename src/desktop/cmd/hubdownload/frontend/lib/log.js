// SPDX-License-Identifier: GPL-3.0-or-later
//
// Log mode (spec contract 6): while it is on, every detected or scanned item from every tab is logged, one entry
// per exact URL, so it can be reviewed and downloaded later. Since v2 the log is the engine's (spec v2 contract
// 11): lib/log_sender.js sends the entries made here. Pure, so node --test can check it; background.js does the rest.
//
// What is kept: url, page, title, contentType, size, capturedAt, the kind (media, or playlist tagged HLS or DASH), and
// the non-secret request headers (Referer, User-Agent). Never a cookie: capture already dropped them. A
// captured Authorization value goes to chrome.storage.session only (memory, gone when Chrome closes); the
// entry just says it had one, so after a restart it shows "re-capture needed" until it is captured again.
// expiresAt is read from a signed URL (lib/expiry.js, T20).

import { listItem } from './download.js';

// logEntry turns a captured item into {entry, auth}: the entry for the log, and the Authorization value
// ('' when none) for session storage. tab is the chrome.tabs.Tab it came from, or null.
export function logEntry(item, tab) {
  const { headers = {}, ...rest } = listItem(item, tab);
  const { Authorization: auth = '', ...kept } = headers;
  const entry = { ...rest, kind: item.kind };
  if (item.tag) entry.tag = item.tag;
  if (item.scanned) entry.scanned = true;
  if (Object.keys(kept).length) entry.headers = kept;
  if (auth) entry.hasAuthorization = true;
  return { entry, auth };
}

// addToLog returns the log with entry added, or the same log when nothing changed: the first capture of a
// URL stays. A later capture that brings an Authorization header marks the entry as having one.
export function addToLog(log = [], entry) {
  const i = log.findIndex(e => e.url === entry.url);
  if (i < 0) return [...log, entry];
  if (entry.hasAuthorization && !log[i].hasAuthorization) {
    const next = [...log];
    next[i] = { ...log[i], hasAuthorization: true };
    return next;
  }
  return log;
}

// needsRecapture: the entry had an Authorization header, and this Chrome session doesn't have it any more.
// auths is session storage's {url: value}.
export function needsRecapture(entry, auths = {}) {
  return Boolean(entry.hasAuthorization && !auths[entry.url]);
}

// fileNameOf is the last part of a URL's path, decoded, for people to read; the URL itself when there is none.
export function fileNameOf(url) {
  let last = '';
  try {
    last = new URL(url).pathname.split('/').pop();
  } catch {
    return String(url);
  }
  try {
    return decodeURIComponent(last) || url;
  } catch {
    return last || url; // a malformed %-escape: shown raw
  }
}

function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return '';
  }
}

// recaptureList says which entries need re-capture (T19b), in log order, as the popup lists them:
// {url, name, where, page}. `where` is the page's title, else its host, else the file's host. `page` is
// the address to open to capture the file again ('' when the entry has no web page).
export function recaptureList(log = [], auths = {}) {
  return log.filter(e => needsRecapture(e, auths)).map(e => {
    const page = /^https?:/i.test(e.page || '') ? e.page : '';
    return { url: e.url, name: fileNameOf(e.url), where: e.title || hostOf(page) || hostOf(e.url), page };
  });
}

// badgeText is what a tab's badge says: REC while logging (on every tab), else how many items it has.
export function badgeText(recording, count) {
  if (recording) return 'REC';
  return count ? String(count) : '';
}
