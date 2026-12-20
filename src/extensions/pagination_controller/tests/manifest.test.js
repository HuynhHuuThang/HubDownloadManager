// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/pagination_controller/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const manifest = JSON.parse(read('../manifest.json'));

test('the permissions match the spec exactly', () => {
  // Subpage Scan spec, contract 5 (v0.2 replaces v0.1's sentence): "**Permissions:** … `storage`, …, optional host `<all_urls>`."
  const found = read('../../../../docs/spec/subpage_scan.md').match(/\*\*Permissions:\*\*(.*?)optional host(.*?)\.(\s|$)/s);
  assert.ok(found, 'the spec has a Permissions sentence');
  const names = (s) => [...s.matchAll(/`([^`]+)`/g)].map((m) => m[1]).filter((n) => !/^v\d/.test(n));
  assert.deepEqual([...manifest.permissions].sort(), names(found[1]).sort());
  assert.deepEqual(manifest.optional_host_permissions, names(found[2]));
  assert.equal(manifest.host_permissions, undefined);
  assert.equal(manifest.optional_permissions, undefined);
});

test('no externally_connectable: every extension may send, no web page can (protocol doc, C1 check 4a)', () => {
  assert.equal(manifest.externally_connectable, undefined);
});

test('MV3 with a module service worker', () => {
  assert.equal(manifest.manifest_version, 3);
  assert.deepEqual(manifest.background, { service_worker: 'background.js', type: 'module' });
  assert.equal(manifest.name, 'Pagination Controller');
  assert.equal(manifest.version, '0.3.0'); // v0.3: Open a list
});

// Without these Chrome draws the name's first letter on a grey square.
test('every icon is a PNG of the size the manifest says', () => {
  const icons = { ...manifest.icons, ...manifest.action.default_icon };
  assert.deepEqual(Object.keys(manifest.icons), ['16', '32', '48', '128']);
  assert.deepEqual(Object.keys(manifest.action.default_icon), ['16', '32']);
  for (const [size, path] of Object.entries(icons)) {
    const png = readFileSync(new URL(`../${path}`, import.meta.url));
    assert.equal(png.toString('latin1', 1, 4), 'PNG', path);
    assert.deepEqual([png.readUInt32BE(16), png.readUInt32BE(20)], [Number(size), Number(size)], path);
  }
});

// The manifest's fixed "key" gives the Pagination Controller the same extension ID in any folder (Chrome makes the ID from the
// key's SHA-256: its first 32 hex digits, written with the letters a to p). The relay's install and the controller's
// Receiver ID / Allowed controllers depend on it: changing the key changes the ID everyone pasted.
test('the fixed key gives the extension ID aiebajklkpbfjgiikjmblcdoegkbdgdp', () => {
  const json = JSON.parse(read('../manifest.json'));
  assert.ok(json.key, 'the manifest has a key');
  const hex = createHash('sha256').update(Buffer.from(json.key, 'base64')).digest('hex').slice(0, 32);
  const id = [...hex].map((c) => String.fromCharCode(97 + parseInt(c, 16))).join('');
  assert.equal(id, 'aiebajklkpbfjgiikjmblcdoegkbdgdp');
});
