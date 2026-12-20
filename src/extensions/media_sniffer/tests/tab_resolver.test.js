// SPDX-License-Identifier: GPL-3.0-or-later
// node --test "src/extensions/media_sniffer/tests/*.test.js"

import { test as nodeTest } from 'node:test';

// A resolve that never settles must fail the run, not hang it.
const test = (name, fn) => nodeTest(name, { timeout: 5000 }, fn);
import assert from 'node:assert/strict';
import { classify } from '../lib/detect.js';
import { pick, mediaOf, isChallenge, probeMedia, clickPoster, Watch, TabResolver, TIMES } from '../lib/tab_resolver.js';

// item is one request as background.js hands it over: classify's answer plus what was captured.
function item(url, { contentType = 'video/mp4', size = 1000, referer = 'https://site.example/watch' } = {}) {
  const found = classify(url, contentType);
  assert.ok(found, `${url} isn't media`);
  return {
    url, contentType, size,
    requestHeaders: [
      { name: 'Referer', value: referer },
      { name: 'User-Agent', value: 'Mozilla/5.0 Chrome/140' },
      { name: 'Authorization', value: 'Bearer SECRET' },
      { name: 'Accept', value: '*/*' },
    ],
    ...found,
  };
}

function tabOf(...items) {
  const w = new Watch(0);
  for (const i of items) w.recordSeen(i, 0);
  return w.tab;
}

// --- pick -----------------------------------------------------------------------

test('the largest video wins', () => {
  const answer = pick(tabOf(
    item('https://cdn.example/preview.mp4', { size: 2_000 }),
    item('https://cdn.example/movie.mp4', { size: 90_000_000 }),
    item('https://cdn.example/ad.webm', { contentType: 'video/webm', size: 5_000_000 }),
  ));
  assert.equal(answer.status, 'found');
  assert.equal(answer.media.url, 'https://cdn.example/movie.mp4');
  assert.equal(answer.media.size, 90_000_000);
});

test('a video beats a bigger audio file; audio alone is picked by size', () => {
  const song = item('https://cdn.example/song.flac', { contentType: 'audio/flac', size: 50_000_000 });
  const clip = item('https://cdn.example/clip.mp4', { size: 1_000 });
  assert.equal(pick(tabOf(song, clip)).media.url, 'https://cdn.example/clip.mp4');
  const small = item('https://cdn.example/a.mp3', { contentType: 'audio/mpeg', size: 10 });
  const named = item('https://cdn.example/b.m4a', { contentType: 'application/octet-stream', size: 20 });
  assert.equal(pick(tabOf(small, named)).media.url, 'https://cdn.example/b.m4a');
});

test('unknown sizes lose to known ones, and the first seen wins a tie', () => {
  assert.equal(pick(tabOf(item('https://c.example/a.mp4', { size: null }), item('https://c.example/b.mp4', { size: 5 }))).media.url,
    'https://c.example/b.mp4');
  assert.equal(pick(tabOf(item('https://c.example/a.mp4', { size: 5 }), item('https://c.example/b.mp4', { size: 5 }))).media.url,
    'https://c.example/a.mp4');
});

test('segments never count: they are skipped next to a file, and alone they are a stream', () => {
  const segments = [item('https://c.example/s/seg-1.ts', { contentType: 'video/mp2t', size: 9e9 }),
    item('https://c.example/s/init.mp4', { size: 9e9 }), item('https://c.example/s/chunk-2.m4s', { size: 9e9 })];
  assert.equal(pick(tabOf(...segments, item('https://c.example/small.mp4', { size: 3 }))).media.url, 'https://c.example/small.mp4');
  assert.deepEqual(pick(tabOf(...segments)), { status: 'stream' });
});

// Spec v2 contract 9: a playlist is found, and the engine downloads it as a stream; a file still wins.
test('a playlist is found (the first one, with its request headers); a file still wins', () => {
  const playlist = item('https://c.example/s/master.m3u8', { contentType: 'application/vnd.apple.mpegurl', size: 900 });
  const variant = item('https://c.example/s/720p/index.m3u8', { contentType: 'application/vnd.apple.mpegurl' });
  const found = pick(tabOf(playlist, variant, item('https://c.example/s/seg-1.ts', { contentType: 'video/mp2t' }), item('blob:https://c.example/1')));
  assert.equal(found.status, 'found');
  assert.equal(found.media.url, 'https://c.example/s/master.m3u8', 'the master: a player fetches it first');
  assert.equal(found.media.contentType, 'application/vnd.apple.mpegurl');
  assert.equal(found.media.size, undefined, "the playlist's own size is not the video's");
  assert.equal(pick(tabOf(item('https://c.example/d/manifest.mpd', { contentType: 'application/dash+xml' }))).media.url, 'https://c.example/d/manifest.mpd');
  assert.equal(pick(tabOf(playlist, item('https://c.example/full.mp4'))).media.url, 'https://c.example/full.mp4');
});

test('blob: only gives stream; nothing gives null', () => {
  const w = new Watch(0);
  assert.equal(pick(w.tab), null);
  w.probed([{ elements: 1, blobs: ['blob:https://site.example/1234'] }, null, { elements: 0, blobs: [] }], 0);
  assert.deepEqual(pick(w.tab), { status: 'stream' });
});

test('the media takes only Referer and User-Agent from its request', () => {
  const media = mediaOf(item('https://cdn.example/v.mp4?sig=1', { size: 42 }));
  assert.deepEqual(media, {
    url: 'https://cdn.example/v.mp4?sig=1', contentType: 'video/mp4', size: 42,
    headers: { Referer: 'https://site.example/watch', 'User-Agent': 'Mozilla/5.0 Chrome/140' },
  });
  const bare = mediaOf({ url: 'https://cdn.example/v.mp4', size: null, requestHeaders: [] });
  assert.deepEqual(bare, { url: 'https://cdn.example/v.mp4', contentType: '', headers: {} });
});

test('the bot check is Cf-Mitigated: challenge, in any case', () => {
  assert.equal(isChallenge([{ name: 'cf-mitigated', value: 'challenge' }]), true);
  assert.equal(isChallenge([{ name: 'CF-Mitigated', value: ' Challenge ' }]), true);
  assert.equal(isChallenge([{ name: 'Cf-Mitigated', value: 'other' }]), false);
  assert.equal(isChallenge([]), false);
  assert.equal(isChallenge(undefined), false);
});

// --- probeMedia -------------------------------------------------------------------------

test('probeMedia lists blob: sources and plays every element muted when asked', () => {
  const played = [];
  const element = (src, play) => ({ currentSrc: src, src: '', muted: false, play });
  const elements = [
    element('blob:https://site.example/abc', () => { played.push('a'); return Promise.reject(new Error('NotAllowedError')); }),
    element('https://cdn.example/v.mp4', () => { played.push('b'); return undefined; }),
    element('', () => { throw new Error('refused'); }),
  ];
  globalThis.document = { querySelectorAll: (sel) => { assert.equal(sel, 'video, audio'); return elements; } };
  try {
    assert.deepEqual(probeMedia(false), { elements: 3, blobs: ['blob:https://site.example/abc'] });
    assert.deepEqual(played, []);
    assert.equal(elements[0].muted, false);
    assert.deepEqual(probeMedia(true), { elements: 3, blobs: ['blob:https://site.example/abc'] });
    assert.deepEqual(played, ['a', 'b']);
    assert.ok(elements.every(e => e.muted));
  } finally {
    delete globalThis.document;
  }
});

// --- Watch: the clock ---------------------------------------------------------------------

const kinds = (actions) => actions.map(a => a.do === 'probe' ? `probe:${a.play}` : a.do);

test('nothing on the page: play() at 5 s after loading, then the user at 15 s, then timeout at 10 min', () => {
  assert.equal(TIMES.play, 5_000);
  assert.equal(TIMES.needsYou, 15_000);
  const w = new Watch(0);
  assert.deepEqual(w.step(0), []);
  w.loaded(2_000);
  assert.deepEqual(w.step(2_000), []);
  assert.equal(w.next, 7_000);
  assert.deepEqual(w.step(6_999), []);
  assert.deepEqual(kinds(w.step(7_000)), ['probe:true']);
  assert.equal(w.next, 17_000);
  assert.deepEqual(w.step(12_000), []); // play() only once
  assert.deepEqual(w.step(16_999), []);
  assert.deepEqual(kinds(w.step(17_000)), ['front', 'needs-you', 'probe:false']);
  assert.equal(w.next, TIMES.giveUp);
  assert.deepEqual(w.step(300_000), []); // asks for the user once
  assert.deepEqual(w.step(TIMES.giveUp), [{ do: 'finish', reply: { status: 'timeout' } }]);
  assert.equal(w.next, null);
  assert.deepEqual(w.step(TIMES.giveUp + 1), []);
});

test('a page still loading counts from the tab opening, and a late load moves the clock', () => {
  const w = new Watch(1_000);
  assert.deepEqual(w.step(1_000), []);
  assert.equal(w.next, 6_000);
  w.loaded(3_000); // only the first load counts
  w.loaded(5_000);
  w.step(3_000);
  assert.equal(w.next, 8_000);
});

test('a find answers after settling, with the largest file seen by then', () => {
  const w = new Watch(0);
  w.loaded(0);
  w.recordSeen(item('https://c.example/small.mp4', { size: 10 }), 4_000);
  assert.deepEqual(w.step(4_000), []);
  assert.equal(w.next, 4_000 + TIMES.settle);
  w.recordSeen(item('https://c.example/big.mp4', { size: 99 }), 5_000);
  w.recordSeen(item('https://c.example/huge.mp4', { size: 999 }), 7_500); // still settling
  const [finish] = w.step(7_000);
  assert.equal(finish.do, 'finish');
  assert.equal(finish.reply.media.url, 'https://c.example/huge.mp4');
});

test('something found means no play() and no asking for the user', () => {
  const w = new Watch(0);
  w.loaded(0);
  w.recordSeen(item('https://c.example/s/master.m3u8', { contentType: 'application/x-mpegurl' }), 1_000);
  assert.deepEqual(w.step(1_000), []);
  assert.deepEqual(w.step(3_999), []);
  const [finish] = w.step(4_000);
  assert.equal(finish.do, 'finish');
  assert.equal(finish.reply.status, 'found');
  assert.equal(finish.reply.media.url, 'https://c.example/s/master.m3u8');
});

test('a file seen just before the 5 s mark: no play() while it settles', () => {
  const w = new Watch(0);
  w.loaded(0);
  w.recordSeen(item('https://c.example/v.mp4'), 4_000);
  assert.deepEqual(w.step(5_000), []);
  assert.equal(w.next, 7_000);
  assert.equal(w.step(7_000)[0].do, 'finish');
});

test('segments alone settle as a stream', () => {
  const w = new Watch(0);
  w.recordSeen(item('https://c.example/s/seg-1.ts', { contentType: 'video/mp2t' }), 100);
  assert.deepEqual(w.step(100 + TIMES.settle), [{ do: 'finish', reply: { status: 'stream' } }]);
});

test('a bot check asks for the user at once, and finding goes on', () => {
  const w = new Watch(0);
  w.challenged();
  assert.deepEqual(kinds(w.step(500)), ['front', 'needs-you']);
  assert.deepEqual(kinds(w.step(10_000)), ['probe:true']); // no second needs-you
  w.recordSeen(item('https://c.example/v.mp4'), 60_000); // the user passed the check and played it
  assert.equal(w.step(60_000 + TIMES.settle)[0].reply.status, 'found');
});

test('when the user closes the tab, what it showed is the answer', () => {
  const w = new Watch(0);
  assert.deepEqual(w.answer(), { status: 'closed' });
  w.recordSeen(item('https://c.example/v.mp4'), 1);
  assert.equal(w.answer().status, 'found');
});

// --- TabResolver --------------------------------------------------------------------------

// A fake clock: timers run when the test moves time on.
function clock() {
  let now = 0;
  let nextId = 1;
  const timers = new Map();
  return {
    now: () => now,
    timers: {
      setTimeout(fn, ms) { const id = nextId++; timers.set(id, { at: now + ms, fn }); return id; },
      clearTimeout(id) { timers.delete(id); },
    },
    async advance(ms) {
      const end = now + ms;
      for (;;) {
        const due = [...timers.entries()].filter(([, t]) => t.at <= end).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        timers.delete(due[0]);
        now = due[1].at;
        due[1].fn();
        await flush();
      }
      now = end;
      await flush();
    },
    pending: () => timers.size,
  };
}

const flush = () => new Promise(resolve => setImmediate(resolve));

function fakeChrome({ createFails = false, probeResults = [{ result: { elements: 0, blobs: [] } }] } = {}) {
  const calls = [];
  let nextTab = 40;
  return {
    calls,
    tabs: {
      async create(opts) {
        calls.push(['create', opts]);
        if (createFails) throw new Error('No current window');
        return { id: nextTab++, windowId: 3, status: 'loading' };
      },
      async update(id, opts) { calls.push(['update', id, opts]); return {}; },
      async remove(id) { calls.push(['remove', id]); },
    },
    windows: { async update(id, opts) { calls.push(['window', id, opts]); return {}; } },
    scripting: {
      async executeScript(opts) {
        calls.push(['script', opts.target, opts.args, opts.func === probeMedia]);
        return probeResults;
      },
    },
  };
}

function resolver(fake, c, extra = {}) {
  return new TabResolver({ tabs: fake.tabs, windows: fake.windows, scripting: fake.scripting, timers: c.timers, now: c.now, ...extra });
}

test('opens a muted background tab, answers with the media it plays, and closes the tab', async () => {
  const fake = fakeChrome();
  const c = clock();
  const tabsSeen = [];
  const r = resolver(fake, c, { onTabs: (ids) => tabsSeen.push(ids) });
  const answer = r.resolve('https://site.example/watch');
  await flush();
  assert.deepEqual(fake.calls.slice(0, 2), [['create', { url: 'https://site.example/watch', active: false }], ['update', 40, { muted: true }]]);
  assert.ok(r.has(40));
  r.loaded(40);
  r.recordSeen(99, item('https://other.example/not-this.mp4', { size: 9e9 })); // another tab
  r.recordSeen(40, item('https://cdn.example/v.mp4', { size: 77 }));
  await c.advance(TIMES.settle);
  const reply = await answer;
  assert.equal(reply.status, 'found');
  assert.equal(reply.media.url, 'https://cdn.example/v.mp4');
  assert.deepEqual(fake.calls.at(-1), ['remove', 40]);
  assert.equal(r.has(40), false);
  assert.deepEqual(tabsSeen, [[40], []]);
  assert.equal(c.pending(), 0);
});

test('nothing found: play() in every frame at 10 s, then the tab comes forward with needs-you', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  let asked = 0;
  const answer = r.resolve('https://site.example/members', { needsYou: () => asked++ });
  await flush();
  r.loaded(40);
  await c.advance(TIMES.play);
  assert.deepEqual(fake.calls.filter(x => x[0] === 'script'), [['script', { tabId: 40, allFrames: true }, [true], true]]);
  assert.equal(asked, 0);
  await c.advance(TIMES.needsYou - TIMES.play);
  assert.equal(asked, 1);
  assert.ok(fake.calls.some(x => x[0] === 'update' && x[2].active === true));
  assert.ok(fake.calls.some(x => x[0] === 'window' && x[1] === 3 && x[2].focused === true));
  assert.deepEqual(fake.calls.filter(x => x[0] === 'script').map(x => x[2]), [[true], [false]]);
  r.removed(40); // the user closes it
  assert.deepEqual(await answer, { status: 'closed' });
  assert.equal(fake.calls.filter(x => x[0] === 'remove').length, 0); // already gone
  assert.equal(c.pending(), 0);
});

test('a blob: player found by the probe answers stream', async () => {
  const fake = fakeChrome({ probeResults: [{ result: { elements: 1, blobs: ['blob:https://site.example/x'] } }, { result: null }] });
  const c = clock();
  const r = resolver(fake, c);
  const answer = r.resolve('https://site.example/live');
  await flush();
  await c.advance(TIMES.play + TIMES.settle);
  assert.deepEqual(await answer, { status: 'stream' });
});

test('a bot check brings the tab forward at once', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  let asked = 0;
  r.resolve('https://site.example/watch', { needsYou: () => asked++ });
  await flush();
  r.challenged(40);
  assert.equal(asked, 1);
  assert.ok(fake.calls.some(x => x[0] === 'update' && x[2].active === true));
  r.challenged(40);
  assert.equal(asked, 1);
});

test('the user closing the tab after the video played answers with it', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  const answer = r.resolve('https://site.example/watch');
  await flush();
  r.recordSeen(40, item('https://cdn.example/v.mp4'));
  r.removed(40);
  assert.equal((await answer).status, 'found');
});

test('a cancel closes the tab; an aborted signal never opens one', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  const controller = new AbortController();
  const answer = r.resolve('https://site.example/watch', { signal: controller.signal });
  await flush();
  controller.abort();
  assert.deepEqual(await answer, { status: 'closed' });
  assert.deepEqual(fake.calls.at(-1), ['remove', 40]);
  assert.equal(r.has(40), false);
  assert.equal(c.pending(), 0);

  const done = new AbortController();
  done.abort();
  assert.deepEqual(await r.resolve('https://site.example/x', { signal: done.signal }), { status: 'closed' });
  assert.equal(fake.calls.filter(x => x[0] === 'create').length, 1);
});

test('a signal aborted while the tab opens closes it at once', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  const controller = new AbortController();
  const answer = r.resolve('https://site.example/watch', { signal: controller.signal });
  controller.abort(); // before tabs.create answered
  assert.deepEqual(await answer, { status: 'closed' });
  assert.deepEqual(fake.calls.at(-1), ['remove', 40]);
  assert.equal(r.has(40), false);
});

test('no window to open a tab in: closed', async () => {
  const fake = fakeChrome({ createFails: true });
  const r = resolver(fake, clock());
  assert.deepEqual(await r.resolve('https://site.example/watch'), { status: 'closed' });
});

test('after 10 minutes: timeout, and the tab closes', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  const answer = r.resolve('https://site.example/watch');
  await flush();
  await c.advance(TIMES.giveUp);
  assert.deepEqual(await answer, { status: 'timeout' });
  assert.deepEqual(fake.calls.at(-1), ['remove', 40]);
});

test('two resolves keep their tabs apart', async () => {
  const fake = fakeChrome();
  const c = clock();
  const r = resolver(fake, c);
  const first = r.resolve('https://a.example/');
  await flush();
  const second = r.resolve('https://b.example/');
  await flush();
  r.recordSeen(41, item('https://cdn.example/b.mp4'));
  r.removed(40);
  assert.deepEqual(await first, { status: 'closed' });
  await c.advance(TIMES.settle);
  assert.equal((await second).media.url, 'https://cdn.example/b.mp4');
});

// --- Poster click (T18d) ------------------------------------------------------------------

test('with click: a probe that finds no media element leads to one click, then play() again', () => {
  const w = new Watch(0, TIMES, true);
  w.loaded(0);
  assert.deepEqual(kinds(w.step(TIMES.play)), ['probe:true']);
  w.probed([{ elements: 0, blobs: [] }, { elements: 0, blobs: [] }], TIMES.play + 50);
  assert.deepEqual(kinds(w.step(TIMES.play + 50)), ['click']);
  assert.equal(w.next, TIMES.play + 50 + TIMES.afterClick);
  assert.deepEqual(w.step(TIMES.play + 1_000), []); // once
  assert.deepEqual(kinds(w.step(TIMES.play + 50 + TIMES.afterClick)), ['probe:true']);
  w.probed([{ elements: 0, blobs: [] }], TIMES.play + 4_000);
  assert.deepEqual(w.step(TIMES.play + 4_000), []); // still nothing: no second click
  assert.deepEqual(kinds(w.step(TIMES.needsYou)), ['front', 'needs-you', 'probe:false']); // the user is the fallback
});

test('no click without the option, with a media element, after a find, or on a bot check', () => {
  const cases = {
    'option off': (w) => { w.click = false; },
    'a media element': (w) => w.probed([{ elements: 1, blobs: [] }], 10),
    'something seen': (w) => w.recordSeen(item('https://c.example/v.mp4'), TIMES.play - 500), // still settling at 10 s
    'a bot check': (w) => w.challenged(),
  };
  for (const [name, change] of Object.entries(cases)) {
    const w = new Watch(0, TIMES, true);
    w.probed([{ elements: 0, blobs: [] }], 0);
    change(w);
    const all = [w.step(TIMES.play), w.step(TIMES.play + TIMES.afterClick)].flat();
    assert.ok(!all.some(a => a.do === 'click'), name);
  }
  const before = new Watch(0, TIMES, true); // nothing probed yet: the page may still make one
  assert.ok(!before.step(5_000).some(a => a.do === 'click'));
});

// A fake page for clickPoster: a 1000×800 window, elements with a box, text and a parent.
function page(build) {
  const events = [];
  const html = { tagName: 'HTML', parentElement: null };
  const body = { tagName: 'BODY', parentElement: html };
  const el = (tagName, { box = [0, 0, 10, 10], text = '', parent = body, matches = false } = {}) => ({
    tagName, textContent: text, parentElement: parent,
    getBoundingClientRect: () => ({ left: box[0], top: box[1], right: box[2], bottom: box[3] }),
    closest: () => (matches ? {} : null),
    dispatchEvent: (e) => { events.push([tagName, e.type, e.clientX, e.clientY, e.bubbles]); return true; },
  });
  const target = build(el);
  Object.assign(globalThis, {
    innerWidth: 1000, innerHeight: 800, window: {},
    document: { visibilityState: 'hidden', body, documentElement: html, elementFromPoint: (x, y) => (x === 500 && y === 400 ? target : null) },
    MouseEvent: class { constructor(type, o) { Object.assign(this, o, { type }); } },
  });
  globalThis.PointerEvent = globalThis.MouseEvent;
  try {
    return { result: clickPoster(), events };
  } finally {
    for (const k of ['innerWidth', 'innerHeight', 'window', 'document', 'MouseEvent', 'PointerEvent']) delete globalThis[k];
  }
}

test('clickPoster clicks a page-filling poster once, in the middle, as a real click would arrive', () => {
  const { result, events } = page((el) => el('MAIN', { box: [0, 0, 1000, 800] }));
  assert.deepEqual(result, { clicked: true, size: '1000x800', visibility: 'hidden', target: 'MAIN' });
  assert.deepEqual(events.map(e => e[1]), ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click']);
  assert.ok(events.every(e => e[0] === 'MAIN' && e[2] === 500 && e[3] === 400 && e[4] === true));
});

test('clickPoster clicks the play icon of a poster, through up to 4 parents', () => {
  const { result, events } = page((el) => {
    const poster = el('DIV', { box: [0, 0, 1000, 800] });
    const button = el('BUTTON', { box: [450, 350, 550, 450], parent: el('DIV', { box: [440, 340, 560, 460], parent: poster }) });
    return el('svg', { box: [470, 370, 530, 430], parent: button });
  });
  assert.equal(result.clicked, true);
  assert.equal(events.length, 5);
  assert.equal(events[0][0], 'svg'); // the event starts where the pointer is and bubbles to the poster
});

test('clickPoster leaves everything else alone', () => {
  const refused = {
    'a link, form or frame': (el) => el('IMG', { box: [0, 0, 1000, 800], matches: true }),
    'text': (el) => el('P', { box: [0, 0, 1000, 800], text: 'x'.repeat(101) }),
    'small, in an ordinary page': (el) => el('IMG', { box: [400, 300, 600, 500] }),
    'only the body fills the page': (el) => el('SPAN', { box: [480, 390, 520, 410] }),
    'too deep': (el) => {
      let parent = el('DIV', { box: [0, 0, 1000, 800] });
      for (let i = 0; i < 5; i++) parent = el('DIV', { box: [400, 300, 600, 500], parent });
      return el('I', { box: [490, 390, 510, 410], parent });
    },
    'nothing there': () => null,
  };
  for (const [name, build] of Object.entries(refused)) {
    const { result, events } = page(build);
    assert.equal(result.clicked, false, name);
    assert.equal(events.length, 0, name);
  }
});

test('TabResolver: with click, the top frame gets one poster click after an empty probe, then play()', async () => {
  const fake = fakeChrome({ probeResults: [{ result: { elements: 0, blobs: [] } }] });
  const c = clock();
  const logs = [];
  const r = resolver(fake, c, { log: (step, details) => logs.push([step, details]) });
  r.resolve('https://www.example/video.g?token=SECRET', { click: true });
  await flush();
  r.loaded(40);
  await c.advance(TIMES.play);
  const clicks = () => fake.calls.filter(x => x[0] === 'script' && !x[3]);
  assert.deepEqual(clicks(), [['script', { tabId: 40 }, undefined, false]]); // top frame, clickPoster
  await c.advance(TIMES.afterClick);
  assert.deepEqual(fake.calls.filter(x => x[0] === 'script' && x[3]).map(x => x[2]), [[true], [true]]);
  assert.equal(clicks().length, 1);
  assert.deepEqual(logs.map(l => l[0]), ['open', 'loaded', 'probe', 'poster click', 'probe']);
  assert.deepEqual(logs[0][1], { tab: 40, host: 'www.example', posterClick: true });
  assert.deepEqual(logs[2][1], { tab: 40, play: true, frames: 1, elements: 0, blobs: 0 });
  assert.doesNotMatch(JSON.stringify(logs), /SECRET|video\.g/, 'the log names the host only');

  const plain = fakeChrome({ probeResults: [{ result: { elements: 0, blobs: [] } }] });
  const c2 = clock();
  const r2 = resolver(plain, c2);
  r2.resolve('https://www.example/video.g?token=x');
  await flush();
  await c2.advance(TIMES.needsYou);
  assert.equal(plain.calls.filter(x => x[0] === 'script' && !x[3]).length, 0, 'no click unless asked');
});
