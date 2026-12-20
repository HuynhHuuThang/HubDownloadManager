// SPDX-License-Identifier: GPL-3.0-or-later
// The words of the links page (docs/spec/subpage_scan.md, contract 5), kept apart from the page so they can be
// tested: the summary line, the harvest list, the page groups, the storage line, and which harvest is shown.

export const ROWS_AT_ONCE = 200; // rows drawn per group, then Show more

const MODES = { tab: 'Real tab', fetch: 'Background' };
const ENDED = ['done', 'stopped'];

export const count = (n) => Number(n ?? 0).toLocaleString('en-US');
const countWithNoun = (n, one) => `${count(n)} ${n === 1 ? one : `${one}s`}`;

// "12 pages scanned · 1 failed · 418 links kept · 1,206 removed as repeated (on 3+ pages)"; while the scan goes
// on, the first part says how far it got: "Scanning: 4 of 12 pages read".
export function summaryLine(harvest) {
  const c = harvest.counts;
  const progress = ENDED.includes(harvest.state)
    ? `${countWithNoun(c.pagesScanned, 'page')} scanned`
    : `${harvest.state === 'paused' ? 'Paused' : 'Scanning'}: ${count(c.pagesScanned + c.pagesFailed)} of ${countWithNoun(harvest.pages.length, 'page')} read`;
  return [
    progress,
    c.pagesFailed ? `${count(c.pagesFailed)} failed` : null,
    `${countWithNoun(c.kept, 'link')} kept`,
    `${count(c.removedAsRepeated)} removed as repeated (on 3+ pages)`,
  ].filter(Boolean).join(' · ');
}

// The harvest list's second line: "22 Nov 2026, 10:25 · Real tab · 84 kept · done". when(ms) formats the date.
export function harvestLine(harvest, when) {
  return [when(harvest.startedAt), MODES[harvest.mode] ?? harvest.mode, `${count(harvest.counts.kept)} kept`, harvest.state].join(' · ');
}

// "Page 3 · 37 links"; while a filter hides some: "Page 3 · 5 of 37 links".
export function groupTitle(page, shown, total = shown) {
  return shown === total ? `Page ${page} · ${countWithNoun(total, 'link')}` : `Page ${page} · ${count(shown)} of ${countWithNoun(total, 'link')}`;
}

// The filter (spec contract 5): plain text, case-insensitive, anywhere in the address. Empty matches everything.
export function matcher(filter) {
  const needle = (filter ?? '').trim().toLowerCase();
  return needle ? (url) => url.toLowerCase().includes(needle) : () => true;
}

// "42 of 418 match" under the filter box; nothing while the box is empty.
export function matchLine(filter, matching, total) {
  return (filter ?? '').trim() ? `${count(matching)} of ${count(total)} match` : '';
}

// A group header box: 'all' of the group's shown links selected, 'some', or 'none'.
export function groupState(urls, selected) {
  const picked = urls.filter((url) => selected.has(url)).length;
  if (picked === 0) return 'none';
  return picked === urls.length ? 'all' : 'some';
}

// The select button: one button that selects every link the filter shows (every link, with no filter), and, once
// they are all selected, unselects them. urls: the links the filter shows, on every page, drawn or not.
export function selectButton(filter, urls, selected) {
  const n = urls.length;
  const unselect = n > 0 && urls.every((url) => selected.has(url));
  const filtered = Boolean((filter ?? '').trim());
  let label;
  if (filtered) label = unselect ? `Unselect the ${count(n)} matching` : `Select the ${count(n)} matching`;
  else label = unselect ? `Unselect all ${count(n)}` : `Select all ${count(n)}`;
  return { label, unselect, disabled: n === 0 };
}

// What a page makes of background.js's answer to a request. Chrome answers undefined when no handler took the
// request: a background script older than the page (the extension wasn't reloaded after an update), never a
// success.
export const NO_ANSWER = "The extension's background didn't take this request: it may be running older code. "
  + 'Reload the extension (chrome://extensions → Pagination Controller → reload arrow), then try again.';
export function answerOf(reply) {
  if (reply && typeof reply === 'object') return reply;
  return { error: NO_ANSWER };
}

export function bytes(n) {
  if (n < 1024) return `${n} bytes`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let value = n / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value.toFixed(1)} ${units[unit]}`;
}

// From navigator.storage.estimate(): Chrome gives IndexedDB's own share (usageDetails); other browsers only the
// whole extension's.
export function sizeLine(estimate) {
  if (!estimate) return '';
  const indexedDB = estimate.usageDetails?.indexedDB;
  if (typeof indexedDB === 'number') return `The link log takes about ${bytes(indexedDB)} (all harvests).`;
  return `This extension's storage takes about ${bytes(estimate.usage ?? 0)} (the link log is part of it).`;
}

// The harvest to show: the one asked for (the address's ?harvest=, or the user's click) if it still exists, else the
// newest, else none.
export function chooseHarvest(harvests, wanted) {
  if (wanted && harvests.some((h) => h.harvestId === wanted)) return wanted;
  return harvests[0]?.harvestId ?? null;
}
