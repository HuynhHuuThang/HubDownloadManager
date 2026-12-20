// SPDX-License-Identifier: GPL-3.0-or-later
//
// All Downloads (docs/design/mockups/all_downloads.html): one table, a row per file, or a row per batch that unfolds to
// its files. feed.js has the engine's downloads, live; downloads_view.js says what to list and how it reads;
// columns.js looks after the headings; table_row.js draws one row. This file puts them together and runs what you ask.
//
// The table itself has the focus and names the current row (aria-activedescendant): its rows come and go as you
// scroll, because only the ones in view are drawn.

import { Clipboard } from '/wails/runtime.js';
import {
  ACTIONS, BATCHES, GROUPS, RANGES, ROW_HEIGHT, NESTED_HEIGHT, actionLabel, batchFromHash, canDo, canRun, clearQuestion, countFiles, emptyText, filesOf,
  formatLeft, formatWhen, fromText, hasTabs, isSort, listRows, nextSelection, openQuestion, pick, removeQuestion, requestsFor, rowOffsets, rowsInView,
  sortsDownFirst, summaryText, trashQuestion, trashText, viewFromHash, viewTitle,
} from './downloads_view.js';
import { formatSize } from './lib/review.js';
import { formatSpeed } from './lib/downloads.js';
import { feed, onFeed } from './feed.js';
import { COLUMNS, Columns } from './columns.js';
import { Details } from './details.js';
import { makeRow, updateRow } from './table_row.js';
import { ask, closeMenu, openMenu } from './menu.js';
import { call, createElement, createIcon, errorText, getElement, loadSaved, save, setAttribute, setText } from './dom.js';

const saved = loadSaved('hubdl.downloads', {});
// What the window shows. The view is in the address (#view=…); the sorting, the range and the panel are kept.
const ui = {
  view: viewFromHash(location.hash) || 'all', group: 'all', query: '', range: pick(saved.range, RANGES, 'week'),
  sort: isSort(saved.sort) ? saved.sort : 'added', desc: saved.desc !== false, details: saved.details === true,
  open: new Set(), selected: new Set(), anchor: '', current: '',
};
const saveChoices = () => save('hubdl.downloads', { range: ui.range, sort: ui.sort, desc: ui.desc, details: ui.details });

const table = getElement('table');
const wrap = getElement('tableWrap');
const rowsEl = getElement('rows');
const searchEl = getElement('search');
const messageEl = getElement('message');
const toastEl = getElement('toast');
const tabsEl = getElement('tabs');
const rangeEl = getElement('range');

let shown = { list: [], base: [], tabs: {} };
let offsets = [0];
const drawn = new Map(); // row id → its nodes
let wanted = null; // {batch, file}: a batch to show once the downloads are loaded

// --- Messages ---

// say shows what went wrong, until it is closed or something else is said; toast, what went well, for a while.
function say(text) {
  messageEl.hidden = !text;
  setText(getElement('messageText'), text || '');
}
let toastTimer = 0;
function toast(text) {
  say('');
  toastEl.textContent = text;
  toastEl.hidden = !text;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { toastEl.hidden = true; }, 6000);
}
getElement('messageClose').addEventListener('click', () => say(''));

// --- The toolbar, the tabs and the headings ---

const columns = new Columns({
  table, wrap, head: getElement('heads'), guide: getElement('guide'), fit: fitWidth,
  onSort: (key) => {
    ui.desc = ui.sort === key ? !ui.desc : sortsDownFirst(key);
    ui.sort = key;
    saveChoices();
    draw();
  },
});

const details = new Details(getElement('details'), {
  close: () => setDetails(false), retry: (chosen) => run('retry', chosen), report: exportReport, openSite,
});

const tools = new Map(); // action → button
for (const holder of document.querySelectorAll('[data-tools]')) {
  for (const action of holder.dataset.tools.split(' ')) {
    const { label, icon } = ACTIONS[action];
    const button = createElement('button', action === 'trash' ? 'tool danger' : 'tool');
    button.type = 'button';
    button.title = label;
    button.setAttribute('aria-label', label);
    button.append(createIcon(icon));
    button.addEventListener('click', () => run(action, chosenRows()));
    tools.set(action, button);
    holder.append(button);
  }
}
for (const node of document.querySelectorAll('[data-icon-name]')) node.prepend(createIcon(node.dataset.iconName));

const tabs = new Map();
for (const [group, label] of Object.entries(GROUPS)) {
  const button = createElement('button', '', label);
  button.type = 'button';
  const count = createElement('span', 'count');
  button.append(count);
  button.addEventListener('click', () => change({ group }));
  tabs.set(group, { button, count });
  tabsEl.append(button);
}
for (const [range, label] of Object.entries(RANGES)) rangeEl.append(new Option(label, range));
rangeEl.value = ui.range;

// change shows something else: another view, tab or search starts at its top, with nothing selected.
function change(changes) {
  Object.assign(ui, changes);
  ui.selected = new Set();
  ui.anchor = ui.current = '';
  closeMenu();
  wrap.scrollTop = 0;
  draw();
}

// --- Drawing ---

const chosenRows = () => shown.list.filter(r => ui.selected.has(r.id));

function draw() {
  if (!feed.loaded) {
    if (feed.problem) say(`Can't load the downloads: ${feed.problem}. They load when the engine is back.`);
    return;
  }
  if (messageEl.textContent.startsWith("Can't load")) say('');
  const batch = takeWanted();
  shown = listRows(feed, ui);
  offsets = rowOffsets(shown.list, ui.view === BATCHES);
  const ids = new Set(shown.list.map(r => r.id));
  for (const id of ui.selected) if (!ids.has(id)) ui.selected.delete(id); // never act on a row you can't see
  if (!ids.has(ui.current)) ui.current = '';

  const title = viewTitle(ui.view);
  setText(getElement('title'), title);
  setText(getElement('summary'), summaryText(shown, ui.view, feed.batches.length));
  tabsEl.hidden = !hasTabs(ui.view);
  for (const [group, { button, count }] of tabs) {
    setAttribute(button, 'aria-pressed', group === ui.group);
    setText(count, String(shown.tabs[group] ?? 0));
  }
  getElement('history').hidden = ui.view !== 'finished';
  getElement('clearHistory').disabled = !shown.base.length;
  getElement('folds').hidden = ui.view !== BATCHES || !feed.batches.length;
  columns.showSort(ui.sort, ui.desc, ui.view === 'finished' ? 'Finished' : 'Added');
  setAttribute(table, 'role', ui.view === BATCHES ? 'treegrid' : 'grid');
  setAttribute(table, 'aria-label', title);
  setAttribute(table, 'aria-rowcount', shown.list.length + 1);

  const empty = !shown.list.length;
  table.hidden = empty;
  getElement('empty').hidden = !empty;
  if (empty) {
    const words = emptyText(ui, feed.files.length);
    setText(getElement('emptyTitle'), words.title);
    setText(getElement('emptyText'), words.text);
    getElement('clearSearch').hidden = !words.clear;
  }
  drawChosen(); // before the rows: the details panel takes some of their height
  drawRows();
  if (batch) scrollToBatch(batch);
}

// drawChosen is what depends on the selection: the toolbar, the count and the details.
function drawChosen() {
  const chosen = chosenRows();
  const batches = chosen.filter(r => r.kind === 'batch').length;
  const files = `${countFiles(filesOf(chosen).length)} selected`;
  setText(getElement('picked'), batches ? `${batches} batch${batches === 1 ? '' : 'es'}, ${files}` : chosen.length ? `${chosen.length} selected` : '');
  for (const [action, button] of tools) button.disabled = !canRun(action, chosen);
  columns.pickAll.checked = chosen.length > 0 && chosen.length === shown.list.length;
  columns.pickAll.indeterminate = chosen.length > 0 && chosen.length < shown.list.length;
  table.classList.toggle('many', chosen.length > 1);
  setAttribute(getElement('detailsButton'), 'aria-pressed', ui.details);
  details.show(ui.details, chosen);
}

// drawRows draws the rows in view, and gives the rest its height above and below.
function drawRows() {
  const { list } = shown;
  const [first, last] = rowsInView(offsets, wrap.scrollTop, wrap.clientHeight);
  const nodes = [];
  const seen = new Set();
  for (let i = first; i < last; i++) {
    const row = list[i];
    seen.add(row.id);
    let parts = drawn.get(row.id);
    if (!parts) drawn.set(row.id, (parts = makeRow(row.id)));
    updateRow(parts, row, {
      index: i, inBatches: ui.view === BATCHES, chosen: ui.selected.has(row.id), current: row.id === ui.current, unfolded: ui.open.has(row.id),
      when: shownTime(row),
    });
    nodes.push(parts.root);
  }
  for (const id of [...drawn.keys()]) if (!seen.has(id)) drawn.delete(id);
  getElement('above').style.height = `${offsets[first] ?? 0}px`;
  getElement('below').style.height = `${(offsets.at(-1) ?? 0) - (offsets[last] ?? 0)}px`;
  if (rowsEl.children.length !== nodes.length || nodes.some((n, i) => rowsEl.children[i] !== n)) rowsEl.replaceChildren(...nodes);
  setAttribute(table, 'aria-activedescendant', ui.current && drawn.has(ui.current) ? `row-${ui.current}` : null);
}

// shownTime is the last column: when it finished in the Finished view, else when it was added.
const shownTime = (row) => formatWhen(ui.view === 'finished' ? row.finishedAt || row.addedAt : row.addedAt);

// fitWidth is how wide a column must be to show all of its text, in every row of the list and not only those drawn.
const canvas = document.createElement('canvas').getContext('2d');
function fitWidth(key) {
  const family = getComputedStyle(document.body).fontFamily;
  const measure = (text, size = 13, weight = 400) => {
    canvas.font = `${weight} ${size}px ${family}`;
    return canvas.measureText(text).width;
  };
  const textWidth = {
    name: (r) => {
      const nested = ui.view === BATCHES && r.kind === 'file';
      const before = (r.kind === 'batch' ? 26 : 0) + (nested ? 60 : 30) + 10; // the arrow, the indent, the icon
      return before + Math.max(measure(r.name, 13, nested ? 400 : 600), measure(fromText(r, nested), 11.5));
    },
    size: (r) => measure(formatSize(r.size)),
    status: (r) => 21 + measure(r.label),
    progress: (r) => (r.kind === 'file' && r.problem ? measure(r.problem, 12) : 118),
    speed: (r) => measure(formatSpeed(r.speed)),
    left: (r) => measure(formatLeft(r.left)),
    added: (r) => measure(shownTime(r)),
  }[key];
  const head = measure(COLUMNS.find(c => c.key === key).label, 12, 600) + 18;
  return Math.ceil(shown.list.reduce((widest, r) => Math.max(widest, textWidth(r)), head)) + 20;
}

// --- Selecting ---

function select(id, how) {
  Object.assign(ui, nextSelection(ui, shown.list.map(r => r.id), id, how));
  ui.current = id;
  drawChosen();
  drawRows();
}

function selectMany(ids) {
  ui.selected = new Set(ids);
  drawChosen();
  drawRows();
}

// bringIntoView scrolls the row at index just far enough, below the headings, which stay on top.
function bringIntoView(index) {
  const head = getElement('heads').offsetHeight;
  if (offsets[index] < wrap.scrollTop) wrap.scrollTop = offsets[index];
  else if (offsets[index + 1] + head > wrap.scrollTop + wrap.clientHeight) wrap.scrollTop = offsets[index + 1] + head - wrap.clientHeight;
}

function toggleFold(id) {
  if (!ui.open.delete(id)) ui.open.add(id);
  draw();
}

function rowAt(event) {
  const id = event.target.closest('#rows tr')?.dataset.id;
  return id && shown.list.find(r => r.id === id);
}

rowsEl.addEventListener('click', (e) => {
  const row = rowAt(e);
  if (!row) return;
  if (e.target.closest('.fold')) {
    toggleFold(row.id);
    return;
  }
  table.focus({ preventScroll: true });
  const more = e.target.closest('.more');
  if (more) {
    if (!ui.selected.has(row.id)) select(row.id);
    const box = more.getBoundingClientRect();
    showRowMenu(box.right - 220, box.bottom + 4);
    return;
  }
  select(row.id, { extend: e.shiftKey, toggle: e.ctrlKey || e.metaKey || Boolean(e.target.closest('.c-check')) });
});
rowsEl.addEventListener('dblclick', (e) => {
  const row = rowAt(e);
  if (row && !e.ctrlKey && !e.shiftKey && !e.target.closest('.c-check, .more, .fold')) activate(row);
});
rowsEl.addEventListener('contextmenu', (e) => {
  const row = rowAt(e);
  if (!row) return;
  e.preventDefault();
  table.focus({ preventScroll: true });
  if (!ui.selected.has(row.id)) select(row.id);
  showRowMenu(e.clientX, e.clientY);
});
getElement('heads').addEventListener('contextmenu', (e) => {
  e.preventDefault();
  const key = e.target.closest('th')?.dataset.column;
  openMenu(e.clientX, e.clientY, [[
    ...(key ? [{ label: 'Fit this column', icon: 'widths', run: () => columns.fitColumn(key) }] : []),
    { label: 'Reset column widths', icon: 'retry', run: () => columns.reset() },
  ]]);
});
columns.pickAll.addEventListener('change', () => selectMany(columns.pickAll.checked ? shown.list.map(r => r.id) : []));
wrap.addEventListener('scroll', () => {
  closeMenu();
  drawRows();
});
new ResizeObserver(() => drawRows()).observe(wrap);

// activate is a double click or Enter: a batch unfolds, a finished file opens.
function activate(row) {
  if (row.kind === 'batch') toggleFold(row.id);
  else if (canDo(row, 'open')) run('open', [row]);
}

table.addEventListener('keydown', (e) => {
  if (e.target !== table || !shown.list.length) return;
  if (pressKey(e, shown.list, shown.list.findIndex(r => r.id === ui.current))) e.preventDefault();
});

// pressKey does what a key does in the table, at the current row (index at, -1 for none), and says whether it did.
function pressKey(e, list, at) {
  const page = Math.max(1, Math.floor(wrap.clientHeight / ROW_HEIGHT) - 2);
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, PageDown: at + page, PageUp: at - page, Home: 0, End: list.length - 1 }[e.key];
  if (to !== undefined) {
    const next = Math.max(0, Math.min(list.length - 1, to));
    bringIntoView(next);
    select(list[next].id, { extend: e.shiftKey });
    return true;
  }
  if (e.key === 'a' && e.ctrlKey) {
    selectMany(list.map(r => r.id));
    return true;
  }
  if (e.key === 'Escape' && ui.selected.size) {
    selectMany([]);
    return true;
  }
  if (at < 0) return false;
  const row = list[at];
  if (e.key === ' ') select(row.id, { toggle: true });
  else if (e.key === 'Enter') activate(row);
  else if (e.key === 'Delete') run('remove', chosenRows());
  else if (e.key === 'ContextMenu' || (e.key === 'F10' && e.shiftKey)) {
    bringIntoView(at);
    if (!ui.selected.has(row.id)) select(row.id);
    const box = drawn.get(row.id)?.root.getBoundingClientRect();
    if (box) showRowMenu(box.left + 60, box.bottom);
  } else if (e.key === 'ArrowRight' && row.kind === 'batch') {
    if (!ui.open.has(row.id)) toggleFold(row.id);
  } else if (e.key === 'ArrowLeft' && ui.view === BATCHES) {
    if (ui.open.has(row.batchId)) toggleFold(row.batchId);
    bringIntoView(shown.list.findIndex(r => r.id === row.batchId));
    select(row.batchId);
  } else return false;
  return true;
}

document.addEventListener('keydown', (e) => {
  if (e.key !== 'f' || !e.ctrlKey) return;
  e.preventDefault();
  searchEl.focus();
  searchEl.select();
});

// --- The row's menu ---

function showRowMenu(x, y) {
  const chosen = chosenRows();
  const one = chosen.length === 1 ? chosen[0] : null;
  const batch = one?.kind === 'batch' ? one : null;
  const file = one?.kind === 'file' ? one : null;
  const items = (actions) => actions.filter(action => canRun(action, chosen)).map(action => (
    { label: actionLabel(action, Boolean(batch)), icon: ACTIONS[action].icon, danger: action === 'trash', run: () => run(action, chosen) }));
  const about = [];
  if (file) {
    about.push({ label: 'Copy address', icon: 'copy', run: () => attempt('Copy address', () => Clipboard.SetText(file.url)) });
    if (file.openSite) about.push({ label: `Open ${file.openSite.host} in Chrome`, icon: 'globe', run: () => openSite(file) });
    if (ui.view !== BATCHES) about.push({ label: 'Show this batch', icon: 'stack', run: () => showBatch(file.batchId, file.id) });
  }
  if (batch) {
    about.push({ label: ui.open.has(batch.id) ? 'Hide files' : 'Show files', icon: 'fold', run: () => toggleFold(batch.id) });
    about.push({ label: 'Export report', icon: 'report', run: () => exportReport(batch.id) });
  }
  if (one && !ui.details) about.push({ label: 'Details', icon: 'panel', run: () => setDetails(true) });
  openMenu(x, y, [items(['open', 'reveal', 'resume', 'pause', 'cancel', 'retry']), about, items(['remove', 'trash'])],
    () => table.focus({ preventScroll: true }));
}

// --- Actions ---

async function run(action, chosen) {
  const files = filesOf(chosen).filter(f => canDo(f, action));
  if (!files.length) return;
  say('');
  if (action === 'remove') await remove(files);
  else if (action === 'trash') await trash(files);
  else if (ACTIONS[action].one) await runOnFile(action, files[0]);
  else await runOnAll(action, requestsFor(action, chosen));
}

async function runOnFile(action, file) {
  const question = action === 'open' ? openQuestion(file) : null;
  if (question && !await ask(question)) return;
  await attempt(ACTIONS[action].label, () => call('RunAction', 'job', file.id, action));
}

async function runOnAll(action, requests) {
  const problems = [];
  for (const { kind, id } of requests) {
    try {
      await call('RunAction', kind, id, action);
    } catch (err) {
      problems.push(errorText(err));
    }
  }
  if (problems.length) say(`${ACTIONS[action].label}: ${problems[0]}${problems.length > 1 ? ` (and ${problems.length - 1} more)` : ''}`);
}

// attempt runs one thing, and says what went wrong with it.
async function attempt(label, work) {
  try {
    return await work();
  } catch (err) {
    say(`${label}: ${errorText(err)}`);
    return undefined;
  }
}

async function remove(files) {
  const question = removeQuestion(files);
  if (question && !await ask(question)) return;
  const done = await attempt('Remove from list', () => call('RemoveDownloads', files.map(f => f.id)));
  if (done) toast(`Removed ${countFiles(done.forgotten)} from the list. Finished files are still on disk.`);
}

async function trash(files) {
  if (!await ask(trashQuestion(files))) return;
  const names = new Map(files.map(f => [f.id, f.name]));
  const done = await attempt('Delete file', () => call('TrashFiles', files.map(f => f.id)));
  if (!done) return;
  const { text, bad } = trashText(done, (id) => names.get(id) || id);
  if (bad) say(text);
  else toast(text);
}

async function exportReport(batchId) {
  const path = await attempt('Export report', () => call('SaveReport', batchId));
  if (path) toast(`Saved the report to ${path}.`);
}

function openSite(file) {
  attempt('Open site in Chrome', () => call('RunAction', 'job', file.id, 'open-site'));
}

getElement('clearHistory').addEventListener('click', async () => {
  const ids = shown.base.map(f => f.id); // everything in the range, also what the search hides: the question counts it
  if (!ids.length || !await ask(clearQuestion(ids.length, ui.range))) return;
  const done = await attempt('Clear history', () => call('ClearHistory', ids));
  if (done) toast(`Cleared ${countFiles(done.forgotten)} from the list. The files are still on disk.`);
});

// --- The rest of the toolbar ---

function setDetails(open) {
  ui.details = open;
  saveChoices();
  draw();
}
getElement('detailsButton').addEventListener('click', () => setDetails(!ui.details));
searchEl.addEventListener('input', () => change({ query: searchEl.value }));
searchEl.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && searchEl.value) clearSearch();
  else if (e.key === 'ArrowDown' && shown.list.length) table.focus();
  else return;
  e.preventDefault();
});
function clearSearch() {
  searchEl.value = '';
  change({ query: '' });
}
getElement('clearSearch').addEventListener('click', clearSearch);
rangeEl.addEventListener('change', () => {
  change({ range: rangeEl.value });
  saveChoices();
});
getElement('unfoldAll').addEventListener('click', () => {
  ui.open = new Set(feed.batches.map(b => b.id));
  draw();
});
getElement('foldAll').addEventListener('click', () => {
  ui.open.clear();
  draw();
});

// --- Views, and showing one batch ---

function showBatch(batch, file = '') {
  wanted = { batch, file };
  draw();
}

// takeWanted turns the window to Batches, with the wanted batch unfolded and its file (or it) selected. It returns the
// batch to scroll to, or "".
function takeWanted() {
  if (!wanted) return '';
  const { batch, file } = wanted;
  wanted = null;
  if (!feed.hasBatch(batch)) {
    say('That download is no longer in the list: it was removed.');
    return '';
  }
  const id = file || batch;
  ui.open.add(batch);
  Object.assign(ui, { view: BATCHES, group: 'all', query: '', selected: new Set([id]), anchor: id, current: id });
  searchEl.value = '';
  history.replaceState(null, '', `#view=${BATCHES}`);
  window.dispatchEvent(new HashChangeEvent('hashchange')); // replaceState tells nobody, and the sidebar must know
  return batch;
}

function scrollToBatch(batch) {
  wrap.scrollTop = offsets[shown.list.findIndex(r => r.id === batch)];
  const current = shown.list.findIndex(r => r.id === ui.current);
  if (current >= 0) bringIntoView(current); // a file far down a long batch
  drawRows();
  table.focus({ preventScroll: true });
  const root = drawn.get(batch)?.root;
  if (!root) return;
  root.classList.remove('flash');
  void root.offsetWidth; // start the mark again when the same batch is asked for twice
  root.classList.add('flash');
  root.addEventListener('animationend', () => root.classList.remove('flash'), { once: true });
}

// The address says what to show: a view, or a notification's batch (T38).
function readAddress() {
  const batch = batchFromHash(location.hash);
  if (batch) {
    showBatch(batch);
    return;
  }
  const view = viewFromHash(location.hash) || 'all';
  if (view === ui.view) return;
  say(''); // about the view you leave
  searchEl.value = '';
  change({ view, group: 'all', query: '' });
}
window.addEventListener('hashchange', readAddress);

document.documentElement.style.setProperty('--row', `${ROW_HEIGHT}px`);
document.documentElement.style.setProperty('--row-nested', `${NESTED_HEIGHT}px`);
onFeed(draw);
readAddress();
