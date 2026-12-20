# Manual check: T18c, resolve in browser

What only a real Chrome can show: a link to a **web page** (not to the video itself) is handed to Chrome, which opens
it in a muted background tab, catches the video the page plays, closes the tab, and the engine downloads that video
(spec success criterion 12). Also: a page with nothing to play brings its tab to the front and waits for you, a
pretend bot check waits until you pass it, and pausing the job closes the tab. Takes about 20 minutes.

HubDownload never clicks, types or submits anything on these pages. Where a page needs a person, you do it.

## 0. Before you start: run the new hubdl

`bin\hubdl.exe` was rebuilt for T18c, but the old one is probably still running.

1. Close Chrome.
2. Task Manager → **Details** → end every `hubdl.exe` (the engine `hubdl.exe serve …` and any relay).
3. `bin\hubdl.exe version` prints `hubdl 0.1.0-dev`.

Nothing needs installing again: the registration from T15 points at this same `bin\hubdl.exe`.

## 1. Reload

Open Chrome. `chrome://extensions` → HubDownload → **reload**. The version reads **0.6.0**.

**Pass:** no **Errors** button on the card. Start the demo site in its own terminal and leave it running:

```powershell
python tests\demo_site\server.py
```

## 2. A page link downloads its video (criterion 12)

Delete `%USERPROFILE%\Downloads\HubDownload\demo.mp4` if a check before left it there. With Chrome open:

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/ --resolve browser --wait
```

**Pass:**
- A new tab opens **in the background** (your current tab stays in front), shows the members-only page, and
  closes by itself within about 5 seconds. Its speaker icon shows it muted, if you catch it.
  Chrome may hold back video in a tab nobody has looked at yet. Then the tab comes to the front after 30 seconds
  instead, and closes a few seconds later. Both count as a pass, but **note which one you saw**: the second
  means every resolve waits 30 s, and is worth fixing.
- The command ends with the job done, and `%USERPROFILE%\Downloads\HubDownload\demo.mp4` exists.
- The two files are the same:

  ```powershell
  (Get-FileHash tests\demo_site\demo.mp4).Hash -eq (Get-FileHash "$env:USERPROFILE\Downloads\HubDownload\demo.mp4").Hash
  ```

  prints `True`.
- `bin\hubdl.exe report <batch-id> --csv` (the batch id `add-url` printed) has `http://127.0.0.1:8765/` in the
  `page` column and `http://127.0.0.1:8765/videos/demo.mp4` in the `url` column.

## 3. Without `--resolve`, the same link fails as before

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/ --wait
```

**Pass:** no tab opens, and the job fails with *the link is a web page*.

## 4. Nothing to play: the tab comes forward, closing it fails the job

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/nomedia/ --resolve browser --wait
```

**Pass:**
- A background tab opens with *Nothing to play here*. About **30 seconds** later it **comes to the front**, and the
  waiting command's summary line says **1 needs you**.
- In another terminal, `bin\hubdl.exe status <batch-id>` shows the job `resolving` with the note
  *needs you: finish the check or sign in in the Chrome tab, then play the video*.
- **Close the tab.** The command ends with the job failed: *the tab was closed*.

## 5. A bot check waits for you

The demo's `/check/` page answers like a site's bot check (`403` with `Cf-Mitigated: challenge`) until a person presses
its button. If you pressed it before, clear the site's cookies first: the padlock icon on any `127.0.0.1:8765` page →
**Cookies and site data** → remove them.

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/check/ --resolve browser --wait
```

**Pass:**
- The tab comes to the front **at once** (no 30-second wait) showing *Checking that you are a person*, and the
  summary says **1 needs you**. The demo site's terminal prints `403  bot check`.
- Nothing happens until you press **I'm a person: continue**. Then the members-only page shows, the tab closes by
  itself a few seconds later, and the video downloads (as `demo (1).mp4` or similar if `demo.mp4` is still there).

## 6. Pausing the job closes the tab

```powershell
bin\hubdl.exe add-url http://127.0.0.1:8765/nomedia/ --resolve browser
bin\hubdl.exe status <batch-id>
bin\hubdl.exe pause <job-id>
```

Run the `pause` while the *Nothing to play here* tab is open (within 30 seconds, or after it came forward).

**Pass:** the tab closes within a couple of seconds, and the job is `paused`. `relay.log` (step 7) has a
`resolve cancel` line. Then `bin\hubdl.exe cancel <job-id>` to clear it away.

## 7. No cookie written anywhere, no address in the log

```powershell
Get-ChildItem "$env:LOCALAPPDATA\HubDownload" -Recurse -File | Select-String -Pattern 'letmein','demo_check' -List
Select-String -Path "$env:LOCALAPPDATA\HubDownload\relay.log" -Pattern 'resolve'
```

**Pass:** the first prints nothing. The second shows `resolve request` lines naming `host=127.0.0.1:8765` and
`resolve reply` lines with `status=needs-you`, `status=found` and `status=closed`, never a path like `/videos/demo.mp4`.

## 8. Optional: one real site

With a site you are allowed to download from, and whose page plays an ordinary video file (not a stream): copy a
**page** address and run `add-url <page> --resolve browser --wait`. Expect the file, *HLS/DASH needs v2* for a
streaming player, or *stream, not downloadable* for a blob:/MSE player. Not YouTube: it is out of scope.

## 9. Report the results
Pass/fail for steps 1 to 7 (and 8 if you tried it), and anything odd. If a tab doesn't behave, the service worker's
Console (`chrome://extensions` → HubDownload → **service worker**) and `relay.log` show why.
