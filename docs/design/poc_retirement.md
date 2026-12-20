# Retiring the proof-of-concept host (T24)

The POC was a Python native-messaging host (`native-host/host.py`, registered as `com.hubdownload.host`) that the
first extension called to download one file at a time. v1 replaced it with the Go engine (`hubdl serve`), the relay
(`hubdl native-host`, `com.hubdownload.relay`) and the extension in `src/extensions/media_sniffer/`. Nothing used the POC host after T23:
`src/extensions/media_sniffer/tests/manifest.test.js` fails if any extension file names it again.

It was removed on 2026-11-09, with the user's approval. Before removing it, every check of its test script,
`native-host/test_host.py`, was matched with an engine test that does the same job:

| POC check (`test_host.py`) | Go test |
|---|---|
| 1 connection: file identical | `src/desktop/internal/download/download_test.go` `TestRangeServer` |
| 4 connections: file identical | `src/desktop/internal/download/multi_test.go` `TestFourConnectionsAreFaster` (checks the file) |
| 4 connections: faster than 1 | `multi_test.go` `TestFourConnectionsAreFaster` (asks for 2.5×; the POC asked for 2×) |
| no Range, 4 connections asked: falls back to 1 | `multi_test.go` `TestFourConnectionsFallBackToOneWithoutRange` (**added in T24**: no test asked for 4 connections from such a server) and `download_test.go` `TestNoRangeServerReusesTheProbe` |
| every connection drops halfway once: parts resume, file identical | `multi_test.go` `TestFlakyServer` (and resends no more than 10 % extra), `dynamic_test.go` `TestFlakyWithSteals` |
| no browser headers: the server refuses with 403 | `src/desktop/cmd/hubdl/cookies_test.go` `TestNeedsBrowserCookies` (the 403 becomes "needs browser cookies") |
| one slow connection: file identical | `src/desktop/internal/download/dynamic_test.go` `TestUnevenDynamicBeatsFixed` (and the idle connections take over) |
| ledger: 5 done with their full size, 1 error | `src/desktop/internal/api/report_test.go` `TestReportJSON` (a done row with every byte, a failed row with its error) |
| ledger: a killed download shows as interrupted | `src/desktop/internal/scheduler/scheduler_test.go` `TestRestartResumes` ("killed"): v1 doesn't leave it interrupted, it resumes it |
| ledger: no cookie stored | `src/desktop/internal/scheduler/cookies_test.go` `TestLiveCookies` and `TestEmbeddedCookies` (no secret anywhere under the data folder), `src/desktop/internal/store/secret_test.go` `TestSecretsAreEncrypted` |
| clear: forgets the entries, keeps the files | `src/desktop/internal/scheduler/forget_test.go` `TestForgetKeepsFinishedFiles`, `src/desktop/internal/api/handlers_test.go` `TestDeleteKeepsFiles` |

Removed: `native-host/host.py`, `host.bat`, `test_host.py`, `install_host.ps1`, `uninstall_host.ps1`. They stay in
the git history (last in commit `ccf60c3`).

**Your machine may still have the POC registered with Chrome.** Its uninstall script is gone with the folder, so here
is what it did, to run from a Start-menu PowerShell (not from a sandboxed shell):

```powershell
Remove-Item -Recurse -ErrorAction SilentlyContinue 'HKCU:\Software\Google\Chrome\NativeMessagingHosts\com.hubdownload.host'
Remove-Item -Recurse -ErrorAction SilentlyContinue 'HKCU:\Software\Microsoft\Edge\NativeMessagingHosts\com.hubdownload.host'
```

The earlier manual checks still describe the POC: they are history.
