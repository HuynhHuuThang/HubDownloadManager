// SPDX-License-Identifier: GPL-3.0-or-later
//
// A stand-in for the relay (`hubdl native-host`), for check_players.mjs only: it is loaded before background.js in a
// temporary copy of the extension, so a check never reaches the HubDownload installed on this computer. It records the
// batches the worker sends, in globalThis.checkBatches, and answers as the engine would. What it does besides is set in
// globalThis.checkRelay:
//   refuse: '…'    every batch is refused with this message
//   failWith: '…'  every job fails with this message, 300 ms after its batch was taken
//   stop()         the engine goes away; the next batch fails once, and the try after it starts the engine, in 1.5 s

globalThis.checkBatches = [];

const START_MS = 1500;

chrome.runtime.connectNative = () => {
  const makeEvent = () => {
    const fns = [];
    return { addListener: (fn) => fns.push(fn), fire: (value) => fns.forEach(fn => fn(value)) };
  };
  const port = { onMessage: makeEvent(), onDisconnect: makeEvent(), disconnect() {} };
  const answer = (message, ms = 5) => setTimeout(() => port.onMessage.fire(message), ms);
  let engine = 'up'; // or 'down', 'starting'
  const relay = globalThis.checkRelay = {
    refuse: '',
    failWith: '',
    stop() {
      engine = 'down';
      port.onMessage.fire({ type: 'engine', connected: false, message: 'stopped' });
    },
  };

  function takeBatch(m) {
    const reply = (status, body, ms) => answer({ id: m.id, type: 'reply', contentType: 'application/json', status, body }, ms);
    if (engine === 'down') {
      engine = 'starting';
      answer({ id: m.id, type: 'error', error: { code: 'engine_unavailable', message: 'the engine stopped' } });
      return;
    }
    if (relay.refuse) {
      reply(400, { error: { message: relay.refuse } });
      return;
    }
    const wait = engine === 'starting' ? START_MS : 5;
    if (engine === 'starting') answer({ type: 'engine', connected: true }, wait);
    engine = 'up';
    const n = globalThis.checkBatches.push(m.body);
    const ids = { batchId: `b${n}`, id: `j${n}` };
    reply(201, { batchId: ids.batchId, jobIds: [ids.id], warnings: [] }, wait);
    if (relay.failWith) answer({ type: 'event', event: 'job', data: { ...ids, state: 'failed', error: relay.failWith } }, wait + 300);
  }

  port.postMessage = (m) => {
    if (m.type === 'hello') answer({ id: m.id, type: 'hello', relay: 'check', engine: { version: 'check' } });
    if (m.type !== 'api') return;
    if (m.method === 'POST' && m.path === '/batches') takeBatch(m);
    else answer({ id: m.id, type: 'reply', contentType: 'application/json', status: 404, body: { error: { message: 'not in the check' } } });
  };
  return port;
};
