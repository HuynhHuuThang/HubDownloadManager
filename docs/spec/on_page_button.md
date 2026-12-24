# Spec: the on-page download button (Media Sniffer 1.7.0)

> Status: **approved by the user** · 2026-12-12 · branch `feature/on-page-button`
> HubDownload: [`v1.md`](v1.md) and [`v2.md`](v2.md), which still hold unless this spec says otherwise. The new contract
> continues their numbering (16).

## Objective

A **Download** button on the video and audio players of any web page. One click sends the video that player is showing
to HubDownload, at the highest quality, without opening the popup.

| As a user I want to… | so that… |
|---|---|
| see a button on the player when its video can be downloaded | I know without opening the popup |
| click it once | the video I'm watching downloads, not some other file of the page |
| be asked when HubDownload isn't sure which stream it is | I never get the wrong file without knowing |
| not see buttons on background clips and tiny players | pages stay calm |
| close one button, or switch them all off | it never gets in my way |

## How the player's file is found

This is the hard part, so it comes first. A player shows its address in one of two ways:

| The player's address | What it means | How sure we are |
|---|---|---|
| `https://…/clip.mp4`, or `…/index.m3u8` played by Chrome itself | the address **is** the file | certain |
| `blob:https://…` | JavaScript feeds the player in pieces (MSE); the address says nothing | must be worked out |

For `blob:` players the proof is the **length**: a playlist says how long its video is, and the player knows how long the
video it is showing is. An advert's playlist, or the previous video's on a page that never reloads, has another length.

### Facts checked in a real browser (2026-12-12, headless Edge, throwaway extension)

| Question | Answer |
|---|---|
| Can a request be tied to the page or iframe that made it? | Yes. `webRequest`'s `documentId` equals the `documentId` of messages from that document's content script; requests from its web workers carry it too |
| Can our script re-read a playlist the player loaded? | Yes. `fetch(url, {cache: 'force-cache'})` came from Chrome's cache with **no new request**; a `no-store` one made one request, with the page's own Referer and cookies |
| And from another server (CDN)? | Yes when the player's own request needed CORS permission. A file the page itself couldn't read can't be read by us either |
| Does a strict page CSP stop our button's styles? | No (`adoptedStyleSheets` in a closed shadow root) |
| Are players inside closed shadow roots reachable? | Yes (`chrome.dom.openOrClosedShadowRoot`) |
| Can Chrome's `<video>` play `.m3u8` directly? | Edge says *maybe*, so a playlist can be a player's own address |

## Contracts

### 16. The on-page button (`page-button`)

#### 16.1 Which players get a button

A player gets a button when **all** of these hold:

1. It is a `<video>` or `<audio>` element in the page, in any frame (`srcdoc` iframes included) or inside a shadow root.
2. It is **visible**: it has a box on the page. A hidden `<audio>` behind a site's own play bar has none, so it gets no
   button and stays in the popup's list.
3. It is **not decoration**. A video is decoration when its box is smaller than **200 × 112 px, lying or standing**
   (longer side < 200 px or shorter side < 112 px: a portrait video in an ordinary player is narrow), or when it loops, is muted and has no native controls. Audio is exempt from the size rule.
4. It has **something to download**:
   - its address is `http(s)` — or, when `currentSrc` and `src` are empty (e.g. `preload="none"`), it has one or more
     `http(s)` child `<source>` elements (if inspecting `<source>` finds nothing, it falls back to waiting for
     `currentSrc` once the user clicks play) — and the element reports no load error, or
   - its address is `blob:`, its length is **finite** (unknown/`NaN` waits until metadata loads; endless/`Infinity` is
     live), and this document has loaded at least one HLS or DASH playlist.

Otherwise: no button, no mark. Rules are checked again when the player changes (new address, loaded metadata, size,
sound turned on, controls added), so a muted looping short gets its button when you turn its sound on, and a `blob:`
player whose duration was `NaN` gets its button as soon as metadata loads.

Never a button: on a camera or call (`srcObject`), on a live stream (endless length on a `blob:` player), in the tabs
HubDownload opens itself to resolve links (contract 8), in fullscreen. There are no per-site exclusions (including
YouTube): any site whose player matches these rules gets a button.

#### 16.2 When it shows

- **Intro:** for **5 s** the first time the player is on screen with its button. If the player starts off-screen (below
  the fold), the 5 s intro runs when the user first scrolls it into view.
- **Hover:** while the mouse is over the player's box; it fades after **3 s** without movement, unless the mouse is on
  the button, its list, or its error popover. The player's box counts, not the element under the mouse: sites lay their
  own controls on top.
- **Busy, the list, or an error:** stays until it is over or closed.
- **✕** hides it for that player until the page reloads, also when the player goes on to another video.
- **Place:** the player's top right corner, 8 px in. For a player less than 64 px high (an audio bar), just above its
  right end. It follows the player when the page scrolls or the player resizes.
- **Appearance:** follows the system light/dark colour scheme (`prefers-color-scheme`), matching the popup.

#### 16.3 What a click does

Only a real click counts (`event.isTrusted`): a page can't press the button by script.

| The player's address | What happens |
|---|---|
| `http(s)` (or a single `<source>` child) | that address is downloaded. When the sniffer caught it, its captured headers are used; when not (a redirect, `preload="none"`), it is sent with the frame's address as Referer (falling back to `sender.origin` or `sender.tab.url` for `about:srcdoc` frames), as Scan page does |
| multiple `http(s)` `<source>` children (`currentSrc`/`src` empty) | **the list** opens under the button with those `<source>` files so the user picks one |
| `blob:` | the document's streams are compared with the player, below |

**Streams of a document.** The playlists captured from that document (the newest 20) are read again by the content
script, in the page, at the moment of the click and never before. Each answer is read up to 2 MB, for at most 3 s.

- An HLS master and the playlists it lists are **one** stream, and the master is what gets downloaded (the engine picks
  the highest quality, contract 9). Its length is the length of a listed playlist the player already loaded. A playlist
  the page never loaded is never fetched.
- An HLS playlist without a master is a stream of its own; its length is the sum of its `#EXTINF`. One without
  `#EXT-X-ENDLIST` (still growing, or cut off at 2 MB) has no length: a sum would be wrong. *(Settled in B3.)*
- A DASH manifest is one stream; its length is `mediaPresentationDuration`.

A stream **fits** when its length and the player's differ by at most 2 s or 1 %, whichever is larger.

| Found | Then |
|---|---|
| exactly one stream fits | it downloads |
| the document has one stream and one `blob:` player, and the stream's length is missing (the playlist couldn't be read or has no duration) | it downloads: there is nothing to confuse it with |
| anything else: none fits, several fit, stream lengths missing | **the list** |

One case that fits still asks: a lone HLS playlist next to a master of unknown length (its links redirect, or it couldn't
be read). It may be one quality of that master, or its sound alone: the right length, but the wrong file. *(Settled in B4.)*

**The list** opens under the button: up to 8 streams (or `<source>` files), the fitting ones first, then the newest. Each line has its name,
`HLS` or `DASH` (when a stream), its length (when known), and *same length as this player* when it fits. A click on a line downloads it. Under it: *Not here?
The HubDownload popup lists everything found on this tab.* Esc, ✕ or a click elsewhere closes it. While it is open the
button says *Which one?*, and its ✕ closes the list only. Two with the same name are shown with their folder
(`film/master.m3u8`, `twin/master.m3u8`). *(Settled in B11.)*

**Whole files next to a `blob:` player are not offered** (an `.mp4` the page fetched by itself): nothing ties them to the
player, and on many sites they are pieces, or the picture without the sound. They stay in the popup.

#### 16.4 What the button says

| State | Text | Then |
|---|---|---|
| Ready | `Download` | |
| Working | `Checking…`, `Adding…`; `Starting HubDownload…` when the app isn't running | |
| Done | `Added` | stays, and can't be clicked again, until the player shows another video |
| Refused | compact `Retry` button + clickable error icon (`⚠`) | clicking `Retry` tries again; clicking `⚠` opens an anchored error popover right under the button with the full refusal reason (as the popup words it, selectable text, plus a `Copy` button; closes on Esc, ✕ or a click elsewhere) |

- A click sends a one-item batch, exactly as the popup's Download does (`oneItemBatch`, `POST /batches`). When the engine
  isn't running the relay starts the app, with one more try (`submitBatch`).
- **DRM and live:** the engine is the only judge, and it decides after the batch is accepted. So the worker follows the
  batch's `job` events for **15 s**: a job that fails in that time turns `Added` into the Refused state (`Retry` + error
  icon) with the engine's reason in the error popover (*DRM-protected stream: not downloadable*, *stream jobs need
  ffmpeg…*). A later failure shows in the app, as always. Events that arrive before the engine's answer to `POST /batches`
  count too.
- A warning from the engine (a link that expires soon) is the button's tooltip.

#### 16.5 The off switch

- The popup gets one line right below the `Log mode` / `Scan page` bar, **Show download button on players**, on by
  default. Stored as `onPageButton` in `chrome.storage.local`; missing means on.
- It takes effect at once in every open tab, both ways. While off, the content script watches nothing and draws nothing.
- Nothing else in the popup changes.
- Pages that were already open when the extension was installed or updated get the button after a reload.

#### 16.6 Messages and trust

The decisions are made in the service worker, from what it captured; the content script reports facts and draws.

| Message | From → to | Carries |
|---|---|---|
| `button-players` | content → worker | each player: address, `<source>` URLs (when `currentSrc`/`src` empty), length, box size, `loop`, `muted`, `controls`, load error. Answer: which get a button |
| `button-media` | worker → content | this document loaded another playlist: ask again |
| `button-click` | content → worker | one player. Answer: added, refused with a reason, `read` with the playlists to read, or the list |
| `button-read` | content → worker | the playlists' text. Answer: added, refused, or the list |
| `button-pick` | content → worker | the chosen line. Answer: added or refused |
| `button-status` | worker → content | in-flight state update while submitting (e.g. `starting` while the relay starts HubDownload), with the click's number |
| `button-failed` | worker → content | the job's failure, within the 15 s, with the click's number: one about an older click is ignored |
| `button-event` | content → worker | something for the history (16.8): `shown`, `mouse`, `closed`, `gone`, `error` |
| `problem-report` | popup → worker | the tab's id. Answer: the report's text |

- The worker answers them only from its own content script (`sender.id`, a `sender.tab` and a `sender.documentId`). Every
  other message stays limited to the extension's own pages, as today.
- `read` works only with playlists **the worker captured from that document**. `button-pick` works only with playlists
  captured from that document or `http(s)` `<source>` URLs reported for that player. A player's own address must be
  `http(s)`.
- The frame's address comes from `sender`, never from the message (falling back to `sender.origin` or `sender.tab.url`
  when `sender.url` is `about:srcdoc`).
- A web page can't send these messages, read the button, or reach the list: the content script runs in Chrome's
  isolated world, and its drawing is in a closed shadow root.

#### 16.7 Captured items know their document

Each item in `tab:<id>` gains `documents`: the `documentId`s that requested it. The same address from a second document
adds an id instead of being skipped. Nothing sent to the engine or the log changes.

#### 16.8 The history and the problem report

*Added at checkpoint B, after [a button vanished and nothing said why](../issues/button_vanishes_on_portrait_videos.md).*
It answers four questions about a tab, without reading the source or using DevTools:

1. Why does this player have no button?
2. When did its button come or go, and did the mouse reach it?
3. What became of a click?
4. Did the extension see the media, and was HubDownload there?

**The history.** The worker keeps the tab's last **100** events, always on, as `history:<tabId>` in
`chrome.storage.session`: in memory only, gone when the tab or Chrome closes. A reload keeps it, so a fault can be
reported after one. A tab without players has none.

| Event | When | Says |
|---|---|---|
| `player` | a player is first judged, or the answer, its reason or the address changes | button or not, the reason, size, length, address |
| `shown` | the button's first showing by itself (`intro`) and under the mouse (`hover`), again after it was gone | where on the page |
| `mouse` | the mouse first moves in a frame that has a button | so *mouse, but no hover* means it never was over the video |
| `closed`, `gone` | the ✕; a player with a button left the page | |
| `off`, `on` | the popup's switch was turned, on a page with players | |
| `click`, `answer` | a click, and what came of it | the engine's words, the time it took, the batch's id (it finds the download in HubDownload) |
| `starting`, `failed` | HubDownload had to be started; the job failed within the 15 s | the engine's words, the batch's id |
| `streams` | a click on a `blob:` player | the streams compared, each with its kind, its length and whether it fits, and whether one was certain |
| `pick` | a line of the list was chosen | which |
| `popup` | a Download in the popup | the same |
| `page` | the tab opened another page or reloaded | |
| `error` | our own code failed | its message |

**The reasons** come from the one function that decides (`judgePlayer`), so the report can't say something else than what
happened.

**The report.** The popup's last line has **Copy report**. It puts plain text on the clipboard and shows the same text
below, to read before sharing: versions, HubDownload's state, whether the switch is on, the media found on the tab, and the history.

**What it never holds:** cookies, login tokens or other headers, page titles, and of an address only the site and the
last part of its path (the file's name): no folders, and nothing after `?`. Addresses are shortened **before** they are
kept. Two addresses can be told apart by a short code (`#1a2b3c4d`) made from the whole address. The report is never sent
anywhere: only the user copies it.

## Permissions

The manifest's `permissions` and `host_permissions` **do not change**. The manifest gains a `content_scripts` entry: one
script on every `http(s)` page and frame (`"all_frames": true`, `"match_origin_as_fallback": true` so `about:srcdoc`
iframes are covered). This is new for HubDownload (today it runs code in a page only when you press Scan page, or in
tabs it opened) and was explicitly approved by the user on 2026-12-12. Chrome shows no new warning: the extension
already has access to all sites.

## Tech stack

Plain JavaScript, Manifest V3, as the rest of the extension. **No new dependency**, and no engine change.

## Commands

```powershell
# Tests (all extensions and the window's pages)
node --test "src/extensions/media_sniffer/tests/*.test.js" "src/extensions/pagination_controller/tests/*.test.js" "src/desktop/cmd/hubdownload/frontend/tests/*.test.js"
# The engine's checks, which also compare the window's copies of the extension's lib/
cd src\desktop; go build ./... ; go vet ./... ; gofmt -l . ; go test ./... -count=1; cd ..\..
# The demo site, then open http://127.0.0.1:8765/players/
python tests/demo_site/server.py
```

## Project structure

```text
src/extensions/media_sniffer/
  content/page_button.js      new: finds players, reports facts, draws the button and the list
  lib/player_match.js         new, pure: who gets a button (16.1), which stream fits (16.3)
  lib/playlist_outline.js     new, pure: a playlist's kind, the playlists it lists, its length
  lib/button_requests.js      new: answers the button's messages; chrome.* comes in from background.js
  lib/batch_watch.js          new, pure: a failure within 15 s after Added (16.4)
  lib/history.js              new, pure: a tab's events, and addresses made short (16.8)
  lib/problem_report.js       new, pure: the report's text (16.8)
  lib/detect.js               changed: items carry `documents`
  background.js               changed: wiring only
  pages/popup.html, popup.js  changed: the switch, Copy report
  manifest.json               changed: content_scripts, version 1.7.0
  tests/                      one test file per new module; background, detect and manifest tests extended
tests/demo_site/              the /players/ pages (Success 1); streams of other lengths in make_streams.py
docs/manual/on_page_button.md the manual check, step by step
```

- `content/` is a new folder kind, so `docs/conventions.md` §1 gets a line for it. A content script can't be an ES
  module: the rules live in `lib/` and run in the worker, where `node --test` reaches them.
- The desktop window keeps a copy of `detect.js` in its `frontend/lib/`: `-sync-lib` updates it, `TestSharedLib` checks it.

## Code style

As [`docs/conventions.md`](../conventions.md): snake_case files, verb-first names, comments that say why.

```js
// findFittingStreams returns the streams as long as the player's video. Lengths are in seconds; a stream whose
// playlist couldn't be read has none, and never fits.
export function findFittingStreams(streams, playerLength) {
  const allowed = Math.max(MIN_LENGTH_GAP_S, playerLength * LENGTH_GAP_SHARE);
  return streams.filter(s => s.length !== null && Math.abs(s.length - playerLength) <= allowed);
}
```

## Testing strategy

| Level | What | Where |
|---|---|---|
| Unit | who gets a button: size (longer side < 200 or shorter side < 112), loop + muted, sound turned on, audio, load error, `<source>` children (`preload="none"`), `blob:` with and without a playlist, `NaN` vs finite vs endless length | `player_match.test.js` |
| Unit | the choice: one fits, none, several, stream lengths missing, multiple `<source>` children, the previous video's playlist, an advert's, two players in one document | `player_match.test.js` |
| Unit | outlines: master and media playlists, relative addresses, separate audio, DASH lengths (`PT1H2M3.5S`), broken and cut-off text | `playlist_outline.test.js` |
| Wiring | every message; wrong senders refused; only captured playlists are read or picked; a failure before and after the engine's answer; the app not running | `button_requests.test.js`, `background.test.js` |
| Real browser | the demo pages in headless Edge with the extension loaded: which players get a button, the click, what reaches the engine | during the build, as for the controller redesign |
| Manual | the user, in Chrome: the demo pages, then their own site | `docs/manual/on_page_button.md` |

## Boundaries

- **Always:** decide in the worker, from captured data; ask when the match is uncertain; leave the page's own elements
  untouched (the button lives in one element of its own); write page text with `textContent`.
- **Ask first:** any change to `permissions`, the engine or its API; a dependency; a per-site rule of any kind.
- **Never:** download without a real click; guess between streams; fetch a playlist the page didn't load, or anything
  before the click; press, start or stop the page's player; get around DRM; store what a playlist said.

## Success criteria

1. **The demo's `/players/` pages**, each case with the result it must have:

   | # | Case | Expected |
   |---|---|---|
   | a | one `<video src>` file | button; one click; the file is byte-identical |
   | b | HLS through MSE: a master, its qualities, separate audio | button; one click, no list; the **master** is what is sent; one `.mp4` at the highest quality |
   | c | two `blob:` players with videos of different lengths | each button downloads its own |
   | d | an advert's playlist (8 s), then the real one (60 s), in one player | one click downloads the 60 s video |
   | e | the page swaps to a second video without reloading | the button downloads the second |
   | f | two streams of the same length | the list, both marked as fitting; nothing downloads until one is picked |
   | g | a player inside an iframe from another origin | button inside the iframe; works as b |
   | h | a muted looping background clip, and a 160 × 90 video | no button; both stay in the popup |
   | i | a `blob:` player with no playlist | no button |
   | j | `<audio controls>` | button above the bar; works |
   | k | DRM and live (`/streams/drm/`, `/streams/live/`) | no button when the player's length is endless; otherwise the click ends in `Retry` + clickable error icon with the engine's reason in the error popover |
   | l | a portrait video whose box narrows to 178 × 315 once its size is known | button, and it stays |

2. **Visibility:** the intro lasts 5 s when a player first enters the viewport; after it the button shows only on hover; ✕ holds until a reload.
3. **App not running:** after the tray's Exit, one click shows `Starting HubDownload…`, starts HubDownload, and adds the download.
4. **Off:** the switch removes every button in open tabs at once; turning it on brings them back without a reload.
5. **No silent mistakes:** in no case above is a file downloaded that the player isn't showing.
6. **Quiet:** loading any demo page makes no request that wasn't there before; only a click reads playlists.
7. **The user's own site (`.mp4`, `.ts`, `.m3u8`, cross-origin iframes):** the button appears on its players, and one click downloads the video on screen.
8. **No riddles:** for a player without a button, *Copy report* names the reason; after a click, it has the engine's answer.
9. Every earlier test still passes, and the popup, Scan page, log mode and the Pagination Controller work as before.

## Known limits

- A site with its own audio bar and a hidden `<audio>`, and a `blob:` player fed without a playlist, get no button.
- A stream that a site's **service worker** fetches isn't seen by the sniffer today, so it gets no button either.
- Returning with Back can bring a page from Chrome's memory without loading its playlists again: reload to get the button.
- No button in fullscreen: leave fullscreen first. A frame that its page shows in fullscreen doesn't know it, so there the
  button can still show.
- A player inside a web component that is built long after the page, without a press or any change around it, is found only
  after the next press on the page.

## Decided (2026-12-12)

1. **Whole files next to a `blob:` player (16.3):** kept strict — plain files alone do not give a `blob:` player a button; they stay in the popup.
2. **The user's own site (criterion 7):** uses `.mp4`, `.ts`, `.m3u8`, and cross-origin iframes — covered directly by demo cases `a`, `b`, and `g`.
3. **`blob:` player with unknown (`NaN`) duration (16.1, 16.3):** wait until the player reports a finite duration before showing a button (no unloaded-`blob:` branch); items whose player never reports a duration remain downloadable from the popup.
4. **Decoration size threshold (16.1):** skip a video when its longer side is under 200 px or its shorter side under 112 px. Changed at checkpoint B, with the user's go-ahead: it was `width < 200 || height < 112`, which hid the button on portrait videos ([`docs/issues/button_vanishes_on_portrait_videos.md`](../issues/button_vanishes_on_portrait_videos.md)).
5. **`<video preload="none">` with `<source>` children (16.1, 16.3):** inspect child `<source>` elements when `currentSrc` and `src` are empty (one `<source>` downloads directly; multiple open the picker list); if inspection finds nothing, fall back to `currentSrc` once the user plays the video.
6. **YouTube / per-site rules (16.1):** no domain blocklists or per-site rules; any player that matches the general rules gets a button.
7. **Error UX, theme & popup switch (16.2, 16.4, 16.5):** keep the refused button compact (`Retry` + clickable `⚠` icon that opens an anchored error popover with selectable full error text and a `Copy` button); follow system light/dark `prefers-color-scheme`; place the popup switch directly under the `Log mode` / `Scan page` bar.
8. **Intro timer below the fold (16.2):** run the 5 s intro when the player first enters the viewport.
9. **Manifest `content_scripts`:** approved, including `"match_origin_as_fallback": true` for `about:srcdoc` iframes.
