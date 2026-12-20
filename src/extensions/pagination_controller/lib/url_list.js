// SPDX-License-Identifier: GPL-3.0-or-later
// A pasted list of addresses, one per line (docs/spec/url_list.md, contract 2). Pure: the run page uses it for its
// live count, background.js reads the text again with it before a list run starts.

export const MAX_LIST = 5000; // addresses in one list
export const SHOWN_SKIPPED = 10; // skipped lines named under the box, then "and n more"

const count = (n) => Number(n).toLocaleString('en-US');

// → { urls: [{ line, url }] in list order, skipped: [{ line, reason }], tooMany }. Lines are numbered from 1 as the
// box shows them; blank lines are ignored. An address is an http(s) URL; it is opened as url.href, and a later
// line with the same href is a repeat.
export function parseUrlList(text) {
  const urls = [];
  const skipped = [];
  const firstLine = new Map(); // href → the line it first came on
  const lines = typeof text === 'string' ? text.split('\n') : [];
  lines.forEach((raw, i) => {
    const line = i + 1;
    const value = raw.replace(/\r$/, '').trim();
    if (!value) return;
    const url = webHref(value);
    if (!url) {
      skipped.push({ line, reason: 'not a web address' });
    } else if (firstLine.has(url)) {
      skipped.push({ line, reason: `repeat of line ${firstLine.get(url)}` });
    } else {
      firstLine.set(url, line);
      urls.push({ line, url });
    }
  });
  return { urls, skipped, tooMany: urls.length > MAX_LIST };
}

function webHref(value) {
  try {
    const url = new URL(value);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : null;
  } catch {
    return null;
  }
}

// The line under the box: "42 addresses · 3 skipped", "1 address", "No address yet".
export function listLine({ urls, skipped }) {
  const head = urls.length ? `${count(urls.length)} address${urls.length === 1 ? '' : 'es'}` : 'No address yet';
  return skipped.length ? `${head} · ${count(skipped.length)} skipped` : head;
}

// The skipped lines under it: "line 5: not a web address", …, at most SHOWN_SKIPPED, then "and 7 more".
export function skippedLines(skipped) {
  const shown = skipped.slice(0, SHOWN_SKIPPED).map(({ line, reason }) => `line ${line}: ${reason}`);
  const left = skipped.length - shown.length;
  return left > 0 ? [...shown, `and ${count(left)} more`] : shown;
}

export const tooManyMessage = (n) => `A list can hold at most ${count(MAX_LIST)} addresses (this one has ${count(n)}).`;

// A list run's site (the run title, the log's site filter): the host when every address is on one site, else
// "list · 3 sites".
export function listSite(urls) {
  const hosts = new Set(urls.map(({ url }) => new URL(url).host));
  return hosts.size === 1 ? [...hosts][0] : `list · ${count(hosts.size)} sites`;
}
