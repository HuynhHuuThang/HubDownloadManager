// SPDX-License-Identifier: GPL-3.0-or-later
// The log page (spec contract 4): "Now open" for the active run, then every page of every run kept, filterable by
// site, run and state, with Clear per site. It updates live from storage and only asks background.js to change
// anything (Clear).

import { KEYS } from '../lib/store.js';
import { withLive, sitesIn, entries, progressLine, progressParts, stateKind, stateSince, pageAddress } from '../lib/log.js';

const SHOWN_ENTRIES = 500;
const STATES = ['queued', 'opening', 'loading', 'loaded', 'waiting', 'reading', 'done', 'timed out', 'declined', 'lost', 'failed',
  'closed by you', 'canceled', 'interrupted', 'not run'];
const getElement = (id) => document.getElementById(id);
const time = (ms) => (ms ? new Date(ms).toLocaleString('en-GB', { hour12: false }) : '');
const clock = (ms) => new Date(ms).toLocaleTimeString('en-GB', { hour12: false });

let run = null;     // the stored run (live)
let history = [];   // records, newest first

const stored = await chrome.storage.local.get([KEYS.run, KEYS.history]);
run = stored[KEYS.run] ?? null;
history = stored[KEYS.history] ?? [];

for (const state of STATES) getElement('state').append(new Option(state, state));
for (const id of ['site', 'run', 'state']) getElement(id).onchange = () => (id === 'site' ? (fillRuns(), drawEntries()) : drawEntries());
getElement('clear').onclick = async () => {
  const site = getElement('site').value;
  if (!site || !confirm(`Clear every finished run of ${site} from the log? This can't be undone.`)) return;
  const answer = await chrome.runtime.sendMessage({ type: 'clearSite', site });
  getElement('count').textContent = answer?.kept ? `Cleared; the run of ${site} still going stays.` : 'Cleared.';
};

chrome.storage.onChanged.addListener((changes, area) => {
  if (area !== 'local') return;
  if (changes[KEYS.run]) run = changes[KEYS.run].newValue ?? null;
  if (changes[KEYS.history]) history = changes[KEYS.history].newValue ?? [];
  if (changes[KEYS.run] || changes[KEYS.history]) drawAll();
});
setInterval(drawNow, 1000); // the "For" column counts up

drawAll();

function drawAll() {
  fillSites();
  fillRuns();
  drawNow();
  drawEntries();
}

// --- now open ---

function drawNow() {
  const active = run && (run.state === 'running' || run.state === 'paused');
  getElement('nowLine').textContent = run ? `${run.site} · ${progressLine(run)}` : 'No run yet.';
  getElement('nowBar').hidden = !active;
  for (const [kind, share] of Object.entries(active ? progressParts(run) : {})) {
    getElement('nowBar').querySelector(`.${kind}`).style.width = `${share}%`;
  }
  const receiver = run && (run.receiver ? `Receiver: ${run.receiver.name} ${run.receiver.version}` : `No receiver: ${run.receiverNote}`);
  getElement('nowNotes').textContent = run ? [run.note, receiver].filter(Boolean).join(' · ') : '';
  const open = active ? run.pages.filter((p) => stateSince(p) !== null) : [];
  getElement('nowTable').hidden = open.length === 0;
  getElement('nothingOpen').hidden = open.length > 0;
  getElement('now').replaceChildren(...open.map((p) => row([
    p.number, pageAddress(p), makeState(p.state), `${Math.max(0, Math.round((Date.now() - stateSince(p)) / 1000))} s`, p.message ?? '',
  ], { 0: 'num', 1: 'url', 3: 'when' })));
}

// --- the filters and the entries ---

function records() {
  return withLive(history, run);
}

function fillSites() {
  const chosen = getElement('site').value;
  const sites = sitesIn(records());
  getElement('site').replaceChildren(new Option('All sites', ''), ...sites.map((s) => new Option(s, s)));
  getElement('site').value = sites.includes(chosen) ? chosen : '';
  getElement('clear').disabled = !getElement('site').value;
}

function fillRuns() {
  const chosen = getElement('run').value;
  const site = getElement('site').value;
  const runs = records().filter((r) => !site || r.site === site);
  getElement('run').replaceChildren(new Option('All runs', ''), ...runs.map((r) =>
    new Option(`${time(r.startedAt)} · ${r.site} · ${r.state}`, r.runId)));
  getElement('run').value = runs.some((r) => r.runId === chosen) ? chosen : '';
  getElement('clear').disabled = !site;
}

function drawEntries() {
  const list = entries(records(), { site: getElement('site').value, runId: getElement('run').value, state: getElement('state').value });
  const started = Object.fromEntries(records().map((r) => [r.runId, r.startedAt]));
  getElement('count').textContent = `${list.length} page${list.length === 1 ? '' : 's'}`;
  getElement('entries').replaceChildren(...list.slice(0, SHOWN_ENTRIES).map((e) => row([
    e.site, time(started[e.runId]), e.number, pageAddress(e), makeState(e.state),
    [e.outcome, e.message].filter(Boolean).join(': '), e.times?.ended ? clock(e.times.ended) : '',
  ], { 1: 'when', 2: 'num', 3: 'url', 6: 'when' })));
  getElement('more').textContent = list.length > SHOWN_ENTRIES ? `${list.length - SHOWN_ENTRIES} more: narrow the filters to see them.` : '';
}

function makeState(state) {
  const span = document.createElement('span');
  span.className = `state ${stateKind(state)}`;
  span.textContent = state;
  return span;
}

function row(cells, classes = {}) {
  const tr = document.createElement('tr');
  tr.replaceChildren(...cells.map((content, i) => {
    const td = document.createElement('td');
    td.append(content ?? '');
    if (classes[i]) td.className = classes[i];
    return td;
  }));
  return tr;
}
