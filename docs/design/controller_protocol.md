# Design: the controller protocol (pagination controller ⇄ HubDownload)

> Status: **approved by the user** · 2026-11-10 · version **1** · protocol name `hubdl-pages`
> Spec: [`docs/spec/controller.md`](../spec/controller.md)
>
> This is the contract between the two extensions: the plug shape both sides are built to. The controller is
> built against it first, with a stand-in receiver (`src/extensions/test_doubles/fake_receiver/`). HubDownload implements the
> **receiver** side later, by following the checklist at the end, and nothing on the controller has to change.

## The pieces

```
 pagination controller (extension A)                         HubDownload (extension B)
 ┌───────────────────────────────┐   chrome.runtime          ┌──────────────────────────────┐
 │ owns the queue and the tabs   │   .sendMessage(B, msg) ──►│ onMessageExternal            │
 │ decides WHEN                  │◄── sendResponse(reply) ── │ decides WHAT, and when DONE  │
 │ onMessageExternal             │◄── .sendMessage(A, msg) ──│                              │
 └───────────────────────────────┘                           └──────────────────────────────┘
```

- **Transport:** one-off extension messages, both directions: `chrome.runtime.sendMessage(otherId, message)`,
  received in `chrome.runtime.onMessageExternal`, answered through `sendResponse`. Each side messages the other by
  its extension ID. Nothing stays open between messages, so either service worker may be stopped by Chrome at any
  time; a message to a stopped worker starts it again.
- **Who knows whom:** the controller has a setting **receiver ID** (HubDownload's 32-letter ID). HubDownload has a
  setting **allowed controllers** (a list of IDs). Unpacked extensions get their ID from the folder they're loaded
  from, so the IDs are settings, never constants in the code.
- **No `externally_connectable` key** in either manifest. Without it, every *extension* may send a message and no
  *web page* can, which is what we want; listing IDs there would break whenever a folder moves. Each side checks
  `sender.id` itself (rule 1 below).
- **Tabs belong to the controller.** It opens, and closes, every page tab. The receiver may read and script the tab
  it is told about, but never closes or navigates it.

## Messages

Every message is one JSON object:

```js
{ proto: 'hubdl-pages', v: 1, type: '…', …fields }
```

A message without `proto: 'hubdl-pages'` isn't ours: ignore it and don't call `sendResponse` (the other extension
may have other external messages). Every reply is `{ ok: true, …fields }` or `{ ok: false, error: { code, message } }`.

`runId` names one run of the queue (`20261110-093000-a1b2c3`: UTC time plus 6 random hex digits). `pageId` names one
page inside it (`p1`, `p2`, …). **Every page message carries both**, and a reply or report about any other pair is
refused with `unknown_page`. That is what stops a late `done` for page 5 from closing page 6.

### Controller → receiver

| type | fields | the reply |
|---|---|---|
| `hello` | `versions: [1]`, `controller: {name, version}` | `{ok, v, receiver: {name, version}}`: `v` is the version both will speak, the highest in `versions` the receiver knows. None in common: `unsupported_version` |
| `go` | `runId, pageId, tabId, url, site, page: {index, total}` | `{ok: true}` means **accepted**: the receiver has started on this page. `{ok: false}` with `busy` or `not_ready` means **declined** |
| `status` | `runId, pageId` | `{ok, state}`: `state` is `working`, `done` (then also `outcome`, `message?`) or `unknown` (never heard of it, or forgot it) |
| `cancel` | `runId, pageId, reason` | `{ok: true}`, also for a page it doesn't know. `reason` is `timeout`, `stopped` (the user pressed Stop) or `tab-closed` |

`go` fields: `tabId` is the open, **fully loaded** tab (`status: 'complete'`); `url` is the page's address as the
controller asked for it (the tab may have been redirected; the receiver reads the tab for the real one); `site` is
the root's host (`site.example`), for the receiver's own logs; `page.index` counts from 1 in this run's order and
`page.total` is the run's page count.

### Receiver → controller

| type | fields | the reply |
|---|---|---|
| `progress` | `runId, pageId, message?` | `{ok: true}`, or `unknown_page`: the controller gave up on that page, so **stop working on it** |
| `done` | `runId, pageId, outcome, message?` | `{ok: true}`, or `unknown_page` (too late; it was already skipped or canceled) |

- `outcome`: `ok` (did what it meant to), `partial` (some of it), `failed` (none of it), `nothing` (nothing to do on
  this page). **Every outcome moves the queue on**; the controller only logs which one it was.
- `message`: optional, at most 200 characters, shown in the controller's log as it came, e.g.
  `"12 videos queued"` or `"engine not connected"`. Plain text: no addresses with tokens, no cookies.

### Error codes

| code | meaning |
|---|---|
| `bad_message` | a field is missing, has the wrong type, or is too long |
| `unsupported_version` | `v` isn't one this side speaks (or, for `hello`, no version in common) |
| `unknown_type` | `type` isn't one of the above |
| `not_allowed` | `sender.id` isn't the configured partner |
| `unknown_page` | no such `runId` + `pageId` (never seen, already finished, or canceled) |
| `busy` | the receiver won't take this page now (e.g. it is at its own limit) |
| `not_ready` | the receiver can't work at all now (e.g. HubDownload's engine isn't connected). `message` says why |

## Timing

The controller's clock, per page. Values in brackets are the defaults; the user can change them per run.

```
tab opened ── status 'complete' ──► go ─┬─ reply {ok:true}  ──► waiting for done
   │ (loadTimeout 60 s → failed)        ├─ reply {ok:false} ──► declined → skip
   │                                    ├─ reply undefined  ──► declined ("no protocol reply") → skip
   │                                    └─ no reply in 10 s,
   │                                       or the send rejects ► treated as silence
   ▼
waiting for done:
   every progress, every status reply 'working' ......... resets the idle clock
   done, or status reply 'done' ........................ → close tab → delay → next page
   status reply 'unknown' .............................. → lost: cancel, skip
   idle clock reaches idleTimeout (30 s) ............... → ask status now, then every statusEvery (10 s),
                                                            statusTries (3) times in all
   no reply to any of them by statusEvery after the last → timed out: cancel, skip   (defaults: 60 s of silence)
   pageTimeout (20 min) since go, whatever happens ...... → timed out: cancel, skip
```

A reply that never comes must not hang the controller: `sendMessage` to a listener that returns `true` and never
calls `sendResponse` stayed pending for **5 min 54 s** in the C1 spike, then rejected. So every send races its own
clock: 10 s for `go`, 5 s for `hello` and `cancel`, and for `status` until the page is declared timed out. A reply
after its clock ran out is ignored.

**What counts as a reply:** only an object with a boolean `ok`. A send that resolves with `undefined` (the other
side has a listener that didn't answer: C1 check 2b) is **not a protocol reply**: for `hello` it means "no receiver",
for `go` "declined", for `status` "no answer". A send that rejects counts as no answer.

**What the receiver promises**, so these defaults hold:

- It replies to every message within **5 seconds** (start the work, then reply; don't reply when the work is done).
- While it works on a page, it sends `progress` at least every **15 seconds**, half the idle timeout, so one lost
  message never times a page out.
- After `done`, it keeps that page's outcome for **10 minutes**, so a `status` asked after a lost `done` still
  gets `state: 'done'` and the outcome.

## Rules

1. **Check the sender.** In `onMessageExternal`, refuse with `not_allowed` unless `sender.id` is the configured
   partner: the controller accepts only its receiver ID, the receiver only its allowed controllers. Use `sender.id`
   only: `sender.origin` is missing when the message comes from a service worker (C1 check 3b), and `sender.url`
   names whichever page or worker sent it.
2. **Validate every field** before using it: `runId` matches `^\d{8}-\d{6}-[0-9a-f]{6}$`, `pageId` matches
   `^p\d{1,5}$`, `tabId` is a non-negative integer, `url` is `http:` or `https:` and at most 2048 characters,
   `message` at most 200 characters. Anything else: `bad_message`.
3. **Ignore fields you don't know.** That is how version 1 grows.
4. **Answer `cancel` and `status` for anything**, even a page you never saw (`ok: true` and `state: 'unknown'`).
5. **Never send cookies, tokens or `Authorization` values** in any message.
6. **State lives in storage, not in variables.** Both service workers can be stopped between any two messages.
   The controller stores its queue after every change; the receiver stores which pages it is working on.
7. **The receiver never closes or navigates the page tab.** If the user closes it, the controller sends `cancel`
   with `tab-closed`.

### Versions

- `v` is a whole number. Version 1 grows only by **optional fields**; old readers ignore them (rule 3).
- A new message type, a field that becomes required, or a changed meaning is **version 2**. `hello` picks the
  version: the controller sends every version it speaks, the receiver answers with the one it chose.
- Changing this document after version 1 is in use: ask first (spec boundaries).

## Without a receiver

At the start of a run the controller sends `hello`. When `sendMessage` fails ("Could not establish connection.
Receiving end does not exist.": HubDownload isn't installed, is disabled, or has no listener yet; the message is the
same for all three, so the log can't tell them apart), when the reply is `undefined` (a listener that doesn't speak
this protocol), when the reply is an error, or when no version is in common, the run goes on **without a receiver**: each page opens, loads, stays open for the **dwell** time
(3 s), closes, and the queue moves on. The log says why there was no receiver. `hello` is asked again at the
start of every run, never in the middle of one.

## Verified in Chrome (C1 spike, 2026-11-11)

Measured with a throwaway spike extension during development (not kept in this repository).

| Fact the protocol relies on | Seen |
|---|---|
| A send to an extension that isn't there fails at once | Rejects in 1–5 ms, "Could not establish connection. Receiving end does not exist.", the same for an unknown ID and for an installed extension with no listener |
| A listener that returns `true` and answers later is waited for | Resolved with the answer after 2017 ms (2 s later) |
| A listener that neither returns `true` nor answers | Resolves **at once with `undefined`**, not an error. Hence *What counts as a reply* above |
| A listener that returns `true` and never answers | Pending **5 min 54 s**, then rejects: "A listener indicated an asynchronous response by returning true, but the message channel closed before a response was received". Hence the per-send clocks |
| A message to a stopped service worker | Starts it and is delivered, both ways (receiver: 39 ms round trip; controller: 17 ms) |
| `sender` as the receiver sees it | `id` is the sender's extension ID; from a page also `url` and `origin`, from a service worker `url` only |
| A web page can't send without `externally_connectable` | `chrome.runtime.sendMessage` may exist on a page (another extension can expose it), but a send to B rejected with "Receiving end does not exist" and B received nothing |

## Example

One page, from the controller's console (`B` is HubDownload's ID, `A` the controller's):

```js
await chrome.runtime.sendMessage(B, { proto: 'hubdl-pages', v: 1, type: 'hello', versions: [1],
  controller: { name: 'Pagination Controller', version: '0.1.0' } });
// ← { ok: true, v: 1, receiver: { name: 'HubDownload Media Sniffer', version: '1.1.0' } }

await chrome.runtime.sendMessage(B, { proto: 'hubdl-pages', v: 1, type: 'go',
  runId: '20261110-093000-a1b2c3', pageId: 'p5', tabId: 812,
  url: 'https://site.example/page/5/', site: 'site.example', page: { index: 5, total: 100 } });
// ← { ok: true }                                   accepted

// later, HubDownload → controller (sender.id === B):
// → { proto: 'hubdl-pages', v: 1, type: 'progress', runId: '20261110-093000-a1b2c3', pageId: 'p5',
//     message: '4 of 12 queued' }                   ← { ok: true }
// → { proto: 'hubdl-pages', v: 1, type: 'done', runId: '20261110-093000-a1b2c3', pageId: 'p5',
//     outcome: 'ok', message: '12 videos queued' }  ← { ok: true }
// the controller closes tab 812, waits the delay, opens page 6
```

## Receiver checklist (for HubDownload, when it adds its side)

> **Done in HubDownload 1.5.0** (2026-12-11): `src/extensions/media_sniffer/lib/pages_receiver.js`, wired in `src/extensions/media_sniffer/background.js`, the allowed controllers on the Settings page. Spec
> [`integration.md`](../spec/integration.md) (contract 15); checked in Chrome against the controller on the demo `/pages/`
> ([`integration_manual_checks.md`](../spec/integration_manual_checks.md)).

- [x] A setting **allowed controllers**: extension IDs, empty by default (empty = the feature is off, every message
      gets `not_allowed`).
- [x] An `onMessageExternal` listener that ignores messages without `proto: 'hubdl-pages'`, then applies rules 1–2.
      It returns `true` when it will call `sendResponse` after an `await`, or Chrome closes the reply channel.
- [x] `hello` → `{ok: true, v: 1, receiver: {name, version}}`.
- [x] `go` → store `{runId, pageId, tabId}`, start the work on that tab, reply `{ok: true}` within 5 s; or decline
      with `busy` / `not_ready`.
- [x] While working: `progress` at least every 15 s. At the end: `done` with an `outcome`.
- [x] `status` → `working`, `done` (+ outcome, kept 10 minutes) or `unknown`.
- [x] `cancel` → stop the work for that page and forget it (later messages about it get `unknown_page`).
- [x] A `progress` or `done` answered with `unknown_page` → stop working on that page.
- [x] Copy `src/extensions/pagination_controller/lib/protocol.js` (no dependencies) to validate messages the same way both sides.
- [x] Try it against the controller with the demo site's `/pages/` before using a real site.
