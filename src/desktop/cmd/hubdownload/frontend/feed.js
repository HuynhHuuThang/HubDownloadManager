// SPDX-License-Identifier: GPL-3.0-or-later
//
// The engine's downloads, live, for every page of the window: the sidebar counts them on each page, and All Downloads
// lists them. The Go side holds the engine's event stream and passes its events here in groups ("engine": [{name,
// data}…]); a "reload" among them says the stream has (re)started: load everything again, then apply what comes on
// top (spec contract 4). The rules are the extension's lib/downloads.js, shared.
//
// Listeners hear of changes once per frame at most: 20 jobs sending progress twice a second is one redraw a frame.

import { Events } from '/wails/runtime.js';
import { Model } from './lib/downloads.js';
import { rowsOf } from './downloads_view.js';
import { call, errorText } from './dom.js';

const model = new Model();
const listeners = [];
let loading = 0; // which load is the latest: an older one that answers late is ignored
let buffered = []; // events that came while loading
let frame = 0;
let cached = new Map();

// feed is what listeners read: loaded, problem (why the last load failed, or ""), and the rows.
export const feed = { loaded: false, problem: '', files: [], batches: [], rows: cached, hasBatch: (id) => model.batches.has(id) };

// onFeed calls listener() after every change, and once the first load is in (or has failed).
export function onFeed(listener) {
  listeners.push(listener);
}

Events.On('engine', (ev) => {
  for (const { name, data } of Array.isArray(ev?.data) ? ev.data : []) {
    if (name === 'reload') reload();
    else if (!feed.loaded) buffered.push([name, data]);
    else apply(name, data);
  }
});

function apply(name, data) {
  const { needJobs, reload: again } = model.event(name, data);
  if (again) return reload();
  if (needJobs) fetchJobs(needJobs);
  schedule();
}

async function fetchJobs(batchId) {
  try {
    model.loadJobs(batchId, await call('Jobs', batchId));
    schedule();
  } catch {
    // the batch went, or the engine did: a reload follows
  }
}

export async function reload() {
  const mine = ++loading;
  feed.loaded = false;
  buffered = [];
  let snapshot;
  try {
    snapshot = await call('Load');
  } catch (err) {
    if (mine !== loading) return;
    feed.problem = errorText(err);
    schedule();
    return;
  }
  if (mine !== loading) return;
  model.load(snapshot.batches, snapshot.jobs);
  feed.loaded = true;
  feed.problem = '';
  for (const [name, data] of buffered) apply(name, data);
  buffered = [];
  schedule();
}

function schedule() {
  if (!frame) frame = requestAnimationFrame(tell);
}

function tell() {
  frame = 0;
  const changes = model.take();
  if (feed.loaded) {
    Object.assign(feed, rowsOf(model, cached, changes.reshaped ? null : new Set(changes.jobs)));
    cached = feed.rows;
  }
  for (const listener of listeners) listener();
}

reload();
