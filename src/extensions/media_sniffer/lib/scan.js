// SPDX-License-Identifier: GPL-3.0-or-later
//
// Scan page (spec contract 6): the popup's button reads every frame of the current tab for media the network
// sniffer may have missed, such as a <video preload="none"> that never loaded. It reads the page only: it
// never follows a link (no crawling), never clicks and never fetches anything.
//
// scanFrame runs in each frame (chrome.scripting serializes it, so it uses nothing from outside);
// scannedItems turns what the frames saw into items, by the detection rules of lib/detect.js.

import { classify } from './detect.js';

// scanFrame lists the frame's media element sources and its links that look like media files. Links are
// cut down here by their extension, so a page with thousands of links doesn't send them all.
export function scanFrame() {
  const media = /\.(mp4|m4v|webm|mkv|mov|mp3|m4a|ogg|oga|opus|flac|wav|m3u8|mpd)$/i;
  const found = [];
  for (const el of document.querySelectorAll('video, audio')) {
    const src = el.currentSrc || el.src; // src: set even when preload="none" kept it from loading
    if (src) found.push({ url: src, from: el.tagName.toLowerCase(), type: '' });
  }
  for (const el of document.querySelectorAll('video source, audio source')) {
    if (el.src) found.push({ url: el.src, from: 'source', type: el.type || '' });
  }
  for (const a of document.querySelectorAll('a[href]')) {
    let path = '';
    try {
      path = new URL(a.href).pathname;
    } catch {
      continue;
    }
    if (media.test(path)) found.push({ url: a.href, from: 'link', type: '' });
  }
  return { page: location.href, found };
}

// scannedItems turns the frames' results (scanFrame's, one per frame) into items like the capture's:
// {url, contentType, size, requestHeaders, capturedAt, scanned, kind, tag?}. A media element's source is
// media even without a file extension (the element plays it); a link counts only when detection says it is
// media or a playlist. Segments are skipped, blob: sources are streams. The frame's address is the Referer
// a download sends, as the browser would. One item per URL.
export function scannedItems(frames, now = new Date()) {
  const items = [];
  const seen = new Set();
  for (const frame of frames || []) {
    const page = /^https?:/i.test(frame?.page || '') ? frame.page : '';
    for (const f of frame?.found || []) {
      const url = String(f?.url || '');
      if (!url || seen.has(url)) continue;
      const type = String(f.type || '').toLowerCase();
      let kind = classify(url, type);
      if (!kind && f.from !== 'link' && /^https?:/i.test(url)) kind = { kind: 'media' };
      if (!kind || kind.kind === 'segment') continue;
      seen.add(url);
      if (kind.kind === 'stream') {
        items.push({ url, kind: 'stream' });
        continue;
      }
      items.push({
        url,
        contentType: type,
        size: null,
        requestHeaders: page ? [{ name: 'Referer', value: page }] : [],
        capturedAt: now.toISOString(),
        scanned: true,
        ...kind,
      });
    }
  }
  return items;
}
