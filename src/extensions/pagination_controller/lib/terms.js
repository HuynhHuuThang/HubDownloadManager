// SPDX-License-Identifier: GPL-3.0-or-later
// The short names the pages show, and what each one means. One place for both: the pages draw a name with an (i)
// button from here (pages/term_tips.js), and the run page's error messages use the same names.

import { DEFAULT_SETTINGS, RANGES } from './queue.js';

export const TERMS = Object.freeze({
  // finding the pages
  siteUrl: {
    label: 'Site URL',
    text: 'Any listing page of the site. Detect opens it in a background tab, reads its page-number links and fills in '
      + 'the fields below. Chrome asks once for permission to read that site.',
  },
  template: {
    label: 'URL pattern',
    text: 'The address all the pages share, with {n} where the page number goes.',
    example: 'https://example.com/page/{n}/',
  },
  page1Url: {
    label: 'First page URL',
    text: "Page 1's own address, for sites where it doesn't follow the pattern (often the home page). Leave it empty to "
      + 'use the pattern for page 1 too.',
  },
  to: { label: 'To', text: 'The last page to open. One run holds at most 10,000 pages.' },
  only: {
    label: 'Only',
    text: 'Open just these pages of the range. Use commas between pages and a dash for a run of pages. Empty: every page.',
    example: '5-20, 31, 40-45',
  },
  skip: {
    label: 'Skip',
    text: 'Leave these pages out, written the same way as Only. Empty: nothing is left out.',
    example: '13, 200-250',
  },

  // the rules
  delayMs: {
    label: 'Delay', unit: 'ms',
    text: 'How long to wait after a page opens or closes before opening the next one. 1000 ms is 1 second.',
  },
  tabsAtOnce: {
    label: 'Tabs', unit: '',
    text: 'How many pages may be open at the same time. 1 opens them one after another. For a Background scan: how many '
      + 'pages are read at the same time.',
  },
  loadTimeoutS: {
    label: 'Load timeout', unit: 's',
    text: "How long a page may take to load. After that it counts as failed and the run goes on with the next one.",
  },
  pauseAfterFails: {
    label: 'Skip limit', unit: 'pages',
    text: 'Pause the run when this many pages in a row fail or are given up on, so you can see what is wrong. 0: never pause.',
  },
  useReceiver: {
    label: 'Use HubDownload',
    text: 'On: each loaded page is handed to HubDownload, and closes when HubDownload says it is done. '
      + 'Off: pages only open, stay for the Open time, and close.',
  },
  dwellMs: {
    label: 'Open time', unit: 'ms',
    text: 'How long a loaded page stays open when HubDownload is off or not connected.',
  },
  pageTimeoutMin: {
    label: 'Page timeout', unit: 'min',
    text: 'The longest HubDownload may work on one page. After that the page is closed as timed out and the run goes on.',
  },
  idleTimeoutS: {
    label: 'Check after', unit: 's',
    text: 'When HubDownload has said nothing about a page for this long, the controller asks how it is going.',
  },
  statusEveryS: {
    label: 'Check every', unit: 's',
    text: 'The time between two such questions while there is still no answer.',
  },
  statusTries: {
    label: 'Max checks', unit: 'times',
    text: 'How many times to ask. With no answer to any of them, the page is given up on and the run goes on.',
  },

  // reading links
  scanTab: {
    label: 'Real tab',
    text: 'Opens each page in a tab, so it also finds links that JavaScript adds. Slower.',
  },
  scanFetch: {
    label: 'Background',
    text: "Reads each page's HTML without opening a tab. Faster, but it misses links that JavaScript adds.",
  },

  urlList: {
    label: 'URLs',
    text: 'One address per line, at most 5,000. They open in this order, under the rules on this page, and can be on '
      + 'different sites. Repeated lines and lines that are not a web address are skipped.',
  },
  receiverId: {
    label: 'Receiver ID',
    text: "The ID of the extension that gets the pages: HubDownload's. Find it in the HubDownload app under Settings, "
      + 'Pagination Controller, or in chrome://extensions. It is 32 letters from a to p.',
  },
});

// "0 to 3,600,000 ms · default 1,000" for a number setting; '' for any other term.
export function limitsLine(name) {
  const range = RANGES[name];
  if (!range) return '';
  const number = (n) => n.toLocaleString('en');
  const unit = TERMS[name]?.unit;
  return `${number(range[0])} to ${number(range[1])}${unit ? ` ${unit}` : ''} · default ${number(DEFAULT_SETTINGS[name])}`;
}
