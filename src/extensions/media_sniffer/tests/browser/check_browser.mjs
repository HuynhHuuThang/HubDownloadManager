// SPDX-License-Identifier: GPL-3.0-or-later
//
// What check_players.mjs needs of a browser: headless Edge with a temporary profile and a temporary copy of the
// extension, driven over the DevTools protocol. No dependency: Node's own WebSocket. (Chrome itself no longer loads an
// extension from the command line; Edge is the same engine and does.)

import { spawn } from 'node:child_process';
import { cpSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

const EXTENSION = path.resolve(import.meta.dirname, '../..');
const EDGE = [process.env['ProgramFiles(x86)'], process.env.ProgramFiles].filter(Boolean)
  .map(dir => path.join(dir, 'Microsoft/Edge/Application/msedge.exe')).find(existsSync);

export const sleep = (ms) => new Promise(resolve => setTimeout(resolve, ms));

// waitFor calls read until it answers something true, and returns that; it fails after ms.
export async function waitFor(what, read, ms = 5000) {
  for (const end = Date.now() + ms; ;) {
    const value = await read();
    if (value) return value;
    if (Date.now() > end) throw new Error(`waited ${ms} ms for ${what}`);
    await sleep(50);
  }
}

// copyExtension makes the extension the browser loads: the real files, with the stand-in relay loaded first.
function copyExtension(to) {
  cpSync(EXTENSION, to, { recursive: true, filter: (file) => path.relative(EXTENSION, file).split(path.sep)[0] !== 'tests' });
  cpSync(path.join(import.meta.dirname, 'fake_relay.js'), path.join(to, 'fake_relay.js'));
  writeFileSync(path.join(to, 'check_background.js'), "import './fake_relay.js';\nimport './background.js';\n");
  const manifest = JSON.parse(readFileSync(path.join(to, 'manifest.json'), 'utf8'));
  manifest.background.service_worker = 'check_background.js';
  writeFileSync(path.join(to, 'manifest.json'), JSON.stringify(manifest));
}

// startBrowser returns the browser; http://plain.test is this computer too, as an address Chrome doesn't call secure.
// It has open(url) gives a CheckPage, batches() what the worker sent so far, close() ends it.
export async function startBrowser() {
  if (!EDGE) throw new Error('Microsoft Edge is not installed');
  const folder = mkdtempSync(path.join(tmpdir(), 'hubdownload-check-'));
  const extension = path.join(folder, 'extension');
  copyExtension(extension);
  const profile = path.join(folder, 'profile');
  // A new Edge profile signs in with the Windows account by itself and, after a minute or two, gets that account's
  // extensions: no sync, and no extension but ours.
  // Edge lists its tabs in Windows' Alt+Tab, a headless one's too, and a page closed before its browser stays there as a
  // blank window: msWindowTabManagerPublic (Edge's own name, not documented) is that list.
  const edge = spawn(EDGE, ['--disable-sync', '--disable-features=msWindowTabManagerPublic', `--disable-extensions-except=${extension}`, '--headless=new', '--no-first-run', '--disable-gpu', '--host-resolver-rules=MAP plain.test 127.0.0.1', '--mute-audio', '--window-size=1000,900',
    `--user-data-dir=${profile}`, `--load-extension=${extension}`, '--remote-debugging-port=0', 'about:blank'],
  { stdio: 'ignore' });

  let devtools = null;
  // Edge may go on in another process than the one started here, so it is asked to close itself.
  async function close() {
    await Promise.race([devtools?.send('Browser.close').catch(() => {}), sleep(3000)]);
    edge.kill();
    for (let tries = 0; tries < 40; tries++) { // Windows keeps files for a moment after the processes end
      try {
        rmSync(folder, { recursive: true, force: true });
        return;
      } catch {
        await sleep(250);
      }
    }
    console.warn(`could not remove ${folder}`);
  }

  try {
    const portFile = path.join(profile, 'DevToolsActivePort');
    await waitFor('Edge to start', () => existsSync(portFile) && readFileSync(portFile, 'utf8').includes('/devtools/'), 20000);
    const [port, address] = readFileSync(portFile, 'utf8').trim().split('\n');
    devtools = await connectDevTools(`ws://127.0.0.1:${port}${address.trim()}`);
    const worker = await waitFor('the extension to load', async () => {
      const { targetInfos } = await devtools.send('Target.getTargets');
      return targetInfos.find(t => t.type === 'service_worker' && t.url.endsWith('/check_background.js'));
    }, 20000);
    const { sessionId } = await devtools.send('Target.attachToTarget', { targetId: worker.targetId, flatten: true });
    const askWorker = async (expression) => (await devtools.send('Runtime.evaluate',
      { expression, awaitPromise: true, returnByValue: true }, sessionId)).result.value;
    return {
      askWorker,
      // clipboard is the text on the browser's clipboard, read by a page it opens at url.
      async clipboard(url) {
        await devtools.send('Browser.grantPermissions', { permissions: ['clipboardReadWrite'], origin: new URL(url).origin });
        const page = await openPage(devtools, url);
        try {
          await page.send('Page.bringToFront');
          return await page.read('navigator.clipboard.readText()');
        } finally {
          await page.close();
        }
      },
      batches: () => askWorker('globalThis.checkBatches'),
      open: (url, size) => openPage(devtools, url, size),
      close,
    };
  } catch (err) {
    await close();
    throw err;
  }
}

async function connectDevTools(address) {
  const socket = new WebSocket(address);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = () => reject(new Error('no DevTools connection')); });
  const waiting = new Map();
  let lastId = 0;
  socket.onmessage = ({ data }) => {
    const { id, result, error } = JSON.parse(data);
    if (!waiting.has(id)) return; // an event
    const { resolve, reject, method } = waiting.get(id);
    waiting.delete(id);
    if (error) reject(new Error(`${method}: ${error.message}`));
    else resolve(result);
  };
  return {
    send: (method, params = {}, sessionId = undefined) => new Promise((resolve, reject) => {
      const id = ++lastId;
      waiting.set(id, { resolve, reject, method });
      socket.send(JSON.stringify({ id, method, params, sessionId }));
    }),
  };
}

async function openPage(devtools, url, { width = 1000, height = 900, scheme = 'light' } = {}) {
  const { targetId } = await devtools.send('Target.createTarget', { url: 'about:blank' });
  const { sessionId } = await devtools.send('Target.attachToTarget', { targetId, flatten: true });
  const send = (method, params) => devtools.send(method, params, sessionId);
  await send('Page.enable');
  await send('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: false });
  await send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: scheme }] });
  const page = new CheckPage(send, () => devtools.send('Target.closeTarget', { targetId }));
  page.devtools = devtools;
  await page.go(url);
  return page;
}

// A page under check. The buttons are in closed shadow roots, which only DevTools can see into.
class CheckPage {
  constructor(send, close) {
    Object.assign(this, { send, close, sendInput: send, left: 0, top: 0 });
  }

  // openFrame is the page's one iframe from another site, which Chrome runs in a process of its own: what it reads is in
  // the frame, and the mouse is moved over the whole page, as a person's is.
  async openFrame() {
    const target = await waitFor('the frame', async () => {
      const { targetInfos } = await this.devtools.send('Target.getTargets');
      return targetInfos.find(t => t.type === 'iframe');
    });
    const { sessionId } = await this.devtools.send('Target.attachToTarget', { targetId: target.targetId, flatten: true });
    const frame = new CheckPage((method, params) => this.devtools.send(method, params, sessionId), () => {});
    const { left, top } = await this.read("(({ left, top }) => ({ left, top }))(document.querySelector('iframe').getBoundingClientRect())");
    return Object.assign(frame, { sendInput: this.send, left, top });
  }

  async go(url) {
    await this.send('Page.navigate', { url });
    await waitFor(`${url} to load`, () => this.read(`location.href === ${JSON.stringify(url)} && document.readyState === 'complete'`), 15000);
  }

  // read is what expression gives in the page; asUser runs it as if a person had just clicked.
  async read(expression, asUser = false) {
    const { result, exceptionDetails } = await this.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true, userGesture: asUser });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  }

  // buttons lists the on-page buttons that can be seen: {text, state, title, box, middle, close: {middle}}.
  async buttons() {
    const { root } = await this.send('DOM.getDocument', { depth: -1, pierce: true });
    const bars = [];
    const visit = (node) => {
      if (hasClass(node, 'bar') && node.nodeName === 'DIV') bars.push(node);
      for (const child of [...(node.children ?? []), ...(node.shadowRoots ?? []), node.contentDocument].filter(Boolean)) visit(child);
    };
    visit(root);
    const seen = [];
    for (const bar of bars) {
      const main = findNode(bar, n => hasClass(n, 'download'));
      const box = await this.boxOf(bar);
      const opacity = await this.styleOf(bar, 'opacity');
      if (!box || opacity === null || opacity === '0') continue;
      seen.push({
        text: textOf(main), state: classesOf(bar)[1], title: attributeOf(main, 'title'), box,
        middle: middleOf(await this.boxOf(main)), mark: middleOf(await this.boxOf(findNode(bar, n => hasClass(n, 'reason-mark')))), close: middleOf(await this.boxOf(findNode(bar, n => hasClass(n, 'close')))),
      });
    }
    return seen;
  }

  // reason is the open popover of a refused button: {text, copy, box}; null when none is open.
  async reason() {
    const panel = await this.findPanel();
    if (!panel || !hasClass(panel, 'reason')) return null;
    const copy = findNode(panel, n => hasClass(n, 'copy'));
    return { text: textOf(findNode(panel, n => n.nodeName === 'P')), copy: { text: textOf(copy), middle: middleOf(await this.boxOf(copy)) }, box: await this.boxOf(panel) };
  }

  // findPanel is what is open under a button: the list, or the reason of a refusal.
  async findPanel() {
    const { root } = await this.send('DOM.getDocument', { depth: -1, pierce: true });
    let panel = null;
    const visit = (node) => {
      if (hasClass(node, 'panel') && node.nodeName === 'DIV') panel = node;
      for (const child of [...(node.children ?? []), ...(node.shadowRoots ?? [])]) visit(child);
    };
    visit(root);
    return panel;
  }

  // lines are the lines of the list under a button, while it is open: {text, middle}; null when none is.
  async lines() {
    const panel = await this.findPanel();
    if (!panel) return null;
    const lines = [];
    for (const button of panel.children.filter(n => n.nodeName === 'BUTTON')) lines.push({ text: button.children.map(textOf).join(' | '), middle: middleOf(await this.boxOf(button)) });
    return Object.assign(lines, { box: await this.boxOf(panel) });
  }

  async press(key) {
    const code = { Escape: 27, Enter: 13, ArrowDown: 40, Tab: 9 }[key];
    for (const type of ['keyDown', 'keyUp']) {
      await this.sendInput('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: code, ...(key === 'Enter' && type === 'keyDown' ? { text: '\r' } : {}) });
    }
  }

  async boxOf(node) {
    try {
      const { model } = await this.send('DOM.getBoxModel', { nodeId: node.nodeId });
      const [left, top, , , right, bottom] = model.border;
      return { left, top, right, bottom };
    } catch {
      return null; // not drawn
    }
  }

  // styleOf is null for a node that was removed since the document was read.
  async styleOf(node, name) {
    const { object } = await this.send('DOM.resolveNode', { nodeId: node.nodeId }).catch(() => ({}));
    if (!object) return null;
    const { result } = await this.send('Runtime.callFunctionOn', { objectId: object.objectId, returnByValue: true,
      functionDeclaration: `function () { return getComputedStyle(this).${name}; }` });
    return result.value;
  }

  async move({ x, y }) {
    await this.sendInput('Input.dispatchMouseEvent', { type: 'mouseMoved', x: x + this.left, y: y + this.top });
  }

  // click is a real one, as the browser makes it from a mouse: event.isTrusted is true.
  async click(point) {
    await this.move(point);
    for (const type of ['mousePressed', 'mouseReleased']) {
      await this.sendInput('Input.dispatchMouseEvent', { type, x: point.x + this.left, y: point.y + this.top, button: 'left', buttons: 1, clickCount: 1 });
    }
  }

  async screenshot(file) {
    const { data } = await this.send('Page.captureScreenshot', { format: 'png' });
    writeFileSync(file, Buffer.from(data, 'base64'));
  }
}

const attributeOf = (node, name) => {
  const i = (node?.attributes ?? []).findIndex((value, at) => at % 2 === 0 && value === name);
  return i < 0 ? '' : node.attributes[i + 1];
};
const classesOf = (node) => attributeOf(node, 'class').split(/\s+/);
const hasClass = (node, name) => classesOf(node).includes(name);
const textOf = (node) => (node?.nodeType === 3 ? node.nodeValue : (node?.children ?? []).map(textOf).join(''));
const middleOf = (box) => box && { x: Math.round((box.left + box.right) / 2), y: Math.round((box.top + box.bottom) / 2) };

function findNode(node, matches) {
  if (matches(node)) return node;
  for (const child of node.children ?? []) {
    const found = findNode(child, matches);
    if (found) return found;
  }
  return null;
}
