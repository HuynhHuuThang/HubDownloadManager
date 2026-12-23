// SPDX-License-Identifier: GPL-3.0-or-later
//
// The Settings page: the engine's download defaults (spec contract 3) and the Pagination Controller's settings and
// activity (spec contract 15.5). Until this page, they were the Chrome extension's Settings page; the window can't
// open Chrome's pages, and the extension can't be the only way to change the engine, so they moved here.
//
// Every call goes through the Go side (App.LoadSettings, SaveSettings, SavePages, PagesActivity): the engine refuses
// requests with an Origin, and the page never sees the token. The engine checks every value; its refusals come back
// field by field and show next to their box.

import { Call, Clipboard } from "/wails/runtime.js";
import { FIELDS, formFromSettings, changesFrom, fieldErrors, ffmpegText } from "./settings_form.js";
import * as pagesForm from "./pages_form.js";
import { chromeLinkText } from "./chrome_link.js";

const ACTIVITY_EVERY_MS = 2000;
const getElement = (id) => document.getElementById(id);
const call = (name, ...args) => Call.ByName(`main.App.${name}`, ...args);
const errorText = (err) => String((err && err.message) || err);

const messageEl = getElement("message");

function createElement(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function say(text, bad = true) {
  messageEl.hidden = !text;
  messageEl.textContent = text || "";
  messageEl.className = `message${bad ? " bad" : " good"}`;
}

// --- Download defaults ---

const defaults = {
  fields: getElement("fields"), form: getElement("form"), save: getElement("save"), undo: getElement("undo"), saved: getElement("saved"),
  current: null, // the engine's settings the form was filled from
  inputs: new Map(), // field name → input or select
  errors: new Map(), // field name → its message line
};
const ffmpegEl = createElement("div", "hint");
ffmpegEl.id = "ffmpeg-found";
ffmpegEl.hidden = true;

function build() {
  for (const f of FIELDS) {
    const row = createElement("div", "row");
    const id = `f-${f.name.replace(".", "-")}`;
    const label = createElement("label", "", f.label);
    label.htmlFor = id;
    let input;
    if (f.kind === "choice") {
      input = createElement("select");
      for (const [value, text] of f.choices) input.append(new Option(text, value));
    } else {
      input = createElement("input");
      input.type = f.kind === "bool" ? "checkbox" : "text";
      if (f.kind === "int") input.inputMode = "numeric";
      if (f.kind === "mbps") input.inputMode = "decimal";
    }
    input.id = id;
    input.name = f.name;
    input.disabled = true; // until the engine's settings are in
    input.addEventListener("input", changed);
    input.addEventListener("change", changed);
    const box = createElement("div");
    box.append(input);
    if (f.hint) box.append(createElement("div", "hint", f.hint));
    if (f.name === "ffmpegPath") box.append(ffmpegEl);
    const error = createElement("div", "field-error");
    error.hidden = true;
    box.append(error);
    row.append(label, box);
    defaults.fields.append(row);
    defaults.inputs.set(f.name, input);
    defaults.errors.set(f.name, error);
  }
}

function fill(settings) {
  defaults.current = settings;
  const values = formFromSettings(settings);
  for (const [name, input] of defaults.inputs) {
    input.disabled = false;
    if (input.type === "checkbox") input.checked = values[name];
    else input.value = values[name];
  }
  showErrors({});
  changed();
}

function values() {
  const out = {};
  for (const [name, input] of defaults.inputs) out[name] = input.type === "checkbox" ? input.checked : input.value;
  return out;
}

// changed turns Save and Undo on when there is something to save.
function changed() {
  if (!defaults.current) return;
  const { changes, errors } = changesFrom(values(), defaults.current);
  const dirty = Boolean(errors) || Object.keys(changes).length > 0;
  defaults.save.disabled = !dirty;
  defaults.undo.disabled = !dirty;
  if (dirty) defaults.saved.textContent = "";
}

function showErrors(errors) {
  for (const [name, line] of defaults.errors) {
    line.hidden = !errors[name];
    line.textContent = errors[name] || "";
    defaults.inputs.get(name).classList.toggle("invalid", Boolean(errors[name]));
  }
  if (errors[""]) say(errors[""]);
}

// showFFmpeg says whether the engine finds ffmpeg, under the ffmpeg box.
function showFFmpeg(ffmpeg) {
  const { ok, text } = ffmpegText(ffmpeg);
  ffmpegEl.textContent = text;
  ffmpegEl.className = ok ? "hint good" : "hint field-error";
  ffmpegEl.hidden = !text;
}

defaults.form.addEventListener("submit", async (event) => {
  event.preventDefault();
  say("");
  const { changes, errors } = changesFrom(values(), defaults.current);
  if (errors) {
    showErrors(errors);
    defaults.saved.textContent = "Not saved: fix the boxes marked in red.";
    return;
  }
  defaults.save.disabled = true;
  let answer;
  try {
    answer = await call("SaveSettings", changes);
  } catch (err) {
    say(`Not saved: ${errorText(err)}`);
    defaults.save.disabled = false;
    return;
  }
  if (!answer?.ok) {
    showErrors(fieldErrors(answer?.details));
    if (!answer?.details?.length) say(`Not saved: ${answer?.message || "no answer from the engine"}`);
    else defaults.saved.textContent = "Not saved: the engine refused the boxes marked in red.";
    defaults.save.disabled = false;
    return;
  }
  fill(answer.settings);
  showFFmpeg(answer.ffmpeg);
  defaults.saved.textContent = "Saved. New batches start from these; the speed limit applies at once.";
});

defaults.undo.addEventListener("click", () => {
  if (defaults.current) fill(defaults.current);
  defaults.saved.textContent = "";
  say("");
});

// --- The Pagination Controller ---

const pages = {
  form: getElement("pages-form"), allowed: getElement("allowed"), wait: getElement("wait"), save: getElement("pages-save"),
  undo: getElement("pages-undo"), saved: getElement("pages-saved"), ownIds: getElement("own-ids"),
  allowedError: getElement("allowed-error"), waitError: getElement("wait-error"),
  activity: getElement("activity"), empty: getElement("activity-empty"), clear: getElement("activity-clear"),
  current: null, // {allowed, settleS} as the engine has them
};

function pagesFill(settings) {
  pages.current = { allowed: [...(settings?.allowed ?? [])], settleS: settings?.settleS };
  const form = pagesForm.formFromSettings(settings);
  pages.allowed.value = form.allowed;
  pages.wait.value = form.wait;
  pages.allowed.disabled = pages.wait.disabled = false;
  pagesErrors({});
  pagesChanged();
}

function pagesErrors(errors) {
  for (const [name, line, input] of [["allowed", pages.allowedError, pages.allowed], ["wait", pages.waitError, pages.wait]]) {
    line.hidden = !errors[name];
    line.textContent = errors[name] || "";
    input.classList.toggle("invalid", Boolean(errors[name]));
  }
}

// pagesChanged turns Save and Undo on when the boxes say something else than what is saved.
function pagesChanged() {
  if (!pages.current) return;
  const read = pagesForm.readForm({ allowed: pages.allowed.value, wait: pages.wait.value });
  const dirty = !read.ok || JSON.stringify(read.settings) !== JSON.stringify(pages.current);
  pages.save.disabled = !dirty;
  pages.undo.disabled = !dirty;
  if (dirty) pages.saved.textContent = "";
}

// showOwnIds lists the extension IDs the relay is installed for, each with a Copy button.
function showOwnIds(ids) {
  pages.ownIds.replaceChildren();
  if (!ids?.length) {
    pages.ownIds.append(createElement("div", "field-error", "HubDownload isn't registered with Chrome: see Chrome above."));
    return;
  }
  for (const id of ids) {
    const line = createElement("div", "own-id");
    const copy = createElement("button", "small", "Copy");
    copy.type = "button";
    copy.addEventListener("click", async () => {
      try {
        await Clipboard.SetText(id);
        copy.textContent = "Copied";
      } catch {
        copy.textContent = "Select it and copy";
      }
      setTimeout(() => { copy.textContent = "Copy"; }, 1500);
    });
    line.append(createElement("code", "", id), copy);
    pages.ownIds.append(line);
  }
}

pages.form.addEventListener("submit", async (event) => {
  event.preventDefault();
  const read = pagesForm.readForm({ allowed: pages.allowed.value, wait: pages.wait.value });
  if (!read.ok) {
    pagesErrors(read.errors);
    pages.saved.textContent = "Not saved: fix the boxes marked in red.";
    return;
  }
  pages.save.disabled = true;
  let answer;
  try {
    answer = await call("SavePages", read.settings);
  } catch (err) {
    pages.saved.textContent = `Not saved: ${errorText(err)}`;
    pages.save.disabled = false;
    return;
  }
  if (!answer?.ok) {
    // The page checks the same rules first, so this is rare: show what the engine said, by box.
    const errors = {};
    for (const d of answer?.details ?? []) {
      const key = d.field === "settleS" ? "wait" : "allowed";
      errors[key] = errors[key] ? `${errors[key]}\n${d.message}` : d.message;
    }
    pagesErrors(errors);
    pages.saved.textContent = `Not saved: ${answer?.message || "no answer from the engine"}`;
    pages.save.disabled = false;
    return;
  }
  pagesFill(answer.pages);
  showOwnIds(answer.pages.receivers);
  const n = answer.pages.allowed.length;
  pages.saved.textContent = n ? `Saved. HubDownload answers ${n === 1 ? "this controller" : `these ${n} controllers`}.` : "Saved. HubDownload answers no controller.";
});

for (const input of [pages.allowed, pages.wait]) input.addEventListener("input", pagesChanged);
pages.undo.addEventListener("click", () => {
  if (pages.current) pagesFill(pages.current);
  pages.saved.textContent = "";
});

let shownActivity = "";
function showActivity(log) {
  const key = JSON.stringify(log ?? []);
  if (key === shownActivity) return; // nothing new: keep the table (and any text selected in it) as it is
  shownActivity = key;
  const rows = pagesForm.activityRows(log);
  pages.empty.hidden = rows.length > 0;
  pages.activity.hidden = rows.length === 0;
  pages.clear.disabled = rows.length === 0;
  pages.activity.tBodies[0].replaceChildren(...rows.map((row) => {
    const tr = createElement("tr");
    tr.append(createElement("td", "time", row.time), createElement("td", "", row.dir), createElement("td", "who", row.controller), createElement("td", "", row.what),
      createElement("td", row.bad ? "bad" : "", row.result));
    return tr;
  }));
}

// --- Chrome ---

const chromeSection = { line: getElement("chrome-link"), hint: getElement("chrome-hint"), shown: null };

// showChrome says whether HubDownload is registered with Chrome and Chrome is connected. The page changes only when the words do.
function showChrome(link) {
  const { text, tone, hint } = chromeLinkText(link);
  const key = JSON.stringify([text, tone, hint]);
  if (key === chromeSection.shown) return;
  chromeSection.shown = key;
  chromeSection.line.textContent = text;
  chromeSection.line.className = `chrome-link${tone ? ` ${tone}` : ""}`;
  chromeSection.hint.textContent = hint;
  chromeSection.hint.hidden = !hint;
}

async function refreshChrome() {
  try {
    showChrome(await call("ChromeLink"));
  } catch {
    // the status line already says when the engine is away
  }
}

// The receiver adds lines as controllers talk to it: read them again every 2 s while the page is shown.
async function refreshActivity() {
  if (!document.hidden) {
    try {
      showActivity(await call("PagesActivity"));
    } catch {
      // the status line already says when the engine is away
    }
    await refreshChrome(); // so the Chrome line follows Chrome connecting or leaving
  }
  setTimeout(refreshActivity, ACTIVITY_EVERY_MS);
}

pages.clear.addEventListener("click", async () => {
  pages.clear.disabled = true;
  try {
    await call("ClearPagesActivity");
    showActivity([]);
  } catch (err) {
    say(`Can't clear the activity: ${errorText(err)}`);
    pages.clear.disabled = false;
  }
});

// --- Start ---

async function load() {
  let view;
  try {
    view = await call("LoadSettings");
  } catch (err) {
    say(`Can't load the settings: ${errorText(err)}. The engine may still be starting: this page tries again in a few seconds.`);
    setTimeout(load, 3000);
    return;
  }
  say("");
  getElement("data-dir").textContent = view.dataDir || "%LOCALAPPDATA%\\HubDownload";
  fill(view.settings);
  showFFmpeg(view.ffmpeg);
  pagesFill(view.pages);
  showOwnIds(view.pages?.receivers);
}

pages.allowed.disabled = pages.wait.disabled = true;
build();
load();
refreshChrome(); // on its own: the Chrome line mustn't wait for the activity list
refreshActivity();
