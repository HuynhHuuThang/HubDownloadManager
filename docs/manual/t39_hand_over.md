# Manual check: T39, the extension hands over to the app

The extension's own **Downloads** and **Review log** pages are gone: those are the app's now. The popup's **Review
log** and **All downloads** open the app's window on that page, starting the app when it isn't running. The app's
new **Settings ↗** button opens the extension's Settings page in Chrome. And when Chrome needs the engine and nothing
is running, Chrome's relay now starts the **app** in the tray (which starts the engine), not a bare engine. About 20
minutes.

## 0. Before you start

Everything runs from the worktree folder `D:\Code\HubDownloadManager`, in a
PowerShell opened from the Start menu.

1. If HubDownload's tray icon is there, right-click it → **Exit**.
2. **Close Chrome completely** (every window; check the taskbar). `hubdl.exe` changed in this task, and Chrome's relay
   keeps it in use while Chrome runs.
3. Rebuild both programs:

   ```powershell
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   ```

   **Pass:** both commands print nothing. (*"The process cannot access the file"*: Chrome or the app is still
   running.)
4. Leave Chrome closed for now.

## 1. Chrome starting brings the app up, in the tray

1. Make sure no HubDownload is running: no tray icon, and `Get-Process hubdl, hubdownload -ErrorAction SilentlyContinue`
   prints nothing.
2. Start Chrome.

   **Pass:** within about 10 seconds, HubDownload's tray icon appears by itself, and no window opens. (Chrome's relay
   needed the engine, and started the app in the tray, which started the engine.) Hover the icon: the tooltip says
   *HubDownload: nothing downloading*.

## 2. The extension updates, and keeps its permissions

1. In Chrome, open `chrome://extensions`, and click the reload arrow on **HubDownload**'s card.

   **Pass:** it says version **1.4.0**, with no error.
2. Click **Details** on the card. **Pass:** the permissions listed are the same as before (read and change your data
   on all websites, communicate with cooperating native applications). Chrome asked for nothing new. (The automated
   test `src/extensions/media_sniffer/tests/manifest.test.js` checks the list against the spec.)
3. Open `chrome-extension://<the id on the card>/downloads.html`. **Pass:** Chrome says the file isn't found. The same
   for `review.html`.

## 3. The popup opens the app's pages

1. Open the HubDownload popup on any tab. **Pass:** at the top right, **Review log** and **All downloads** look as
   before.
2. Click **All downloads**. **Pass:** the popup closes, and the app's window comes to the front on the **Downloads**
   page.
3. Close the app's window with **X** (the app stays in the tray). Open the popup again, and click **Review log**.

   **Pass:** the window comes back, on the **Review log** page.

## 4. The engine starts the app when none is connected

Here the engine runs on its own, without the app, so the popup's request makes the engine start the app.

1. Tray → **Exit**. Then, in the PowerShell, start a bare engine and leave it running:

   ```powershell
   .\bin\hubdl.exe serve
   ```

2. In Chrome, open the popup and click **Review log**.

   **Pass:** the app starts (its tray icon appears) with its window open on **Review log**. Its status line says
   *Engine 2.0.0-dev connected*, without *(started by HubDownload)*: it found the engine you started.
3. Tray → **Exit**. **Pass:** the app quits, and so does the `hubdl serve` in the PowerShell (Exit stops the engine).

## 5. The app's Settings button

1. Open the popup and click **Start HubDownload** (step 6 shows it in detail), then click the tray icon to open the
   window.
2. In the window's header, on the right: **Settings ↗**. Click it.

   **Pass:** Chrome comes to the front with the extension's **Settings** page in a new tab. Next to the button, the
   app says *Opened in Chrome.* for a few seconds.
3. Click the app's window, then **Settings ↗** again. **Pass:** Chrome comes forward on the same Settings tab; no
   second one opens.
4. In Chrome's Settings page, the links at the top right are **Downloads** and **Review log**. Click **Downloads**.
   **Pass:** the app's window comes to the front on **Downloads**. Back in Chrome, **Review log** does the same for
   the Review log page.
5. Close Chrome completely. Wait until the app's status line says *Chrome not connected*, then click **Settings ↗**.

   **Pass:** in red next to the button: *Chrome isn't connected: open Chrome with the HubDownload extension, then try
   again*.

## 6. After an Exit: Start HubDownload in the popup

Opening the popup only looks: it doesn't start what you just exited. Anything in Chrome that needs the engine does
(**Start HubDownload**, **Review log**, **All downloads**, **Download**), and starts the app in the tray with it.

1. Start Chrome again (the tray icon comes back, as in step 1). Tray → **Exit**.
2. Open the popup. **Pass:** the line under the title says *Engine not running…* in red, and under it is a
   **Start HubDownload** button (*in the tray, with its engine*). No tray icon yet.
3. Click **Start HubDownload**. **Pass:** the line says *Starting HubDownload…*; within a few seconds the tray icon
   is back, the line turns green (*Engine connected (2.0.0-dev)*), and the button goes. No window opens.
4. Tray → **Exit** again. Open the popup and click **All downloads** instead. **Pass:** the app starts and its
   window opens on **Downloads**.

Tell me which step failed, if any, with what you saw.
