// SPDX-License-Identifier: GPL-3.0-or-later
//
// Checks the on-page download button in a real browser (docs/spec/on_page_button.md, success criteria):
//   node src/extensions/media_sniffer/tests/browser/check_players.mjs [part of a check's name]
//
// It needs Microsoft Edge, Python and ffmpeg (for the demo site). It starts its own demo site and a headless Edge with
// a temporary profile and a copy of the extension whose relay is a stand-in (fake_relay.js), so nothing reaches the
// HubDownload installed on this computer. One line per check; the exit code is 1 when one failed. node --test doesn't
// run it: it takes about a minute.

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import path from 'node:path';
import { sleep, startBrowser, waitFor } from './check_browser.mjs';

const PORT = 8798; // not the demo site's usual one, which may be running
const SITE = `http://127.0.0.1:${PORT}`;
const STREAMS = `${SITE}/streams/players`;
const CHECK_LIMIT_MS = 30000;
const DRM = 'DRM-protected stream: not downloadable';
const LONG_REASON = `stream jobs need ffmpeg: ${'it was not found in C:/Program-Files/ffmpeg/bin or next to hubdl.exe. '.repeat(4)}${'x'.repeat(120)}`;
const POPUP = 'chrome-extension://ijfonjjlkcfegdmelbfncgbhnoicokkl/pages/popup.html'; // the manifest's key fixes the id

let browser;
let served = ''; // what the demo site printed: a line for each stream file it sent

const countServed = (part) => served.split('\n').filter(line => line.includes('/streams/players/') && line.includes(part)).length;

// onPage opens a /players/ page, runs work on it, and closes it.
async function onPage(name, work, size) {
  const page = await browser.open(`${SITE}/players/${name}/`, size);
  try {
    return await work(page);
  } finally {
    await page.close();
  }
}

const waitForButton = (page) => waitFor('the button', async () => (await page.buttons())[0], 10000); // a busy computer loads videos slowly

// clickButton presses the page's only button as a person would, and returns the items HubDownload was sent for it.
async function clickButton(page) {
  const before = (await browser.batches()).length;
  const button = await waitForButton(page);
  await page.click(button.middle);
  await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
  await sleep(200); // a second batch would be a bug
  return (await browser.batches()).slice(before).flatMap(batch => batch.list.items);
}

// setRelay sets what the stand-in relay does (fake_relay.js), until the check ends.
const setRelay = (settings) => browser.askWorker(`Object.assign(checkRelay, ${JSON.stringify(settings)}) && 1`);

// refuse presses the page's button while HubDownload refuses everything with message, and returns the refused button.
async function refuse(page, message) {
  await setRelay({ refuse: message });
  await page.click((await waitForButton(page)).middle);
  return waitFor('the refusal', async () => (await page.buttons()).find(b => b.text === 'Retry'));
}

// readReport is the report of the tab whose address ends with end, as the popup asks for it.
async function readReport(end) {
  const popup = await browser.open(POPUP);
  try {
    const answer = await popup.read(`chrome.tabs.query({}).then(tabs => chrome.runtime.sendMessage({ type: 'problem-report', tabId: tabs.find(t => t.url?.endsWith('${end}')).id }))`);
    assert.equal(answer.ok, true);
    return answer.text;
  } finally {
    await popup.close();
  }
}

// waitForLength waits until a page's player has a video of so many seconds.
const waitForLength = (page, seconds, index = 0) =>
  waitFor(`${seconds} s of video`, () => page.read(`Math.abs(document.querySelectorAll('video')[${index}].duration - ${seconds}) < 1`), 10000);

// clickStream presses the button of a page's stream, and returns the addresses HubDownload was sent.
async function clickStream(page, seconds = 60) {
  await waitForLength(page, seconds);
  return (await clickButton(page)).map(item => item.url);
}

// openList presses the button of a page with two streams, and returns the list's lines.
async function openList(page) {
  await waitForLength(page, 60);
  await waitFor('both masters', () => page.read("performance.getEntriesByType('resource').filter(e => e.name.endsWith('/index.m3u8')).length === 4"));
  await page.move(await page.read("(({ left, top }) => ({ x: left + 60, y: top + 100 }))(document.querySelector('video').getBoundingClientRect())"));
  await page.click((await waitForButton(page)).middle);
  const lines = await waitFor('the list', () => page.lines());
  assert.equal((await page.buttons())[0].text, 'Which one?');
  return lines;
}

// shoot keeps a picture of the page when CHECK_SHOTS names a folder.
const shoot = (page, name) => (process.env.CHECK_SHOTS ? page.screenshot(path.join(process.env.CHECK_SHOTS, name)) : undefined);

// assertNoButton waits long enough for a button to have come.
async function assertNoButton(page, ms = 1500) {
  await sleep(ms);
  assert.deepEqual((await page.buttons()).map(b => b.text), [], 'no button');
}

const CHECKS = {
  'a: one click downloads a file, with the headers the browser used': () => onPage('file', async (page) => {
    const items = await clickButton(page);
    assert.deepEqual(items.map(i => [i.url, i.page, i.title, i.size]),
      [[`${SITE}/videos/demo.mp4`, `${SITE}/players/file/`, 'One video file', 12047950]]);
    assert.equal(items[0].headers.Referer, `${SITE}/players/file/`);
    assert.match(items[0].headers['User-Agent'], /Chrome/);
  }),

  "a: a file that moved downloads from the player's own address": () => onPage('moved', async (page) => {
    const items = await clickButton(page);
    assert.deepEqual(items.map(i => [i.url, i.headers.Referer]), [[`${SITE}/players/moved.mp4`, `${SITE}/players/moved/`]]);
  }),

  'h: decoration has no button, until its sound is turned on': () => onPage('decoration', async (page) => {
    await assertNoButton(page);
    await page.read("document.querySelector('video').muted = false; document.querySelector('video').play().catch(() => {}); 1");
    await waitForButton(page);
    assert.equal((await page.buttons()).length, 1, 'the small one still has none');
  }),

  'l: a portrait video keeps its button when its box narrows': () => onPage('portrait', async (page) => {
    await waitForButton(page);
    await waitFor('the video to narrow', () => page.read("document.querySelector('video').getBoundingClientRect().width === 178"));
    await sleep(600);
    assert.equal((await page.buttons()).length, 1, 'still the intro');
    await sleep(5000);
    assert.equal((await page.buttons()).length, 0, 'the intro is over');
    await page.move(await page.read("(({ left, top }) => ({ x: left + 89, y: top + 200 }))(document.querySelector('video').getBoundingClientRect())"));
    assert.deepEqual((await clickButton(page)).map(i => i.url), [`${SITE}/videos/demo.mp4?clip=portrait`]);
  }),

  'i: a stream without a playlist has no button': () => onPage('no-playlist', async (page) => {
    await waitFor('the stream', () => page.read("Math.round(document.querySelector('video').duration) === 12"));
    await assertNoButton(page);
  }),

  'b: a stream downloads its master, at the first click, and its playlists are read again only then': async () => {
    const before = countServed('/film/');
    await onPage('stream', async (page) => {
      await waitForLength(page, 60);
      await waitForButton(page);
      await waitFor('the pieces', () => page.read("document.querySelector('video').buffered.length && document.querySelector('video').buffered.end(0) > 59"), 20000);
      const loaded = countServed('/film/') - before;
      assert.equal(loaded, 1 + 17 + 18, 'the master, and the playlist, init piece and pieces of 360p (15) and of the sound (16): what the page asks for');
      await page.move({ x: 400, y: 300 }); // the intro is over
      assert.deepEqual(await clickStream(page), [`${STREAMS}/film/master.m3u8`]);
      assert.ok(countServed('/film/') - before - loaded <= 3, 'after the click, the three playlists at most');
    });
  },

  'g: a player in a frame from another address works as any other': () => onPage('iframe', async (page) => {
    const frame = await page.openFrame();
    assert.deepEqual(await clickStream(frame), [`http://localhost:${PORT}/streams/players/film/master.m3u8`]);
  }),

  'c: two players with streams of different lengths each download their own': () => onPage('two-streams', async (page) => {
    for (const [i, name] of ['film', 'short'].entries()) {
      await waitForLength(page, i === 0 ? 60 : 30, i);
      await page.read(`document.querySelectorAll('video')[${i}].scrollIntoView({ block: 'center' }); 1`);
      await sleep(5500); // the intro is over
      await page.move(await page.read(`(({ left, top }) => ({ x: left + 200, y: top + 200 }))(document.querySelectorAll('video')[${i}].getBoundingClientRect())`));
      await waitFor('one button', async () => (await page.buttons()).map(b => b.text).join() === 'Download'); // the other fades out
      assert.deepEqual((await clickButton(page)).map(item => item.url), [`${STREAMS}/${name}/master.m3u8`]);
    }
  }, { height: 1200 }),

  'd: after the advert, one click downloads the video': () => onPage('advert', async (page) => {
    await waitForLength(page, 8);
    await page.read('playFilm(); 1');
    assert.deepEqual(await clickStream(page), [`${STREAMS}/film/master.m3u8`]);
  }),

  'e: the next video downloads the next video': () => onPage('next-video', async (page) => {
    assert.deepEqual(await clickStream(page), [`${STREAMS}/film/master.m3u8`]);
    await page.read("document.querySelector('p button').click(); 1");
    await waitForLength(page, 30);
    await waitFor('Download again', async () => (await page.buttons())[0]?.text === 'Download');
    assert.deepEqual(await clickStream(page, 30), [`${STREAMS}/short/master.m3u8`]);
  }),

  'f: two streams of one length are asked about, and only the picked one downloads': () => onPage('twins', async (page) => {
    await page.read("window.keys = 0; addEventListener('keydown', () => { window.keys++; }); 1");
    const sent = (await browser.batches()).length;
    const lines = await openList(page);
    assert.deepEqual(lines.map(l => l.text).sort(), ['film', 'twin'].map(n => `${n}/master.m3u8 | HLS · 1:00 · same length as this player`));
    await shoot(page, 'list.png');
    await page.press('Escape');
    await waitFor('Esc to close it', async () => !(await page.lines()));
    assert.equal(await page.read('window.keys'), 0, "the page doesn't see the Esc");
    await openList(page);
    await page.click({ x: 40, y: 40 });
    await waitFor('a click elsewhere to close it', async () => !(await page.lines()));
    await openList(page);
    await page.click((await page.buttons())[0].close);
    await waitFor('✕ to close it', async () => !(await page.lines()));
    assert.equal((await page.buttons())[0].text, 'Download', 'the button itself stays');
    assert.equal((await browser.batches()).length, sent, 'nothing is sent yet');
    const twin = (await openList(page)).find(l => l.text.startsWith('twin'));
    const before = (await browser.batches()).length;
    await page.click(twin.middle);
    await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
    assert.deepEqual((await browser.batches()).slice(before).flatMap(b => b.list.items.map(i => i.url)), [`${STREAMS}/twin/master.m3u8`]);
  }),

  'f: the list works with the keyboard': () => onPage('twins', async (page) => {
    const second = (await openList(page))[1];
    const before = (await browser.batches()).length;
    await page.press('ArrowDown');
    await page.press('Enter');
    await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
    const [url] = (await browser.batches()).slice(before).flatMap(b => b.list.items.map(i => i.url));
    assert.ok(url.endsWith(second.text.split(' ')[0]), url);
  }),

  'f: the list stays inside a narrow window': () => onPage('twins', async (page) => {
    const { box } = await openList(page);
    await shoot(page, 'list_375_dark.png');
    assert.ok(box.left >= 0 && box.right <= 375 && box.top >= 0 && box.bottom <= 667, JSON.stringify(box));
  }, { width: 375, height: 667, scheme: 'dark' }),

  'k: a live stream has no button': () => onPage('live', async (page) => {
    await waitFor('the stream', () => page.read("document.querySelector('video').duration === Infinity"));
    await assertNoButton(page);
  }),

  'k: a protected stream is added, and then its failure is on the button': () => onPage('protected', async (page) => {
    await setRelay({ failWith: DRM });
    await waitForLength(page, 60);
    const sent = (await browser.batches()).length;
    await page.click((await waitForButton(page)).middle);
    await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
    const button = await waitFor('the failure', async () => (await page.buttons()).find(b => b.state === 'refused'));
    assert.equal(button.text, 'Retry');
    await page.click(button.mark);
    assert.equal((await waitFor('the reason', () => page.reason())).text, DRM);
    await shoot(page, 'refused.png');
    assert.deepEqual((await browser.batches()).slice(sent).flatMap(b => b.list.items.map(i => i.url)), [`${SITE}/streams/drm/manifest.mpd`]);
    assert.match(await readReport('/players/protected/'), /ADDED after .*\n.*FAILED after it was added: DRM-protected stream: not downloadable \(batch b\d+\)/);
  }),

  'a refusal: Retry asks again, and the reason opens, stays and closes': () => onPage('file', async (page) => {
    const { mark } = await refuse(page, LONG_REASON);
    await sleep(6000);
    await page.move({ x: 20, y: 20 });
    await sleep(300);
    assert.equal((await page.buttons())[0]?.text, 'Retry', 'it stays, without the mouse');
    await page.click(mark);
    const { text, box } = await waitFor('the reason', () => page.reason());
    assert.equal(text, LONG_REASON);
    assert.ok(box.left >= 0 && box.right <= 375 && box.top >= 0 && box.bottom <= 667, JSON.stringify(box));
    await shoot(page, 'refused_375_dark.png');
    await page.press('Escape');
    await waitFor('Esc to close it', async () => !(await page.reason()));
    for (const [name, point] of [['⚠', mark], ['a click elsewhere', { x: 20, y: 600 }], ['✕', (await page.buttons())[0].close]]) {
      await page.click(mark);
      await waitFor('the reason', () => page.reason());
      await page.click(point);
      await waitFor(`${name} to close it`, async () => !(await page.reason()));
      assert.equal((await page.buttons())[0].text, 'Retry', 'the button itself stays');
    }
    await setRelay({ refuse: '' });
    const before = (await browser.batches()).length;
    await page.click((await page.buttons())[0].middle);
    await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
    assert.equal((await browser.batches()).length, before + 1);
  }, { width: 375, height: 667, scheme: 'dark' }),

  'the reason can be copied on a page without https, and in a frame that may not use the clipboard': async () => {
    const copyReason = async (page, message) => {
      await page.click((await refuse(page, message)).mark);
      await page.click((await waitFor('the reason', () => page.reason())).copy.middle);
      await waitFor('Copied', async () => (await page.reason()).copy.text === 'Copied');
      assert.equal(await browser.clipboard(`${SITE}/players/no-players/`), message);
    };
    const plain = await browser.open(`http://plain.test:${PORT}/players/audio/`);
    try {
      assert.equal(await plain.read('isSecureContext'), false);
      await plain.read("addEventListener('copy', (e) => { e.preventDefault(); e.clipboardData.setData('text/plain', 'the page'); }); 1");
      await copyReason(plain, 'refused on a plain page');
    } finally {
      await plain.close();
    }
    await onPage('iframe', async (page) => {
      const frame = await page.openFrame();
      await waitForLength(frame, 60);
      await page.send('Page.bringToFront');
      await copyReason(frame, 'refused in a frame');
    });
    await onPage('file', (page) => copyReason(page, 'refused on a page of its own'));
  },

  'with HubDownload not running, one click starts it and adds the download': () => onPage('file', async (page) => {
    await waitForButton(page);
    await browser.askWorker('checkRelay.stop()');
    const before = (await browser.batches()).length;
    await page.click((await waitForButton(page)).middle);
    await waitFor('Starting', async () => (await page.buttons())[0]?.text === 'Starting HubDownload…');
    await shoot(page, 'starting.png');
    await waitFor('Added', async () => (await page.buttons())[0]?.text === 'Added');
    assert.equal((await browser.batches()).length, before + 1, 'one download');
  }),

  'j: an audio bar has its button above it': () => onPage('audio', async (page) => {
    const { box } = await waitForButton(page);
    const bar = await page.read("(({ top, right }) => ({ top, right }))(document.querySelector('audio').getBoundingClientRect())");
    assert.ok(box.bottom <= bar.top && Math.abs(box.right - bar.right) < 2, JSON.stringify({ box, bar }));
    assert.deepEqual((await clickButton(page)).map(i => i.url), [`${SITE}/players/tone.wav`]);
  }),

  'a file that has not loaded yet downloads': () => onPage('source', async (page) => {
    assert.deepEqual((await clickButton(page)).map(i => [i.url, i.headers.Referer]),
      [[`${SITE}/videos/demo.mp4?file=only`, `${SITE}/players/source/`]]);
  }),

  'of several files not loaded yet, the one Chrome chose downloads': () => onPage('sources', async (page) => {
    assert.deepEqual((await clickButton(page)).map(i => i.url), [`${SITE}/videos/demo.mp4?file=first`]);
  }),

  "a page that watches every click doesn't see the button's": () => onPage('busy', async (page) => {
    await page.read("window.seen = []; for (const type of ['click', 'mousedown', 'mouseup', 'pointerdown', 'pointerup']) document.addEventListener(type, () => seen.push(type)); 1");
    assert.equal((await clickButton(page)).length, 1);
    assert.deepEqual(await page.read('window.seen'), [], 'nothing on the document either');
    assert.deepEqual(await page.read("[document.getElementById('seen').textContent, document.querySelector('video').paused]"), ['0', true]);
  }),

  "a page that listens on its whole window gets one download per click too": () => onPage('file', async (page) => {
    await page.read("window.seen = 0; addEventListener('click', (e) => { window.seen++; e.preventDefault(); }, true); 1");
    assert.equal((await clickButton(page)).length, 1);
  }),

  "a page's script can't press the button": () => onPage('file', async (page) => {
    await waitForButton(page);
    const before = (await browser.batches()).length;
    const reached = await page.read(`(() => {
      const hosts = [...document.documentElement.children].filter(e => !['HEAD', 'BODY'].includes(e.tagName));
      const { x, y } = { x: 672, y: 200 };
      for (const e of [...hosts, document.elementFromPoint(x, y)]) {
        e.click();
        for (const type of ['pointerdown', 'mousedown', 'mouseup', 'click']) e.dispatchEvent(new MouseEvent(type, { bubbles: true, composed: true, clientX: x, clientY: y }));
      }
      return hosts.map(e => [e.shadowRoot, e.outerHTML]);
    })()`);
    assert.deepEqual(reached, [[null, '<div></div>']], 'one element, and the page sees nothing in it');
    await sleep(300);
    assert.equal((await browser.batches()).length, before);
    assert.equal((await page.buttons())[0].text, 'Download');
  }),

  'the button shows for 5 s, then under the mouse for 3 s, and ✕ closes it': () => onPage('file', async (page) => {
    await waitForButton(page);
    await sleep(4000);
    assert.equal((await page.buttons()).length, 1, 'still the intro');
    await sleep(1800);
    assert.equal((await page.buttons()).length, 0, 'the intro is over');
    await page.move({ x: 300, y: 400 });
    const button = await waitForButton(page);
    await sleep(3500);
    assert.equal((await page.buttons()).length, 0, 'the mouse stopped');
    await page.move({ x: 310, y: 400 });
    await waitForButton(page);
    await page.click(button.close);
    await sleep(300);
    await page.move({ x: 320, y: 400 });
    await sleep(300);
    assert.equal((await page.buttons()).length, 0, 'closed');
  }),

  'the intro waits until the player is on screen': () => onPage('far-down', async (page) => {
    await assertNoButton(page, 2000);
    await page.read("document.querySelector('video').scrollIntoView({ block: 'center' }); 1");
    await waitForButton(page);
  }),

  'after Added, another video can be downloaded': () => onPage('file', async (page) => {
    await clickButton(page);
    await page.read("document.querySelector('video').src = '/videos/demo.mp4?next'; 1");
    await waitFor('Download again', async () => (await page.buttons())[0]?.text === 'Download');
    assert.deepEqual((await clickButton(page)).map(i => i.url), [`${SITE}/videos/demo.mp4?next`]);
  }),

  'Copy report says why a player has no button, what came of a click, and no secret': () => onPage('portrait', async (page) => {
    await waitForButton(page);
    await sleep(6200); // the intro is over
    await page.move({ x: 400, y: 300 });
    await clickButton(page);
    await page.read("document.querySelector('video').style.width = '90px'; 1");
    await waitFor('the button to go', async () => (await page.buttons()).length === 0);
    const report = await readReport('/players/portrait/');
    if (process.env.CHECK_SHOTS) console.log(report);
    const lines = report.split('\n').map(line => line.trim().replace(/^[\d:.]+ +/, ''));
    const steps = ['A1 video  BUTTON: it plays a file. 560 x 315', 'A1  the button shows by itself', 'A  the mouse moved', 'A1  the button shows under the mouse',
      'A1  CLICK. ', 'A1  ADDED after ', 'A1 video  NO BUTTON: too small'].map(start => lines.findIndex(line => line.startsWith(start)));
    assert.ok(steps.every((at, i) => at > (steps[i - 1] ?? 0)), `${steps}\n${report}`);
    assert.match(report, /demo\.mp4 #[0-9a-f]{8} = media 1/);
    assert.doesNotMatch(report, /clip=portrait|A portrait video|Cookie|Mozilla/);
  }),

  "the popup's Copy report shows the text it copied": async () => {
    const popup = await browser.open(POPUP, { width: 400, height: 600 });
    try {
      const box = await popup.read("(({ left, top, width, height }) => ({ x: left + width / 2, y: top + height / 2 }))(document.getElementById('copyReport').getBoundingClientRect())");
      await popup.click(box);
      const text = await waitFor('the report', () => popup.read("document.getElementById('reportText').value"));
      assert.match(text, /^HubDownload problem report\n/);
      assert.match(text, /HubDownload: running, version check/);
      await waitFor('the note', () => popup.read("/Copied|Ctrl\\+C/.test(document.getElementById('reportNote').textContent)"));
      await shoot(popup, 'popup.png');
    } finally {
      await popup.close();
    }
  },

  'players in web components have a button, also one that is built by a click': () => onPage('shadow', async (page) => {
    const middleOf = (id) => page.read(`(({ left, top }) => ({ x: left + 300, y: top + 180 }))(videos.${id}.getBoundingClientRect())`);
    for (const id of ['open', 'closed']) {
      await page.read(`videos.${id}.scrollIntoView({ block: 'center' }); 1`);
      const at = await middleOf(id);
      await waitFor(`a button on the ${id} one`, async () => { await page.move(at); return (await page.buttons()).some(b => Math.abs(b.middle.y - at.y) < 180); });
    }
    await sleep(Math.max(0, 11000 - await page.read('performance.now()'))); // the last timed search is over, and the intros
    await page.read("document.querySelector('p button').scrollIntoView({ block: 'center' }); 1");
    await page.click(await page.read("(({ left, top }) => ({ x: left + 5, y: top + 5 }))(document.querySelector('p button').getBoundingClientRect())"));
    await page.read("videos.late.scrollIntoView({ block: 'center' }); 1");
    await page.move(await middleOf('late'));
    await sleep(1500);
    await page.move(await middleOf('late'));
    await waitFor('only its button', async () => (await page.buttons()).length === 1);
    assert.deepEqual((await clickButton(page)).map(i => i.url), [`${SITE}/videos/demo.mp4?in=late`]);
  }, { height: 1500 }),

  'a player in a frame without an address downloads, with the address of the page around it': () => onPage('srcdoc', async (page) => {
    await page.move({ x: 300, y: 350 });
    assert.deepEqual((await clickButton(page)).map(i => [i.url, i.headers.Referer]), [[`${SITE}/videos/demo.mp4?in=srcdoc`, `${SITE}/players/srcdoc/`]]);
  }),

  'the button comes and goes as the player changes': () => onPage('file', async (page) => {
    const change = async (script, has) => {
      await page.read(`{ const video = document.querySelector('video'); ${script} } 1`);
      await waitFor(`${has ? 'a' : 'no'} button after: ${script}`, async () => {
        await page.move({ x: 300 + Math.round(Math.random() * 20), y: 400 });
        return ((await page.buttons()).length === 1) === has;
      }, 10000);
    };
    await change('', true);
    await change("video.style.width = '150px'", false);
    await change("video.style.width = ''", true);
    await change("video.muted = video.loop = true; video.controls = false", false);
    await change('video.muted = false', true);
    await change('video.muted = true', false);
    await change('video.controls = true', true);
    await change("video.src = '/players/missing.mp4'", false);
    await change("video.src = '/videos/demo.mp4'", true);
    await change("video.removeAttribute('src'); video.innerHTML = '<source src=\"/players/missing.mp4\">'; video.load()", false);
    await change("video.replaceChildren(); video.src = '/videos/demo.mp4'", true);
    await change('window.kept = video; video.remove()', false);
    await page.read('document.body.append(window.kept); 1');
    await waitForButton(page);
  }),

  'no button in fullscreen, and it is back after it': () => onPage('file', async (page) => {
    await waitForButton(page);
    await page.read("document.documentElement.requestFullscreen().then(() => 1)", true); // the whole page: our element would be seen
    await waitFor('no button', async () => (await page.buttons()).length === 0);
    await page.move({ x: 300, y: 400 });
    await sleep(400);
    assert.equal((await page.buttons()).length, 0, 'not under the mouse either');
    await page.read('document.exitFullscreen().then(() => 1)');
    await page.move({ x: 310, y: 400 });
    await waitForButton(page);
  }),

  'an update of the extension takes the old buttons away': async () => {
    const other = await startBrowser(); // the update ends the worker the other checks talk to
    try {
      const page = await other.open(`${SITE}/players/file/`);
      await waitFor('the button', async () => { await page.move({ x: 300 + Math.round(Math.random() * 20), y: 400 }); return (await page.buttons())[0]; }, 10000);
      other.askWorker('chrome.runtime.reload()').catch(() => {});
      await waitFor('it to go', async () => (await page.read("[...document.documentElement.children].filter(e => !['HEAD', 'BODY'].includes(e.tagName)).length")) === 0);
    } finally {
      await other.close();
    }
  },

  'the switch in the popup takes every button away at once, and brings them back': async () => {
    const pages = [await browser.open(`${SITE}/players/file/`), await browser.open(`${SITE}/players/audio/`)];
    const popup = await browser.open(POPUP, { width: 400, height: 600 });
    const opened = [...pages, popup];
    const flip = async () => {
      await popup.send('Page.bringToFront');
      await popup.click(await popup.read("(({ left, top }) => ({ x: left + 60, y: top + 8 }))(document.getElementById('onPage').parentElement.getBoundingClientRect())"));
    };
    const countHosts = (page) => page.read("[...document.documentElement.children].filter(e => !['HEAD', 'BODY'].includes(e.tagName)).length");
    try {
      for (const page of pages) {
        await page.send('Page.bringToFront');
        await waitForButton(page);
      }
      assert.equal(await popup.read("document.getElementById('onPage').checked"), true, 'on by default');
      await flip();
      for (const page of pages) await waitFor('no button', async () => (await countHosts(page)) === 0);
      await shoot(popup, 'popup_switch.png');
      const later = await browser.open(`${SITE}/players/source/`);
      opened.push(later);
      await later.move({ x: 300, y: 300 });
      await sleep(1000);
      assert.equal(await countHosts(later), 0, 'a page opened meanwhile has none');
      assert.match(await readReport('/players/file/'), /SWITCHED OFF in the popup[^]*the buttons were switched off/);
      await flip();
      for (const page of [...pages, later]) {
        await page.send('Page.bringToFront');
        await waitForButton(page);
      }
      assert.equal((await clickButton(pages[0])).length, 1, 'and they work');
    } finally {
      await browser.askWorker("chrome.storage.local.remove('onPageButton')");
      for (const page of opened) await page.close();
    }
  },

  'ten players: one button under the mouse': () => onPage('crowd', async (page) => {
    await waitForButton(page);
    await sleep(5600);
    await page.move({ x: 300, y: 300 });
    await waitForButton(page);
    assert.equal((await page.buttons()).length, 1);
  }),
};

function startSite() {
  const site = spawn('python', [path.resolve(import.meta.dirname, '../../../../../tests/demo_site/server.py')],
    { env: { ...process.env, DEMO_PORT: String(PORT), PYTHONUNBUFFERED: '1' }, stdio: ['ignore', 'pipe', 'ignore'] });
  site.stdout.setEncoding('utf8').on('data', (text) => { served += text; });
  site.on('error', (err) => console.error(`the demo site didn't start: ${err.message}`));
  return site;
}

// waitForSniffer opens pages until one's video is captured: in the first second after the extension is installed, Chrome
// doesn't tell it about requests yet.
async function waitForSniffer() {
  await waitFor('the sniffer to listen', () => onPage('file', async () => {
    await sleep(300);
    return browser.askWorker("chrome.storage.session.get(null).then(all => Object.keys(all).some(key => key.startsWith('tab:')))");
  }), 20000);
}

// within fails when work takes longer than ms, so one stuck check can't keep the browser open.
function within(work, ms) {
  let timer;
  const late = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`took longer than ${ms / 1000} s`)), ms); });
  return Promise.race([work, late]).finally(() => clearTimeout(timer));
}

async function main() {
  const wanted = Object.entries(CHECKS).filter(([name]) => name.includes(process.argv[2] ?? ''));
  const site = startSite();
  let failed = 0;
  try {
    // The first run makes the demo's video and streams, which takes a while.
    await waitFor('the demo site', () => fetch(`${SITE}/players/`).then(r => r.ok, () => false), 120000);
    browser = await startBrowser();
    await waitForSniffer();
    for (const [name, check] of wanted) {
      try {
        await within(check(), CHECK_LIMIT_MS);
        console.log(`ok    ${name}`);
      } catch (err) {
        failed++;
        console.log(`FAIL  ${name}\n      ${err.message.replaceAll('\n', '\n      ')}`);
      }
      await setRelay({ refuse: '', failWith: '' });
    }
  } finally {
    await browser?.close();
    site.kill();
  }
  console.log(`${wanted.length - failed} of ${wanted.length} checks passed`);
  return failed || !wanted.length ? 1 : 0;
}

process.exit(await main().catch((err) => {
  console.error(err.message);
  return 1;
}));
