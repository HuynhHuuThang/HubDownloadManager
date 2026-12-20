// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import test from "node:test";
import assert from "node:assert/strict";
import { statusLine, activityText, chromeBadge, aboutText } from "../status.js";

test("connected: a few words, with the version and who started it in the title", () => {
  assert.deepEqual(statusLine({ connected: true, version: "1.0.0", started: true }), {
    ok: true, text: "Engine connected", title: "Engine 1.0.0, started by HubDownload", limit: "No speed limit", chrome: false,
  });
  assert.equal(statusLine({ connected: true }).title, "Engine ?");
});

test("not connected shows why, and no Chrome badge", () => {
  const line = statusLine({ connected: false, error: "hubdl.exe isn't next to hubdownload.exe" });
  assert.equal(line.ok, false);
  assert.equal(line.chrome, null);
  assert.equal(line.limit, "");
  assert.match(line.text, /^Engine not connected: hubdl\.exe isn't next to hubdownload\.exe\. Trying again/);
});

test("no reply at all", () => {
  assert.equal(statusLine(undefined).ok, false);
  assert.match(statusLine(null).text, /no reply/);
  assert.equal(statusLine(null).chrome, null);
});

test("the speed limit, and Chrome apart from the line", () => {
  const line = statusLine({ connected: true, version: "2.0.0", speedLimit: 2 * 1024 * 1024, browser: true });
  assert.equal(line.limit, "Speed limit 2.0 MB/s");
  assert.equal(line.chrome, true);
  assert.equal(statusLine({ connected: true, speedLimit: 512 * 1024 }).limit, "Speed limit 512 KB/s");
});

test("what is downloading now, or waits", () => {
  const file = (state, speed = 0) => ({ state, speed });
  assert.deepEqual(activityText([file("downloading", 1024 * 1024), file("downloading", 1024 * 1024), file("queued")]), { speed: "↓ 2.0 MB/s", text: "2 downloading" });
  assert.deepEqual(activityText([file("downloading")]), { speed: "", text: "1 downloading" });
  assert.deepEqual(activityText([file("queued"), file("resolving"), file("paused"), file("done")]), { speed: "", text: "2 on the way" });
  assert.deepEqual(activityText([file("paused"), file("failed")]), { speed: "", text: "Nothing downloading" });
});

test("the Chrome badge: green when connected, amber when not, none without the engine", () => {
  assert.deepEqual({ ...chromeBadge(true), title: undefined }, { on: true, text: "Chrome connected", title: undefined });
  assert.deepEqual({ ...chromeBadge(false), title: undefined }, { on: false, text: "Chrome not connected", title: undefined });
  assert.match(chromeBadge(false).title, /Open Chrome with the HubDownload extension/);
  assert.equal(chromeBadge(null), null);
  assert.equal(chromeBadge(undefined), null);
});

test("the app's version and the commit it was built from", () => {
  const rev = "355b5d27aeacca2a7fab7ce1772bb7b40363ef17";
  assert.deepEqual(aboutText({ version: "2.0.0-dev", commit: rev, time: "2026-11-14T10:30:16Z" }), {
    text: "HubDownload 2.0.0-dev · 355b5d2",
    title: `Built from commit ${rev} (2026-11-14T10:30:16Z)`,
  });
  const modified = aboutText({ version: "2.0.0-dev", commit: rev, modified: true });
  assert.equal(modified.text, "HubDownload 2.0.0-dev · 355b5d2 + changes");
  assert.match(modified.title, /with changes not committed yet$/);
  assert.equal(aboutText({ version: "2.0.0" }).text, "HubDownload 2.0.0");
  assert.equal(aboutText(null).text, "");
});
