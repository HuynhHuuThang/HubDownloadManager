// SPDX-License-Identifier: GPL-3.0-or-later
// node --test src/extensions/media_sniffer/tests/

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync, readdirSync } from 'node:fs';

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');

test('the permissions match the spec exactly', () => {
  const manifest = JSON.parse(read('../manifest.json'));
  // Spec contract 6: "**Permissions:** `webRequest`, `storage`, … host `<all_urls>`."
  const found = read('../../../../docs/spec/v1.md').match(/\*\*Permissions:\*\*([^.]*?)\bhost\b([^.]*?)\./);
  assert.ok(found, 'the spec has a Permissions sentence');
  const [, apis, hosts] = found;
  const names = (s) => [...s.matchAll(/`([^`]+)`/g)].map(m => m[1]);
  assert.deepEqual([...manifest.permissions].sort(), names(apis).sort());
  assert.deepEqual(manifest.host_permissions, names(hosts));
  assert.equal(manifest.optional_permissions, undefined);
  assert.equal(manifest.optional_host_permissions, undefined);
});

// Spec contract 16: the on-page button's script, on every page and frame, srcdoc frames too. Nothing else runs in pages.
test('one content script runs in every web page and frame', () => {
  const manifest = JSON.parse(read('../manifest.json'));
  assert.deepEqual(manifest.content_scripts, [{
    matches: ['http://*/*', 'https://*/*'],
    js: ['content/page_button.js'],
    run_at: 'document_idle',
    all_frames: true,
    match_origin_as_fallback: true,
  }]);
  assert.equal(manifest.web_accessible_resources, undefined, 'a page can\'t load anything of the extension');
  const script = read('../content/page_button.js');
  assert.doesNotMatch(script, /^\s*(import|export)\s/m, 'Chrome loads it as a classic script');
  assert.doesNotMatch(script, /innerHTML|insertAdjacentHTML|document\.write/, 'page text is only ever text');
});

test('the service worker is an ES module', () => {
  const manifest = JSON.parse(read('../manifest.json'));
  assert.deepEqual(manifest.background, { service_worker: 'background.js', type: 'module' });
});

test('nothing talks to the POC host any more', () => {
  for (const file of ['../background.js', '../pages/popup.js', '../lib/relay_client.js']) {
    assert.doesNotMatch(read(file), /com\.hubdownload\.host/, file);
  }
});

// T39 and after 2.1.0: the Downloads, Review log and Settings pages are the desktop app's now; the extension keeps
// the popup, and Chrome shows no Options page for it.
test("the extension's only page is the popup", () => {
  const pages = readdirSync(new URL('../pages/', import.meta.url)).filter(f => f.endsWith('.html')).sort();
  assert.deepEqual(pages, ['popup.html']);
  assert.deepEqual(readdirSync(new URL('..', import.meta.url)).filter(f => f.endsWith('.html')), [], 'no page outside pages/');
  assert.doesNotMatch(read('../pages/popup.html'), /downloads\.html|review\.html|settings\.html|review\.css|downloads\.css/);
  const manifest = JSON.parse(read('../manifest.json'));
  assert.equal(manifest.options_page, undefined);
  assert.equal(manifest.options_ui, undefined);
  assert.equal(manifest.action.default_popup, 'pages/popup.html');
});

// Without these Chrome draws the name's first letter on a grey square.
test('every icon is a PNG of the size the manifest says', () => {
  const manifest = JSON.parse(read('../manifest.json'));
  assert.deepEqual(Object.keys(manifest.icons), ['16', '32', '48', '128']);
  assert.deepEqual(Object.keys(manifest.action.default_icon), ['16', '32']);
  for (const [size, path] of [...Object.entries(manifest.icons), ...Object.entries(manifest.action.default_icon)]) {
    const png = readFileSync(new URL(`../${path}`, import.meta.url));
    assert.equal(png.toString('latin1', 1, 4), 'PNG', path);
    assert.deepEqual([png.readUInt32BE(16), png.readUInt32BE(20)], [Number(size), Number(size)], path);
  }
});

// The manifest's fixed "key" gives HubDownload the same extension ID in any folder (Chrome makes the ID from the
// key's SHA-256: its first 32 hex digits, written with the letters a to p). The relay's install and the controller's
// Receiver ID / Allowed controllers depend on it: changing the key changes the ID everyone pasted.
test('the fixed key gives the extension ID ijfonjjlkcfegdmelbfncgbhnoicokkl', () => {
  const json = JSON.parse(read('../manifest.json'));
  assert.ok(json.key, 'the manifest has a key');
  const hex = createHash('sha256').update(Buffer.from(json.key, 'base64')).digest('hex').slice(0, 32);
  const id = [...hex].map((c) => String.fromCharCode(97 + parseInt(c, 16))).join('');
  assert.equal(id, 'ijfonjjlkcfegdmelbfncgbhnoicokkl');
});
