// SPDX-License-Identifier: GPL-3.0-or-later
// A small in-memory IndexedDB for Node tests of lib/link_db.js. It covers only what linkdb uses:
//
//   open(name, version) with upgradeneeded · createObjectStore({ keyPath }) · createIndex(name, keyPath)
//   transaction(stores, mode) with complete / error / abort · get · put · add · delete · count
//   openCursor(range) on a store or an index, with continue() · getAll(range) on an index · KeyRange.bound / only
//
// Behaviour kept from the real thing, because linkdb relies on it: keys compare in IndexedDB order (number <
// string < array, arrays element by element); a transaction's writes are all-or-nothing (a failed request or an
// exception in a callback aborts it); it commits on its own once no request is pending, and promise callbacks
// (microtasks) run before that, as in Chrome; values are stored as structured clones.
//
// failNext(storeName, op) makes the next such request fail, to test that a transaction leaves nothing behind.

export function compareKeys(a, b) {
  const rank = (k) => (Array.isArray(k) ? 3 : typeof k === 'string' ? 2 : 1);
  if (rank(a) !== rank(b)) return rank(a) - rank(b);
  if (Array.isArray(a)) {
    for (let i = 0; i < Math.min(a.length, b.length); i++) {
      const c = compareKeys(a[i], b[i]);
      if (c) return c;
    }
    return a.length - b.length;
  }
  return a < b ? -1 : a > b ? 1 : 0;
}

function keyOf(value, keyPath) {
  const one = (path) => path.split('.').reduce((v, part) => v?.[part], value);
  const key = Array.isArray(keyPath) ? keyPath.map(one) : one(keyPath);
  const valid = (k) => typeof k === 'number' || typeof k === 'string' || (Array.isArray(k) && k.every(valid));
  return valid(key) ? key : undefined;
}

export const FakeKeyRange = {
  bound: (lower, upper, lowerOpen = false, upperOpen = false) => ({ lower, upper, lowerOpen, upperOpen }),
  only: (key) => ({ lower: key, upper: key, lowerOpen: false, upperOpen: false }),
};

function inRange(key, range) {
  if (!range) return true;
  if (range.lower !== undefined) {
    const c = compareKeys(key, range.lower);
    if (c < 0 || (c === 0 && range.lowerOpen)) return false;
  }
  if (range.upper !== undefined) {
    const c = compareKeys(key, range.upper);
    if (c > 0 || (c === 0 && range.upperOpen)) return false;
  }
  return true;
}

// A store's rows: [key, value] kept sorted by key.
function sortedRows(rows) {
  return [...rows].sort((x, y) => compareKeys(x[0], y[0]));
}

export function makeFakeIndexedDB() {
  const databases = new Map(); // name → { version, stores: Map(name → { keyPath, indexes: Map(name → keyPath), rows: Map(json(key) → [key, value]) }) }
  const failures = [];

  // After the current callback and its promise callbacks (microtasks), as IndexedDB events are. setImmediate, not
  // setTimeout(0): Windows timers are ~15 ms apart, and a scan makes thousands of requests.
  function later(fn) {
    setImmediate(fn);
  }

  function request() {
    return { result: undefined, error: null, onsuccess: null, onerror: null };
  }

  function makeTransaction(db, names, mode) {
    // Copy-on-write: the transaction works on copies of its stores and swaps them in on commit.
    const work = new Map(names.map((n) => {
      const s = db.stores.get(n);
      if (!s) throw Object.assign(new Error(`no store ${n}`), { name: 'NotFoundError' });
      return [n, { ...s, rows: new Map(s.rows) }];
    }));
    let pending = 0;
    let finished = false;
    const tx = { oncomplete: null, onerror: null, onabort: null, error: null, mode };

    function settle() {
      later(() => {
        if (finished || pending > 0) return;
        finished = true;
        if (mode === 'readwrite') for (const [n, s] of work) db.stores.set(n, s);
        tx.oncomplete?.({ target: tx });
      });
    }

    tx.abort = (error = Object.assign(new Error('aborted'), { name: 'AbortError' })) => {
      if (finished) return;
      finished = true;
      tx.error = error;
      later(() => {
        tx.onerror?.({ target: tx });
        tx.onabort?.({ target: tx });
      });
    };

    // Runs one request: compute() gives its result or throws; callbacks run later, then the transaction may commit.
    function run(storeName, op, compute, isWrite) {
      if (finished) throw Object.assign(new Error('transaction finished'), { name: 'TransactionInactiveError' });
      if (isWrite && mode !== 'readwrite') throw Object.assign(new Error('read-only'), { name: 'ReadOnlyError' });
      const req = request();
      pending += 1;
      const i = failures.findIndex((f) => f.storeName === storeName && f.op === op);
      let outcome;
      if (i >= 0) {
        failures.splice(i, 1);
        outcome = { error: Object.assign(new Error(`injected failure: ${storeName}.${op}`), { name: 'UnknownError' }) };
      } else {
        try {
          outcome = { result: compute() };
        } catch (error) {
          outcome = { error };
        }
      }
      later(() => {
        pending -= 1;
        if (finished) return;
        try {
          if (outcome.error) {
            req.error = outcome.error;
            req.onerror?.({ target: req });
            tx.abort(outcome.error); // linkdb never handles a failed request: the whole transaction goes
          } else {
            req.result = outcome.result;
            req.onsuccess?.({ target: req });
          }
        } catch (error) {
          tx.abort(error); // an exception in a callback aborts, as in a browser
        }
        settle();
      });
      return req;
    }

    // entries: [[cursorKey, primaryKey, value]] in order. One request whose onsuccess fires once per row, then once
    // with result null; cursor.continue() asks for the next row. The rows are taken when the cursor opens.
    function cursorOver(entries) {
      if (finished) throw Object.assign(new Error('transaction finished'), { name: 'TransactionInactiveError' });
      const req = request();
      let at = -1;
      const step = () => {
        pending += 1;
        later(() => {
          pending -= 1;
          if (finished) return;
          at += 1;
          const entry = entries[at];
          req.result = entry
            ? { key: entry[0], primaryKey: entry[1], value: structuredClone(entry[2]), continue: step }
            : null;
          try {
            req.onsuccess?.({ target: req });
          } catch (error) {
            tx.abort(error);
          }
          settle();
        });
      };
      step();
      return req;
    }

    tx.objectStore = (name) => {
      const store = work.get(name);
      if (!store) throw Object.assign(new Error(`store ${name} not in this transaction`), { name: 'NotFoundError' });
      const id = (key) => JSON.stringify(key);
      const write = (value, mustBeNew) => {
        const key = keyOf(value, store.keyPath);
        if (key === undefined) throw Object.assign(new Error('no valid key'), { name: 'DataError' });
        if (mustBeNew && store.rows.has(id(key))) throw Object.assign(new Error('key exists'), { name: 'ConstraintError' });
        store.rows.set(id(key), [key, structuredClone(value)]);
        return key;
      };
      return {
        get: (key) => run(name, 'get', () => structuredClone(store.rows.get(id(key))?.[1]), false),
        put: (value) => run(name, 'put', () => write(value, false), true),
        add: (value) => run(name, 'add', () => write(value, true), true),
        delete: (keyOrRange) => run(name, 'delete', () => {
          if (keyOrRange && typeof keyOrRange === 'object' && !Array.isArray(keyOrRange)) {
            for (const [k, [key]] of store.rows) if (inRange(key, keyOrRange)) store.rows.delete(k);
          } else {
            store.rows.delete(id(keyOrRange));
          }
          return undefined;
        }, true),
        count: (range) => run(name, 'count', () => [...store.rows.values()].filter(([k]) => inRange(k, range)).length, false),
        openCursor: (range) => cursorOver(
          sortedRows(store.rows.values()).filter(([k]) => inRange(k, range)).map(([k, v]) => [k, k, v])),
        index: (indexName) => {
          const keyPath = store.indexes.get(indexName);
          if (!keyPath) throw Object.assign(new Error(`no index ${indexName}`), { name: 'NotFoundError' });
          const entries = (range) => [...store.rows.values()]
            .map(([pk, v]) => [keyOf(v, keyPath), pk, v])
            .filter(([k]) => k !== undefined && inRange(k, range))
            .sort((x, y) => compareKeys(x[0], y[0]) || compareKeys(x[1], y[1]));
          return {
            openCursor: (range) => cursorOver(entries(range)),
            getAll: (range) => run(name, 'getAll', () => entries(range).map(([, , v]) => structuredClone(v)), false),
          };
        },
      };
    };

    // A transaction with no request at all still completes.
    settle();
    return tx;
  }

  function makeDb(name, entry) {
    return {
      name,
      get version() {
        return entry.version;
      },
      get objectStoreNames() {
        const names = [...entry.stores.keys()];
        return { contains: (n) => names.includes(n), length: names.length };
      },
      createObjectStore(storeName, { keyPath }) {
        const store = { keyPath, indexes: new Map(), rows: new Map() };
        entry.stores.set(storeName, store);
        return { createIndex: (indexName, indexKeyPath) => store.indexes.set(indexName, indexKeyPath) };
      },
      transaction(names, mode = 'readonly') {
        return makeTransaction(entry, [].concat(names), mode);
      },
      close() {},
    };
  }

  return {
    open(name, version = 1) {
      const req = { result: undefined, error: null, onsuccess: null, onerror: null, onupgradeneeded: null };
      later(() => {
        let entry = databases.get(name);
        const oldVersion = entry?.version ?? 0;
        if (!entry) {
          entry = { version: 0, stores: new Map() };
          databases.set(name, entry);
        }
        const db = makeDb(name, entry);
        req.result = db;
        if (version > oldVersion) {
          entry.version = version;
          req.onupgradeneeded?.({ target: req, oldVersion, newVersion: version });
        }
        req.onsuccess?.({ target: req });
      });
      return req;
    },
    failNext(storeName, op) {
      failures.push({ storeName, op });
    },
    // For tests: every row of a store, in key order (values cloned).
    dump(name, storeName) {
      const rows = databases.get(name)?.stores.get(storeName)?.rows;
      return rows ? sortedRows(rows.values()).map(([, v]) => structuredClone(v)) : [];
    },
  };
}
