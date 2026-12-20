// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// lib/page_scan.js reads a page for template detection (spec contract 1). It runs inside the page through
// chrome.scripting, so here it gets a small fake DOM.

import { test, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { scanPage } from '../lib/page_scan.js';

// A fake <a>: closest() answers for the pager selector only.
const a = (href, text, { rel = '', label = '', title = '', pager = false } = {}) => ({
  href, textContent: text,
  getAttribute: (name) => ({ rel, 'aria-label': label, title })[name] || null,
  closest: (selector) => (pager && selector.includes('.nav-links') ? {} : null),
});

function page(url, anchors, links = {}) {
  globalThis.location = new URL(url);
  globalThis.document = {
    querySelectorAll: (selector) => (selector === 'a[href]' ? anchors : []),
    querySelector: (selector) => {
      const rel = selector.match(/rel~="(\w+)"/)?.[1];
      return links[rel] ? { href: links[rel] } : null;
    },
  };
}

afterEach(() => {
  delete globalThis.location;
  delete globalThis.document;
});

test('it reads the address, the next and previous links, and the same-site links', () => {
  page('http://127.0.0.1:8765/pages/page/5/', [
    a('http://127.0.0.1:8765/pages/page/4/', '« Previous', { pager: true }),
    a('http://127.0.0.1:8765/pages/', '1', { pager: true }),
    a('http://127.0.0.1:8765/pages/page/12/', '12', { pager: true, label: 'Last page' }),
    a('https://elsewhere.example/page/2/', '2', { pager: true }),
    a('http://127.0.0.1:8765/pages/post/3/', 'Post 3'),
  ], { next: 'http://127.0.0.1:8765/pages/page/6/', prev: 'http://127.0.0.1:8765/pages/page/4/' });
  const scan = scanPage();
  assert.equal(scan.url, 'http://127.0.0.1:8765/pages/page/5/');
  assert.equal(scan.relNext, 'http://127.0.0.1:8765/pages/page/6/');
  assert.equal(scan.relPrev, 'http://127.0.0.1:8765/pages/page/4/');
  assert.deepEqual(scan.anchors, [
    { href: 'http://127.0.0.1:8765/pages/page/4/', text: '« Previous', rel: '', label: '', inPager: true },
    { href: 'http://127.0.0.1:8765/pages/', text: '1', rel: '', label: '', inPager: true },
    { href: 'http://127.0.0.1:8765/pages/page/12/', text: '12', rel: '', label: 'Last page', inPager: true },
    { href: 'http://127.0.0.1:8765/pages/post/3/', text: 'Post 3', rel: '', label: '', inPager: false },
  ]);
});

test('no next or previous link gives null', () => {
  page('https://feed.example.com/', []);
  assert.deepEqual(scanPage(), { url: 'https://feed.example.com/', relNext: null, relPrev: null, anchors: [] });
});

test('text is squeezed and cut to 30 characters; the label falls back to the title; rel is kept', () => {
  page('https://a.example/', [
    a('https://a.example/page/2/', '  Next\n\n   page   »  ', { rel: 'next' }),
    a('https://a.example/x', 'A very long link text that goes on and on', { title: 'Go to the last page of the list' }),
  ]);
  const [first, second] = scanPage().anchors;
  assert.equal(first.text, 'Next page »');
  assert.equal(first.rel, 'next');
  assert.equal(second.text, 'A very long link text that goe');
  assert.equal(second.label, 'Go to the last page of the lis');
});

test('at most 2000 links', () => {
  const many = Array.from({ length: 2500 }, (_, i) => a(`https://a.example/p/${i}`, String(i)));
  page('https://a.example/', many);
  const scan = scanPage();
  assert.equal(scan.anchors.length, 2000);
  assert.equal(scan.anchors.at(-1).text, '1999');
});

test('links that aren\'t web addresses are skipped', () => {
  page('https://a.example/', [
    a('mailto:me@a.example', '2'), a('javascript:void(0)', '3'), a('https://a.example/page/4/', '4'),
  ]);
  assert.deepEqual(scanPage().anchors.map((x) => x.text), ['4']);
});

test('it uses nothing from outside its own body (chrome.scripting sends only the function\'s text)', () => {
  const body = scanPage.toString();
  assert.doesNotMatch(body, /\bimport\b|\brequire\(/);
  // names it may use: its own locals and the page's globals
  const fn = new Function(`return (${body})`)();
  page('https://a.example/', [a('https://a.example/page/2/', '2', { pager: true })]);
  assert.equal(fn().anchors.length, 1);
});
