# Pagination Controller v0.1 verification (C13)

> Written before the pages were redesigned (2026-12-12). The names have changed since: see the table in
> [`docs/manual/controller_redesign.md`](../manual/controller_redesign.md).

The spec's 11 success criteria ([`controller.md`](controller.md), *Success Criteria*), on Pagination Controller 0.1.0
and the fake receiver (`src/extensions/test_doubles/fake_receiver/`). Automated runs: 2026-11-13, Windows 11, Node 24: the 161
controller tests (`node --test "src/extensions/pagination_controller/tests/*.test.js"`) and HubDownload's 189 extension tests pass.

**Added in this task:**
- A queue test for #11 (`queue.test.js`, *never crawls*). The run's pages fail, redirect and never load, and the
  addresses opened are still exactly the ticked list, each once. Two planted bugs make it fail: one opens an address
  that isn't on the list, and one opens a failed page again.
- The demo site prints every `/pages/` request (`200  page  127.0.0.1:8765/pages/page/3/  20:01:15`). This gives #8
  and #11 a record that doesn't come from the controller's own log.

**Found and fixed in this task (check 9, first try):** closing Chrome mid-run gave pages 1–2 *closed by you* and page
3 *failed: Chrome couldn't open a tab: No current window*. Chrome closes its windows before it quits, while the
controller's worker still runs. The worker took each tab going as the user closing it, and opened the next page into
a browser with no window left. Now a tab removed with its window (`isWindowClosing`) makes its page `interrupted`, and
the run pauses. *No current window* does the same instead of failing the page. Resume opens those pages first (spec,
contract 3, *A window closing*). Four tests cover it: two in `queue.test.js` and two in `background.test.js`. They
failed before the fix, and three planted bugs make them fail again.

## The criteria

| # | Criterion | Automated evidence | Manual evidence (Chrome) |
|---|---|---|---|
| 1 | **Detect:** `/pages/` gives `…/pages/page/{n}/`, 1–12, `pager`; every fixture gives its template, step and last page | `template.test.js` (17 fixtures, one per format in the spec's testing table); `page_scan.test.js`; `background.test.js` *Detect scans the tab… (spec #1, wiring)* | C8, 2026-11-12: passed |
| 2 | **Manual template:** `…?page={n}` pages 3–7 opens exactly those 5, in order; no `{n}` or two can't be saved | `template.test.js` *checkTemplate wants exactly one {n}…*; `background.test.js` *a selection runs only those pages, in order… (spec #2, wiring)* | C11, 2026-11-13: passed |
| 3 | **Sequential with a receiver:** 12 pages, 1 tab, 1000 ms, *ok after 2 s*: all `done`/`ok`, ≤ 1 tab, gaps ≥ 1000 ms | `queue_receiver.test.js` *spec #3, logic* (fake clock, exact gaps); `queue.test.js` *tabs at once and the delay hold…*; `background.test.js` *spec #3, wiring* | C10, 2026-11-13: passed (Checkpoint B) |
| 4 | **Tabs at once:** the same with 3: ≤ 3 page tabs, all `done` | `queue.test.js` *tabs at once and the delay hold under uneven load times (spec #3, #4, logic)* | C11, 2026-11-13: passed |
| 5 | **Silent receiver:** asks at 10, 12, 14 s, `timed out` at 16 s, `cancel`, next page; pauses after 3 | `queue_receiver.test.js` *spec #5…* (both); `background.test.js` *spec #5, wiring* | C10, 2026-11-13: passed |
| 6 | **Late and foreign messages:** `unknown_page` and no change; another extension gets `not_allowed` | `queue_receiver.test.js` *spec #6…*; `background.test.js` *spec #6, wiring*; `fake_receiver.test.js` | C10, 2026-11-13: passed, sent from another extension |
| 7 | **No receiver:** 12 pages open, load, stay ~3 s, close; the run says why there was no receiver | `queue.test.js` *one at a time: open, load, dwell, close…*; `background.test.js` *a 3-page run without a receiver… (spec #7, wiring)* | C9, 2026-11-13: passed, "finished · 12 done" |
| 8 | **Worker stops:** five stops during a run lose no page and open none twice | `queue.test.js` *a worker restart that finds a page's tab gone…*, *step never changes the run it is given*; `background.test.js` *a worker Chrome stopped picks the run up: no page opens twice…* | C13, 2026-11-13: passed ([check 8](#check-8-the-worker-stopped-five-times)) |
| 9 | **Chrome restart:** the run is `paused`, the open page `interrupted`; Resume opens it again first | `queue.test.js` *Chrome restarting pauses the run…*, *a window closing with the run's tabs…*, *no window to open a page in…*; `background.test.js` *Chrome restarting pauses the run… (spec #9, wiring)*, *closing the window with the run in it… (spec #9)*, *a page whose tab finds no window…* | C13, 2026-11-13: failed first (pages *closed by you*, one *failed*), fixed, then passed ([check 9](#check-9-chrome-closed-during-a-run)) |
| 10 | **Log:** site filter, survives a restart, Now open during a run | `log.test.js` (sites, filters, `clearSite`, `withLive`, `stateSince`); `store.test.js` | C12, 2026-11-13: passed (two sites, filter, restart, Now open) |
| 11 | **Never crawls:** in every run, the addresses opened equal the ticked list | `queue.test.js` *never crawls… (spec #11, logic)*; `background.test.js` *a selection runs only those pages…* | C13, 2026-11-13: passed, read from the demo site's printout ([check 11](#check-11-the-addresses-opened-are-the-ticked-list)) |

## Before

1. Stop the demo site (Ctrl+C) and start it again, so it prints `/pages/` requests:
   `python tests\demo_site\server.py`.
2. In `chrome://extensions`, **reload** Pagination Controller and the fake receiver.
3. In the fake receiver's popup, set the mode to **slow**, *done after* **15** s and *progress every* **5** s. Its
   allowed controllers must still hold the controller's ID.
4. On the controller's run page, check that **Connection** still shows the fake receiver's ID, and that **Test** answers.

## Check 8: the worker stopped five times

The run lasts about two minutes, so there is time for five stops.

1. On the run page, use **Detect from an address** with `http://127.0.0.1:8765/pages/`. Then set:
   - *Pages to open*: `2-6, 8, 10-12` (9 pages)
   - *Tabs at once*: **2**
   - *Delay*: **2000** ms
   - *Tell HubDownload*: ticked
2. Note the time. Make sure no DevTools window is open for the controller's service worker, because an open DevTools
   window keeps it running. Press **Start**.
3. Stop the controller's worker five times during the run. First find its entry, before pressing **Start**:
   1. **Copy the controller's ID.** In `chrome://extensions` (with *Developer mode* on, top right), the **Pagination
      Controller** card shows `ID: ` and 32 letters. Copy them. The fake receiver's ID is a different one
      (`emfbbknpnbdfpgemdjnlfcljbojgopdm`, fixed by its manifest), so don't use that.
   2. **Find the entry.** Open `chrome://serviceworker-internals` in a new tab, press **Ctrl+F** and paste the ID. The
      right entry has three lines with the ID:
      - `Scope: chrome-extension://<the ID>/`
      - `Script: chrome-extension://<the ID>/background.js`
      - `Running status: RUNNING` (or `STOPPED`)

      Every other entry is a website or another extension. Ignore them.
   3. **Press Stop.** The entry's buttons are **Stop**, **Inspect**, **Unregister** and **Start**. Press only
      **Stop**. **Unregister** would remove the worker until you reload the extension.

   Press **Stop** five times during the run, at irregular moments: while a page is loading, while one waits for
   *done*, and during the delay between pages.
   **Expected:** each time, *Running status* turns `STOPPED`, then back to `RUNNING` within a few seconds, when the
   next tab loads, a message comes or the alarm fires. If it is already `STOPPED` when you look (Chrome stops an idle
   worker by itself), wait until it shows `RUNNING` again, then press **Stop**.
4. When the run ends, check four things.
   - **The run page:** `finished · 9 done`.
   - **The demo site's window:** after the time you noted, there is one `200  page` line for each of `/pages/page/2/`
     to `/6/`, `/8/` and `/10/` to `/12/`. No address appears twice, and there is no `/7/`, `/9/`, `/pages/` or
     `/post/` line.
   - **The fake receiver's log:** one incoming `go` for each of `p1` to `p9`, never two for the same page.
   - **The tab strip:** no page tab is left open.

## Check 9: Chrome closed during a run

1. **Reload the controller** in `chrome://extensions` (the round arrow on the Pagination Controller card), so the
   fixed code runs. Keep the fake receiver in mode **slow**, *done after* **15** s.
2. **Start a run.** On the run page, Detect `http://127.0.0.1:8765/pages/`, set *Pages to open* to `1-4`, *Tabs at
   once* to **2** and *Delay* to **2000** ms, and tick *Tell HubDownload*. Note the time, then press **Start**.
3. **Open the log.** Click **log** at the top of the run page. Wait until *Now open* lists two pages, both `waiting`,
   with their *For* timers counting.
4. **Close Chrome completely.** Use the window's **X** (or *⋮ → Exit*). If several Chrome windows are open, close them
   all. Then open **Task Manager** (Ctrl+Shift+Esc) and check that no *Google Chrome* process is left. If one stays
   (Chrome's *Continue running background apps when Google Chrome is closed* setting keeps it), right-click it and
   choose **End task**.
5. **Open Chrome again.** If Chrome restores the old tabs, the demo site prints a line for each restored page. That is
   Chrome itself; the controller leaves restored tabs alone. You can close them.
6. **Look at the run.** Click the controller's icon in the toolbar.
   **Expected:** the popup shows the run with **Resume** and **Stop** (it is paused). Open the **Log**:
   - the note under *Now open* is *Chrome was closed (or the extension restarted) during the run*, or *The window
     with the run's pages was closed* (if Chrome didn't quit all the way);
   - pages 1 and 2 are **interrupted**, pages 3 and 4 are **queued**;
   - no page is *closed by you* or *failed*.
7. **Press Resume** in the popup.
   **Expected:** pages 1 and 2 open first, then 3 and 4. The run ends `finished · 4 done`.

## Check 11: the addresses opened are the ticked list

For every run in checks 8 and 9, compare the demo site's `200  page` lines after the time you noted with the run's
pages:
- **Check 8:** each ticked page once.
- **Check 9:** each ticked page once, plus each interrupted page (1 and 2) a second time when Resume opens it again. Ignore a
  line from Chrome restoring its tabs.

There should be no address outside the run's list, and no `post` link.

The run's own record gives the same list. In `chrome://extensions`, open Pagination Controller → **service worker**
(DevTools) and paste this into its console. Do this after check 8, not during it, because DevTools keeps the worker
running.

```js
const { history = [] } = await chrome.storage.local.get('history');
console.table(history.slice(0, 5).map((r) => ({
  run: r.runId, site: r.site, state: r.state, ticked: r.pages.map((p) => p.number).join(','),
  opened: r.pages.filter((p) => p.times?.opened).map((p) => p.number).join(','),
  states: JSON.stringify(r.counts),
})));
```

**Expected:** for each run, *opened* is the same as *ticked*, minus any page left *not run* by a Stop.

## Results

| Check | Date | Result | Notes |
|---|---|---|---|
| 8 | 2026-11-13 | Passed | Five worker stops during a 9-page run (`2-6, 8, 10-12`, 2 tabs, fake receiver *slow*): `finished · 9 done`, one `go` per page, no tab left open. |
| 9 | 2026-11-13 | Passed (second try) | First try: closing Chrome marked pages 1–2 *closed by you* and page 3 *failed: No current window*. Fixed (see the top of this page), then passed: paused, open pages *interrupted*, Resume opened them first. |
| 11 | 2026-11-13 | Passed | The demo site's printout matched each run's ticked list. Check 8: each page once, none of 7, 9, `/pages/` or `/post/`. Check 9: pages 1–4, plus 1 and 2 again on Resume. |

## For HubDownload's receiver side

The protocol doc's receiver checklist ([`controller_protocol.md`](../design/controller_protocol.md)) still holds. These
tasks added the following:
- **Keep jobs in storage, not only in memory.** The receiver's worker is stopped too, and a `status` question or a
  `cancel` must find the job again. The fake receiver does this (`jobs` in `storage.local`).
- **Say who you would accept.** When a controller isn't on the receiver's list, the `not_allowed` message should name
  the controller's ID. In C10, that told the user which ID to paste.
- **Answer every message.** A listener that returns `true` and never answers leaves the controller waiting until its
  own clock runs out. An `undefined` reply to `go` reads as *declined*.
