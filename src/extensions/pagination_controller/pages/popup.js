// SPDX-License-Identifier: GPL-3.0-or-later
// The popup: the active run's progress line with Pause / Resume / Stop (spec contract 4), then Detect on the
// current tab, the proposed template to fix and Save for the site (contract 1), and links to the run and log
// pages. It only renders; background.js does the scanning, the storing and the run.

import { progressLine, progressParts } from '../lib/log.js';
import { KEYS } from '../lib/store.js';
import { pickPages, shortSelection } from '../lib/template.js';
import { drawTerms } from './term_tips.js';

const SOURCES = {
  pager: 'Found in the page-number links.',
  'rel-next': "Found from the page's next link. Type the last page.",
  saved: 'Saved for this site.',
  none: 'Nothing found on this page. Type the pattern with {n} where the page number goes.',
};

const getElement = (id) => document.getElementById(id);
const readNumber = (id) => (getElement(id).value === '' ? null : Number(getElement(id).value));
let found = null; // what background.js proposed: { host, template, base, step, page1Url, from, to, source, … }

drawTerms();
const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
detect(false);

// --- the run going on ---

const { [KEYS.run]: stored } = await chrome.storage.local.get(KEYS.run);
drawRun(stored);
chrome.storage.onChanged.addListener((changes, area) => {
  if (area === 'local' && changes[KEYS.run]) drawRun(changes[KEYS.run].newValue);
});
for (const action of ['pause', 'resume', 'stop']) {
  getElement(action).onclick = () => chrome.runtime.sendMessage({ type: 'control', action });
}
getElement('runPage').onclick = () => chrome.tabs.create({ url: chrome.runtime.getURL('pages/run.html') });
getElement('logPage').onclick = () => chrome.tabs.create({ url: chrome.runtime.getURL('pages/log.html') });
getElement('linksPage').onclick = () => chrome.tabs.create({ url: chrome.runtime.getURL('pages/links.html') });

// Shown while a run is going or paused, and for the last run until another starts (just its line).
function drawRun(run) {
  getElement('runBox').hidden = !run;
  if (!run) return;
  getElement('runLine').textContent = `${run.site} · ${progressLine(run)}`;
  for (const [kind, share] of Object.entries(progressParts(run))) {
    getElement('runBar').querySelector(`.${kind}`).style.width = `${share}%`;
  }
  getElement('runButtons').hidden = run.state !== 'running' && run.state !== 'paused';
  getElement('pause').hidden = run.state !== 'running';
  getElement('resume').hidden = run.state !== 'paused';
  getElement('stop').hidden = run.state !== 'running' && run.state !== 'paused';
}

getElement('again').onclick = () => detect(true);
getElement('save').onclick = save;
for (const id of ['from', 'to']) getElement(id).oninput = drawPicked;
// The run page starts from what this popup shows now, saved or not.
getElement('run').onclick = () => {
  const params = new URLSearchParams({
    template: getElement('template').value.trim(), page1Url: getElement('page1Url').value.trim(), from: getElement('from').value, to: getElement('to').value,
    base: found?.base ?? 1, step: found?.step ?? 1, host: found?.host ?? '', selection: found?.selection ?? '', skip: found?.skip ?? '',
  });
  chrome.tabs.create({ url: chrome.runtime.getURL(`pages/run.html?${params}`) });
};

async function detect(again) {
  show('Detecting…');
  const answer = await chrome.runtime.sendMessage({ type: 'detect', tabId: tab.id, again });
  if (answer?.error) {
    getElement('site').textContent = tab.url;
    getElement('form').hidden = true;
    return show(answer.error, 'error');
  }
  found = answer;
  getElement('site').textContent = `Site: ${answer.host}`;
  getElement('source').textContent = SOURCES[answer.source] + (answer.saved ? ' Save replaces the saved pattern.' : '');
  getElement('template').value = answer.template;
  getElement('page1Url').value = answer.page1Url ?? '';
  getElement('from').value = answer.from ?? 1;
  getElement('to').value = answer.to ?? '';
  // Offset-style sites ({n} = 0, 20, 40, …) keep their base and step; they are shown, not edited, here.
  getElement('offset').hidden = answer.step === 1 && answer.base === 1;
  getElement('offset').textContent = `{n} = ${answer.base} + (page − 1) × ${answer.step}`;
  getElement('form').hidden = false;
  drawPicked();
  show('');
}

// How many pages that is, with the Only and Skip saved for the site (they are edited on the run page).
function drawPicked() {
  const picked = pickPages({ from: readNumber('from'), to: readNumber('to'), only: found.selection, skip: found.skip });
  let line = '';
  if (picked.pages?.length === picked.total) line = `${picked.total.toLocaleString('en')} page${picked.total === 1 ? '' : 's'}`;
  else if (picked.pages) line = `${picked.pages.length.toLocaleString('en')} chosen: ${shortSelection(picked.pages, 3)}`;
  getElement('picked').textContent = line;
}

async function save() {
  const entry = {
    template: getElement('template').value.trim(), base: found.base, step: found.step, page1Url: getElement('page1Url').value.trim(),
    from: readNumber('from'), to: readNumber('to'), selection: found.selection ?? '', skip: found.skip ?? '',
  };
  const answer = await chrome.runtime.sendMessage({ type: 'saveSite', host: found.host, entry });
  if (answer?.error) return show(answer.error, 'error');
  found = { ...found, ...entry, source: 'saved', saved: false };
  getElement('source').textContent = SOURCES.saved;
  show(`Saved: pages ${entry.from}–${entry.to} of ${found.host}.`, 'ok');
}

function show(text, kind = '') {
  getElement('status').textContent = text;
  getElement('status').className = `status ${kind}`;
}
