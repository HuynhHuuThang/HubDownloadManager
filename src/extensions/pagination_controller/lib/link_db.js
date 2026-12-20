// SPDX-License-Identifier: GPL-3.0-or-later
// The Subpage Scan link log in IndexedDB (docs/spec/subpage_scan.md, contract 4). The only code that touches
// IndexedDB; only background.js writes through it, the links page only reads.
//
//   harvests   harvestId → { harvestId, site, rootUrl, template, pages, mode, state, startedAt, endedAt, counts }
//   links      [harvestId, url] → { harvestId, url, firstPage, order, foundAt }   index byPage [harvestId, firstPage, order]
//   scanState  harvestId → { harvestId, state }   lib/harvest.js's state, kept only while the harvest can still grow
//
// Every change is one transaction, so a worker Chrome stops mid-write leaves the harvest as it was before that
// page, never half a page. Reads go through cursors, a page of rows at a time, so a harvest of tens of thousands of
// links never has to be loaded whole.

import { newHarvest, forget } from './harvest.js';
import { matcher } from './link_view.js';

export const DB_NAME = 'subpages';
const VERSION = 1;
const ENDED = ['done', 'stopped'];

// env: { indexedDB, IDBKeyRange } (the browser's globals by default; a fake in Node tests).
export async function openLinkDb(env = globalThis) {
  const { indexedDB, IDBKeyRange } = env;
  const db = await new Promise((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, VERSION);
    req.onupgradeneeded = () => {
      const d = req.result;
      if (!d.objectStoreNames.contains('harvests')) d.createObjectStore('harvests', { keyPath: 'harvestId' });
      if (!d.objectStoreNames.contains('links')) {
        d.createObjectStore('links', { keyPath: ['harvestId', 'url'] })
          .createIndex('byPage', ['harvestId', 'firstPage', 'order']);
      }
      if (!d.objectStoreNames.contains('scanState')) d.createObjectStore('scanState', { keyPath: 'harvestId' });
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });

  // Every key of one harvest, in a store keyed [harvestId, …] (an array sorts after every string).
  const ofHarvest = (id) => IDBKeyRange.bound([id], [id, []]);
  const ofPage = (id, page) => IDBKeyRange.bound([id, page], [id, page, []]);

  // Runs fn(stores) in one transaction; resolves with fn's result once it has committed, rejects if it aborted.
  function transact(names, mode, fn) {
    return new Promise((resolve, reject) => {
      const tx = db.transaction(names, mode);
      const stores = Object.fromEntries(names.map((n) => [n, tx.objectStore(n)]));
      let result;
      tx.oncomplete = () => resolve(result);
      tx.onabort = () => reject(tx.error ?? new Error('the link log transaction was aborted'));
      Promise.resolve()
        .then(() => fn(stores))
        .then((r) => { result = r; }, (error) => {
          try { tx.abort(); } catch { /* already finished */ }
          reject(error);
        });
    });
  }

  const ask = (req) => new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });

  // Visits each row of a cursor; visit returns false to stop early.
  const each = (req, visit) => new Promise((resolve, reject) => {
    req.onsuccess = () => {
      const cursor = req.result;
      if (!cursor || visit(cursor) === false) return resolve();
      cursor.continue();
    };
    req.onerror = () => reject(req.error);
  });

  const matches = matcher; // the links page's filter, one definition for both

  return {
    // A new harvest for a scan that is starting. info: { harvestId, site, rootUrl, template, pages, mode, startedAt }.
    createHarvest(info) {
      return transact(['harvests', 'scanState'], 'readwrite', async ({ harvests, scanState }) => {
        await ask(harvests.add({
          ...info, state: 'scanning', endedAt: null,
          counts: { kept: 0, removedAsRepeated: 0, pagesScanned: 0, pagesFailed: 0 },
        }));
        await ask(scanState.put({ harvestId: info.harvestId, state: newHarvest() }));
      });
    },

    getHarvest(id) {
      return transact(['harvests'], 'readonly', ({ harvests }) => ask(harvests.get(id)));
    },

    // lib/harvest.js's state for a harvest that can still grow; undefined once it ended.
    getScanState(id) {
      return transact(['scanState'], 'readonly', async ({ scanState }) => (await ask(scanState.get(id)))?.state);
    },

    // One scanned page: harvest.addPage's added and removed, and its new state. All of it, or none of it.
    applyPage(id, { added, removed, state, now }) {
      return transact(['harvests', 'links', 'scanState'], 'readwrite', async ({ harvests, links, scanState }) => {
        const harvest = await ask(harvests.get(id));
        if (!harvest) throw new Error(`no harvest ${id}`);
        for (const a of added) {
          await ask(links.put({ harvestId: id, url: a.url, firstPage: a.firstPage, order: a.order, foundAt: now }));
        }
        for (const url of removed) await ask(links.delete([id, url]));
        await ask(scanState.put({ harvestId: id, state }));
        const counts = { ...harvest.counts };
        counts.kept += added.length - removed.length;
        counts.removedAsRepeated += removed.length;
        counts.pagesScanned += 1;
        await ask(harvests.put({ ...harvest, counts }));
      });
    },

    // A scan page that couldn't be read.
    pageFailed(id) {
      return transact(['harvests'], 'readwrite', async ({ harvests }) => {
        const harvest = await ask(harvests.get(id));
        if (!harvest) return;
        await ask(harvests.put({ ...harvest, counts: { ...harvest.counts, pagesFailed: harvest.counts.pagesFailed + 1 } }));
      });
    },

    // scanning / paused / done / stopped, and (when given) how many pages the scan run failed. An ended harvest
    // can't grow again, so its scan state goes.
    setHarvestState(id, state, now, { pagesFailed } = {}) {
      return transact(['harvests', 'scanState'], 'readwrite', async ({ harvests, scanState }) => {
        const harvest = await ask(harvests.get(id));
        if (!harvest) return;
        const ended = ENDED.includes(state);
        const counts = pagesFailed === undefined ? harvest.counts : { ...harvest.counts, pagesFailed };
        await ask(harvests.put({ ...harvest, state, counts, endedAt: ended ? now : null }));
        if (ended) await ask(scanState.delete(id));
      });
    },

    // Every harvest, newest first.
    listHarvests() {
      return transact(['harvests'], 'readonly', async ({ harvests }) => {
        const all = [];
        await each(harvests.openCursor(), (c) => { all.push(c.value); });
        return all.sort((a, b) => b.startedAt - a.startedAt);
      });
    },

    // [{ page, count }] in page order, counting only links that match the filter; pages with none are left out.
    pageGroups(id, filter = '') {
      const ok = matches(filter);
      return transact(['links'], 'readonly', async ({ links }) => {
        const counts = new Map();
        await each(links.index('byPage').openCursor(ofHarvest(id)), (c) => {
          if (ok(c.value.url)) counts.set(c.value.firstPage, (counts.get(c.value.firstPage) ?? 0) + 1);
        });
        return [...counts].map(([page, count]) => ({ page, count }));
      });
    },

    // One page group's matching links in found order: rows offset .. offset + limit.
    linksOfPage(id, page, { filter = '', offset = 0, limit = 200 } = {}) {
      const ok = matches(filter);
      return transact(['links'], 'readonly', async ({ links }) => {
        const rows = [];
        let skipped = 0;
        await each(links.index('byPage').openCursor(ofPage(id, page)), (c) => {
          if (!ok(c.value.url)) return true;
          if (skipped < offset) { skipped += 1; return true; }
          rows.push({ url: c.value.url, firstPage: c.value.firstPage, order: c.value.order });
          return rows.length < limit;
        });
        return rows;
      });
    },

    // Every matching address of the harvest in log order (page, then found order), drawn or not: what Select all
    // matching selects, and what Start runs.
    matching(id, filter = '') {
      const ok = matches(filter);
      return transact(['links'], 'readonly', async ({ links }) => {
        const urls = [];
        await each(links.index('byPage').openCursor(ofHarvest(id)), (c) => {
          if (ok(c.value.url)) urls.push(c.value.url);
        });
        return urls;
      });
    },

    // Every address of the harvest, grouped by page: [{ page, urls }] in log order (page, then found order), pages
    // with none left out. The links page filters, counts and selects on this in memory. One getAll, not a cursor:
    // in Chrome it reads 50,000 links in about half the time (spec #7).
    linksByPage(id) {
      return transact(['links'], 'readonly', async ({ links }) => {
        const groups = [];
        let group = null;
        for (const row of await ask(links.index('byPage').getAll(ofHarvest(id)))) {
          if (group?.page !== row.firstPage) groups.push(group = { page: row.firstPage, urls: [] });
          group.urls.push(row.url);
        }
        return groups;
      });
    },

    // The user's Delete. Returns how many were in the log. While the harvest can still grow, the addresses also go
    // into its deleted set, so a later page doesn't add them back (spec assumption 6).
    deleteLinks(id, urls) {
      return transact(['harvests', 'links', 'scanState'], 'readwrite', async ({ harvests, links, scanState }) => {
        const harvest = await ask(harvests.get(id));
        if (!harvest) return 0;
        let deleted = 0;
        for (const url of urls) {
          if (await ask(links.get([id, url]))) {
            await ask(links.delete([id, url]));
            deleted += 1;
          }
        }
        const scan = await ask(scanState.get(id));
        if (scan) await ask(scanState.put({ harvestId: id, state: forget(scan.state, urls) }));
        await ask(harvests.put({ ...harvest, counts: { ...harvest.counts, kept: harvest.counts.kept - deleted } }));
        return deleted;
      });
    },

    // The harvest, its links and its scan state.
    clearHarvest(id) {
      return transact(['harvests', 'links', 'scanState'], 'readwrite', async ({ harvests, links, scanState }) => {
        await ask(links.delete(ofHarvest(id)));
        await ask(scanState.delete(id));
        await ask(harvests.delete(id));
      });
    },

    close() {
      db.close();
    },
  };
}
