// SPDX-License-Identifier: GPL-3.0-or-later
//
// The popup's Download: one captured item becomes a one-item batch for POST /batches (spec contract 1 for the
// list, the engine's defaults for the settings), and the engine's answer becomes one line for the popup.
// Pure, so node --test can check it.

import { expiryOf } from './expiry.js';

// The captured request headers a download may need. The rest (Accept, Range, Sec-Fetch-*…) describe Chrome's
// own request or are set by the downloader itself. Cookie was dropped at capture and comes live (contract 2).
const KEEP = { referer: 'Referer', 'user-agent': 'User-Agent', authorization: 'Authorization' };

// listItem is the list entry for a captured item. tab is the chrome.tabs.Tab it came from, or null.
export function listItem(item, tab) {
  const entry = { url: item.url };
  if (tab?.url && /^https?:/i.test(tab.url)) entry.page = tab.url;
  if (tab?.title) entry.title = tab.title;
  if (item.contentType) entry.contentType = item.contentType;
  if (item.size > 0 && item.kind !== 'playlist') entry.size = item.size; // a playlist's own size says nothing of the video's
  if (item.capturedAt) entry.capturedAt = item.capturedAt;
  const expiresAt = expiryOf(item.url); // a hint from a signed URL (T20)
  if (expiresAt) entry.expiresAt = expiresAt;
  const headers = {};
  for (const h of item.requestHeaders || []) {
    const name = KEEP[h.name.toLowerCase()];
    if (name && h.value) headers[name] = h.value;
  }
  if (Object.keys(headers).length) entry.headers = headers;
  return entry;
}

// listOf is a list in the hubdownload.list format from list entries (listItem's). A captured Authorization header
// makes it a list with credentials, which the engine stores encrypted (spec contract 1).
export function listOf(entries, now = new Date()) {
  return {
    format: 'hubdownload.list',
    version: 1,
    createdAt: now.toISOString(),
    includesCredentials: entries.some(e => Boolean(e.headers?.Authorization)),
    items: entries,
  };
}

// oneItemBatch is the POST /batches body for the popup's Download.
export function oneItemBatch(item, tab, now = new Date()) {
  return { list: listOf([listItem(item, tab)], now) };
}

// addResult turns the relay's reply to POST /batches into {ok, message, batchId?}.
export function addResult(reply) {
  const body = reply?.body;
  if (reply?.status === 201 && body?.batchId) {
    const warnings = Array.isArray(body.warnings) ? body.warnings : [];
    const message = warnings.length
      ? `Added to HubDownload (warning: ${warnings.map(w => w.message).join('; ')})`
      : 'Added to HubDownload';
    return { ok: true, message, batchId: body.batchId };
  }
  const error = body?.error;
  if (error?.message) {
    const first = Array.isArray(error.details) ? error.details.find(d => d?.message) : null;
    return { ok: false, message: first ? `${error.message}: ${first.message}` : error.message };
  }
  return { ok: false, message: `the engine answered ${reply?.status ?? 'nothing'}` };
}
