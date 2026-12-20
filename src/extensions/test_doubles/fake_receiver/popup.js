// SPDX-License-Identifier: GPL-3.0-or-later
// The fake receiver's popup: pick the mode, set the allowed controller and timings, read the message log.
// Everything is in chrome.storage.local; background.js reads it on every message.

const ABOUT = {
  ok: 'Accepts go, sends done after "done after" seconds.',
  slow: 'Accepts go, sends progress every "progress every" seconds, done after "done after" seconds.',
  silent: 'Answers nothing, not even hello: the controller runs without a receiver.',
  'accept-then-silent': 'Accepts go, then never answers status and never sends done: the page times out.',
  'decline-busy': 'Declines go with busy.',
  'not-ready': 'Declines go with not_ready.',
  forget: 'Accepts go, then answers status with unknown: the page is lost.',
  'late-done': 'Accepts go, sends done only after "late done after" seconds, after the controller gave up.',
};
const DEFAULTS = { mode: 'ok', allowed: [], doneAfterS: 2, progressEveryS: 5, lateDoneS: 60 };

const getElement = (id) => document.getElementById(id);
const time = (ms) => new Date(ms).toLocaleTimeString('en-GB', { hour12: false });

getElement('self').textContent = chrome.runtime.id;

const { settings: saved } = await chrome.storage.local.get('settings');
const settings = { ...DEFAULTS, ...saved };
const save = (change) => {
  Object.assign(settings, change);
  return chrome.storage.local.set({ settings });
};

for (const input of document.querySelectorAll('input[name=mode]')) {
  input.checked = input.value === settings.mode;
  input.onchange = () => {
    save({ mode: input.value });
    getElement('about').textContent = ABOUT[input.value];
  };
}
getElement('about').textContent = ABOUT[settings.mode];

getElement('allowed').value = settings.allowed.join(' ');
getElement('allowed').onchange = () => save({ allowed: getElement('allowed').value.split(/[\s,]+/).filter((id) => /^[a-p]{32}$/.test(id)) });

for (const name of ['doneAfterS', 'progressEveryS', 'lateDoneS']) {
  getElement(name).value = settings[name];
  getElement(name).onchange = () => {
    const value = Number(getElement(name).value);
    if (Number.isInteger(value) && value >= 0) save({ [name]: value });
  };
}

function line(e) {
  const reply = typeof e.reply === 'string' ? e.reply : JSON.stringify(e.reply);
  return e.dir === 'in'
    ? `${time(e.at)} ← ${e.type}${e.pageId ? ` ${e.pageId}` : ''}${e.site ? ` (${e.site})` : ''} from ${e.from.slice(0, 6)}…, answered ${reply}`
    : `${time(e.at)} → ${e.type} ${e.pageId} to ${e.to.slice(0, 6)}…, got ${reply}`;
}

async function showLog() {
  const { log = [] } = await chrome.storage.local.get('log');
  getElement('log').replaceChildren(...log.slice().reverse().map((e) => {
    const li = document.createElement('li');
    li.textContent = line(e);
    return li;
  }));
}
showLog();
chrome.storage.onChanged.addListener((changes) => {
  if (changes.log) showLog();
});

getElement('clear').onclick = () => chrome.storage.local.set({ log: [] });
