// SPDX-License-Identifier: GPL-3.0-or-later
//
// The popup only draws what background.js stored. It is destroyed whenever it closes, so it
// must not own any long-running work.

import { streamCount } from '../lib/detect.js';
import { fileNameOf } from '../lib/log.js';
import { NOT_REGISTERED } from '../lib/relay_client.js';

const listEl = document.getElementById('list');
const engineEl = document.getElementById('engine');
const recEl = document.getElementById('rec');
const onPageEl = document.getElementById('onPage');
const logSummaryEl = document.getElementById('logSummary');
const scanButton = document.getElementById('scan');
const scanResultEl = document.getElementById('scanResult');
const recaptureEl = document.getElementById('recapture');
let showRecapture = false; // the re-capture list is open (T19b); while this popup is open only
let logInfo = null; // the log's state, from background.js (T35): the engine holds the log now
let tabId = null;
// What each Download click came to, by URL, while this popup is open: redraws keep it.
const results = new Map();

function formatSize(bytes) {
  if (!bytes) return 'size unknown';
  const mb = bytes / (1024 * 1024);
  return mb >= 1 ? `${mb.toFixed(1)} MB` : `${Math.ceil(bytes / 1024)} KB`;
}

// textContent, never innerHTML: URLs come from websites and could contain HTML.
function createElement(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function engineText(status) {
  if (!status) return ['Connecting to HubDownload…', ''];
  switch (status.relay) {
    case 'connecting':
      return ['Connecting to HubDownload…', ''];
    case 'down':
      if (status.notInstalled) return [NOT_REGISTERED, 'bad'];
      return [`HubDownload relay stopped${status.error ? `: ${status.error}` : ''}. Trying again…`, 'bad'];
    case 'connected':
      if (!status.engine) return ['Connected; waiting for the engine…', ''];
      if (!status.engine.connected) return [`Engine not running${status.engine.message ? `: ${status.engine.message}` : ''}`, 'bad'];
      return [`Engine connected${status.engine.version ? ` (${status.engine.version})` : ''}`, 'good'];
  }
  return ['', ''];
}

const startRow = document.getElementById('startRow');
const startButton = document.getElementById('startApp');
let starting = false;

function renderEngine(status) {
  const [text, tone] = engineText(status);
  if (starting && !(status?.relay === 'connected' && status.engine?.connected)) return; // "Starting…" stays until it is up
  starting = false;
  engineEl.textContent = text;
  engineEl.className = `engine ${tone}`;
  // Start HubDownload: the relay is there, the engine isn't (T39). Not when the relay itself is missing: then
  // HubDownload isn't installed for Chrome, and the line says how to fix that.
  startRow.hidden = !(status?.relay === 'connected' && status.engine && !status.engine.connected);
  startButton.disabled = false;
}

startButton.addEventListener('click', async () => {
  startButton.disabled = true;
  starting = true;
  engineEl.textContent = 'Starting HubDownload…';
  engineEl.className = 'engine';
  const answer = await chrome.runtime.sendMessage({ type: 'start-app' }).catch(err => ({ ok: false, message: err.message }));
  if (answer?.ok) return; // the relay's status follows, and the line says Engine connected
  starting = false;
  startButton.disabled = false;
  engineEl.textContent = `Can't start HubDownload: ${answer?.message || 'no answer'}`;
  engineEl.className = 'engine bad';
});

function renderTab(tab) {
  listEl.replaceChildren();
  const streams = tab ? streamCount(tab) : 0;
  if (!tab || (tab.items.length === 0 && streams === 0)) {
    listEl.append(createElement('p', 'empty', 'Nothing detected yet. Play a video, then reopen this popup.'));
    return;
  }
  for (const item of tab.items) {
    const box = createElement('div', 'item');
    const name = createElement('div', 'name', fileNameOf(item.url));
    if (item.tag && item.tag !== 'v2') name.append(' ', createElement('span', 'tag', item.tag)); // 'v2': a log entry from v1
    const meta = item.kind === 'playlist'
      ? 'Stream: the highest quality, joined into one .mp4 (needs ffmpeg)'
      : `${item.contentType || 'no type'} · ${formatSize(item.size)}`;
    box.append(name, createElement('div', 'meta', meta));
    box.append(downloadRow(item.url));
    listEl.append(box);
  }
  if (streams > 0) {
    const text = `${streams} stream${streams > 1 ? 's' : ''} (blob:/MSE): not downloadable`;
    listEl.append(createElement('p', 'note', text));
  }
}

// downloadRow is the item's Download button and the line saying how it went.
function downloadRow(url) {
  const row = createElement('div', 'actions');
  const result = results.get(url);
  const button = createElement('button', '', result?.ok ? 'Added' : result?.busy ? 'Adding…' : 'Download');
  button.disabled = Boolean(result?.ok || result?.busy);
  button.addEventListener('click', () => startDownload(url));
  row.append(button);
  if (result?.message) row.append(createElement('span', `result ${result.ok ? 'good' : 'bad'}`, result.message));
  return row;
}

// The worker does the work and answers once the engine has the batch (or can't take it).
async function startDownload(url) {
  results.set(url, { busy: true });
  render();
  let answer;
  try {
    answer = await chrome.runtime.sendMessage({ type: 'download', tabId, url });
  } catch (err) {
    answer = { ok: false, message: err.message };
  }
  results.set(url, answer || { ok: false, message: 'no answer from HubDownload' });
  render();
}

// renderLog shows log mode's switch and what the log holds (T19, T35): the engine's count, what waits in Chrome
// for the engine, and what could not be logged. "N re-capture needed" opens the list of those entries, each with
// the page to visit again (T19b).
function renderLog(on, info) {
  recEl.checked = Boolean(on);
  logSummaryEl.replaceChildren();
  if (on) logSummaryEl.append(createElement('span', 'rec', 'REC '));
  if (!info) return;
  const parts = [info.count === null ? 'log: HubDownload not reachable' : `${info.count} logged`];
  if (info.waiting) parts.push(`${info.waiting} waiting for HubDownload`);
  if (info.dropped) parts.push(`${info.dropped} not logged`);
  logSummaryEl.append(parts.join(' · '));
  logSummaryEl.title = info.dropped ? "Not logged: more than 500 items waited for HubDownload, or HubDownload refused them (the service worker's console says why)." : '';
  const recapture = info.recapture.length;
  if (recapture) {
    const toggle = createElement('button', 'linkish', `${recapture} re-capture needed`);
    toggle.title = showRecapture ? 'Hide the list' : 'Show which ones';
    toggle.addEventListener('click', () => {
      showRecapture = !showRecapture;
      render();
    });
    logSummaryEl.append(' · ', toggle);
  }
  renderRecapture(recapture && showRecapture ? info.recapture : []);
}

// refreshLog asks background.js for the log's state (the engine's log comes through the relay), at most one
// question at a time: changes meanwhile ask once more at the end.
let asking = false;
let askAgain = false;
async function refreshLog() {
  if (asking) {
    askAgain = true;
    return;
  }
  asking = true;
  try {
    const answer = await chrome.runtime.sendMessage({ type: 'log-state' }).catch(() => null);
    if (answer?.ok) logInfo = answer;
  } finally {
    asking = false;
  }
  renderLog(logInfo?.on, logInfo);
  if (askAgain) {
    askAgain = false;
    refreshLog();
  }
}

function renderRecapture(rows) {
  recaptureEl.replaceChildren();
  recaptureEl.hidden = rows.length === 0;
  if (!rows.length) return;
  recaptureEl.append(createElement('p', 'hint',
    "These were captured with a login token, which Chrome forgot when it closed. Open each page again (and play the video if it doesn't start): the file is captured again with a fresh token, and leaves this list."));
  for (const row of rows) {
    const box = createElement('div', 'item');
    box.append(createElement('div', 'name', row.name), createElement('div', 'meta', row.where));
    const actions = createElement('div', 'actions');
    if (row.page) {
      const open = createElement('button', '', 'Open page');
      open.title = row.page;
      open.addEventListener('click', () => chrome.tabs.create({ url: row.page }));
      actions.append(open);
    } else {
      actions.append(createElement('span', 'meta', 'No page was captured with it: find it again by browsing.'));
    }
    box.append(actions);
    recaptureEl.append(box);
  }
}

function scanText(answer) {
  if (!answer?.ok) return [answer?.message || 'The scan failed.', 'bad'];
  const parts = [];
  if (answer.media) parts.push(`${answer.media} file${answer.media > 1 ? 's' : ''}`);
  if (answer.playlists) parts.push(`${answer.playlists} playlist${answer.playlists > 1 ? 's' : ''}`);
  if (answer.streams) parts.push(`${answer.streams} stream${answer.streams > 1 ? 's' : ''}`);
  return [parts.length ? `Scan found ${parts.join(', ')}.` : 'Scan found no media on this page.', parts.length ? 'good' : ''];
}

async function render() {
  const key = `tab:${tabId}`;
  const { [key]: tab, relay } = await chrome.storage.session.get([key, 'relay']);
  const { logOn, onPageButton } = await chrome.storage.local.get(['logOn', 'onPageButton']);
  onPageEl.checked = onPageButton !== false; // nothing stored yet means on
  renderEngine(relay);
  renderLog(logOn, logInfo);
  renderTab(tab);
}

recEl.addEventListener('change', () => {
  chrome.runtime.sendMessage({ type: 'log-mode', on: recEl.checked }).catch(() => render());
});

onPageEl.addEventListener('change', () => {
  chrome.storage.local.set({ onPageButton: onPageEl.checked }).catch(() => render());
});

scanButton.addEventListener('click', async () => {
  scanButton.disabled = true;
  scanResultEl.textContent = 'Scanning…';
  scanResultEl.className = 'result';
  let answer;
  try {
    answer = await chrome.runtime.sendMessage({ type: 'scan', tabId });
  } catch (err) {
    answer = { ok: false, message: err.message };
  }
  const [text, tone] = scanText(answer);
  scanResultEl.textContent = text;
  scanResultEl.className = `result ${tone}`;
  scanButton.disabled = false;
});

// Copy report (contract 16.8): the text goes to the clipboard and is shown, so it can be read before it is shared.
const reportButton = document.getElementById('copyReport');
const reportNoteEl = document.getElementById('reportNote');
const reportTextEl = document.getElementById('reportText');

async function copyReport() {
  const answer = await chrome.runtime.sendMessage({ type: 'problem-report', tabId }).catch(err => ({ ok: false, message: err.message }));
  if (!answer?.ok) {
    reportNoteEl.textContent = `No report: ${answer?.message || 'no answer from the extension'}`;
    return;
  }
  reportTextEl.value = answer.text;
  reportTextEl.hidden = false;
  try {
    await navigator.clipboard.writeText(answer.text);
    reportNoteEl.textContent = 'Copied. Read it before you share it: it names the sites this tab visited.';
  } catch {
    reportTextEl.select();
    reportNoteEl.textContent = "Chrome didn't let it be copied: press Ctrl+C. Read it before you share it.";
  }
}
reportButton.addEventListener('click', copyReport);

// background.js writes into storage; redraw whenever it changes. A tab's history isn't drawn.
chrome.storage.onChanged.addListener((changes, area) => {
  if (Object.keys(changes).every(key => key.startsWith('history:'))) return;
  if (area === 'session' || area === 'local') render();
  if (['logOn', 'logOutbox', 'log', 'logDropped', 'logAuth', 'relay'].some(k => k in changes)) refreshLog();
});

// Review log, All downloads and Settings open the HubDownload app's pages (T39): the engine shows its window, starting the app
// when it isn't running. The popup closes once the app has it; a failure says why where the engine's state is.
for (const link of document.querySelectorAll('.links button')) {
  link.addEventListener('click', async () => {
    link.disabled = true;
    const answer = await chrome.runtime.sendMessage({ type: 'ui-show', page: link.dataset.page })
      .catch(err => ({ ok: false, message: err.message }));
    link.disabled = false;
    if (answer?.ok) {
      window.close();
      return;
    }
    engineEl.textContent = `Can't open HubDownload: ${answer?.message || 'no answer'}`;
    engineEl.className = 'engine bad';
  });
}

chrome.runtime.sendMessage({ type: 'relay-retry' }).catch(() => {});
chrome.tabs.query({ active: true, currentWindow: true }).then(([tab]) => {
  tabId = tab.id;
  render();
  refreshLog();
});
