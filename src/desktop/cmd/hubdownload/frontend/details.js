// SPDX-License-Identifier: GPL-3.0-or-later
//
// The details panel under the table: everything about the selected file or batch. Where the file's parts stand isn't
// in the engine's events, so an unfinished file's record is read again every second while the panel shows it.

import { formatSize } from './lib/review.js';
import { formatDuration, formatSpeed } from './lib/downloads.js';
import { CATEGORIES, countFiles, fullBatchName, filesOf, formatWhen, isActive, partsOf } from './downloads_view.js';
import { call, createElement, createIcon, setAttribute, setText } from './dom.js';

const EVERY_MS = 1000;

export class Details {
  // on: {close(), retry(chosen), report(batchId), openSite(file)}
  constructor(root, on) {
    this.root = root;
    this.row = null; // the one file shown
    this.batch = null; // or the one batch
    this.record = null; // the file's whole record, from the engine
    this.timer = 0; // the next read of the record; -1 while one is on its way
    this.title = createElement('h2');
    const close = createElement('button', 'tool');
    close.type = 'button';
    close.title = 'Close details';
    close.setAttribute('aria-label', close.title);
    close.append(createIcon('cancel'));
    close.addEventListener('click', () => on.close());
    const head = createElement('header');
    head.append(this.title, close);
    this.note = createElement('p', 'muted');
    this.problem = createElement('div', 'problem');
    this.problemText = createElement('span');
    this.site = makeButton('', () => on.openSite(this.row));
    this.retry = makeButton('Retry', () => on.retry([this.row]));
    this.problem.append(this.problemText, this.site, this.retry);
    this.parts = createElement('div', 'parts');
    this.parts.setAttribute('role', 'img');
    this.facts = createElement('dl', 'facts');
    this.batchButtons = createElement('div', 'actions');
    this.retryFailed = makeButton('Retry failed', () => on.retry([this.batch]));
    this.batchButtons.append(this.retryFailed, makeButton('Export report', () => on.report(this.batch.id)));
    const body = createElement('div', 'details-body');
    body.append(this.note, this.problem, this.parts, this.facts, this.batchButtons);
    root.append(head, body);
  }

  // show draws the panel for the chosen rows; open says whether it is shown at all.
  show(open, chosen) {
    this.root.hidden = !open;
    const one = open && chosen.length === 1 ? chosen[0] : null;
    this.row = one?.kind === 'file' ? one : null;
    this.batch = one?.kind === 'batch' ? one : null;
    if (!this.row) this.forget();
    if (!open) return;
    this.problem.hidden = !this.row?.problem;
    this.parts.hidden = !this.row;
    this.facts.hidden = !one;
    this.batchButtons.hidden = !this.batch;
    this.note.hidden = Boolean(one);
    if (this.row) this.showFile(this.row);
    else if (this.batch) this.showBatch(this.batch);
    else {
      const files = filesOf(chosen);
      const size = formatSize(files.reduce((n, f) => n + f.size, 0)) || '0 KB';
      setText(this.title, chosen.length ? `${chosen.length} rows selected` : 'Details');
      this.title.title = '';
      setText(this.note, chosen.length ? `${countFiles(files.length)}, ${size} together. Select one row to see its details.` : 'Select a file or a batch to see its details.');
    }
  }

  forget() {
    this.record = null;
    clearTimeout(this.timer);
    this.timer = 0;
  }

  showFile(f) {
    if (this.record?.id !== f.id) {
      this.forget();
      this.record = { id: f.id };
      this.read(f.id);
    } else if (!this.timer && isActive(f)) this.read(f.id); // it started again while it was shown
    const job = { ...f.job, segments: this.record.segments };
    setText(this.title, f.name);
    this.title.title = f.name;
    setText(this.problemText, f.problem);
    this.problem.classList.toggle('waiting', f.state !== 'failed');
    this.retry.hidden = f.state !== 'failed';
    this.site.hidden = !f.openSite;
    if (f.openSite) setText(this.site, `Open ${f.openSite.host} in Chrome`);
    this.showParts(f, partsOf(job));
    const connections = f.state === 'downloading' && job.connections > 0 ? `, ${job.connections} connection${job.connections === 1 ? '' : 's'}` : '';
    this.showFacts([
      ['Status', `${f.label}${connections}`],
      ['Size', isActive(f) && f.size ? `${formatSize(f.received) || '0 KB'} of ${formatSize(f.size)}` : formatSize(f.size || f.received)],
      ['Pieces', job.pieces?.total > 0 && isActive(f) ? `${job.pieces.done} of ${job.pieces.total}` : ''],
      ['Speed', speedText(f)],
      ['Category', CATEGORIES[f.category]],
      ['Added', formatWhen(f.addedAt)],
      ['Finished', formatWhen(f.finishedAt)],
      ['Attempts', job.attempts > 1 ? String(job.attempts) : ''],
      ['Batch', fullBatchName(f.batch)],
      ['Security', f.batch?.tls === 'NOT VERIFIED' ? 'TLS NOT VERIFIED: any certificate was accepted' : ''],
      ['Saved to', job.path || '', true],
      ['Address', f.url, true],
      ['Found on', job.item?.page && job.item.page !== f.url ? job.item.page : '', true],
    ]);
  }

  showBatch(b) {
    setText(this.title, b.fullName);
    this.title.title = b.fullName;
    this.retryFailed.hidden = !b.failed && !b.canceled;
    this.showFacts([
      ['Files', [`${b.done} of ${b.files.length} done`, b.failed && `${b.failed} failed`, b.canceled && `${b.canceled} canceled`].filter(Boolean).join(', ')],
      ['Size', b.moving ? `${formatSize(b.received) || '0 KB'} of ${formatSize(b.size) || 'an unknown size'}` : formatSize(b.received)],
      ['Speed', speedText(b)],
      ['Added', formatWhen(b.addedAt)],
      ['Finished', formatWhen(b.finishedAt)],
      ['Site', b.site],
      ['Security', b.notVerified ? 'TLS NOT VERIFIED: any certificate is accepted' : ''],
      ['Saved to', b.batch.settings?.folder || '', true],
    ]);
  }

  // showFacts draws [label, value, wide] lines, without the empty ones. The same lines keep their nodes, so a text
  // you are selecting stays selected.
  showFacts(facts) {
    const shown = facts.filter(([, value]) => value);
    const labels = shown.map(([label]) => label).join();
    if (this.labels !== labels) {
      this.labels = labels;
      this.facts.replaceChildren(...shown.map(([label, , wide]) => {
        const line = createElement('div', wide ? 'wide' : '');
        line.append(createElement('dt', '', label), createElement('dd'));
        return line;
      }));
    }
    shown.forEach(([, value], i) => setText(this.facts.children[i].lastElementChild, value));
  }

  showParts(f, parts) {
    this.parts.hidden = !parts.length || f.state === 'failed' || f.state === 'canceled';
    this.parts.classList.toggle('ok', f.state === 'done');
    while (this.parts.children.length > parts.length) this.parts.lastElementChild.remove();
    while (this.parts.children.length < parts.length) {
      const part = createElement('div');
      part.append(createElement('span'));
      this.parts.append(part);
    }
    parts.forEach(({ share, done }, i) => {
      this.parts.children[i].style.flexGrow = share;
      this.parts.children[i].firstChild.style.width = `${done * 100}%`;
    });
    setAttribute(this.parts, 'aria-label', parts.length > 1 ? `${parts.length} parts of the file` : 'How much of the file is here');
  }

  async read(id) {
    clearTimeout(this.timer);
    this.timer = -1;
    let record = null;
    try {
      record = await call('Job', id);
    } catch {
      // it was removed, or the engine is away: the table says so
    }
    if (this.row?.id !== id) return; // another row by now
    this.record = record || { id };
    this.timer = isActive(this.row) ? setTimeout(() => this.row?.id === id && this.read(id), EVERY_MS) : 0;
    this.showFile(this.row);
  }
}

function makeButton(label, run) {
  const button = createElement('button', '', label);
  button.type = 'button';
  button.addEventListener('click', run);
  return button;
}

function speedText(row) {
  if (!row.speed) return '';
  return `${formatSpeed(row.speed)}${row.left === null ? '' : `, ${formatDuration(row.left)} left`}`;
}
