// SPDX-License-Identifier: GPL-3.0-or-later
//
// The Settings page's Pagination Controller section (spec contract 15.5, docs/spec/integration.md): which controllers
// HubDownload answers, how long it waits after a page loads, and what was said lately. Pure, so node --test can
// check it; settings.js does the page. The engine keeps what is saved (GET/PUT /pages/settings, package pages) and
// checks it again; the extension's receiver reads it from there. Moved from the extension's lib/pagessettings.js.

export const SETTLE_DEFAULT_S = 2; // the engine's pages.SettleDefault
export const SETTLE_MAX_S = 60; // the engine's pages.SettleMax

const ID = /^[a-p]{32}$/;
const SHOWN = 50;

// parseAllowed reads the Allowed controllers box: one extension ID per line. Any wrong line → every one named,
// and nothing kept. Empty → [] (the feature is off).
export function parseAllowed(text) {
  const ids = [];
  const errors = [];
  String(text ?? '').split(/\r?\n/).forEach((raw, i) => {
    const line = raw.trim();
    if (!line) return;
    if (!ID.test(line)) {
      const shown = line.length > 40 ? `${line.slice(0, 40)}…` : line;
      errors.push({ line: i + 1, message: `Line ${i + 1}: "${shown}" isn't an extension ID: 32 letters from a to p` });
      return;
    }
    if (!ids.includes(line)) ids.push(line);
  });
  return errors.length ? { ok: false, errors } : { ok: true, ids };
}

// parseWait reads the Wait after a page loads box: whole seconds, 0 to 60.
export function parseWait(text) {
  const value = String(text ?? '').trim();
  if (!/^\d{1,2}$/.test(value) || Number(value) > SETTLE_MAX_S) {
    return { ok: false, message: `A whole number of seconds from 0 to ${SETTLE_MAX_S}` };
  }
  return { ok: true, value: Number(value) };
}

// formFromSettings fills the boxes from the engine's {allowed, settleS}; nothing yet → the defaults.
export function formFromSettings(settings) {
  const allowed = Array.isArray(settings?.allowed) ? settings.allowed : [];
  const settleS = Number.isInteger(settings?.settleS) ? settings.settleS : SETTLE_DEFAULT_S;
  return { allowed: allowed.join('\n'), wait: String(settleS) };
}

// readForm turns the boxes into what is saved, or each box's error.
export function readForm(form) {
  const allowed = parseAllowed(form.allowed);
  const wait = parseWait(form.wait);
  if (allowed.ok && wait.ok) return { ok: true, settings: { allowed: allowed.ids, settleS: wait.value } };
  const errors = {};
  if (!allowed.ok) errors.allowed = allowed.errors.map(e => e.message).join('\n');
  if (!wait.ok) errors.wait = wait.message;
  return { ok: false, errors };
}

export function shortId(id) {
  return typeof id === 'string' && id ? `${id.slice(0, 8)}…` : '?';
}

// activityRows turns the receiver's activity (GET /pages/activity, oldest first) into the rows shown: newest first,
// at most 50.
// A refused sender's ID is shown in full, so it can be copied into Allowed controllers.
export function activityRows(log, { timeZone } = {}) {
  if (!Array.isArray(log)) return [];
  return log.slice(-SHOWN).reverse().map((line) => {
    let what = line.type;
    if (line.pageId) what += ` ${line.pageId}`;
    if (line.page) what += ` (${line.page})`;
    if (line.text) what += `: ${line.text}`;
    const result = line.result ?? '';
    return {
      time: new Date(line.at).toLocaleTimeString('en-GB', { hour12: false, timeZone }),
      dir: line.dir,
      controller: result === 'not_allowed' ? (line.controller ?? '?') : shortId(line.controller),
      what,
      result,
      bad: !result.startsWith('ok'),
    };
  });
}
