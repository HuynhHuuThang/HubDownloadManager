# The new window (All Downloads): the manual check

The window has a sidebar, one table with a row per file, and a Batches table. New downloads are sorted into category
folders. This guide checks what only your own app and Chrome can show. About 15 minutes.

Branch `all-downloads`. Automated evidence: `go test ./...` with the race detector, 57 app-page tests, 248 extension
tests. The pages were also driven in a browser on the real Go code and a real engine (2,014 files in 403 batches), and
every page was loaded in a scratch build of the app.

**Result (2026-12-12):** the user reported that the check passed.

Each step says what to press and what you should see (**Pass:**). Note anything different.

## Before: build it

1. Find the **HubDownload icon in the Windows tray** (bottom right, next to the clock; click **^** if it is hidden).
   Right-click it → **Exit**. If it asks about downloads on their way, choose **Exit**.
2. Close **every** Chrome window. While Chrome or the app runs, `hubdl.exe` is locked and the build fails.
3. Open **PowerShell from the Start menu** and run:

   ```powershell
   cd D:\Code\HubDownload\src\desktop
   go build -o ..\..\bin\hubdl.exe .\cmd\hubdl
   go build -tags production -ldflags "-H windowsgui" -o ..\..\bin\hubdownload.exe .\cmd\hubdownload
   cd ..\..
   .\bin\hubdownload.exe
   ```

   **Pass:** no error, and the window opens with a sidebar on the left. The bottom right corner says *HubDownload 2.1.0*
   and a commit.

## 1. Your old downloads

1. The window opens on **All Downloads**. **Pass:** your earlier files are listed, the newest first, one row each, with
   the site and the batch in small text under the name.
2. In the sidebar click **Video**, then **Other**. **Pass:** only files of that kind are listed, and the number beside
   the category is the number of files.
3. Click **Failed**. **Pass:** only failed and canceled files (or *Nothing here*).
4. Click **Finished**. At the top right of the table are a date list (**Last 7 days**) and **Clear history…**. Choose
   **All time**. **Pass:** more files appear, the latest finished first. Don't press Clear history unless you mean it.

## 2. Batches

1. Click **Batches** in the sidebar (under *Failed*). **Pass:** one row per batch. The Pagination Controller's batches
   are called like *127.0.0.1:8765 page 2/2*, without the long run number; hold the mouse on the name to see all of it.
2. Click the small arrow **›** at the left of a row. **Pass:** its files appear under it. Click again: they go away.
3. Go back to **All Downloads**. Right-click any file → **Show this batch**. **Pass:** Batches opens on that file's
   batch, unfolded and marked blue for a moment, with your file selected.

## 3. Column widths

1. In the table's heading, put the mouse on the thin line between **Name** and **Size**: the pointer becomes ↔. Drag it
   to the right. **Pass:** the column follows the mouse, and a scroll bar appears at the bottom when it gets wide.
2. Double-click the same line. **Pass:** the column becomes as wide as its longest text.
3. Close the window (✕), then open it again from the tray icon. **Pass:** the width is still there.
4. Right-click the heading → **Reset column widths**. **Pass:** the table fits the window again.

## 4. A new download, sorted into its folder

1. Start the demo site, in a second PowerShell:

   ```powershell
   cd D:\Code\HubDownload
   python tests\demo_site\server.py
   ```

2. Open Chrome at <http://127.0.0.1:8765/>, open the HubDownload popup and press **Download** on **demo.mp4**.
3. In the app, click the new row (the top one), then the last button of the toolbar (a box with a line near its
   bottom: **Details**). **Pass:** a panel opens below with four blue bars that fill up, the speed and the time left.
4. When it is done, look at **Saved to** in that panel. **Pass:** the path ends with `\Video\demo.mp4`.

## 5. Open and delete

1. Double-click the **demo.mp4** row. **Pass:** the video opens in your player. Close the player.
2. Right-click the row → **Delete file…**. **Pass:** a question names the file. Press **Move to Recycle Bin**: the row
   goes, and a dark note says *Moved 1 file to the Recycle Bin.*
3. Open the **Recycle Bin** on your desktop. **Pass:** `demo.mp4` is there. Right-click it → **Restore** if you want it.

## 6. The other pages, and the dark theme

1. Click **Settings** at the bottom of the sidebar. **Pass:** *Sort files into category folders* is ticked, right under
   *Download folder*; the Pagination Controller part has your extension ID and allowed controllers as before.
2. Click **Review log**. **Pass:** your entries are there, as before.
3. Windows **Settings → Personalisation → Colours → Choose your mode → Dark** (or Light, if you use Dark). **Pass:** the
   window changes with it. Change it back.

## If you don't want sorted folders

Untick *Sort files into category folders* in Settings and press **Save**. New downloads go straight into the download
folder again. For one batch only, untick *Sort into category folders* in the Review log's Download dialog, or use
`hubdl add … --category-folders off`.
