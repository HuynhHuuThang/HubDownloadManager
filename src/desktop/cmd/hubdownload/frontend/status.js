// SPDX-License-Identifier: GPL-3.0-or-later
//
// The status bar's words, from App.Status's reply ({connected, version, started, browser, speedLimit, error}), the
// downloads (feed.js), and the app's own version from App.About. Pure, so node can test it (tests/status.test.js).

import { formatSize } from './lib/review.js';

// statusLine is {ok, text, title, limit, chrome}: whether the engine answers, in a few words, with the details in
// title.
export function statusLine(s) {
  if (!s || !s.connected) {
    const why = s && s.error ? s.error : "no reply";
    return { ok: false, text: `Engine not connected: ${why}. Trying again…`, title: "", limit: "", chrome: null };
  }
  const limit = Number(s.speedLimit) || 0;
  return {
    ok: true, text: "Engine connected", title: `Engine ${s.version || "?"}${s.started ? ", started by HubDownload" : ""}`,
    limit: limit > 0 ? `Speed limit ${formatSize(limit)}/s` : "No speed limit", chrome: Boolean(s.browser),
  };
}

// activityText is {speed, text}: what is downloading now, or what waits. files are the downloads' rows.
export function activityText(files) {
  const downloading = files.filter(f => f.state === "downloading").length;
  if (downloading) {
    const speed = formatSize(files.reduce((n, f) => n + f.speed, 0));
    return { speed: speed ? `↓ ${speed}/s` : "", text: `${downloading} downloading` };
  }
  const waiting = files.filter(f => ["queued", "waiting", "probing", "resolving", "verifying", "joining"].includes(f.state)).length;
  return { speed: "", text: waiting ? `${waiting} on the way` : "Nothing downloading" };
}

// chromeBadge is the badge after the status line: whether Chrome (the extension) is connected, which log mode,
// cookies, login tokens and Chrome tabs all need. null: no badge (no engine, so nobody knows).
export function chromeBadge(chrome) {
  if (chrome === null || chrome === undefined) return null;
  return chrome
    ? { on: true, text: "Chrome connected", title: "The HubDownload extension in Chrome is connected: log mode, cookies, login tokens and Chrome tabs work." }
    : { on: false, text: "Chrome not connected", title: "Open Chrome with the HubDownload extension: log mode, cookies, login tokens and Chrome tabs need it." };
}

// aboutText is the app's version and the commit it was built from, from App.About ({version, commit, time,
// modified}): "HubDownload 2.0.0-dev · 355b5d2", "… · 355b5d2 + changes" when built with uncommitted changes.
export function aboutText(b) {
  if (!b || !b.version) return { text: "", title: "" };
  const commit = b.commit ? b.commit.slice(0, 7) : "";
  const text = `HubDownload ${b.version}${commit ? ` · ${commit}${b.modified ? " + changes" : ""}` : ""}`;
  const title = commit
    ? `Built from commit ${b.commit}${b.time ? ` (${b.time})` : ""}${b.modified ? ", with changes not committed yet" : ""}`
    : "Built outside git: no commit";
  return { text, title };
}
