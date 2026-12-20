// SPDX-License-Identifier: GPL-3.0-or-later
// node --test (from src/extensions/media_sniffer/)
//
// lib/protocol.js is the hubdl-pages protocol (docs/design/controller_protocol.md), copied from the Pagination
// Controller as it is, so both extensions check messages the same way. A change goes into
// src/extensions/pagination_controller/lib/protocol.js, src/extensions/test_doubles/fake_receiver/protocol.js and this copy together (spec contract 15.1).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const read = (path) => readFileSync(new URL(path, import.meta.url));

test("lib/protocol.js is a byte-identical copy of the controller's", () => {
  assert.ok(read('../lib/protocol.js').equals(read('../../pagination_controller/lib/protocol.js')),
    'copy src/extensions/pagination_controller/lib/protocol.js over src/extensions/media_sniffer/lib/protocol.js');
});
