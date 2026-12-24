// SPDX-License-Identifier: GPL-3.0-or-later
//
// The download button on a page's video and audio players (spec contract 16). Chrome runs this in every web page and
// frame, apart from the page's own scripts. It finds the players, reports what it sees to the service worker, and draws
// a button where the worker says so. It holds no rule of who gets a button or what is downloaded: those are in
// lib/player_match.js, where node --test can reach them (a content script can't be a module).
//
// Each button is one element of its own with a closed shadow root: the page's elements are never touched, and the page
// can't read the button or press it by script.

(() => {
  const REPORT_WAIT_MS = 200; // changes come in bursts while a page builds itself
  const SEARCH_AGAIN_MS = [2000, 10000]; // after the start, the whole page is searched for shadow roots again
  const SEARCH_PRESSED_MS = 500; // and after a press on the page
  const CHANGES = { childList: true, subtree: true, attributes: true, attributeFilter: ['src', 'controls', 'loop'] };
  const EDGE_PX = 8; // from the player's corner
  const BAR_HEIGHT_PX = 64; // a player lower than this is an audio bar: the button goes above it
  const BAR_GAP_PX = 4;
  const INTRO_MS = 5000; // the first time the player is on screen with its button
  const HOVER_MS = 3000; // the button stays this long after the mouse last moved over the player
  const READ_MS = 3000; // reading one playlist again, after a click on a stream's player
  const READ_MAX_BYTES = 2 * 1024 * 1024;

  const STYLE = `
    :host { all: initial !important; position: fixed !important; left: 0 !important; top: 0 !important; z-index: 2147483647 !important; }
    .bar, .panel { --bg: #ffffff; --fg: #1b2230; --muted: #5a6577; --line: #c9d3e0; --accent: #1d5fe0; --accent-fg: #ffffff; --ok: #18794a; --bad: #c62f3b; }
    .bar { position: absolute; left: 0; top: 0; display: flex; align-items: center; gap: 2px; padding: 3px; border-radius: 8px;
      background: var(--bg); color: var(--fg); border: 1px solid var(--line); box-shadow: 0 2px 10px rgb(0 0 0 / 30%);
      font: 13px/1.3 system-ui, "Segoe UI", sans-serif; white-space: nowrap; user-select: none;
      opacity: 0; visibility: hidden; transition: opacity 150ms, visibility 150ms; }
    .bar.shown { opacity: 1; visibility: visible; }
    @media (prefers-reduced-motion: reduce) { .bar { transition: none; } }
    @media (prefers-color-scheme: dark) {
      .bar, .panel { --bg: #151c27; --fg: #e4eaf3; --muted: #98a5b8; --line: #3a485c; --accent: #6ba3ff; --accent-fg: #0a1424; --ok: #58c98c; --bad: #ff7b83; }
    }
    button { all: unset; box-sizing: border-box; display: inline-flex; align-items: center; justify-content: center; gap: 6px; height: 26px;
      border-radius: 6px; cursor: pointer; }
    button:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
    .download { padding: 0 10px; background: var(--accent); color: var(--accent-fg); font-weight: 600; }
    .download:hover:not(:disabled) { filter: brightness(1.08); }
    .download:disabled { background: none; color: var(--muted); cursor: default; }
    .added .download:disabled { color: var(--ok); }
    .reason-mark { display: none; width: 26px; color: var(--bad); }
    .refused .reason-mark { display: inline-flex; }
    .reason-mark:hover, .reason-mark[aria-expanded=true] { background: color-mix(in srgb, var(--bad) 14%, transparent); }
    .reason-mark svg { width: 16px; height: 16px; }
    .close { width: 24px; color: var(--muted); }
    .close:hover { color: var(--fg); }
    .panel { position: absolute; left: 0; top: 0; box-sizing: border-box; width: 320px; max-width: calc(100vw - 16px); overflow: auto; padding: 6px;
      border-radius: 8px; background: var(--bg); color: var(--fg); border: 1px solid var(--line); box-shadow: 0 4px 16px rgb(0 0 0 / 35%);
      font: 13px/1.35 system-ui, "Segoe UI", sans-serif; user-select: none; }
    .list button { display: block; width: 100%; height: auto; padding: 6px 8px; text-align: left; }
    .list button:hover, .list button:focus-visible { background: color-mix(in srgb, var(--accent) 14%, transparent); }
    .name { display: block; font-weight: 600; overflow-wrap: anywhere; }
    .facts, .hint { color: var(--muted); font-size: 12px; }
    .fits { color: var(--ok); }
    .hint { margin: 6px 8px 2px; }
    .reason { padding: 10px; }
    .reason p { margin: 0 0 8px; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; cursor: text; }
    .copy { padding: 0 10px; border: 1px solid var(--line); }
    .copy:hover { border-color: var(--accent); }
    svg { width: 14px; height: 14px; fill: none; stroke: currentColor; stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; flex: none; }
  `;
  const ICONS = { download: 'M8 2v8M4.5 7 8 10.5 11.5 7M3 13.5h10', close: 'M4 4l8 8M12 4l-8 8', added: 'M3 8.5 6.5 12 13 4.5', reason: 'M8 2 14.5 13.5h-13zM8 6.5v3M8 11.5v.1' };

  const buttons = new Map(); // a player's element → its PlayerButton, for players that have or had one
  const watched = new Set(); // every player found, with or without a button
  const ids = new WeakMap(); // a player's element → its number in this document, for the history
  let lastId = 0;
  let clicks = 0; // in this document: each click has its number, for what the worker says about it later
  let lastReport = '';
  let reportTimer = 0;
  let running = false; // the switch in the popup is on, and the extension is still there
  const closedPlayers = new WeakSet(); // by their button's ✕: until the page is reloaded

  // --- Talking to the worker ---------------------------------------------------------------------

  // ask sends one message and resolves with the answer, or undefined when there is none. When the extension was updated
  // or removed, this script is left over and can't reach it any more: it clears up after itself.
  async function ask(message) {
    try {
      return await chrome.runtime.sendMessage(message);
    } catch (err) {
      if (!chrome.runtime?.id) turnOff();
      return undefined;
    }
  }

  // tell adds something to the tab's history (16.8), for the popup's Copy report. Nothing waits for it.
  function tell(event, facts = {}) {
    if (running) ask({ type: 'button-event', event, ...facts });
  }

  // readPlaylist reads a playlist the player loaded once more, from Chrome's cache when it is there: {url, text}, text null
  // when it can't be read. A long one is cut off; the worker then knows no length for it.
  async function readPlaylist(url) {
    const stopper = new AbortController();
    const timer = setTimeout(() => stopper.abort(), READ_MS);
    try {
      const answer = await fetch(url, { cache: 'force-cache', signal: stopper.signal });
      if (!answer.ok || !answer.body) return { url, text: null };
      const decoder = new TextDecoder();
      let text = '';
      let bytes = 0;
      for (const reader = answer.body.getReader(); bytes < READ_MAX_BYTES;) {
        const { done, value } = await reader.read();
        if (done) break;
        bytes += value.length;
        text += decoder.decode(value, { stream: true });
      }
      return { url, text };
    } catch {
      return { url, text: null };
    } finally {
      clearTimeout(timer);
      stopper.abort(); // the rest of a long one isn't needed
    }
  }

  // What the worker says by itself.
  chrome.runtime.onMessage.addListener((message) => {
    if (message?.type === 'button-media') { // this document loaded another playlist: a blob: player may get its button now
      lastReport = '';
      reportSoon();
    }
    // A button's last click: HubDownload is being started, or the download failed after it was added (16.4).
    const button = [...buttons.values()].find(b => b.lastClick === message?.click);
    if (message?.type === 'button-status' && message.state === 'starting') button?.showStarting();
    if (message?.type === 'button-failed') button?.fail(message.message);
  });

  // reportErrors runs work, and tells the history when it fails: each message once, five at most.
  const errors = new Set();
  const reportErrors = (work) => async (...args) => {
    try {
      return await work(...args);
    } catch (err) {
      const message = String(err?.message ?? err);
      if (errors.size < 5 && !errors.has(message)) tell('error', { message });
      errors.add(message);
      return undefined;
    }
  };

  // --- The switch in the popup (16.5) ---------------------------------------------------------------

  function turnOn() {
    if (running) return;
    running = true;
    pageChanges.observe(document, CHANGES);
    window.addEventListener('pointerdown', searchPressed, { capture: true, passive: true });
    document.addEventListener('fullscreenchange', drawSoon);
    searchTimers = [0, ...SEARCH_AGAIN_MS].map(ms => setTimeout(searchPage, ms));
    lastReport = '';
    report();
  }

  // turnOff leaves nothing behind: no button, no listener, no observer.
  function turnOff() {
    if (!running) return;
    running = false;
    pageChanges.disconnect();
    sizes.disconnect();
    arrivals.disconnect();
    watchMouse(false);
    clearTimeout(reportTimer);
    reportTimer = 0;
    window.removeEventListener('pointerdown', searchPressed, { capture: true });
    document.removeEventListener('fullscreenchange', drawSoon);
    [pressTimer, ...searchTimers].forEach(clearTimeout);
    unsearched = [];
    walker = null;
    roots.clear();
    for (const element of watched) forgetPlayer(element);
  }

  const isOn = (value) => value !== false; // nothing stored yet means on

  function followSwitch(changes) {
    if (!changes.onPageButton) return;
    const on = isOn(changes.onPageButton.newValue);
    if (watched.size && !on) tell('off');
    if (on) turnOn();
    else turnOff();
    if (watched.size && on) tell('on');
  }

  // --- Shadow roots (16.1) ---------------------------------------------------------------------------

  // A player may be inside a shadow root, where the page's own searches and change events don't reach. Nothing tells
  // when an element gets one, and asking costs about 7 µs an element (measured), so each element is asked once, when it
  // is added, in the browser's idle moments; the whole page again a few times while it starts, and after a press (a
  // player is often built when its poster is clicked).
  const roots = new Set(); // the shadow roots found in this document
  const ownHosts = new WeakSet(); // our buttons' elements
  const HOSTS = new Set(['article', 'aside', 'blockquote', 'body', 'div', 'footer', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'header', 'main',
    'nav', 'p', 'section', 'span']); // besides custom elements, which have a - in their name, only these can have one
  let unsearched = []; // elements and roots to search, with all they contain
  let walker = null; // in the one being searched
  let searching = false;
  let searchTimers = [];

  function searchLater(nodes) {
    unsearched.push(...nodes);
    if (searching || !unsearched.length || !running) return;
    searching = true;
    requestIdleCallback(search, { timeout: 1000 });
  }

  const search = reportErrors((deadline) => {
    searching = false;
    const end = performance.now() + Math.max(2, Math.min(deadline.timeRemaining(), 10));
    while (unsearched.length && performance.now() < end) {
      walker ??= document.createTreeWalker(unsearched[0], NodeFilter.SHOW_ELEMENT);
      let more = true;
      for (let i = 0; i < 50 && more; i++) { // looking at the clock for each would cost more than the work
        lookInside(walker.currentNode);
        more = walker.nextNode() !== null;
      }
      if (more) continue;
      unsearched.shift();
      walker = null;
    }
    searchLater([]);
  });

  function lookInside(node) {
    if (!(HOSTS.has(node.localName) || node.localName?.includes('-')) || ownHosts.has(node)) return;
    const root = chrome.dom.openOrClosedShadowRoot(node);
    if (!root || roots.has(root)) return;
    roots.add(root);
    pageChanges.observe(root, CHANGES);
    searchLater([root]);
    reportSoon();
  }

  let pressTimer = 0;
  function searchPressed() {
    clearTimeout(pressTimer);
    pressTimer = setTimeout(searchPage, SEARCH_PRESSED_MS);
  }

  function searchPage() {
    if (!unsearched.includes(document.documentElement)) searchLater([document.documentElement]);
  }

  // --- The players ---------------------------------------------------------------------------------

  // readPlayer is what the worker needs to know of a player. Chrome's messages turn NaN and Infinity into null, so a
  // live stream's endless length is sent as a word (ENDLESS in lib/player_match.js).
  function readPlayer(element) {
    const box = element.getBoundingClientRect();
    const visible = element.checkVisibility?.({ visibilityProperty: true }) ?? true;
    // After a player is emptied, currentSrc still names its last video.
    const address = element.networkState === HTMLMediaElement.NETWORK_EMPTY ? element.src : element.currentSrc || element.src;
    const { duration } = element;
    if (!ids.has(element)) ids.set(element, ++lastId);
    return {
      id: ids.get(element),
      tag: element.localName,
      address: address || '',
      sources: [...element.querySelectorAll('source')].map(source => source.src).filter(Boolean),
      length: duration === Infinity ? 'endless' : Number.isFinite(duration) ? duration : null,
      width: visible ? Math.round(box.width) : 0,
      height: visible ? Math.round(box.height) : 0,
      loop: element.loop,
      muted: element.muted || element.volume === 0,
      controls: element.controls,
      failed: Boolean(element.error) || element.networkState === HTMLMediaElement.NETWORK_NO_SOURCE,
      srcObject: Boolean(element.srcObject),
    };
  }

  const PLAYER_EVENTS = ['loadstart', 'loadedmetadata', 'durationchange', 'emptied', 'error', 'volumechange', 'play'];

  function findPlayers() {
    for (const root of roots) if (!root.host.isConnected) roots.delete(root); // found again when it comes back
    const found = [document, ...roots].flatMap(root => [...root.querySelectorAll('video, audio')]);
    for (const element of found) {
      if (watched.has(element)) continue;
      watched.add(element);
      for (const name of PLAYER_EVENTS) element.addEventListener(name, reportSoon, true); // its <source> files' errors too
      sizes.observe(element);
    }
    for (const element of watched) {
      if (element.isConnected) continue;
      if (buttons.has(element)) tell('gone', { player: ids.get(element) });
      forgetPlayer(element);
      watchMouse(buttons.size > 0);
    }
    return found;
  }

  function forgetPlayer(element) {
    watched.delete(element);
    sizes.unobserve(element);
    for (const name of PLAYER_EVENTS) element.removeEventListener(name, reportSoon, true);
    buttons.get(element)?.remove();
    buttons.delete(element);
  }

  function reportSoon() {
    if (!reportTimer && running) reportTimer = setTimeout(report, REPORT_WAIT_MS);
  }

  // report tells the worker about every player of this document, when something changed, and draws its answer.
  const report = reportErrors(async () => {
    reportTimer = 0;
    const elements = findPlayers();
    const players = elements.map(readPlayer);
    const facts = JSON.stringify(players);
    if (facts === lastReport) return;
    lastReport = facts;
    if (players.length === 0) return;
    const answer = await ask({ type: 'button-players', players });
    if (!running) return;
    if (!answer) {
      lastReport = ''; // the worker didn't take it: the next change reports again
      return;
    }
    elements.forEach((element, i) => {
      if (answer.buttons[i] && !buttons.has(element)) buttons.set(element, new PlayerButton(element));
      buttons.get(element)?.allow(answer.buttons[i], players[i]);
    });
    watchMouse(buttons.size > 0);
  });

  // --- When the buttons show (16.2) ------------------------------------------------------------------

  // One look at the mouse per drawn frame is enough, however often it moves. Pages without a button aren't watched.
  let mouse = null; // where it was last, or null when it left the page
  let mouseMoved = false;
  let mouseWatched = false;
  let mouseTold = false;
  let drawing = false;

  function noteMouse(event) {
    mouse = { x: event.clientX, y: event.clientY };
    mouseMoved = true;
    if (!mouseTold) tell('mouse');
    mouseTold = true;
    drawSoon();
  }

  function forgetMouse() {
    mouse = null;
    mouseMoved = true;
    drawSoon();
  }

  function watchMouse(on) {
    if (on === mouseWatched) return;
    mouseWatched = on;
    const change = on ? 'addEventListener' : 'removeEventListener';
    window[change]('pointermove', noteMouse, { capture: true, passive: true });
    document.documentElement[change]('mouseleave', forgetMouse);
  }

  function drawSoon() {
    if (drawing || !running) return;
    if (!chrome.runtime?.id) { // the extension was updated, and this script is left over: nothing answers a click any more
      turnOff();
      return;
    }
    drawing = true;
    requestAnimationFrame(drawButtons);
  }

  // drawButtons shows and places the buttons, frame after frame while at least one shows, so it follows a page that
  // scrolls or moves. With none to show, nothing runs until the mouse moves again.
  const drawButtons = reportErrors(() => {
    drawing = false;
    if (!running) return;
    if (mouseMoved) {
      mouseMoved = false;
      const pointed = findPointedButton();
      for (const button of buttons.values()) button.point(button === pointed);
    }
    let shown = false;
    for (const button of buttons.values()) shown = button.draw() || shown;
    if (shown) drawSoon();
  });

  // findPointedButton is the button of the player under the mouse. The player's box counts, not the element on top:
  // sites lay their own controls over it. Of players over one another (an advert over the video) the top one counts.
  function findPointedButton() {
    if (!mouse) return null;
    const under = [...buttons.values()].filter(button => button.isUnder(mouse));
    if (under.length < 2) return under[0] ?? null;
    for (const element of document.elementsFromPoint(mouse.x, mouse.y)) {
      const button = under.find(b => isInside(b.element, element));
      if (button) return button;
    }
    return under.at(-1);
  }

  // isInside: node is element, or in a shadow root of it: a page only names the outermost element under the mouse.
  function isInside(node, element) {
    for (let at = node; at; at = at.getRootNode().host) if (at === element) return true;
    return false;
  }

  // arrivals starts the intro when a player's corner, where the button sits, first comes on screen. It is asked per
  // frame by Chrome, so a player in an iframe further down the page waits too.
  const arrivals = new IntersectionObserver((entries) => {
    for (const { target, isIntersecting, boundingClientRect: box, intersectionRect: seen } of entries) {
      if (!isIntersecting || seen.top > box.top + 1 || seen.right < box.right - 1) continue;
      if (seen.height < Math.min(box.height, BAR_HEIGHT_PX)) continue;
      arrivals.unobserve(target);
      buttons.get(target)?.introduce();
    }
  }, { threshold: Array.from({ length: 21 }, (_, i) => i / 20) });

  // --- The button ------------------------------------------------------------------------------------

  function createElement(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }

  function createIcon(name) {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 16 16');
    svg.setAttribute('aria-hidden', 'true');
    const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    path.setAttribute('d', ICONS[name]);
    svg.append(path);
    return svg;
  }

  // isSameVideo: a stream's length settles while its pieces arrive, so a blob: player's may move a little.
  const isSameVideo = (a, b) => a.address === b?.address && Math.abs(a.length - b.length) <= 2;

  // formatLength writes seconds as a player does: 1:00, 1:02:03.
  function formatLength(seconds) {
    const total = Math.round(seconds);
    const parts = [Math.floor(total / 3600), Math.floor(total / 60) % 60, total % 60];
    if (!parts[0]) parts.shift();
    return parts.map((part, i) => (i ? String(part).padStart(2, '0') : part)).join(':');
  }

  const contains = (box, { x, y }, margin) => x >= box.left - margin && x <= box.right + margin && y >= box.top - margin && y <= box.bottom + margin;

  // What the page would otherwise see of a click on the button: a video under it would pause.
  const KEPT_EVENTS = ['click', 'dblclick', 'auxclick', 'contextmenu', 'mousedown', 'mouseup', 'pointerdown', 'pointerup',
    'touchstart', 'touchend', 'keydown', 'keyup', 'keypress', 'wheel'];

  // copyText puts text on the clipboard and answers whether it could. A page without https, and a frame whose site doesn't
  // allow it, have no clipboard of their own: there Chrome's older copy command is given the text as the page would see
  // it copied, before any listener of the page.
  async function copyText(text) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      let copied = false;
      const give = (event) => {
        event.preventDefault();
        event.stopImmediatePropagation();
        event.clipboardData.setData('text/plain', text);
        copied = true;
      };
      window.addEventListener('copy', give, true);
      document.execCommand('copy');
      window.removeEventListener('copy', give, true);
      return copied;
    }
  }

  // What closes the list or the reason: Esc, a press elsewhere, and, for a player in a frame, a press outside the frame.
  const LEAVE_EVENTS = ['keydown', 'pointerdown', ...(window === window.top ? [] : ['blur'])];

  class PlayerButton {
    constructor(element) {
      this.element = element;
      this.allowed = false;
      this.shownUntil = 0; // performance.now() when the intro or the hover is over
      this.pressed = false; // the mouse is on the button itself
      this.introduced = false;
      this.pointed = false;
      this.told = new Set(); // why it has shown since it was last allowed: 'intro', 'hover'
      this.lastClick = null; // the number of the click its state is about
      this.failure = ''; // of that click, when it came before the click's answer
      this.video = null; // which video the state below is about: {address, length}
      this.host = document.createElement('div');
      ownHosts.add(this.host);
      const root = this.host.attachShadow({ mode: 'closed' });
      const sheet = new CSSStyleSheet(); // a page's own rules about styles (CSP) don't apply to it
      sheet.replaceSync(STYLE);
      root.adoptedStyleSheets = [sheet];
      this.bar = createElement('div', 'bar');
      this.main = createElement('button', 'download');
      this.main.type = 'button';
      this.cross = createElement('button', 'close');
      this.cross.type = 'button';
      this.cross.append(createIcon('close'));
      this.mark = createElement('button', 'reason-mark'); // only shown when refused
      this.mark.type = 'button';
      this.mark.title = 'Why?';
      this.mark.setAttribute('aria-label', "Why it couldn't be downloaded");
      this.mark.append(createIcon('reason'));
      this.bar.append(this.main, this.mark, this.cross);
      this.panel = null; // the list, or the reason of a refusal, while it is open
      this.root = root;
      root.append(this.bar);
      // isTrusted: only a person's click counts, never one a script made (16.3).
      this.main.addEventListener('click', (event) => { if (event.isTrusted) this.state === 'list' ? this.leave() : this.click(); });
      this.mark.addEventListener('click', (event) => { if (event.isTrusted) this.panel ? this.leave() : this.openReason(); });
      this.cross.addEventListener('click', (event) => { if (event.isTrusted) this.panel ? this.leave() : this.close(); });
      this.leavePanel = (event) => {
        if (event.type === 'keydown' && event.key !== 'Escape') return;
        if (event.type === 'pointerdown' && event.target === this.host) return;
        if (event.type === 'blur' && event.target !== window) return; // only an element lost the focus
        if (event.type === 'keydown') event.stopImmediatePropagation(); // Esc was for the panel, not for the page
        this.leave();
      };
      for (const name of KEPT_EVENTS) this.host.addEventListener(name, (event) => event.stopPropagation(), { passive: true });
      this.show('ready');
    }

    // allow takes the worker's answer for this player, with the facts it answered for.
    allow(allowed, player) {
      if (allowed && !this.introduced) arrivals.observe(this.element);
      if (allowed && !this.allowed) this.told.clear();
      this.allowed = allowed;
      const video = { address: player.address || player.sources[0], length: player.address.startsWith('blob:') && Number.isFinite(player.length) ? player.length : 0 };
      if (!isSameVideo(video, this.video)) {
        this.video = video;
        this.show('ready'); // another video: what was said about the last one is over
      }
      drawSoon();
    }

    introduce() {
      if (this.introduced) return;
      this.introduced = true;
      this.shownUntil = performance.now() + INTRO_MS;
      drawSoon();
    }

    // point: the mouse moved, and it is (or isn't) on this player or its button.
    point(on) {
      const now = performance.now();
      this.pressed = on && this.isShown() && contains(this.bar.getBoundingClientRect(), mouse, 0);
      if (on) this.shownUntil = Math.max(this.shownUntil, now + HOVER_MS);
      else if (this.pointed) this.shownUntil = Math.min(this.shownUntil, now);
      this.pointed = on;
    }

    // isUnder: the point is on the player, or on the button while it shows (an audio bar's is outside its box).
    isUnder(point) {
      if (!this.allowed || closedPlayers.has(this.element)) return false;
      return contains(this.element.getBoundingClientRect(), point, 0)
        || (this.isShown() && contains(this.bar.getBoundingClientRect(), point, BAR_GAP_PX + 2));
    }

    isShown() {
      return this.bar.classList.contains('shown');
    }

    // leave closes the list or the reason, and nothing else.
    leave() {
      if (this.state === 'list') this.show('ready');
      else this.closePanel();
      drawSoon();
    }

    // show puts the button in a state: ready, working (with what it is doing), list, added or refused (with the reason).
    show(state, message = '') {
      this.state = state;
      this.message = message;
      this.closePanel();
      this.bar.className = `bar ${state}${this.isShown() ? ' shown' : ''}`;
      const label = { ready: 'Download', working: message, list: 'Which one?', added: 'Added', refused: 'Retry' }[state];
      const icon = { ready: 'download', added: 'added' }[state];
      this.main.replaceChildren(...(icon ? [createIcon(icon)] : []), document.createTextNode(label));
      this.main.disabled = state === 'working' || state === 'added';
      this.main.title = { ready: 'Download with HubDownload', working: '', list: 'Close the list', refused: 'Try again' }[state] ?? message;
      this.cross.title = state === 'list' ? 'Close the list' : 'Hide this button until the page is reloaded';
      this.cross.setAttribute('aria-label', state === 'list' ? 'Close the list' : 'Hide the download button');
      drawSoon();
    }

    async click() {
      const { video } = this;
      const isOver = () => this.isOver(video);
      const player = readPlayer(this.element);
      const isStream = player.address.startsWith('blob:');
      const click = this.countClick();
      this.show('working', isStream ? 'Checking…' : 'Adding…');
      let answer = await ask({ type: 'button-click', click, player });
      if (answer?.state === 'read') {
        const texts = await Promise.all(answer.urls.map(readPlaylist));
        if (isOver()) return;
        this.show('working', 'Adding…');
        const blobPlayers = findPlayers().filter(element => readPlayer(element).address.startsWith('blob:')).length;
        answer = await ask({ type: 'button-read', click, player, blobPlayers, texts });
      }
      if (isOver()) return;
      if (answer?.state === 'list') this.openList(answer.list, player);
      else this.settle(answer);
    }

    // isOver: what a click was about is gone. The player went on to another video, or the button was removed.
    isOver(video) {
      return this.video !== video || buttons.get(this.element) !== this;
    }

    countClick() {
      this.lastClick = ++clicks;
      this.failure = '';
      return this.lastClick;
    }

    showStarting() {
      if (this.state === 'working') this.show('working', 'Starting HubDownload…');
    }

    // fail: HubDownload took the download, and then it failed.
    fail(message) {
      if (this.state === 'added') this.show('refused', message);
      else if (this.state === 'working') this.failure = message;
    }

    // settle shows what came of a click.
    settle(answer) {
      this.shownUntil = Math.max(this.shownUntil, performance.now() + HOVER_MS); // long enough to read the answer
      if (answer?.state === 'added' && this.failure) this.show('refused', this.failure);
      else if (answer?.state === 'added') this.show('added', answer.message);
      else this.show('refused', answer?.message || 'No answer from HubDownload: reload the page and try again.');
    }

    // openList asks which file or stream is meant (16.3), for the player as it was when it was clicked.
    openList(entries, player) {
      this.show('list');
      this.createPanel('list', 'Which one is this?');
      for (const entry of entries) {
        const line = createElement('button');
        line.type = 'button';
        line.title = entry.url;
        const facts = createElement('span', 'facts', [entry.tag, entry.length === null ? '' : formatLength(entry.length)].filter(Boolean).join(' · '));
        if (entry.fits) facts.append(facts.textContent ? ' · ' : '', createElement('span', 'fits', 'same length as this player'));
        line.append(createElement('span', 'name', entry.name), facts);
        line.addEventListener('click', (event) => { if (event.isTrusted) this.pick(entry.url, player); });
        this.panel.append(line);
      }
      this.panel.append(createElement('p', 'hint', 'Not here? The HubDownload popup lists everything found on this tab.'));
      this.panel.addEventListener('keydown', (event) => {
        const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
        if (!step) return;
        event.preventDefault(); // the page would scroll
        const lines = [...this.panel.querySelectorAll('button')];
        lines[(lines.indexOf(this.root.activeElement) + step + lines.length) % lines.length].focus();
      });
      this.showPanel();
    }

    // openReason shows why the last click got nothing (16.4): the whole text, to read, select or copy.
    openReason() {
      this.createPanel('reason', "Why it couldn't be downloaded");
      const { message } = this;
      const text = createElement('p', '', message);
      const copy = createElement('button', 'copy', 'Copy');
      copy.type = 'button';
      copy.addEventListener('click', async (event) => {
        if (!event.isTrusted) return;
        const copied = await copyText(message);
        if (!copied) (this.root.getSelection?.() ?? getSelection()).selectAllChildren(text);
        copy.textContent = copied ? 'Copied' : 'Press Ctrl+C';
      });
      this.panel.append(text, copy);
      this.mark.setAttribute('aria-expanded', 'true');
      this.showPanel();
    }

    createPanel(kind, label) {
      this.panel = createElement('div', `panel ${kind}`);
      this.panel.setAttribute('role', 'group');
      this.panel.setAttribute('aria-label', label);
    }

    showPanel() {
      this.root.append(this.panel);
      for (const name of LEAVE_EVENTS) window.addEventListener(name, this.leavePanel, true);
      this.draw();
      this.panel.querySelector('button').focus({ preventScroll: true });
    }

    closePanel() {
      if (!this.panel) return;
      this.mark.removeAttribute('aria-expanded');
      for (const name of LEAVE_EVENTS) window.removeEventListener(name, this.leavePanel, true);
      this.panel.remove();
      this.panel = null;
    }

    async pick(url, player) {
      const { video } = this;
      this.show('working', 'Adding…');
      const answer = await ask({ type: 'button-pick', click: this.countClick(), player, url });
      if (!this.isOver(video)) this.settle(answer);
    }

    close() {
      closedPlayers.add(this.element);
      tell('closed', { player: ids.get(this.element) });
      drawSoon();
    }

    // draw shows, hides and places the button, and answers whether it shows.
    draw() {
      if (!this.allowed || closedPlayers.has(this.element)) {
        if (this.panel) this.leave();
        this.bar.classList.remove('shown');
        this.host.remove();
        return false;
      }
      const busy = ['working', 'list', 'refused'].includes(this.state);
      if (document.fullscreenElement) { // Chrome shows nothing of ours there, and an open panel would take the Esc
        if (this.panel) this.leave();
        this.bar.classList.remove('shown');
        return false;
      }
      if (!busy && !this.pressed && performance.now() >= this.shownUntil) {
        this.bar.classList.remove('shown');
        return false;
      }
      if (!this.host.isConnected) document.documentElement.append(this.host);
      this.place();
      this.bar.classList.add('shown');
      this.tellShown(this.pointed ? 'hover' : 'intro');
      return true;
    }

    // tellShown adds the first showing of each kind to the history, with the place: a button can be out of sight.
    tellShown(cause) {
      if (this.told.has(cause)) return;
      this.told.add(cause);
      const { left, top } = this.bar.getBoundingClientRect();
      tell('shown', { player: ids.get(this.element), cause, left, top, windowWidth: innerWidth, windowHeight: innerHeight });
    }

    // place puts the button in the player's top right corner, inside the window when the corner is scrolled out of it,
    // or above the right end of a low player (below it, when there is no room above).
    place() {
      const box = this.element.getBoundingClientRect();
      const origin = this.host.getBoundingClientRect(); // not the window's corner when the page transforms its root
      const { offsetWidth: width, offsetHeight: height } = this.bar;
      const low = box.height < BAR_HEIGHT_PX;
      const left = Math.min(box.right, low ? box.right : document.documentElement.clientWidth) - width - (low ? 0 : EDGE_PX);
      const above = box.top - height - BAR_GAP_PX;
      const inside = Math.min(Math.max(box.top, 0) + EDGE_PX, box.bottom - height - EDGE_PX);
      const top = !low ? inside : above >= 0 ? above : box.bottom + BAR_GAP_PX;
      const moved = `translate(${Math.round(left - origin.left)}px, ${Math.round(top - origin.top)}px)`;
      if (this.bar.style.transform !== moved) this.bar.style.transform = moved;
      if (this.panel) this.placePanel(left + width, top, top + height, origin);
    }

    // placePanel puts the list or the reason under the bar, at its right end, or above it when there is more room; it scrolls inside
    // when it is higher than that room, and never leaves the window.
    placePanel(right, barTop, barBottom, origin) {
      const { clientWidth, clientHeight } = document.documentElement;
      const windowHeight = document.compatMode === 'BackCompat' ? innerHeight : clientHeight;
      const below = windowHeight - barBottom - 2 * BAR_GAP_PX;
      const above = barTop - 2 * BAR_GAP_PX;
      const isBelow = below >= Math.min(this.panel.scrollHeight + 2, above);
      this.panel.style.maxHeight = `${Math.max(60, Math.round(isBelow ? below : above))}px`;
      const { offsetWidth: width, offsetHeight: height } = this.panel;
      const left = Math.max(EDGE_PX, Math.min(right, clientWidth - EDGE_PX) - width);
      const top = isBelow ? barBottom + BAR_GAP_PX : barTop - BAR_GAP_PX - height;
      const moved = `translate(${Math.round(left - origin.left)}px, ${Math.round(top - origin.top)}px)`;
      if (this.panel.style.transform !== moved) this.panel.style.transform = moved;
    }

    remove() {
      this.closePanel();
      this.host.remove();
    }
  }

  // --- Start -------------------------------------------------------------------------------------------

  const sizes = new ResizeObserver(reportSoon);
  const pageChanges = new MutationObserver((changes) => {
    reportSoon();
    const added = changes.flatMap(change => [...change.addedNodes]).filter(node => node.nodeType === Node.ELEMENT_NODE);
    if (added.length) searchLater(added);
  });
  chrome.storage.local.onChanged.addListener(followSwitch);
  chrome.storage.local.get('onPageButton').then(({ onPageButton }) => { if (isOn(onPageButton)) turnOn(); }, () => {});
})();
