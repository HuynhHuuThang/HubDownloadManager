// SPDX-License-Identifier: GPL-3.0-or-later
//
// Export JSON (spec contract 1): the extension's twin of the engine's listformat.Export. Same rules, same
// bytes: both are checked against the shared files tests/fixtures/lists/exported*.json, which the engine's
// Parse (hubdl validate) accepts. Pure, so node --test can check it.
//
// The rules: Cookie and Authorization headers (any case) and cookies are left out unless the user opts in;
// includesCredentials says whether what is left holds any, the defaults' headers included. Fields keep the
// Go struct's order and an empty field is left out, as Go's omitempty/omitzero do. Fields the format doesn't
// know (the log's kind, hasAuthorization…) are left out.

export const FORMAT = 'hubdownload.list';
export const VERSION = 1;

const isCredential = (name) => /^(cookie|authorization)$/i.test(name);

// exportHeaders returns the headers to write, sorted by name as Go writes a map, or undefined when none.
export function exportHeaders(headers, withCredentials) {
  const names = Object.keys(headers || {}).filter(n => withCredentials || !isCredential(n)).sort();
  if (!names.length) return undefined;
  return Object.fromEntries(names.map(n => [n, String(headers[n])]));
}

// hasCredentials: a cookie, or a non-empty Cookie or Authorization header (listformat.HasCredentials).
export function hasCredentials(item) {
  if (item?.cookies?.length) return true;
  return Object.entries(item?.headers || {}).some(([name, value]) => value !== '' && isCredential(name));
}

// rfc3339 writes a time as Go does: UTC as "Z", and the fraction only when there is one, without trailing zeros.
export function rfc3339(date) {
  return date.toISOString().replace(/\.(\d+)Z$/, (_, f) => (/^0+$/.test(f) ? 'Z' : `.${f.replace(/0+$/, '')}Z`));
}

// goTime rewrites a time string as Go would re-write the time it parses: a fraction loses its trailing zeros
// (and goes when it was all zeros), and a zero offset is "Z". undefined for no time (Go's zero time included).
function goTime(value) {
  if (!value) return undefined;
  const s = String(value);
  const m = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|z|[+-]\d\d:\d\d)$/.exec(s);
  if (!m) return s; // not RFC 3339: the engine's validate says so
  if (m[1] === '0001-01-01T00:00:00' && /^(\.0+)?$/.test(m[2] || '') && /^(Z|z|[+-]00:00)$/.test(m[3])) return undefined;
  const fraction = (m[2] || '').replace(/0+$/, '').replace(/^\.$/, '');
  const zone = /^(Z|z|[+-]00:00)$/.test(m[3]) ? 'Z' : m[3];
  return m[1] + fraction + zone;
}

// put adds key to obj only when value counts as set (Go's omitempty for strings, numbers and bools).
function put(obj, key, value) {
  if (value === undefined || value === null || value === '' || value === 0 || value === false) return;
  obj[key] = value;
}

function exportCookie(c) {
  const out = { name: String(c?.name ?? ''), value: String(c?.value ?? '') };
  put(out, 'domain', c?.domain);
  put(out, 'path', c?.path);
  put(out, 'expires', goTime(c?.expires));
  put(out, 'secure', c?.secure === true);
  put(out, 'httpOnly', c?.httpOnly === true);
  return out;
}

function exportItem(it, withCredentials) {
  const out = { url: String(it?.url ?? '') };
  for (const key of ['page', 'title', 'fileName', 'folder', 'contentType']) put(out, key, it?.[key]);
  put(out, 'size', Number(it?.size) || 0);
  put(out, 'capturedAt', goTime(it?.capturedAt));
  put(out, 'expiresAt', goTime(it?.expiresAt));
  put(out, 'headers', exportHeaders(it?.headers, withCredentials));
  if (withCredentials && it?.cookies?.length) out.cookies = it.cookies.map(exportCookie);
  if (it?.expect && typeof it.expect === 'object') {
    const expect = {};
    put(expect, 'size', Number(it.expect.size) || 0);
    put(expect, 'sha256', it.expect.sha256);
    put(expect, 'duration', Number(it.expect.duration) || 0);
    out.expect = expect;
  }
  return out;
}

// exportList is the list to write, as an object in the order Go writes it. It never changes `list`.
export function exportList(list, { withCredentials = false, now = new Date() } = {}) {
  const defaults = {};
  put(defaults, 'folder', list?.defaults?.folder);
  put(defaults, 'headers', exportHeaders(list?.defaults?.headers, withCredentials));
  const items = (list?.items || []).map(it => exportItem(it, withCredentials));
  const out = {
    format: FORMAT,
    version: VERSION,
    createdAt: rfc3339(now),
    includesCredentials: hasCredentials({ headers: defaults.headers }) || items.some(hasCredentials),
  };
  if (Object.keys(defaults).length) out.defaults = defaults;
  out.items = items;
  return out;
}

// jsonString escapes as Go's encoder does with HTML escaping off: \n \r \t \b \f short, other control characters as
// \u00XX, U+2028 and U+2029 escaped, and a lone surrogate (invalid UTF-8 for Go) as U+FFFD.
function jsonString(s) {
  let out = '"';
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c === 0x22) out += '\\"';
    else if (c === 0x5c) out += '\\\\';
    else if (c === 0x0a) out += '\\n';
    else if (c === 0x0d) out += '\\r';
    else if (c === 0x09) out += '\\t';
    else if (c === 0x08) out += '\\b';
    else if (c === 0x0c) out += '\\f';
    else if (c < 0x20 || c === 0x2028 || c === 0x2029) out += '\\u' + c.toString(16).padStart(4, '0');
    else if (c >= 0xd800 && c <= 0xdbff && i + 1 < s.length && s.charCodeAt(i + 1) >= 0xdc00 && s.charCodeAt(i + 1) <= 0xdfff) {
      out += s[i] + s[i + 1];
      i++;
    } else if (c >= 0xd800 && c <= 0xdfff) out += '\ufffd';
    else out += s[i];
  }
  return out + '"';
}

// toJSON writes value indented by two spaces, like Go's encoder with SetIndent("", "  ").
function toJSON(value, indent = '') {
  if (typeof value === 'string') return jsonString(value);
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  if (value === null || value === undefined) return 'null';
  const inner = indent + '  ';
  if (Array.isArray(value)) {
    if (!value.length) return '[]';
    return '[\n' + value.map(v => inner + toJSON(v, inner)).join(',\n') + '\n' + indent + ']';
  }
  const keys = Object.keys(value);
  if (!keys.length) return '{}';
  return '{\n' + keys.map(k => `${inner}${jsonString(k)}: ${toJSON(value[k], inner)}`).join(',\n') + '\n' + indent + '}';
}

// exportText is the file to save: exportList's list as JSON, ending with a newline, as Export writes it.
export function exportText(list, options) {
  return toJSON(exportList(list, options)) + '\n';
}

// listFromLog turns log entries (lib/log.js, with the review page's edits: fileName, folder) into a list to
// export. The format's own fields only.
export function listFromLog(entries) {
  return {
    items: (entries || []).map(e => ({
      url: e.url, page: e.page, title: e.title, fileName: e.fileName, folder: e.folder, contentType: e.contentType,
      size: e.size, capturedAt: e.capturedAt, expiresAt: e.expiresAt, headers: e.headers,
    })),
  };
}
