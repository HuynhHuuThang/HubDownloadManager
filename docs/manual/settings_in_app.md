# Settings in the desktop app: the manual check

After 2.1.0 the Settings page moved from Chrome into the HubDownload app. This guide checks the new page, the
Pagination Controller part (now kept in the engine), and that Chrome has no settings page any more. About 15 minutes.

Branch `settings-in-app`. Extension 1.6.0. Automated evidence: `go test ./...`, 247 extension tests, 38 app-page tests
and 257 controller tests pass. The page was also driven in a browser with a stand-in for the app's Go side.

**Result (2026-12-12):** the user ran every check in their own app and Chrome: all as expected.

Each step says what to press and what you should see (**Pass:**). Note anything different.

## Before

### B1. Find the folder Chrome loads HubDownload from

1. Open `chrome://extensions`. **Developer mode** (top right) must be on.
2. Find the card **HubDownload Media Sniffer**. Click **Details**. The line **Source** says *Loaded from:* and a
   folder ending in `\extension`. The folder above it is **HUB-FOLDER** below. Note the **ID** line too (**HUB-ID**).
   On this computer the relay was installed from `D:\Code\HubDownloadManager`, so
   HUB-FOLDER is probably that one.

### B2. Put this branch there and build

1. Right-click the HubDownload tray icon → **Exit**. If it asks about downloads on their way, answer **Yes**.
2. Close Chrome completely (all windows). While Chrome or the app runs, `bin\hubdl.exe` is locked and the build fails.
3. Open PowerShell and run, with your HUB-FOLDER:

   ```powershell
   cd HUB-FOLDER
   git status --short
   git switch --detach settings-in-app
   cd src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   ```

   `git status --short` must not list changed files under `src\extensions\media_sniffer\` or `src\desktop\` (lines starting with ` M`). Lines
   starting with `??` are fine. If `git switch` refuses, stop and note its message.
4. Start Chrome. Open `chrome://extensions`, and on the **HubDownload Media Sniffer** card click the round
   **reload** arrow. **Pass:** the card says version **1.6.0**.
5. Start the app: `HUB-FOLDER\bin\hubdownload.exe` (double-click it in Explorer). Its window opens on **Downloads**.

## Check 1: the app has a Settings page

1. In the window's header, next to **Downloads** and **Review log**, click **Settings**.
   **Pass:** there is no *Settings ↗* button at the top right any more; **Settings** is the third tab, and it is
   highlighted. Chrome does **not** come forward.
2. The page has three cards: **Download defaults**, **Pagination Controller**, **Where things are**.
   **Pass:** *Download defaults* shows your folder (the box **Download folder**), **Files at a time** (3 unless you
   changed it), and under **ffmpeg (for streams)** a green line *Found: ffmpeg 9.0.1* (or a red *Not found* line if
   ffmpeg isn't on PATH). *Where things are* shows the data folder, `C:\Users\…\AppData\Local\HubDownload`.
3. The footer still shows the engine, the speed limit and the **Chrome connected** badge.

## Check 2: saving and refusing the download defaults

1. In **Files at a time**, type `99`. **Pass:** **Save** and **Undo changes** turn on.
2. Click **Save** (the first **Save**, under *Download defaults*).
   **Pass:** the box gets a red border, and under it in red: *must be 1 to 64, got 99*. Next to the buttons: *Not
   saved: the engine refused the boxes marked in red.*
3. Click **Undo changes**. **Pass:** the box shows the old number again, without red.
4. In **Speed limit, MB/s**, type `1`, click **Save**. **Pass:** *Saved. New batches start from these; the speed limit
   applies at once.* Within 2 s the footer says *speed limit 1.0 MB/s*, and the tray icon's tooltip says
   *limited to 1.0 MB/s*.
5. Check the engine has it: in PowerShell, `HUB-FOLDER\bin\hubdl.exe limit`. **Pass:** it prints *speed limit: 1.0 MiB/s for everything*.
6. Put it back: clear **Speed limit, MB/s** (empty means no limit), **Save**. **Pass:** the footer says *no speed
   limit*.

## Check 3: the Pagination Controller part

1. Scroll to the card **Pagination Controller**.
   **Pass:** **HubDownload's extension ID** shows HUB-ID (from B1), with a **Copy** button. Click **Copy**, paste it
   anywhere (Notepad): it is HUB-ID.
2. **Allowed controllers**: if you had allowed a controller in the old Chrome Settings page, its ID is here already:
   extension 1.6.0 moves it to the engine as soon as Chrome connects to the engine. (If the box is empty and you had
   one, open Chrome's HubDownload popup once, then reload this page: click **Downloads**, then **Settings**.)
3. Type `not-an-id` on a new line of **Allowed controllers**, click this card's **Save**.
   **Pass:** in red under the box: *Line 2: "not-an-id" isn't an extension ID: 32 letters from a to p*, and *Not
   saved: fix the boxes marked in red.* Remove that line again.
4. In **Wait after a page loads, s**, type `61`, **Save**. **Pass:** in red: *A whole number of seconds from 0 to 60*.
   Set it back to `2`, **Save**. **Pass:** *Saved. HubDownload answers …*.

## Check 4: the controller still works, and its activity shows in the app

You need the Pagination Controller extension loaded (its ID is **CTRL-ID**, from its card in `chrome://extensions`)
and the demo site running (`python HUB-FOLDER\tests\demo_site\server.py`).

1. In the app's **Allowed controllers**, make sure CTRL-ID is there on its own line. **Save**.
2. Open the controller's run page (the **Pagination Controller** icon → **Run** at the bottom). Under
   **Connection**, **Receiver ID** must be HUB-ID. Click **Test**.
   **Pass:** *Connected: HubDownload Media Sniffer 1.6.0*.
3. Back in the app's Settings page, look at **Recent activity** (it refreshes every 2 s).
   **Pass:** a new top line: *in*, the controller's short ID, *hello*, answer *ok*.
4. Run the controller on `http://127.0.0.1:8765/pages/` for pages `1-2`. **Pass:** the controller shows both pages
   *done*; the app's **Downloads** page has two new batches named *127.0.0.1 page 1/12 …* and *… page 2/12 …*;
   **Recent activity** shows *go*, *progress* and *done* lines.
5. In the app, remove CTRL-ID from **Allowed controllers**, **Save**. On the run page click **Test** again.
   **Pass:** *not_allowed*, naming CTRL-ID: the change counted at once, without reloading anything in Chrome. Put
   CTRL-ID back and **Save**.
6. Click **Clear** next to *Recent activity*. **Pass:** *Nothing yet. …*.

## Check 5: Chrome has no settings page, and its popup opens the app's

1. Close the app's window (it stays in the tray).
2. Click the HubDownload icon in Chrome's toolbar. In the popup, at the links row: **Review log**, **All downloads**,
   **Settings**. Click **Settings**. **Pass:** the app's window comes forward on its **Settings** page.
3. In `chrome://extensions`, the HubDownload card's **Details**: **Pass:** there is no *Extension options* line.
4. Type `chrome-extension://HUB-ID/settings.html` in the address bar. **Pass:** Chrome says the file can't be found
   (*ERR_FILE_NOT_FOUND*).

## After

To go back to the version you had: exit the app, close Chrome, `cd HUB-FOLDER`, `git switch -` (or the branch you
were on), build both programs again as in B2, reload the extension.
