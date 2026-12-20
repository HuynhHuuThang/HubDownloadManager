// SPDX-License-Identifier: GPL-3.0-or-later
//
// The Review log window's rules (spec v2 contract 11, T37) on top of the extension's lib/review.js: the engine's
// entries as the table's rows, and what each action says. Pure, so node can test it (test/reviewrows.test.js);
// review.js draws.

import { rows, checkFileName, checkFolder } from './lib/review.js';
import { problemText } from './lib/list_parser.js';

const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

// logRows is the engine's log as v1's rows, with each entry's id and whether it has a login token. Whether a token
// still is in Chrome isn't known until an export or a download asks for it; recapture is the ids the engine last
// said had none.
export function logRows(entries = [], recapture = new Set(), now = new Date()) {
  return rows(entries, {}, now).map((row, i) => ({
    ...row,
    id: entries[i].id,
    token: Boolean(entries[i].hasAuthorization),
    recapture: recapture.has(entries[i].id),
  }));
}

// idsOf is the ids of the selected rows (selected holds URLs, as lib/review.js selects them), in table order.
export function idsOf(all, selected) {
  return all.filter(r => selected.has(r.url)).map(r => r.id);
}

// checkEdit checks a Name ("fileName") or Folder box's text as it is typed: {value} to save (trimmed), or
// {error} to show under the row, like "folder: no \"..\" in it".
export function checkEdit(field, text) {
  const check = (field === 'fileName' ? checkFileName : checkFolder)(text);
  return check.error ? { error: `${field === 'fileName' ? 'name' : 'folder'}: ${check.error}` } : { value: check.value };
}

// The confirm bar's questions.
export function deleteQuestion(n) {
  return `Delete ${plural(n, 'item')} from the log? This can't be undone.`;
}
export function clearQuestion(n) {
  return `Delete all ${plural(n, 'logged item')}? This can't be undone.`;
}

// recaptureNote says that some entries went without their token.
function recaptureNote(n, what) {
  return n ? ` ${plural(n, 'item')} ${what} without a login token: Chrome no longer has it. Open ${n === 1 ? 'its page' : 'their pages'} in Chrome again (re-capture), then try again.` : '';
}

// importMessage is what Import says: {text, tone, lines} (lines: the list's problems).
export function importMessage(r) {
  const lines = (r?.problems || []).map(problemText);
  if (r?.refused) {
    const errors = (r.problems || []).filter(p => p.severity === 'error').length;
    return { text: `${r.file} wasn't imported: ${errors ? plural(errors, 'error') : r.refused}.`, tone: 'bad', lines };
  }
  const parts = [`Imported ${r.file}: ${r.added} new`];
  if (r.already) parts.push(`${r.already} already in the log`);
  if (r.credentialsLeftOut) parts.push(`cookies left out for ${plural(r.credentialsLeftOut, 'item')} (Chrome gives them when downloading)`);
  return { text: `${parts.join(', ')}.${lines.length ? ' Warnings:' : ''}`, tone: 'good', lines };
}

// exportMessage is what Export says.
export function exportMessage(r, withCredentials) {
  const text = `Exported ${plural(r.count, 'item')} to ${r.path}${withCredentials ? ', with credentials: keep it private' : ''}.`;
  return { text: text + recaptureNote(r.recapture?.length || 0, 'went'), tone: withCredentials || r.recapture?.length ? 'bad' : 'good', lines: [] };
}

// downloadMessage is what Download selected says once the batch is added.
export function downloadMessage(r) {
  const lines = (r.warnings || []).map(problemText);
  const text = `Added ${plural(r.files, 'file')} as batch ${r.batchId}. Follow it in All Downloads.`;
  return { text: text + recaptureNote(r.recapture?.length || 0, 'will download'), tone: r.recapture?.length ? 'bad' : 'good', lines };
}
