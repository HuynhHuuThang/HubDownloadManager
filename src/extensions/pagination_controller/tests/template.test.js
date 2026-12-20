// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Spec contract 1 (finding the pages) and contract 2 (the page list): template inference from a raw scan,
// page addresses, the page range and the selection field.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import {
  inferTemplate, pageUrl, expandPages, parseSelection, formatSelection, checkTemplate, pickPages,
  shortSelection, MAX_PAGES,
} from '../lib/template.js';

const dir = new URL('./fixtures/', import.meta.url);
const fixtures = readdirSync(dir).filter((f) => f.endsWith('.json'));

test('there is a fixture for every format in the spec\'s testing table', () => {
  assert.ok(fixtures.length >= 15, `${fixtures.length} fixtures`);
});

for (const file of fixtures) {
  const { about, scan, expect } = JSON.parse(readFileSync(new URL(file, dir), 'utf8'));
  test(`fixture ${file}: ${about}`, () => {
    assert.deepEqual(inferTemplate(scan), expect);
  });
}

test('a found template passes checkTemplate, and rebuilds the address of every page-number link', () => {
  for (const file of fixtures) {
    const { scan, expect } = JSON.parse(readFileSync(new URL(file, dir), 'utf8'));
    if (!expect.template) continue;
    assert.equal(checkTemplate(expect.template), undefined, file);
    if (expect.source !== 'pager') continue;
    const origin = new URL(scan.url).origin;
    const numbered = scan.anchors.filter((a) => /^\d+$/.test(a.text) && Number(a.text) > 1
      && new URL(a.href, scan.url).origin === origin);
    const inPager = numbered.filter((a) => a.inPager);
    for (const a of inPager.length ? inPager : numbered) {
      const href = new URL(a.href, scan.url);
      href.hash = '';
      assert.equal(pageUrl(expect, Number(a.text)), href.href, `${file}: link ${a.text}`);
    }
  }
});

test('one number link is enough when its place in the address is clear', () => {
  const scan = {
    url: 'https://small.example.com/', relNext: null, relPrev: null,
    anchors: [{ href: 'https://small.example.com/page/2/', text: '2', inPager: true }],
  };
  assert.deepEqual(inferTemplate(scan), {
    template: 'https://small.example.com/page/{n}/', base: 1, step: 1, from: 1, to: 2,
    page1Url: 'https://small.example.com/', source: 'pager',
  });
});

test('a scan that is missing pieces gives "none" instead of throwing', () => {
  for (const scan of [undefined, null, {}, { url: 'not a url' }, { url: 'https://a.example/', anchors: 'x' },
    { url: 'https://a.example/', anchors: [null, { href: 42 }, { href: 'mailto:x@a.example', text: '2' }] }]) {
    assert.equal(inferTemplate(scan).source, 'none', JSON.stringify(scan));
  }
});

test('pageUrl: page 1 uses page1Url, the others the template', () => {
  const site = { template: 'https://site.example/page/{n}/', base: 1, step: 1, page1Url: 'https://site.example/' };
  assert.equal(pageUrl(site, 1), 'https://site.example/');
  assert.equal(pageUrl(site, 2), 'https://site.example/page/2/');
  assert.equal(pageUrl(site, 100), 'https://site.example/page/100/');
  assert.equal(pageUrl({ ...site, page1Url: '' }, 1), 'https://site.example/page/1/');
});

test('pageUrl: offsets count from base in steps', () => {
  const site = { template: 'https://s.example/r?q=a&start={n}', base: 0, step: 20, page1Url: '' };
  assert.equal(pageUrl(site, 1), 'https://s.example/r?q=a&start=0');
  assert.equal(pageUrl(site, 2), 'https://s.example/r?q=a&start=20');
  assert.equal(pageUrl(site, 10), 'https://s.example/r?q=a&start=180');
});

test('checkTemplate wants exactly one {n} in an http(s) address', () => {
  assert.equal(checkTemplate('https://site.com/list?page={n}'), undefined);
  assert.equal(checkTemplate('http://127.0.0.1:8765/pages/page/{n}/'), undefined);
  for (const bad of ['', 'https://site.com/list', 'https://site.com/{n}/{n}', 'ftp://site.com/{n}',
    '/page/{n}/', 'javascript:{n}', `https://site.com/${'a'.repeat(2048)}{n}`, 42, undefined]) {
    assert.equal(typeof checkTemplate(bad), 'string', JSON.stringify(bad));
  }
});

test('expandPages lists from..to, at most MAX_PAGES', () => {
  assert.equal(MAX_PAGES, 10000);
  assert.deepEqual(expandPages(3, 7), { pages: [3, 4, 5, 6, 7] });
  assert.deepEqual(expandPages(1, 1), { pages: [1] });
  assert.equal(expandPages(1, 10000).pages.length, 10000);
  for (const [from, to] of [[0, 5], [5, 3], [1, 10001], [1.5, 3], ['1', 3], [1, null]]) {
    assert.equal(typeof expandPages(from, to).error, 'string', `${from}..${to}`);
  }
});

test('parseSelection reads ranges and single pages, sorted, without repeats', () => {
  assert.deepEqual(parseSelection('5-20, 31, 40-45', 1, 100),
    { pages: [5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 31, 40, 41, 42, 43, 44, 45] });
  assert.deepEqual(parseSelection('3, 1-2, 2', 1, 10), { pages: [1, 2, 3] });
  assert.deepEqual(parseSelection('7 - 5', 1, 10), { pages: [5, 6, 7] });     // reversed range
  assert.deepEqual(parseSelection(' 4 ;6', 1, 10), { pages: [4, 6] });          // spaces and semicolons
  assert.deepEqual(parseSelection('1–3', 1, 10), { pages: [1, 2, 3] });         // an en dash, as some keyboards type
});

test('parseSelection says what it couldn\'t read', () => {
  assert.match(parseSelection('', 1, 10).error, /nothing/);
  assert.match(parseSelection('abc', 1, 10).error, /abc/);
  assert.match(parseSelection('5-', 1, 10).error, /5-/);
  assert.match(parseSelection('120', 1, 100).error, /120.*1–100/);
  assert.match(parseSelection('0-3', 1, 100).error, /0/);
});

test('formatSelection writes the pages back as short ranges, and parseSelection reads them again', () => {
  assert.equal(formatSelection([5, 6, 7, 31]), '5-7, 31');
  assert.equal(formatSelection([31, 5, 7, 6, 6]), '5-7, 31');
  assert.equal(formatSelection([1]), '1');
  assert.equal(formatSelection([1, 3, 5]), '1, 3, 5');
  assert.equal(formatSelection([2, 3]), '2-3');
  assert.equal(formatSelection([]), '');
  const pages = [1, 2, 3, 7, 9, 10, 11, 40, 99, 100];
  assert.deepEqual(parseSelection(formatSelection(pages), 1, 100), { pages });
});

test('pickPages: the whole range, narrowed to only, without the pages in skip', () => {
  assert.deepEqual(pickPages({ from: 1, to: 5 }), { pages: [1, 2, 3, 4, 5], total: 5 });
  assert.deepEqual(pickPages({ from: 1, to: 5, only: ' ', skip: '' }), { pages: [1, 2, 3, 4, 5], total: 5 });
  assert.deepEqual(pickPages({ from: 1, to: 10, only: '7, 3-5' }), { pages: [3, 4, 5, 7], total: 10 });
  assert.deepEqual(pickPages({ from: 1, to: 6, skip: '2, 4-5' }), { pages: [1, 3, 6], total: 6 });
  assert.deepEqual(pickPages({ from: 1, to: 10, only: '3-7', skip: '5' }), { pages: [3, 4, 6, 7], total: 10 });
});

test('pickPages: a skipped page outside the range changes nothing (the range may have shrunk since)', () => {
  assert.deepEqual(pickPages({ from: 1, to: 3, skip: '200-250' }), { pages: [1, 2, 3], total: 3 });
});

test('pickPages says which field is wrong', () => {
  assert.equal(pickPages({ from: 5, to: 1 }).field, 'range');
  assert.equal(pickPages({ from: 1, to: null }).field, 'range');
  assert.equal(pickPages({ from: 1, to: 10, only: '3-12' }).field, 'only');
  assert.match(pickPages({ from: 1, to: 10, only: '3-12' }).error, /page 12 is outside 1–10/);
  assert.equal(pickPages({ from: 1, to: 10, skip: 'abc' }).field, 'skip');
  assert.equal(pickPages({ from: 1, to: 10, skip: '1-10' }).field, 'skip'); // nothing left
});

test('pickPages copes with the largest range', () => {
  const picked = pickPages({ from: 1, to: MAX_PAGES, skip: '13, 200-250' });
  assert.equal(picked.pages.length, MAX_PAGES - 52);
  assert.equal(picked.total, MAX_PAGES);
});

test('shortSelection shows the first ranges and counts the rest', () => {
  assert.equal(shortSelection([1, 2, 3, 7], 4), '1-3, 7');
  assert.equal(shortSelection([1, 3, 5, 7, 9], 3), '1, 3, 5 and 2 more');
  assert.equal(shortSelection([], 3), '');
});
