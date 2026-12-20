# Manual check: T38, notifications, Start with Windows, the tray

The app now shows Windows notifications (a batch finished, finished with failures, or a download needs you), starts
with Windows into the tray (on by default), and its tray icon has **Pause all**, **Resume all**, **Start with
Windows** and a tooltip with the speed. The first time you close the window, a notification says the app is still
running. About 25 minutes, plus a sign-out and sign-in at the end.

**What the app writes to your registry** (all under your own user, `HKCU`; nothing machine-wide):

- `Software\Microsoft\Windows\CurrentVersion\Run`, value `HubDownload`: Start with Windows. Removed when you untick it.
- `Software\Classes\AppUserModelId\HubDownload` and `Software\Classes\CLSID\{…}`: how Windows routes a click on a
  notification back to the app. Every desktop app that isn't from the Store does this (it's Wails' notification
  service).

Plus one file of its own: `%LOCALAPPDATA%\HubDownload\app.json` (the Start with Windows choice, and that the
close notification was shown).

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`.

1. If HubDownload's tray icon is there, right-click it → **Exit**.
2. The demo site runs from the worktree (`python tests\demo_site\server.py`), and Chrome is open. Open
   <http://127.0.0.1:8765/> in Chrome once: the demo files need its login cookie, which Chrome gives the engine.
3. Open a PowerShell **from the Start menu** in the worktree folder for the commands below. (Not a terminal inside
   the Claude app: that one sees a private copy of the registry.)
4. `bin\hubdownload.exe` is already rebuilt with this code; `hubdl.exe` doesn't change in T38 (it is also Chrome's
   relay, so it stays in use while Chrome is open). To rebuild the app yourself:

   ```powershell
   cd src\desktop
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   ```

5. Check that Windows shows notifications: **Settings → System → Notifications** is on, and **Do not disturb** is
   off.

## 1. The first start turns on Start with Windows

1. Start the app: `.\bin\hubdownload.exe`. The window opens.
2. Run:

   ```powershell
   (Get-ItemProperty HKCU:\Software\Microsoft\Windows\CurrentVersion\Run).HubDownload
   ```

   **Pass:** it prints `"D:\Code\HubDownloadManager\bin\hubdownload.exe" --tray`.
3. Right-click the tray icon (the blue arrow, in the taskbar's corner; it may be under the **^**).

   **Pass:** the menu is **Open HubDownload**, then **Pause all** and **Resume all**, then **Start with Windows**
   with a tick, then **Exit**.

## 2. The first close

1. Close the window with its **X**.

   **Pass:** the window goes, the tray icon stays, and a notification from **HubDownload** says *HubDownload is still
   running: Downloads go on in the background. Open HubDownload from its icon in the tray; Exit is in the icon's
   menu.*
2. Click the tray icon: the window comes back. Close it again with **X**.

   **Pass:** no notification this time. (Not after a restart either: it is remembered in `app.json`.)

## 3. The tooltip

1. Hover over the tray icon. **Pass:** *HubDownload: nothing downloading*.
2. Slow everything down, then start a download. The demo video wants Chrome's cookie and the demo site as the
   `Referer`, so it comes from a small list (`tests\demo_site\slow_one.json`) that carries the Referer:

   ```powershell
   .\bin\hubdl.exe limit 0.5
   .\bin\hubdl.exe add tests\demo_site\slow_one.json --name "Slow one"
   ```

   It takes about 25 seconds at 0.5 MiB/s. (A *403* in the window means Chrome has no demo cookie: open
   <http://127.0.0.1:8765/> in Chrome, then run the `add` line again.)
3. Hover over the tray icon again. **Pass:** *HubDownload: 1 downloading, 512 KB/s, limited to 512 KB/s* (the speed
   changes a little; it updates every 2 seconds).

## 4. Pause all, Resume all

While **Slow one** is still downloading (if it already finished, run the `add` line from step 3.2 again):

1. Tray → **Pause all**. **Pass:** in the window, the job says *paused*; the tooltip says *nothing downloading*.
2. Tray → **Resume all**. **Pass:** it downloads again from where it was.

## 5. A finished batch

1. Wait for **Slow one** to finish.

   **Pass:** a notification: **Download finished**, *Slow one: 1 file done*.
2. In the window, go to **Review log**. Then click the notification. (If it has gone, press **Win+N**: it is in the
   notification list.)

   **Pass:** the window comes to the front on the **Downloads** page. **Slow one** is scrolled into view, unfolded,
   and has a blue outline for a moment.
3. Remove the limit: `.\bin\hubdl.exe limit off`.

## 6. A batch with a failure

1. Run:

   ```powershell
   .\bin\hubdl.exe add tests\demo_site\one_bad.json --name "One bad"
   ```

   It holds the demo video and `/videos/no-such-file.mp4`, which the demo site answers with 404.

   **Pass:** once both are over (the missing one is retried a few times first), a notification: **Download finished
   with failures**, *One bad: 1 done, 1 failed*.
2. Click it. **Pass:** the window shows **One bad**, marked.
3. In the window, pick the **Unfinished** filter, then click the notification again in **Win+N**'s list (or **Retry**
   the failed job and wait for the next one). **Pass:** the filter changes to **All** so the batch can be shown.

## 7. A download that needs you

The extension asks for you sooner now (1.3.1): 15 s after the page loads, not 30 s.

0. In Chrome, open `chrome://extensions` and click the reload arrow on **HubDownload**'s card. **Pass:** it says
   version **1.3.1**.
1. Run:

   ```powershell
   .\bin\hubdl.exe add-url "http://127.0.0.1:8765/nomedia/" --resolve browser --name "Needs me"
   ```

   After about 15 seconds, a Chrome tab with the page comes to the front, waiting for you.

   **Pass:** a notification: **A download needs you**, *Needs me: 1 file needs you in Chrome*. Clicking it shows
   **Needs me** in the window.
2. In the window, **Cancel** the batch **Needs me**. **Pass:** no *Download finished* notification follows (every
   file was canceled, by you).

At most one notification per batch per minute: a second one that comes sooner waits for the minute, and only the
latest goes. The Go tests check that; you don't need to.

## 8. Start with Windows, unticked

1. Tray → click **Start with Windows**. **Pass:** the tick goes. Run the `Get-ItemProperty` line from step 1.2
   again: **Pass:** it prints nothing.
2. Tray → **Exit**, then start the app again with `.\bin\hubdownload.exe`. **Pass:** the tray menu still has no
   tick, and the `Get-ItemProperty` line still prints nothing.
3. Click **Start with Windows** again. **Pass:** the tick is back, and the line prints the path again.

## 9. Sign out and in

1. With **Start with Windows** ticked: sign out of Windows (Start → your name → **Sign out**), and sign in again.

   **Pass:** HubDownload's tray icon appears by itself, and no window opens. Hover it: the tooltip works.
2. Tray → untick **Start with Windows**. Sign out and in again. **Pass:** HubDownload doesn't start.
3. Tick it again if you want it to start with Windows (it points at this worktree's `bin\hubdownload.exe`).

## Afterwards

- `Downloads\HubDownload` has the demo files from these steps: they can be deleted.

Tell me which step failed, if any, with what you saw.
