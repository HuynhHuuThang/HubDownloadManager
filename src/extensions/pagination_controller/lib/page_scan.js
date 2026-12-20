// SPDX-License-Identifier: GPL-3.0-or-later
// scanPage runs inside a web page, through chrome.scripting.executeScript, to collect what lib/template.js needs
// to find the page's pagination: its address, <link rel=next/prev>, and its links (spec contract 1).
//
// Chrome sends only the function's text into the page, so it uses nothing from outside its own body.
// It only reads: it never clicks, scrolls, types or changes the page.

export function scanPage() {
  const PAGER = '.pagination, .pager, .nav-links, .page-numbers, .wp-pagenavi, nav[aria-label*="pag" i], [class*="paginat"]';
  const MAX_LINKS = 2000;
  const MAX_TEXT = 30;
  const squeeze = (s) => (s || '').replace(/\s+/g, ' ').trim().slice(0, MAX_TEXT);
  const relLink = (rel) => document.querySelector(`link[rel~="${rel}"][href]`)?.href ?? null;

  const anchors = [];
  for (const a of document.querySelectorAll('a[href]')) {
    if (anchors.length >= MAX_LINKS) break;
    let url;
    try {
      url = new URL(a.href, location.href);
    } catch {
      continue;
    }
    if (url.origin !== location.origin) continue; // other sites (and mailto:, javascript:) never hold our pages
    anchors.push({
      href: url.href,
      text: squeeze(a.textContent),
      rel: a.getAttribute('rel') || '',
      label: squeeze(a.getAttribute('aria-label') || a.getAttribute('title')),
      inPager: a.closest(PAGER) !== null,
    });
  }
  return { url: location.href, relNext: relLink('next'), relPrev: relLink('prev'), anchors };
}

// Subpage Scan, Real tab mode (docs/spec/subpage_scan.md, contract 2): every link's address, at most 5000, in page
// order, from any site (lib/harvest.js decides which to keep: "same site" there ignores www., which an origin check
// here would not). Runs inside the page like scanPage, and like it only reads.
export function scanLinks() {
  const MAX_LINKS = 5000;
  const links = [];
  for (const a of document.querySelectorAll('a[href]')) {
    if (links.length >= MAX_LINKS) break;
    links.push(a.href);
  }
  return { url: location.href, links };
}
