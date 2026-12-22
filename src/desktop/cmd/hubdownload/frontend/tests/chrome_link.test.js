// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import test from "node:test";
import assert from "node:assert/strict";
import { chromeLinkText } from "../chrome_link.js";

const HINT = "If it stays like this, open HubDownload from the Start menu or Explorer, not from another program's terminal.";

test("connected is good, whatever the registration said", () => {
  const want = { text: "Connected to Chrome", tone: "good", hint: "" };
  assert.deepEqual(chromeLinkText({ connected: true }), want);
  assert.deepEqual(chromeLinkText({ connected: true, problem: "access denied" }), want);
});

test("registered but Chrome not connected: what to do, and the hint", () => {
  assert.deepEqual(chromeLinkText({ connected: false }), {
    text: "Ready. Chrome isn't connected: open Chrome with the HubDownload extension loaded.", tone: "", hint: HINT,
  });
});

test("registering failed: the reason, in red", () => {
  assert.deepEqual(chromeLinkText({ connected: false, problem: "access denied" }), {
    text: "HubDownload couldn't register itself with Chrome: access denied", tone: "bad", hint: "",
  });
});

test("no answer yet: nothing to say", () => {
  assert.deepEqual(chromeLinkText(undefined), { text: "", tone: "", hint: "" });
});
