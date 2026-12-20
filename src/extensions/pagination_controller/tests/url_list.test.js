// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Reading a pasted URL list (docs/spec/url_list.md, contract 2).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  parseUrlList, listLine, skippedLines, tooManyMessage, listSite, MAX_LIST, SHOWN_SKIPPED,
} from '../lib/url_list.js';

const DEMO = 'http://127.0.0.1:8765/pages/';

test('the limits', () => {
  assert.equal(MAX_LIST, 5000);
  assert.equal(SHOWN_SKIPPED, 10);
});

test('one address per line, in order, numbered as the box shows them; blank lines and spaces ignored', () => {
  const text = `${DEMO}post/1/\n\n   ${DEMO}post/2/   \r\n\t\n${DEMO}post/3/\r\n`;
  assert.deepEqual(parseUrlList(text), {
    urls: [{ line: 1, url: `${DEMO}post/1/` }, { line: 3, url: `${DEMO}post/2/` }, { line: 5, url: `${DEMO}post/3/` }],
    skipped: [],
    tooMany: false,
  });
});

test('only http and https addresses; anything else is skipped with its line', () => {
  const text = ['hello', 'https://a.com/x', 'ftp://a.com/f', 'javascript:alert(1)', 'a.com/no-scheme', 'mailto:me@a.com',
    'http://', 'HTTP://B.org/Y?q=1#top'].join('\n');
  const { urls, skipped } = parseUrlList(text);
  assert.deepEqual(urls, [{ line: 2, url: 'https://a.com/x' }, { line: 8, url: 'http://b.org/Y?q=1#top' }],
    'kept as the browser writes them: host lower-cased, path, query and fragment as typed');
  assert.deepEqual(skipped.map((s) => s.line), [1, 3, 4, 5, 6, 7]);
  assert.ok(skipped.every((s) => s.reason === 'not a web address'));
});

test('a repeat is the same address as the browser writes it; the first stays, later ones name it', () => {
  const text = ['https://a.com/x', 'https://b.com/', 'HTTPS://A.COM/x', 'https://a.com/x', 'https://a.com/X', 'https://a.com:443/x'].join('\n');
  const { urls, skipped } = parseUrlList(text);
  assert.deepEqual(urls.map((u) => u.url), ['https://a.com/x', 'https://b.com/', 'https://a.com/X'], 'paths are case-sensitive');
  assert.deepEqual(skipped, [
    { line: 3, reason: 'repeat of line 1' },
    { line: 4, reason: 'repeat of line 1' },
    { line: 6, reason: 'repeat of line 1' },
  ]);
});

test('empty or non-text input is an empty list', () => {
  for (const input of ['', '\n\n  \n', undefined, null, 42]) {
    assert.deepEqual(parseUrlList(input), { urls: [], skipped: [], tooMany: false });
  }
});

test('5,000 addresses are fine; 5,001 are too many, and the message gives the count', () => {
  const list = (n) => Array.from({ length: n }, (_, i) => `https://a.com/${i}`).join('\n');
  assert.equal(parseUrlList(list(5000)).tooMany, false);
  const over = parseUrlList(list(6120));
  assert.equal(over.tooMany, true);
  assert.equal(over.urls.length, 6120);
  assert.equal(tooManyMessage(over.urls.length), 'A list can hold at most 5,000 addresses (this one has 6,120).');
});

test('the line under the box, and the skipped lines under it', () => {
  assert.equal(listLine(parseUrlList('')), 'No address yet');
  assert.equal(listLine(parseUrlList('https://a.com/')), '1 address');
  const result = parseUrlList(`https://a.com/1\nhello\nhttps://a.com/2\nhttps://a.com/1`);
  assert.equal(listLine(result), '2 addresses · 2 skipped');
  assert.deepEqual(skippedLines(result.skipped), ['line 2: not a web address', 'line 4: repeat of line 1']);
  assert.equal(listLine(parseUrlList('nope')), 'No address yet · 1 skipped');
  const many = parseUrlList(Array.from({ length: 17 }, (_, i) => `bad ${i}`).join('\n'));
  assert.deepEqual(skippedLines(many.skipped).slice(-2), ['line 10: not a web address', 'and 7 more']);
  assert.equal(skippedLines(many.skipped).length, 11);
});

test('a list run\'s site: the host when there is one, else how many', () => {
  assert.equal(listSite(parseUrlList(`${DEMO}post/1/\n${DEMO}post/2/`).urls), '127.0.0.1:8765');
  assert.equal(listSite(parseUrlList(`${DEMO}post/1/\nhttp://localhost:8765/pages/post/2/\nhttps://a.com/`).urls), 'list · 3 sites');
});
