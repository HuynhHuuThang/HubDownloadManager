// SPDX-License-Identifier: GPL-3.0-or-later
//
// The settings page (spec contract 3, T23): HubDownload's download defaults, edited and checked by the engine.
// The desktop app's Settings page uses it; it was the extension's lib/settings_form.js until Settings moved here.
// Pure: the fields, the form's values from GET /settings, and the changes for PUT /settings. The ranges are the
// engine's to check; its errors name the field (`delayMs.max`), and the page shows them there.

// FIELDS: name (the JSON path), label, kind, and a hint. Bytes stay bytes, as the engine's messages count them.
export const FIELDS = [
  { name: 'folder', label: 'Download folder', kind: 'text', hint: 'A full path. Each batch can choose another.' },
  { name: 'categoryFolders', label: 'Sort files into category folders', kind: 'bool',
    hint: 'Saves into Video, Music, Documents, Programs, Compressed, Images or Other inside the download folder. A folder you gave a file goes inside its category: Video\\batch-a\\clip.mp4. Files already downloaded stay where they are.' },
  { name: 'maxActiveFiles', label: 'Files at a time', kind: 'int', hint: '1 to 64, all sites together' },
  { name: 'connectionsPerFile', label: 'Connections per file', kind: 'int', hint: '1 to 16' },
  { name: 'minPartSize', label: 'Smallest part, bytes', kind: 'int', hint: '65536 to 67108864 (64 KiB to 64 MiB)' },
  { name: 'dynamicSplit', label: 'Idle connections help slow ones', kind: 'bool' },
  { name: 'splitFloor', label: 'Smallest piece to split off, bytes', kind: 'int', hint: '32768 to 16777216' },
  { name: 'delayMs.min', label: 'Delay between requests to a site, ms: from', kind: 'int', hint: '0 to 600000' },
  { name: 'delayMs.max', label: 'to', kind: 'int' },
  { name: 'requestsPerMinute', label: 'Requests per minute per site', kind: 'int', hint: '0 means no limit' },
  { name: 'retries', label: 'Retries per part', kind: 'int', hint: '0 to 10' },
  { name: 'timeouts.connect', label: 'Connect timeout, s', kind: 'int', hint: '1 to 300' },
  { name: 'timeouts.idleRead', label: 'Idle read timeout, s', kind: 'int', hint: '1 to 3600: no bytes for this long fails the request' },
  { name: 'cookies', label: 'Cookies', kind: 'choice', choices: [['auto', 'auto: from Chrome when the site asks'], ['browser', 'browser: always from Chrome'], ['none', 'none']] },
  { name: 'resolve', label: 'Links that are web pages', kind: 'choice', choices: [['off', 'fail'], ['browser', 'find the media in a Chrome tab']] },
  { name: 'posterClick', label: 'Click a page-filling poster once (with Chrome tabs)', kind: 'bool' },
  // Spec v2 contract 10 and 9: global only, so the Download dialog never offers them.
  { name: 'maxBytesPerSecond', label: 'Speed limit, MB/s', kind: 'mbps',
    hint: 'Everything HubDownload downloads, together. Empty: no limit. From 0.0625 (64 KB/s); 1 MB = 1,048,576 bytes.' },
  { name: 'ffmpegPath', label: 'ffmpeg (for streams)', kind: 'text',
    hint: 'ffmpeg.exe or its folder, a full path. Empty: look for it on PATH.' },
];

// MB is 1,048,576 bytes, as Windows counts.
const MB = 1024 * 1024;

const get = (obj, path) => path.split('.').reduce((o, k) => (o == null ? undefined : o[k]), obj);

// What a field the engine leaves out of its answer means: no speed limit, no ffmpeg path.
const DEFAULTS = { mbps: 0, text: '' };

// ffmpegText is what the page says about ffmpeg, from GET /health's ffmpeg: {found, version}.
export function ffmpegText(ffmpeg) {
  if (ffmpeg?.found) return { ok: true, text: `Found: ffmpeg ${ffmpeg.version || '(version unknown)'}` };
  if (ffmpeg) return { ok: false, text: 'Not found: stream downloads (HLS, DASH) need it. Install it with `winget install ffmpeg`, or give its path.' };
  return { ok: false, text: '' };
}

// formFromSettings: the form's values, by field name: text for boxes, true/false for checkboxes.
export function formFromSettings(settings = {}) {
  const values = {};
  for (const f of FIELDS) {
    const v = get(settings, f.name);
    if (f.kind === 'mbps') values[f.name] = v > 0 ? String(Math.round((v / MB) * 10000) / 10000) : '';
    else values[f.name] = f.kind === 'bool' ? v === true : v == null ? '' : String(v);
  }
  return values;
}

function parse(f, raw) {
  if (f.kind === 'bool') return { value: raw === true };
  if (f.kind === 'int') {
    const s = String(raw ?? '').trim();
    return /^-?\d+$/.test(s) ? { value: Number(s) } : { error: 'a whole number' };
  }
  if (f.kind === 'mbps') {
    const s = String(raw ?? '').trim();
    if (s === '') return { value: 0 };
    return /^\d+(\.\d+)?$/.test(s) ? { value: Math.round(Number(s) * MB) } : { error: 'a number of MB/s, or empty for no limit' };
  }
  return { value: String(raw ?? '').trim() };
}

// changesFrom compares the form with the settings it was filled from: {changes} for PUT /settings (only what
// changed; delayMs and timeouts go whole when one of their numbers did), or {errors} for what can't be sent.
export function changesFrom(values, current = {}) {
  const changes = {};
  const errors = {};
  for (const f of FIELDS) {
    const r = parse(f, values[f.name]);
    if (r.error) {
      errors[f.name] = r.error;
      continue;
    }
    if (r.value === (get(current, f.name) ?? DEFAULTS[f.kind])) continue;
    const [top, sub] = f.name.split('.');
    if (sub) changes[top] = { ...current[top], ...changes[top], [sub]: r.value };
    else changes[top] = r.value;
  }
  return Object.keys(errors).length ? { errors } : { changes };
}

// fieldErrors turns the engine's 400 details ([{field, message}]) into {field: message}. A detail for a pair
// (the engine says "delayMs" when min is above max) goes on the pair's last box; one for a field the form
// doesn't have goes under '' (shown at the top).
export function fieldErrors(details) {
  const names = new Set(FIELDS.map(f => f.name));
  const out = {};
  for (const d of Array.isArray(details) ? details : []) {
    const part = FIELDS.filter(f => f.name.startsWith(`${d?.field}.`)).at(-1);
    const key = names.has(d?.field) ? d.field : part ? part.name : '';
    out[key] = out[key] ? `${out[key]}; ${d?.message}` : String(d?.message ?? '');
  }
  return out;
}
