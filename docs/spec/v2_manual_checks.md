# v2 verification (T41)

v2's 10 success criteria ([`v2.md`](v2.md), *Success Criteria*) and v1's 12 ([`v1.md`](v1.md)), on the final v2
code: commit `661f427` on `app`, then the commit that records this file (the cookie reminder below), `hubdl
2.0.0-dev`, the app built from the same code, extension 1.4.0. Runs: 2026-11-21, Windows 11, Go 1.27.3, Node
24.22.2, ffmpeg 9.0.1.

**Result: v2 passes.** All 22 criteria pass: the tests and runs below, and your final run (parts A to E, with C5 to
C7 run again on the build with the cookie reminder). No must-fix item is open.

**The gate:** `go build`, `go vet` and `gofmt` are clean; `go test ./...` and `go test -race ./...` pass in all 14
packages; the 231 node tests (the extension's and the app pages') pass. Run again after the cookie reminder.

**Found in this run:**

- The repository has one untracked file, `tests\demo_site\bad.json` (the invalid list from T37's check). Go counts
  untracked files when it stamps a build, so every build says *uncommitted changes* although its code is exactly
  `661f427`. Settled: you chose to commit it, as the invalid list T37's guide makes.
- **Final run, C5 (fixed):** `demo.mp4` failed with *probe 127.0.0.1:8765: server answered 403 Forbidden*, and a
  second row with *no such host*. Neither was the engine's fault: the guide didn't say to reopen the demo page after
  C2's Chrome restart (the login cookie lasts only the session, so Chrome had none), and "one other row" let a
  `/many/` link to a made-up host in. Steps C4 and C5 now say so.
- **The bare 403 misled twice** (here and T26, step 6), so at your request a download that fails for want of the
  site's cookies now says so and what to do:
  - the error ends *Chrome has no cookie for this site* when Chrome is connected without one (file jobs and
    playlists); with Chrome closed it stays *needs browser cookies: open Chrome with HubDownload installed*;
  - either way the job records `openSite`, the page to open in Chrome (the item's `page`, else the file's site);
  - `hubdl add --wait` and `hubdl status` print *needs the site's cookies: open http://127.0.0.1:8765/ in Chrome
    (sign in if it asks), then: hubdl retry <id>*;
  - the app's Downloads window shows a box under the error with an **Open 127.0.0.1:8765 in Chrome** link, which
    opens the page in Chrome (a new tab, or Chrome starts with it): `POST /jobs/{id}/open-site`.

  Tests: `scheduler` `TestNoCookieInChrome`, `TestSiteToOpen`, `TestStreamNoCookieInChrome`, `TestNoBrowser`; `api`
  `TestOpenSiteOpensTheJobsPage`, `TestWebAddress`; `cli` `TestSiteReminders`; `hubdl` `TestNeedsBrowserCookies`;
  the app's `TestDownloadsLoadAndAct`, `TestActRefusesWhatNoButtonAsks`; node `the site to open for cookies`.
  28 planted bugs, all caught. The window was checked in a page stub (light and dark; the link's click, and its
  message when Chrome can't be found).
- **One unexplained failure:** in the first full race run after this change, `internal/api` failed once. Its output
  was cut off, and 11 more race runs (4 of the package alone, 4 under load, 2 full, 1 of the new tests ×3)
  all passed. Not reproduced; noted in case it shows again.

Nothing else failed.

## How each criterion was checked

Three kinds of evidence:
- **Tests:** automated, in the gate above. Numbers are from a `-v` run on 2026-11-21.
- **Runs (2026-11-21):** the final build, driven from a terminal against the demo site. A scratch engine with its own
  data and download folders (`HUBDL_DIR`), so nothing of yours was touched.
- **Manual:** the task checks you passed earlier in v2, and the final run below, which needs your Chrome and your
  Windows session.

### v2's criteria

| # | Criterion | Tests | Runs (2026-11-21) | Manual |
|---|---|---|---|---|
| 1 | **HLS:** the demo HLS video, from `hubdl add-url` and the popup, is one 1080p `.mp4` with audio, within 1 s of `demo.mp4`, plays and seeks | `scheduler` `TestHLSStreamJob`; `stream` `TestBestChoosesTheHighestQuality`, `TestRealJoin`, `TestRealJoinNeverGoesToTheNetwork` | `hubdl add-url …/streams/hls/master.m3u8 --wait`: h264 **1920×1080** + aac, **60.02 s** (`demo.mp4`: 60.00 s); ffmpeg decodes from 0:45 with no error | T32 (popup); **final run, A** |
| 2 | **DASH:** the same with the demo DASH manifest | `scheduler` `TestDASHStreamJob`; `stream` `TestMPDRepresentations`, `TestTemplateWithTimeline` | `…/streams/dash/manifest.mpd`: h264 **1920×1080** + aac, **60.00 s**; decodes from 0:45 | T32; **final run, A** |
| 3 | **Refusals:** live fails *"live stream…"*, DRM fails *"DRM-protected…"*; nothing downloads | `stream` `TestLiveAndDRMAreRefused`, `TestDASHLiveAndDRMAreRefused`, `TestAES128Keys` | `…/streams/live/index.m3u8`: *live stream: v2 downloads finished videos only*; `…/streams/drm/manifest.mpd`: *DRM-protected stream: not downloadable*; both at 0 B, no file written | T32 |
| 4 | **Stream resume:** the engine killed mid-stream, then the file completes, ≤ 1.1× the pieces' bytes | `cmd/hubdl` `TestCriterion4KillTheEngineMidStream`: **1.000×**, and the file plays 12.03 s with video and audio; `scheduler` `TestStreamRestartResumes`: 1.06× | | T29 |
| 5 | **No ffmpeg:** a stream job fails with the install message; files in the batch finish | `cmd/hubdl` `TestCriterion5NoFFmpeg`; `scheduler` `TestNoFFmpeg`; `stream` `TestJoinWithoutFFmpeg` | An engine started with both ffmpeg folders off `PATH`: `/health` says not found; a batch of the HLS demo and a plain file: the stream fails *"stream jobs need ffmpeg: install it with `winget install ffmpeg`, or set its path in Settings"* at 0 B, and the file is **done** | T30 |
| 6 | **Speed limit:** at 2 MB/s, 30 s average 2 MB/s ± 5% over any connections and batches; `off` restores full speed within a second | `ratelimit` `TestThirtySecondsAtTwoMBPerSecond`: 2.0031 MB/s with 4 readers; `scheduler` `TestSpeedLimitHoldsAcrossEverything`: **1.978 MiB/s** across 2 batches and 5 jobs; `TestSpeedLimitOffAppliesAtOnce`: the rest in 59 ms | `hubdl limit 2`, then 4 streams in 2 batches at 4 connections: **1.970 MiB/s** over 59 s; every 30 s window (55 of them) between **1.922** and **2.010**. At 1 MiB/s, then `hubdl limit off`: about 7 MiB/s (the demo server's own pace) **0.36 s** later | T33 |
| 7 | **The app:** starts with Windows into the tray; closing keeps downloads going; Exit asks, stops the engine, quits; notifications for finished and failed | `cmd/hubdownload` `TestStopStopsTheEngineForGood`, `TestExitQuestion`, `TestTrayOnly`, `TestNotify*`, `TestWatcher`, `TestStartWithWindows*`, `TestRunValue`, `TestFirstClose` | | T26 (window, tray, Exit), T38 (sign-in, notifications); **final run, B** |
| 8 | **Downloads window:** 20 parallel jobs live without lag; history survives a restart; Pause, Resume, Cancel, Retry, Show in folder | `cmd/hubdownload` `TestDownloadsLoadAndAct`, `TestClearHistoryKeepsFilesAndRunningBatches`, `TestForwarder*`; app pages' `history.test.js` and the shared `downloads.test.js` | | T36; **final run, B** |
| 9 | **Review log:** log mode fills the app's log; edits, deletes, import, export (`hubdl validate` passes it), Download selected; v1's log moves over; no cookie, token or AES key on disk (scan) | `api` `TestLogRoutes`, `TestLogImportAndExport`, `TestLogTokensComeFromChrome`, `TestLogDownload` (each scans the data folder for the secrets it used); `cmd/hubdl` `TestEncryptedStreamJoinsLikeTheClearOne` (the AES key is nowhere on disk); `scheduler` `TestAES128Stream`, `TestLiveCookies`, `TestEmbeddedCookies` (scans); extension `background.test.js` (*v1's log moves to the engine…*); `cmd/hubdownload` `TestReview*` | `hubdl log export -o my-list.json` then `hubdl validate my-list.json`: *OK: 2 items, 0 errors* (T40) | T35, T37; **final run, C** |
| 10 | **From Chrome:** the popup's *All downloads* and *Review log* open the app, starting it; Settings sets the speed limit and the ffmpeg path | `api` `TestUIShow`, `TestUIShowRefuses`, `TestUISettings`; `bridge` `TestUIShowPassesThrough`, `TestForwardingOpenSettings`; `cmd/hubdl` `TestRelayStarter`, `TestAppStarter`; extension `background.test.js`, `settings_form.test.js` | | T30, T33 (Settings), T39 (popup, starting the app); **final run, C** |

### v1's criteria, again

v2 changed what two of them say: playlists are no longer tagged `v2` and refused; they are tagged HLS or DASH and
download (v2 contract 9, so criterion 10's last clause now reads *playlists are tagged HLS or DASH*). And review edits
happen in the app's Review log (T37). The waiting time of criterion 12 is 15 s now (T38, *Decided* 6).

| # | Criterion | Tests (2026-11-21) | Manual |
|---|---|---|---|
| 1 | **Bulk:** 500 items done, matching `expect`, report 500/500 | `cmd/hubdl` `TestAdd500WithWait`: 500 files in **5.0 s**, every size and SHA-256 checked | |
| 2 | **Files at once / connections** | `cmd/hubdl` `TestCriterion2FilesAndConnections` | |
| 3 | **Rate cap / delay** | `scheduler` `TestRequestsPerMinute`, `TestDelayBetweenRequestStarts`; `cmd/hubdl` `TestCriterion3DelayAndRateCap` | |
| 4 | **Failures stay contained** | `cmd/hubdl` `TestCriterion4FailuresStayContained` | |
| 5 | **Resume:** flaky server, identical files; engine killed mid-batch ≤ 1.1× | `download` `TestFlakyServer`; `cmd/hubdl` `TestCriterion5KillTheEngineMidBatch`: **1.003×**; `scheduler` `TestRestartResumes`: 1.016× | |
| 6 | **Speed:** 4 connections ≥ 2.5× faster than 1; dynamic ≥ 1.6× faster than fixed | `download` `TestFourConnectionsAreFaster`: **3.8×**; `TestUnevenDynamicBeatsFixed`: **2.2×** (fixed 1.03 s, dynamic 0.46 s) | |
| 7 | **Cookies:** a members-only video exported without credentials and added: works with Chrome open, *needs browser cookies* with it closed | `cmd/hubdl` `TestCookiesThroughTheRelay`, `TestNeedsBrowserCookies`; `scheduler` `TestLiveCookies`, `TestNoBrowser` | v1's final run; **final run, C** |
| 8 | **No leaked secrets:** an export without the opt-in has no `Cookie`/`Authorization`; no cookie in the logs | `listformat` `TestExportStripsCredentialsByDefault`; `api` `TestLogImportAndExport`; `cmd/hubdl` `TestLogExportCommand`; `bridge` `TestLogHasNoBodies`; the scans of criterion 9 above | **final run, C and E** |
| 9 | **API safety:** missing or wrong token 401; wrong `Host` or any `Origin` 403 | `api` `TestTokenIsRequired`, `TestEmptyTokenNeverMatches`, `TestHostMustBeLoopbackWithOurPort`, `TestAnyOriginIsForbidden` | Run 2026-11-21 against the final engine with `curl.exe`: no token **401**, wrong token **401**, right token 200, `Origin` **403**, `Host: evil.example` **403** |
| 10 | **Extension:** log mode from 3 tabs survives a restart; edits and deletes; the export passes `hubdl validate`; segments never listed; playlists tagged | extension `detect.test.js`, `log.test.js`, `log_sender.test.js`, `background.test.js` | T35, T37; **final run, C** |
| 11 | **Self-signed TLS** | `cmd/hubdl` `TestSelfSignedSites`; `download` `TestSelfSignedFailsByDefault`, `TestCACertTrustsOnlyThatCertificate`, `TestInsecureAcceptsAnyCertificate`; `api` `TestReportMarksTLSNotVerified` | |
| 12 | **Resolve in browser** | `scheduler` resolve tests (`TestResolveDownloadsTheFoundFile` scans for the cookie); `api` `TestResolveThroughTheAPI` | T18c; **final run, D** |

## Final run (you)

What needs your Chrome, the app and your Windows session, once more on the final build. About 45 minutes. Each part
names the criteria it covers. Everything runs from the worktree folder
`D:\Code\HubDownloadManager`, in a PowerShell opened from the Start menu.

### Before

1. Tray icon → **Exit**, and close Chrome completely (every window).
2. Rebuild both programs from the final code:

   ```powershell
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   .\bin\hubdl.exe version
   ```

   **Pass:** `hubdl 2.0.0-dev (661f427, …)`. (*uncommitted changes* is there only because of `tests\demo_site\bad.json`.)
3. Start the demo site in its own PowerShell: `python tests\demo_site\server.py`.
4. Start Chrome. **Pass:** HubDownload's tray icon appears within about 10 seconds (Chrome started it).
5. `chrome://extensions` → reload **HubDownload** → it says **1.4.0**.
6. Open <http://127.0.0.1:8765/> once (the demo login cookie).

### A. Streams from Chrome (v2 1, 2)

1. Open <http://127.0.0.1:8765/hls/> and play the video a second. Open the popup.

   **Pass:** the list has **one** entry for the playlist (`master.m3u8`) tagged **HLS**, with a **Download** button,
   and no `.ts` segment anywhere in the list.
2. Click **Download**, then **All downloads**. **Pass:** in the app the job shows *… of … pieces*, then *joining*,
   then *done*; a notification says *Download finished*.
3. In the job, **Show in folder**, and open the `.mp4` with Windows' **Media Player**. **Pass:** it plays with sound,
   in 1080p (Media Player's file info, or the window's sharpness); drag the position to about 0:45: it plays from
   there. Its length is 1:00.
4. The same with <http://127.0.0.1:8765/dash/>: the popup's entry is tagged **DASH**, and the file passes step 3.

### B. The app (v2 7, 8)

1. Run `.\bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 20 --name "Twenty at once"`, and watch the app's
   **Downloads** page. **Pass:** the 20 files move together, smoothly, while you scroll and fold the batch; the status
   line counts them.
2. While they run, on one file: **Pause** (it says *paused*), **Resume** (it goes on), and on another **Cancel** (it
   says *canceled*), then **Retry** on that one (it downloads again).
3. Close the window with **X**. **Pass:** the tray tooltip still says *HubDownload: N downloading, …*; a notification
   says *Download finished* when the batch ends.
4. Open the window from the tray. On a finished file, **Show in folder**. **Pass:** Explorer opens with that file
   selected.
5. Run `.\bin\hubdl.exe add tests\demo_site\one_bad.json --name "One bad"`. **Pass:** *Download finished with failures*,
   *One bad: 1 done, 1 failed*; clicking it shows that batch.
6. Start `.\bin\hubdl.exe add tests\demo_site\slow_one.json` and, while it downloads, tray → **Exit**. **Pass:** it asks
   *1 download is still on the way…*; **Exit** closes the app, and `Get-Process hubdl, hubdownload` shows no engine
   (Chrome's relay may still be there as `hubdl`; it is the one started with `native-host`, and ends with Chrome).
7. Start `.\bin\hubdownload.exe`. **Pass:** **History** (the filter) lists today's batches with their files; the slow
   one continues from where it was and finishes.
8. Start with Windows passed at T38 (sign out and in). Its code hasn't changed since.

### C. The review log and Chrome (v2 9, 10; v1 7, 8, 10)

1. In the popup, tick **Log mode**. Open three tabs: <http://127.0.0.1:8765/>, <http://127.0.0.1:8765/many/> (then
   **Scan page** in the popup) and <http://127.0.0.1:8765/auth/>.

   **Pass:** the app's **Review log** (popup → **Review log**) fills while you do it, live.
2. Close Chrome completely and start it again. **Pass:** the Review log still has every entry.
3. In the Review log, name a file and give it a folder; delete two rows (it asks first). **Pass:** both stick
   (`.\bin\hubdl.exe log` shows them).
4. Tick only the `videos/demo.mp4` row (*Members-only video*, from the `/` tab), **Export selected** without *Include
   credentials*, and save it as `final-list.json` in your Downloads folder. (Leave the other rows out: the `/many/`
   links point to made-up hosts such as `cdn-b.example`, so they never download, and `/auth/`'s file needs the token
   a plain export leaves out.) Then:

   ```powershell
   .\bin\hubdl.exe validate "$env:USERPROFILE\Downloads\final-list.json"
   Select-String -Path "$env:USERPROFILE\Downloads\final-list.json" -Pattern "Cookie|Authorization|letmein|demo-token"
   ```

   **Pass:** *0 errors*, and `Select-String` prints nothing.
5. **The cookie reminder.** First make sure the engine is the new build: tray → **Exit**, then start
   `.\bin\hubdownload.exe`: it starts the rebuilt engine (the one running now dates from before the rebuild). Chrome
   can stay open, and its relay needs no restart. Don't open the demo page yet: since
   step 2's restart, Chrome has no demo cookie. Run:

   ```powershell
   .\bin\hubdl.exe add "$env:USERPROFILE\Downloads\final-list.json" --wait
   ```

   **Pass:** exit 1. The `demo.mp4` line ends *server answered 403 Forbidden: Chrome has no cookie for this site*,
   and under it: *needs the site's cookies: open http://127.0.0.1:8765/ in Chrome (sign in if it asks), then:
   hubdl retry <the batch id>*. `.\bin\hubdl.exe status <the batch id>` ends with the same line.
6. In the app's **Downloads** window (tray icon → open the window), click **All**, then the newest batch's ▸ to
   expand it. **Pass:** the `demo.mp4` row has the red error and, under it, a grey box: *This file needs the site's
   cookies. **Open 127.0.0.1:8765 in Chrome**, sign in if it asks, then click Retry.* Click the blue underlined
   link. **Pass:** Chrome shows a new tab on the demo page (*Members-only video*). Then click the row's **Retry**.
   **Pass:** the row turns *done*, and the box is gone.
7. Close Chrome completely, then run step 5's line again. **Pass:** `demo.mp4` fails with *needs browser cookies:
   open Chrome with HubDownload installed (…403 Forbidden)*, and the same *needs the site's cookies: open
   http://127.0.0.1:8765/ in Chrome…* line follows. In the Downloads window, the new batch's `demo.mp4` row has the
   box: click its link. **Pass:** Chrome starts on the demo page, and the status line's Chrome badge turns
   *Chrome connected*. **Retry** the row: it turns *done*.
8. **Import JSON…** in the Review log: `tests\demo_site\demo_list_20.json`. Then filter `demo.mp4?n=1`, tick the rows, and
   **Download selected** with the dialog's defaults. **Pass:** a batch is added, and it finishes.
9. In the app, **Settings ↗**. In Chrome's Settings page, set **Speed limit** to `1` and **Save**. **Pass:** the
   app's status line says *speed limit 1.0 MB/s* within a few seconds. Set it empty again and **Save**.
10. On the same page, the ffmpeg line says *Found: ffmpeg 9.0.1…*. Type `C:\nowhere\ffmpeg.exe` as **ffmpeg path**,
   **Save**: it says *Not found: stream downloads (HLS, DASH) need it…*. Empty it, **Save**: *Found* again.
11. Tray → **Exit**. In the popup, click **All downloads**. **Pass:** the app starts and opens on **Downloads**.

### D. Resolve in browser (v1 12)

1. `.\bin\hubdl.exe add-url http://127.0.0.1:8765/ --resolve browser --wait`. **Pass:** a background tab opens the
   page, closes, and the batch is done. Then compare the file with the original:

   ```powershell
   (Get-FileHash tests\demo_site\demo.mp4).Hash -eq (Get-FileHash "<the file it names>").Hash
   ```

   **Pass:** `True`. `.\bin\hubdl.exe report <batch-id>` shows the page and the file.
2. `.\bin\hubdl.exe add-url http://127.0.0.1:8765/ --wait`. **Pass:** it fails with *the link is a web page*.
3. `.\bin\hubdl.exe add-url http://127.0.0.1:8765/nomedia/ --resolve browser`. **Pass:** after about 15 s its tab comes
   to the front; close it: the job fails with *the tab was closed*.

### E. No secret on disk (v1 8, v2 9)

```powershell
Select-String -Path "$env:LOCALAPPDATA\HubDownload\*", "$env:LOCALAPPDATA\HubDownload\*\*" -Pattern "letmein", "demo-token-123" -List
```

**Pass:** nothing printed. (`letmein` is the demo site's login cookie, `demo-token-123` the `/auth/` page's token.)

Tell me which step failed, if any, with what you saw.

**Result (2026-11-21):** you reported every step passed. C5 failed the first time (a gap in this guide, see *Found
in this run*); C5 to C7 were rewritten for the cookie reminder and passed on the rebuilt engine and app.

## Before tagging v2.0.0

- The final run above passes. **Done.**
- `tests\demo_site\bad.json`: committed, so a build from a clean checkout carries no *uncommitted changes*. **Done.**
- Then, only when you say so: tag `v2.0.0` on that commit, and push the tag.
