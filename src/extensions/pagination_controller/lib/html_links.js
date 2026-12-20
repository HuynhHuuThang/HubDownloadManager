// SPDX-License-Identifier: GPL-3.0-or-later
// Background mode's link reader (docs/spec/subpage_scan.md, contract 2): the <a href> addresses of a raw HTML page.
//
//   extractLinks(html, pageUrl) → [absolute address]   at most MAX_LINKS, in page order
//
// The service worker has no DOMParser, so this is a small scanner, not a full HTML parser. It aims to give what a
// browser's document.querySelectorAll('a[href]') gives for the same markup (what Real tab mode reads), except for
// links that JavaScript adds, which only Real tab mode sees. Comments and the raw-text elements (script, style,
// textarea, title) are skipped whole, as a browser does; an unclosed one hides the rest of the page.
// It returns every address, mailto: and duplicates included: lib/harvest.js decides what to keep.

export const MAX_LINKS = 5000;

// One pass over the page, left to right. Each match is a comment, a raw-text element (skipped), or an <a>/<base>
// start tag with its attributes (a quoted value may contain ">").
const TOKENS = new RegExp(
  '<!--[\\s\\S]*?(?:-->|$)' +
  '|<(script|style|textarea|title)\\b(?:[^>"\']|"[^"]*"|\'[^\']*\')*>[\\s\\S]*?(?:</\\1\\s*>|$)' +
  '|<(a|base)((?:\\s(?:[^>"\']|"[^"]*"|\'[^\']*\')*)?)>',
  'gi',
);

// One attribute: a name, then optionally = and a double-quoted, single-quoted or unquoted value. An unquoted value
// runs to the next space or ">", as in a browser, so `href=item.php?id=101&amp;c=red` is one value.
const ATTRIBUTE = /([^\s"'>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]*)))?/g;

const NAMED = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };

function decodeEntities(text) {
  return text.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (whole, name) => {
    if (name[0] === '#') {
      const code = name[1] === 'x' || name[1] === 'X' ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
      return code > 0 && code <= 0x10ffff ? String.fromCodePoint(code) : whole;
    }
    return NAMED[name.toLowerCase()] ?? whole;
  });
}

// The href of a start tag's attribute text: the first href attribute wins, as in a browser. undefined: none.
function hrefOf(attributes) {
  ATTRIBUTE.lastIndex = 0;
  for (let m; (m = ATTRIBUTE.exec(attributes));) {
    if (m[1].toLowerCase() === 'href') return decodeEntities(m[2] ?? m[3] ?? m[4] ?? '');
  }
  return undefined;
}

function resolve(href, base) {
  try {
    // A browser strips leading and trailing spaces (and tabs, newlines) from an href before resolving it.
    return new URL(href.trim(), base).href;
  } catch {
    return null;
  }
}

export function extractLinks(html, pageUrl) {
  if (typeof html !== 'string' || !html) return [];
  const hrefs = [];
  let baseHref;
  TOKENS.lastIndex = 0;
  for (let m; (m = TOKENS.exec(html));) {
    if (!m[2]) continue; // a comment or a raw-text element
    const href = hrefOf(m[3] ?? '');
    if (href === undefined) continue;
    if (m[2].toLowerCase() === 'base') {
      baseHref ??= href; // the document's base URL comes from the first <base> with an href
    } else {
      hrefs.push(href);
    }
  }
  const base = (baseHref !== undefined && resolve(baseHref, pageUrl)) || pageUrl;
  const links = [];
  for (const href of hrefs) {
    const url = resolve(href, base);
    if (url) links.push(url);
    if (links.length === MAX_LINKS) break;
  }
  return links;
}
