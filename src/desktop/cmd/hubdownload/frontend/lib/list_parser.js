// SPDX-License-Identifier: GPL-3.0-or-later
//
// Import (spec contract 1, T22): the extension's twin of the engine's listformat.Parse, which hubdl validate runs.
// It reports every problem with its item number, as an error (the list is refused) or a warning (it loads,
// something was changed or looks odd), and returns the cleaned list. Same rules, same order: both are checked
// against tests/fixtures/lists/problems.json, where the engine wrote what it finds in each shared fixture. Pure.
//
// What "the same" means here: the same item, field and severity. The messages follow the engine's words, but a
// JSON syntax error is worded by JavaScript's parser.

import { FORMAT, VERSION, hasCredentials } from './list_format.js';

// Headers the downloader sets itself (listformat.managedHeaders).
const MANAGED = new Set(['Host', 'Connection', 'Content-Length', 'Range', 'If-Range', 'Accept-Encoding',
  'Transfer-Encoding', 'Te', 'Upgrade', 'Keep-Alive', 'Proxy-Connection']);
const TOKEN = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/; // RFC 9110
const SHA256 = /^[0-9a-f]{64}$/;
const RESERVED = new Set(['CON', 'PRN', 'AUX', 'NUL', ...[1, 2, 3, 4, 5, 6, 7, 8, 9].flatMap(n => [`COM${n}`, `LPT${n}`])]);
const MAX_NAME_BYTES = 200;
const RFC3339 = /^\d{4}-\d\d-\d\d[Tt]\d\d:\d\d:\d\d(\.\d+)?([Zz]|[+-]\d\d:\d\d)$/;
const utf8 = new TextEncoder();

// Go's %q, near enough for messages.
const quote = (s) => JSON.stringify(String(s));

// canonicalHeader is http.CanonicalHeaderKey: "x-test" → "X-Test"; a name that isn't a token stays as it is.
export function canonicalHeader(name) {
  if (!TOKEN.test(name)) return name;
  return name.toLowerCase().replace(/(^|-)([a-z])/g, (_, dash, c) => dash + c.toUpperCase());
}

// sanitizeName is filenames.Sanitize: characters Windows forbids become "_", trailing dots and spaces go, device
// names get a "_" in front, and names longer than 200 bytes are cut (keeping a short extension).
export function sanitizeName(s) {
  let out = [...s].map(c => (c.codePointAt(0) < 0x20 || '<>:"/\\|?*'.includes(c) ? '_' : c)).join('');
  out = out.replace(/[. ]+$/, '');
  if (RESERVED.has(out.split('.')[0].toUpperCase())) out = `_${out}`;
  if (utf8.encode(out).length > MAX_NAME_BYTES) out = truncate(out);
  return out;
}

function truncate(s) {
  const dot = s.lastIndexOf('.');
  let ext = dot > 0 || (dot === 0 && s.length > 1) ? s.slice(dot) : '';
  if (s.lastIndexOf('/') > dot) ext = '';
  if (utf8.encode(ext).length > 16) ext = '';
  let stem = s.slice(0, s.length - ext.length);
  const limit = MAX_NAME_BYTES - utf8.encode(ext).length;
  while (utf8.encode(stem).length > limit) stem = [...stem].slice(0, -1).join(''); // whole characters only
  return stem.replace(/[. ]+$/, '') + ext;
}

function cleanFileName(s) {
  if (s === '') return { value: '' };
  if (/[/\\]/.test(s)) return { error: 'must be a file name, not a path (put subfolders in "folder")' };
  if (s === '.' || s === '..') return { error: 'must not be "." or ".."' };
  const out = sanitizeName(s);
  if (out === '') return { error: 'is empty after removing characters Windows does not allow' };
  return { value: out, changed: out !== s };
}

function cleanFolder(s) {
  if (s === '') return { value: '' };
  if (s.startsWith('/') || s.startsWith('\\')) return { error: 'must be relative, not an absolute path' };
  if (/^[A-Za-z]:/.test(s)) return { error: 'must not start with a drive letter' };
  const out = [];
  let changed = false;
  for (const part of s.split(/[/\\]/).filter(Boolean)) {
    if (part === '.') continue;
    if (part === '..') return { error: 'must not contain ".."' };
    const clean = sanitizeName(part);
    if (clean === '') return { error: 'has a part that is empty after removing characters Windows does not allow' };
    changed = changed || clean !== part;
    out.push(clean);
  }
  return { value: out.join('/'), changed };
}

// checkURL returns '' for an absolute http(s) URL, or what is wrong with it.
function checkURL(s) {
  if (s === '') return 'is required';
  const scheme = /^([A-Za-z][A-Za-z0-9+.-]*):/.exec(s);
  if (!scheme) return 'must be an absolute http or https URL';
  const name = scheme[1].toLowerCase();
  if (name !== 'http' && name !== 'https') return `scheme ${quote(scheme[1])} is not allowed; use http or https`;
  const rest = s.slice(scheme[0].length);
  const host = rest.startsWith('//') ? rest.slice(2).split(/[/?#]/)[0].replace(/^[^@]*@/, '') : '';
  if (!host) return 'has no host';
  try {
    new URL(s);
  } catch {
    return 'is not a valid URL';
  }
  return '';
}

// --- Decoding, as Go's encoding/json would: one type problem per item, by its dotted field path ---

class TypeProblem extends Error {
  constructor(field, message) {
    super(message);
    this.field = field;
  }
}

function kind(v) {
  if (v === null) return 'null';
  if (Array.isArray(v)) return 'array';
  if (typeof v === 'number') return `number ${v}`;
  return typeof v === 'object' ? 'object' : typeof v;
}

// pick finds a key as Go does: exactly, else without case.
function pick(obj, name) {
  if (Object.hasOwn(obj, name)) return obj[name];
  const key = Object.keys(obj).find(k => k.toLowerCase() === name.toLowerCase());
  return key === undefined ? undefined : obj[key];
}

const want = {
  string: (v, f) => { if (typeof v !== 'string') throw new TypeProblem(f, `want a string, got ${kind(v)}`); return v; },
  int: (v, f) => { if (typeof v !== 'number' || !Number.isInteger(v)) throw new TypeProblem(f, `want a number, got ${kind(v)}`); return v; },
  number: (v, f) => { if (typeof v !== 'number' || !Number.isFinite(v)) throw new TypeProblem(f, `want a number, got ${kind(v)}`); return v; },
  bool: (v, f) => { if (typeof v !== 'boolean') throw new TypeProblem(f, `want true or false, got ${kind(v)}`); return v; },
  time: (v) => {
    if (typeof v !== 'string') throw new TypeProblem('', 'Time.UnmarshalJSON: input is not a JSON string');
    if (!RFC3339.test(v) || Number.isNaN(Date.parse(v))) throw new TypeProblem('', `parsing time ${quote(v)}: not RFC 3339`);
    return v;
  },
  object: (v, f) => { if (typeof v !== 'object' || Array.isArray(v)) throw new TypeProblem(f, `want an object, got ${kind(v)}`); return v; },
  array: (v, f) => { if (!Array.isArray(v)) throw new TypeProblem(f, `want an array, got ${kind(v)}`); return v; },
};

// decode reads obj's known fields by their types (in the order the file has them, as Go meets them); null
// leaves a field empty, unknown fields are ignored.
function decode(obj, fields, prefix) {
  const out = {};
  const order = Object.keys(obj).map(k => Object.keys(fields).find(f => f === k) ?? Object.keys(fields).find(f => f.toLowerCase() === k.toLowerCase()));
  for (const name of [...new Set(order.filter(Boolean))]) {
    const v = pick(obj, name);
    if (v === null || v === undefined) continue;
    out[name] = fields[name](v, prefix + name);
  }
  return out;
}

function stringMap(v, f) {
  want.object(v, f);
  const out = {};
  for (const [k, value] of Object.entries(v)) {
    if (value === null) continue;
    out[k] = want.string(value, `${f}.${k}`);
  }
  return out;
}

const cookieFields = {
  name: want.string, value: want.string, domain: want.string, path: want.string, expires: want.time,
  secure: want.bool, httpOnly: want.bool,
};
const itemFields = {
  url: want.string, page: want.string, title: want.string, fileName: want.string, folder: want.string,
  contentType: want.string, size: want.int, capturedAt: want.time, expiresAt: want.time, headers: stringMap,
  cookies: (v, f) => want.array(v, f).map((c, j) => (c === null ? {} : decode(want.object(c, `${f}`), cookieFields, `${f}.`))),
  expect: (v, f) => decode(want.object(v, f), { size: want.int, sha256: want.string, duration: want.number }, `${f}.`),
};
const listFields = {
  format: want.string, version: want.int, createdAt: want.time, includesCredentials: want.bool,
  defaults: (v, f) => decode(want.object(v, f), { folder: want.string, headers: stringMap }, `${f}.`),
  items: want.array,
};

// parseList checks a list file's text. It returns {list, problems}: list is null when there is an error, else
// the cleaned list (urls trimmed, names and folders cleaned, the defaults applied to every item, header names
// canonical, managed headers dropped, includesCredentials true when any item holds credentials).
// A problem is {item, field, severity: 'error'|'warning', message}; item is -1 for the list itself.
export function parseList(text) {
  const problems = [];
  const add = (severity, item, field, message) => problems.push({ item, field, severity, message });
  let raw;
  try {
    raw = JSON.parse(String(text).replace(/^\uFEFF/, ''));
  } catch (err) {
    return { list: null, problems: [{ item: -1, field: '', severity: 'error', message: `not valid JSON: ${err.message}` }] };
  }
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) {
    return { list: null, problems: [{ item: -1, field: '', severity: 'error', message: `must be a JSON object, not ${kind(raw).split(' ')[0]}` }] };
  }
  let top;
  try {
    top = decode(raw, listFields, '');
  } catch (err) {
    return { list: null, problems: [{ item: -1, field: err.field, severity: 'error', message: err.message }] };
  }

  if (top.format !== undefined && top.format !== '' && top.format !== FORMAT) add('error', -1, 'format', `is ${quote(top.format)}, want ${quote(FORMAT)}`);
  const version = top.version ?? 0;
  if (version < 0 || version > VERSION) add('error', -1, 'version', `is ${version}; this hubdl reads version ${VERSION}`);
  const rawItems = top.items || [];
  if (!rawItems.length) add('error', -1, 'items', 'the list has no items');
  const defFolder = folderField(add, -1, 'defaults.folder', top.defaults?.folder || '');
  const defHeaders = headerFields(add, -1, 'defaults.headers', top.defaults?.headers);

  const items = [];
  const firstSeen = new Map();
  let withCredentials = 0;
  rawItems.forEach((value, i) => {
    let it;
    try {
      if (typeof value !== 'object' || value === null || Array.isArray(value)) {
        throw new TypeProblem('', `must be a JSON object, not ${kind(value).split(' ')[0]}`);
      }
      it = decode(value, itemFields, '');
    } catch (err) {
      add('error', i, err.field, err.message);
      return;
    }
    it = checkItem(add, i, it, defFolder, defHeaders);
    if (it.url !== '' && firstSeen.has(it.url)) add('warning', i, 'url', `same URL as items[${firstSeen.get(it.url)}]`);
    else firstSeen.set(it.url, i);
    if (hasCredentials(it)) withCredentials++;
    items.push(it);
  });
  if (withCredentials > 0 && !top.includesCredentials) {
    add('warning', -1, 'includesCredentials', `is false, but ${withCredentials} items hold Cookie, Authorization or cookies; ` +
      'they are kept and will be stored encrypted');
  }
  if (problems.some(p => p.severity === 'error')) return { list: null, problems };
  return {
    list: { format: FORMAT, version: VERSION, createdAt: top.createdAt, includesCredentials: Boolean(top.includesCredentials) || withCredentials > 0, items },
    problems,
  };
}

function folderField(add, i, field, s) {
  const r = cleanFolder(s);
  if (r.error) {
    add('error', i, field, `${quote(s)} ${r.error}`);
    return '';
  }
  if (r.changed) add('warning', i, field, `changed ${quote(s)} to ${quote(r.value)} for Windows`);
  return r.value;
}

function headerFields(add, i, field, h) {
  const names = Object.keys(h || {}).sort();
  if (!names.length) return null;
  const out = {};
  for (const name of names) {
    const value = h[name];
    const canon = canonicalHeader(name);
    if (!TOKEN.test(name)) add('error', i, `${field}.${name}`, 'is not a valid header name');
    else if (/[\r\n\0]/.test(value)) add('error', i, `${field}.${canon}`, 'value must not contain CR, LF or NUL');
    else if (MANAGED.has(canon)) add('warning', i, `${field}.${canon}`, 'is set by hubdl itself; ignored');
    else out[canon] = value;
  }
  return out;
}

function checkItem(add, i, raw, defFolder, defHeaders) {
  const it = { ...raw, url: (raw.url || '').trim() };
  const urlProblem = checkURL(it.url);
  if (urlProblem) add('error', i, 'url', urlProblem);
  if (it.page) {
    const pageProblem = checkURL(it.page.trim());
    if (pageProblem) {
      add('warning', i, 'page', `${pageProblem}; ignored`);
      delete it.page;
    }
  }
  const name = cleanFileName(it.fileName || '');
  if (name.error) add('error', i, 'fileName', `${quote(it.fileName)} ${name.error}`);
  else {
    if (name.changed) add('warning', i, 'fileName', `changed ${quote(it.fileName)} to ${quote(name.value)} for Windows`);
    it.fileName = name.value;
  }
  it.folder = it.folder ? folderField(add, i, 'folder', it.folder) : defFolder;

  const own = headerFields(add, i, 'headers', it.headers);
  const merged = defHeaders || own ? { ...(defHeaders || {}), ...(own || {}) } : null;
  if (merged) it.headers = merged;
  else delete it.headers;

  (it.cookies || []).forEach((c, j) => {
    if (!c.name || /[=;, \t\r\n]/.test(c.name)) add('error', i, `cookies[${j}].name`, `${quote(c.name ?? '')} is not a valid cookie name`);
    if (/[;\r\n\0]/.test(c.value || '')) add('error', i, `cookies[${j}].value`, "must not contain ';', CR, LF or NUL");
  });
  if ((it.size || 0) < 0) add('error', i, 'size', 'must not be negative');
  if (it.expect) {
    if ((it.expect.size || 0) < 0) add('error', i, 'expect.size', 'must not be negative');
    it.expect = { ...it.expect, sha256: (it.expect.sha256 || '').trim().toLowerCase() };
    if (it.expect.sha256 && !SHA256.test(it.expect.sha256)) add('error', i, 'expect.sha256', 'must be 64 hex characters');
    if ((it.expect.duration || 0) < 0) add('error', i, 'expect.duration', 'must not be negative');
  }
  for (const key of ['fileName', 'folder']) if (!it[key]) delete it[key];
  return it;
}

// problemText is a problem as hubdl validate prints it: "error   items[3].url: message".
export function problemText(p) {
  let where = p.field;
  if (p.item >= 0) where = `items[${p.item}]${p.field ? `.${p.field}` : ''}`;
  return `${p.severity.padEnd(7)} ${where || 'list'}: ${p.message}`;
}
