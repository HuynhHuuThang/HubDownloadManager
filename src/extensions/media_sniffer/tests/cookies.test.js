// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { cookieHeader, cookiesFor } from '../lib/cookies.js';

test('cookies join as one header, longer paths first', () => {
  assert.equal(cookieHeader([
    { name: 'a', value: '1', path: '/' },
    { name: 'b', value: '2', path: '/videos/' },
    { name: '', value: 'bare', path: '/' },
    { name: 'c', value: 'x=y', path: '/' },
  ]), 'b=2; a=1; bare; c=x=y');
  assert.equal(cookieHeader([]), '');
  assert.equal(cookieHeader(undefined), '');
});

test('cookiesFor asks Chrome for exactly that URL', async () => {
  const asked = [];
  const getAll = async (query) => {
    asked.push(query);
    return [{ name: 'demo_session', value: 'letmein', path: '/' }];
  };
  const url = 'https://a.example/v/clip.mp4?sig=abc%2F';
  assert.deepEqual(await cookiesFor(url, getAll), { cookie: 'demo_session=letmein' });
  assert.deepEqual(asked, [{ url }], 'the URL goes to Chrome as given');
});

test('a site with no cookies answers an empty header, not an error', async () => {
  assert.deepEqual(await cookiesFor('http://127.0.0.1:8000/a.mp4', async () => []), { cookie: '' });
});

test('addresses Chrome would not send cookies to are refused without asking', async () => {
  let asked = 0;
  const getAll = async () => { asked++; return [{ name: 'x', value: 'secret' }]; };
  for (const url of ['blob:https://a.example/1', 'file:///C:/a.mp4', 'not a url', undefined]) {
    const answer = await cookiesFor(url, getAll);
    assert.equal(answer.cookie, '', String(url));
    assert.ok(answer.error, String(url));
  }
  assert.equal(asked, 0);
});

test('a failing Chrome call becomes an error, with no cookie in it', async () => {
  const answer = await cookiesFor('https://a.example/a.mp4', async () => { throw new Error('No host permissions for cookies'); });
  assert.deepEqual(answer, { cookie: '', error: "Chrome couldn't read the cookies: No host permissions for cookies" });
});
