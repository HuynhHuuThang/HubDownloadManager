// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Subpage Scan spec, contract 2 (Background mode): the <a href> extractor. Each expected list was checked against
// Chromium's document.querySelectorAll('a[href]').map(a => a.href) on the same markup (2026-11-22, DOMParser),
// which is what Real tab mode's pagescan reads. One known difference: an address that can't be parsed
// ("http://[broken") comes back raw from the browser and is skipped here; lib/harvest.js drops it either way.
// The fixtures are hand-written in the shape of real pages (WordPress, a shop grid, a forum).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { extractLinks, MAX_LINKS } from '../lib/html_links.js';

const fixture = (name) => readFileSync(new URL(`./fixtures/html/${name}`, import.meta.url), 'utf8');

test('the cap is 5000', () => assert.equal(MAX_LINKS, 5000));

test('a WordPress listing: every <a href> in page order; nothing from <link>, script, style or comments', () => {
  assert.deepEqual(extractLinks(fixture('wordpress_listing.html'), 'https://blog.test/page/2/'), [
    'https://blog.test/',
    'https://blog.test/about/',
    'https://blog.test/2024/05/first-post/',
    'https://blog.test/2024/05/first-post/#more-12',
    'https://blog.test/2024/05/second-post/',
    'https://blog.test/',
    'https://blog.test/',
    'https://blog.test/page/3/',
    'https://blog.test/page/3/',
    'https://blog.test/privacy-policy/',
    'mailto:hi@blog.test',
  ]);
});

test('a shop grid: uppercase tags, unquoted and single-quoted values, <base>, entities, a quoted ">"', () => {
  assert.deepEqual(extractLinks(fixture('shop_grid.html'), 'https://shop.test/shoes'), [
    'https://shop.test/catalog/item.php?id=101&color=red',
    'https://shop.test/catalog/item.php?id=102&color=blue',
    'https://shop.test/catalog/item.php?id=103',
    'https://cdn.shop.test/img/1.jpg',
    'javascript:void(0)',
    'https://shop.test/help/',
    'https://shop.test/catalog/item.php?id=104#reviews',
  ]);
});

test('a forum list: attributes over lines, hex and named entities, bad addresses skipped, textarea skipped', () => {
  assert.deepEqual(extractLinks(fixture('forum_list.html'), 'https://forum.test/list'), [
    'https://forum.test/t/how-to-start-1234?page=1',
    'https://forum.test/t/ask-anything-5678',
    'https://forum.test/t/quotes-%22ok%22-9',
    'https://forum.test/t/unicode-%C3%A9t%C3%A9',
  ]);
});

test('a relative <base> resolves against the page; only the first <base> with an href counts', () => {
  const html = '<base target="_blank"><base href="/sub/"><base href="/other/"><a href="x">x</a>';
  assert.deepEqual(extractLinks(html, 'https://a.test/list/page/2/'), ['https://a.test/sub/x']);
});

test('href is found among other attributes but not inside data-href or another value', () => {
  const html = '<a title="href=/nope" data-href="/nope2" href="/yes">a</a><a xhref="/nope3">b</a>';
  assert.deepEqual(extractLinks(html, 'https://a.test/'), ['https://a.test/yes']);
});

test('<abbr>, <area>, <article> and other a-prefixed tags are not links', () => {
  const html = '<abbr href="/1">x</abbr><area href="/2"><article href="/3"></article><a href="/4">ok</a>';
  assert.deepEqual(extractLinks(html, 'https://a.test/'), ['https://a.test/4']);
});

test('an unclosed comment or script hides the rest, as in a browser', () => {
  assert.deepEqual(extractLinks('<a href="/1">1</a><!-- <a href="/2">2</a>', 'https://a.test/'), ['https://a.test/1']);
  assert.deepEqual(extractLinks('<a href="/1">1</a><script> <a href="/2">', 'https://a.test/'), ['https://a.test/1']);
});

test('at most 5000 links, the first ones', () => {
  const html = Array.from({ length: 6000 }, (_, i) => `<a href="/i/${i}">${i}</a>`).join('');
  const links = extractLinks(html, 'https://a.test/');
  assert.equal(links.length, 5000);
  assert.equal(links.at(-1), 'https://a.test/i/4999');
});

test('empty, non-string or junk input gives no links', () => {
  assert.deepEqual(extractLinks('', 'https://a.test/'), []);
  assert.deepEqual(extractLinks(null, 'https://a.test/'), []);
  // An empty href is the page itself, as in a browser (a[href] matches it); the harvest drops it.
  assert.deepEqual(extractLinks('<a href="">empty</a><a href>none</a><a href=   >x</a>', 'https://a.test/'),
    ['https://a.test/', 'https://a.test/', 'https://a.test/']);
  assert.deepEqual(extractLinks('<a title="x href=/nope">t</a>', 'https://a.test/'), []);
});

test('a 2 MB page is read quickly', () => {
  const html = '<div>' + 'filler text <b>bold</b> '.repeat(80_000) + '</div>' +
    Array.from({ length: 3000 }, (_, i) => `<a class="c" href="/i/${i}">${i}</a>`).join('');
  const t0 = performance.now();
  assert.equal(extractLinks(html, 'https://a.test/').length, 3000);
  assert.ok(performance.now() - t0 < 500, `took ${Math.round(performance.now() - t0)} ms`);
});
