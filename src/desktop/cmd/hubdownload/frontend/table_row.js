// SPDX-License-Identifier: GPL-3.0-or-later
//
// One row of the downloads table: a file, or a batch. Its nodes are made once and then only what changed is written,
// so twenty downloads sending progress twice a second change a few texts, and a click is never lost.

import { CATEGORIES, formatLeft, fromText, progressText, splitName } from './downloads_view.js';
import { formatSize } from './lib/review.js';
import { formatSpeed } from './lib/downloads.js';
import { createElement, createIcon, setAttribute, setIcon, setText } from './dom.js';

function makeSmallButton(className, icon) {
  const button = createElement('button', className);
  button.type = 'button';
  button.tabIndex = -1; // the table has the focus; the keyboard has its own ways
  button.append(createIcon(icon));
  return button;
}

// makeRow makes a row's nodes, empty: updateRow fills them.
export function makeRow(id) {
  const root = createElement('tr');
  root.id = `row-${id}`;
  root.dataset.id = id;
  const addCell = (className, ...children) => {
    const cell = createElement('td', className);
    cell.append(...children);
    root.append(cell);
    return cell;
  };

  const check = createElement('input');
  check.type = 'checkbox';
  check.tabIndex = -1;
  addCell('c-check', check);

  const fold = makeSmallButton('fold', 'fold');
  const tile = createElement('span', 'tile');
  const [start, end] = [createElement('span', 'start'), createElement('span', 'end')];
  const name = createElement('span', 'name');
  name.append(start, end);
  const from = createElement('span', 'from');
  const words = createElement('div', 'words');
  words.append(name, from);
  const file = createElement('div', 'file');
  file.append(fold, tile, words);
  addCell('c-name', file);

  const size = addCell('c-size num');

  const statusIcon = createElement('span', 'status-icon');
  const statusText = createElement('span');
  const status = createElement('span', 'status');
  status.append(statusIcon, statusText);
  addCell('c-status', status);

  const [left, right] = [createElement('b'), createElement('span', 'muted')];
  const line = createElement('div', 'line');
  line.append(left, right);
  const fill = createElement('span');
  const bar = createElement('div', 'bar');
  bar.append(fill);
  const problem = createElement('div', 'reason');
  addCell('c-progress', line, bar, problem);

  const speed = addCell('c-speed num');
  const time = addCell('c-left num');
  const when = addCell('c-added num');
  addCell('c-fill');
  const more = makeSmallButton('more', 'more');
  addCell('c-more', more);
  return { root, check, fold, tile, name, start, end, from, size, status, statusIcon, statusText, line, left, right, bar, fill, problem, speed, time, when, more };
}

// updateRow writes row into its nodes. how: {index, inBatches, chosen, current, unfolded, when (the last column)}.
export function updateRow(n, row, { index, inBatches, chosen, current, unfolded, when }) {
  const isBatch = row.kind === 'batch';
  const nested = inBatches && !isBatch;
  n.root.classList.toggle('nested', nested);
  n.root.classList.toggle('current', current);
  setAttribute(n.root, 'aria-selected', chosen);
  setAttribute(n.root, 'aria-rowindex', index + 2); // the headings are row 1
  setAttribute(n.root, 'aria-level', inBatches ? (isBatch ? 1 : 2) : null);
  setAttribute(n.root, 'aria-expanded', isBatch ? unfolded : null);
  n.check.checked = chosen;
  setAttribute(n.check, 'aria-label', `Select ${row.name}`);
  setAttribute(n.more, 'aria-label', `More for ${row.name}`);

  n.fold.hidden = !isBatch;
  setAttribute(n.fold, 'aria-label', isBatch ? `${unfolded ? 'Hide' : 'Show'} the files of ${row.name}` : null);
  setIcon(n.tile, isBatch ? 'stack' : row.category);
  setAttribute(n.tile, 'title', isBatch ? null : CATEGORIES[row.category]);
  const [start, end] = splitName(row.name, isBatch ? 10 : 9);
  setText(n.start, start);
  setText(n.end, end);
  setAttribute(n.name, 'title', isBatch ? row.fullName : row.name);
  const from = fromText(row, nested);
  setText(n.from, from);
  setAttribute(n.from, 'title', from);
  n.from.classList.toggle('warn', Boolean(row.notVerified));

  setText(n.size, formatSize(row.size) || '–');
  n.status.className = `status ${row.tone}`;
  setIcon(n.statusIcon, row.icon);
  setText(n.statusText, row.label);
  updateProgress(n, row, isBatch);
  setText(n.speed, formatSpeed(row.speed));
  setText(n.time, formatLeft(row.left));
  setText(n.when, when);
}

// updateProgress shows the bar, or why a file failed or waits for you.
function updateProgress(n, row, isBatch) {
  const problem = isBatch ? '' : row.problem;
  n.problem.hidden = !problem;
  setText(n.problem, problem);
  setAttribute(n.problem, 'title', problem || null);
  n.problem.classList.toggle('waiting', row.state === 'resolving');

  const nothing = Boolean(problem) || (!isBatch && row.state === 'canceled');
  const { left, right } = progressText(row);
  n.line.hidden = nothing || (!left && !right);
  setText(n.left, left);
  setText(n.right, right);
  const unknown = row.percent === null && row.state === 'downloading'; // on its way, but of a size nobody knows
  n.bar.hidden = nothing || (row.percent === null && !unknown);
  const stopped = isBatch && !row.moving;
  const tone = row.state === 'done' || stopped ? 'ok' : row.state === 'paused' ? 'warn' : row.tone === 'run' ? '' : 'wait';
  n.bar.className = `bar ${tone}${unknown ? ' unknown' : ''}`;
  n.fill.style.width = unknown ? '' : `${(row.percent ?? 0).toFixed(1)}%`;
}
