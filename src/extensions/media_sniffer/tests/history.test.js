// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { addEvents, HISTORY_MAX, markAddress, shortenAddress, shortenText } from '../lib/history.js';

test('an address keeps its site and file name only', () => {
  assert.equal(shortenAddress('https://user:pass@cdn.example:8443/key-123/hd/clip.mp4?token=SECRET#t=5'), 'https://cdn.example:8443/…/clip.mp4');
  assert.equal(shortenAddress('https://a.example/watch?v=1'), 'https://a.example/watch');
  assert.equal(shortenAddress('https://a.example/'), 'https://a.example/');
  assert.equal(shortenAddress('https://a.example/folder/page/'), 'https://a.example/…/page');
  assert.equal(shortenAddress(`https://a.example/${'x'.repeat(500)}`).length, 'https://a.example/'.length + 61);
  assert.equal(shortenAddress('blob:https://a.example/0f3c-11'), 'blob: of https://a.example');
  assert.equal(shortenAddress('blob:null/0f3c-11'), 'blob: of this page');
  assert.equal(shortenAddress('data:video/mp4;base64,SECRET'), '(a data: address)');
  assert.equal(shortenAddress('file:///C:/private/a.mp4'), '(a file: address)');
  assert.equal(shortenAddress('no address'), '(not an address)');
  assert.equal(shortenAddress(undefined), '');
});

test('addresses that look the same when shortened have different marks', () => {
  const mark = markAddress('https://cdn.example/videoplayback?id=1');
  assert.match(mark, /^[0-9a-f]{8}$/);
  assert.notEqual(mark, markAddress('https://cdn.example/videoplayback?id=2'));
  assert.equal(mark, markAddress('https://cdn.example/videoplayback?id=1#t=10'), 'the part after # is the same file');
  assert.equal(markAddress(''), '');
});

test('a message keeps its words, not the keys in its addresses', () => {
  assert.equal(shortenText('GET https://cdn.example/k/a.ts?sig=SECRET answered 403'), 'GET https://cdn.example/…/a.ts answered 403');
  assert.equal(shortenText('open C:\\Users\\someone\\Videos\\a.mp4: denied'), 'open C:\\Users\\…\\Videos\\a.mp4: denied');
  assert.equal(shortenText('x'.repeat(1000)).length, 301);
  assert.equal(shortenText(undefined), '');
});

const judged = (facts = {}) => ({ at: 1, event: 'player', frame: 'D1', player: 1, button: true, reason: 'file', mark: 'aa', width: 560, ...facts });

test('a player judged as before is no news; another answer, reason or address is', () => {
  const first = addEvents(undefined, [judged()]);
  assert.equal(first.events.length, 1);
  assert.equal(addEvents(first, [judged({ at: 2, width: 600 })]), first, 'the same object: nothing to write');
  assert.equal(addEvents(undefined, []), undefined);
  let history = first;
  for (const facts of [{ button: false, reason: 'too-small' }, { button: false, reason: 'load-error' }, {}, { mark: 'bb' }, { mark: 'bb', player: 2 }, { mark: 'bb', frame: 'D2' }]) {
    const next = addEvents(history, [judged(facts)]);
    assert.equal(next.events.length, history.events.length + 1, JSON.stringify(facts));
    history = next;
  }
});

test('two clicks are two events, and the oldest go first', () => {
  const clicks = Array.from({ length: HISTORY_MAX + 5 }, (_, at) => ({ at, event: 'click', frame: 'D1', player: 1 }));
  const history = addEvents(addEvents(undefined, clicks), [{ at: 999, event: 'page' }]);
  assert.equal(history.events.length, HISTORY_MAX);
  assert.equal(history.dropped, 6);
  assert.equal(history.events[0].at, 6);
  assert.equal(history.events.at(-1).at, 999);
});
