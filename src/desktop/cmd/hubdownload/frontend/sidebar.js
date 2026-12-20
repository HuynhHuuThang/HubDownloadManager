// SPDX-License-Identifier: GPL-3.0-or-later
//
// The window's sidebar, the same on every page: the status views, Batches, the categories, and the Review log and
// Settings pages. The views are addresses (index.html#view=cat:video), so they work from every page.

import { STATUS_VIEWS, BATCHES, CATEGORIES, countViews, viewFromHash } from './downloads_view.js';
import { feed, onFeed } from './feed.js';
import { createElement, createIcon, getElement, setAttribute, setText } from './dom.js';

const PAGES = { review: ['Review log', 'log', 'review.html'], settings: ['Settings', 'gear', 'settings.html'] };
const VIEW_ICONS = { all: 'all', unfinished: 'clock', finished: 'check', failed: 'alert' };
const COUNTS_KEY = 'hubdl.counts';

const sidebar = getElement('sidebar');
const page = document.body.dataset.page; // downloads, review or settings
const links = new Map(); // view → {link, count}

function addLink(parent, label, icon, href) {
  const link = createElement('a', 'nav-link');
  link.href = href;
  const count = createElement('span', 'count');
  link.append(createIcon(icon), createElement('span', 'label', label), count);
  parent.append(link);
  return { link, count };
}

function build() {
  const brand = createElement('div', 'brand');
  const logo = createElement('img');
  logo.src = 'icon.png';
  logo.alt = '';
  brand.append(logo, 'HubDownload');
  const views = createElement('div', 'nav-scroll');
  const base = page === 'downloads' ? '' : 'index.html';
  const addView = (view, label, icon) => links.set(view, addLink(views, label, icon, `${base}#view=${view}`));
  for (const [view, label] of Object.entries(STATUS_VIEWS)) addView(view, label, VIEW_ICONS[view]);
  addView(BATCHES, 'Batches', 'stack');
  views.append(createElement('h2', '', 'Categories'));
  for (const [category, label] of Object.entries(CATEGORIES)) addView(`cat:${category}`, label, category);
  const foot = createElement('div', 'nav-foot');
  for (const [name, [label, icon, href]] of Object.entries(PAGES)) {
    const { link } = addLink(foot, label, icon, href);
    if (page === name) link.setAttribute('aria-current', 'page');
  }
  sidebar.append(brand, views, foot);
}

// The last counts are kept for the moment between two pages, before the downloads are loaded again.
function savedCounts() {
  try {
    return JSON.parse(sessionStorage.getItem(COUNTS_KEY)) || {};
  } catch {
    return {};
  }
}

function showCounts(counts) {
  for (const [view, { count }] of links) {
    setText(count, counts[view] > 0 ? String(counts[view]) : '');
    count.classList.toggle('bad', view === 'failed');
  }
}

// showCurrent marks the view the page shows.
function showCurrent() {
  if (page !== 'downloads') return;
  const view = viewFromHash(location.hash) || 'all';
  for (const [name, { link }] of links) setAttribute(link, 'aria-current', name === view ? 'page' : null);
}

build();
showCounts(savedCounts());
showCurrent();
window.addEventListener('hashchange', showCurrent);
onFeed(() => {
  if (!feed.loaded) return;
  const counts = countViews(feed.files, feed.batches.length);
  showCounts(counts);
  try {
    sessionStorage.setItem(COUNTS_KEY, JSON.stringify(counts));
  } catch {
    // the next page starts without numbers
  }
});
