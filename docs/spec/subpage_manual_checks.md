# Subpage Scan: manual checks in Chrome

> Written before the pages were redesigned (2026-12-12). The names have changed since: see the table in
> [`docs/manual/controller_redesign.md`](../manual/controller_redesign.md).

> Spec: [`subpage_scan.md`](subpage_scan.md).
> Each section is added by the task that builds it; S11 completes the list. "Spec #N" = success criterion N.

## Before any check

1. Start the demo site in a PowerShell window and leave it running. Every `/pages/` request is printed there, one line
   each, as `200  page  …/pages/page/3/` (a listing page) or `200  post  …/pages/post/7/` (anything below it):
   ```powershell
   python D:\Code\HubDownloadManager\tests\demo_site\server.py
   ```
2. `chrome://extensions` → the **Pagination Controller** card → click its round **reload** arrow. (It loads from
   `…\extension-architecture-communication-c1fc7b\controller`; if the card isn't there, **Load unpacked** that folder.)
   The card shows no red **Errors** button.
3. Open the run page: click the puzzle icon in the toolbar → **Pagination Controller** → the link **Run page** at the
   bottom of the popup. A tab **Pagination Controller: run** opens.

## S6: Real tab scan (spec #1, #3)

### 1. Find the pages

1. On the run page, section **Find the pages**: type `http://127.0.0.1:8765/pages/` in the box under *Detect from an
   address*, click **Detect** next to it. If Chrome asks to allow access to `127.0.0.1`, click **Allow**.
2. Expected: the line under it says *127.0.0.1:8765: Found in the page-number links.*; **Page address** is
   `http://127.0.0.1:8765/pages/page/{n}/`, **From page** 1, **To page** 12, and section **Pick the pages** shows 12
   ticked boxes.

### 2. Scan pages 1–12 (spec #1)

1. Section **Rules**: set **Delay** to `500`, **Tabs at once** to `1`. Leave the rest.
2. Section **Subpage Scan** (new, under Rules): tick **Collect the links on each picked page…**. Two choices appear:
   **Real tab** (selected) and **Background** (greyed out until S7). The **Start** button at the bottom now reads
   **Scan**.
3. Click **Scan**. If Chrome asks for access to `127.0.0.1`, click **Allow**.
4. Watch: one background tab at a time opens and closes, 12 in all. The demo window prints 12 `page` lines and **no**
   `post` line (a scan reads links, it never opens them).
5. The run table at the bottom: the title shows `127.0.0.1:8765 · scan 2026…`; the line under the progress says
   *Subpage Scan, Real tab · link log h-2026…*; all 12 rows are **done**, each with a result like
   *scanned: 21 links found, 7 new, 0 removed as repeated* (the found count differs by page: the pager differs).
   Page 1 says *14 new* (its posts, its JavaScript link, and the 7 nav and footer links, seen for the first time);
   page 3 says *7 new, 7 removed as repeated* (the nav and footer links reach their third page there).
6. Look at the link log (until the links page exists, S8): `chrome://extensions` → the Pagination Controller card →
   **Inspect views: service worker** → in the DevTools window that opens, tab **Console**, type and press Enter:
   ```js
   await dumpHarvest()
   ```
   Expected (click the triangles to open the result):
   - `harvest.state` **"done"**, `harvest.counts` = `{ kept: 84, removedAsRepeated: 7, pagesScanned: 12, pagesFailed: 0 }`
   - `byPage` has **Page 1** … **Page 12**, each with 7 addresses: 6 `/pages/post/…/` and 1 `/pages/js/…/`.
     `…/pages/post/7/` is under **Page 2** only.
   - No `/pages/about/`, `/pages/contact/`, `/pages/privacy/`, no `http://127.0.0.1:8765/`, no `/pages/page/…`.

### 3. Pages 1–2 only (spec #3)

1. Section **Pick the pages**: type `1-2` in the box *Pages to open*. Click **Scan** again.
2. `await dumpHarvest()` in the same console now shows the new harvest: `counts.kept` **21** (7 nav and footer
   links, kept because they are on only 2 pages, plus 2 × 7), `removedAsRepeated` **0**, and still no `/pages/page/…`
   address (pages 3–12 are pagination pages even when not ticked).

### 4. A worker stopped mid-scan

1. Pages `1-12` again, **Delay** `3000`, click **Scan**.
2. After 2–3 pages: `chrome://serviceworker-internals` → find the entry whose **Scope** has the Pagination
   Controller's ID (Ctrl+F the ID from its card) → **Stop** (the button shows only while it runs; if you see
   **Start**, it already stopped, which is fine too).
3. Expected: the scan carries on by itself within about a minute (the 1-minute heartbeat wakes it), all 12 rows end
   **done**, and `await dumpHarvest()` gives the same 84 / 7 as in step 2. (Open a new DevTools window from the card:
   the old one belonged to the stopped worker.)

## S7: Background scan (spec #2)

Start from the setup above (demo site running, extension reloaded, run page open) and Detect
`http://127.0.0.1:8765/pages/` as in S6 step 1.

### 1. Scan pages 1–12 in Background mode

1. Section **Pick the pages**: click **All** (12 of 12 ticked). Section **Rules**: **Delay** `500`, **Tabs at once** `1`.
2. Section **Subpage Scan**: tick **Collect the links on each picked page…**, then pick the second choice,
   **Background** (no longer greyed out). The button at the bottom reads **Scan**. Click it; **Allow** if Chrome asks.
3. Watch: **no tab opens** at all. The demo window prints 12 `page` lines and **no** `post` line.
4. The run table: the line under the progress says *Subpage Scan, Background · link log h-2026…*; all 12 rows
   **done**. Page 1 says *13 new* (no JavaScript link this time), page 3 says *6 new, 7 removed as repeated*.
5. Service-worker console (as in S6 step 2.6), `await dumpHarvest()`:
   - `harvest.mode` **"fetch"**, `harvest.counts` = `{ kept: 72, removedAsRepeated: 7, pagesScanned: 12, pagesFailed: 0 }`
   - each **Page n** has 6 `/pages/post/…/` addresses and **no** `/pages/js/…/` (those are added by JavaScript,
     which a fetch never runs); `…/pages/post/7/` under **Page 2** only.
6. Reload the run page (F5) and tick **Subpage Scan**: **Background** is still the selected choice (saved with your
   defaults).

### 2. A page that fails

1. Section **Find the pages**: **To page** `13` (the demo has 12 listing pages; 13 answers *404*). **Pick the pages**:
   type `12-13`. **Background**, click **Scan**.
2. Expected: row 12 **done**; row 13 **failed** with *HTTP 404 Not Found*. `await dumpHarvest()` shows
   `pagesFailed: 1`.

## S8: The links page (spec contract 5, read-only part)

Setup as above. The demo site is running and the extension is reloaded.

### 1. Opens on the new harvest, and updates live

1. On the run page, Detect `http://127.0.0.1:8765/pages/`. Pick all 12 pages. Set **Delay** `2000` (slow, so you can
   watch). In **Subpage Scan**, tick the box and choose **Real tab**. Click **Scan**.
2. Expected: a new tab **Pagination Controller: links** opens by itself. Its address ends in
   `links.html?harvest=h-2026…`.
   - **Left**, under **Harvests**: the new harvest is at the top with a blue border. Line 1: `127.0.0.1:8765`.
     Line 2: date · `Real tab` · `n kept` · `scanning` (in brown).
   - **Right**: `127.0.0.1:8765`, then the template, mode and harvest ID in grey. Under them, a bold line
     *Scanning: 3 of 12 pages read · …*.
3. Watch without reloading. Every 2 s or so, the bold line counts up and a new **Page n · 7 links** group appears.
   At the end, the bold line reads *12 pages scanned · 84 links kept · 7 removed as repeated (on 3+ pages)*. The
   left entry says `84 kept · done`.
4. Bottom left: *The link log takes about … (all harvests).*

### 2. Groups, and links that only open

1. Click **Page 2 · 7 links**. It opens: 7 numbered addresses, `/pages/post/7/` … `/pages/post/12/` and
   `/pages/js/2/`. Open **Page 3**: post 7 is **not** there, though page 3 links to it too (a link is filed under
   the first page it was found on).
2. Click an address. It opens in a **new tab**. The demo window prints one `post` line, nothing else happens, and no
   run starts (the run page's table is unchanged).
3. Click **Open every page**: all 12 groups open. Click **Close every page**: all close.
4. While a scan is running, an open group stays open, and new links appear in it.

### 3. Several harvests, kept across a restart

1. Run a second scan in **Background** mode. A second links tab opens on it. The left list now has two entries,
   newest on top.
2. Click the older entry. The right side switches to it, all groups closed, and the address's `?harvest=` changes.
   Press F5: the same harvest is still shown.
3. Close Chrome entirely and start it again. Open the links page from the run page (link **links** next to **log**
   at the top). Both harvests are still there with the same counts.

(**Show more** appears only on a group with more than 200 links. The demo site has none, so it was checked with a
450-link test harvest in a browser preview: rows load 200 at a time, then *Show the last 56*.)

## S9: Filter, select, Delete, Clear (spec #4)

Setup as above. **Reload the extension first** (`chrome://extensions` → the **Pagination Controller** card → its
round reload arrow): Chrome reads the pages' files fresh from disk, but keeps running the old background script
until the extension is reloaded, and an old background can't delete. Then open the links page on a finished
**Real tab** harvest of pages 1–12 (84 links). If you have none, scan one as in S6.

The links page, right side, from the top: the site, a grey line, the bold summary, then a grey box (it stays at the
top while you scroll) with the **Filter** box, a row with the **select button**, a pill *None selected*, and the red
**Delete selected** button at the right, then a line **Open every page · Close every page** with **Clear this
harvest…** in red at the right, then the page groups.

### 1. Filter (spec #4)

1. Click in the **Filter** box (placeholder *Filter: part of the address, like /post/*) and type `/post/1`.
2. Expected, at once:
   - beside the box: *11 of 84 match* (`post/1/` and `post/10/` … `post/19/`);
   - the select button reads **Select the 11 matching**;
   - only 4 groups left, each opened by itself: **Page 1 · 1 of 7 links**, **Page 2 · 3 of 7 links**,
     **Page 3 · 6 of 7 links**, **Page 4 · 1 of 7 links**, with only those addresses in them.
3. Type `POST/1` (capitals): the same 11. Type `zzz`: *0 of 84 match*, *No link matches the filter.*, and the select
   button is greyed out.

### 2. The select button toggles

1. Filter `/post/1` again. Click **Select the 11 matching**. Expected: the pill turns blue and says *11 selected*;
   the button now reads **Unselect the 11 matching**; the red button reads **Delete 11 selected**; the 11 rows are
   ticked and highlighted in light blue.
2. Click **Unselect the 11 matching**: *None selected*, the button reads **Select the 11 matching** again.
3. Clear the filter (the small × at the right end of the box, or delete the text). The button reads **Select all 84**.
   Click it: *84 selected*, the button reads **Unselect all 84**. Click it again: *None selected*.
4. Click on an empty part of a row (to the right of the address, not on the address itself): its box ticks.
   Clicking the address itself still only opens it in a new tab.

### 3. Delete exactly those (spec #4)

1. Filter `/post/1`, click **Select the 11 matching** (*11 selected*).
2. Empty the filter. All 12 groups come back. The header boxes of Pages 1–4 show a dash (some of that page
   selected); the others are empty. Still *11 selected*.
3. Click **Delete 11 selected**. Chrome asks *Delete 11 selected links from this harvest? …*: click **OK**.
4. Expected: for a moment *Deleting 11 selected links…*, then a green line *Deleted 11 links.*; the summary says
   *73 links kept*; no `/post/1/` or `/post/1x/` address is left in any group; *None selected*; the button reads
   **Select all 73**.
5. If instead a red line says *The extension's background didn't take this request…*: the extension wasn't
   reloaded. Reload it as in the setup, reload the links page (F5), and do steps 1–3 again. Your selection stays
   after that red line, so nothing is lost.

### 4. Header boxes and Clear

1. Click the header box of a **closed** group (say **Page 9**, the little box left of its title): the group stays
   closed, *7 selected*. Open it: its 7 rows are ticked. Untick one row: the header box shows a dash, *6 selected*.
2. Click **clear selection** (beside the pill): *None selected*, and the link hides.
3. **Clear this harvest…** → Chrome asks *Clear this whole harvest of 127.0.0.1:8765 (73 links)? …* → **OK**. The
   harvest leaves the left list, the green line says *Cleared the harvest of 127.0.0.1:8765.*, and the next newest
   harvest (if any) is shown.

### 5. Delete during a scan, and Clear refused while scanning

Post 7 is linked from pages 2 and 3: deleting it between the two shows it doesn't come back.

1. Run page: pages `1-12`, **Real tab**, **Delay** `10000` (10 s between pages, time to act). Click **Scan**.
2. On the links page that opens, once **Page 2 · 7 links** appears (and before *3 of 12 pages read*): open
   **Page 2**, tick `http://127.0.0.1:8765/pages/post/7/`, click **Delete 1 selected** → **OK**.
3. While the scan is still going, click **Clear this harvest…** → **OK**: a red line says *This harvest's scan is
   still going: stop it first (run page, Stop).* and the harvest stays.
4. Let the scan finish. Expected: `/pages/post/7/` is in no group, though page 3 links to it; Page 2 has 6 links,
   Page 3 still 7; the summary says *83 links kept*.

## S10: Start a link run (spec #6)

Setup as above, plus the fake receiver:

1. `chrome://extensions`: reload **Pagination Controller** (its round arrow) and **Fake receiver (Pagination
   Controller, dev)**. If the fake receiver isn't there: **Load unpacked** →
   `…\extension-architecture-communication-c1fc7b\controller\dev\fake_receiver`. Its ID is always
   `emfbbknpnbdfpgemdjnlfcljbojgopdm` (its manifest fixes it).
2. Puzzle icon → **Fake receiver** → its popup: mode **ok**, *done after* **2** s. *Allowed controller ID*: the 32
   letters after `ID:` on the **Pagination Controller** card (not the fake receiver's own).
3. Run page, section **Connection**: *Receiver's extension ID* `emfbbknpnbdfpgemdjnlfcljbojgopdm` → **Save** →
   **Test**: it answers *Fake receiver 0.1.0*.
4. Run page, section **Rules**: **Delay** `1000`, **Tabs at once** `1`, **Tell HubDownload** ticked. Start links
   use the rules saved by your last **Start** or **Scan**, so press **Scan** once now with these rules (step 1 of
   S6 with **Real tab**, all 12 pages): that saves them and gives a fresh 84-link harvest.

### 1. Start the selected links (spec #6)

1. On the links page of that harvest, type `/post/4` in the **Filter** box: *11 of 84 match*. Click
   **Select the 11 matching**. A blue button appears at the right of the red one: **Start 11 links**.
2. Click **Start 11 links**. Expected:
   - a green line *Started a run of 11 links: follow it on the run page, which just opened.*;
   - a new tab **Pagination Controller: run** opens;
   - one background tab at a time opens and closes, 11 in all; the demo window prints 11 `post` lines,
     `/pages/post/4/` and `/pages/post/40/` … `/pages/post/49/`, in that order, and **no** `page` line.
3. On the run page, at the bottom, the **Run** title reads `127.0.0.1:8765 · links 2026…`; the grey line under the
   progress ends with *links from h-2026…*; the table lists the 11 links in that order, each address followed by
   *· from page n* (post 4 from page 1, posts 40–42 from page 7, 43–48 from page 8, 49 from page 9). After about
   35 s: *finished · 11 done*, each row **done** with *ok: fake receiver: done after 2 s*.
4. The fake receiver's popup, **Messages**: one `go` per link, 11 in all.
5. Back on the links page: the harvest still says *84 links kept* (Start deletes nothing), and the 11 are still
   selected.
6. Open the **log** page (link at the top of the run page). The same 11 rows show *· from page n* in the **Page**
   column.

### 2. One run at a time

1. Start a long run: on the links page, empty the **Filter** box, click **Select all 84**, then **Start 84 links**.
2. While it runs, click **Start 84 links** again: a red line *A run is already active: stop it first.*; nothing else
   opens.
3. Run page → **Stop**. The harvest still has 84 links.

### 3. The popup

1. Puzzle icon → **Pagination Controller**: the bottom links read **Run page · Links · Log**. Click **Links**: the
   links page opens in a new tab.
2. Start a scan (run page, **Subpage Scan** ticked, **Delay** `3000`, **Scan**) and open the popup while it runs: its
   bold line reads `127.0.0.1:8765 · scanning page 3 of 12 · 1 open · 2 done` (numbers vary). A page run's line has
   no *scanning*.

## S11: Final verification (v0.2, Checkpoint C)

**Result: all 9 criteria passed in Chrome on 2026-11-22 (Checkpoint C).**

Pagination Controller **0.2.0** (the card on `chrome://extensions` shows the version: reload it first). The spec's 9
success criteria ([`subpage_scan.md`](subpage_scan.md), *Success Criteria*). Automated: 2026-11-22, Windows 11,
Node 24, `node --test "src/extensions/pagination_controller/tests/*.test.js"`: 244 tests pass.

**Found and fixed in S11 (the 50,000-link check, run in Edge with the real extension):**
- Opening the links page on 50,000 links took **1.28 s**: the link log was read with a cursor, one event per link.
  It is now one `getAll` (`lib/link_db.js` `linksByPage`): **0.62 s** on a quiet machine, 1.07–1.15 s with other
  programs using a third of the CPU.
- **Open every page** on 100 closed groups took **1.29 s**: each group that opened re-ticked the boxes of every open
  group. Rows are now drawn with their boxes set, and opening a group touches only that group: **80 ms** (587 ms
  with all 50,000 selected).
- Emptying the filter after it had opened all 100 groups took **1.0 s** (20,000 rows redrawn). The groups the filter
  opened now close again when it is emptied, as they were before: **167 ms**.

### The criteria

| # | Criterion | Automated evidence | Manual evidence (Chrome) |
|---|---|---|---|
| 1 | **Real tab scan:** 84 kept, 7 removed, post 7 under Page 2 only, 12 tabs each closed | `harvest.test.js`; `queue_scan.test.js` *Real tab: open, load, readLinks…*; `background.test.js` *a Real tab scan reads each page… (spec #1, wiring)* | S6, 2026-11-22: passed (84 / 7) |
| 2 | **Background scan:** 72 kept, 7 removed, no tab, 12 `page` requests and no `post` | `html_links.test.js` (10 tests); `queue_scan.test.js` *Background: …*; `background.test.js` *a Background scan fetches each page… (spec #2, wiring)*, *404, not HTML, a network error and the timeout…* | S7, 2026-11-22: passed (72 / 7, no tab; page 13 *HTTP 404*) |
| 3 | **3-page rule:** pages 1–2 keep the nav links, 1–3 remove them; repeats on one page count once | `harvest.test.js` *a link on a 3rd distinct page…*, *repeats on one page count once…*, *the kept set depends only on which pages…*; `background.test.js` *pages 1-2 ticked of 1-12… (spec #3, wiring)* | S6, 2026-11-22: passed (pages 1–2 → 21 kept) |
| 4 | **Filter, select, Delete:** `/post/1` → *11 of 84*; select the matching, Delete removes exactly those, drawn or not | `link_view.test.js` (filter, select button, group box); `background.test.js` *Select all matching then Delete… (spec #4, 1,000 links)*, *a link deleted from the links page during a scan does not come back…* | S9, 2026-11-22: passed (after the stale-background fix) |
| 5 | **Survives restart:** Chrome closed mid-scan → `paused` with the note; scanned pages kept; Resume finishes; no deleted link back | `queue_scan.test.js` *Chrome restarting during a read…*; `background.test.js` *spec #5, wiring: Chrome closed mid-scan…*, *a worker Chrome stops mid-scan…*; `link_db.test.js` *reopening the database keeps everything* | 2026-11-22: passed ([check 5](#check-5-chrome-closed-during-a-scan)) |
| 6 | **Start:** the selected links run through the fake receiver in log order, each `done`, *from page n* in the log | `log.test.js` *a link run… keeps the page it was found on*; `background.test.js` *spec #6, wiring: Start runs the selected links…*, *Start is refused while a run or a scan is active…* | S10, 2026-11-22: passed (11 links, fake receiver *ok*) |
| 7 | **Size:** 50,000 links: the links page opens, filters and draws in under 1 s per action, and survives a restart | `background.test.js` *spec #7, unit: 50,000 links…* (read, filter, select each < 1 s; outlives the worker) | Edge, 2026-11-22 (real extension): open 0.62–1.15 s, filter 0.31 s, select 0.04 s, Select all 0.01–0.15 s, Open every page 0.08 s, empty filter 0.17 s; survived a browser restart. Chrome, 2026-11-22: passed ([check 7](#check-7-50000-links)) |
| 8 | **Never crawls:** a scan fetches or opens only its ticked pages; a link run opens only its selected links | `queue.test.js` *never crawls… (spec #11, logic)*; `background.test.js` *spec #6, wiring* (only the selected links, never one outside the harvest) | S6/S7 (12 `page` lines, no `post`) and S10 (11 `post` lines, no `page`), 2026-11-22; Chrome, 2026-11-22: passed ([check 8](#check-8-never-crawls)) |
| 9 | **v0.1's 11 criteria still pass** | every v0.1 test still passes (they are part of the 244) | 2026-11-22: passed ([check 9](#check-9-v01-still-works)) |

### Check 5: Chrome closed during a scan

1. Run page: Detect `http://127.0.0.1:8765/pages/`, all 12 pages, **Delay** `5000`, **Subpage Scan** ticked,
   **Real tab**. Click **Scan**. The links page opens.
2. When the links page's bold line says *Scanning: 3 of 12 pages read*, delete one link: open **Page 2**, tick
   `/pages/post/7/`, **Delete 1 selected** → **OK**.
3. Close Chrome entirely (the window's ×; if Chrome keeps running in the tray, right-click its tray icon → **Exit**).
4. Start Chrome again. Open the run page (puzzle icon → **Pagination Controller** → **Run page**). Expected: the run
   table says *paused*, with a note that Chrome was closed; the pages read before are **done**, the one open at
   the time is **interrupted**, the rest **queued**.
5. Open the links page (**links** at the top). The harvest's line on the left says `paused`; the pages already read
   are there, without `/pages/post/7/`.
6. Run page → **Resume**. The interrupted page opens again first. At the end: *finished*, all 12 **done**; the links
   page says *12 pages scanned · 83 links kept · 7 removed as repeated (on 3+ pages)*: post 7 did not come back
   from page 3.

### Check 7: 50,000 links

1. `chrome://extensions` → **Pagination Controller** card → **Inspect views: service worker** → tab **Console** →
   type `await seedHarvest()` and press Enter. After 10–20 s it answers `'h-seed-…'` (a made-up harvest of site
   `seed.test`: 50,000 links on 100 pages, one in ten with `/post/` in it).
2. Open the links page and click the new **seed.test** entry on the left. Expected, each within about a second:
   - the summary says *100 pages scanned · 50,000 links kept*, and 100 closed groups appear;
   - Filter `/post/`: *5,000 of 50,000 match*, every group opens with only its matches;
   - **Select the 5,000 matching** → *5,000 selected*; click it again → *None selected*;
   - empty the filter: the groups close again; **Select all 50,000**; **Open every page**; **Close every page**;
     **clear selection**.
   The bottom left says *The link log takes about …* (a few MB more than before).
3. Close Chrome entirely, start it again, open the links page: **seed.test** is still there with 50,000 links.
4. Click **Clear this harvest…** → **OK** to remove it.

### Check 8: Never crawls

Uses the demo site's window, which prints one line per `/pages/` request.

1. Before a scan, note the last line. Scan pages `2-4` (**Real tab**). Expected: exactly 3 new lines,
   `page …/pages/page/2/`, `/3/`, `/4/`, and no `post` line.
2. The same with **Background**: 3 new `page` lines, no `post`.
3. On the links page of that harvest, filter `/post/1`, **Select the … matching**, note the count N, **Start N
   links**. Expected: exactly N new lines, all `post`, each one of the selected addresses, no `page` line.

### Check 9: v0.1 still works

Run [`controller_manual_checks.md`](controller_manual_checks.md)'s *Check 8* (worker stopped mid-run) and *Check 9*
(Chrome closed during a run) on 0.2.0, with **Subpage Scan** unticked. Both should pass as they did on 0.1.0.
