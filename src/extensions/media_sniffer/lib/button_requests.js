// SPDX-License-Identifier: GPL-3.0-or-later
//
// The service worker's side of the on-page button (spec contract 16). The content script (content/page_button.js)
// reports the players it sees and passes on clicks; here it is decided who gets a button and what is downloaded, from
// what the worker captured. Every message carries the facts it needs, so nothing is lost when Chrome stops the worker
// between two of them. chrome.* comes in from background.js.

import { chooseStream, groupStreams, LIST_MAX, isBlobAddress, isWebAddress, judgePlayer, webSources } from './player_match.js';
import { readOutline } from './playlist_outline.js';
import { addResult, oneItemBatch } from './download.js';
import { describeAddress, shortenAddress, shortenText } from './history.js';
import { fileNameOf } from './log.js';

const withoutHash = (address) => address.split('#')[0];

// After a click on a blob: player, at most this many of its document's playlists are read again: the newest (16.3).
const PLAYLISTS_MAX = 20;

const refused = (message) => ({ state: 'refused', message });
const NOT_ALLOWED = "This player's media can't be downloaded any more: reload the page and try again.";

// nameFiles gives each address the name to show in the list: the file's, with its folder when two have the same.
function nameFiles(urls) {
  const names = urls.map(fileNameOf);
  return names.map((name, i) => {
    if (names.filter(other => other === name).length === 1) return name;
    const folder = new URL(urls[i]).pathname.split('/').at(-2);
    return folder ? `${fileNameOf(`https://x/${folder}`)}/${name}` : name;
  });
}

// askWhich is the answer that opens the list under the button (16.3).
function askWhich(entries) {
  const names = nameFiles(entries.map(e => e.url));
  return { state: 'list', list: entries.map(({ url, tag = '', length = null, fits = false }, i) => ({ url, name: names[i], tag, length, fits })) };
}

const playerAddress = (player) => player?.address || player?.sources?.[0] || '';

const toNumber = (value) => (Number.isFinite(value) ? Math.round(value) : null);

// What the content script may add to the history by itself (16.8), each with the facts kept of it.
const PAGE_EVENTS = {
  shown: ({ cause, left, top, windowWidth, windowHeight }) => ({
    cause: String(cause).slice(0, 20), left: toNumber(left), top: toNumber(top), windowWidth: toNumber(windowWidth), windowHeight: toNumber(windowHeight),
  }),
  mouse: () => ({}),
  closed: () => ({}),
  on: () => ({}),
  off: () => ({}),
  gone: () => ({}),
  error: ({ message }) => ({ message: shortenText(message) }),
};

export class ButtonRequests {
  // itemsOf(tabId) is the tab's captured items, tabOf(tabId) its chrome.tabs.Tab or null, submit(body) is
  // POST /batches, isResolveTab(tabId) is true for a tab HubDownload opened itself (contract 8), record(tabId, events)
  // adds to the tab's history (16.8). submit calls its second argument when HubDownload has to be started first. watch is
  // a BatchWatch, and tell(sender, message) sends the content script of that document a message.
  constructor({ itemsOf, tabOf, submit, isResolveTab, watch, tell = () => {}, record = () => {}, now = Date.now }) {
    Object.assign(this, { itemsOf, tabOf, submit, isResolveTab, watch, tell, record, now });
  }

  // handle answers one message. sender is Chrome's: background.js has checked it is our own content script.
  async handle(message, sender) {
    switch (message.type) {
      case 'button-players':
        return { buttons: await this.reportPlayers(message.players ?? [], sender) };
      case 'button-click':
        return this.click(message, sender);
      case 'button-read':
        return this.compare(message, sender);
      case 'button-pick':
        return this.pick(message, sender);
      case 'button-event':
        return this.noteEvent(message, sender);
      default:
        return undefined;
    }
  }

  // note adds events of the sender's frame to the tab's history. Nothing waits for it.
  note(sender, events) {
    const base = { at: this.now(), frame: sender.documentId, site: shortenAddress(sender.url) };
    this.record(sender.tab.id, events.map(event => ({ ...base, ...event })));
  }

  noteEvent(message, sender) {
    const read = Object.hasOwn(PAGE_EVENTS, message.event) ? PAGE_EVENTS[message.event] : null;
    if (read && !this.isResolveTab(sender.tab.id)) this.note(sender, [{ event: message.event, player: toNumber(message.player), ...read(message) }]);
    return {};
  }

  async reportPlayers(players, sender) {
    if (this.isResolveTab(sender.tab.id)) return players.map(() => false);
    const judged = await this.judgePlayers(players, sender);
    this.note(sender, players.map((player, i) => ({
      event: 'player', player: toNumber(player.id), tag: player.tag === 'audio' ? 'audio' : 'video', ...judged[i],
      width: toNumber(player.width), height: toNumber(player.height), length: player.length === 'endless' ? 'endless' : toNumber(player.length),
      ...describeAddress(playerAddress(player)),
    })));
    return judged.map(({ button }) => button);
  }

  async judgePlayers(players, sender) {
    const hasPlaylist = (await this.playlistsOf(sender)).length > 0;
    return players.map(player => judgePlayer(player, hasPlaylist));
  }

  // playlistsOf are the playlists the sender's own document loaded, oldest first.
  async playlistsOf(sender) {
    const items = await this.itemsOf(sender.tab.id);
    return items.filter(i => i.kind === 'playlist' && i.documents?.includes(sender.documentId));
  }

  async newestPlaylists(sender) {
    return (await this.playlistsOf(sender)).slice(-PLAYLISTS_MAX);
  }

  // click downloads a player's own file. For a blob: player it answers {state: 'read', urls}: the page reads those
  // playlists again, and sends their text in button-read.
  async click(message, sender) {
    const { player } = message;
    this.note(sender, [{ event: 'click', player: toNumber(player?.id), ...describeAddress(playerAddress(player)) }]);
    if (!(await this.isAllowed(player, sender))) return this.finish(player, sender, () => refused(NOT_ALLOWED));
    if (isBlobAddress(player.address)) return { state: 'read', urls: (await this.newestPlaylists(sender)).map(i => i.url) };
    const sources = [...new Set(webSources(player))];
    if (sources.length > 1) return this.finish(player, sender, () => askWhich(sources.slice(0, LIST_MAX).map(url => ({ url }))));
    return this.finish(player, sender, async () => this.add(await this.fileItem(player.address || sources[0], sender), sender, message));
  }

  // pick downloads the line chosen in the list: a playlist captured from this document, or one of the player's own files.
  async pick(message, sender) {
    const { player, url } = message;
    this.note(sender, [{ event: 'pick', player: toNumber(player?.id), ...describeAddress(url) }]);
    return this.finish(player, sender, async () => {
      if (!(await this.isAllowed(player, sender))) return refused(NOT_ALLOWED);
      if (isBlobAddress(player.address)) {
        const playlist = (await this.playlistsOf(sender)).find(i => i.url === url);
        return playlist ? this.add(playlist, sender, message) : refused(NOT_ALLOWED);
      }
      return webSources(player).includes(url) ? this.add(await this.fileItem(url, sender), sender, message) : refused(NOT_ALLOWED);
    });
  }

  // compare downloads the stream a blob: player is showing, from its document's playlists and the text the page read.
  // Only playlists captured from that document count, whatever the message says.
  async compare(message, sender) {
    const { player, blobPlayers, texts } = message;
    return this.finish(player, sender, async () => {
      if (!isBlobAddress(player?.address) || !(await this.isAllowed(player, sender))) return refused(NOT_ALLOWED);
      const playlists = await this.newestPlaylists(sender);
      const outlines = new Map((Array.isArray(texts) ? texts : [])
        .filter(({ url, text }) => typeof text === 'string' && playlists.some(i => i.url === url))
        .map(({ url, text }) => [url, readOutline(text, url)]));
      const streams = groupStreams(playlists, outlines);
      const choice = chooseStream(player, streams, blobPlayers);
      this.note(sender, [{
        event: 'streams', player: toNumber(player.id), length: player.length, found: streams.length, blobPlayers: toNumber(blobPlayers), sure: Boolean(choice.stream),
        streams: (choice.list ?? [choice.stream]).map(s => ({ kind: s.kind, length: s.length, fits: s.fits ?? true, ...describeAddress(s.url) })),
      }]);
      if (!choice.stream) return askWhich(choice.list);
      return this.add(playlists.find(i => i.url === choice.stream.url), sender, message);
    });
  }

  async isAllowed(player, sender) {
    return !this.isResolveTab(sender.tab.id) && (await this.judgePlayers([player], sender))[0].button;
  }

  // finish does the work of a click, and adds what came of it to the history. The batch's id stays there.
  async finish(player, sender, work) {
    const start = this.now();
    const { batch, ...answer } = await work();
    this.note(sender, [{ event: 'answer', player: toNumber(player?.id), state: answer.state, message: answer.list ? `${answer.list.length} to pick from` : shortenText(answer.message), batch, ms: this.now() - start }]);
    return answer;
  }

  // fileItem is the captured item of a player's own address, or one made as Scan page would (a redirect changes the
  // address the sniffer sees; preload="none" loads nothing), with the frame's address as Referer.
  async fileItem(address, sender) {
    const url = withoutHash(address);
    const items = await this.itemsOf(sender.tab.id);
    const captured = items.find(i => withoutHash(i.url) === url);
    if (captured) return captured;
    const referer = await this.frameAddress(sender);
    return {
      url, kind: 'media', contentType: '', size: null, capturedAt: new Date().toISOString(),
      requestHeaders: referer ? [{ name: 'Referer', value: referer }] : [],
    };
  }

  // frameAddress is the address of the page or frame the player is in. An about:srcdoc frame has none of its own, so
  // it is its origin's, or the tab's. Always from Chrome's sender, never from the message.
  async frameAddress(sender) {
    if (isWebAddress(sender.url)) return withoutHash(sender.url);
    if (isWebAddress(sender.origin)) return `${sender.origin}/`;
    const tab = await this.tabOf(sender.tab.id);
    return isWebAddress(tab?.url) ? withoutHash(tab.url) : '';
  }

  // add sends one item to HubDownload, exactly as the popup's Download does. message is the click's: its number goes
  // back with what the page is told later, so a button knows whether that is about its last click (16.4).
  async add(item, sender, { player, click }) {
    const report = (event, facts) => this.note(sender, [{ event, player: toNumber(player.id), ...facts }]);
    const onStarting = () => {
      report('starting');
      this.tell(sender, { type: 'button-status', click: toNumber(click), state: 'starting' });
    };
    const send = async () => {
      const { ok, message, batchId } = addResult(await this.submit(oneItemBatch(item, await this.tabOf(sender.tab.id)), onStarting));
      return { state: ok ? 'added' : 'refused', message, batch: batchId };
    };
    let batch;
    const onFailure = (reason) => {
      report('failed', { message: shortenText(reason), batch });
      this.tell(sender, { type: 'button-failed', click: toNumber(click), message: reason });
    };
    try {
      const { failure, ...result } = await this.watch.follow(send, onFailure);
      batch = result.batch;
      return failure ? { ...result, ...refused(failure) } : result;
    } catch (err) {
      return refused(err.message);
    }
  }
}
