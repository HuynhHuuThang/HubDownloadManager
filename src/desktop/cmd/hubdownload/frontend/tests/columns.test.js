// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { registerHooks } from 'node:module';

// columns.js reaches Wails' runtime through dom.js; only the window serves it.
registerHooks({
  resolve: (name, context, next) => name === '/wails/runtime.js' ? { url: 'data:text/javascript,export const Call = {}, Events = {}, Clipboard = {};', shortCircuit: true } : next(name, context),
});
const { COLUMNS, clampWidth, readWidths } = await import('../columns.js');
const { isSort } = await import('../downloads_view.js');

test('every column can be sorted by', () => {
  for (const c of COLUMNS) assert.equal(isSort(c.key), true, c.key);
});

test('a width stays within what can be read and dragged back', () => {
  const [name] = COLUMNS;
  assert.equal(clampWidth(name, 5), name.min);
  assert.equal(clampWidth(name, 300.4), 300);
  assert.equal(clampWidth(name, 99999), 1200);
});

test('saved widths are used only when every column has one', () => {
  const saved = Object.fromEntries(COLUMNS.map(c => [c.key, 200]));
  assert.deepEqual(readWidths(saved), saved);
  assert.equal(readWidths({ ...saved, name: 1 }).name, COLUMNS[0].min);
  assert.equal(readWidths({ name: 200 }), null);
  assert.equal(readWidths({ ...saved, size: 'wide' }), null);
  assert.equal(readWidths(null), null);
});
