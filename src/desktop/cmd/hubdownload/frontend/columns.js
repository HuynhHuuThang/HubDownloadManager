// SPDX-License-Identifier: GPL-3.0-or-later
//
// The table's columns and their widths. Until you drag a border, the name column takes the free space. The first drag
// fixes every column where it stands, so the border follows the pointer and no other column moves; when they don't
// fit, the table scrolls sideways. Double-click a border to fit its column to the text.

import { createElement, createIcon, loadSaved, save } from './dom.js';

const KEY = 'hubdl.columns';
const MAX = 1200;
const EDGES = 34 + 40; // the checkbox's and the "…" column
// key, label, class, narrowest, and the width it has in downloads.css (for a column hidden in a narrow window)
export const COLUMNS = [
  { key: 'name', label: 'Name', className: 'c-name', min: 140, start: 260 }, { key: 'size', label: 'Size', className: 'c-size num', min: 56, start: 74 },
  { key: 'status', label: 'Status', className: 'c-status', min: 70, start: 118 }, { key: 'progress', label: 'Progress', className: 'c-progress', min: 80, start: 136 },
  { key: 'speed', label: 'Speed', className: 'c-speed num', min: 60, start: 80 }, { key: 'left', label: 'Time left', className: 'c-left num', min: 60, start: 74 },
  { key: 'added', label: 'Added', className: 'c-added num', min: 70, start: 128 },
];

export const clampWidth = (column, px) => Math.round(Math.max(column.min, Math.min(MAX, px)));

// readWidths is the saved widths when every column has one that makes sense, or null.
export function readWidths(saved) {
  if (!saved || !COLUMNS.every(c => Number.isFinite(saved[c.key]))) return null;
  return Object.fromEntries(COLUMNS.map(c => [c.key, clampWidth(c, saved[c.key])]));
}

// Columns draws the table's head and looks after the widths.
export class Columns {
  // onSort(key) is called by a heading's click; fit(key) says how wide a column's text is.
  constructor({ table, head, wrap, guide, onSort, fit }) {
    Object.assign(this, { table, wrap, guide, fit });
    this.widths = readWidths(loadSaved(KEY, null));
    this.heads = new Map();
    this.pickAll = createElement('input');
    this.pickAll.type = 'checkbox';
    this.pickAll.setAttribute('aria-label', 'Select all shown');
    const pick = createElement('th', 'c-check');
    pick.append(this.pickAll);
    head.append(pick, ...COLUMNS.map(c => this.makeHead(c, onSort)), createElement('th', 'c-fill'), createElement('th', 'c-more'));
    this.fill = head.querySelector('.c-fill');
    this.apply();
    new ResizeObserver(() => this.widths && this.apply()).observe(wrap); // a column came back or left with the window's width
  }

  makeHead(column, onSort) {
    const th = createElement('th', column.className);
    th.dataset.column = column.key;
    const sort = createElement('button', '', column.label);
    sort.type = 'button';
    sort.append(createIcon('arrow'));
    sort.addEventListener('click', () => onSort(column.key));
    const grip = createElement('span', 'grip');
    grip.tabIndex = 0;
    grip.title = 'Drag to resize. Double-click to fit the text.';
    for (const [name, value] of Object.entries({ role: 'separator', 'aria-orientation': 'vertical', 'aria-label': `Width of ${column.label}` })) grip.setAttribute(name, value);
    grip.addEventListener('pointerdown', (e) => this.drag(e, column, grip));
    grip.addEventListener('dblclick', () => this.fitColumn(column.key));
    grip.addEventListener('keydown', (e) => {
      const step = { ArrowLeft: -16, ArrowRight: 16 }[e.key];
      if (step) this.setWidth(column, th.offsetWidth + step);
      else if (e.key === 'Enter') this.fitColumn(column.key);
      else return;
      save(KEY, this.widths);
      e.preventDefault();
      e.stopPropagation();
    });
    th.append(sort, grip);
    this.heads.set(column.key, { th, sort });
    return th;
  }

  // showSort marks the sorted column; addedLabel is what the last column is called in this view.
  showSort(key, desc, addedLabel) {
    for (const [name, { th }] of this.heads) th.setAttribute('aria-sort', name === key ? (desc ? 'descending' : 'ascending') : 'none');
    const label = this.heads.get('added').sort.firstChild;
    if (label.data !== addedLabel) label.data = addedLabel;
  }

  apply() {
    let sum = EDGES;
    for (const { key } of COLUMNS) {
      const { th } = this.heads.get(key);
      th.style.width = this.widths ? `${this.widths[key]}px` : '';
      if (this.widths && getComputedStyle(th).display !== 'none') sum += this.widths[key];
    }
    this.fill.style.width = this.widths ? 'auto' : '';
    this.table.style.width = this.widths ? `max(100%, ${sum}px)` : '';
  }

  setWidth(column, px) {
    this.widths ||= Object.fromEntries(COLUMNS.map(c => [c.key, this.heads.get(c.key).th.offsetWidth || c.start]));
    this.widths[column.key] = clampWidth(column, px);
    this.apply();
  }

  fitColumn(key) {
    this.setWidth(COLUMNS.find(c => c.key === key), this.fit(key));
    save(KEY, this.widths);
  }

  reset() {
    this.widths = null;
    save(KEY, null);
    this.apply();
  }

  drag(e, column, grip) {
    if (e.button) return;
    e.preventDefault();
    const { th } = this.heads.get(column.key);
    const from = e.clientX;
    const width = th.offsetWidth;
    const scrolled = this.wrap.scrollLeft;
    let x = from;
    let edge = 0; // the timer that scrolls the table while the pointer is at its right edge
    const follow = () => {
      this.setWidth(column, width + x - from + this.wrap.scrollLeft - scrolled);
      const [main, head] = [this.guide.parentElement.getBoundingClientRect(), th.getBoundingClientRect()];
      this.guide.hidden = false;
      this.guide.style.left = `${head.right - main.left - 2}px`;
      this.guide.style.top = `${head.top - main.top}px`;
    };
    const atEdge = () => {
      if (x <= this.wrap.getBoundingClientRect().right - 24) return;
      this.setWidth(column, width + x - from + this.wrap.scrollLeft - scrolled + 14); // room first, then scroll into it
      this.wrap.scrollLeft += 14;
      follow();
    };
    const move = (ev) => {
      if (!edge && Math.abs(ev.clientX - from) < 3) return; // a click, or a double click's first half
      x = ev.clientX;
      follow();
      edge ||= setInterval(atEdge, 30);
    };
    grip.setPointerCapture(e.pointerId);
    grip.classList.add('on');
    document.body.classList.add('resizing');
    grip.addEventListener('pointermove', move);
    grip.addEventListener('lostpointercapture', () => {
      clearInterval(edge);
      grip.removeEventListener('pointermove', move);
      grip.classList.remove('on');
      document.body.classList.remove('resizing');
      this.guide.hidden = true;
      if (edge) save(KEY, this.widths);
    }, { once: true });
  }
}
