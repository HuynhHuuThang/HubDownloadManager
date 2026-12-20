# Manual check: T26, the desktop app skeleton

`bin\hubdownload.exe` is the new desktop app (Wails v3.1.0). It has a window with only a status line for now,
plus a tray icon with **Open** and **Exit**. The point of this check is **Checkpoint 0**: do the tray, the window and
Exit work on your Windows? If they don't, we stop and decide before building on Wails. Takes about 10 minutes.

## 0. Before you start

1. Close Chrome. Task Manager → **Details** → end every `hubdl.exe`. (With Chrome closed, nothing starts the engine
   but the app.)
2. Both programs are new builds: `bin\hubdl.exe` (it gained `POST /shutdown`, which is what Exit uses) and
   `bin\hubdownload.exe`.

## 1. The app starts the engine

Double-click `bin\hubdownload.exe` (or run `.\bin\hubdownload.exe` from the repo folder).

**Pass:**
- A window titled **HubDownload** opens. It has the blue download-arrow icon top left and a status line at the bottom.
- Within a few seconds the status line turns **green**: *Engine 1.0.0 connected (started by HubDownload) · nothing
  downloading*.
- Task Manager → Details shows one `hubdl.exe` again, and one `hubdownload.exe`. (`msedgewebview2.exe` processes are
  the window's web view; they're expected.)
- The tray has the blue arrow icon. It may be hidden under the **^** arrow next to the clock. Hovering it says
  *HubDownload*.

## 2. Closing the window hides it

Click the window's **X**.

**Pass:** the window goes, but the tray icon stays and `hubdl.exe` is still running.

## 3. The tray icon

1. **Left-click** the tray icon. **Pass:** the window comes back.
2. Close it again, then **right-click** the icon. **Pass:** a menu with **Open HubDownload** and **Exit**.
   **Open HubDownload** brings the window back.

## 4. One app at a time

1. Close the window (X), so the app is only in the tray.
2. Run `bin\hubdownload.exe` again.

**Pass:** the existing window comes forward. Task Manager still shows **one** `hubdownload.exe`.

3. Close the window again and run `.\bin\hubdownload.exe --tray`. **Pass:** nothing appears. A `--tray` start (what
   Windows will do at sign-in, from T38) only needs the app running, and it already is.

## 5. The engine goes away; the app brings it back

With the window open, end `hubdl.exe` in Task Manager.

**Pass:** the status line turns **red** (*Engine not connected: … Trying again…*) or skips straight to green. Within
about 5 seconds it is green again, *(started by HubDownload)*, and a new `hubdl.exe` is in Task Manager.

## 6. Exit with downloads running asks first

The demo video is members-only: it needs the demo's login cookie, which the engine borrows from Chrome (as in v1).
That cookie is a **session cookie**, so closing Chrome in step 0 erased it. Without it every job fails at once with
*probe 127.0.0.1:8765: server answered 403 Forbidden*.

1. Start the demo site: `python tests\demo_site\server.py`.
2. Open Chrome and visit <http://127.0.0.1:8765/>. That page logs you in. Keep Chrome open until the end of step 7.
3. Give the engine about 4 minutes of work. If you already ran the list and it failed with 403, retry that batch;
   otherwise add the list:
   ```powershell
   .\bin\hubdl.exe retry <the failed batch's id>
   .\bin\hubdl.exe add tests\demo_site\demo_list_20.json --parallel 1 --connections 1
   ```
   **Pass:** the status line says *… downloads on the way* (it counts queued ones too: about 20), and
   `.\bin\hubdl.exe status <batch>` shows one job downloading, the rest queued.
4. Tray → **Exit**. **Pass:** a dialog asks *"20 downloads are still on the way. Exit stops the engine too; they
   continue from where they stopped the next time HubDownload starts. Exit anyway?"* (your number may differ), with
   **Exit** and **Keep running**.
5. **Keep running**. **Pass:** nothing closes, and the downloads go on.
6. Tray → **Exit** again → **Exit**. **Pass:** within about 8 seconds the tray icon is gone and `hubdownload.exe`
   isn't in Task Manager.
7. The engine stopped too. Check **right away, before you click anything in Chrome**: any action there that needs
   the engine (Download, Scan page, Pause or Retry on the Downloads page, …) starts it again, by design (v1's
   engine-lifetime rule). With Chrome open, one `hubdl.exe` stays: that one is Chrome's relay, not the engine. To
   tell them apart, in PowerShell:
   ```powershell
   Get-CimInstance Win32_Process -Filter "Name='hubdl.exe'" | Select-Object ProcessId, CommandLine, CreationDate
   ```
   **Pass:** no line ends in `serve` (that's the engine). A line with `chrome-extension://` is the relay; expected.
   If a `serve` line is there, its `CreationDate` tells you whether it is the old engine (Exit failed) or a new one
   (something started it after Exit). `%LOCALAPPDATA%\HubDownload\relay.log` says *started the engine* when Chrome
   did it.

## 7. The downloads continue next time

1. Run `.\bin\hubdownload.exe --tray`. **Pass:** no window opens. The tray icon appears, and the command from step
   6.7 shows a `hubdl.exe … serve` again.
2. Left-click the tray icon. **Pass:** the status line shows the downloads on the way again.
3. `.\bin\hubdl.exe status <batch>` (in another terminal) shows the batch going on, with the files that had started
   continuing from where they stopped. Let it finish, or `.\bin\hubdl.exe cancel <batch>`, then delete the `demo-20`
   folder from `Downloads\HubDownload`.
4. Tray → **Exit**. **Pass:** no question this time, because nothing is running, and it quits within a few seconds.

## 8. Optional: dark mode

Windows Settings → Personalization → Colors → **Dark**. **Pass:** the window turns dark, and the text stays readable.

## Report

Pass/fail for steps 1 to 7, and anything odd. In particular, say whether:
- the tray icon was hard to find (hidden under **^**),
- the window looked blurry (some Wails apps need a DPI manifest on high-resolution screens; we'd add one),
- the Exit dialog's buttons said **Exit** and **Keep running**, or **Yes** and **No** (both work; it tells me which
  dialog Windows used).

If the tray, the window or Exit don't work at all, that's the Checkpoint 0 failure the plan stops for.
