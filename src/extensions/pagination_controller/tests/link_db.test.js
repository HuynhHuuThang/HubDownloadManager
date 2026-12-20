// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// Subpage Scan spec, contract 4 (the link log in IndexedDB) and the reads the links page needs (contract 5),
// against the in-memory fake in helpers/fake_indexed_db.js. The real IndexedDB is exercised in Chrome by S6 and S11.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { makeFakeIndexedDB, FakeKeyRange, compareKeys } from './helpers/fake_indexed_db.js';
import { openLinkDb, DB_NAME } from '../lib/link_db.js';
import { newHarvest, addPage } from '../lib/harvest.js';

const T0 = Date.UTC(2026, 10, 22, 9, 0, 0);
const PAGES = Array.from({ length: 12 }, (_, i) => `https://test.com/page/${i + 1}/`);
const scan = { pages: PAGES };

async function setup() {
  const indexedDB = makeFakeIndexedDB();
  const db = await openLinkDb({ indexedDB, IDBKeyRange: FakeKeyRange });
  return { indexedDB, db };
}

function harvestInfo(harvestId, startedAt = T0) {
  return { harvestId, site: 'test.com', rootUrl: PAGES[0], template: 'https://test.com/page/{n}/', pages: [1, 2, 3],
    mode: 'tab', startedAt };
}

// Scans pages into the db the way background.js will: harvest.addPage, then one applyPage per page.
async function scanInto(db, harvestId, pages) {
  for (const [n, links] of pages) {
    const state = await db.getScanState(harvestId);
    const r = addPage(state, { pageNumber: n, pageUrl: PAGES[n - 1], links }, scan);
    await db.applyPage(harvestId, { added: r.added, removed: r.removed, state: r.state, now: T0 + n });
  }
}

test('the fake orders keys as IndexedDB does', () => {
  assert.ok(compareKeys(5, 'a') < 0);
  assert.ok(compareKeys('z', []) < 0);
  assert.ok(compareKeys(['h', 1], ['h', 1, 0]) < 0);
  assert.ok(compareKeys(['h', 2, 0], ['h', 10, 0]) < 0);
  assert.equal(DB_NAME, 'subpages');
});

test('a new harvest is listed with zero counts and an empty scan state', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  const [h] = await db.listHarvests();
  assert.equal(h.harvestId, 'h1');
  assert.equal(h.state, 'scanning');
  assert.deepEqual(h.counts, { kept: 0, removedAsRepeated: 0, pagesScanned: 0, pagesFailed: 0 });
  assert.deepEqual(await db.getScanState('h1'), newHarvest());
});

test('applyPage stores the kept links by page, removes repeated ones, and counts', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [
    [1, ['/nav', '/p1a', '/p1b']],
    [2, ['/nav', '/p2a']],
    [3, ['/nav', '/p3a', '/p1a']],
  ]);
  const h = await db.getHarvest('h1');
  assert.deepEqual(h.counts, { kept: 4, removedAsRepeated: 1, pagesScanned: 3, pagesFailed: 0 });
  assert.deepEqual(await db.pageGroups('h1'), [{ page: 1, count: 2 }, { page: 2, count: 1 }, { page: 3, count: 1 }]);
  assert.deepEqual((await db.linksOfPage('h1', 1)).map((l) => l.url), ['https://test.com/p1a', 'https://test.com/p1b']);
  assert.deepEqual((await db.linksOfPage('h1', 3)).map((l) => l.url), ['https://test.com/p3a']);
});

test('applyPage is all-or-nothing: a failed write leaves the harvest as it was', async () => {
  const { indexedDB, db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [[1, ['/a']]]);
  const before = { links: indexedDB.dump('subpages', 'links'), harvests: indexedDB.dump('subpages', 'harvests'),
    scanState: indexedDB.dump('subpages', 'scanState') };
  indexedDB.failNext('harvests', 'put'); // the counts update, the last write of the page
  await assert.rejects(scanInto(db, 'h1', [[2, ['/b', '/c']]]));
  assert.deepEqual(indexedDB.dump('subpages', 'links'), before.links);
  assert.deepEqual(indexedDB.dump('subpages', 'harvests'), before.harvests);
  assert.deepEqual(indexedDB.dump('subpages', 'scanState'), before.scanState);
});

test('paged reads: offset and limit, in found order', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [[1, Array.from({ length: 450 }, (_, i) => `/p/${i}`)]]);
  const first = await db.linksOfPage('h1', 1, { limit: 200 });
  const third = await db.linksOfPage('h1', 1, { offset: 400, limit: 200 });
  assert.equal(first.length, 200);
  assert.equal(first[0].url, 'https://test.com/p/0');
  assert.equal(third.length, 50);
  assert.equal(third.at(-1).url, 'https://test.com/p/449');
});

test('the filter is case-insensitive "contains", for groups, rows and matching (spec #4, 1,000 links)', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  const links = (n) => Array.from({ length: 500 }, (_, i) => (i % 5 === 0 ? `/Post/${n}-${i}` : `/tag/${n}-${i}`));
  await scanInto(db, 'h1', [[1, links(1)], [2, links(2)]]);
  assert.deepEqual(await db.pageGroups('h1', 'post/'), [{ page: 1, count: 100 }, { page: 2, count: 100 }]);
  const rows = await db.linksOfPage('h1', 2, { filter: 'POST/', limit: 10 });
  assert.equal(rows.length, 10);
  assert.ok(rows.every((r) => r.url.includes('/Post/')));
  // matching covers rows never drawn: all 200, across both pages, in log order (page, then found order)
  const all = await db.matching('h1', 'post/');
  assert.equal(all.length, 200);
  assert.equal(all[0], 'https://test.com/Post/1-0');
  assert.equal(all.at(-1), 'https://test.com/Post/2-495');
  assert.equal((await db.matching('h1', '')).length, 1000);
});

test('deleteLinks removes them, updates the count, and (while scanning) keeps them from coming back', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [[1, ['/a', '/b', '/c']]]);
  assert.equal(await db.deleteLinks('h1', ['https://test.com/a', 'https://test.com/b', 'https://test.com/nope']), 2);
  assert.equal((await db.getHarvest('h1')).counts.kept, 1);
  await scanInto(db, 'h1', [[2, ['/a', '/d']]]);
  assert.deepEqual(await db.matching('h1', ''), ['https://test.com/c', 'https://test.com/d']);
});

test('ending a harvest drops its scan state; deleting after that still works', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [[1, ['/a', '/b']]]);
  await db.pageFailed('h1');
  await db.setHarvestState('h1', 'done', T0 + 99);
  const h = await db.getHarvest('h1');
  assert.equal(h.state, 'done');
  assert.equal(h.endedAt, T0 + 99);
  assert.equal(h.counts.pagesFailed, 1);
  assert.equal(await db.getScanState('h1'), undefined);
  assert.equal(await db.deleteLinks('h1', ['https://test.com/a']), 1);
  assert.equal((await db.getHarvest('h1')).counts.kept, 1);
});

test('setHarvestState can set the failed-page count with the state', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await db.setHarvestState('h1', 'scanning', T0, { pagesFailed: 2 });
  assert.equal((await db.getHarvest('h1')).counts.pagesFailed, 2);
  await db.setHarvestState('h1', 'paused', T0);
  assert.equal((await db.getHarvest('h1')).counts.pagesFailed, 2, 'left alone when not given');
});

test('paused keeps the scan state (a resumed scan goes on with it)', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await scanInto(db, 'h1', [[1, ['/a']]]);
  await db.setHarvestState('h1', 'paused', T0 + 5);
  assert.ok(await db.getScanState('h1'));
  assert.equal((await db.getHarvest('h1')).endedAt, null);
});

test('clearHarvest removes the harvest, its links and its scan state, and nothing of another harvest', async () => {
  const { indexedDB, db } = await setup();
  await db.createHarvest(harvestInfo('h1', T0));
  await db.createHarvest(harvestInfo('h2', T0 + 1000));
  await scanInto(db, 'h1', [[1, ['/a', '/b']]]);
  await scanInto(db, 'h2', [[1, ['/x']]]);
  await db.clearHarvest('h1');
  assert.deepEqual((await db.listHarvests()).map((h) => h.harvestId), ['h2']);
  assert.deepEqual(indexedDB.dump('subpages', 'links').map((l) => l.url), ['https://test.com/x']);
  assert.equal(await db.getScanState('h1'), undefined);
});

test('harvests are listed newest first', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('old', T0));
  await db.createHarvest(harvestInfo('new', T0 + 5000));
  await db.createHarvest(harvestInfo('mid', T0 + 1000));
  assert.deepEqual((await db.listHarvests()).map((h) => h.harvestId), ['new', 'mid', 'old']);
});

test('reopening the database keeps everything (a new worker opens it again)', async () => {
  const indexedDB = makeFakeIndexedDB();
  const first = await openLinkDb({ indexedDB, IDBKeyRange: FakeKeyRange });
  await first.createHarvest(harvestInfo('h1'));
  await scanInto(first, 'h1', [[1, ['/a']]]);
  const second = await openLinkDb({ indexedDB, IDBKeyRange: FakeKeyRange });
  assert.deepEqual(await second.matching('h1', ''), ['https://test.com/a']);
});

test('linksByPage: every address of a harvest in one pass, grouped by page in log order (the links page reads this)', async () => {
  const { db } = await setup();
  await db.createHarvest(harvestInfo('h1'));
  await db.createHarvest(harvestInfo('h2'));
  await scanInto(db, 'h1', [[1, ['/b', '/a']], [2, ['/c']], [3, []], [4, ['/d']]]);
  await scanInto(db, 'h2', [[1, ['/other']]]);
  assert.deepEqual(await db.linksByPage('h1'), [
    { page: 1, urls: ['https://test.com/b', 'https://test.com/a'] },
    { page: 2, urls: ['https://test.com/c'] },
    { page: 4, urls: ['https://test.com/d'] },
  ]);
  assert.deepEqual(await db.linksByPage('nope'), []);
});
