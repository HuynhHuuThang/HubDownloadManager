// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { formValues, dialogSettings } from '../lib/dialog.js';
import { importEntries, withAuth } from '../lib/review.js';
import { parseList } from '../lib/list_parser.js';

const DEFAULTS = {
  maxActiveFiles: 3, connectionsPerFile: 4, minPartSize: 1048576, dynamicSplit: true, splitFloor: 131072,
  delayMs: { min: 0, max: 0 }, requestsPerMinute: 0, retries: 3, timeouts: { connect: 15, idleRead: 30 },
  folder: 'C:\\Users\\me\\Downloads\\HubDownload', cookies: 'auto', resolve: 'off', posterClick: false, categoryFolders: true,
};

test('the dialog starts from the engine\'s defaults, and sends exactly what it shows', () => {
  const values = formValues(DEFAULTS);
  assert.deepEqual(values, {
    maxActiveFiles: '3', connectionsPerFile: '4', requestsPerMinute: '0', retries: '3', delayMin: '0', delayMax: '0',
    folder: 'C:\\Users\\me\\Downloads\\HubDownload', cookies: 'auto', resolve: 'off', posterClick: false, categoryFolders: true,
  });
  assert.deepEqual(dialogSettings(values), { settings: {
    maxActiveFiles: 3, connectionsPerFile: 4, requestsPerMinute: 0, retries: 3, delayMs: { min: 0, max: 0 },
    folder: 'C:\\Users\\me\\Downloads\\HubDownload', cookies: 'auto', resolve: 'off', posterClick: false, categoryFolders: true,
  } });
});

test('custom settings, with the poster click only alongside resolve', () => {
  const values = { ...formValues(DEFAULTS), maxActiveFiles: ' 2 ', connectionsPerFile: '8', delayMin: '100', delayMax: '900',
    requestsPerMinute: '120', retries: '0', folder: ' D:\\dl ', cookies: 'none', resolve: 'browser', posterClick: true, categoryFolders: false };
  assert.deepEqual(dialogSettings(values).settings, {
    maxActiveFiles: 2, connectionsPerFile: 8, requestsPerMinute: 120, retries: 0, delayMs: { min: 100, max: 900 },
    folder: 'D:\\dl', cookies: 'none', resolve: 'browser', posterClick: true, categoryFolders: false,
  });
  assert.equal(dialogSettings({ ...values, resolve: 'off' }).settings.posterClick, false);
  assert.equal(dialogSettings({ ...values, posterClick: 'true' }).settings.posterClick, false, 'only true is true');
  assert.equal(dialogSettings({ ...values, folder: '\\\\nas\\media' }).settings.folder, '\\\\nas\\media', 'a network folder');
});

test('every wrong field is named at once', () => {
  const { errors, settings } = dialogSettings({
    ...formValues(DEFAULTS), maxActiveFiles: '0', connectionsPerFile: '17', requestsPerMinute: '-1', retries: '2.5',
    delayMin: '500', delayMax: '100', folder: 'relative\\dir', cookies: 'sometimes', resolve: '',
  });
  assert.equal(settings, undefined);
  assert.deepEqual(Object.keys(errors).sort(), ['connectionsPerFile', 'cookies', 'delayMax', 'folder', 'maxActiveFiles', 'requestsPerMinute', 'resolve', 'retries']);
  assert.equal(errors.maxActiveFiles, 'from 1 to 64, not 0');
  assert.equal(errors.delayMax, 'not less than the minimum');
  assert.equal(dialogSettings({ ...formValues(DEFAULTS), delayMax: '600001' }).errors.delayMax, 'from 0 to 600000, not 600001');
});

test('an imported list becomes log entries; credentials never reach the log', () => {
  const { list } = parseList(JSON.stringify({
    includesCredentials: true,
    defaults: { headers: { Referer: 'https://site.example/' } },
    items: [
      { url: 'https://cdn.example/a.mp4?Expires=1794049200', title: 'A', fileName: 'a.mp4', folder: 'x', size: 10,
        headers: { Authorization: 'Bearer SECRET', 'User-Agent': 'UA' } },
      { url: 'https://cdn.example/live.m3u8', headers: { Cookie: 'sid=SECRET' } },
      { url: 'https://cdn.example/b.webm', capturedAt: '2026-11-01T00:00:00Z', cookies: [{ name: 'sid', value: 'SECRET' }] },
    ],
  }));
  const { entries, auths, credentialsLeftOut } = importEntries(list, new Date('2026-11-08T09:00:00Z'));
  assert.doesNotMatch(JSON.stringify(entries), /SECRET/);
  assert.deepEqual(auths, { 'https://cdn.example/a.mp4?Expires=1794049200': 'Bearer SECRET' });
  assert.equal(credentialsLeftOut, 2);
  assert.deepEqual(entries[0], {
    url: 'https://cdn.example/a.mp4?Expires=1794049200', title: 'A', fileName: 'a.mp4', folder: 'x', size: 10,
    capturedAt: '2026-11-08T09:00:00.000Z', expiresAt: '2026-11-07T11:00:00Z', kind: 'media', imported: true,
    headers: { Referer: 'https://site.example/', 'User-Agent': 'UA' }, hasAuthorization: true,
  });
  assert.equal(entries[1].kind, 'playlist');
  assert.equal(entries[1].tag, 'HLS');
  assert.equal(entries[2].capturedAt, '2026-11-01T00:00:00Z');
  assert.deepEqual(withAuth(entries, auths)[0].headers, { Referer: 'https://site.example/', 'User-Agent': 'UA', Authorization: 'Bearer SECRET' });
  assert.equal(withAuth(entries, auths)[1], entries[1], 'no token: the same entry');
  assert.deepEqual(importEntries(null), { entries: [], auths: {}, credentialsLeftOut: 0 });
});
