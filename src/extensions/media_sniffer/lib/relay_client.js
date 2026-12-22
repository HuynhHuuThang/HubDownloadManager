// SPDX-License-Identifier: GPL-3.0-or-later
//
// The extension's end of the relay protocol (docs/design/relay_protocol.md). One long-lived port
// to `hubdl native-host`: while it is open Chrome keeps the service worker alive, and the relay
// streams the engine's events into it. When the relay exits (or can't start), the port is opened
// again after a wait that doubles up to maxRetry, and starts over once a relay answers.
//
// Chrome comes in through `connect` and `lastError`, so node --test can drive it with fakes.
//
// A call that was waiting when the port closed fails and is never sent again: the engine may have
// acted on it (a POST /batches would make two batches). The relay follows the same rule.
//
// With onCookieRequest, the extension also provides cookies (T18): each port sends `provide`, and every
// `cookie-request` is answered with a `cookie-reply` on the port that asked. The value is never kept here.
// With onResolveRequest, it also resolves links (T18c): a `resolve-request` gets `needs-you` replies when
// the tab asks for the user, then one final `resolve-reply`. Its `click: true` (T18d) is passed on as `click`. `resolve-cancel`, or the port closing, aborts
// the resolve (its tab closes) and nothing more is sent for it.

export const HOST_NAME = 'com.hubdownload.relay';
// What the popup and the Pagination Controller are told when Chrome has no HubDownload relay registered.
export const NOT_REGISTERED = "HubDownload isn't connected to Chrome yet: open the HubDownload app once";

const NOT_INSTALLED = /not found|not registered/i; // Chrome: "Specified native messaging host not found."

export class RelayClient {
  constructor({
    connect, lastError = () => undefined, timers = globalThis, onStatus = () => {}, onEvent = () => {},
    onCookieRequest = null, onResolveRequest = null, onTokenRequest = null, firstRetry = 1000, maxRetry = 60000,
    timeout = 30000,
  }) {
    Object.assign(this, { connect, lastError, timers, onStatus, onEvent, onCookieRequest, onResolveRequest, onTokenRequest,
      firstRetry, maxRetry, timeout });
    this.port = null;
    this.wait = firstRetry;
    this.retryTimer = null;
    this.stopped = false;
    this.nextId = 1;
    this.pending = new Map(); // id → {resolve, reject, timer, parts}
    this.resolves = new Map(); // resolve-request id → AbortController
    // relay: 'connecting' | 'connected' | 'down'. engine is null until the relay says.
    this.status = { relay: 'down', engine: null };
  }

  // start opens the port unless one is open or about to be.
  start() {
    this.stopped = false;
    if (this.port || this.retryTimer) return;
    this.open();
  }

  // retryNow skips the wait (the popup opened: the user may have just installed the relay).
  retryNow() {
    this.stopped = false;
    if (this.port) return;
    this.timers.clearTimeout(this.retryTimer);
    this.wait = this.firstRetry;
    this.open();
  }

  stop() {
    this.stopped = true;
    this.timers.clearTimeout(this.retryTimer);
    this.retryTimer = null;
    if (this.port) {
      const port = this.port;
      this.closed(port, 'stopped'); // Chrome doesn't call onDisconnect for our own disconnect()
      port.disconnect();
    }
  }

  // api is one engine call: {status, contentType, body} for JSON, {status, contentType, text}
  // otherwise. Engine errors (4xx, 5xx) are replies too; only relay errors reject.
  api(method, path, body) {
    const msg = { type: 'api', method, path };
    if (body !== undefined) msg.body = body;
    return this.request(msg);
  }

  request(msg) {
    if (!this.port) return Promise.reject(new Error('not connected to the relay'));
    return new Promise((resolve, reject) => this.send(msg, resolve, reject));
  }

  // send posts msg and calls resolve or reject when its answer comes, in the same turn as the
  // message (a promise would run them later, after newer messages, and undo what those said).
  send(msg, resolve, reject) {
    const id = this.nextId++;
    const timer = this.timers.setTimeout(() => {
      this.pending.delete(id);
      reject(new Error(`no answer from the relay within ${this.timeout / 1000} s`));
    }, this.timeout);
    this.pending.set(id, { resolve, reject, timer, parts: [] });
    this.port.postMessage({ ...msg, id });
  }

  open() {
    this.retryTimer = null;
    let port;
    try {
      port = this.connect();
    } catch (err) {
      this.down(err.message);
      return;
    }
    this.port = port;
    port.onMessage.addListener((msg) => { if (this.port === port) this.received(msg, port); });
    port.onDisconnect.addListener(() => {
      if (this.port === port) this.closed(port, this.lastError());
    });
    this.setStatus({ relay: 'connecting', engine: null });

    this.send({ type: 'hello' },
      (hello) => {
        this.wait = this.firstRetry; // a relay answered: the next exit waits from the start again
        const engine = { connected: true };
        if (hello.engine?.version) engine.version = hello.engine.version;
        this.setStatus({ relay: 'connected', version: hello.relay, engine });
      },
      (err) => {
        if (err.code !== 'engine_unavailable') return; // the port closed (closed() said so) or a timeout
        this.wait = this.firstRetry;
        this.setStatus({ ...this.status, relay: 'connected', engine: { connected: false, message: err.message } });
      },
    );
    // The engine's state comes only with the event stream, so always subscribe.
    this.send({ type: 'subscribe' }, () => {}, () => {});
    if (this.onCookieRequest || this.onResolveRequest || this.onTokenRequest) this.send({ type: 'provide' }, () => {}, () => {});
  }

  received(msg, port) {
    if (!msg || typeof msg !== 'object') return;
    switch (msg.type) {
      case 'event':
        this.onEvent(msg.event, msg.data);
        return;
      case 'engine': {
        const engine = { connected: Boolean(msg.connected) };
        if (this.status.engine?.version) engine.version = this.status.engine.version;
        if (!msg.connected && msg.message) engine.message = msg.message;
        this.setStatus({ ...this.status, engine });
        return;
      }
      case 'cookie-request':
        if (this.onCookieRequest && typeof msg.id === 'string') this.answerCookies(port, msg.id, msg.url);
        return;
      case 'token-request':
        if (this.onTokenRequest && typeof msg.id === 'string') this.answerToken(port, msg.id, msg.url);
        return;
      case 'resolve-request':
        if (this.onResolveRequest && typeof msg.id === 'string' && !this.resolves.has(msg.id)) this.answerResolve(port, msg.id, msg.url, msg.click === true);
        return;
      case 'resolve-cancel':
        this.resolves.get(msg.id)?.abort();
        this.resolves.delete(msg.id);
        return;
    }
    const call = this.pending.get(msg.id);
    if (!call) return; // late, or not ours
    if (msg.type === 'reply-part') {
      call.parts.push(String(msg.text ?? ''));
      return;
    }
    this.pending.delete(msg.id);
    this.timers.clearTimeout(call.timer);
    if (msg.type === 'error') {
      const err = new Error(msg.error?.message || 'the relay failed');
      err.code = msg.error?.code;
      call.reject(err);
      return;
    }
    if (msg.type !== 'reply') {
      call.resolve(msg); // hello, subscribed
      return;
    }
    if (!msg.parts) {
      const reply = { status: msg.status, contentType: msg.contentType };
      if ('text' in msg) reply.text = msg.text;
      else reply.body = msg.body;
      call.resolve(reply);
      return;
    }
    if (call.parts.length !== msg.parts) {
      call.reject(new Error(`the relay's reply came in ${call.parts.length} of ${msg.parts} parts`));
      return;
    }
    const text = call.parts.join('');
    const reply = { status: msg.status, contentType: msg.contentType };
    if (/json/i.test(msg.contentType || '')) {
      try {
        reply.body = JSON.parse(text);
      } catch (err) {
        call.reject(new Error(`the relay's reply isn't JSON: ${err.message}`));
        return;
      }
    } else {
      reply.text = text;
    }
    call.resolve(reply);
  }

  // answerCookies asks for url's cookies and answers on the port that asked. When that port has closed
  // meanwhile, the answer is dropped: the relay that asked is gone, and the engine times the request out.
  answerCookies(port, id, url) {
    Promise.resolve()
      .then(() => this.onCookieRequest(url))
      .then(
        (answer) => answer || {},
        (err) => ({ cookie: '', error: err?.message || 'the cookies could not be read' }),
      )
      .then(({ cookie = '', error } = {}) => {
        if (this.port !== port) return;
        const reply = { type: 'cookie-reply', id, cookie: String(cookie) };
        if (error) reply.error = String(error);
        try {
          port.postMessage(reply);
        } catch {
          // closing right now: onDisconnect follows
        }
      });
  }

  // answerToken answers a token request (spec v2 contract 11): the Authorization value this Chrome session
  // kept for exactly that URL, '' when it has none. Like a cookie, the value is never kept here.
  answerToken(port, id, url) {
    Promise.resolve()
      .then(() => this.onTokenRequest(url))
      .then(
        (token) => ({ token: typeof token === 'string' ? token : '' }),
        (err) => ({ token: '', error: err?.message || 'the token could not be read' }),
      )
      .then(({ token, error }) => {
        if (this.port !== port) return;
        const reply = { type: 'token-reply', id, token };
        if (error) reply.error = String(error);
        try {
          port.postMessage(reply);
        } catch {
          // closing right now: onDisconnect follows
        }
      });
  }

  // answerResolve runs one resolve and answers on the port that asked: `needs-you` as often as the tab
  // asks for the user, then the final status. Once aborted (a cancel, the port closing), it says nothing.
  answerResolve(port, id, url, click) {
    const controller = new AbortController();
    this.resolves.set(id, controller);
    // The port only changes through closed(), which aborts every resolve: aborted covers a closed port too.
    const post = (reply) => {
      if (controller.signal.aborted) return;
      try {
        port.postMessage({ type: 'resolve-reply', id, ...reply });
      } catch {
        // closing right now: onDisconnect follows
      }
    };
    Promise.resolve()
      .then(() => this.onResolveRequest(url, { signal: controller.signal, click, needsYou: () => post({ status: 'needs-you' }) }))
      .then((answer) => answer || {}, () => ({}))
      .then(({ status, media }) => {
        if (this.resolves.get(id) === controller) this.resolves.delete(id);
        const reply = { status: typeof status === 'string' && status !== 'needs-you' ? status : 'closed' };
        if (reply.status === 'found' && media) reply.media = media;
        post(reply);
      });
  }

  // closed fails every waiting call (never resending it) and plans the next port.
  closed(port, why) {
    if (this.port !== port) return;
    this.port = null;
    for (const controller of this.resolves.values()) controller.abort(); // nobody can hear their answers now
    this.resolves.clear();
    const err = new Error(why ? `the relay stopped: ${why}` : 'the relay stopped');
    for (const call of this.pending.values()) {
      this.timers.clearTimeout(call.timer);
      call.reject(err);
    }
    this.pending.clear();
    this.down(why);
  }

  down(why) {
    const status = { relay: 'down', engine: null };
    if (why && why !== 'stopped') status.error = why;
    if (why && NOT_INSTALLED.test(why)) status.notInstalled = true;
    if (this.stopped) {
      this.setStatus(status);
      return;
    }
    status.retryIn = this.wait;
    this.setStatus(status);
    this.retryTimer = this.timers.setTimeout(() => this.open(), this.wait);
    this.wait = Math.min(this.wait * 2, this.maxRetry);
  }

  setStatus(status) {
    this.status = status;
    this.onStatus(status);
  }
}
