// SPDX-License-Identifier: GPL-3.0-or-later
//
// The Chrome section's words on Settings, from App.ChromeLink's reply ({connected, problem}). Pure, so node can test it
// (tests/chrome_link.test.js).

const NOT_CONNECTED = "Ready. Chrome isn't connected: open Chrome with the HubDownload extension loaded.";
const NOT_CONNECTED_HINT = "If it stays like this, open HubDownload from the Start menu or Explorer, not from another program's terminal.";

// chromeLinkText is {text, tone, hint}: tone is "good", "bad" or "" for plain.
export function chromeLinkText(link) {
  if (!link) return { text: "", tone: "", hint: "" };
  if (link.connected) return { text: "Connected to Chrome", tone: "good", hint: "" };
  if (link.problem) return { text: `HubDownload couldn't register itself with Chrome: ${link.problem}`, tone: "bad", hint: "" };
  return { text: NOT_CONNECTED, tone: "", hint: NOT_CONNECTED_HINT };
}
