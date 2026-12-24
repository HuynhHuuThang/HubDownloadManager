// SPDX-License-Identifier: GPL-3.0-or-later
//
// Detection (spec contract 6): which requests are media worth listing. Pure, so node --test can
// check it; background.js feeds it what chrome.webRequest sees.
//
// The order matters. A segment usually says video/mp4 or video/mp2t, so the segment checks come
// before "trust the label", or a player's 500 pieces would be listed as 500 videos.

// Whole files. Segments (.ts, .m4s, .m4f) are left out on purpose.
const MEDIA_EXTENSIONS = ['.mp4', '.m4v', '.webm', '.mkv', '.mov', '.mp3', '.m4a', '.ogg', '.oga', '.opus', '.flac', '.wav'];
const PLAYLIST_EXTENSIONS = ['.m3u8', '.mpd'];
const SEGMENT_EXTENSIONS = ['.ts', '.m4s', '.m4f'];
// An init segment holds a stream's headers, not its pictures: init.mp4, init-0.m4s, video_init.mp4,
// init.720p.mp4. "initial.mp4" is a normal file.
const INIT_SEGMENT = /(^|[-_.])init\d*([-_.][^/]*)?\.(mp4|m4v|m4a|m4s|webm|cmfv|cmfa)$/;

export function getHeader(headers, name) {
  name = name.toLowerCase();
  const header = (headers || []).find(h => h.name.toLowerCase() === name);
  return header ? header.value : '';
}

// withoutCookies drops the Cookie header: cookies are fetched live when a download starts
// (spec contract 2), so a captured one is never kept, not even in session storage.
export function withoutCookies(headers) {
  return (headers || []).filter(h => h.name.toLowerCase() !== 'cookie');
}

// A 206 answer carries the full size after the slash: "bytes 0-1048575/52428800".
export function totalSize(responseHeaders) {
  const match = getHeader(responseHeaders, 'content-range').match(/\/(\d+)$/);
  if (match) return Number(match[1]);
  const length = getHeader(responseHeaders, 'content-length');
  return length ? Number(length) : null;
}

// classify says what a URL with this (lowercase) Content-Type is:
//   {kind: 'media'}               a whole file: listed
//   {kind: 'playlist', tag: 'HLS'|'DASH'} a stream's playlist or manifest: listed and downloadable (spec v2 contract 9)
//   {kind: 'segment'}             a piece of a stream: never listed
//   {kind: 'stream'}              a blob: address (MSE): "stream, not downloadable", unless a playlist explains it
//   null                          not media
export function classify(url, contentType = '') {
  if (/^blob:/i.test(url)) return { kind: 'stream' };
  let parsed;
  try {
    parsed = new URL(url);
  } catch {
    return null;
  }
  if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return null;
  const path = parsed.pathname.toLowerCase();
  const name = path.slice(path.lastIndexOf('/') + 1);
  const type = contentType.toLowerCase();

  if (type.startsWith('video/mp2t') || type.includes('iso.segment')) return { kind: 'segment' };
  if (SEGMENT_EXTENSIONS.some(ext => name.endsWith(ext)) || INIT_SEGMENT.test(name)) return { kind: 'segment' };
  if (type.includes('mpegurl')) return { kind: 'playlist', tag: 'HLS' };
  if (type.includes('dash+xml')) return { kind: 'playlist', tag: 'DASH' };
  if (PLAYLIST_EXTENSIONS.some(ext => name.endsWith(ext))) return { kind: 'playlist', tag: name.endsWith('.mpd') ? 'DASH' : 'HLS' };
  if (type.startsWith('video/') || type.startsWith('audio/')) return { kind: 'media' };
  // The label is missing or vague (application/octet-stream): look at the name. A web page named
  // like a video still isn't one.
  if (type.startsWith('text/html')) return null;
  if (MEDIA_EXTENSIONS.some(ext => name.endsWith(ext))) return { kind: 'media' };
  return null;
}

// What one tab has shown: the files and playlists to list, the blob: streams, and how many
// segments were skipped. Tabs are values: addToTab returns a new one, or the same one when
// nothing changed (so the caller can skip a storage write).
export function emptyTab() {
  return { items: [], streams: [], segments: 0 };
}

// addToTab is the tab with what one request showed.
// An item's `documents` are the ids of the pages and frames that asked for it (spec contract 16.7), so the on-page
// button can tell a player's own playlists from another frame's.
export function addToTab(tab, item) {
  switch (item.kind) {
    case 'media':
    case 'playlist':
      return addItem(tab, item);
    case 'stream':
      if (tab.streams.includes(item.url)) return tab;
      return { ...tab, streams: [...tab.streams, item.url] };
    case 'segment':
      return { ...tab, segments: tab.segments + 1 };
    default:
      return tab;
  }
}

// addItem lists an item once per URL. Asked for again (a Range request, say) the first one stays; a document that
// hadn't asked for it yet joins its documents.
function addItem(tab, item) {
  const known = tab.items.find(i => i.url === item.url);
  if (!known) return { ...tab, items: [...tab.items, item] };
  const documents = known.documents ?? [];
  const added = (item.documents ?? []).filter(id => !documents.includes(id));
  if (added.length === 0) return tab;
  return { ...tab, items: tab.items.map(i => (i === known ? { ...i, documents: [...documents, ...added] } : i)) };
}

// streamCount is how many "stream (blob:/MSE): not downloadable" the tab has. None when it showed a
// playlist: the player is playing that playlist through MSE, and the playlist is what to download
// (spec v2 contract 9). Otherwise its blob: addresses, or one when segments came with no playlist to
// explain them (a player feeding MSE by itself, DRM-protected ones included).
export function streamCount(tab) {
  if (tab.items.some(i => i.kind === 'playlist')) return 0;
  return Math.max(tab.streams.length, tab.segments > 0 ? 1 : 0);
}
