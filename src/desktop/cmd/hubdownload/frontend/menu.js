// SPDX-License-Identifier: GPL-3.0-or-later
//
// The window's menus and questions: a row's or a heading's menu, and the dialog that asks before something is
// removed, deleted or run.

import { createElement, createIcon } from './dom.js';

let open = null; // {menu, onClose}

export function closeMenu() {
  if (!open) return;
  const { menu, onClose } = open;
  open = null;
  const hadFocus = menu.contains(document.activeElement);
  menu.remove();
  if (hadFocus) onClose?.();
}

// openMenu shows groups of items {label, icon, run, danger} at x, y, kept inside the window. onClose is called when
// the menu closes with the focus in it: give the focus back there.
export function openMenu(x, y, groups, onClose) {
  closeMenu();
  const menu = createElement('div', 'menu');
  menu.setAttribute('role', 'menu');
  groups.filter(group => group.length).forEach((group, i) => {
    if (i) menu.append(createElement('hr'));
    for (const item of group) {
      const button = createElement('button', item.danger ? 'danger' : '');
      button.type = 'button';
      button.setAttribute('role', 'menuitem');
      button.append(createIcon(item.icon), item.label);
      button.addEventListener('click', () => {
        closeMenu();
        item.run();
      });
      menu.append(button);
    }
  });
  document.body.append(menu);
  open = { menu, onClose };
  const box = menu.getBoundingClientRect();
  menu.style.left = `${Math.max(4, Math.min(x, innerWidth - box.width - 6))}px`;
  menu.style.top = `${Math.max(4, Math.min(y, innerHeight - box.height - 6))}px`;
  menu.querySelector('button')?.focus();
  menu.addEventListener('keydown', (e) => {
    const buttons = [...menu.querySelectorAll('button')];
    const at = buttons.indexOf(document.activeElement);
    const to = { ArrowDown: at + 1, ArrowUp: at - 1 + buttons.length, Home: 0, End: buttons.length - 1 }[e.key];
    if (to !== undefined) buttons[to % buttons.length].focus();
    else if (e.key === 'Escape' || e.key === 'Tab') closeMenu();
    else return;
    e.preventDefault();
    e.stopPropagation();
  });
}

document.addEventListener('pointerdown', (e) => {
  if (open && !open.menu.contains(e.target)) closeMenu();
});
window.addEventListener('blur', closeMenu);
window.addEventListener('resize', closeMenu);

// ask shows a question {title, text, yes} and answers true for yes. Cancel has the focus: Enter alone changes nothing.
export function ask({ title, text, yes }) {
  return new Promise((resolve) => {
    const dialog = createElement('dialog', 'ask');
    const heading = createElement('h2', '', title);
    heading.id = 'ask-title';
    dialog.setAttribute('aria-labelledby', heading.id);
    const buttons = createElement('div', 'buttons');
    const no = createElement('button', '', 'Cancel');
    const sure = createElement('button', 'kill', yes);
    no.type = sure.type = 'button';
    const answer = (said) => { // at once: the dialog's own close event comes late in a window that isn't drawn
      dialog.close();
      dialog.remove();
      resolve(said);
    };
    no.addEventListener('click', () => answer(false));
    sure.addEventListener('click', () => answer(true));
    dialog.addEventListener('cancel', (e) => { // Escape
      e.preventDefault();
      answer(false);
    });
    buttons.append(no, sure);
    dialog.append(heading, createElement('p', '', text), buttons);
    document.body.append(dialog);
    dialog.showModal();
    no.focus();
  });
}
