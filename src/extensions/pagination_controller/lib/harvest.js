// SPDX-License-Identifier: GPL-3.0-or-later
// Collecting a Subpage Scan's links (docs/spec/subpage_scan.md, contract 3), as pure functions.
//
//   addPage(state, { pageNumber, pageUrl, links }, scan) → { state, added, removed }
//
// scan is { pages: [the scan's pagination page addresses] }; its first page names the site. The state is plain
// JSON, so background.js can store it between pages (IndexedDB scanState) and a stopped worker loses nothing:
//
//   kept     address → { firstPage, order }   what the links page shows
//   seen     address → [page numbers]         only until a link reaches MIN_PAGES_REPEATED, then dropped
//   deleted  address → true                   never added again: repeated on 3+ pages, or deleted by the user
//
// A link's fate depends only on the set of pages it was seen on, so pages finishing out of order (tabsAtOnce > 1)
// change at most which page it is filed under, never whether it is kept.

// A link on this many distinct pagination pages is site navigation (menu, footer, tags), not content.
export const MIN_PAGES_REPEATED = 3;

export function newHarvest() {
  return { kept: {}, seen: {}, deleted: {} };
}

// The site a host belongs to: the host (with port) minus a leading "www.". Subdomains are other sites (spec
// assumption 1).
function siteOf(url) {
  return url.host.toLowerCase().replace(/^www\./, '');
}

function parse(href, base) {
  try {
    return new URL(href, base);
  } catch {
    return null;
  }
}

// The address to keep for href found on pageUrl, or null when it isn't a subpage of this scan: not http(s), another
// site, the page itself, or one of the scan's pagination pages. The #fragment is dropped; nothing else changes
// (spec assumptions 3–4).
export function linkFor(href, pageUrl, scan) {
  if (typeof href !== 'string' || !href.trim()) return null;
  const url = parse(href.trim(), pageUrl);
  if (!url || (url.protocol !== 'http:' && url.protocol !== 'https:')) return null;
  url.hash = '';
  const { site, pages } = scanFacts(scan);
  if (!site || siteOf(url) !== site) return null;
  const address = url.href;
  if (address === stripHash(pageUrl) || pages.has(address)) return null;
  return address;
}

// The scan's site and its pagination addresses as a set, worked out once per scan object: a scan can list 10,000
// pages and a page 5000 links.
const facts = new WeakMap();
function scanFacts(scan) {
  let found = facts.get(scan);
  if (!found) {
    const first = parse(scan.pages[0]);
    found = { site: first ? siteOf(first) : null, pages: new Set(scan.pages.map(stripHash)) };
    facts.set(scan, found);
  }
  return found;
}

function stripHash(address) {
  const url = parse(address);
  if (!url) return address;
  url.hash = '';
  return url.href;
}

// Adds one scanned page's links. added: [{ url, firstPage, order }] new in the log; removed: [url] taken out of the
// log by the 3-page rule. Both go to IndexedDB in one transaction.
export function addPage(state, { pageNumber, pageUrl, links }, scan) {
  const next = { kept: { ...state.kept }, seen: { ...state.seen }, deleted: { ...state.deleted } };
  const added = [];
  const removed = [];
  const onThisPage = new Set();
  for (const href of links ?? []) {
    const url = linkFor(href, pageUrl, scan);
    if (!url || next.deleted[url] || onThisPage.has(url)) continue; // repeats on one page count once
    onThisPage.add(url);
    const pages = [...(next.seen[url] ?? [])];
    if (!pages.includes(pageNumber)) pages.push(pageNumber);
    if (pages.length >= MIN_PAGES_REPEATED) {
      delete next.seen[url];
      next.deleted[url] = true;
      // Seen on earlier pages, so it was kept then (a link can't reach 3 pages on the page that first adds it).
      if (next.kept[url]) {
        delete next.kept[url];
        removed.push(url);
      }
      continue;
    }
    next.seen[url] = pages;
    if (!next.kept[url]) {
      const entry = { url, firstPage: pageNumber, order: added.length };
      next.kept[url] = { firstPage: entry.firstPage, order: entry.order };
      added.push(entry);
    }
  }
  return { state: next, added, removed };
}

// The user deleted these addresses (the links page): out of the log, and never added again by a later page.
export function forget(state, urls) {
  const next = { kept: { ...state.kept }, seen: { ...state.seen }, deleted: { ...state.deleted } };
  for (const url of urls) {
    delete next.kept[url];
    delete next.seen[url];
    next.deleted[url] = true;
  }
  return next;
}
