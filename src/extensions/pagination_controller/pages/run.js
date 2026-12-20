// SPDX-License-Identifier: GPL-3.0-or-later
// The run page (spec contract 2). Three modes share it: Pages opens a site's listing pages, Scan links collects the
// links on them (docs/spec/subpage_scan.md), URL list opens pasted addresses (docs/spec/url_list.md). The pages come
// from a URL pattern and a range, narrowed by typing in Only and Skip: one line says what that comes to, so a range
// of 10,000 pages costs the page no more than one of ten. The rules, the connection and Start / Pause / Resume /
// Stop are the same for all three. Below, the run's pages as background.js stores them. It only renders and asks;
// background.js runs everything.

import { DEFAULT_SETTINGS, RANGES } from '../lib/queue.js';
import { progressLine, pageAddress, stateKind, progressParts } from '../lib/log.js';
import { KEYS } from '../lib/store.js';
import { pickPages, shortSelection, checkTemplate, pageUrl } from '../lib/template.js';
import { parseUrlList, listLine, skippedLines, tooManyMessage } from '../lib/url_list.js';
import { count, answerOf } from '../lib/link_view.js';
import { TERMS } from '../lib/terms.js';
import { drawTerms } from './term_tips.js';

const SHOWN_PAGES = 200; // rows in the run table; a long run shows the first ones and the open ones
const NUMBERS = Object.keys(RANGES);
const MODE_LINES = {
  pages: "Opens a site's listing pages one by one and hands each to HubDownload.",
  scan: 'Collects the links on each listing page into the Links page. HubDownload gets nothing.',
  list: 'Opens your own addresses in order and hands each to HubDownload.',
};
const RUN_TITLES = { pages: 'Pages', scan: 'Link scan', links: 'Scanned links', list: 'URL list' };
const getElement = (id) => document.getElementById(id);
const getMode = () => document.querySelector('input[name="mode"]:checked').value;
const readNumber = (id) => (getElement(id).value === '' ? null : Number(getElement(id).value));
const readText = (id) => getElement(id).value.trim();
const countPages = (n) => `${count(n)} page${n === 1 ? '' : 's'}`;
const countLinks = (n) => `${count(n)} link${n === 1 ? '' : 's'}`;

drawTerms();

const stored = await chrome.storage.local.get([KEYS.run, KEYS.sites, KEYS.settings, KEYS.connection]);
const settings = { ...DEFAULT_SETTINGS, ...stored[KEYS.settings] };
let site = { base: 1, step: 1 }; // what the fields don't show: an offset site's base and step
let listCount = 0;               // addresses in the URL list now
let runActive = false;
let busy = false;                // a Start is on its way

// --- start from: what the popup showed (its "Open Run page" button), else the last run ---

const params = new URLSearchParams(location.search);
const lastRun = stored[KEYS.run];
const whole = (name, fallback) => (params.get(name) && Number.isInteger(Number(params.get(name))) ? Number(params.get(name)) : fallback);
if (params.has('template')) {
  const saved = stored[KEYS.sites]?.[params.get('host')];
  fill({
    template: params.get('template'), page1Url: params.get('page1Url') ?? '', base: whole('base', 1), step: whole('step', 1),
    from: whole('from', 1), to: whole('to', null),
    selection: params.get('selection') ?? saved?.selection, skip: params.get('skip') ?? saved?.skip,
  });
} else if (lastRun?.template || stored[KEYS.sites]?.[lastRun?.site]) { // a link run has no template: its site's
  const saved = stored[KEYS.sites]?.[lastRun.site];
  fill(saved ?? { ...lastRun.template, from: lastRun.pages[0]?.number, to: lastRun.pages.at(-1)?.number });
} else {
  fill({});
}
for (const name of NUMBERS) {
  getElement(name).value = settings[name];
  [getElement(name).min, getElement(name).max] = RANGES[name];
  getElement(name).oninput = () => getElement(name).classList.toggle('bad', !isAllowed(name));
}
getElement('useReceiver').checked = settings.useReceiver;
getElement('useReceiver').onchange = drawMode;
getElement('receiverId').value = stored[KEYS.connection]?.receiverId ?? '';
if (!getElement('receiverId').value) note('connection', 'No ID yet: pages open and close, but HubDownload is not told.');
if (settings.scanMode === 'fetch') getElement('scanFetch').checked = true;

// --- the modes ---

for (const input of document.querySelectorAll('input[name="mode"]')) {
  input.onchange = () => {
    show('');
    drawMode();
  };
}

// Shows the fields the mode uses, and only the rules it uses: a scan tells HubDownload nothing.
function drawMode() {
  const mode = getMode();
  getElement('modeLine').textContent = MODE_LINES[mode];
  getElement('pagesPanel').hidden = mode === 'list';
  getElement('listPanel').hidden = mode !== 'list';
  getElement('scanModes').hidden = mode !== 'scan';
  getElement('hubRules').hidden = getElement('connectionCard').hidden = mode === 'scan';
  getElement('checks').hidden = !getElement('useReceiver').checked;
  drawPicked();
}

// --- the pages ---

// Puts a template, its range, and its Only and Skip in the fields.
function fill(entry) {
  site = { base: entry.base ?? 1, step: entry.step ?? 1 };
  getElement('template').value = entry.template ?? '';
  getElement('page1Url').value = entry.page1Url ?? '';
  getElement('from').value = entry.from ?? 1;
  getElement('to').value = entry.to ?? '';
  getElement('selection').value = entry.selection ?? '';
  getElement('skip').value = entry.skip ?? '';
  getElement('offset').hidden = site.step === 1 && site.base === 1;
  getElement('offset').textContent = `This site counts items, not pages: {n} = ${site.base} + (page − 1) × ${site.step}`;
}

function readEntry() {
  return { template: readText('template'), base: site.base, step: site.step, page1Url: readText('page1Url') };
}

function readPicked() {
  return pickPages({ from: readNumber('from'), to: readNumber('to'), only: readText('selection'), skip: readText('skip') });
}

for (const id of ['from', 'to', 'selection', 'skip', 'page1Url']) getElement(id).oninput = drawPicked;
getElement('template').oninput = () => {
  if (!checkTemplate(readText('template'))) drawTemplateError(); // fixed: the error goes at once
  drawPicked();
};
getElement('template').onchange = () => drawTemplateError(readText('template') ? checkTemplate(readText('template')) : '');

function drawTemplateError(error = '') {
  getElement('template').classList.toggle('bad', Boolean(error));
  getElement('templateError').hidden = !error;
  getElement('templateError').textContent = error;
}

// What the fields come to: how many pages, which, and the first and last address. Never a row per page.
function drawPicked() {
  const picked = readPicked();
  const noLastPage = readNumber('to') === null && picked.field === 'range'; // not typed yet, so not a mistake
  const isRangeBad = picked.field === 'range' && !noLastPage;
  getElement('from').classList.toggle('bad', isRangeBad);
  getElement('to').classList.toggle('bad', isRangeBad);
  getElement('selection').classList.toggle('bad', picked.field === 'only');
  getElement('skip').classList.toggle('bad', picked.field === 'skip');

  const line = getElement('pickedCount');
  line.className = picked.error ? 'error' : '';
  if (noLastPage) {
    line.className = 'hint';
    line.textContent = 'Type the last page, or let Detect find it.';
  } else if (picked.error) {
    line.textContent = ({ only: 'Only: ', skip: 'Skip: ' }[picked.field] ?? '') + picked.error;
  } else {
    const verb = getMode() === 'scan' ? 'be scanned' : 'open';
    line.textContent = `${count(picked.pages.length)} of ${countPages(picked.total)} will ${verb}`;
  }
  getElement('pickedPages').textContent = picked.error ? '' : `Pages ${shortSelection(picked.pages)}`;

  const hasUrls = !picked.error && !checkTemplate(readText('template'));
  getElement('pickedUrls').hidden = !hasUrls;
  if (hasUrls) {
    for (const [id, page] of [['firstUrl', picked.pages[0]], ['lastUrl', picked.pages.at(-1)]]) {
      getElement(id).textContent = getElement(id).title = pageUrl(readEntry(), page);
    }
  }
  drawStart();
}

// --- Detect from an address ---

getElement('address').onkeydown = (e) => {
  if (e.key === 'Enter') getElement('detectAddress').click();
};
getElement('detectAddress').onclick = async () => {
  let origin;
  let pattern;
  try {
    const url = new URL(readText('address'));
    origin = url.origin;
    pattern = `${url.protocol}//${url.hostname}/*`; // no port: a pattern without one covers every port
  } catch {
    return note('detected', 'Type a full address, like https://example.com/.', true);
  }
  // Chrome only grants a permission inside the click itself, so this is the first thing that waits.
  const granted = await chrome.permissions.request({ origins: [pattern] }).catch(() => false);
  if (!granted) return note('detected', `Chrome didn't grant access to ${origin}: Detect can't read its pages.`, true);
  note('detected', 'Opening the page in a background tab…');
  getElement('detectAddress').disabled = true;
  const found = await ask({ type: 'detectAddress', url: readText('address') });
  getElement('detectAddress').disabled = false;
  if (found.error) return note('detected', found.error, true);
  const words = {
    pager: 'Found in the page-number links.', 'rel-next': "Found from the page's next link: type the last page.",
    none: 'Nothing found: type the pattern with {n} where the page number goes.',
  }[found.source];
  note('detected', `${found.host}: ${words}${found.saved ? ' (A saved pattern exists; Start saves this one over it.)' : ''}`);
  fill(found);
  drawTemplateError();
  drawPicked();
};

// --- connection ---

async function saveConnection() {
  const answer = await ask({ type: 'setConnection', receiverId: readText('receiverId') });
  note('connection', answer.error ?? 'Saved.', Boolean(answer.error));
  return !answer.error;
}
getElement('saveConnection').onclick = saveConnection;
getElement('testConnection').onclick = async () => {
  if (!(await saveConnection())) return;
  note('connection', 'Saying hello…');
  const { error, receiver, receiverNote } = await ask({ type: 'testConnection' });
  if (!receiver) return note('connection', `Not connected: ${error ?? receiverNote}.`, true);
  note('connection', `Connected: ${receiver.name} ${receiver.version}, protocol version ${receiver.v}.`);
  getElement('connection').classList.add('ok');
};

// --- start and the controls ---

// The Start button and the line beside it, for the mode and what its fields hold. A run going on has its own line.
function drawStart() {
  const isList = getMode() === 'list';
  const n = isList ? listCount : readPicked().pages?.length ?? 0;
  const what = isList ? countLinks(n) : countPages(n);
  const verb = getMode() === 'scan' ? 'Scan' : 'Start';
  getElement('startLabel').textContent = n ? `${verb} ${what}` : verb;
  getElement('start').disabled = runActive || busy;
  if (runActive) return;
  const isReady = n > 0 && (isList || !checkTemplate(readText('template')));
  const missing = isList ? 'Paste addresses to begin' : 'Set the URL pattern and the pages to begin';
  getElement('ready').textContent = isReady ? `Ready: ${what}` : missing;
}

getElement('start').onclick = async () => {
  for (const name of NUMBERS) getElement(name).classList.remove('bad');
  show('');
  const request = getMode() === 'list' ? readListRequest() : readPagesRequest();
  if (!request) return;
  if (request.type === 'startScan') {
    // Reading a page's links needs the site's permission. Chrome grants it only inside the click, so it comes first.
    const url = new URL(request.entry.template.replace('{n}', '1'));
    const pattern = `${url.protocol}//${url.hostname}/*`;
    const granted = await chrome.permissions.request({ origins: [pattern] }).catch(() => false);
    if (!granted) return show(`Chrome didn't grant access to ${pattern}: a scan can't read its pages.`, 'error');
  }
  busy = true;
  drawStart();
  const answer = await ask(request);
  busy = false;
  drawStart();
  if (answer.error) return showStartError(answer.error);
  if (request.type === 'startListRun') finishListStart(answer);
  // A scan's links go to the links page: open it on the new harvest (spec contract 1).
  if (answer.harvestId) chrome.tabs.create({ url: chrome.runtime.getURL(`pages/links.html?harvest=${answer.harvestId}`) });
};

// The request of the Pages and Scan links modes, or null after pointing at the field that stops it.
function readPagesRequest() {
  const problem = checkTemplate(readText('template'));
  drawTemplateError(problem);
  if (problem) return stopAt('template', problem);
  const picked = readPicked();
  if (picked.error) {
    if (readNumber('to') === null) return stopAt('to', 'Type the last page in To.');
    return stopAt({ range: 'from', only: 'selection', skip: 'skip' }[picked.field], getElement('pickedCount').textContent);
  }
  const start = getMode() === 'scan'
    ? { type: 'startScan', mode: document.querySelector('input[name="scanMode"]:checked').value }
    : { type: 'startRun' };
  return {
    ...start, entry: readEntry(), from: readNumber('from'), to: readNumber('to'),
    selection: readText('selection'), skip: readText('skip'), settings: readSettings(),
  };
}

function readListRequest() {
  drawUrlList(); // a paste just before the click is counted
  if (listCount === 0) {
    const isTooLong = getElement('listLine').classList.contains('error');
    return stopAt('urlList', isTooLong ? getElement('listLine').textContent : 'Paste at least one web address, one per line.');
  }
  return { type: 'startListRun', text: getElement('urlList').value, settings: readSettings() };
}

function stopAt(id, message) {
  getElement(id).classList.add('bad');
  getElement(id).focus();
  show(message, 'error');
  return null;
}

function isAllowed(name) {
  const [min, max] = RANGES[name];
  const value = readNumber(name);
  return Number.isInteger(value) && value >= min && value <= max;
}

// The rules as the page shows them now. One the mode hides can't stop a start: a wrong value there gives way to the
// saved one.
function readSettings() {
  const isHidden = (name) => getElement(name).closest('[hidden]') !== null;
  const value = (name) => (isHidden(name) && !isAllowed(name) ? settings[name] : readNumber(name));
  return {
    ...settings, ...Object.fromEntries(NUMBERS.map((name) => [name, value(name)])),
    useReceiver: getElement('useReceiver').checked,
  };
}

// Shows why a start was refused; when it is about a rule, points at it, in the words this page uses.
function showStartError(error) {
  const name = Object.keys(DEFAULT_SETTINGS).find((key) => error.startsWith(key));
  if (!name) return show(error, 'error');
  if (getElement('checks').contains(getElement(name))) getElement('checks').open = true;
  stopAt(name, error.replace(name, TERMS[name].label));
}

for (const action of ['pause', 'resume', 'stop']) {
  getElement(action).onclick = async () => {
    const answer = await ask({ type: 'control', action });
    show(answer.error ?? '', answer.error ? 'error' : '');
  };
}

// --- the URL list ---

// The box's text is kept in this page's own storage until a run starts from it, so a reload doesn't lose a paste.
const DRAFT = 'urlListDraft';
try {
  getElement('urlList').value = localStorage.getItem(DRAFT) ?? '';
} catch { /* no storage: the box starts empty */ }
let listTyping = null;
getElement('urlList').oninput = () => {
  show(''); // the last Start's line is about another list
  getElement('urlList').classList.remove('bad');
  try {
    localStorage.setItem(DRAFT, getElement('urlList').value);
  } catch { /* not kept: fine */ }
  clearTimeout(listTyping);
  listTyping = setTimeout(drawUrlList, 150);
};

function drawUrlList() {
  clearTimeout(listTyping);
  const list = parseUrlList(getElement('urlList').value);
  listCount = list.tooMany ? 0 : list.urls.length;
  note('listLine', list.tooMany ? tooManyMessage(list.urls.length) : listLine(list), list.tooMany);
  getElement('listBadge').hidden = listCount === 0;
  getElement('listBadge').textContent = count(listCount);
  getElement('listSkipped').replaceChildren(...skippedLines(list.skipped).map((line) => {
    const li = document.createElement('li');
    li.textContent = line;
    return li;
  }));
  drawStart();
}

function finishListStart(answer) {
  getElement('urlList').value = '';
  try {
    localStorage.removeItem(DRAFT);
  } catch { /* nothing kept */ }
  drawUrlList();
  const skipped = answer.skipped ? ` (${count(answer.skipped)} line${answer.skipped === 1 ? '' : 's'} skipped)` : '';
  show(`Started ${countLinks(answer.count)}${skipped}.`);
  getElement('runBox').scrollIntoView({ behavior: 'smooth', block: 'center' });
}

// --- the run ---

function render(run) {
  runActive = run?.state === 'running' || run?.state === 'paused';
  getElement('runBox').hidden = !run;
  getElement('start').hidden = runActive;
  getElement('pause').hidden = run?.state !== 'running';
  getElement('resume').hidden = run?.state !== 'paused';
  getElement('stop').hidden = !runActive;
  getElement('barProgress').hidden = !runActive;
  drawStart();
  if (!run) return;
  if (runActive) {
    getElement('ready').textContent = progressLine(run);
    for (const [kind, share] of Object.entries(progressParts(run))) {
      getElement('barProgress').querySelector(`.${kind}`).style.width = `${share}%`;
    }
  }
  // a mixed-site list's site already says "list · 3 sites"
  getElement('runTitle').textContent = `${RUN_TITLES[run.kind] ?? RUN_TITLES.pages} · ${run.site.replace(/^list · /, '')}`;
  getElement('runId').textContent = run.runId;
  getElement('progress').textContent = runActive ? '' : progressLine(run); // an active run's is in the bar above
  const receiver = run.kind === 'scan'
    ? `${TERMS[run.scanMode === 'fetch' ? 'scanFetch' : 'scanTab'].label} · link log ${run.harvestId}`
    : run.receiver ? `Receiver: ${run.receiver.name} ${run.receiver.version}` : `No receiver: ${run.receiverNote}`;
  const from = run.kind === 'links' ? `links from ${run.harvestId}` : '';
  getElement('notes').textContent = [run.note, receiver, from].filter(Boolean).join(' · ');
  const rows = run.pages.filter((p, i) => i < SHOWN_PAGES || stateKind(p.state) === 'busy');
  getElement('pages').replaceChildren(...rows.map(makeRow));
  getElement('more').textContent = run.pages.length > rows.length ? `${countPages(run.pages.length - rows.length)} more not shown` : '';
}

function makeRow(page) {
  const tr = document.createElement('tr');
  const state = document.createElement('span');
  state.className = `state ${stateKind(page.state)}`;
  state.textContent = page.state;
  const cells = [page.number, pageAddress(page), state, [page.outcome, page.message].filter(Boolean).join(': ')];
  tr.replaceChildren(...cells.map((content, i) => {
    const td = document.createElement('td');
    td.append(content ?? '');
    td.className = ['num', 'url'][i] ?? '';
    return td;
  }));
  return tr;
}

// Asks background.js. A request it didn't take comes back as an error, never as a success.
function ask(request) {
  return chrome.runtime.sendMessage(request).then(answerOf, (err) => ({ error: err.message }));
}

function show(message, kind = '') {
  getElement('status').textContent = message;
  getElement('status').className = `status ${kind}`;
}

function note(id, message, isError = false) {
  getElement(id).textContent = message;
  getElement(id).classList.remove('ok');
  getElement(id).classList.toggle('error', isError);
}

drawMode();
drawUrlList();
render(lastRun);
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === 'local' && changes[KEYS.run]) render(changes[KEYS.run].newValue);
});
