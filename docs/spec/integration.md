# Spec: HubDownload as the Pagination Controller's receiver

> Status: **approved by the user** · 2026-11-21 (from `app` at
> v2.0.0, with the controller branch merged in)
> The wire contract: [`docs/design/controller_protocol.md`](../design/controller_protocol.md) (`hubdl-pages` v1,
> approved, **unchanged by this spec**). The controller: [`controller.md`](controller.md). HubDownload:
> [`v1.md`](v1.md) and [`v2.md`](v2.md), which still hold unless this spec says otherwise. The new contract continues
> v2's numbering (15).

## Decided in the interview (2026-11-21)

| # | Question | The user's answer |
|---|---|---|
| 1 | What HubDownload does on `go` | **Auto batch:** what the sniffer caught on that tab plus a Scan of every frame; files and playlists only; one batch with the default settings; no review step |
| 2 | When a page is `done` | **Once queued:** as soon as the engine accepts the batch. Downloads go on in the background |
| 3 | Busy handling | **Take every page it is given.** Never `busy`; `not_ready` only when it can't work at all |
| 4 | Allowed controllers | **A section on the Settings page; the user pastes the ID.** The controller gets no fixed key |
| 4a | *(Changed 2026-12-12, the user's decision)* | Both main extensions now have a fixed `key` in their manifest, so their IDs no longer depend on the folder: HubDownload Media Sniffer `ijfonjjlkcfegdmelbfncgbhnoicokkl`, Pagination Controller `aiebajklkpbfjgiikjmblcdoegkbdgdp`. The user still pastes the controller's ID into *Allowed controllers* |
| 5 | Merge | The controller branch is merged into the working branch; **no branch is deleted** |
| 6 | Version | `hubdl` and the app become **2.1.0-dev** |

## Assumptions

Correct any of these before planning starts:

1. **No new permissions.** The receiver needs `storage` (jobs), `scripting` + `<all_urls>` (the Scan) and the relay
   (`nativeMessaging`), which HubDownload already has. No `alarms`: a stopped worker is started again by the
   controller's next message (C1 spike, check 3), and the relay port keeps it running while it works.
2. **The extension's own version goes 1.4.0 → 1.5.0** (it has its own numbers, as in v2). The receiver says
   `{name: 'HubDownload Media Sniffer', version: <manifest version>}`.
3. **No engine change.** The receiver uses `POST /batches` and `GET /batches`, which the relay already passes.
4. **A file is sent once per run.** A URL already queued from an earlier page of the same run is left out (the
   listing's logo video, a banner). Other runs, and the user's own Download, are not affected.
5. **A short wait before collecting** lets a page's player start its requests: **2 s** by default, a setting
   (0–60 s). The manual checks set it to 30 s to catch a page mid-work.
6. **Log mode is untouched.** While it is on, what the Scan finds is logged as with the popup's Scan.

## Objective

Bulk runs over listing pages, unattended: the controller opens each page, HubDownload queues the page's media, the
controller moves on. HubDownload still never crawls: it only reads the tab the controller opened and loaded.

| # | As a | I want to | so that |
|---|---|---|---|
| P1 | user | start a controller run over pages 1–100 and walk away | every page's media ends up in HubDownload's queue, under its limits |
| P2 | user | allow only my own controller | no other extension can make HubDownload download |
| P3 | user | see what the controller asked and what HubDownload answered | I can tell why a page was skipped |

## Contract 15: the pages receiver (`extension`)

### 15.1 Listening

- `chrome.runtime.onMessageExternal` in the service worker. A message without `proto: 'hubdl-pages'` gets **no
  answer** (the listener returns nothing). Everything else is answered **exactly once**, always with
  `{ok: true, …}` or `{ok: false, error: {code, message}}`, within 5 s; the listener returns `true`.
- Order of checks: sender (`not_allowed` unless `sender.id` is in **allowed controllers**; the message names the
  sender's ID: *"cdef… isn't an allowed controller: add it in HubDownload's Settings"*), then `validate()` from
  `lib/protocol.js` (a byte-identical copy of `src/extensions/pagination_controller/lib/protocol.js`, checked by a test), then the type.
- An empty allowed list means the feature is off: every message, `hello` included, gets `not_allowed`. The
  controller then runs as a plain opener and its log says why.

### 15.2 The messages

| In | HubDownload's answer |
|---|---|
| `hello` | `{ok, v: 1, receiver: {name, version}}`; no common version → `unsupported_version` |
| `go` | relay not connected (hubdl isn't installed, or the relay keeps failing) → `not_ready` *"HubDownload's relay isn't connected: …"*, or, when Chrome has no relay registered, *"HubDownload isn't connected to Chrome yet: open the HubDownload app once"*. A `runId/pageId` it already has → `{ok: true}` again, no second job. Otherwise store the job, reply `{ok: true}`, then start the work (15.3) |
| `status` | `working`; `done` + `outcome`, `message` (kept 10 minutes after `done`); or `unknown` |
| `cancel` | forget the job, `{ok: true}`, also for a page it never saw. Work in flight stops before its next step; a batch already created is left alone (its page was already `done`) |
| `progress`, `done`, anything else | `unknown_type` (those go the other way) |

The engine not running is **not** `not_ready`: the relay starts the app (v2 *Decided* 7) on the first call, and the
work waits for it (15.3).

### 15.3 The work for one page

1. `progress` *"looking for media"*, then wait the **settle time** (default 2 s).
2. **Collect:** run the Scan on every frame of the tab (as the popup's Scan does), then take the tab's items (what
   the sniffer caught since the page started loading, plus the Scan's). Keep `media` and `playlist` items; skip
   streams (`blob:`) and segments, as detection already does. Leave out URLs already queued in this run.
   The tab is gone (closed under us) → `done` `failed` *"the page's tab was closed"*.
3. **Send:** one `POST /batches`: each item as the popup's Download makes it (Referer, User-Agent, Authorization
   when captured → `includesCredentials`), the engine's default settings, and the name
   `<site> page <index>/<total> · <runId> <pageId>`. When the engine was down, the relay starts it; a first
   `engine_unavailable` is tried once more (as **Start HubDownload** does).
4. **Report `done`:**

   | Case | outcome | message (≤ 200 characters) |
   |---|---|---|
   | batch created | `ok` | *"3 files queued"* (+ *", 1 already queued in this run"*; + the engine's first warning) |
   | nothing found | `nothing` | *"no media on this page"*, or *"nothing new: 2 already queued in this run"* |
   | the engine refused the list, or couldn't be reached | `failed` | the engine's message, e.g. *"engine: …"* |

   A `done` answered `unknown_page` is dropped (the controller gave up on it). A `done` that can't be delivered stays
   stored, so the next `status` gets it.
5. While a page works, `progress` every **10 s** (the promise is 15 s).

### 15.4 State and restarts

- Jobs live in `chrome.storage.local` key `pagesJobs`: `{"<runId>/<pageId>": {runId, pageId, tabId, controllerId,
  url, site, page, step: 'collecting' | 'sending' | 'done', startedAt, outcome?, message?, endedAt?}}`, written through
  the worker's one storage queue. Per run, the URLs queued so far: `pagesSent` `{runId: [url…]}`, dropped with the
  run's last job (a run's pages are forgotten 10 minutes after its last `done`).
- **A worker stop never loses a page.** When the worker starts, a job left in `collecting` starts again from step 1.
  A job left in `sending` first looks for its batch by name in `GET /batches`: found → `done` from it; not found →
  sends again. So a restart neither drops nor doubles a batch.
- Done jobs older than 10 minutes are removed whenever jobs are written.

### 15.5 Settings page

> **Changed after 2.1.0 (2026-12-11, the user's decision):** this section is on the **desktop app's** Settings page,
> and the settings and activity live in the **engine** (package `pages`: `pages.json`, `pages-activity.json`;
> `GET`/`PUT /pages/settings`, `GET`/`POST`/`DELETE /pages/activity`, which the relay lets the extension call). The
> receiver reads the settings through the relay on every message, so a change counts at once; it keeps the last copy
> read in `pagesSettings` and uses it when the engine can't answer within 2 s, so hello, status and cancel are still
> answered while the engine starts. Settings an extension 1.5.0 saved move to the engine once, while it has never
> saved any (read when Chrome connects to the engine, and on every message). Each activity line goes to the engine without waiting (a line that can't be sent is lost); `pagesLog` is
> removed. *HubDownload's extension ID* comes from the native host manifest, which the desktop app registers itself for the Media Sniffer's fixed ID (`hubdl install` is the fallback; [`chrome_auto_registration.md`](../design/chrome_auto_registration.md)). The Controller's IDs (*Receiver ID*, *Allowed controllers*) are still pasted by hand. The rules below
> are unchanged otherwise.

A new section **Pagination Controller** on the extension's Settings page, saved in `chrome.storage.local`, working
whether or not the engine is connected:

- **This extension's ID:** shown, with **Copy**: what the controller's *Receiver ID* needs.
- **Allowed controllers:** one ID per line (32 letters `a`–`p`); a wrong line is named and nothing is saved. Empty =
  off. **Save** / **Undo changes**, like the download settings.
- **Wait after a page loads:** 0–60 s, default 2.
- **Recent activity:** the last 50 lines, newest first: time, controller (short ID), `in`/`out`, type, page
  (`p5`, `5/12`), and the answer (`ok`, `not_allowed`, `done ok · 3 files queued`). Kept in `pagesLog`, at most 200.
  Never a cookie or token (none are in these messages).

## Project structure (additions)

```
src/extensions/media_sniffer/
  lib/protocol.js     byte-identical copy of src/extensions/pagination_controller/lib/protocol.js
  lib/pages_receiver.js        the receiver: answers, jobs, the work's steps (pure; storage, tabs, relay injected)
  background.js       + onMessageExternal, collect = Scan + tab items, send = POST /batches via the relay
  settings.{html,js}  + the Pagination Controller section
  tests/pages_receiver.test.js, test/protocol-copy.test.js, background.test.js (+ external messages)
tests/demo_site/server.py   /pages/n gets media links: /pagemedia/page-<n>.mp4 on every page, /pagemedia/common.mp4 on
                      every page, none on page 7. Outside /pages/, so the controller's request printout stays as it is
```

## Testing strategy

- **Unit (`pages.test.js`, node):** every row of 15.2 and 15.3 against fakes: allowed / not allowed (ID named),
  validation errors, `hello`, `go` → job stored then work, duplicate `go`, `not_ready`, `status` all three states and
  the 10-minute keep, `cancel` before and during the work, `unknown_page` on `progress`/`done` stops the work, the
  per-run dedupe, the batch name, restart in `collecting` and in `sending` (batch found / not found), no answer for a
  message that isn't ours, the answer always within 5 s with a fake clock.
- **Wiring (`background.test.js`):** the real `background.js` with a fake `chrome`: an external message reaches the
  receiver, the Scan and the tab items are collected, `POST /batches` goes through the relay port, `done` goes to
  `chrome.runtime.sendMessage(controllerId, …)`.
- **Copy check:** `src/extensions/media_sniffer/lib/protocol.js` equals `src/extensions/pagination_controller/lib/protocol.js` byte for byte.
- **Planted bugs:** each test file must fail on at least one planted bug per rule before it counts.
- **Gates:** `node --test "src/extensions/pagination_controller/tests/*.test.js"` (161), `cd extension && node --test` (207 + new),
  `cd engine && go test ./...`.
- **Manual (Chrome, `docs/spec/integration_manual_checks.md`):** the success criteria below, with the demo site.

## Boundaries

- **Always:** answer every message of ours once; check `sender.id`; validate with the shared `protocol.js`; keep jobs
  in storage; follow the protocol doc's receiver checklist.
- **Ask first:** any change to `hubdl-pages` v1 (then both `protocol.js` copies, the fake receiver's and the doc
  together); new permissions; a fixed key for either extension; merging into `app`; tags.
- **Never:** close, navigate or reload the page tab; follow a link on the page (no crawling); send a cookie, token
  or `Authorization` value in a protocol message; act for a sender that isn't allowed.

## Success criteria

1. **End to end:** the controller on the demo `/pages/` (12 pages, tabs at once 1), HubDownload as the receiver:
   every page `done`; pages with media `ok · 2 files queued` (page 1) and `ok · 1 file queued, 1 already queued in
   this run` (later pages), page 7 `nothing`; each tab closes; the app's Downloads window shows 11 batches named by
   page, 12 files.
2. **Tabs at once 3:** the same run never gets `busy`; all 12 `done`.
3. **Not allowed:** with the allowed list empty, the controller's Start says there is no receiver, naming HubDownload's
   refusal and the controller's ID; pasting that ID makes the next run work.
4. **Worker stop:** with the wait at 30 s, stopping HubDownload's worker (`chrome://serviceworker-internals`) during a
   page: the page still ends `done` (the controller's `status` starts the worker, the job resumes), and no batch is
   doubled.
5. **Cancel:** with the wait at 30 s, **Stop** in the controller mid-page: HubDownload logs the `cancel`, sends
   nothing more for that page, creates no batch for it.
6. **Never silent:** with the wait at 60 s and the controller's idle 10 s / status every 2 s / 3 tries: HubDownload's
   `progress` and `working` answers keep the page from timing out at 16 s (as a silent receiver would), and it ends
   `done` after about a minute. *Changed while writing the guide (I5):* the first wording also gave the page a
   1-minute cap, which races the 60-second wait (both end at about the same moment). A timeout's `cancel` is the
   same message as Stop's with another `reason`, so check 5 and `pages.test.js` cover it.
7. **Not ready:** unit-tested only (the relay can't be taken down from Chrome's UI without uninstalling).
8. v2's tests still pass; the popup, Scan, log mode and Download work as before.

## Open questions

None. The user approved the six assumptions with the spec (2026-11-21).
