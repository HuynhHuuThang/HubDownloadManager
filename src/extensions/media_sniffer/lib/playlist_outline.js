// SPDX-License-Identifier: GPL-3.0-or-later
//
// The outline of an HLS playlist or a DASH manifest (spec contract 16.3): what the on-page button needs to tell which
// video it is. It judges nothing: whether a stream is live, protected or broken is the engine's to say (contract 9).
// Pure, so node --test can check it.

const NOTHING = { kind: null, lists: [], length: null };

// readOutline reads a playlist's text, served from url:
//   kind    'master' (an HLS master), 'playlist' (an HLS media playlist), 'dash', or null: none of these
//   lists   the playlists a master lists, as whole addresses, each once
//   length  its video's length in seconds, or null when it doesn't say
export function readOutline(text, url) {
  const body = String(text ?? '').replace(/^\uFEFF/, '').trimStart();
  if (body.startsWith('#EXTM3U')) return readHLS(body.split(/\r?\n/).map(line => line.trim()), url);
  const root = body.match(/<(?:\w+:)?MPD\b[^>]*>/);
  if (root) return { kind: 'dash', lists: [], length: readDuration(getAttribute(root[0], 'mediaPresentationDuration')) };
  return { ...NOTHING };
}

function readHLS(lines, url) {
  if (!lines.some(line => /^#EXT-X-(STREAM-INF|I-FRAME-STREAM-INF|MEDIA):/.test(line))) {
    return { kind: 'playlist', lists: [], length: sumPieces(lines) };
  }
  const lists = new Set();
  const add = (address) => {
    try {
      lists.add(new URL(address, url).href);
    } catch {
      // not an address: nothing the player could have loaded
    }
  };
  lines.forEach((line, i) => {
    if (line.startsWith('#EXT-X-STREAM-INF:')) {
      // Its address is the next line that is neither empty nor a tag or comment.
      const address = lines.slice(i + 1).find(next => next && !next.startsWith('#'));
      if (address) add(address);
    } else if (/^#EXT-X-(MEDIA|I-FRAME-STREAM-INF):/.test(line)) {
      const address = line.match(/[:,]URI="([^"]*)"/)?.[1];
      if (address) add(address);
    }
  });
  return { kind: 'master', lists: [...lists], length: null };
}

// sumPieces is a playlist's length. One without #EXT-X-ENDLIST may still grow (a live stream), or we have only its
// first part: a sum would be wrong, so there is none.
function sumPieces(lines) {
  if (!lines.includes('#EXT-X-ENDLIST')) return null;
  const pieces = lines.filter(line => line.startsWith('#EXTINF:')).map(line => Number.parseFloat(line.slice('#EXTINF:'.length)));
  const sum = pieces.reduce((a, b) => a + b, 0);
  return sum > 0 ? sum : null; // NaN too
}

function getAttribute(tag, name) {
  const match = tag.match(new RegExp(`\\s${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)')`));
  return match?.[1] ?? match?.[2] ?? '';
}

// readDuration turns an XML duration (PT1H2M3.5S) into seconds. Years and months have no fixed length, so only zero of
// them is understood.
function readDuration(text) {
  const match = text.trim().match(/^P(?:0+Y)?(?:0+M)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$/);
  if (!match) return null;
  const [days, hours, minutes, seconds] = match.slice(1).map(part => Number(part ?? 0));
  return days * 86400 + hours * 3600 + minutes * 60 + seconds || null;
}
