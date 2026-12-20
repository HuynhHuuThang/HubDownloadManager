// SPDX-License-Identifier: GPL-3.0-or-later
// The short names on the pages and their (i) tips. <span data-term="delayMs" data-for="delayMs"></span> becomes the
// field's label, "Delay", with an (i) button; the words are lib/terms.js's.
//
// A tip shows while the pointer or the keyboard focus is on its (i), and the pointer may move onto it. A click keeps
// it open until the next click, a click elsewhere, or Escape. One tip is open at a time.

import { TERMS, limitsLine } from '../lib/terms.js';

const CLOSE_DELAY_MS = 150; // time to move the pointer from the (i) onto the tip
const MARGIN = 8;           // kept free between the tip and the window's edges

let tip = null;     // the one tip element, made on first use
let owner = null;   // the (i) whose tip is open
let pinned = false; // kept open by a click
let closing = null;

// Draws every [data-term] under root.
export function drawTerms(root = document) {
  for (const place of root.querySelectorAll('[data-term]')) {
    const name = place.dataset.term;
    const { label } = TERMS[name];
    const text = document.createElement(place.dataset.for ? 'label' : 'span');
    if (place.dataset.for) text.htmlFor = place.dataset.for;
    text.textContent = label;
    place.replaceChildren(text, makeInfoButton(name, label));
  }
}

function makeInfoButton(name, label) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'info';
  button.setAttribute('aria-label', `What is ${label}?`);
  button.setAttribute('aria-expanded', 'false');
  button.onpointerenter = (e) => { if (e.pointerType === 'mouse' && !pinned) openTip(button, name); };
  button.onpointerleave = closeSoon;
  button.onfocus = () => { if (button.matches(':focus-visible') && !pinned) openTip(button, name); };
  button.onblur = () => { if (owner === button && !pinned) closeTip(); };
  button.onclick = () => {
    if (owner === button && pinned) return closeTip();
    openTip(button, name);
    pinned = true;
  };
  return button;
}

function openTip(button, name) {
  clearTimeout(closing);
  if (owner === button) return;
  closeTip();
  tip ??= makeTip();
  const { label, text, example } = TERMS[name];
  const title = document.createElement('strong');
  title.textContent = label;
  const parts = [title, text];
  if (example) {
    const code = document.createElement('code');
    code.textContent = example;
    parts.push(code);
  }
  if (limitsLine(name)) {
    const limits = document.createElement('div');
    limits.className = 'limits';
    limits.textContent = limitsLine(name);
    parts.push(limits);
  }
  tip.replaceChildren(...parts);
  owner = button;
  button.setAttribute('aria-expanded', 'true');
  button.setAttribute('aria-describedby', 'tip');
  tip.showPopover();
  placeTip(button);
}

// Above the (i), so it doesn't cover the field it explains, or under it when there is no room; never past the
// window's edges.
function placeTip(button) {
  const at = button.getBoundingClientRect();
  const { offsetWidth: width, offsetHeight: height } = tip;
  const above = at.top - height - 4;
  const top = above >= MARGIN ? above : at.bottom + 4;
  tip.style.left = `${Math.max(MARGIN, Math.min(at.left - 12, innerWidth - width - MARGIN))}px`;
  tip.style.top = `${Math.max(MARGIN, Math.min(top, innerHeight - height - MARGIN))}px`;
}

function makeTip() {
  const element = document.createElement('div');
  element.id = 'tip';
  element.className = 'tip';
  element.role = 'tooltip';
  element.popover = 'manual'; // the top layer: nothing on the page covers it or cuts it off
  element.onpointerenter = () => clearTimeout(closing);
  element.onpointerleave = closeSoon;
  document.body.append(element);
  document.addEventListener('pointerdown', (e) => {
    if (owner && !element.contains(e.target) && !owner.contains(e.target)) closeTip();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || !owner) return;
    e.preventDefault(); // in the popup, Escape would close the whole popup
    closeTip();
  });
  addEventListener('scroll', closeTip, { passive: true });
  addEventListener('resize', closeTip);
  return element;
}

function closeSoon() {
  clearTimeout(closing);
  if (!pinned) closing = setTimeout(closeTip, CLOSE_DELAY_MS);
}

function closeTip() {
  clearTimeout(closing);
  pinned = false;
  if (!owner) return;
  owner.setAttribute('aria-expanded', 'false');
  owner.removeAttribute('aria-describedby');
  owner = null;
  tip.hidePopover();
}
