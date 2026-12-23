# The app registers itself with Chrome: the manual check

Until now, setting HubDownload up needed a terminal: `hubdl install --extension-id <id>`. Now the desktop app registers
the relay with Chrome itself, every time it starts. This guide checks that on the real registry and the real Chrome.
About 15 minutes. Design: [`chrome_auto_registration.md`](../design/chrome_auto_registration.md).

Branch `enhancement/extension-auto-register`. Automated evidence: `go test ./...` and the extension and app-page
`node --test` suites pass, all with a fake registry. Only this check writes the real one.

**Result:** *(fill in after running; date, and anything that differed)*

Each step says what to press and what you should see (**Pass:**). Note anything different.

## Before

1. Right-click the HubDownload tray icon, **Exit** (answer **Yes** if it asks about downloads). Close Chrome completely:
   while either runs, `bin\hubdl.exe` is locked and the build fails.
2. In PowerShell, in your clone's folder:

   ```powershell
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   ```
3. Start Chrome. In `chrome://extensions` (Developer mode on) the card **HubDownload Media Sniffer** must be loaded
   from `src\extensions\media_sniffer`, with ID `ijfonjjlkcfegdmelbfncgbhnoicokkl`. Reload it with the round arrow.

## Check 1: nothing registered yet

1. Close Chrome completely. In a Start-menu PowerShell run `.\bin\hubdl.exe uninstall`.
   **Pass:** it ends with *Opening the HubDownload app registers it again, and so does Windows starting it at sign-in while Start with Windows is on.*
2. Open Chrome, then the HubDownload popup from the toolbar.
   **Pass:** it says *HubDownload isn't connected to Chrome yet: open the HubDownload app once*, with no command and
   no ID in it.

## Check 2: opening the app registers it, without restarting Chrome

1. Leave Chrome open. In Explorer, double-click `bin\hubdownload.exe`.
2. Keep the popup open (or reopen it) and wait up to a minute.
   **Pass:** it reaches **Engine connected**, **without** closing or restarting Chrome.
   **Record:** did it connect without a Chrome restart? *yes / no, and how long it took*. This decides whether the
   README's sentence *close every Chrome window and open Chrome again* stays as a fallback only (yes) or must become a
   step (no).

## Check 3: Settings says so, and follows Chrome

1. In the app, open **Settings**, section **Chrome**.
   **Pass:** *Connected to Chrome*.
2. Close Chrome completely, and watch that line.
   **Pass:** within a few seconds, without reloading the page, it changes to *Ready. Chrome isn't connected: open Chrome
   with the HubDownload extension loaded.*, with the hint *If it stays like this, open HubDownload from the Start menu
   or Explorer, not from another program's terminal.*
3. Scroll to **Pagination Controller**.
   **Pass:** *HubDownload's extension ID* shows `ijfonjjlkcfegdmelbfncgbhnoicokkl`. (When nothing is registered it says
   *HubDownload isn't registered with Chrome: see Chrome above.*)
4. Open Chrome again. **Pass:** the line goes back to *Connected to Chrome* by itself.

## Check 4: moving `bin\` elsewhere

1. Exit the app from the tray and close Chrome. Copy the whole `bin\` folder to `C:\Temp\Tải về & công cụ\` (a name with spaces, an `&`
   and Vietnamese letters).
2. Open `C:\Temp\Tải về & công cụ\hubdownload.exe` from Explorer, then Chrome and the popup.
   **Pass:** the popup connects again (within a minute) and Settings says *Connected to Chrome*: Chrome must connect from that folder. The relay Chrome
   starts is now the one in `C:\Temp\Tải về & công cụ\` (Task Manager, **Details**, `hubdl.exe`, *Open file location*).

## Check 5: no `hubdl.exe` beside the app

1. Exit the app from the tray and close Chrome completely (Windows won't move `hubdl.exe` while Chrome's relay or
   the engine is running it). Move `hubdl.exe` out of the folder you opened the app from.
2. With Chrome still closed, open `hubdownload.exe` there.
   **Pass:** the app opens normally, and Settings → **Chrome** says *HubDownload couldn't register itself with Chrome:*
   followed by the reason (the missing `hubdl.exe`). (While Chrome is connected the line says *Connected to Chrome*
   instead, so this can only be seen with Chrome closed.)
3. Exit the app from the tray, put `hubdl.exe` back, open the app again, then open Chrome.
   **Pass:** the line goes back to *Ready…* while Chrome is closed, and to *Connected to Chrome* once Chrome is open.

## After

- Fallback still works: close Chrome, `.\bin\hubdl.exe uninstall`, then `.\bin\hubdl.exe install` (no ID).
  **Pass:** it registers, and the popup connects once Chrome is open.
- Remove the `C:\Temp\Tải về & công cụ\` copy, and open the app from your clone once so Chrome points at it again.

## Results

| Check | Pass? | Notes |
|---|---|---|
| 1 Nothing registered | | |
| 2 Registers without a Chrome restart | | |
| 3 Settings follows Chrome | | |
| 4 Moved `bin\` | | |
| 5 No `hubdl.exe` | | |
| Fallback `hubdl install` | | |
