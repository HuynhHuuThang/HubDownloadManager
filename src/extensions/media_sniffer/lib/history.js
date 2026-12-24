// SPDX-License-Identifier: GPL-3.0-or-later
//
// The on-page button's history (spec contract 16.8): what one tab's players and buttons did, and why, for the popup's
// Copy report. Pure, so node --test can check it; background.js keeps it in session storage (memory only).
//
// An event is {at, event, …}: at is Date.now(), event one of the names in lib/problem_report.js. It never holds a
// cookie, a header or a whole address: describeAddress and shortenText make addresses short before they are kept.

export const HISTORY_MAX = 100; // per tab: the 10 MB session storage is shared with what the sniffer caught
const NAME_MAX = 60;
const TEXT_MAX = 300;

const truncate = (text, max) => (text.length > max ? `${text.slice(0, max)}…` : text);

// shortenAddress keeps an address's site and the last part of its path. Folders and the part after ? can hold a key.
export function shortenAddress(address) {
  const text = String(address ?? '');
  if (!text) return '';
  let url;
  try {
    url = new URL(text);
  } catch {
    return '(not an address)';
  }
  if (url.protocol === 'blob:') return `blob: of ${/^https?:/.test(url.origin) ? url.origin : 'this page'}`;
  if (url.protocol !== 'http:' && url.protocol !== 'https:') return `(a ${url.protocol} address)`;
  const parts = url.pathname.split('/').filter(Boolean);
  const name = truncate(parts.at(-1) ?? '', NAME_MAX);
  return `${url.origin}/${parts.length > 1 ? '…/' : ''}${name}`;
}

// markAddress is a short code of a whole address (FNV-1a, 32 bits), so two addresses that look the same when shortened
// can be told apart, and a player's address found among the captured ones. The address can't be read back from it.
export function markAddress(address) {
  const text = String(address ?? '').split('#')[0];
  if (!text) return '';
  let code = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) code = Math.imul(code ^ text.charCodeAt(i), 0x01000193) >>> 0;
  return code.toString(16).padStart(8, '0');
}

export const describeAddress = (address) => ({ address: shortenAddress(address), mark: markAddress(address) });

// shortenText makes a message safe to keep: addresses in it are shortened, and a Windows user's name is left out.
export function shortenText(text) {
  const safe = String(text ?? '')
    .replace(/\b(?:blob:)?https?:\/\/[^\s"'<>]+/gi, (address) => shortenAddress(address))
    .replace(/([a-z]:[\\/]users[\\/])[^\\/\s"']+/gi, '$1…');
  return truncate(safe, TEXT_MAX);
}

// addEvents is the history with events added, the oldest dropped past HISTORY_MAX. A player judged as before is no
// news; when nothing is, the same history comes back, so the caller skips a storage write.
export function addEvents(history, events) {
  const kept = [...(history?.events ?? [])];
  const before = kept.length;
  for (const event of events) if (!isKnown(event, kept)) kept.push(event);
  if (kept.length === before) return history;
  const dropped = Math.max(0, kept.length - HISTORY_MAX);
  return { events: kept.slice(dropped), dropped: (history?.dropped ?? 0) + dropped };
}

function isKnown(event, events) {
  if (event.event !== 'player') return false;
  const last = events.findLast(e => e.event === 'player' && e.frame === event.frame && e.player === event.player);
  return Boolean(last) && ['button', 'reason', 'mark'].every(key => last[key] === event[key]);
}
