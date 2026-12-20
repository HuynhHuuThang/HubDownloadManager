# v1 verification (T25)

The spec's 12 success criteria ([`v1.md`](v1.md), *Success Criteria*), run on the final v1 code: engine `hubdl
0.1.0-dev` at commit `eca6e2c` and later, extension 0.11.1. Automated runs: 2026-11-09, on Windows 11, Go 1.27.3,
Node 24. The full gate (`go build`, `go vet`, `gofmt`, `go test ./...`), the race run (`go test -race ./...`) and the
189 extension tests pass.

**Found and fixed in this run:** `scheduler` `TestOneResolveAtATime` failed once in the plain run (it passed under
`-race`). The code was right: three pages are probed at once, and whichever fails first is resolved first, before
anything else waits. The test assumed that was always the first page. It now checks what the spec promises (one at a
time, each page once, the ones that waited oldest first); it passed 40 runs in a row, and a planted "newest first"
bug makes it fail.

## The criteria

| # | Criterion | Automated evidence (2026-11-09) | Manual evidence |
|---|---|---|---|
| 1 | **Bulk:** 500 items, all done and matching `expect`, report 500/500 | `cmd/hubdl` `TestAdd500WithWait`: 500 files in 6.1 s through the real binary, every size and SHA-256 checked, report 500/500 | |
| 2 | **Files at once / connections:** `--parallel 3` never more than 3 files; `--connections 4` never more than 4 per file | `cmd/hubdl` `TestCriterion2FilesAndConnections` (the server counts what it has in progress) | |
| 3 | **Rate cap / delay:** `--rpm 60` for 3 min, no 60 s window over 60; `--delay 500-2000` gaps ≥ 500 ms and ≤ 2000 ms + 50 ms while waiting | `scheduler` `TestRequestsPerMinute` (the full 3 minutes, simulated: the limiter's clock is faked), `TestDelayBetweenRequestStarts`; `cmd/hubdl` `TestCriterion3DelayAndRateCap` (the flags through the real binary, timed at the server) | |
| 4 | **Failures stay contained:** 10 of 100 fail with their status, `--wait` exits 1, `retry` fixes one | `cmd/hubdl` `TestCriterion4FailuresStayContained` | |
| 5 | **Resume:** flaky server gives identical files; engine killed mid-batch completes, ≤ 1.1× bytes | `download` `TestFlakyServer`; `cmd/hubdl` `TestCriterion5KillTheEngineMidBatch`: **1.008×** the bytes; `scheduler` `TestRestartResumes`: 1.016× | |
| 6 | **Speed:** 4 connections ≥ 2.5× faster than 1; dynamic ≥ 1.6× faster than fixed on the uneven server, identical | `download` `TestFourConnectionsAreFaster`: **3.7×**; `TestUnevenDynamicBeatsFixed`: **2.2×** (fixed 1.02 s, dynamic 0.46 s), file identical | |
| 7 | **Cookies:** a members-only video captured, exported without credentials, added with `hubdl add`: works with Chrome open, fails with "needs browser cookies" with it closed | `cmd/hubdl` `TestNeedsBrowserCookies` (the closed half); `scheduler` `TestLiveCookies` | T18 (2026-11-06, both halves), T22 (export); **final run below** |
| 8 | **No leaked secrets:** an export without the opt-in has no `Cookie`/`Authorization`; the log has no cookie values | `listformat` `TestExportStripsCredentialsByDefault`, `TestExportMatchesTheSharedFixtures`; extension `list_format.test.js`, `background.test.js` (export, log, import); `scheduler` `TestLiveCookies`, `TestEmbeddedCookies` (no secret anywhere under the data folder); `bridge` `TestLogHasNoBodies` | T18 step 3, T22 steps 2–3; **final run below** |
| 9 | **API safety:** missing or wrong token 401; wrong `Host` or any `Origin` 403 | `api` `TestTokenIsRequired`, `TestEmptyTokenNeverMatches`, `TestHostMustBeLoopbackWithOurPort`, `TestAnyOriginIsForbidden`, `TestEventsNeedTheToken`; and by hand with `curl` against a real engine in T24 (401, 403) | |
| 10 | **Extension:** log mode from 3 tabs survives a restart; review edits and deletes; the export passes `hubdl validate`; segments never listed; playlists tagged `v2` | extension `detect.test.js`, `log.test.js`, `review.test.js`, `background.test.js` (3 tabs, a restarted worker) | T17, T19 (3 tabs, restart), T21 (edits, deletes), T22 (validate); **final run below** |
| 11 | **Self-signed TLS:** fails by default; `--ca-cert` works; `--insecure` works and is marked in log and report; `--ca-cert` still rejects another certificate | `cmd/hubdl` `TestSelfSignedSites`; `download` `TestSelfSignedFailsByDefault`, `TestCACertTrustsOnlyThatCertificate`, `TestInsecureAcceptsAnyCertificate`; `scheduler` `TestInsecureBatchIsLoggedAfterARestart`; `api` `TestReportMarksTLSNotVerified` | |
| 12 | **Resolve in browser:** the demo page link downloads the video, identical, report shows page and file; without `--resolve` it fails as a web page; a page with no media comes forward, closing it fails "the tab was closed"; no cookie on disk | `scheduler` resolve tests, `api` `TestResolveThroughTheAPI` (a relay that answers) | T18c (2026-11-07); **final run below** |

## Final run of the Chrome criteria (7, 8, 10, 12)

Code changed after some of the passes above (T19–T24), so these are run once more on the final build. About 25 minutes.

**Before:** close Chrome, end every `hubdl.exe` in Task Manager, open Chrome, `chrome://extensions` → HubDownload →
**reload** (0.11.1). Start `python tests\demo_site\server.py`.

### 7. Cookies

1. Open <http://127.0.0.1:8765/>, play the video a second. Popup → **Log mode** on (so it's logged), then
   **Review log** → tick `demo.mp4` → **Export selected** (without credentials).
2. `bin\hubdl.exe add "<the exported file>" --wait`. **Pass:** done, and the file plays.
3. Close Chrome completely (no `chrome.exe` in Task Manager), wait 10 s, delete the downloaded file, run step 2 again.
   **Pass:** it fails with *needs browser cookies: open Chrome with HubDownload installed*.

### 8. No leaked secrets

```powershell
Select-String -Path "$env:USERPROFILE\Downloads\hubdownload-list-*.json" -Pattern 'Cookie|Authorization|letmein|demo-token'
Get-ChildItem "$env:LOCALAPPDATA\HubDownload" -Recurse -File | Select-String -Pattern 'letmein','demo-token' -List
```

**Pass:** both print nothing. (Delete any `…-with-credentials.json` export first: that one holds them on purpose.)

### 10. Extension

1. Open Chrome again. With log mode on, open in three tabs <http://127.0.0.1:8765/> (play it), <http://127.0.0.1:8765/stream/>
   and <http://127.0.0.1:8765/auth/>. **Pass:** the popup counts them; `/stream/` lists the playlist tagged **v2** and
   none of its `.ts` pieces.
2. Restart Chrome. **Pass:** the log is still there (re-capture needed for the token file).
3. **Review log:** rename one entry, delete another, reopen the page. **Pass:** both stuck.
4. **Export selected** for a few rows, then `bin\hubdl.exe validate "<that file>"`. **Pass:** `OK`.

### 12. Resolve in browser

1. `bin\hubdl.exe add-url http://127.0.0.1:8765/ --resolve browser --wait`. **Pass:** a background tab finds the video
   and closes; the file is identical to `tests\demo_site\demo.mp4`
   (`(Get-FileHash tests\demo_site\demo.mp4).Hash -eq (Get-FileHash "<the file>").Hash`); `bin\hubdl.exe report <batch> --csv`
   shows the page and the file.
2. The same without `--resolve`. **Pass:** fails with *the link is a web page*.
3. `bin\hubdl.exe add-url http://127.0.0.1:8765/nomedia/ --resolve browser --wait`. **Pass:** the tab comes to the front
   after about 30 s; closing it fails the job with *the tab was closed*.
4. The scan in **8** again: nothing.

## Results

| # | Final run | Date | Notes |
|---|---|---|---|
| 7 | pass | 2026-11-09 | the user: works with Chrome open, "needs browser cookies" with it closed |
| 8 | pass | 2026-11-09 | the user: both scans printed nothing |
| 10 | pass | 2026-11-09 | the user: 3 tabs, restart, edits and deletes, export validated |
| 12 | pass | 2026-11-09 | the user: identical file, web-page failure without `--resolve`, "the tab was closed" |

**All 12 criteria pass.** Must-fix items open: none.

**Released as v1.0.0** (2026-11-09): the release commit only sets the version strings to 1.0.0 (`hubdl version`,
the extension's manifest); the code is what was verified above.
