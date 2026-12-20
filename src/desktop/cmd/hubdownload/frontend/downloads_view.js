// SPDX-License-Identifier: GPL-3.0-or-later
//
// What the All Downloads window lists (docs/design/mockups/all_downloads.html): the engine's jobs as rows, one per
// file; the sidebar's views (a status, a category, or Batches); the tabs, search and sorting on top; and the words.
// Pure, so node can test it (tests/downloads_view.test.js); downloads.js and sidebar.js draw.

import { ACTIVE, actionsFor, batchActions, jobView, siteView } from './lib/downloads.js';
import { formatSize } from './lib/review.js';

// Categories, as the engine names them (internal/category), in the sidebar's order.
export const CATEGORIES = { video: 'Video', music: 'Music', documents: 'Documents', programs: 'Programs', compressed: 'Compressed', images: 'Images', other: 'Other' };
export const STATUS_VIEWS = { all: 'All Downloads', unfinished: 'Unfinished', finished: 'Finished', failed: 'Failed' };
export const BATCHES = 'batches';
export const GROUPS = { all: 'All', active: 'Active', done: 'Done', failed: 'Failed' };
export const RANGES = { today: 'Today', week: 'Last 7 days', month: 'Last 30 days', all: 'All time' };

// How a state reads: its word, its colour and its icon.
const STATES = {
  queued: ['Queued', '', 'clock'], waiting: ['Waiting', '', 'clock'], probing: ['Connecting', 'run', 'down'],
  downloading: ['Downloading', 'run', 'down'], verifying: ['Checking', 'run', 'join'], joining: ['Joining', 'run', 'join'],
  resolving: ['Finding media', 'run', 'globe'], paused: ['Paused', 'warn', 'hold'], done: ['Done', 'ok', 'check'],
  failed: ['Failed', 'bad', 'alert'], canceled: ['Canceled', '', 'stop'],
};

const plural = (n, word, many = `${word}s`) => `${n} ${n === 1 ? word : many}`;
export const countFiles = (n) => plural(n, 'file');

// --- Views ---

export const isView = (view) => Object.hasOwn(STATUS_VIEWS, view) || view === BATCHES || (view.startsWith('cat:') && Object.hasOwn(CATEGORIES, view.slice(4)));
export const viewTitle = (view) => STATUS_VIEWS[view] || (view === BATCHES ? 'Batches' : CATEGORIES[view.slice(4)]);
// Unfinished, Finished and Failed are a status already, so they have no tabs.
export const hasTabs = (view) => view === 'all' || view === BATCHES || view.startsWith('cat:');

// viewFromHash is the view an address asks for: index.html#view=cat:video. "" for none, or for no view we know.
export function viewFromHash(hash) {
  const view = readHash(hash, 'view');
  return isView(view) ? view : '';
}

// batchFromHash is the batch a notification asks the window to show: index.html#batch=ID&at=… (T38). "" for none, or
// for anything that isn't a batch id (store.NewID: letters, digits, ".", "_", "-").
export function batchFromHash(hash) {
  const id = readHash(hash, 'batch');
  return /^[A-Za-z0-9._-]{1,100}$/.test(id) ? id : '';
}

function readHash(hash, name) {
  const m = new RegExp(`^#(?:.*&)?${name}=([^&]*)`).exec(String(hash || ''));
  if (!m) return '';
  try {
    return decodeURIComponent(m[1]);
  } catch {
    return '';
  }
}

// pick keeps a saved choice only when it is still one of the choices.
export function pick(saved, choices, fallback) {
  return typeof saved === 'string' && Object.hasOwn(choices, saved) ? saved : fallback;
}

// --- Rows ---

const time = (iso) => {
  const t = Date.parse(iso || '');
  return Number.isFinite(t) && t > 0 ? t : 0;
};

function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return '';
  }
}

// fullBatchName is a batch's name as the engine has it; batchName, as the table shows it: without the run's id that the
// Pagination Controller's batches end with ("site page 2/12 · 20261212-041853-332a0e p2"), and by its time when it has
// no name.
export const fullBatchName = (batch) => batch?.name || `Batch ${batch?.id ?? ''}`;
export function batchName(batch, now = Date.now()) {
  if (!batch?.name) return `Batch, ${formatWhen(time(batch?.createdAt), now) || batch?.id || ''}`;
  return batch.name.replace(/( page \d+\/\d+) · [\w-]+ p\d+$/, '$1');
}

// stateLabel is {label, tone, icon} for a job. One that waits for you in Chrome says so instead of its state.
export function stateLabel(job) {
  if (job.state === 'resolving' && String(job.note || '').startsWith('needs you')) return { label: 'Needs you', tone: 'warn', icon: 'alert' };
  const [label, tone, icon] = STATES[job.state] || [job.state, '', 'clock'];
  return { label, tone, icon };
}

// progressOf is 0 to 100, or null when nothing says how much there is. A stream without a size counts its pieces.
function progressOf(job, size) {
  if (job.state === 'done') return 100;
  if (size > 0) return Math.min(100, Math.max(0, (job.received || 0) / size * 100));
  if (job.pieces?.total > 0) return Math.min(100, job.pieces.done / job.pieces.total * 100);
  return null;
}

// fileRow is one job as the table shows it.
export function fileRow(job, batch) {
  const view = jobView(job);
  const received = job.received > 0 ? job.received : 0;
  const size = job.size > 0 ? job.size : job.state === 'done' ? received : job.item?.size > 0 ? job.item.size : 0;
  const speed = job.state === 'downloading' && job.speed > 0 ? job.speed : 0;
  return {
    id: job.id, kind: 'file', job, batch, batchId: job.batchId, name: view.name, url: view.url, site: hostOf(view.url),
    batchName: batch?.name ? batchName(batch) : '', category: Object.hasOwn(CATEGORIES, job.category) ? job.category : 'other',
    state: job.state, ...stateLabel(job), size, received, percent: progressOf(job, size), speed,
    left: speed && size > received ? (size - received) / speed : null,
    addedAt: time(batch?.createdAt || job.createdAt), finishedAt: time(job.finishedAt),
    problem: job.state === 'failed' || job.state === 'resolving' ? view.problem : '', openSite: siteView(job),
  };
}

export const isFailed = (row) => row.state === 'failed' || row.state === 'canceled';
export const isActive = (row) => ACTIVE.has(row.state) || row.state === 'paused';
export const isDone = (row) => row.state === 'done';
const FILE_GROUPS = { all: () => true, active: isActive, done: isDone, failed: isFailed };
const BATCH_GROUPS = {
  all: () => true, active: (b) => b.files.some(isActive), failed: (b) => b.files.some(isFailed),
  done: (b) => b.files.length > 0 && b.files.every(isDone),
};

// Which of its files' states speaks for a batch: whatever is still happening first, then what needs you.
const BATCH_STATES = ['downloading', 'joining', 'verifying', 'probing', 'resolving', 'waiting', 'queued', 'paused', 'failed', 'canceled'];

// batchRow is a batch as the table shows it: its files added together, under the same names as a file's row, so the
// columns and the sorting are the same for both.
export function batchRow(batch, files) {
  const sum = (key) => files.reduce((n, f) => n + f[key], 0);
  const done = files.filter(isDone).length;
  const failed = files.filter(f => f.state === 'failed').length;
  const canceled = files.filter(f => f.state === 'canceled').length;
  const needsYou = files.find(f => f.label === 'Needs you');
  const state = BATCH_STATES.find(s => files.some(f => f.state === s)) || (files.length ? 'done' : 'queued');
  let { label, tone, icon } = needsYou || stateLabel({ state });
  if (state === 'failed') label = `${failed} failed`;
  if (state === 'canceled') label = `${canceled} canceled`;
  const size = sum('size');
  const received = sum('received');
  const speed = sum('speed');
  const moving = files.some(isActive);
  // A stopped batch is measured in files: what failed will not arrive.
  const percent = !files.length ? null : moving ? (size > 0 ? Math.min(99, received / size * 100) : null) : done / files.length * 100;
  return {
    id: batch.id, kind: 'batch', batch, batchId: batch.id, files, name: batchName(batch), fullName: fullBatchName(batch),
    site: [...new Set(files.map(f => f.site).filter(Boolean))].join(', '), state, label, tone, icon, size, received, percent, speed,
    left: speed && size > received ? (size - received) / speed : null, moving, done, failed, canceled,
    addedAt: time(batch.createdAt), finishedAt: time(batch.finishedAt), notVerified: batch.tls === 'NOT VERIFIED',
  };
}

// rowsOf is every file's row and every batch's, the newest batch first and its files in list order. cached keeps the
// rows of jobs that didn't change (changed: the ids that did, or null for all).
export function rowsOf(model, cached = new Map(), changed = null) {
  const files = [];
  const batches = [];
  const rows = new Map();
  for (const batch of model.batchesInOrder()) {
    const own = model.jobsOf(batch.id).map(job => {
      const old = changed && !changed.has(job.id) ? cached.get(job.id) : undefined;
      const row = old && old.job === job && old.batch?.name === batch.name ? old : fileRow(job, batch);
      rows.set(job.id, row);
      return row;
    });
    files.push(...own);
    batches.push(batchRow(batch, own));
  }
  return { files, batches, rows };
}

// countViews is the sidebar's numbers.
export function countViews(files, batchCount) {
  const counts = { all: files.length, unfinished: 0, finished: 0, failed: 0, [BATCHES]: batchCount };
  for (const c of Object.keys(CATEGORIES)) counts[`cat:${c}`] = 0;
  for (const f of files) {
    if (isDone(f)) counts.finished++;
    else if (isFailed(f)) counts.failed++;
    else counts.unfinished++;
    counts[`cat:${f.category}`]++;
  }
  return counts;
}

// --- The list ---

// rangeStart is when range begins (local time, at midnight), or null for all time.
export function rangeStart(range, now = Date.now()) {
  const days = { today: 0, week: 6, month: 29 }[range];
  if (days === undefined) return null;
  const d = new Date(now);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() - days); // a Date, not 24 h steps: a day with a clock change is 23 or 25 h
}

const viewTest = (view) => ({ all: () => true, unfinished: isActive, finished: isDone, failed: isFailed }[view] || ((f) => f.category === view.slice(4)));

const SORT_KEYS = {
  name: (r) => r.name.toLowerCase(), size: (r) => r.size, status: (r) => r.label.toLowerCase(), progress: (r) => r.percent ?? -1,
  speed: (r) => r.speed, left: (r) => r.left ?? Infinity, added: (r) => r.addedAt,
};
export const isSort = (key) => Object.hasOwn(SORT_KEYS, key);
// What a column's first click does: names and words from A, everything else from the largest or newest.
export const sortsDownFirst = (key) => key !== 'name' && key !== 'status';

// sortRows is stable: rows that are equal keep their order (a batch's files stay in list order either way up).
function sortRows(rows, sort, desc, view) {
  const key = sort === 'added' && view === 'finished' ? (r) => r.finishedAt || r.addedAt : SORT_KEYS[sort] || SORT_KEYS.added;
  const keyed = rows.map(r => [key(r), r]);
  keyed.sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0) * (desc ? -1 : 1));
  return keyed.map(([, r]) => r);
}

// listRows is what the table shows for ui {view, group, query, range, sort, desc, open (a Set of unfolded batches)}:
// list: the rows in order (a batch's files follow it when it is unfolded, with nested: the file's batch row);
// base: the view's files before the tabs and the search; tabs: how many rows each tab has.
export function listRows({ files, batches }, ui, now = Date.now()) {
  const words = String(ui.query || '').trim().toLowerCase();
  const has = (...texts) => !words || texts.some(t => t.toLowerCase().includes(words));
  const group = hasTabs(ui.view) ? ui.group : 'all';
  const count = (rows, groups) => Object.fromEntries(Object.keys(GROUPS).map(g => [g, rows.filter(groups[g]).length]));
  if (ui.view === BATCHES) {
    const shown = batches.filter(b => BATCH_GROUPS[group](b) && has(b.name, b.fullName, b.site, ...b.files.map(f => f.name)));
    const list = [];
    for (const b of sortRows(shown, ui.sort, ui.desc, ui.view)) {
      list.push(b);
      if (ui.open?.has(b.id)) list.push(...b.files);
    }
    return { list, base: files, tabs: count(batches, BATCH_GROUPS) };
  }
  let base = files.filter(viewTest(ui.view));
  if (ui.view === 'finished') {
    const from = rangeStart(ui.range, now)?.getTime() ?? -Infinity;
    base = base.filter(f => (f.finishedAt || f.addedAt) >= from);
  }
  const shown = base.filter(f => FILE_GROUPS[group](f) && has(f.name, f.site, f.batch?.name || '', f.url));
  return { list: sortRows(shown, ui.sort, ui.desc, ui.view), base, tabs: count(base, FILE_GROUPS) };
}

// summaryText is the line under the title.
export function summaryText({ base }, view, batchCount) {
  const running = base.filter(f => f.state === 'downloading').length;
  const size = formatSize(base.reduce((n, f) => n + f.size, 0));
  return [view === BATCHES && plural(batchCount, 'batch', 'batches'), countFiles(base.length), running && `${running} downloading`, size && `${size} total`].filter(Boolean).join(' · ');
}

// emptyText is what an empty table says: {title, text, clear} (clear: offer to clear the search).
export function emptyText(ui, total) {
  if (!total) return { title: 'No downloads yet', text: 'Pick files in the HubDownload popup in Chrome, download from the Review log, or add a list with hubdl add.' };
  if (String(ui.query || '').trim()) return { title: 'Nothing matches your search', text: `No name, site or batch here contains “${ui.query.trim()}”.`, clear: true };
  const when = { today: 'today', week: 'in the last 7 days', month: 'in the last 30 days' }[ui.range];
  const texts = { unfinished: 'Nothing is downloading, waiting or paused.', failed: 'No download has failed.', finished: when ? `No download finished ${when}.` : 'No download has finished.' };
  return { title: 'Nothing here', text: texts[ui.view] || (ui.view === BATCHES ? 'No batch is in this tab.' : ui.group !== 'all' ? 'No file is in this tab.' : 'No file is in this category.') };
}

// --- Selecting ---

// nextSelection is the selection after a click or a key on id: alone, added or taken (toggle), or from the anchor to
// it (extend). ids are the rows shown, in order.
export function nextSelection({ selected, anchor }, ids, id, { toggle = false, extend = false } = {}) {
  if (extend && ids.includes(anchor)) {
    const [from, to] = [ids.indexOf(anchor), ids.indexOf(id)].sort((a, b) => a - b);
    return { selected: new Set(ids.slice(from, to + 1)), anchor };
  }
  if (toggle) {
    const next = new Set(selected);
    if (!next.delete(id)) next.add(id);
    return { selected: next, anchor: id };
  }
  return { selected: new Set([id]), anchor: id };
}

// filesOf is the files the chosen rows stand for, each once: a batch stands for all of its files.
export function filesOf(chosen) {
  return [...new Set(chosen.flatMap(r => r.kind === 'batch' ? r.files : [r]))];
}

// --- Actions ---

// ACTIONS: label, icon, and one (it takes a single file).
export const ACTIONS = {
  resume: { label: 'Resume', icon: 'play' }, pause: { label: 'Pause', icon: 'pause' }, cancel: { label: 'Cancel', icon: 'cancel' },
  retry: { label: 'Retry', icon: 'retry' }, open: { label: 'Open', icon: 'open', one: true }, reveal: { label: 'Show in folder', icon: 'folder', one: true },
  remove: { label: 'Remove from list', icon: 'remove' }, trash: { label: 'Delete file…', icon: 'trash' },
};
const BATCH_LABELS = { pause: 'Pause all', resume: 'Resume all', cancel: 'Cancel all', retry: 'Retry failed', remove: 'Remove batch from list', trash: 'Delete its files…' };
export const actionLabel = (action, forBatch) => (forBatch && BATCH_LABELS[action]) || ACTIONS[action].label;

// canDo: this file can be asked to do this, as the engine allows it.
export function canDo(file, action) {
  if (action === 'remove') return true;
  if (action === 'trash' || action === 'open') return isDone(file);
  return actionsFor(file.state).includes(action);
}

// canRun: the action has something to do for the chosen rows.
export function canRun(action, chosen) {
  if (ACTIONS[action].one) return chosen.length === 1 && chosen[0].kind === 'file' && canDo(chosen[0], action);
  return filesOf(chosen).some(f => canDo(f, action));
}

// requestsFor is what to ask the engine for pause, resume, cancel or retry: a whole batch in one request, where the
// engine takes it, and the other files one by one.
export function requestsFor(action, chosen) {
  const requests = [];
  const covered = new Set();
  for (const r of chosen) {
    if (r.kind !== 'batch' || !r.files.some(f => canDo(f, action)) || !batchActions(r.batch).includes(action)) continue;
    requests.push({ kind: 'batch', id: r.id });
    for (const f of r.files) covered.add(f.id);
  }
  for (const f of filesOf(chosen)) if (!covered.has(f.id) && canDo(f, action)) requests.push({ kind: 'job', id: f.id });
  return requests;
}

// The questions before something that can't be taken back, or that runs: {title, text, yes}; null when there is
// nothing to ask.
export function removeQuestion(files) {
  const busy = files.filter(isActive).length;
  if (!busy) return null;
  return { title: 'Remove unfinished downloads?', yes: 'Remove', text: `${plural(busy, "file isn't", "files aren't")} finished. Removing stops the download and deletes what was downloaded so far.` };
}
export function trashQuestion(files) {
  const one = files.length === 1;
  return {
    title: one ? 'Delete this file?' : `Delete ${countFiles(files.length)}?`, yes: 'Move to Recycle Bin',
    text: `${one ? files[0].name : countFiles(files.length)} will move to the Recycle Bin and leave this list. You can restore ${one ? 'it' : 'them'} from the bin.`,
  };
}
export function openQuestion(file) {
  if (file.category !== 'programs') return null;
  return { title: 'Run this program?', yes: 'Run', text: `${file.name} came from ${file.site || 'the internet'}. Programs can change your computer: run it only if you trust that site.` };
}
export function clearQuestion(n, range) {
  const when = { today: ' from today', week: ' from the last 7 days', month: ' from the last 30 days' }[range] || '';
  return { title: 'Clear history?', yes: 'Clear history', text: `${plural(n, 'finished file')}${when} will leave this list. The files stay where they are.` };
}

// trashText is what Delete file says afterwards: {text, bad}.
export function trashText({ moved, failed = [] }, nameOf = (id) => id) {
  const text = moved ? `Moved ${countFiles(moved)} to the Recycle Bin.` : '';
  if (!failed.length) return { text, bad: false };
  const first = `${nameOf(failed[0].id)}: ${failed[0].message}`;
  return { bad: true, text: `${text}${text ? ' ' : ''}${countFiles(failed.length)} stayed. ${first}${failed.length > 1 ? ` (and ${failed.length - 1} more)` : ''}` };
}

// --- Words for the cells ---

// formatWhen: "Today 2:13 PM", "Yesterday 9:40 PM", "7 Dec 2026". "" for no time.
export function formatWhen(t, now = Date.now()) {
  if (!t) return '';
  const today = rangeStart('today', now);
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  const clock = () => new Date(t).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
  if (t >= today.getTime()) return `Today ${clock()}`;
  if (t >= yesterday.getTime()) return `Yesterday ${clock()}`;
  return new Date(t).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
}

// formatLeft: "45s", "3m 05s", "1h 20m": short enough for a column.
export function formatLeft(seconds) {
  if (seconds === null || !Number.isFinite(seconds)) return '';
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, '0')}s`;
  if (s < 360000) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return 'days';
}

// progressText is what stands over a row's bar: {left, right}; empty for one that is done.
export function progressText(row) {
  if (row.kind === 'batch') {
    const total = row.files.length;
    if (row.done === total) return { left: '', right: '' };
    return { left: `${row.done} of ${total} done`, right: row.moving && row.percent !== null ? `${Math.floor(row.percent)}%` : '' };
  }
  if (isDone(row)) return { left: '', right: '' };
  const pieces = row.job.pieces;
  const right = pieces?.total > 0 ? `${pieces.done}/${pieces.total} pieces` : formatSize(row.received);
  return { left: row.percent === null ? (row.received ? '' : '–') : `${row.percent.toFixed(1)}%`, right };
}

// fromText is the small line under a name.
export function fromText(row, nested) {
  if (row.kind === 'batch') {
    return [row.site, countFiles(row.files.length), row.failed && `${row.failed} failed`, row.canceled && `${row.canceled} canceled`, row.notVerified && 'TLS NOT VERIFIED'].filter(Boolean).join(' · ');
  }
  // A batch the Pagination Controller named starts with the site: say it once.
  const batch = nested || !row.batchName ? '' : row.batchName.startsWith(`${row.site} `) ? row.batchName.slice(row.site.length + 1) : row.batchName;
  return [row.site, batch].filter(Boolean).join(' · ');
}

// splitName cuts a name for showing: when it is too long its start is shortened and its end, with the episode number
// or the extension, stays.
export function splitName(name, keep = 9) {
  const letters = [...name];
  return letters.length > 24 ? [letters.slice(0, -keep).join(''), letters.slice(-keep).join('')] : [name, ''];
}

// partsOf is the details panel's bar: the file as pieces {share (of the file, 0 to 1), done (of the piece, 0 to 1)}.
// segments are the engine's unfinished ranges {start, written, end}, all positions in the file: [start, written) is on
// disk, and end is the last byte. What lies between the ranges is done.
export function partsOf(job) {
  if (job.state === 'done') return [{ share: 1, done: 1 }];
  const size = job.size;
  const segments = [...(job.segments || [])].filter(s => s.end >= s.start).sort((a, b) => a.start - b.start);
  if (!(size > 0) || !segments.length) {
    const percent = progressOf(job, size);
    return percent === null ? [] : [{ share: 1, done: percent / 100 }];
  }
  const parts = [];
  let at = 0;
  for (const s of segments) {
    if (s.start > at) parts.push({ share: (s.start - at) / size, done: 1 });
    const length = s.end - s.start + 1;
    parts.push({ share: length / size, done: Math.min(1, Math.max(0, (s.written - s.start) / length)) });
    at = s.end + 1;
  }
  if (at < size) parts.push({ share: (size - at) / size, done: 1 });
  return parts;
}

// --- Drawing only what is on screen ---
// A list can be thousands of rows long; the table draws the ones in view, with a spacer above and below.

export const ROW_HEIGHT = 46;
export const NESTED_HEIGHT = 40;

// rowOffsets is where each row starts, and after them where the list ends.
export function rowOffsets(list, nestedIn) {
  const offsets = [0];
  for (const r of list) offsets.push(offsets.at(-1) + (nestedIn && r.kind === 'file' ? NESTED_HEIGHT : ROW_HEIGHT));
  return offsets;
}

// rowsInView is which rows to draw: [first, last), with some to spare on both sides.
export function rowsInView(offsets, scrollTop, height, spare = 8) {
  const count = offsets.length - 1;
  let low = 0;
  let high = count;
  while (low < high) { // the last row that starts at or above scrollTop
    const middle = (low + high + 1) >> 1;
    if (offsets[middle] <= scrollTop) low = middle;
    else high = middle - 1;
  }
  let last = low;
  while (last < count && offsets[last] < scrollTop + height) last++;
  return [Math.max(0, low - spare), Math.min(count, last + spare)];
}
