// SPDX-License-Identifier: GPL-3.0-or-later
//
// The on-page button's rules (spec contract 16): which players get a button, and which of a document's streams is
// the one a player is showing. Pure, so node --test can check it. The content script reports a player as
//   {tag: 'video'|'audio', address, sources: [URL], length, width, height, loop, muted, controls, failed, srcObject}
// address is the player's current one ('' while it has none), sources its <source> files, width and height its box in
// px, failed a load error, srcObject a camera or a call. length is in seconds, null while it isn't known, ENDLESS for a
// live stream: Chrome's messages turn NaN and Infinity into null, so those two can't be sent as they are.

export const ENDLESS = 'endless';

// A video is decoration when its longer side or its shorter side is under these (16.1). Sides, not width and height: a
// portrait video in an ordinary player is narrow, and some players shrink the video's box to it.
const MIN_LONG_SIDE_PX = 200;
const MIN_SHORT_SIDE_PX = 112;

// Two lengths are the same when they differ by at most 2 s or 1 %, whichever is larger (16.3): playlists round.
const MIN_LENGTH_GAP_S = 2;
const LENGTH_GAP_SHARE = 0.01;
export const LIST_MAX = 8;

export const isWebAddress = (address) => {
  try {
    return ['http:', 'https:'].includes(new URL(address).protocol);
  } catch {
    return false;
  }
};

export const isBlobAddress = (address) => /^blob:/i.test(String(address ?? ''));

// webSources are the files a player offers in its <source> elements. They count only while the player has no address
// of its own (preload="none"): afterwards its address says which one it took.
export function webSources(player) {
  return player.address ? [] : (player.sources ?? []).filter(isWebAddress);
}

// Decoration, not something to watch: a tiny preview or a background clip.
function isTooSmall({ tag, width, height }) {
  return tag === 'video' && (Math.max(width, height) < MIN_LONG_SIDE_PX || Math.min(width, height) < MIN_SHORT_SIDE_PX);
}

function isBackgroundClip({ tag, loop, muted, controls }) {
  return tag === 'video' && Boolean(loop && muted && !controls);
}

// judgePlayer answers 16.1 for one player: {button, reason}. hasPlaylist: its document has loaded an HLS or DASH
// playlist. The reason is a fixed word; lib/problem_report.js has the sentence for each.
export function judgePlayer(player, hasPlaylist) {
  const no = (reason) => ({ button: false, reason });
  const yes = (reason) => ({ button: true, reason });
  if (!(player?.width > 0 && player?.height > 0)) return no('no-box'); // nowhere to put a button
  if (player.srcObject) return no('camera');
  if (player.failed) return no('load-error');
  if (isTooSmall(player)) return no('too-small');
  if (isBackgroundClip(player)) return no('background-clip');
  if (isBlobAddress(player.address)) {
    if (!hasPlaylist) return no('no-playlist');
    if (player.length === ENDLESS) return no('live');
    return Number.isFinite(player.length) && player.length > 0 ? yes('stream') : no('no-length');
  }
  if (isWebAddress(player.address)) return yes('file');
  return webSources(player).length > 0 ? yes('source-file') : no('no-address');
}

export const canHaveButton = (player, hasPlaylist) => judgePlayer(player, hasPlaylist).button;

// --- Which stream a blob: player is showing (16.3) ------------------------------------------------
// A blob: address says nothing, so the proof is the length: the player knows its video's, and a playlist says its own.

// groupStreams makes a document's streams out of its playlists: captured items, oldest first, with what reading each
// gave (a Map from address to lib/playlist_outline.js's outline; none when it couldn't be read). A master and the
// playlists it lists are one stream: the master is what gets downloaded, so the engine picks the highest quality, and
// its length is the longest of those the player loaded (a subtitle's may be shorter).
export function groupStreams(playlists, outlines) {
  const listed = new Set([...outlines.values()].flatMap(outline => outline?.lists ?? []));
  return playlists.filter(item => !listed.has(item.url)).map((item) => {
    const outline = outlines.get(item.url);
    const lengths = [outline, ...(outline?.lists ?? []).map(url => outlines.get(url))].map(o => o?.length).filter(Number.isFinite);
    return { url: item.url, tag: item.tag, kind: outline?.kind ?? null, length: lengths.length ? Math.max(...lengths) : null };
  });
}

// findFittingStreams returns the streams as long as the player's video. Lengths are in seconds; a stream whose
// playlist couldn't be read has none, and never fits.
export function findFittingStreams(streams, playerLength) {
  if (!Number.isFinite(playerLength)) return [];
  const allowed = Math.max(MIN_LENGTH_GAP_S, playerLength * LENGTH_GAP_SHARE);
  return streams.filter(s => s.length !== null && Math.abs(s.length - playerLength) <= allowed);
}

// chooseStream answers a click on a blob: player: {stream} when it is certain which one it shows, else {list}, the
// streams to pick from with `fits` on those of the player's length. blobPlayers is how many its document has.
export function chooseStream(player, streams, blobPlayers) {
  const fitting = findFittingStreams(streams, player.length);
  if (fitting.length === 1 && !mayBePartOfAnother(fitting[0], streams)) return { stream: fitting[0] };
  const alone = streams.length === 1 && blobPlayers === 1 && Number.isFinite(player.length);
  if (alone && streams[0].length === null) return { stream: streams[0] }; // nothing to confuse it with
  const newest = [...streams].reverse().map(s => ({ ...s, fits: fitting.includes(s) }));
  return { list: [...newest.filter(s => s.fits), ...newest.filter(s => !s.fits)].slice(0, LIST_MAX) };
}

// mayBePartOfAnother: an HLS playlist no master lists, next to a master (or one that couldn't be read, so it may be a
// master) of unknown length. Its links may have been redirected, and then this is one quality of it, or its sound
// alone: right length, wrong file.
function mayBePartOfAnother(stream, streams) {
  if (stream.kind !== 'playlist') return false;
  return streams.some(s => s !== stream && s.length === null && (s.kind === 'master' || s.kind === null));
}
