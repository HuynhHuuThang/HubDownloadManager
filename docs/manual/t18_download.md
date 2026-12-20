# Manual check: T18, Download with live cookies

What only a real Chrome can show: the popup's **Download** sends a members-only video to the engine, the engine asks
Chrome for its cookies through the relay, and the download works. Without Chrome, the same item fails with the
"needs browser cookies" message (spec success criterion 7). Takes about 15 minutes.

The demo site's video answers `403` unless the request has its login cookie (`demo_session=letmein`, HttpOnly) **and** a
Referer from the site. The extension never stores the cookie: it is asked for at download time.

## 0. Before you start: run the new hubdl

`bin\hubdl.exe` was rebuilt for T18, but the old one is probably still running.

1. Close Chrome.
2. Task Manager → **Details** → end every `hubdl.exe` (the engine `hubdl.exe serve …` and any relay).
3. `D:\Code\HubDownloadManager\bin\hubdl.exe version` prints `hubdl 0.1.0-dev`.

Nothing needs installing again: the registration from T15 points at this same `bin\hubdl.exe`.

## 1. Reload

Open Chrome. `chrome://extensions` → HubDownload → **reload**. The version reads **0.5.0**.

**Pass:** no **Errors** button on the card.

## 2. Download from the popup

```powershell
python tests\demo_site\server.py
```

Open <http://127.0.0.1:8765/>, play the video for a second, then open the popup.

**Pass:**
- **Engine connected** in green, and `demo.mp4` has a **Download** button.
- Click it: the button says *Adding…*, then **Added** with *Added to HubDownload* in green.
- The demo site's terminal shows the engine's requests answered `206` (no new `403 cookie=MISSING` lines).
- `%USERPROFILE%\Downloads\HubDownload` gets `demo.mp4` (about 12 MB) within a minute.
- `bin\hubdl.exe status` lists the batch as done.

The popup may close while you look: the download carries on (the service worker does the work, not the popup).

## 3. No cookie written anywhere

```powershell
Get-ChildItem "$env:LOCALAPPDATA\HubDownload" -Recurse -File | Select-String -Pattern 'letmein' -List
Select-String -Path "$env:LOCALAPPDATA\HubDownload\relay.log" -Pattern 'cookie request'
```

**Pass:** the first prints nothing: no log, job file or setting in the data folder holds the cookie. The second
shows `cookie request` lines naming `host=127.0.0.1:8765`, the host only.

And in `chrome://extensions` → HubDownload → **service worker** → Console:

```js
JSON.stringify(await chrome.storage.session.get()).includes('letmein')
```

**Pass:** `false`.

## 4. The same item from the CLI, with Chrome open

`tests\demo_site\demo_list.json` is that video as a hand-written list: its URL and Referer, no cookies. (Export from the
review page comes with T20.) With Chrome still open:

```powershell
bin\hubdl.exe add tests\demo_site\demo_list.json --wait
```

**Pass:** it downloads `demo-from-list.mp4`. The engine got the cookie from Chrome, live.

## 5. Without Chrome, it fails with the right message

1. Close Chrome. In Task Manager make sure **no relay** `hubdl.exe` is left (the engine may stay) and no
   `chrome.exe` either. If Chrome keeps running in the background, untick *Settings → System → Continue running
   background apps when Google Chrome is closed* (for this check only, tick it again after).
2. Wait 10 seconds (the engine counts the browser as connected for 5 s after the relay stops).
3. Delete `%USERPROFILE%\Downloads\HubDownload\demo-from-list.mp4`, then:

```powershell
bin\hubdl.exe add tests\demo_site\demo_list.json --wait
```

**Pass:** the job fails with *needs browser cookies: open Chrome with HubDownload installed (server answered 403)*,
and the demo site's terminal shows `403 cookie=MISSING referer=ok`.

## 6. Report the results
Pass/fail for steps 1 to 5, and anything odd. If the Download says something unexpected, the service worker's
Console and `relay.log` show why.
