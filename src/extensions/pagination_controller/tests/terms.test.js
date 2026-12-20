// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"
//
// The short names and their explanations: every setting has one, and every (i) a page asks for exists.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { TERMS, limitsLine } from '../lib/terms.js';
import { DEFAULT_SETTINGS } from '../lib/queue.js';

const page = (name) => readFileSync(new URL(`../pages/${name}.html`, import.meta.url), 'utf8');

test('every run setting has a short name and an explanation', () => {
  for (const name of Object.keys(DEFAULT_SETTINGS)) assert.ok(TERMS[name], name);
  for (const [name, { label, text }] of Object.entries(TERMS)) {
    assert.ok(label.split(' ').length <= 3 && label.length <= 16, `${name}: "${label}" is short`);
    assert.ok(text.length > 20 && text.endsWith('.'), `${name} is explained`);
  }
});

test('every term a page draws is explained, and points at a field on that page', () => {
  for (const name of ['popup', 'run']) {
    const html = page(name);
    const used = [...html.matchAll(/data-term="(\w+)"(?: data-for="(\w+)")?/g)];
    assert.ok(used.length > 0, `${name} has terms`);
    for (const [, term, field] of used) {
      assert.ok(TERMS[term], `${name}: ${term}`);
      if (field) assert.ok(html.includes(`id="${field}"`), `${name}: field ${field}`);
    }
  }
});

test('limitsLine: the allowed values, the unit and the default', () => {
  assert.equal(limitsLine('delayMs'), '0 to 3,600,000 ms · default 1,000');
  assert.equal(limitsLine('tabsAtOnce'), '1 to 10 · default 1');
  assert.equal(limitsLine('template'), '');
});
