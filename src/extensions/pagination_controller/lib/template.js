// SPDX-License-Identifier: GPL-3.0-or-later
// Finding a site's pagination pages (spec contract 1) and the page list (contract 2).
//
// inferTemplate turns what lib/page_scan.js read from a page (its address, <link rel=next>, and its links) into a
// URL template such as https://site.example/page/{n}/. The idea: the page-number links ("2", "3", … "100") are the
// same address with one number changed, and that number is the page. Pure functions, tested in Node.

export const MAX_PAGES = 10000;
const MAX_URL = 2048;
const MAX_PAGE_NUMBER = 99999;

// Words and arrows that mean "the last page". Not ">>": many sites use it for "next".
const LAST_WORDS = /^(last|last page|trang cuối|cuối|cuối cùng)$/;
const LAST_ARROWS = ['»»', '>>|', '>|', '»|', '⇥'];

// What was found: {n} = base + (p − 1) × step for page p; page 1 is page1Url when it isn't empty.
// source: 'pager' (page-number links), 'rel-next' (only a next link; the last page is unknown) or 'none'.
export function inferTemplate(scan) {
  const here = webUrl(scan?.url);
  if (!here) return none();
  const links = (Array.isArray(scan.anchors) ? scan.anchors : []).map((a) => readLink(a, here)).filter(Boolean);
  return fromPager(links, here) ?? fromRelNext(scan, links, here) ?? none();
}

function none() {
  return { template: '', base: 1, step: 1, from: 1, to: null, page1Url: '', source: 'none' };
}

// --- from the page-number links ---

function fromPager(links, here) {
  const numbered = links.map((l) => ({ ...l, t: pageNumber(l.text) })).filter((l) => l.t !== null);
  const inPager = numbered.filter((l) => l.inPager);
  const pool = inPager.length >= 2 ? inPager : numbered; // the pager, when there is one, beats stray numbers

  // Links whose addresses have the same shape (digits aside) are candidates for one template. Page 1 is left out:
  // it is usually the root, a different shape.
  const groups = new Map();
  for (const link of pool) {
    if (link.t < 2) continue;
    const key = link.path.replace(/\d+/g, '#');
    const group = groups.get(key) ?? [];
    if (!group.some((l) => l.t === link.t)) group.push(link);
    groups.set(key, group);
  }

  for (const group of [...groups.values()].sort((a, b) => b.length - a.length)) {
    const slot = findSlot(group);
    if (!slot) continue;
    const template = here.origin + replaceRun(group[0].path, slot.k, '{n}');
    const site = { template, base: slot.base, step: slot.step };

    let to = Math.max(...group.map((l) => l.t));
    for (const link of links.filter(isLast)) {
      const p = pageOf(site, link.url);
      if (p !== null && p > to) to = p;
    }
    return { ...site, from: 1, to, page1Url: page1(site, pool, here), source: 'pager' };
  }
  return null;
}

// Which digit run in the group's addresses is the page number? Every other run must be the same in all of them
// (a year, a category id). Page style: the run equals the link's number. Offset style: it equals (number − 1) × k.
function findSlot(group) {
  const runsOf = group.map((l) => runs(l.path));
  const count = runsOf[0].length;
  const distinct = new Set(group.map((l) => l.t)).size;
  const othersSame = (k) => runsOf.every((r) => r.every((run, j) => j === k || run.value === runsOf[0][j].value));

  const pageSlots = [];
  let offset = null;
  for (let k = 0; k < count; k++) {
    if (!othersSame(k)) continue;
    if (group.every((l, i) => runsOf[i][k].value === l.t)) {
      pageSlots.push(k);
    } else if (distinct >= 2) {
      const step = runsOf[0][k].value / (group[0].t - 1);
      if (Number.isInteger(step) && step > 1 && group.every((l, i) => runsOf[i][k].value === (l.t - 1) * step)) {
        offset = { k, base: 0, step };
      }
    }
  }
  // One link alone can't tell two matching runs apart; several can, and the page number is usually the last one.
  if (pageSlots.length && (distinct >= 2 || pageSlots.length === 1)) {
    return { k: pageSlots[pageSlots.length - 1], base: 1, step: 1 };
  }
  return offset;
}

// Page 1's address: the pager's "1" link when it isn't a template page (usually the root), else the scanned page
// when it isn't a template page itself (we are on page 1), else empty: the template makes it.
// Only a "1" from the same pool as the other page numbers: a calendar widget's "1" is a day, not page 1.
function page1(site, pool, here) {
  const one = pool.find((l) => l.t === 1);
  if (one) return pageOf(site, one.url) === null ? one.url : '';
  return pageOf(site, clean(here)) === null ? clean(here) : '';
}

// --- from a next link only ---

function fromRelNext(scan, links, here) {
  const nexts = [scan.relNext, ...links.filter((l) => l.rel.includes('next')).map((l) => l.url)];
  for (const href of nexts) {
    const next = readLink({ href }, here);
    if (!next) continue;
    const found = runs(next.path).map((run, k) => {
      const template = here.origin + replaceRun(next.path, k, '{n}');
      const current = valueAt(template, clean(here));
      // On page c, next is c + 1; on the root (not a template page), next is 2.
      return (current === null ? run.value === 2 : run.value === current + 1) ? { template, current } : null;
    }).filter(Boolean).pop();
    if (found) {
      return {
        template: found.template, base: 1, step: 1, from: 1, to: null,
        page1Url: found.current === null ? clean(here) : '', source: 'rel-next',
      };
    }
  }
  return null;
}

// --- page addresses, ranges, selections ---

// The address of page p.
export function pageUrl(site, p) {
  if (p === 1 && site.page1Url) return site.page1Url;
  return site.template.replace('{n}', String(site.base + (p - 1) * site.step));
}

// What is wrong with a typed template, or undefined.
export function checkTemplate(template) {
  if (typeof template !== 'string' || !template) return "Type the URL pattern: a page's address, with {n} where the page number goes.";
  if (template.split('{n}').length !== 2) return 'The URL pattern needs {n} exactly once, where the page number goes.';
  if (template.length > MAX_URL) return `The URL pattern is longer than ${MAX_URL} characters.`;
  if (!webUrl(template.replace('{n}', '1'), { absolute: true })) return 'The URL pattern must start with http:// or https://.';
}

// The pages from..to, or why not.
export function expandPages(from, to) {
  if (!Number.isInteger(from) || !Number.isInteger(to)) return { error: 'From and to must be whole page numbers.' };
  if (from < 1 || to < from) return { error: 'From must be at least 1, and to at least from.' };
  if (to - from + 1 > MAX_PAGES) return { error: `At most ${MAX_PAGES.toLocaleString('en')} pages in one list.` };
  return { pages: Array.from({ length: to - from + 1 }, (_, i) => from + i) };
}

// "5-20, 31, 40-45" → the pages, sorted, each once; or what couldn't be read.
export function parseSelection(text, from, to) {
  if (typeof text !== 'string' || !text.trim()) return { error: 'nothing selected: type pages like 5-20, 31' };
  const tokens = text.replace(/[–—]/g, '-').replace(/\s*-\s*/g, '-').split(/[\s,;]+/).filter(Boolean);
  const pages = new Set();
  for (const token of tokens) {
    const match = token.match(/^(\d{1,5})(?:-(\d{1,5}))?$/);
    if (!match) return { error: `can't read "${token}": type pages like 5-20, 31` };
    const a = Number(match[1]);
    const b = match[2] === undefined ? a : Number(match[2]);
    for (const n of [a, b]) {
      if (n < from || n > to) return { error: `page ${n} is outside ${from}–${to}` };
    }
    for (let p = Math.min(a, b); p <= Math.max(a, b); p++) pages.add(p);
  }
  return { pages: [...pages].sort((x, y) => x - y) };
}

// The pages a run opens: from..to, narrowed to `only` ("5-20, 31") and without the ones in `skip` (same form). Empty
// text narrows nothing. → { pages, total } (total: how many from..to has), or { error, field }, where field is
// 'range', 'only' or 'skip'. Skipping a page outside from..to is no mistake: it wouldn't open anyway.
export function pickPages({ from, to, only = '', skip = '' }) {
  const range = expandPages(from, to);
  if (range.error) return { error: range.error, field: 'range' };
  const isTyped = (text) => typeof text === 'string' && text.trim() !== '';
  let { pages } = range;
  if (isTyped(only)) {
    const read = parseSelection(only, from, to);
    if (read.error) return { error: read.error, field: 'only' };
    pages = read.pages;
  }
  if (isTyped(skip)) {
    const read = parseSelection(skip, 1, MAX_PAGE_NUMBER);
    if (read.error) return { error: read.error, field: 'skip' };
    const skipped = new Set(read.pages);
    pages = pages.filter((p) => !skipped.has(p));
    if (pages.length === 0) return { error: 'every page is skipped: nothing is left to open', field: 'skip' };
  }
  return { pages, total: range.pages.length };
}

// The pages as text for the screen: the first `shown` ranges, then how many more. "1, 3, 5 and 2 more".
export function shortSelection(pages, shown = 8) {
  const ranges = pages.length ? formatSelection(pages).split(', ') : [];
  const head = ranges.slice(0, shown).join(', ');
  return ranges.length > shown ? `${head} and ${(ranges.length - shown).toLocaleString('en')} more` : head;
}

// The pages back as the shortest text parseSelection reads: [5, 6, 7, 31] → "5-7, 31".
export function formatSelection(pages) {
  const sorted = [...new Set(pages)].sort((a, b) => a - b);
  const parts = [];
  for (let i = 0; i < sorted.length; i++) {
    const start = sorted[i];
    while (sorted[i + 1] === sorted[i] + 1) i++;
    parts.push(sorted[i] === start ? String(start) : `${start}-${sorted[i]}`);
  }
  return parts.join(', ');
}

// --- helpers ---

// A link as we use it: same site as the scanned page, http(s), no #fragment. Anything else is dropped.
function readLink(anchor, here) {
  if (typeof anchor?.href !== 'string') return null;
  const url = webUrl(anchor.href, { base: here });
  if (!url || url.origin !== here.origin) return null;
  return {
    url: clean(url),
    path: url.pathname + url.search, // never the host: a port like :8765 isn't a page number
    text: typeof anchor.text === 'string' ? anchor.text.trim() : '',
    label: typeof anchor.label === 'string' ? anchor.label.trim() : '',
    rel: typeof anchor.rel === 'string' ? anchor.rel.toLowerCase().split(/\s+/) : [],
    inPager: anchor.inPager === true,
  };
}

function webUrl(value, { base, absolute = false } = {}) {
  if (typeof value !== 'string' || value.length > MAX_URL) return null;
  try {
    const url = absolute || !base ? new URL(value) : new URL(value, base);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url : null;
  } catch {
    return null;
  }
}

function clean(url) {
  const copy = new URL(url.href);
  copy.hash = '';
  return copy.href;
}

function pageNumber(text) {
  if (!/^\d{1,5}$/.test(text)) return null;
  const n = Number(text);
  return n >= 1 && n <= MAX_PAGE_NUMBER ? n : null;
}

function isLast(link) {
  const words = (s) => s.toLowerCase().replace(/[»›>|]+/g, ' ').replace(/\s+/g, ' ').trim();
  return link.rel.includes('last') || LAST_WORDS.test(words(link.text)) || LAST_WORDS.test(words(link.label))
    || LAST_ARROWS.includes(link.text.replace(/\s/g, ''));
}

function runs(path) {
  return [...path.matchAll(/\d+/g)].map((m) => ({ value: Number(m[0]), index: m.index, length: m[0].length }));
}

function replaceRun(path, k, by) {
  const run = runs(path)[k];
  return path.slice(0, run.index) + by + path.slice(run.index + run.length);
}

// The number in {n}'s place when url fits the template, else null.
function valueAt(template, url) {
  const [before, after] = template.split('{n}').map((s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  const match = url.match(new RegExp(`^${before}(\\d+)${after}$`));
  return match ? Number(match[1]) : null;
}

// The page number of url under the site's template, or null.
function pageOf(site, url) {
  const n = valueAt(site.template, url);
  if (n === null) return null;
  const p = (n - site.base) / site.step + 1;
  return Number.isInteger(p) && p >= 1 ? p : null;
}
