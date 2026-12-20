// SPDX-License-Identifier: GPL-3.0-or-later
//
// The Review log window (spec v2 contract 11 and 12, T37): v1's review page (T21, T22), on the engine's log. The
// Go side reads and writes the log for it (main.App.Log, EditLog, …) and passes the engine's events; a `log` event
// (log mode in Chrome added something, or another window changed it) loads the log again. The rules are the
// extension's lib/review.js and lib/dialog.js, shared; review_rows.js adds the app's own. This file draws and asks.

import { Call, Events } from '/wails/runtime.js';
import { filterRows, choices, selectVisible, allVisibleSelected, formatSize, EXPIRY_LABELS } from './lib/review.js';
import { formValues, dialogSettings } from './lib/dialog.js';
import { logRows, idsOf, checkEdit, deleteQuestion, clearQuestion, importMessage, exportMessage, downloadMessage } from './review_rows.js';

const call = (name, ...args) => Call.ByName(`main.App.${name}`, ...args);
const errorText = (err) => String(err?.message || err || 'no answer from HubDownload');
const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

const getElement = (id) => document.getElementById(id);
const siteEl = getElement('site');
const typeEl = getElement('type');
const textEl = getElement('text');
const allEl = getElement('all');
const rowsEl = getElement('rows');
const deleteEl = getElement('delete');
const clearEl = getElement('clear');
const countsEl = getElement('counts');
const emptyEl = getElement('empty');
const messageEl = getElement('message');
const downloadEl = getElement('download');
const exportEl = getElement('export');
const withCredentialsEl = getElement('withCredentials');
const credsWarningEl = getElement('credsWarning');
const importEl = getElement('import');
const confirmEl = getElement('confirm');
const confirmTextEl = getElement('confirmText');
const confirmYesEl = getElement('confirmYes');
const dialogEl = getElement('dialog');
const formEl = getElement('settingsForm');
const dialogErrorEl = getElement('dialogError');
const dialogSubmitEl = getElement('dialogSubmit');

let entries = [];
let all = [];
let visible = [];
let selected = new Set(); // URLs, as lib/review.js selects
const recapture = new Set(); // ids the engine said have no token any more (from an export or a download)
const errors = new Map(); // "field url" → {value, message}: a box whose text is wrong, while this window is open
let loaded = false;
let redrawLater = false; // a change came while a box was being edited: load once it is left

// textContent, never innerHTML: names and addresses come from websites.
function createElement(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

// say shows one message, below it a list of lines (an import's problems), and a link to All Downloads.
function say(text, tone = '', lines = [], toDownloads = false) {
  messageEl.hidden = !text;
  messageEl.replaceChildren(text || '');
  if (toDownloads) {
    const a = createElement('a', '', 'Open All Downloads');
    a.href = 'index.html';
    messageEl.append(' ', a);
  }
  if (lines.length) {
    const list = createElement('ul');
    list.append(...lines.map(line => createElement('li', '', line)));
    messageEl.append(list);
  }
  messageEl.className = `message${tone ? ` ${tone}` : ''}`;
}

function capturedText(iso) {
  const at = iso ? new Date(iso) : null;
  if (!at || Number.isNaN(at.getTime())) return '';
  return at.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

// --- Loading: at start, on the engine's `log` events, and after each change. One at a time. ---

let loading = null;
let again = false;
function load() {
  if (loading) {
    again = true;
    return loading;
  }
  loading = (async () => {
    do {
      again = false;
      try {
        entries = await call('Log');
        if (!loaded && messageEl.classList.contains('bad') && messageEl.textContent.startsWith("Can't load")) say('');
        loaded = true;
      } catch (err) {
        if (!loaded) say(`Can't load the review log: ${errorText(err)}. It loads when the engine is back.`, 'bad');
        return;
      }
      show();
    } while (again);
  })().finally(() => {
    loading = null;
  });
  return loading;
}

function show() {
  all = logRows(entries, recapture);
  const urls = new Set(all.map(r => r.url));
  selected = new Set([...selected].filter(u => urls.has(u))); // deleted elsewhere: no longer selected
  fillChoices();
  draw();
}

// The engine's events. A box being typed in isn't drawn over: the load waits until it is left.
Events.On('engine', (ev) => {
  const names = (Array.isArray(ev?.data) ? ev.data : []).map(e => e?.name);
  if (names.includes('log') || names.includes('reload')) loadSoon();
});
rowsEl.addEventListener('focusout', () => {
  if (redrawLater) {
    redrawLater = false;
    setTimeout(load, 0); // after the change event of the box being left
  }
});

// fillChoices keeps the filters' options in step with the log, and the chosen ones chosen.
function fillChoices() {
  const { sites, types } = choices(all);
  for (const [select, values, label] of [[siteEl, sites, 'All sites'], [typeEl, types, 'All types']]) {
    const chosen = select.value;
    select.replaceChildren(new Option(label, ''), ...values.map(v => new Option(v, v)));
    select.value = values.includes(chosen) ? chosen : '';
  }
}

function draw() {
  visible = filterRows(all, { site: siteEl.value, type: typeEl.value, text: textEl.value });
  rowsEl.replaceChildren(...visible.map(rowFor));
  const shown = visible.length === all.length ? '' : ` · ${visible.length} shown`;
  countsEl.textContent = `${plural(all.length, 'item')}${shown}${selected.size ? ` · ${selected.size} selected` : ''}`;
  allEl.checked = allVisibleSelected(selected, visible);
  allEl.indeterminate = !allEl.checked && visible.some(r => selected.has(r.url));
  allEl.disabled = visible.length === 0;
  const n = selected.size;
  deleteEl.disabled = downloadEl.disabled = exportEl.disabled = n === 0;
  deleteEl.textContent = n ? `Delete selected (${n})` : 'Delete selected';
  downloadEl.textContent = n ? `Download selected (${n})` : 'Download selected';
  exportEl.textContent = n ? `Export selected (${n})` : 'Export selected';
  clearEl.disabled = all.length === 0;
  emptyEl.hidden = visible.length > 0 || !loaded;
  emptyEl.textContent = all.length === 0
    ? 'The log is empty. In Chrome, switch on Log mode in the HubDownload popup and browse, or press Scan page.'
    : 'Nothing matches these filters.';
}

function rowFor(r) {
  const tr = createElement('tr', selected.has(r.url) ? 'selected' : '');
  const pick = createElement('input');
  pick.type = 'checkbox';
  pick.checked = selected.has(r.url);
  pick.setAttribute('aria-label', `Select ${r.name}`);
  pick.addEventListener('change', () => {
    if (pick.checked) selected.add(r.url);
    else selected.delete(r.url);
    draw();
  });
  const pickCell = createElement('td', 'pick');
  pickCell.append(pick);

  const errorBox = createElement('div', 'errors'); // why the Name or Folder box is red, under the address
  const nameCell = createElement('td');
  nameCell.append(editBox(r, 'fileName', r.fileName, r.name, errorBox), createElement('div', 'url', r.url));
  if (r.recapture) nameCell.append(createElement('div', 'recapture', 're-capture needed: open its page in Chrome again'));
  nameCell.append(errorBox);

  const folderCell = createElement('td');
  folderCell.append(editBox(r, 'folder', r.folder, "the batch's folder", errorBox));

  const typeCell = createElement('td', 'nowrap', r.type);
  if (r.tag && r.tag !== 'v2') typeCell.append(createElement('span', 'tag', r.tag));
  if (r.token) typeCell.append(createElement('span', 'tag', 'token'));
  const expiryCell = createElement('td');
  expiryCell.append(createElement('span', `pill ${r.expiry}`, EXPIRY_LABELS[r.expiry]));

  tr.append(pickCell, nameCell, folderCell, createElement('td', 'nowrap', r.site), typeCell,
    createElement('td', 'num', formatSize(r.size) || '–'), createElement('td', 'nowrap', capturedText(r.capturedAt)), expiryCell);
  return tr;
}

// The red lines under a row: one per box whose text is wrong.
const errorKey = (r, field) => `${field} ${r.url}`;
function fillErrors(box, r) {
  const found = ['fileName', 'folder'].map(f => errors.get(errorKey(r, f))).filter(Boolean);
  box.replaceChildren(...found.map(e => createElement('div', 'error', e.message)));
}

// editBox is a name or folder box. It is checked as it is typed: wrong text turns it red with the reason under the
// row, and fixing the text takes both away at once. It is saved when it is left (or Enter) and its text is right;
// the engine checks it again. Escape puts the saved value back.
function editBox(r, field, value = '', placeholder, errorBox) {
  const key = errorKey(r, field);
  const input = createElement('input');
  input.type = 'text';
  input.value = errors.get(key)?.value ?? value; // wrong text stays, to be fixed, when the table is drawn again
  input.placeholder = placeholder;
  input.setAttribute('aria-label', `${field === 'fileName' ? 'Name' : 'Folder'} for ${r.name}`);
  const mark = () => {
    const wrong = errors.has(key);
    input.classList.toggle('invalid', wrong);
    input.setAttribute('aria-invalid', String(wrong));
    fillErrors(errorBox, r);
  };
  const recheck = () => {
    const check = checkEdit(field, input.value);
    if (check.error) errors.set(key, { value: input.value, message: check.error });
    else errors.delete(key);
    mark();
    return check;
  };
  mark();
  input.addEventListener('input', recheck);
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') input.blur();
    if (e.key === 'Escape') {
      input.value = value;
      errors.delete(key);
      mark();
      input.blur(); // no change event: the box is back to what is saved
    }
  });
  input.addEventListener('change', async () => {
    const check = recheck();
    if (check.error || check.value === value) return; // wrong (stays red, not saved), or nothing to save
    try {
      await call('EditLog', r.id, field, check.value);
    } catch (err) {
      errors.set(key, { value: input.value, message: errorText(err) });
      mark();
    }
    loadSoon(); // the saved value
  });
  return input;
}

// loadSoon loads the log now, or once the box being typed in is left.
function loadSoon() {
  if (rowsEl.contains(document.activeElement) && document.activeElement.type === 'text') redrawLater = true;
  else load();
}

allEl.addEventListener('change', () => {
  selected = selectVisible(selected, visible, allEl.checked);
  draw();
});
for (const control of [siteEl, typeEl]) control.addEventListener('change', draw);
textEl.addEventListener('input', draw);

// --- Delete and Clear ask first, in the window ---

let pending = null; // what Delete in the confirm bar does
function ask(question, yesLabel, action) {
  pending = action;
  confirmTextEl.textContent = question;
  confirmYesEl.textContent = yesLabel;
  confirmEl.hidden = false;
  getElement('confirmNo').focus();
}
getElement('confirmNo').addEventListener('click', () => {
  confirmEl.hidden = true;
  pending = null;
});
confirmYesEl.addEventListener('click', async () => {
  const action = pending;
  pending = null;
  confirmEl.hidden = true;
  if (action) await action();
});

deleteEl.addEventListener('click', () => {
  const ids = idsOf(all, selected);
  if (!ids.length) return;
  ask(deleteQuestion(ids.length), `Delete ${plural(ids.length, 'item')}`, async () => {
    try {
      const n = await call('DeleteLog', ids);
      selected = new Set();
      say(`Deleted ${plural(n, 'item')}.`);
    } catch (err) {
      say(`Not deleted: ${errorText(err)}`, 'bad');
    }
    load();
  });
});

clearEl.addEventListener('click', () => {
  if (!all.length) return;
  ask(clearQuestion(all.length), 'Clear the log', async () => {
    try {
      await call('ClearLog');
      selected = new Set();
      say('The log is cleared.');
    } catch (err) {
      say(`Not cleared: ${errorText(err)}`, 'bad');
    }
    load();
  });
});

// --- Import, export and Download selected (T22) ---

importEl.addEventListener('click', async () => {
  importEl.disabled = true;
  try {
    const r = await call('ImportLog');
    if (!r.canceled) {
      const m = importMessage(r);
      say(m.text, m.tone, m.lines);
    }
  } catch (err) {
    say(`Not imported: ${errorText(err)}`, 'bad');
  } finally {
    importEl.disabled = false;
  }
  load();
});

withCredentialsEl.addEventListener('change', () => {
  credsWarningEl.hidden = !withCredentialsEl.checked;
});

exportEl.addEventListener('click', async () => {
  const ids = idsOf(all, selected);
  if (!ids.length) return;
  const withCredentials = withCredentialsEl.checked;
  exportEl.disabled = true;
  try {
    const r = await call('ExportLog', ids, withCredentials);
    if (r.path) {
      for (const id of r.recapture || []) recapture.add(id);
      const m = exportMessage(r, withCredentials);
      say(m.text, m.tone);
      show();
    }
  } catch (err) {
    say(`Not exported: ${errorText(err)}`, 'bad');
  } finally {
    draw();
  }
});

// The dialog: the engine's defaults, then the batch.
function fillForm(values) {
  for (const [name, value] of Object.entries(values)) {
    const field = formEl.elements[name];
    if (!field) continue;
    if (field.type === 'checkbox') field.checked = value;
    else field.value = value;
  }
  posterState();
}

function readForm() {
  const values = {};
  for (const field of formEl.elements) {
    if (!field.name) continue;
    values[field.name] = field.type === 'checkbox' ? field.checked : field.value;
  }
  return values;
}

// The poster click only means something with Chrome tabs.
function posterState() {
  const box = formEl.elements.posterClick;
  box.disabled = formEl.elements.resolve.value !== 'browser';
  if (box.disabled) box.checked = false;
}
formEl.elements.resolve.addEventListener('change', posterState);

function showFieldErrors(found = {}) {
  for (const old of formEl.querySelectorAll('.field-error')) old.remove();
  for (const field of formEl.elements) {
    if (!field.name || field.type === 'checkbox') continue;
    field.classList.toggle('invalid', field.name in found);
  }
  for (const [name, message] of Object.entries(found)) {
    formEl.elements[name]?.closest('label')?.append(createElement('span', 'field-error', message));
  }
}

let downloading = []; // the ids the open dialog is for
downloadEl.addEventListener('click', async () => {
  downloading = idsOf(all, selected);
  if (!downloading.length) return;
  let settings;
  try {
    settings = await call('Settings');
  } catch (err) {
    say(`Can't download: ${errorText(err)}. Is the engine running?`, 'bad');
    return;
  }
  fillForm(formValues(settings));
  showFieldErrors();
  dialogErrorEl.hidden = true;
  dialogSubmitEl.textContent = `Download ${plural(downloading.length, 'file')}`;
  dialogSubmitEl.disabled = false;
  dialogEl.showModal();
});

formEl.addEventListener('submit', async (event) => {
  if (event.submitter?.value !== 'send') return; // Cancel closes it
  event.preventDefault();
  const { settings, errors: found } = dialogSettings(readForm());
  showFieldErrors(found);
  if (found) return;
  dialogSubmitEl.disabled = true;
  let r;
  try {
    r = await call('DownloadLog', downloading, settings, '');
  } catch (err) {
    dialogErrorEl.hidden = false;
    dialogErrorEl.textContent = `Not added: ${errorText(err)}`;
    return;
  } finally {
    dialogSubmitEl.disabled = false;
  }
  dialogEl.close();
  for (const id of r.recapture || []) recapture.add(id);
  const m = downloadMessage(r);
  say(m.text, m.tone, m.lines, true);
  show();
});

load();
