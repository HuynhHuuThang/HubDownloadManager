// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import test from 'node:test';
import assert from 'node:assert/strict';
import { logRows, idsOf, checkEdit, deleteQuestion, clearQuestion, importMessage, exportMessage, downloadMessage } from '../review_rows.js';

// Entries as GET /log gives them.
const entries = [
  { id: 'a1a1a1a1a1a1a1a1', url: 'http://127.0.0.1:8765/auth/clip.mp4', page: 'http://127.0.0.1:8765/auth/', kind: 'media', hasAuthorization: true, capturedAt: '2026-11-14T10:00:00Z' },
  { id: 'b2b2b2b2b2b2b2b2', url: 'http://cdn.example/v.mp4?Expires=1', kind: 'media', fileName: 'mine.mp4', folder: 'films', size: 2 * 1024 * 1024 },
  { id: 'c3c3c3c3c3c3c3c3', url: 'http://127.0.0.1:8765/streams/hls/master.m3u8', kind: 'playlist', tag: 'HLS' },
];

test("rows are v1's, with the id, the token mark, and re-capture only where the engine said so", () => {
  const rows = logRows(entries, new Set(), new Date('2026-11-14T12:00:00Z'));
  assert.deepEqual(rows.map(r => [r.id, r.name, r.site, r.type, r.token, r.recapture]), [
    ['a1a1a1a1a1a1a1a1', 'clip.mp4', '127.0.0.1:8765', 'video', true, false],
    ['b2b2b2b2b2b2b2b2', 'mine.mp4', 'cdn.example', 'video', false, false],
    ['c3c3c3c3c3c3c3c3', 'master.m3u8', '127.0.0.1:8765', 'playlist', false, false],
  ]);
  assert.equal(rows[1].folder, 'films');
  assert.equal(rows[1].size, 2 * 1024 * 1024);
  assert.equal(rows[2].tag, 'HLS');
  // A token entry isn't "re-capture needed" just because the app can't see Chrome's memory.
  assert.equal(logRows(entries, new Set(['a1a1a1a1a1a1a1a1']))[0].recapture, true);
  assert.equal(logRows([]).length, 0);
});

test('the selected rows give their ids, in table order', () => {
  const rows = logRows(entries);
  assert.deepEqual(idsOf(rows, new Set([entries[2].url, entries[0].url])), ['a1a1a1a1a1a1a1a1', 'c3c3c3c3c3c3c3c3']);
  assert.deepEqual(idsOf(rows, new Set(['http://gone/'])), []);
});

test('questions', () => {
  assert.equal(deleteQuestion(1), "Delete 1 item from the log? This can't be undone.");
  assert.equal(clearQuestion(12), "Delete all 12 logged items? This can't be undone.");
});

test('import says what it added, and lists problems', () => {
  const ok = importMessage({ file: 'list.json', added: 2, already: 1, credentialsLeftOut: 1, problems: [] });
  assert.equal(ok.text, 'Imported list.json: 2 new, 1 already in the log, cookies left out for 1 item (Chrome gives them when downloading).');
  assert.equal(ok.tone, 'good');
  const warned = importMessage({ file: 'w.json', added: 1, problems: [{ item: 0, field: 'size', severity: 'warning', message: 'ignored' }] });
  assert.match(warned.text, /Warnings:$/);
  assert.deepEqual(warned.lines, ['warning items[0].size: ignored']);
  const refused = importMessage({ file: 'bad.json', refused: '1 error in the list', problems: [{ item: 0, field: 'url', severity: 'error', message: 'not http' }] });
  assert.equal(refused.text, "bad.json wasn't imported: 1 error.");
  assert.equal(refused.tone, 'bad');
  assert.deepEqual(refused.lines, ['error   items[0].url: not http']);
  assert.equal(importMessage({ file: 'x.json', refused: 'not JSON', problems: [] }).text, "x.json wasn't imported: not JSON.");
});

test('export says where, warns about credentials, and names what went without a token', () => {
  const plain = exportMessage({ count: 3, path: 'C:\\d\\l.json', recapture: [] }, false);
  assert.equal(plain.text, 'Exported 3 items to C:\\d\\l.json.');
  assert.equal(plain.tone, 'good');
  const creds = exportMessage({ count: 1, path: 'C:\\d\\c.json', recapture: [] }, true);
  assert.match(creds.text, /with credentials: keep it private\.$/);
  assert.equal(creds.tone, 'bad');
  const missing = exportMessage({ count: 2, path: 'p', recapture: ['a1a1a1a1a1a1a1a1'] }, true);
  assert.match(missing.text, /1 item went without a login token: Chrome no longer has it\. Open its page in Chrome again/);
});

test('download names the batch, and what downloads without a token', () => {
  const ok = downloadMessage({ batchId: '20261114-1', files: 2, recapture: [], warnings: [] });
  assert.equal(ok.text, 'Added 2 files as batch 20261114-1. Follow it in All Downloads.');
  assert.equal(ok.tone, 'good');
  const missing = downloadMessage({ batchId: 'b', files: 3, recapture: ['x', 'y'], warnings: [] });
  assert.match(missing.text, /2 items will download without a login token.*Open their pages/);
  assert.equal(missing.tone, 'bad');
});

test('a box is checked as it is typed: wrong text says why, right text clears it', () => {
  assert.deepEqual(checkEdit('folder', '../outside'), { error: 'folder: no ".." in it' });
  assert.deepEqual(checkEdit('folder', '..'), { error: 'folder: no ".." in it' });
  assert.deepEqual(checkEdit('folder', 'scan/test'), { value: 'scan/test' });
  assert.deepEqual(checkEdit('folder', 'C:/x'), { error: 'folder: no drive letter: a folder inside the download folder' });
  assert.deepEqual(checkEdit('fileName', 'a/b.mp4'), { error: 'name: a name, not a path: put subfolders in the folder' });
  assert.deepEqual(checkEdit('fileName', '  first.mp4 '), { value: 'first.mp4' });
  assert.deepEqual(checkEdit('fileName', ''), { value: '' }); // empty: the name from the address
});
