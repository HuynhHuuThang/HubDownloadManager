// SPDX-License-Identifier: GPL-3.0-or-later
//
// The popup's Copy report (spec contract 16.8): a tab's history, the media found on it and the state of HubDownload, as
// text a person can read and paste. Pure, so node --test can check it.

import { describeAddress, shortenAddress, shortenText } from './history.js';

// Why a player has a button or not: the words judgePlayer (lib/player_match.js) gives.
export const REASONS = {
  file: 'it plays a file',
  'source-file': 'it has a <source> file, not loaded yet',
  stream: 'it plays a stream, and its frame loaded a playlist',
  'no-box': "it isn't visible on the page",
  camera: 'it shows a camera or a call',
  'load-error': "its video couldn't be loaded",
  'too-small': 'too small, so taken for a preview (the limit is 200 x 112, lying or standing)',
  'background-clip': 'taken for a background clip: it loops, is muted and has no controls',
  'no-playlist': 'it plays a stream, but its frame loaded no playlist',
  'no-length': "it plays a stream whose length isn't known yet",
  live: 'it plays a live stream',
  'no-address': 'it has no video yet',
};

const CAUSES = { intro: 'by itself, the first time on screen', hover: 'under the mouse' };

const twoDigits = (n) => String(n).padStart(2, '0');

function formatTime(at) {
  const t = new Date(at);
  if (Number.isNaN(t.getTime())) return '--:--:--.---';
  return `${[t.getHours(), t.getMinutes(), t.getSeconds()].map(twoDigits).join(':')}.${String(t.getMilliseconds()).padStart(3, '0')}`;
}

function formatDate(at) {
  const t = new Date(at);
  return `${t.getFullYear()}-${twoDigits(t.getMonth() + 1)}-${twoDigits(t.getDate())} ${formatTime(at).slice(0, 8)}`;
}

function formatLength(length) {
  if (length === 'endless') return 'endless';
  return Number.isFinite(length) ? `${Math.round(length * 10) / 10} s` : 'length unknown';
}

function formatSize(bytes) {
  if (!(bytes > 0)) return 'size unknown';
  return bytes >= 1048576 ? `${(bytes / 1048576).toFixed(1)} MB` : `${Math.ceil(bytes / 1024)} KB`;
}

// describeEvent is an event's text, without its time and player. named writes an address with its code.
function describeEvent(e, named) {
  switch (e.event) {
    case 'player':
      return `${e.button ? 'BUTTON' : 'NO BUTTON'}: ${REASONS[e.reason] ?? e.reason}. ${e.width} x ${e.height} px, ${formatLength(e.length)}. ${named(e)}`;
    case 'shown':
      return `the button shows ${CAUSES[e.cause] ?? e.cause}, at ${e.left}, ${e.top} in a window of ${e.windowWidth} x ${e.windowHeight}`;
    case 'mouse':
      return 'the mouse moved in this frame';
    case 'closed':
      return 'the button was closed with its ✕: it stays away until a reload';
    case 'off':
      return 'the buttons were switched off in the popup';
    case 'on':
      return 'the buttons were switched on in the popup';
    case 'gone':
      return 'the player left the page, and its button with it';
    case 'click':
      return `CLICK. ${named(e)}`;
    case 'streams':
      return `compared ${e.found} ${e.found === 1 ? 'stream' : 'streams'} with the player's ${formatLength(e.length)} (blob: players here: ${e.blobPlayers}): ${e.sure ? 'sure of' : 'not sure, so asking between'} `
        + e.streams.map(s => `[${s.kind ?? 'not readable'}, ${formatLength(s.length)}${s.fits ? ', fits' : ''}] ${named(s)}`).join('; ');
    case 'pick':
      return `PICKED from the list. ${named(e)}`;
    case 'answer':
      return `${{ added: 'ADDED', list: 'ASKED WHICH ONE' }[e.state] ?? 'REFUSED'} after ${e.ms} ms: ${e.message}${e.batch ? ` (batch ${e.batch})` : ''}`;
    case 'starting':
      return "HubDownload wasn't running: starting it";
    case 'failed':
      return `FAILED after it was added: ${e.message} (batch ${e.batch})`;
    case 'popup':
      return `Download in the popup: ${e.ok ? 'ADDED' : 'REFUSED'}: ${e.message}${e.batch ? ` (batch ${e.batch})` : ''}. ${named(e)}`;
    case 'page':
      return '--- the tab opened a page, or reloaded ---';
    case 'error':
      return `ERROR in the extension: ${e.message}`;
    default:
      return e.event;
  }
}

function describeRelay(status) {
  if (!status) return 'not asked yet';
  if (status.notInstalled) return "its relay isn't installed for Chrome";
  if (status.relay !== 'connected') return `the relay is ${status.relay}${status.error ? `: ${shortenText(status.error)}` : ''}`;
  if (!status.engine) return 'the relay is connected, the engine has not answered yet';
  if (!status.engine.connected) return `not running${status.engine.message ? `: ${shortenText(status.engine.message)}` : ''}`;
  return `running${status.engine.version ? `, version ${status.engine.version}` : ''}`;
}

// nameFrames gives each frame of the history and the items a letter: A, B, … Z, then F27.
function nameFrames(events, items) {
  const names = new Map();
  for (const id of [...events.map(e => e.frame), ...items.flatMap(i => i.documents ?? [])]) {
    if (id && !names.has(id)) names.set(id, names.size < 26 ? String.fromCharCode(65 + names.size) : `F${names.size + 1}`);
  }
  return names;
}

// makeReport is the report's text. history and captured are the tab's (or undefined), page its address, relay the
// relay's status, switchedOn whether the popup's switch is on, version the extension's, browser a user-agent string.
export function makeReport({ history, captured, page, relay, switchedOn = true, version, browser, now }) {
  const events = history?.events ?? [];
  const items = captured?.items ?? [];
  const frames = nameFrames(events, items);
  const marks = new Map(items.map((item, i) => [describeAddress(item.url).mark, i + 1]));
  const named = ({ address, mark }) => {
    if (!address) return 'No address';
    return `${address} #${mark}${marks.has(mark) ? ` = media ${marks.get(mark)}` : ''}`;
  };

  const media = items.map((item, i) => {
    const { address, mark } = describeAddress(item.url);
    const kind = item.kind === 'playlist' ? `${item.tag ?? ''} playlist`.trim() : `file, ${item.contentType || 'no type'}, ${formatSize(item.size)}`;
    const where = (item.documents ?? []).map(id => frames.get(id)).join(', ');
    return `  ${i + 1}. ${formatTime(item.capturedAt)}  ${kind}  ${address} #${mark}${where ? `  (frame ${where})` : ''}`;
  });
  const lines = events.map((e) => {
    const who = e.frame ? `${frames.get(e.frame)}${e.player ?? ''}${e.tag ? ` ${e.tag}` : ''}` : '';
    return `  ${formatTime(e.at)}  ${who ? `${who}  ` : ''}${describeEvent(e, named)}`;
  });
  const sites = [...frames].map(([id, name]) => `  ${name} = ${events.findLast(e => e.frame === id && e.site)?.site ?? 'a frame without players'}`);

  return [
    'HubDownload problem report',
    `Made ${formatDate(now)}. Nothing was sent anywhere: this text is only on your clipboard.`,
    'It names the sites this tab visited. It has no cookies, login tokens or page titles, and of an address only the site and the file name.',
    '',
    `Media Sniffer ${version}, ${String(browser).match(/(?:Edg|Chrome)\/[\d.]+/g)?.at(-1) ?? 'unknown browser'}`,
    `HubDownload: ${describeRelay(relay)}`,
    `Download button on players: ${switchedOn ? 'on' : 'SWITCHED OFF in the popup, so no player gets one'}`,
    `This tab: ${shortenAddress(page) || 'unknown'}`,
    '',
    `MEDIA FOUND ON THIS PAGE (${items.length})`,
    ...(media.length ? media : ['  None.']),
    '',
    `WHAT THE BUTTON DID (${events.length})`,
    ...(history?.dropped ? [`  ${history.dropped} older events are not kept.`] : []),
    ...(lines.length ? lines : ["  Nothing: no video or audio player was seen. A page that was open before the extension was installed or updated needs a reload."]),
    ...(sites.length ? ['', 'FRAMES (A1 is the first player of frame A)', ...sites] : []),
    '',
  ].join('\n');
}
