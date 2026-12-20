// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The hubdl-pages protocol (docs/design/controller_protocol.md): message shapes, validation (rules 2–3),
// what counts as a reply (C1 check 2b), and the version pick.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import {
  PROTO, VERSIONS, isOurs, makeMessage, validate, readReply, ok, refuse, pickVersion, makeRunId,
} from '../lib/protocol.js';

const RUN = '20261110-093000-a1b2c3';
const page = (fields = {}) => ({ runId: RUN, pageId: 'p5', ...fields });
const go = (fields = {}) => makeMessage('go', {
  ...page(), tabId: 812, url: 'https://site.example/page/5/', site: 'site.example', page: { index: 5, total: 100 }, ...fields,
});
const code = (message) => validate(message).error?.code;

// Pulls every object literal starting with `{ <key>:` out of the protocol doc's Example block, comments included.
function exampleObjects(key) {
  const doc = readFileSync(new URL('../../../../docs/design/controller_protocol.md', import.meta.url), 'utf8');
  const block = doc.split('## Example')[1].split('```js')[1].split('```')[0]
    .split('\n').map((line) => line.replace(/^\s*\/\/ ?/, '')).join('\n');
  const found = [];
  for (let at = block.indexOf(`{ ${key}:`); at !== -1; at = block.indexOf(`{ ${key}:`, at + 1)) {
    let depth = 0;
    let end = at;
    for (; end < block.length; end++) {
      if (block[end] === '{') depth++;
      if (block[end] === '}' && --depth === 0) break;
    }
    found.push(new Function(`return (${block.slice(at, end + 1)})`)());
  }
  return found;
}

test('every message in the protocol doc\'s example is valid', () => {
  const messages = exampleObjects('proto');
  assert.deepEqual(messages.map((m) => m.type), ['hello', 'go', 'progress', 'done']);
  for (const m of messages) assert.deepEqual(validate(m), { ok: true }, m.type);
});

test('every reply in the protocol doc\'s example counts as a reply', () => {
  const replies = exampleObjects('ok');
  assert.ok(replies.length >= 4);
  for (const r of replies) assert.equal(readReply('go', r).kind, 'ok', JSON.stringify(r));
  assert.deepEqual(readReply('hello', replies[0]),
    { kind: 'ok', v: 1, receiver: { name: 'HubDownload Media Sniffer', version: '1.1.0' } });
});

test('msg builds the envelope', () => {
  assert.deepEqual(makeMessage('status', page()), { proto: PROTO, v: 1, type: 'status', runId: RUN, pageId: 'p5' });
  assert.equal(PROTO, 'hubdl-pages');
  assert.deepEqual(VERSIONS, [1]);
});

test('a message without our proto is not ours', () => {
  assert.equal(isOurs(go()), true);
  for (const m of [undefined, null, 'go', 42, [], {}, { type: 'go' }, { ...go(), proto: 'other' }]) {
    assert.equal(isOurs(m), false, JSON.stringify(m));
  }
});

test('each message type validates its own fields', () => {
  assert.deepEqual(validate(go()), { ok: true });
  assert.deepEqual(validate(makeMessage('status', page())), { ok: true });
  for (const reason of ['timeout', 'stopped', 'tab-closed']) {
    assert.deepEqual(validate(makeMessage('cancel', page({ reason }))), { ok: true });
  }
  assert.deepEqual(validate(makeMessage('progress', page())), { ok: true });
  for (const outcome of ['ok', 'partial', 'failed', 'nothing']) {
    assert.deepEqual(validate(makeMessage('done', page({ outcome }))), { ok: true });
  }
});

test('broken fields are bad_message (rule 2)', () => {
  const broken = [
    go({ runId: '2026-11-10' }), go({ runId: undefined }), go({ pageId: 'page5' }), go({ pageId: 'p123456' }),
    go({ tabId: -1 }), go({ tabId: 1.5 }), go({ tabId: '812' }),
    go({ url: 'ftp://site.example/' }), go({ url: 'javascript:alert(1)' }), go({ url: 'not a url' }),
    go({ url: `https://site.example/${'a'.repeat(2048)}` }),
    go({ site: '' }), go({ site: 42 }), go({ page: { index: 0, total: 1 } }), go({ page: { index: 6, total: 5 } }),
    go({ page: undefined }),
    makeMessage('cancel', page({ reason: 'bored' })), makeMessage('cancel', page()),
    makeMessage('done', page({ outcome: 'great' })), makeMessage('done', page({ outcome: 'ok', message: 'x'.repeat(201) })),
    makeMessage('progress', page({ message: 42 })),
    makeMessage('hello', { versions: [], controller: { name: 'A', version: '1' } }),
    makeMessage('hello', { versions: [1.5], controller: { name: 'A', version: '1' } }),
    makeMessage('hello', { versions: [1] }),
    { proto: PROTO, type: 'status', ...page() }, // no v
  ];
  for (const m of broken) assert.equal(code(m), 'bad_message', JSON.stringify(m));
});

test('a message is at most 200 characters of message and keeps working with extra fields (rule 3)', () => {
  assert.deepEqual(validate(makeMessage('done', page({ outcome: 'ok', message: 'x'.repeat(200) }))), { ok: true });
  assert.deepEqual(validate(go({ priority: 'high', extra: { a: 1 } })), { ok: true });
});

test('an unknown type is unknown_type, an unknown version unsupported_version', () => {
  assert.equal(code(makeMessage('fetch', page())), 'unknown_type');
  assert.equal(code({ ...go(), v: 2 }), 'unsupported_version');
  // hello negotiates, so its envelope version doesn't decide anything
  assert.deepEqual(validate({ ...makeMessage('hello', { versions: [1, 2], controller: { name: 'A', version: '1' } }), v: 2 }), { ok: true });
});

test('validate refuses what isn\'t ours', () => {
  assert.equal(code({ type: 'go' }), 'bad_message');
  assert.equal(code(undefined), 'bad_message');
});

test('only an object with a boolean ok is a reply (C1 check 2b)', () => {
  for (const r of [undefined, null, 'ok', true, {}, { ok: 'yes' }, []]) {
    assert.deepEqual(readReply('go', r), { kind: 'none' }, JSON.stringify(r));
  }
  assert.deepEqual(readReply('go', ok()), { kind: 'ok' });
  assert.deepEqual(readReply('go', refuse('busy', 'at its limit')),
    { kind: 'error', code: 'busy', message: 'at its limit' });
  assert.deepEqual(readReply('cancel', { ok: false }), { kind: 'error', code: 'bad_message', message: '' });
});

test('hello and status replies are read field by field', () => {
  assert.deepEqual(readReply('hello', ok({ v: 1, receiver: { name: 'B', version: '1.1.0' } })),
    { kind: 'ok', v: 1, receiver: { name: 'B', version: '1.1.0' } });
  assert.deepEqual(readReply('hello', ok({ v: 7, receiver: { name: 'B', version: '1' } })), { kind: 'none' });
  assert.deepEqual(readReply('hello', ok({ v: 1 })), { kind: 'none' });

  assert.deepEqual(readReply('status', ok({ state: 'working' })), { kind: 'ok', state: 'working' });
  assert.deepEqual(readReply('status', ok({ state: 'unknown' })), { kind: 'ok', state: 'unknown' });
  assert.deepEqual(readReply('status', ok({ state: 'done', outcome: 'partial', message: '3 of 4' })),
    { kind: 'ok', state: 'done', outcome: 'partial', message: '3 of 4' });
  assert.deepEqual(readReply('status', ok({ state: 'done' })), { kind: 'none' });
  assert.deepEqual(readReply('status', ok({ state: 'sleeping' })), { kind: 'none' });
});

test('refuse and ok build replies', () => {
  assert.deepEqual(ok(), { ok: true });
  assert.deepEqual(ok({ state: 'working' }), { ok: true, state: 'working' });
  assert.deepEqual(refuse('unknown_page', 'too late'), { ok: false, error: { code: 'unknown_page', message: 'too late' } });
});

test('pickVersion takes the highest version both speak', () => {
  assert.equal(pickVersion([1]), 1);
  assert.equal(pickVersion([1, 2, 3]), 1);
  assert.equal(pickVersion([2, 1], [1, 2]), 2);
  assert.equal(pickVersion([2, 3]), null);
  assert.equal(pickVersion([]), null);
});

test('makeRunId is UTC time plus 6 hex digits, and validates', () => {
  const id = makeRunId(new Date(Date.UTC(2026, 10, 10, 9, 30, 0)), 'a1b2c3');
  assert.equal(id, '20261110-093000-a1b2c3');
  assert.match(makeRunId(), /^\d{8}-\d{6}-[0-9a-f]{6}$/);
  assert.deepEqual(validate(makeMessage('status', { runId: makeRunId(), pageId: 'p1' })), { ok: true });
});
