// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ButtonRequests } from '../lib/button_requests.js';
import { BatchWatch } from '../lib/batch_watch.js';

const player = (facts = {}) => ({
  tag: 'video', address: 'https://cdn.example/clip.mp4', sources: [], length: 60, width: 640, height: 360,
  loop: false, muted: false, controls: true, failed: false, srcObject: false, ...facts,
});
const BLOB = player({ address: 'blob:https://a.example/1' });
const captured = (url, documents = ['D1'], kind = 'media') => ({
  url, kind, documents, contentType: 'video/mp4', size: 1000, capturedAt: '2026-12-12T10:00:00.000Z',
  requestHeaders: [{ name: 'Referer', value: 'https://a.example/' }, { name: 'User-Agent', value: 'Chrome' }],
});
const TAB = { id: 7, url: 'https://a.example/watch', title: 'Watch A' };
const SENDER = { tab: { id: 7 }, documentId: 'D1', url: 'https://a.example/watch#t=5', origin: 'https://a.example' };
const ADDED = { status: 201, body: { batchId: 'b1', jobIds: ['j1'], warnings: [] } };

// requests makes a ButtonRequests over made-up items, and records the batches it submits.
function requests(items = [], { reply = async () => ADDED, resolving = false } = {}) {
  const sent = [];
  const noted = [];
  const told = [];
  let clock = 1000;
  const watch = new BatchWatch({ jobsOf: async () => [], timers: { setTimeout: () => 0, clearTimeout: () => {} } });
  const buttons = new ButtonRequests({
    record: (tabId, events) => noted.push(...events.map(e => ({ tabId, ...e }))),
    now: () => (clock += 5),
    itemsOf: async (tabId) => (tabId === 7 ? items : []),
    tabOf: async (tabId) => (tabId === 7 ? TAB : null),
    submit: async (body, onStarting) => { sent.push(body); return reply({ onStarting, watch }); },
    watch,
    tell: (sender, message) => told.push([sender.documentId, message]),
    isResolveTab: () => resolving,
  });
  return { sent, noted, told, watch, ask: (message, sender = SENDER) => buttons.handle(message, sender) };
}
const click = (facts = player()) => ({ type: 'button-click', player: facts, blobPlayers: 0 });

test('the worker says which players get a button, in the order they were reported', async () => {
  const { ask } = requests();
  const players = [player(), player({ width: 100 }), BLOB, player({ tag: 'audio', height: 54 })];
  assert.deepEqual(await ask({ type: 'button-players', players }), { buttons: [true, false, false, true] });
  assert.deepEqual(await ask({ type: 'button-players' }), { buttons: [] }, 'nothing reported');
});

test("a blob: player counts its own document's playlists only", async () => {
  const other = requests([captured('https://a.example/m.m3u8', ['D2'], 'playlist'), captured('https://a.example/x.mp4')]);
  assert.deepEqual(await other.ask({ type: 'button-players', players: [BLOB] }), { buttons: [false] });
  const own = requests([captured('https://a.example/m.m3u8', ['D2', 'D1'], 'playlist')]);
  assert.deepEqual(await own.ask({ type: 'button-players', players: [BLOB] }), { buttons: [true] });
});

test('a tab HubDownload opened to resolve a link has no buttons', async () => {
  const { ask, sent } = requests([], { resolving: true });
  assert.deepEqual(await ask({ type: 'button-players', players: [player()] }), { buttons: [false] });
  assert.equal((await ask(click())).state, 'refused');
  assert.equal(sent.length, 0);
});

test('a click sends the captured item, as the popup would', async () => {
  const { ask, sent } = requests([captured('https://cdn.example/clip.mp4', ['D9'])]);
  assert.deepEqual(await ask(click()), { state: 'added', message: 'Added to HubDownload' });
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0].list.items, [{
    url: 'https://cdn.example/clip.mp4', page: 'https://a.example/watch', title: 'Watch A', contentType: 'video/mp4', size: 1000,
    capturedAt: '2026-12-12T10:00:00.000Z', headers: { Referer: 'https://a.example/', 'User-Agent': 'Chrome' },
  }]);
});

test('the part after # is not another file', async () => {
  const { ask, sent } = requests([captured('https://cdn.example/clip.mp4')]);
  await ask(click(player({ address: 'https://cdn.example/clip.mp4#t=10' })));
  assert.equal(sent[0].list.items[0].url, 'https://cdn.example/clip.mp4');
  assert.equal(sent[0].list.items[0].size, 1000, "the captured item's");
});

test("a file that wasn't captured goes with the frame's address as Referer", async () => {
  const refererOf = async (sender) => {
    const { ask, sent } = requests();
    assert.equal((await ask(click(), { ...SENDER, ...sender })).state, 'added');
    assert.equal(sent[0].list.items[0].url, 'https://cdn.example/clip.mp4');
    return sent[0].list.items[0].headers?.Referer;
  };
  assert.equal(await refererOf({}), 'https://a.example/watch');
  assert.equal(await refererOf({ url: 'https://player.example/embed?v=1' }), 'https://player.example/embed?v=1', 'an iframe');
  assert.equal(await refererOf({ url: 'about:srcdoc' }), 'https://a.example/');
  assert.equal(await refererOf({ url: 'about:srcdoc', origin: 'null' }), 'https://a.example/watch', "the tab's, at last");
});

test('one <source> file downloads while the player has no address', async () => {
  const { ask, sent } = requests();
  await ask(click(player({ address: '', sources: ['https://cdn.example/a.webm'] })));
  assert.equal(sent[0].list.items[0].url, 'https://cdn.example/a.webm');
});

test('a player that may not have a button downloads nothing', async () => {
  const { ask, sent } = requests([captured('https://cdn.example/clip.mp4')]);
  for (const facts of [player({ width: 10 }), player({ address: 'file:///C:/a.mp4' }), player({ failed: true }), BLOB, null]) {
    const answer = await ask(click(facts));
    assert.equal(answer.state, 'refused');
    assert.ok(answer.message);
  }
  assert.equal(sent.length, 0);
});

test("the engine's refusal, its warning and a relay that's gone reach the button", async () => {
  const refused = requests([], { reply: async () => ({ status: 400, body: { error: { message: 'the list is broken' } } }) });
  assert.deepEqual(await refused.ask(click()), { state: 'refused', message: 'the list is broken' });
  const warned = requests([], { reply: async () => ({ status: 201, body: { batchId: 'b1', warnings: [{ message: 'the link expires soon' }] } }) });
  assert.deepEqual(await warned.ask(click()), { state: 'added', message: 'Added to HubDownload (warning: the link expires soon)' });
  const gone = requests([], { reply: async () => { throw new Error("HubDownload isn't installed for Chrome"); } });
  assert.deepEqual(await gone.ask(click()), { state: 'refused', message: "HubDownload isn't installed for Chrome" });
});

const DRM = { id: 'j1', batchId: 'b1', state: 'failed', error: 'DRM-protected stream: not downloadable' };

test('the page is told that HubDownload is starting, and of a failure after Added, with the number of the click', async () => {
  const { ask, told, noted, watch } = requests([], { reply: async ({ onStarting }) => { onStarting(); return ADDED; } });
  assert.equal((await ask({ ...click(player({ id: 2 })), click: 5 })).state, 'added');
  assert.deepEqual(told, [['D1', { type: 'button-status', click: 5, state: 'starting' }]]);
  watch.event('job', { ...DRM, batchId: 'b2' });
  assert.equal(told.length, 1, "another batch's failure");
  watch.event('job', DRM);
  assert.deepEqual(told[1], ['D1', { type: 'button-failed', click: 5, message: 'DRM-protected stream: not downloadable' }]);
  assert.deepEqual(noted.map(e => [e.event, e.player, e.batch]), [['click', 2, undefined], ['starting', 2, undefined], ['answer', 2, 'b1'], ['failed', 2, 'b1']]);
});

test("a failure before the engine's answer is the answer", async () => {
  const { ask, told, noted } = requests([], { reply: async ({ watch }) => { watch.event('job', DRM); return ADDED; } });
  assert.deepEqual(await ask({ ...click(), click: 1 }), { state: 'refused', message: 'DRM-protected stream: not downloadable' });
  assert.deepEqual(told, []);
  assert.equal(noted.at(-1).batch, 'b1', 'the history still names the batch');
});

test('the history says why each player has a button or not (16.8)', async () => {
  const { ask, noted } = requests();
  await ask({ type: 'button-players', players: [player({ id: 1 }), player({ id: 2, width: 90, height: 160, length: null }), { ...BLOB, id: 3, length: 'endless' }] });
  assert.deepEqual(noted.map(e => [e.tabId, e.event, e.frame, e.site, e.player, e.button, e.reason, e.width, e.length]), [
    [7, 'player', 'D1', 'https://a.example/watch', 1, true, 'file', 640, 60],
    [7, 'player', 'D1', 'https://a.example/watch', 2, false, 'too-small', 90, null],
    [7, 'player', 'D1', 'https://a.example/watch', 3, false, 'no-playlist', 640, 'endless'],
  ]);
  assert.equal(noted[0].address, 'https://cdn.example/clip.mp4');
});

test('the history has a click and its answer, with the batch and the time it took', async () => {
  const { ask, noted } = requests();
  assert.deepEqual(await ask(click(player({ id: 4 }))), { state: 'added', message: 'Added to HubDownload' }, 'the page is not told the batch');
  assert.deepEqual(noted.map(e => [e.event, e.player, e.state, e.batch, e.ms > 0]), [['click', 4, undefined, undefined, false], ['answer', 4, 'added', 'b1', true]]);
  const refusing = requests([], { reply: async () => { throw new Error('no https://x.example/k/a.mp4?sig=SECRET'); } });
  await refusing.ask(click());
  assert.equal(refusing.noted.at(-1).message, 'no https://x.example/…/a.mp4');
});

test('the history takes the known events of our script only, and their known facts', async () => {
  const { ask, noted } = requests();
  await ask({ type: 'button-event', event: 'shown', player: 1, cause: 'hover', left: 10.4, top: 8, windowWidth: 560, windowHeight: 315, extra: 'no' });
  await ask({ type: 'button-event', event: 'error', message: 'failed at https://x.example/k/a.js?sig=SECRET' });
  for (const event of ['player', 'answer', 'toString', undefined]) await ask({ type: 'button-event', event, state: 'added' });
  assert.deepEqual(noted.map(({ tabId, at, frame, site, ...facts }) => facts), [
    { event: 'shown', player: 1, cause: 'hover', left: 10, top: 8, windowWidth: 560, windowHeight: 315 },
    { event: 'error', player: null, message: 'failed at https://x.example/…/a.js' },
  ]);
  const hidden = requests([], { resolving: true });
  await hidden.ask({ type: 'button-players', players: [player()] });
  await hidden.ask({ type: 'button-event', event: 'mouse' });
  assert.deepEqual(hidden.noted, [], "a tab HubDownload opened itself has no history");
});

// --- Streams (16.3) ---

const HLS = (url, documents) => ({ ...captured(url, documents, 'playlist'), tag: 'HLS' });
const MASTER = 'https://a.example/film/master.m3u8';
const masterText = '#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n360p.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=2\n1080p.m3u8\n';
const mediaText = (seconds) => `#EXTM3U\n#EXTINF:${seconds},\na.ts\n#EXT-X-ENDLIST\n`;
const FILM = [HLS(MASTER), HLS('https://a.example/film/360p.m3u8')];
const FILM_TEXTS = [{ url: MASTER, text: masterText }, { url: 'https://a.example/film/360p.m3u8', text: mediaText(60) }];
const read = (texts, { facts = BLOB, blobPlayers = 1 } = {}) => ({ type: 'button-read', player: facts, blobPlayers, texts });

test("a click on a stream asks the page to read its own document's newest 20 playlists, and downloads nothing yet", async () => {
  const many = Array.from({ length: 25 }, (_, i) => HLS(`https://a.example/${i}.m3u8`));
  const { ask, sent } = requests([...many, HLS('https://other.example/m.m3u8', ['D2']), captured('https://a.example/whole.mp4')]);
  const answer = await ask(click(BLOB));
  assert.deepEqual(answer, { state: 'read', urls: many.slice(5).map(i => i.url) });
  assert.equal(sent.length, 0);
});

test('the stream that fits downloads: its master, with the captured headers', async () => {
  const { ask, sent, noted } = requests(FILM);
  assert.deepEqual(await ask(read(FILM_TEXTS)), { state: 'added', message: 'Added to HubDownload' });
  assert.deepEqual(sent.map(b => b.list.items.map(i => [i.url, i.headers.Referer])), [[[MASTER, 'https://a.example/']]]);
  const { found, sure, streams } = noted.find(e => e.event === 'streams');
  assert.deepEqual([found, sure, streams.map(s => [s.kind, s.length, s.fits, s.address])], [1, true, [['master', 60, true, 'https://a.example/…/master.m3u8']]]);
});

test('a playlist that could not be read has no length: one stream and one player still download', async () => {
  const one = requests([HLS(MASTER)]);
  assert.equal((await one.ask(read([{ url: MASTER, text: null }]))).state, 'added');
  assert.equal(one.sent[0].list.items[0].url, MASTER);
  const two = requests([HLS(MASTER)]);
  assert.notEqual((await two.ask(read([{ url: MASTER, text: null }], { blobPlayers: 2 }))).state, 'added');
  for (const texts of [undefined, 'x', [{}], [{ url: MASTER, text: 5 }]]) assert.equal((await requests([HLS(MASTER)]).ask(read(texts))).state, 'added', 'a broken message reads nothing');
});

test("text the worker didn't ask for changes nothing", async () => {
  const { ask, sent } = requests([...FILM, HLS('https://other.example/m.m3u8', ['D2'])]);
  await ask(read([...FILM_TEXTS, { url: 'https://other.example/m.m3u8', text: mediaText(60) }, { url: 'https://evil.example/x.m3u8', text: `#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n${MASTER}\n` }]));
  assert.deepEqual(sent.map(b => b.list.items[0].url), [MASTER]);
});

const TWINS = [...FILM, HLS('https://a.example/twin/master.m3u8'), HLS('https://a.example/twin/360p.m3u8'), HLS('https://a.example/advert.m3u8')];
const TWIN_TEXTS = [...FILM_TEXTS, { url: 'https://a.example/twin/master.m3u8', text: masterText }, { url: 'https://a.example/twin/360p.m3u8', text: mediaText(60.5) },
  { url: 'https://a.example/advert.m3u8', text: mediaText(8) }];

test('two streams that fit are asked about, and nothing is sent until one is picked', async () => {
  const { ask, sent, noted } = requests(TWINS);
  assert.deepEqual(await ask(read(TWIN_TEXTS)), { state: 'list', list: [
    { url: 'https://a.example/twin/master.m3u8', name: 'twin/master.m3u8', tag: 'HLS', length: 60.5, fits: true },
    { url: MASTER, name: 'film/master.m3u8', tag: 'HLS', length: 60, fits: true },
    { url: 'https://a.example/advert.m3u8', name: 'advert.m3u8', tag: 'HLS', length: 8, fits: false },
  ] });
  assert.equal(sent.length, 0);
  assert.equal((await ask({ type: 'button-pick', player: BLOB, url: MASTER })).state, 'added');
  assert.deepEqual(sent.map(b => b.list.items.map(i => i.url)), [[MASTER]]);
  assert.deepEqual(noted.map(e => [e.event, e.state ?? e.sure ?? e.address]),
    [['streams', false], ['answer', 'list'], ['pick', 'https://a.example/…/master.m3u8'], ['answer', 'added']]);
});

test('several <source> files are asked about, at most 8, each once', async () => {
  const sources = ['https://cdn.example/a.webm', 'https://cdn.example/a.mp4', 'https://cdn.example/a.mp4'];
  const waiting = player({ address: '', length: null, sources });
  const { ask, sent } = requests();
  const { list } = await ask(click(waiting));
  assert.deepEqual(list.map(l => [l.name, l.tag, l.length, l.fits]), [['a.webm', '', null, false], ['a.mp4', '', null, false]]);
  assert.equal(sent.length, 0);
  assert.equal((await ask({ type: 'button-pick', player: waiting, url: sources[1] })).state, 'added');
  assert.deepEqual(sent[0].list.items[0].headers, { Referer: 'https://a.example/watch' });
  const many = player({ address: '', sources: Array.from({ length: 12 }, (_, i) => `https://cdn.example/${i}.mp4`) });
  assert.equal((await ask(click(many))).list.length, 8);
});

test("only a line the list could have is picked: this document's playlist, or the player's own file", async () => {
  const { ask, sent } = requests([...FILM, HLS('https://other.example/m.m3u8', ['D2']), captured('https://a.example/whole.mp4')]);
  const waiting = player({ address: '', sources: ['https://cdn.example/a.webm', 'https://cdn.example/a.mp4'] });
  for (const [facts, url] of [[BLOB, 'https://other.example/m.m3u8'], [BLOB, 'https://a.example/whole.mp4'], [BLOB, 'https://evil.example/x.m3u8'], [BLOB, undefined],
    [waiting, 'https://evil.example/x.mp4'], [waiting, MASTER], [player(), 'https://evil.example/x.mp4'], [{ ...BLOB, width: 5 }, MASTER], [null, MASTER]]) {
    assert.equal((await ask({ type: 'button-pick', player: facts, url })).state, 'refused', String(url));
  }
  assert.equal(sent.length, 0);
});

test('button-read is refused for a player that may not have a button, and for a file', async () => {
  for (const facts of [player(), null, { ...BLOB, length: 'endless' }, { ...BLOB, width: 10 }]) {
    const { ask, sent } = requests(FILM);
    assert.equal((await ask(read(FILM_TEXTS, { facts }))).state, 'refused');
    assert.equal(sent.length, 0);
  }
});

test('an unknown message gets no answer', async () => {
  assert.equal(await requests().ask({ type: 'button-other' }), undefined);
});
