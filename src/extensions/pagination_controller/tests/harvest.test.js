// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Subpage Scan spec, contract 3 (collecting) and assumptions 1, 3–6: which links a scanned page adds to the harvest.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { newHarvest, addPage, forget, linkFor, MIN_PAGES_REPEATED } from '../lib/harvest.js';

const PAGES = Array.from({ length: 12 }, (_, i) => (i === 0 ? 'https://test.com/' : `https://test.com/page/${i + 1}/`));
const scan = { pages: PAGES };
const page = (n, links) => ({ pageNumber: n, pageUrl: PAGES[n - 1], links });
const keptUrls = (state) => Object.keys(state.kept).sort();

// Runs the pages through one harvest, in the given order.
function harvestOf(pages, order = pages.map((_, i) => i)) {
  let state = newHarvest(scan);
  for (const i of order) state = addPage(state, pages[i], scan).state;
  return state;
}

test('the 3-page rule is 3', () => assert.equal(MIN_PAGES_REPEATED, 3));

test('same site: www. is ignored, subdomains and other sites are dropped', () => {
  const at = PAGES[1];
  assert.equal(linkFor('https://test.com/a', at, scan), 'https://test.com/a');
  assert.equal(linkFor('https://www.test.com/a', at, scan), 'https://www.test.com/a');
  assert.equal(linkFor('http://test.com/a', at, scan), 'http://test.com/a');
  assert.equal(linkFor('https://shop.test.com/a', at, scan), null);
  assert.equal(linkFor('https://other.com/a', at, scan), null);
  assert.equal(linkFor('https://test.com.evil.com/a', at, scan), null);
});

test('same site also holds when the pages are on www.', () => {
  const s = { pages: ['https://www.test.com/', 'https://www.test.com/page/2/'] };
  assert.equal(linkFor('https://test.com/a', s.pages[1], s), 'https://test.com/a');
});

test('relative links resolve against the page; fragment stripped; query kept; /a and /a/ differ', () => {
  const at = PAGES[1]; // https://test.com/page/2/
  assert.equal(linkFor('post/9', at, scan), 'https://test.com/page/2/post/9');
  assert.equal(linkFor('/a#top', at, scan), 'https://test.com/a');
  assert.equal(linkFor('/a?id=5#x', at, scan), 'https://test.com/a?id=5');
  assert.notEqual(linkFor('/a', at, scan), linkFor('/a/', at, scan));
});

test('not http(s), unparseable, the page itself and the pagination pages are dropped', () => {
  const at = PAGES[1];
  for (const href of ['mailto:a@test.com', 'javascript:void(0)', 'tel:123', 'data:text/html,x', 'http://[bad', '',
    PAGES[1], `${PAGES[1]}#comments`, PAGES[0], PAGES[11]]) {
    assert.equal(linkFor(href, at, scan), null, href);
  }
});

test('a link on 1 or 2 pages is kept, filed under the first page, in found order', () => {
  const state = harvestOf([
    page(1, ['/a', '/b']),
    page(2, ['/c', '/a']),
  ]);
  assert.deepEqual(state.kept['https://test.com/a'], { firstPage: 1, order: 0 });
  assert.deepEqual(state.kept['https://test.com/b'], { firstPage: 1, order: 1 });
  assert.deepEqual(state.kept['https://test.com/c'], { firstPage: 2, order: 0 });
  assert.equal(keptUrls(state).length, 3);
});

test('a link on a 3rd distinct page is removed for good', () => {
  let state = harvestOf([page(1, ['/nav']), page(2, ['/nav'])]);
  const third = addPage(state, page(3, ['/nav', '/post/3']), scan);
  assert.deepEqual(third.removed, ['https://test.com/nav']);
  assert.deepEqual(third.added.map((a) => a.url), ['https://test.com/post/3']);
  state = third.state;
  assert.deepEqual(keptUrls(state), ['https://test.com/post/3']);
  // a 4th page doesn't bring it back
  const fourth = addPage(state, page(4, ['/nav']), scan);
  assert.deepEqual(fourth.added, []);
  assert.deepEqual(fourth.removed, []);
  assert.equal(fourth.state.kept['https://test.com/nav'], undefined);
});

test('repeats on one page count once; that page files it once', () => {
  const r = addPage(newHarvest(scan), page(2, ['/a', '/a', '/a#x', '/a']), scan);
  assert.deepEqual(r.added, [{ url: 'https://test.com/a', firstPage: 2, order: 0 }]);
  const state = harvestOf([page(2, ['/a', '/a', '/a']), page(5, ['/a', '/a'])]);
  assert.deepEqual(keptUrls(state), ['https://test.com/a']);
});

test('the kept set depends only on which pages a link is on, never on the finish order', () => {
  const pages = [
    page(1, ['/nav', '/p1', '/shared']),
    page(2, ['/nav', '/p2', '/shared', '/twice']),
    page(3, ['/nav', '/p3', '/twice']),
    page(4, ['/p4', '/shared']),
  ];
  const expected = ['https://test.com/p1', 'https://test.com/p2', 'https://test.com/p3', 'https://test.com/p4',
    'https://test.com/twice'];
  const permutations = (xs) => (xs.length <= 1 ? [xs]
    : xs.flatMap((x, i) => permutations([...xs.slice(0, i), ...xs.slice(i + 1)]).map((p) => [x, ...p])));
  for (const order of permutations([0, 1, 2, 3])) {
    assert.deepEqual(keptUrls(harvestOf(pages, order)), expected, `order ${order}`);
  }
  // filing follows the finish order
  assert.equal(harvestOf(pages, [2, 1, 0, 3]).kept['https://test.com/twice'].firstPage, 3);
});

test('forget: a deleted address is removed and never comes back', () => {
  let state = harvestOf([page(1, ['/a', '/b'])]);
  state = forget(state, ['https://test.com/a', 'https://test.com/not-there']);
  assert.deepEqual(keptUrls(state), ['https://test.com/b']);
  const r = addPage(state, page(2, ['/a', '/b']), scan);
  assert.deepEqual(r.added, []);
  assert.equal(r.state.kept['https://test.com/a'], undefined);
});

test('state is plain data (storable) and never changed in place', () => {
  const before = harvestOf([page(1, ['/a'])]);
  const copy = structuredClone(before);
  addPage(before, page(2, ['/a', '/b']), scan);
  forget(before, ['https://test.com/a']);
  assert.deepEqual(before, copy);
  assert.deepEqual(JSON.parse(JSON.stringify(before)), before);
});

test('seen-counts are dropped once a link is removed (the state stays small)', () => {
  const state = harvestOf([page(1, ['/nav']), page(2, ['/nav']), page(3, ['/nav'])]);
  assert.equal(state.seen['https://test.com/nav'], undefined);
  assert.equal(state.deleted['https://test.com/nav'], true);
});
