// SPDX-License-Identifier: GPL-3.0-or-later
//
// What every page of the window has: the sidebar (sidebar.js) and the status bar. The page reaches the engine only
// through the Go side (App.Status): the engine refuses any request that has an Origin, and the page never sees the
// token.

import "./sidebar.js";
import { statusLine, activityText, chromeBadge, aboutText } from "./status.js";
import { feed, onFeed } from "./feed.js";
import { call, createElement, errorText, getElement, setText } from "./dom.js";

const EVERY_MS = 2000;
const text = getElement("status-text");
const chrome = getElement("chrome");
const speed = createElement("strong");
const activity = createElement("span");
getElement("status-activity").append(speed, activity);

async function refresh() {
  let reply;
  try {
    reply = await call("Status");
  } catch (err) {
    reply = { connected: false, error: errorText(err) };
  }
  const line = statusLine(reply);
  getElement("status-dot").className = line.ok ? "dot ok" : "dot bad";
  setText(text, line.text);
  text.title = line.title;
  setText(getElement("status-limit"), line.limit);
  getElement("status-activity").hidden = !line.ok;
  const badge = chromeBadge(line.chrome);
  chrome.hidden = !badge;
  if (badge) {
    chrome.className = `chrome ${badge.on ? "on" : "off"}`;
    setText(chrome, badge.text);
    chrome.title = badge.title;
  }
  setTimeout(refresh, EVERY_MS); // after the reply, so a slow engine never gets calls piling up
}

onFeed(() => {
  if (!feed.loaded) return;
  const now = activityText(feed.files);
  setText(speed, now.speed);
  setText(activity, now.text);
});

// The app's version and commit: which code is running. It doesn't change while the app runs.
call("About").then((b) => {
  const about = aboutText(b);
  getElement("about").textContent = about.text;
  getElement("about").title = about.title;
}).catch(() => {});

refresh();
