// SPDX-License-Identifier: GPL-3.0-or-later
// The links page (docs/spec/subpage_scan.md, contract 5): the Subpage Scan harvests, newest first, and the chosen
// one's links grouped by the pagination page they were first found on, 200 rows at a time per group.
//
// It reads the link log (IndexedDB) itself, all of a harvest's addresses in one pass, and does the filter, the
// counts and the selection in memory: the selection is a set of addresses, so the select button covers rows not
// drawn yet. Delete and Clear are asked of background.js, the only writer. A harvest that is still scanning updates
// live: the page redraws when the stored run changes (each scanned page changes it), and every 2 s while one is
// scanning. Start runs the selected links (background.js startLinkRun) and opens the run page to follow it.

import { openLinkDb } from '../lib/link_db.js';
import { KEYS } from '../lib/store.js';
import {
  ROWS_AT_ONCE, summaryLine, harvestLine, groupTitle, sizeLine, chooseHarvest, matcher, matchLine, groupState, count,
  selectButton, answerOf,
} from '../lib/link_view.js';

const getElement = (id) => document.getElementById(id);
const when = (ms) => new Date(ms).toLocaleString('en-GB', {
  day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false,
});
const LIVE = ['scanning', 'paused'];

const db = await openLinkDb();
let chosen = new URLSearchParams(location.search).get('harvest'); // the harvest shown
let harvest = null;     // its record
let byPage = [];        // its addresses: [{ page, urls }] in log order
let selected = new Set(); // the selected addresses of the harvest shown
let groups = new Map(); // page number → { el, box, list, more, urls (the matching ones), shown, open }

// --- drawing: one draw at a time; a request during a draw draws once more after it ---

let drawing = null;
let again = false;
function refresh() {
  if (drawing) {
    again = true;
    return drawing;
  }
  drawing = (async () => {
    do {
      again = false;
      await draw();
    } while (again);
  })().catch((err) => console.error('Links page: drawing failed', err)).finally(() => { drawing = null; });
  return drawing;
}

async function draw() {
  const harvests = await db.listHarvests();
  const id = chooseHarvest(harvests, chosen);
  if (id !== chosen) show(id, { draw: false });
  drawList(harvests);
  navigator.storage?.estimate?.().then((e) => { getElement('size').textContent = sizeLine(e); }, () => {});
  live(harvests.some((h) => LIVE.includes(h.state)));

  harvest = harvests.find((h) => h.harvestId === id) ?? null;
  getElement('harvestView').hidden = !harvest;
  if (!harvest) return;
  getElement('title').textContent = harvest.site;
  getElement('source').textContent = `${harvest.template} · ${harvest.mode === 'fetch' ? 'Background' : 'Real tab'} · ${harvest.harvestId}`;
  getElement('summary').textContent = summaryLine(harvest);
  const read = await db.linksByPage(id);
  if (id !== chosen) return; // the user picked another harvest meanwhile: its own draw follows
  byPage = read;
  if (selected.size) {
    // a link the 3-page rule removed (while scanning) can't stay selected
    const kept = new Set(byPage.flatMap((g) => g.urls));
    for (const url of selected) if (!kept.has(url)) selected.delete(url);
  }
  drawGroups();
}

function drawList(harvests) {
  getElement('noHarvest').hidden = harvests.length > 0;
  getElement('harvests').replaceChildren(...harvests.map((h) => {
    const li = document.createElement('li');
    const button = document.createElement('button');
    button.className = h.harvestId === chosen ? 'chosen' : '';
    const site = document.createElement('span');
    site.className = 'site';
    site.textContent = h.site;
    const line = document.createElement('span');
    line.className = `line ${h.state}`;
    line.textContent = harvestLine(h, when);
    button.append(site, line);
    button.onclick = () => {
      status('');
      show(h.harvestId);
    };
    li.append(button);
    return li;
  }));
}

const filterText = () => getElement('filter').value;
// Every link the filter shows, on every page, drawn or not, in log order.
const matchingUrls = () => {
  const ok = matcher(filterText());
  return byPage.flatMap(({ urls }) => urls.filter(ok));
};

// The page groups from what is in memory, under the filter. Groups are kept from draw to draw, so open ones stay
// open and keep their Show more; a group with no matching link is hidden.
function drawGroups() {
  const ok = matcher(filterText());
  const shownGroups = byPage.map(({ page, urls }) => ({ page, total: urls.length, urls: urls.filter(ok) }))
    .filter((g) => g.urls.length);
  const total = byPage.reduce((n, g) => n + g.urls.length, 0);
  const matching = shownGroups.reduce((n, g) => n + g.urls.length, 0);
  getElement('matchLine').textContent = matchLine(filterText(), matching, total);
  getElement('noLinks').hidden = shownGroups.length > 0;
  getElement('noLinks').textContent = total ? 'No link matches the filter.' : 'No links kept yet.';

  const pages = new Set(shownGroups.map((g) => g.page));
  for (const [page, group] of groups) {
    if (pages.has(page)) continue;
    group.el.remove();
    groups.delete(page);
  }
  let previous = null;
  for (const { page, total: all, urls } of shownGroups) {
    const group = groups.get(page) ?? makeGroup(page);
    group.urls = urls;
    group.title.textContent = groupTitle(page, urls.length, all);
    if (previous ? previous.nextSibling !== group.el : getElement('groups').firstChild !== group.el) {
      if (previous) previous.after(group.el);
      else getElement('groups').prepend(group.el);
    }
    previous = group.el;
    if (group.open) drawRows(group);
  }
  drawSelection();
}

function makeGroup(page) {
  const el = document.createElement('details');
  el.className = 'group';
  const summary = document.createElement('summary');
  const box = document.createElement('input');
  box.type = 'checkbox';
  box.title = "Select this page's links (those the filter shows)";
  const title = document.createElement('span');
  summary.append(box, title);
  const list = document.createElement('ol');
  list.className = 'links';
  const more = document.createElement('button');
  more.className = 'more';
  more.hidden = true;
  el.append(summary, list, more);
  // byFilter: opened by the filter (not by the user), so closed again when the filter is emptied
  const group = { el, box, title, list, more, urls: [], shown: ROWS_AT_ONCE, open: false, byFilter: false };

  // The box selects the group's matching links, drawn or not; clicking it doesn't open or close the group.
  box.onclick = (e) => e.stopPropagation();
  box.onchange = () => {
    for (const url of group.urls) {
      if (box.checked) selected.add(url);
      else selected.delete(url);
    }
    drawSelection();
  };
  list.onchange = (e) => {
    const url = e.target.dataset.url;
    if (!url) return;
    if (e.target.checked) selected.add(url);
    else selected.delete(url);
    drawSelection();
  };
  // Rows are drawn with their boxes already set, so opening a group or Show more touches only that group (Open every
  // page on 100 groups stays fast).
  el.ontoggle = () => {
    if (group.open === el.open) return;
    group.open = el.open;
    if (!el.open) group.byFilter = false;
    if (el.open) drawRows(group);
  };
  more.onclick = () => {
    group.shown += ROWS_AT_ONCE;
    drawRows(group);
  };
  groups.set(page, group);
  return group;
}

function drawRows(group) {
  const rows = group.urls.slice(0, group.shown);
  group.list.replaceChildren(...rows.map((url) => {
    // The whole row ticks its box; the address itself opens the link.
    const li = document.createElement('li');
    const label = document.createElement('label');
    const box = document.createElement('input');
    box.type = 'checkbox';
    box.dataset.url = url;
    box.checked = selected.has(url);
    li.classList.toggle('picked', box.checked);
    const a = document.createElement('a');
    a.href = url; // opens in a new tab and nothing else: no run, no receiver
    a.target = '_blank';
    a.rel = 'noopener noreferrer';
    a.textContent = url;
    label.append(box, a);
    li.append(label);
    return li;
  }));
  const left = group.urls.length - rows.length;
  group.more.hidden = left <= 0;
  group.more.textContent = left > ROWS_AT_ONCE
    ? `Show ${ROWS_AT_ONCE} more (${count(left)} not shown)`
    : `Show the last ${left}`;
}

// The boxes and buttons from the selection, without reading anything.
function drawSelection() {
  for (const group of groups.values()) {
    const state = groupState(group.urls, selected);
    group.box.checked = state === 'all';
    group.box.indeterminate = state === 'some';
    if (!group.open) continue;
    for (const box of group.list.querySelectorAll('input[type=checkbox]')) {
      box.checked = selected.has(box.dataset.url);
      box.closest('li').classList.toggle('picked', box.checked);
    }
  }
  const n = selected.size;
  getElement('selectedLine').textContent = n ? `${count(n)} selected` : 'None selected';
  getElement('selectedLine').className = n ? 'pill some' : 'pill';
  getElement('selectNone').hidden = n === 0;
  const toggle = selectButton(filterText(), matchingUrls(), selected);
  getElement('selectToggle').textContent = toggle.label;
  getElement('selectToggle').disabled = busy || toggle.disabled;
  getElement('deleteSelected').disabled = busy || n === 0;
  getElement('deleteSelected').textContent = n ? `Delete ${count(n)} selected` : 'Delete selected';
  getElement('startLinks').disabled = busy || n === 0;
  getElement('startLinks').textContent = n ? `Start ${count(n)} link${n === 1 ? '' : 's'}` : 'Start selected';
  getElement('clearHarvest').disabled = busy;
}

// Shows a harvest: its address goes in the page's own (so a reload or a bookmark keeps it), its groups start closed,
// nothing selected.
function show(id, { draw: andDraw = true } = {}) {
  chosen = id;
  groups = new Map();
  byPage = [];
  selected = new Set();
  getElement('groups').replaceChildren();
  const url = new URL(location.href);
  if (id) url.searchParams.set('harvest', id);
  else url.searchParams.delete('harvest');
  history.replaceState(null, '', url);
  if (andDraw) refresh();
}

// While a Delete or Clear is on its way, its buttons wait for the answer (a second click can't send it again).
let busy = false;
function setBusy(on) {
  busy = on;
  drawSelection();
}

function status(text, isError = false) {
  getElement('status').textContent = text;
  getElement('status').className = `status ${isError ? 'error' : ''}`;
}

// --- the controls ---

getElement('openAll').onclick = () => {
  for (const group of groups.values()) group.el.open = true;
};
getElement('closeAll').onclick = () => {
  for (const group of groups.values()) group.el.open = false;
};

let typing = null;
getElement('filter').oninput = () => {
  clearTimeout(typing);
  typing = setTimeout(() => {
    const filtering = Boolean(filterText().trim());
    if (!filtering) {
      // back to how the user had them: the groups the filter opened close again (before drawing, so the full
      // groups aren't drawn only to be hidden)
      for (const group of groups.values()) {
        if (!group.byFilter) continue;
        group.byFilter = false;
        group.open = false;
        group.el.open = false;
      }
    }
    drawGroups();
    if (filtering) {
      for (const group of groups.values()) { // show what matched
        if (group.el.open) continue;
        group.byFilter = true;
        group.el.open = true;
      }
    }
  }, 150);
};

// The select button: every link the filter shows (every link, with no filter), in every group, drawn or not; when
// they are all selected already, it unselects them. Links selected under another filter stay as they are.
getElement('selectToggle').onclick = () => {
  const urls = matchingUrls();
  const { unselect } = selectButton(filterText(), urls, selected);
  for (const url of urls) {
    if (unselect) selected.delete(url);
    else selected.add(url);
  }
  drawSelection();
};
getElement('selectNone').onclick = () => {
  selected.clear();
  drawSelection();
};

// Asks background.js, the only writer. A request no handler took comes back as an error, never as a success.
const ask = (request) => chrome.runtime.sendMessage(request).then(answerOf, (err) => ({ error: err.message }));

getElement('deleteSelected').onclick = async () => {
  const n = selected.size;
  if (busy || !n) return;
  const links = `${count(n)} selected link${n === 1 ? '' : 's'}`;
  if (!confirm(`Delete ${links} from this harvest? This can't be undone.`)) return;
  const id = chosen;
  setBusy(true);
  status(`Deleting ${links}…`);
  const answer = await ask({ type: 'deleteLinks', harvestId: id, urls: [...selected] });
  setBusy(false);
  if (answer.error) return status(answer.error, true); // the selection stays, to try again
  if (id !== chosen) return;
  selected.clear();
  drawSelection();
  status(`Deleted ${count(answer.deleted)} link${answer.deleted === 1 ? '' : 's'}.`);
  refresh();
};

// Start: a run over the selected links, in log order, under the run page's rules; the links stay in the harvest
// (and selected). The run page opens to follow it, with Pause and Stop.
getElement('startLinks').onclick = async () => {
  const n = selected.size;
  if (busy || !n || !harvest) return;
  setBusy(true);
  status(`Starting a run of ${count(n)} link${n === 1 ? '' : 's'}…`);
  const answer = await ask({ type: 'startLinkRun', harvestId: harvest.harvestId, urls: [...selected] });
  setBusy(false);
  if (answer.error) return status(answer.error, true);
  status(`Started a run of ${count(answer.count)} link${answer.count === 1 ? '' : 's'}: follow it on the run page, which just opened.`);
  chrome.tabs.create({ url: chrome.runtime.getURL('pages/run.html') });
};

getElement('clearHarvest').onclick = async () => {
  if (busy || !harvest) return;
  const { site, harvestId, counts } = harvest;
  if (!confirm(`Clear this whole harvest of ${site} (${count(counts.kept)} links)? This can't be undone.`)) return;
  setBusy(true);
  status(`Clearing the harvest of ${site}…`);
  const answer = await ask({ type: 'clearHarvest', harvestId });
  setBusy(false);
  if (answer.error) return status(answer.error, true);
  show(null); // the newest harvest left, if any
  status(`Cleared the harvest of ${site}.`);
};

// --- live ---

let soon = null;
chrome.storage.onChanged.addListener((changes, area) => {
  if (area !== 'local' || !changes[KEYS.run]) return;
  soon ??= setTimeout(() => {
    soon = null;
    refresh();
  }, 300);
});
let poll = null;
function live(on) {
  if (on && !poll) poll = setInterval(refresh, 2000);
  if (!on && poll) poll = clearInterval(poll) ?? null;
}
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refresh();
});

refresh();
