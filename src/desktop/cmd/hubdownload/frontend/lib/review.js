// SPDX-License-Identifier: GPL-3.0-or-later
//
// The review page (spec contract 6, T21): the log as a table to check, edit, filter and prune before
// downloading or exporting. Pure, so node --test can check it; review.js draws it and the service worker
// writes the log (log-edit, log-delete, log-clear), one change after another.

import { fileNameOf, needsRecapture } from './log.js';
import { expiryStatus, expiryOf } from './expiry.js';
import { classify } from './detect.js';

const AUDIO_EXTENSIONS = /\.(mp3|m4a|ogg|oga|opus|flac|wav)$/i;

function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return '';
  }
}

// siteOf is where an entry was found: its page's host, else its file's.
export function siteOf(entry) {
  return hostOf(entry.page || '') || hostOf(entry.url);
}

// typeOf is the type filter's word for an entry: playlist, audio or video.
export function typeOf(entry) {
  if (entry.kind === 'playlist') return 'playlist';
  const type = (entry.contentType || '').toLowerCase();
  if (type.startsWith('audio/')) return 'audio';
  if (type.startsWith('video/')) return 'video';
  let path = '';
  try {
    path = new URL(entry.url).pathname;
  } catch {
    // the log only holds http(s) addresses
  }
  return AUDIO_EXTENSIONS.test(path) ? 'audio' : 'video';
}

// The expiry column's words for expiryStatus.
export const EXPIRY_LABELS = { fresh: 'fresh', expiring: 'expiring within 1 h', expired: 'expired', unknown: 'unknown' };

// rows turns the log into the table's rows, in log order. auths is session storage's logAuth.
export function rows(log = [], auths = {}, now = new Date()) {
  return log.map(e => ({
    url: e.url,
    name: e.fileName || fileNameOf(e.url),
    fileName: e.fileName || '',
    folder: e.folder || '',
    title: e.title || '',
    site: siteOf(e),
    type: typeOf(e),
    tag: e.tag || '',
    size: e.size > 0 ? e.size : null,
    capturedAt: e.capturedAt || '',
    expiry: expiryStatus(e.expiresAt, now),
    recapture: needsRecapture(e, auths),
  }));
}

// filterRows keeps the rows that match every filter that is set: site and type exactly, text anywhere in the
// name, address, title, site or folder, without case.
export function filterRows(all, { site = '', type = '', text = '' } = {}) {
  const words = text.trim().toLowerCase();
  return all.filter(r =>
    (!site || r.site === site) &&
    (!type || r.type === type) &&
    (!words || [r.name, r.url, r.title, r.site, r.folder].some(s => s.toLowerCase().includes(words))));
}

// choices are the filters' options: the sites and types the rows have, sorted.
export function choices(all) {
  return {
    sites: [...new Set(all.map(r => r.site).filter(Boolean))].sort(),
    types: [...new Set(all.map(r => r.type))].sort(),
  };
}

// selectVisible ticks (on) or unticks every visible row, and leaves the hidden ones as they were.
export function selectVisible(selected, visible, on) {
  const next = new Set(selected);
  for (const r of visible) {
    if (on) next.add(r.url);
    else next.delete(r.url);
  }
  return next;
}

// allVisibleSelected: the header checkbox is ticked when every visible row is.
export function allVisibleSelected(selected, visible) {
  return visible.length > 0 && visible.every(r => selected.has(r.url));
}

// checkFileName and checkFolder catch what the engine would refuse (spec contract 1), so the page can say so
// before the list leaves. They return the trimmed value, or an error. Characters Windows forbids are left for
// the engine, which replaces them and says so.
export function checkFileName(value) {
  const name = String(value ?? '').trim();
  if (/[/\\]/.test(name)) return { error: 'a name, not a path: put subfolders in the folder' };
  if (name === '.' || name === '..') return { error: 'not "." or ".."' };
  return { value: name };
}

export function checkFolder(value) {
  const folder = String(value ?? '').trim();
  if (/^[/\\]/.test(folder)) return { error: 'relative, not starting with / or \\' };
  if (/^[a-z]:/i.test(folder)) return { error: 'no drive letter: a folder inside the download folder' };
  if (folder.split(/[/\\]/).includes('..')) return { error: 'no ".." in it' };
  return { value: folder };
}

// editEntry returns the log with url's fileName and folder set (an empty one removed), or {error} when one is
// refused. The same log comes back when nothing changed.
export function editEntry(log = [], url, { fileName, folder } = {}) {
  const i = log.findIndex(e => e.url === url);
  if (i < 0) return { error: 'that item is no longer in the log' };
  const name = fileName === undefined ? { value: log[i].fileName || '' } : checkFileName(fileName);
  if (name.error) return { error: `name: ${name.error}` };
  const dir = folder === undefined ? { value: log[i].folder || '' } : checkFolder(folder);
  if (dir.error) return { error: `folder: ${dir.error}` };
  const { fileName: _, folder: __, ...rest } = log[i];
  const entry = { ...rest };
  if (name.value) entry.fileName = name.value;
  if (dir.value) entry.folder = dir.value;
  if ((entry.fileName || '') === (log[i].fileName || '') && (entry.folder || '') === (log[i].folder || '')) return { log };
  const next = [...log];
  next[i] = entry;
  return { log: next };
}

// deleteEntries returns the log without urls (the same log when none were in it).
export function deleteEntries(log = [], urls = []) {
  const gone = new Set(urls);
  const next = log.filter(e => !gone.has(e.url));
  return next.length === log.length ? log : next;
}

// formatSize is a size people read: "12.3 MB", "640 KB", or "" when unknown.
export function formatSize(bytes) {
  if (!(bytes > 0)) return '';
  const mb = bytes / (1024 * 1024);
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`;
  return mb >= 1 ? `${mb.toFixed(1)} MB` : `${Math.ceil(bytes / 1024)} KB`;
}

// --- Import, export and download (T22) ---

// importEntries turns a list parseList accepted into log entries, so it can be reviewed like what log mode
// caught: {entries, auths, credentialsLeftOut}. Credentials never reach the log on disk: an Authorization header
// goes to session storage (auths, by URL), as a captured one does; cookies and Cookie headers are left out and
// counted, since the browser gives cookies live at download (contract 2).
export function importEntries(list, now = new Date()) {
  const entries = [];
  const auths = {};
  let credentialsLeftOut = 0;
  for (const it of list?.items || []) {
    const headers = {};
    let auth = '';
    let leftOut = Boolean(it.cookies?.length);
    for (const [name, value] of Object.entries(it.headers || {})) {
      if (/^authorization$/i.test(name)) auth = value;
      else if (/^cookie$/i.test(name)) leftOut = true;
      else headers[name] = value;
    }
    if (leftOut) credentialsLeftOut++;
    const found = classify(it.url, it.contentType || '');
    const entry = { url: it.url };
    for (const key of ['page', 'title', 'fileName', 'folder', 'contentType']) if (it[key]) entry[key] = it[key];
    if (it.size > 0) entry.size = it.size;
    entry.capturedAt = it.capturedAt || now.toISOString();
    const expiresAt = it.expiresAt || expiryOf(it.url);
    if (expiresAt) entry.expiresAt = expiresAt;
    entry.kind = found?.kind === 'playlist' ? 'playlist' : 'media';
    if (found?.tag) entry.tag = found.tag;
    entry.imported = true;
    if (Object.keys(headers).length) entry.headers = headers;
    if (auth) {
      entry.hasAuthorization = true;
      auths[it.url] = auth;
    }
    entries.push(entry);
  }
  return { entries, auths, credentialsLeftOut };
}

// withAuth returns entries with their kept Authorization put back as a header, for a batch or an opted-in
// export. auths is session storage's logAuth.
export function withAuth(entries, auths = {}) {
  return entries.map(e => (auths[e.url] ? { ...e, headers: { ...e.headers, Authorization: auths[e.url] } } : e));
}
