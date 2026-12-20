# HubDownload as the controller's receiver: the Chrome checks (I5)

> Written before the pages were redesigned (2026-12-12). The names have changed since: see the table in
> [`docs/manual/controller_redesign.md`](../manual/controller_redesign.md).

The success criteria of [`integration.md`](integration.md) in real Chrome: the Pagination Controller drives
HubDownload over `hubdl-pages` v1 on the demo site's `/pages/` listing. Extension
1.5.0. Your HubDownload app and engine (2.0.0) stay as they are: nothing in the engine changed.

**Automated evidence (2026-11-21):** controller 161 tests, extension 259 tests, `go test ./...` all pass. Planted bugs:
32/32 in the receiver (`pages.test.js`), 12/12 in the wiring (`background.test.js`), 12/12 in the Settings section.
Against a real scratch engine and the demo site, the receiver queued page 1 (2 files), page 2 (1 file, 1 already
queued in this run), reported page 7 as *nothing*, found a batch again by its name, and all 3 files downloaded.

Each check says what to press, what **not** to press, and what you should see. Note anything different.

> **After 2.1.0 (extension 1.6.0):** the Pagination Controller section is on the HubDownload **app's** Settings page,
> not at `chrome-extension://HUB-ID/settings.html` (that page is gone). In step 5 below, open the app's window and
> click **Settings** in its header instead; *This extension's ID* is called *HubDownload's extension ID* there. The
> checks themselves are unchanged. These results were recorded with 1.5.0.

## Before

### B1. Find the folder Chrome loads HubDownload from
1. Open `chrome://extensions`. **Developer mode** (top right) must be on.
2. Find the card **HubDownload Media Sniffer** (not *Pagination Controller*, not *Fake receiver*). Click **Details**.
3. Find the line **Source** (it says *Unpacked extension* and *Loaded from:* a folder). Note the folder.
   Expected: `D:\Code\HubDownloadManager\extension`.
   **If it is another folder, stop here and note the folder:** the next step would then change the wrong one.
4. On the same Details page, note the **ID** (32 letters). This guide calls it **HUB-ID**.

### B2. Put this branch's code in that folder, for the check only
In a PowerShell window (any; this is git, not the registry):

```powershell
git -C D:\Code\HubDownloadManager switch --detach <branch under test>
```

This leaves the `app` branch untouched: the folder just shows this branch's files until you switch back (see
*After*). Keeping the same folder keeps HUB-ID, so the relay you installed still accepts HubDownload.

### B3. Reload and start
1. In `chrome://extensions`, on the **HubDownload Media Sniffer** card, click the round **reload** arrow. The card
   should now say **1.5.0**.
2. On the **Pagination Controller** card, click its reload arrow too. Note its **ID**: this guide calls it **CTRL-ID**.
   (The *Fake receiver* card has the ID `dphnnhclgbkfjpphnfnojfbmnbemhjbk`: don't use that one.)
3. Stop any demo site that is running (Ctrl+C in its window), then start it from the folder above:
   ```powershell
   python D:\Code\HubDownloadManager\tests\demo_site\server.py
   ```
   Leave its window where you can see it: it prints every `/pages/` and `/pagemedia/` request.
4. Make sure the HubDownload app runs (its tray icon). Open its **Downloads** window: HubDownload's popup →
   **All downloads**.
5. Open HubDownload's Settings page: type `chrome-extension://HUB-ID/settings.html` in the address bar (with your
   HUB-ID). Scroll to the bottom: the section **Pagination Controller**. Keep this tab open for every check.
   - **This extension's ID** should show HUB-ID.
   - **Allowed controllers** should be empty, **Wait after a page loads, s** should say `2`.
6. Open the controller's run page: the **Pagination Controller** icon → **Open the run page** (or its **Run page**
   link).
7. **Close any DevTools window** for either extension's service worker: an open DevTools window keeps a worker
   running, which spoils check 4.

## Check 3: a controller that isn't allowed is told its ID

1. On the run page, under **Connection**, paste HUB-ID into **Receiver's extension ID (HubDownload's, or the fake
   receiver's)**. Press **Save**, then **Test**.
   **Expected:** *No receiver: the receiver refused: not_allowed: CTRL-ID isn't an allowed controller: add its ID in
   HubDownload's Settings, under Pagination Controller.* (with the controller's real ID in place of CTRL-ID).
2. On HubDownload's Settings tab, **Recent activity** shows a row: way `in`, the controller column showing **the full
   CTRL-ID**, message `hello`, answer `not_allowed` in red.
3. Paste CTRL-ID into **Allowed controllers** (one line). Press the section's **Save** (the one under *Wait after a
   page loads*, not the Save of the download settings above it).
   **Expected:** *Saved. HubDownload answers this controller.*
4. Back on the run page, press **Test** again.
   **Expected:** *Connected: HubDownload Media Sniffer 1.5.0, protocol version 1.*

## Check 1: the whole listing, one page at a time

1. On the run page, **Find the pages**: put `http://127.0.0.1:8765/pages/` in **Detect from an address** and press
   **Detect**. Expected template `http://127.0.0.1:8765/pages/page/{n}/`, pages 1 to 12.
2. **Pick the pages:** press **All** (pages `1-12`).
3. **Rules:** Delay **1000** ms, Tabs at once **1**, **Tell HubDownload** ticked. Leave the rest as it is (ask after 30 s
   of silence, every 10 s, 3 times; give a page up after 20 min).
4. Note the time, then press **Start**. It takes about 40 seconds.
5. **Expected on the run page:** the run line ends `finished · 12 done`. In the table, every row's state is `done`,
   and the **Result** column says:
   - page 1: `ok: 2 files queued`
   - pages 2–6 and 8–12: `ok: 1 file queued, 1 already queued in this run`
   - page 7: `nothing: no media on this page`

   Each page's tab opened in the background and closed again; no page tab is left open.
6. **Expected in the demo site's window** (after the time you noted): one `200  page` line for each page, and
   `200  pagemedia  /pagemedia/page-N.mp4` for N = 1–6 and 8–12, plus `/pagemedia/common.mp4` **once**. No
   `/pagemedia/page-7.mp4`.
7. **Expected in the app's Downloads window:** 11 new batches named like `127.0.0.1 page 1/12 · 20261121-… p1`
   (no batch for page 7), all finished; 12 files in your download folder (`page-1.mp4` … `page-12.mp4` without 7,
   and `common.mp4`).
8. **Expected in Recent activity** (Settings tab): for each page an `in go pN (N/12)` row answered `ok`, `out progress`
   rows (`looking for media`, `sending … to the engine`), and an `out done` row answered `ok`.

## Check 2: three tabs at once, never busy

1. Same as check 1, but **Tabs at once 3**. Press **Start**.
2. **Expected:** `finished · 12 done`; no row says `declined`. One page says `ok: 2 files queued` (whichever took
   `common.mp4` first), page 7 says `nothing: no media on this page`, the others `ok: 1 file queued, 1 already queued
   in this run`. At most 3 page tabs were open at any time.

This is a new run, so `common.mp4` is queued once more (the engine names the second copy itself). That is expected:
the "once" rule is per run.

## Check 4: HubDownload's worker stopped mid-page

1. On the Settings tab, set **Wait after a page loads, s** to **30**, press the section's **Save**.
2. Find HubDownload's worker, before starting: open `chrome://serviceworker-internals` in a new tab, press **Ctrl+F**
   and paste HUB-ID. The right entry has `Scope: chrome-extension://HUB-ID/`. Its buttons are **Stop**, **Inspect**,
   **Unregister** and **Start**: you will press only **Stop**. (**Unregister** would remove the worker until you
   reload the extension.)
3. On the run page: **Pick the pages** `2-3`, Tabs at once **1**, the other rules as in check 1. Note the time. Press
   **Start**.
4. As soon as page 2's row says `waiting` (HubDownload is in its 30-second wait), go to the
   `chrome://serviceworker-internals` tab and press **Stop** on HubDownload's entry. *Running status* turns `STOPPED`.
5. Wait. Chrome starts the worker again when the next message or web request comes (at the latest when the
   controller asks `status` after 30 s of silence). HubDownload then starts that page over.
6. **Expected:** `finished · 2 done`; page 2 (the run's first page) `ok: 2 files queued`, page 3 `ok: 1 file queued,
   1 already queued in this run`. In the demo window, `/pagemedia/page-2.mp4` and `/pagemedia/page-3.mp4` **once each** after the time
   you noted. In the Downloads window, exactly one batch for page 2 and one for page 3. Page 2 took longer (about a
   minute), but was not timed out.

## Check 5: Stop in the controller cancels the page

1. The wait is still **30** s. On the run page: **Pick the pages** `4-5`, Tabs at once **1**. Note the time. Press
   **Start**.
2. While page 4's row says `waiting`, press **Stop** on the run page (not *Pause*).
3. **Expected:**
   - Recent activity (Settings tab): an `in cancel p1` row answered `ok` (page ids count the run's own pages, so
     page 4 is `p1`), and **no** `out done` row for `p1` after it.
   - The demo window: **no** `/pagemedia/page-4.mp4` request after the time you noted.
   - The Downloads window: no batch for page 4.

## Check 6: HubDownload is never silent

1. Set **Wait after a page loads, s** to **60**, press the section's **Save**.
2. On the run page: **Pick the pages** `6`, Tabs at once **1**, and **Ask how it's going after 10 s of silence, every
   2 s, 3 times**. Leave *Give a page up after* at 20 min. Press **Start**.
3. A receiver that said nothing would be `timed out` 16 s after `go` (the controller's own check 5). HubDownload sends
   `progress` every 10 s and answers `status` with `working`.
4. **Expected:** page 6 is **not** timed out; after about a minute it ends `done`, `ok: 2 files queued` (a new run).
   Recent activity shows `out progress p1 (1/1)` rows about 10 s apart, and maybe `in status p1` rows answered
   `ok · working`.

A page the controller gives up on (*Give a page up after*) gets the same `cancel` as Stop, with the reason `timeout`;
HubDownload treats both alike (check 5, and `pages.test.js`).

## Check 8: the rest of HubDownload works as before

1. Open `http://127.0.0.1:8765/` (it sets the demo's login cookie) and let the video start.
2. HubDownload's popup lists `demo.mp4`. Press its **Download**.
3. **Expected:** the popup says *Added to HubDownload*, and the app's Downloads window shows the batch finishing.
   **Scan page** in the popup still works on `http://127.0.0.1:8765/preload/` (it finds the `<video preload="none">`).

## After

1. Set **Wait after a page loads, s** back to **2** and press the section's **Save**.
2. Keep the run page's table for each check (or say "passed"), and anything that looked different.
3. Leave `reload-skills-1eddf3` on this branch until merging is decided. To go back to `app` later:
   ```powershell
   git -C D:\Code\HubDownloadManager switch app
   ```
   then reload HubDownload in `chrome://extensions` (it goes back to 1.4.0, without the receiver).

## Results

| Check | Date | Result | Notes |
|---|---|---|---|
| 3 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 1 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 2 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 4 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 5 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 6 | 2026-12-11 | Passed | Reported by the user: all checks passed |
| 8 | 2026-12-11 | Passed | Reported by the user: all checks passed |
