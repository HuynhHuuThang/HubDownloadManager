// SPDX-License-Identifier: GPL-3.0-or-later
//
// The download dialog (spec contract 3, T22): the settings a batch gets, prefilled with the engine's defaults.
// Pure: the form's text values in, {settings, errors} out. The ranges are the spec's; the engine checks again
// and its answer is shown as it comes.

// The number fields: [JSON name, label, min, max].
export const NUMBERS = [
  ['maxActiveFiles', 'Files at a time', 1, 64],
  ['connectionsPerFile', 'Connections per file', 1, 16],
  ['requestsPerMinute', 'Requests per minute per host (0: no limit)', 0, 100000],
  ['retries', 'Retries per part', 0, 10],
];
export const DELAY_MAX = 600000;
export const CHOICES = { cookies: ['auto', 'browser', 'none'], resolve: ['off', 'browser'] };

// formValues is what the dialog shows for a settings object (the engine's GET /settings answer).
export function formValues(defaults = {}) {
  const values = {};
  for (const [name] of NUMBERS) values[name] = String(defaults[name] ?? '');
  values.delayMin = String(defaults.delayMs?.min ?? 0);
  values.delayMax = String(defaults.delayMs?.max ?? 0);
  values.folder = defaults.folder ?? '';
  values.cookies = defaults.cookies || 'auto';
  values.resolve = defaults.resolve || 'off';
  values.posterClick = Boolean(defaults.posterClick);
  values.categoryFolders = Boolean(defaults.categoryFolders);
  return values;
}

function whole(text, min, max) {
  const s = String(text ?? '').trim();
  if (!/^\d+$/.test(s)) return { error: `a whole number from ${min} to ${max}` };
  const n = Number(s);
  return n < min || n > max ? { error: `from ${min} to ${max}, not ${n}` } : { value: n };
}

// dialogSettings reads the form: {settings} for POST /batches, or {errors: {field: message}} for every field that
// is wrong. Every field is sent, so the batch gets exactly what the dialog showed.
export function dialogSettings(values) {
  const settings = {};
  const errors = {};
  for (const [name, , min, max] of NUMBERS) {
    const r = whole(values[name], min, max);
    if (r.error) errors[name] = r.error;
    else settings[name] = r.value;
  }
  const lo = whole(values.delayMin, 0, DELAY_MAX);
  const hi = whole(values.delayMax, 0, DELAY_MAX);
  if (lo.error) errors.delayMin = lo.error;
  if (hi.error) errors.delayMax = hi.error;
  if (!lo.error && !hi.error) {
    if (lo.value > hi.value) errors.delayMax = 'not less than the minimum';
    else settings.delayMs = { min: lo.value, max: hi.value };
  }
  const folder = String(values.folder ?? '').trim();
  if (!/^([A-Za-z]:[\\/]|\\\\)/.test(folder)) errors.folder = 'a full path, like C:\\Users\\you\\Downloads\\HubDownload';
  else settings.folder = folder;
  for (const [name, allowed] of Object.entries(CHOICES)) {
    if (allowed.includes(values[name])) settings[name] = values[name];
    else errors[name] = `one of ${allowed.join(', ')}`;
  }
  settings.categoryFolders = values.categoryFolders === true;
  settings.posterClick = settings.resolve === 'browser' && values.posterClick === true; // only with resolve
  return Object.keys(errors).length ? { errors } : { settings };
}
