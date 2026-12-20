# Spec: Pagination Controller v0.1

> Status: **approved by the user** · 2026-11-10
> The messages between the two extensions: [`docs/design/controller_protocol.md`](../design/controller_protocol.md)
> This spec is the "how". Change it first when a decision changes, then change the code.

## Assumptions

Correct any of these before planning starts:

1. **It lives in this repository as `src/extensions/pagination_controller/`**, next to `src/extensions/media_sniffer/`. At runtime the two extensions share
   nothing but the protocol; the repository shares the docs, the demo site and the test habits.
2. **Plain JavaScript, ES modules, no build step, no npm dependencies**, tested with Node 24's `node --test`, like
   `src/extensions/media_sniffer/`.
3. **One run at a time.** A second Start while a run is active is refused with "a run is already active".
4. **Page 1 is the root URL** by default (most sites serve page 1 at the root, page 2 at `/page/2/`).
5. **A page that fails to load is skipped without `go`**: a network error (`ERR_NAME_NOT_RESOLVED`, …) or no
   `status: 'complete'` within the load timeout (60 s) logs it `failed`.
6. **Three skipped pages in a row pause the run** (`timed out`, `declined`, `lost` or `failed`), with a note.
   One bad page is skipped, as decided; three in a row usually mean the receiver or the site broke, and opening the
   other 97 pages would waste the run. `0` turns this off.
7. **Page tabs open in the background** (`active: false`), muted, in the window the run started from.
8. Name **Pagination Controller**, version `0.1.0`.

---

## Objective

A standalone Chrome extension that:

- **finds** a site's pagination pages: detects a URL template from the page, or takes one typed by the user,
- **lists** them so the user picks which to open, and **remembers** the template per site,
- **opens** the picked pages under the user's rules (delay, tabs at once), one queue per run,
- **tells HubDownload when** each page is loaded (`go`) and waits until HubDownload says it is **done**, then closes
  the page and moves on; without HubDownload it works as a timed page opener,
- **logs** every page's status, the pages open now and HubDownload's result, filterable by site.

### User stories

| # | As the user, I want to… | So that… |
|---|---|---|
| C1 | press Detect on a listing site and get its template and page count | I don't work out the URL pattern by hand |
| C2 | type or fix a template (`https://site.com/list?page={n}`) when detection is wrong or finds nothing | any site with page addresses works |
| C3 | pick pages 5–20 and 31, set a 1000 ms delay and 2 tabs at once, and press Start | the run follows my rules without me watching |
| C4 | have HubDownload work on each page and the next page open only when it is done | pages never pile up and my PC stays usable |
| C5 | see which page is open now and what happened to every page, for one site | I know what was done, what failed and why |
| C6 | have a page that hangs skipped after a timeout | one bad page doesn't stop an overnight run |
| C7 | pause, resume and stop a run, and have it survive Chrome stopping the extension's worker | long runs are safe |

---

## Tech Stack

| Part | Choice | Why |
|---|---|---|
| Extension | Chrome **MV3**, plain JS (ES modules), service worker `background.js` (`type: module`) | Same as `src/extensions/media_sniffer/` |
| Talking to HubDownload | `chrome.runtime.sendMessage(id, …)` + `onMessageExternal` (see the protocol doc) | Request/reply like HTTP; nothing stays open, so stopped workers don't matter |
| State | `chrome.storage.local` (runs, logs, site templates, settings) | Survives worker stops and Chrome restarts |
| Waking up | `setTimeout` for waits under 25 s; `chrome.alarms` for longer ones | A stopped worker loses its timers (MV3; alarms fire no sooner than 30 s) |
| Tests | Node 24 built-in runner (`node --test`), fake `chrome.*` like `src/extensions/media_sniffer/tests/background.test.js` | No dependencies |
| Manual test site | `tests/demo_site/server.py`, plus a new `/pages/` listing (12 pages) | Offline, deterministic |
| Stand-in receiver | `src/extensions/test_doubles/fake_receiver/`, a tiny MV3 extension that speaks the protocol | Builds and tests the controller before HubDownload has its side |

---

## Architecture

```
 src/extensions/pagination_controller/ (extension A)                                                    src/extensions/media_sniffer/ (HubDownload, B)
┌──────────────────────────────────────────────────────────────────────┐
│ popup ──┐   run page ──┐   log page ──┐                              │
│         ▼              ▼              ▼   (render from storage only) │
│  background.js (service worker): the only writer                     │   hello / go / status / cancel
│   ├ detect: scripting.executeScript(pagescan) ─► template.js         │ ───────────────────────────────►
│   ├ queue.js: (state, event, now) → (state, actions)   ◄── events:   │   progress / done
│   │     actions: open tab · close tab · send · wake at … tabs, nav,  │ ◄───────────────────────────────
│   │                                                     alarms,      │      (or nobody: the run
│   ├ chrome glue: tabs, webNavigation, alarms, messages  messages     │       goes on without a receiver)
│   └ store.js: storage.local, written after every event               │
└──────────────────────────────────────────────────────────────────────┘
```

**The core idea:** `lib/queue.js` is a **pure state machine**. It takes the stored run, one event (a tab loaded, a
reply came, a timer fired, the user pressed Pause) and the time, and returns the new run plus a list of actions to
carry out. `background.js` only carries out actions, stores the run, and turns Chrome events into queue events. So:

- every timing rule is tested in Node with a fake clock, no Chrome needed;
- a stopped and restarted worker loses nothing: the run is in storage, deadlines are stored as times, and the next
  wake (alarm, message, tab event) runs `tick(now)`, which does whatever is due.

---

## Contracts

### 1. Finding the pages (`detect`)

**Where it runs:** in a tab, with `chrome.scripting.executeScript`:

- **Detect on this page** (popup): the active tab, through `activeTab`. No other permission needed.
- **Detect from an address** (run page): asks for that site's permission once (`chrome.permissions.request` for
  `https://<host>/*`, an optional host permission), opens the address in a background tab, waits for it to load
  (60 s), runs the scan, closes the tab.

**What the page gives back** (`lib/page_scan.js`, injected; it reads, never clicks or scrolls):
`{ url, relNext, relPrev, anchors: [{ href, text, rel, label, inPager }] }` for at most 2000 same-origin links.
`text` is trimmed to 30 characters; `label` is `aria-label` or `title`; `inPager` is true inside an element matching
`.pagination, .pager, .nav-links, .page-numbers, .wp-pagenavi, nav[aria-label*="pag" i], [class*="paginat"]`.

**Turning it into a template** (`lib/template.js`, pure):

1. **Number links:** links whose text is a whole number 1–99999, taken from the pager when it has at least 2;
   else from the whole page. Plus the **last** link: text or label `Last`, `»»`, `>>|` or a `rel="last"`.
2. **Find the number in the address:** for each number link, list the digit runs in its path and query values.
   The run equal to the link's text in all of them (at least 2 links) is the page number: `{n}` = page, step 1.
   If none matches but one run equals `(text − 1) × k` for the same `k > 1` in all of them, it is an **offset**:
   step `k`, first value 0 (`?start=0, 20, 40…`).
3. **Template** = one link's address with that run replaced by `{n}`. Other query parameters stay as they are.
4. **Last page** = the highest page number among the number links and the last link.
   **Page 1** = the pager's `1` link when it isn't a template page (usually the root); else the scanned page when it
   isn't one (we are on page 1); else empty, so the template makes it. A `1` outside the pager (a calendar's day) never counts.
5. **Fallback, `rel="next"`:** no number links, but `<link rel="next">` (or `<a rel="next">`) points to an address
   that is the page's own plus a digit run equal to 2: that run becomes `{n}`; the last page stays empty for the
   user to fill in.
6. **Nothing found:** the template stays empty, with the placeholder `https://example.com/page/{n}/`.

The result: `{ template, base, step, from, to, page1Url, source }`, with `source` one of `pager`, `rel-next`,
`saved`, `manual`, `none`, shown next to the template ("found in the page-number links").

**The address of page p:** `p = 1` → `page1Url` (default: the root URL; empty means use the template).
Otherwise the template with `{n}` = `base + (p − 1) × step`. Defaults `base 1, step 1`, which makes `{n}` = p.
The template must contain `{n}` exactly once and be `http(s)`.

**Saved per site:** a confirmed template (the run page's **Save**, or starting a run) is stored by host
(`site.example`), with the page range and the last Only and Skip (stored as `selection` and `skip`). The next Detect on that host shows the saved one first
(`source: saved`), with **Detect again**.

### 2. The page list and the run settings

- From/to page numbers expand to the list (at most **10,000** pages). Two typed fields narrow it:
  **Only** (`5-20, 31, 40-45`; empty: every page) and **Skip** (the same form; empty: none). The run takes the pages
  left, in ascending order, and the page shows how many that is. *(Changed 2026-12-12: there was a tick box per page,
  which a range of 1,000 pages was too many for.)*
- The page names each setting in one to three words; an (i) next to it explains it, with its range and default
  (`lib/terms.js`, the one place for both).
- Run settings (defaults in brackets, saved as the user's defaults when changed):

| Setting | Range | Meaning |
|---|---|---|
| `delayMs` [1000] | 0–3,600,000 | Wait this long after the most recent page open **or** close before opening another page |
| `tabsAtOnce` [1] | 1–10 | At most this many page tabs open at once |
| `loadTimeoutS` [60] | 5–600 | No `status: 'complete'` by then: `failed` |
| `useReceiver` [on] | on/off | Off: opener only, no messages at all |
| `dwellMs` [3000] | 0–600,000 | Opener only: how long a loaded page stays open |
| `idleTimeoutS` [30] | 10–3600 | Silence from the receiver before asking `status` |
| `statusEveryS` [10], `statusTries` [3] | 2–600, 1–20 | How often and how many times to ask |
| `pageTimeoutMin` [20] | 1–1440 | Hard cap per page, from `go` |
| `pauseAfterFails` [3] | 0–100 | That many skipped pages in a row pause the run; 0 = never |

- Connection settings (not per run): `receiverId` (HubDownload's 32-letter ID, `a`–`p`), with a **Test** button that
  sends `hello` and shows the answer.

### 3. A run (`queue`)

**Run states:** `running` → `paused` ⇄ `running` → `finished` (no pages left) or `stopped` (the user pressed Stop).

**Page states, as the log shows them:**

| State | Meaning |
|---|---|
| `queued` | waiting for its turn |
| `loading` | tab opened, not loaded yet |
| `loaded` | `status: 'complete'`; with a receiver, `go` is being sent; without one, the dwell time runs |
| `waiting` | `go` accepted (or not answered yet); waiting for `done` |
| `done` | finished: the receiver's `outcome` and `message`, or `opened` when there was no receiver |
| `timed out` | no `done` by the timeouts (protocol doc, *Timing*); `cancel` sent |
| `declined` | the receiver answered `go` with `busy` or `not_ready` (its message is logged) |
| `lost` | the receiver answered `status` with `unknown`; `cancel` sent |
| `failed` | the page didn't load (network error or load timeout), or Chrome couldn't open the tab |
| `closed by you` | the user closed the tab; `cancel` with `tab-closed` sent |
| `canceled` | the user pressed Stop while it was open; `cancel` with `stopped` sent |
| `interrupted` | Chrome or the page's window closed while it was open, or there was no window to open it in; it goes back to the front of the queue (a cancel with `tab-closed` is sent if the receiver had it) |
| `not run` | still `queued` when the run was stopped |

**Rules:**

- **Opening:** a page opens when a slot is free (`open < tabsAtOnce`), the run is `running`, and `delayMs` has passed
  since the most recent open or close in this run. One page per tick.
- **Loaded** = `tabs.onUpdated` with `status: 'complete'` for the page's tab (main frame). A
  `webNavigation.onErrorOccurred` for the tab's main frame = `failed` with the error name, except
  `net::ERR_ABORTED` (a navigation replaced by another, such as a redirect; the load timeout catches a page that
  then never loads). A `complete` for `about:blank` doesn't count. The tab's final address is logged when it
  differs from the asked one (*redirected*). Events for tabs that aren't the run's are dropped before any storage
  work.
- **With a receiver:** `hello` once at Start (protocol doc, *Without a receiver*), then per page `go` → `done` with the
  protocol's timing. Every message carries the run's `runId` and the page's `pageId`; messages about any other pair
  are answered `unknown_page` and change nothing.
- **Leaving a page** (any final state): close its tab if it is still open (it never closes a tab it didn't open),
  log the state, count the skip streak (`done` resets it; `closed by you` and `canceled` don't count), then the
  delay rule applies to the next open.
- **Pause:** opens nothing new; open pages run to their end. **Resume:** continues. **Stop:** sends `cancel` for
  every open page, closes their tabs (`canceled`), marks the rest `not run`.
- **Worker restart:** on start, `background.js` loads the run, checks that each open page's tab still exists
  (`chrome.tabs.get`; gone → `closed by you`), then ticks.
- **Chrome restart:** a worker that starts with no `alive` marker in `chrome.storage.session` (emptied when Chrome
  closes, and when the extension reloads) while a run is `running` or `paused`: the run becomes `paused` with the
  note *"Chrome was closed (or the extension restarted) during the run"*; its open pages become `interrupted` and go
  back to the front of the queue. Tabs Chrome itself restores are left alone. (Decided in C9 instead of
  `runtime.onStartup`, which can race the worker's own start check and turn every open page into *closed by you*.)
- **A window closing:** closing Chrome closes its windows first, while the worker still runs. A page tab removed
  with `isWindowClosing` is therefore not *closed by you*: the page becomes `interrupted` and the run pauses with the
  note *"The window with the run's pages was closed"*. When `tabs.create` finds no window (*No current window*),
  the page becomes `interrupted` and the run pauses with *"No Chrome window was open to put the next page in"*.
  Neither counts as a skip. Resume opens the interrupted pages first. (Found in C13: closing Chrome mid-run had
  marked the open pages *closed by you* and the next page *failed*.)
- **Waking:** after each event the worker stores the run, then schedules the earliest deadline:
  `setTimeout` if it is less than 25 s away, else a `chrome.alarms` alarm `wake` at that time. While a run is
  `running`, a repeating 1-minute alarm `heartbeat` ticks as a safety net.

### 4. The log

- One **run record** per run: `runId, site, template, settings, startedAt, endedAt, state, note, counts per state`.
- One **page entry** per page: `runId, site, pageId, index, url, finalUrl?, state, outcome?, message?` and the times
  it was opened, loaded, sent `go`, and ended.
- **Kept:** the last 30 runs, and at most 20,000 page entries in all (about 6 MB: `chrome.storage.local` holds 10 MB
  without `unlimitedStorage`). Starting run 31, or passing 20,000 pages, drops the oldest runs; the newest always
  stays. **Clear** removes one site's runs. At most 200 saved site templates; past that, the one saved longest ago goes.
- **Log page:** a **Now open** panel at the top (each open page: number, address, state, seconds in that state) and
  the run's progress (`page 5 of 100 · 2 open · 3 done · 1 timed out`); then the entries, filterable by **site**
  (a list of the sites in the log), **run**, and **state**. It updates live (`storage.onChanged`).
- **Popup:** the current site's template (or Detect), the active run's progress line, Pause / Resume / Stop, and
  links to the run page and the log page.
- The log holds page addresses: this is the user's own list on their own computer. It never holds cookies or the
  receiver's internals beyond its `message`.

### 5. The protocol

[`docs/design/controller_protocol.md`](../design/controller_protocol.md) is part of this spec. `lib/protocol.js`
implements its message shapes and rules 2–3 with no dependencies, so HubDownload can copy it.

Permissions (v0.1): `storage`, `alarms`, `tabs`, `webNavigation`, `scripting`, `activeTab`, optional host `<all_urls>`.
v0.2 adds `unlimitedStorage`; the current sentence is in [`subpage_scan.md`](subpage_scan.md), contract 5.
(`tabs` and `webNavigation` for the page tabs' addresses and load errors; the optional host permission is asked per
site, only by Detect from an address. No `externally_connectable` key; see the protocol doc.)

---

## Commands

```bash
# controller logic (from repo root; Node 24 needs the glob, not the folder)
node --test "src/extensions/pagination_controller/tests/*.test.js"

# HubDownload's own tests, when anything shared changes (demo site, docs it reads)
node --test "src/extensions/media_sniffer/tests/*.test.js"

# manual end to end
python tests/demo_site/server.py          # listing at http://127.0.0.1:8765/pages/ (12 pages)
# chrome://extensions → Load unpacked → src/extensions/pagination_controller/          (copy its ID)
# chrome://extensions → Load unpacked → src/extensions/test_doubles/fake_receiver/
# put each one's ID in the other's settings, then Detect on /pages/ and Start
```

## Project Structure

```
src/extensions/pagination_controller/                   the Pagination Controller extension (MV3)
  manifest.json
  background.js               service worker: chrome events → queue events → actions; the only writer
  popup.html/js               detect, progress line, pause/resume/stop
  run.html/js/css             template, page list, run and connection settings, Start
  log.html/js/css             now open + filterable log
  lib/                        pure logic, tested in Node
    page_scan.js               the function injected into the page (reads links only)
    template.js               raw links → template; page address for p; selection parsing
    queue.js                  the run state machine
    protocol.js               message shapes, validation, version pick (copyable by HubDownload)
    store.js                  storage keys, one write queue (like src/extensions/media_sniffer/lib/log.js)
    log.js                    page entries, run records, filters, the 30-run cap
    terms.js                  the short names on the pages and their (i) explanations
  test/                       node --test files, with fixtures of real-world pager HTML as raw scan results
  test_doubles/fake_receiver/          stand-in HubDownload: modes ok / slow / silent / accept-then-silent /
                              decline busy / not_ready / forget / late done
tests/demo_site/server.py           adds /pages/ and /pages/page/{2..12}/ (rel next/prev, a WordPress-style pager)
docs/spec/controller.md       this spec
docs/spec/controller_manual_checks.md   written during the build
docs/design/controller_protocol.md
```

## Code Style

As in `src/extensions/media_sniffer/`: readable over clever, comments that say *why*, small pure functions in `lib/`. The queue's
shape:

```js
// Every way a run can change goes through here, so every rule is testable with a fake clock.
// Returns the new run and the actions background.js must carry out, in order.
export function step(run, event, now) {
  const next = structuredClone(run);
  const actions = [];
  switch (event.type) {
    case 'done': {
      const page = openPage(next, event.runId, event.pageId);
      if (!page) return { run, actions: [], reply: { ok: false, error: unknownPage() } }; // late or foreign
      finish(next, page, 'done', now, { outcome: event.outcome, message: event.message });
      actions.push({ type: 'closeTab', tabId: page.tabId });
      break;
    }
    // … one case per event
  }
  return { run: next, actions: [...actions, ...due(next, now)] };
}
```

- ES modules, `const`/`let`, `camelCase`, file names are short nouns. Every JS file starts with the SPDX line.
- No page address in the console; `site` (the host) is fine. The console step log is `Pagination: <step> <site> p<n>`.
- Times are stored as epoch milliseconds; durations in settings carry their unit in the name (`delayMs`, `idleTimeoutS`).

## Testing Strategy

| Level | What | Where |
|---|---|---|
| Unit | template inference on fixtures: WordPress `/page/n/`, `?page=n`, `?p=n&sort=new`, `/category/x/n/`, `-page-n.html`, offset `?start=20`, a pager with `…`, Next and Last (also *Trang cuối*), a year in the path (`/2024/…/page/3/`), a calendar widget's day links, relative links, other sites' links, rel-next only (also with two numbers in the address), nothing | `src/extensions/pagination_controller/tests/template.test.js` |
| Unit | page addresses, page 1 rule, 10,000 cap, selection strings | `template.test.js` |
| Unit | the queue with a fake clock: every rule in contract 3 and the protocol's *Timing* | `queue.test.js` |
| Unit | message validation, unknown fields ignored, version pick | `protocol.test.js` |
| Wiring | real `background.js` against a fake `chrome.*`: sender check, storage after each event, wake scheduling, tab closed by the user, worker restart, Chrome restart | `background.test.js` |
| Manifest | permissions match this spec's **Permissions** sentence exactly; no `externally_connectable` | `manifest.test.js` |
| Manual | the checklist in `controller_manual_checks.md`, with the demo site and the fake receiver | Chrome |

Each bug fix starts with a test that reproduces it.

## Boundaries

- **Always:** run `node --test "src/extensions/pagination_controller/tests/*.test.js"` before committing; store the run after every event; check
  `sender.id` and validate every message; keep this spec and the protocol doc current. No AI attribution in commits.
- **Ask first:** new permissions; changing the protocol after version 1 is used; any change to `src/extensions/media_sniffer/`
  (HubDownload); adding a dependency or a build step; changes to `tests/demo_site/` beyond `/pages/`; merging or pushing
  branches.
- **Never:** open any address that isn't on the run's page list (no following links); click, type, submit, scroll or
  solve anything on a page; send cookies or credentials in a message; open more than `tabsAtOnce` page tabs; message
  any extension but the configured receiver; close a tab the controller didn't open.

## Success Criteria

v0.1 is done when all of these pass:

1. **Detect:** on the demo site's `/pages/`, Detect proposes `http://127.0.0.1:8765/pages/page/{n}/`, pages 1–12,
   source `pager`. The unit fixtures (testing table) all give the expected template, step and last page.
2. **Manual template:** a typed `…?page={n}`, pages 3–7, opens exactly those 5 addresses in order. A template without
   `{n}`, or with two, can't be saved.
3. **Sequential with a receiver:** 12 demo pages, `tabsAtOnce 1`, `delayMs 1000`, fake receiver in mode *ok after 2 s*:
   all 12 `done` with outcome `ok`. Never more than one page tab open, and every open is ≥ 1000 ms after the previous
   open and close (log times; unit test with the fake clock exact).
4. **Tabs at once:** the same with `tabsAtOnce 3`: never more than 3 page tabs open; all 12 `done`.
5. **Silent receiver:** mode *accept-then-silent* with `idleTimeoutS 10, statusEveryS 2, statusTries 3`: each page is
   `timed out` 16 s (± 2 s) after `go` (asks at 10, 12 and 14 s, declared at 16 s), the fake receiver logs a `cancel` for it, and the next page opens.
   With `pauseAfterFails 3`, the run pauses after the third page with its note.
6. **Late and foreign messages:** a `done` for an earlier page, or with another `runId`, gets `unknown_page` and
   changes nothing (unit). A message from an extension that isn't the receiver gets `not_allowed` (unit + manual).
7. **No receiver:** with HubDownload absent (or `useReceiver` off), the 12 pages each open, load, stay ~3 s and close;
   the run record says why there was no receiver.
8. **Worker stops:** stopping the controller's service worker (`chrome://serviceworker-internals` → Stop) during a run,
   five times at random moments, loses no page and opens no page twice.
9. **Chrome restart:** closing Chrome mid-run leaves the run `paused`, the open page `interrupted`; Resume opens it
   again first.
10. **Log:** after runs on two sites, the site filter shows only that site's pages; the log survives a Chrome restart;
    the Now open panel shows the open page and its state while a run is going.
11. **Never crawls:** in every run above, the set of addresses opened equals the run's ticked list (log check).

## Open Questions

None open; the assumptions at the top are the things to confirm.
